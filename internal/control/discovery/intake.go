package discovery

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/events"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/secrets"
	"github.com/vontask/runtime/internal/discovery"
	"github.com/vontask/runtime/internal/patch"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
	"github.com/vontask/runtime/internal/sensitive"
)

const (
	// storedLimit bounds the files kept for one instance. Several partial searches can report different ones.
	storedLimit = 2 * discovery.RowLimit

	// contentLimit bounds the collected text of one instance in bytes.
	contentLimit = 8 << 20

	folderLimit = 20

	// findingLimit bounds the credentials in one file, and describedLimit the bytes that name one of them.
	findingLimit = 10_000

	describedLimit = 4 << 10

	// retention is how long collected text is kept after a search last found it.
	retention = 7 * 24 * time.Hour
)

var digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// limits lists what an agent may name as the end of its search.
var limits = []string{
	discovery.LimitFiles, discovery.LimitFolders, discovery.LimitDepth, discovery.LimitTime, discovery.LimitBytes,
	discovery.LimitUnreadable, discovery.LimitContent,
}

// finding is one reported file after it was checked.
type finding struct {
	id uuid.UUID

	path string

	digest *string

	size int64

	modified time.Time

	withheld *string

	content []byte

	// credentials are those that the content holds references for, which makes it a template.
	credentials []protocol.Finding

	version int

	sealed secrets.Envelope

	// keep is true when the stored content is still this file's.
	keep bool
}

// collected is what the vault holds for a file. Findings name keys, so they are as confidential as the text.
type collected struct {
	Content string `json:"content"`

	Findings []protocol.Finding `json:"findings,omitempty"`
}

// known is a file that an earlier search stored.
type known struct {
	id uuid.UUID

	digest *string

	withheld *string

	version int

	state string

	// held is the size of the stored content.
	held int64
}

// place is the instance that an inventory describes.
type place struct {
	workspace uuid.UUID

	instance uuid.UUID

	application uuid.UUID

	environment uuid.UUID
}

// Accept stores an inventory of one of the agent's instances. An inventory that is older than the stored one, or that
// arrives again, changes nothing.
func (handler *Handler) Accept(
	ctx context.Context,
	agent uuid.UUID,
	workspace uuid.UUID,
	inventory protocol.Inventory,
) error {
	instance, err := uuid.Parse(inventory.InstanceID)

	if err != nil {
		return fault.Missing("instance")
	}

	source, err := uuid.Parse(inventory.ReleaseID)

	if err != nil {
		return fault.Missing("release")
	}

	spot := place{workspace: workspace, instance: instance}

	var detector *sensitive.Detector

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		spot, err = locate(ctx, tx, spot, agent, inventory.Placement, source)

		if err != nil {
			return err
		}

		detectors, err := detect(ctx, tx, workspace, []place{spot})

		detector = detectors[instance]

		return err
	})

	if err != nil {
		return err
	}

	// Examining megabytes of text takes a while, so nothing is locked meanwhile.
	findings, err := checkInventory(detector, &inventory)

	if err != nil {
		return err
	}

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		spot, err := locate(ctx, tx, spot, agent, inventory.Placement, source)

		if err != nil {
			return err
		}

		if handler.adopter != nil {
			if err := handler.adopter.ExpectFiles(ctx, tx, workspace, instance); err != nil {
				return err
			}
		}

		return handler.store(ctx, tx, spot, source, inventory, findings)
	})
}

// checkInventory refuses what no agent sends, and judges every file again, because the control plane decides what it
// stores.
func checkInventory(detector *sensitive.Detector, inventory *protocol.Inventory) ([]finding, error) {
	invalid := func(message string) error { return fault.Invalid("The inventory " + message + ".") }

	switch {
	case inventory.At.IsZero():
		return nil, invalid("has no time")
	case len(inventory.Candidates) > discovery.RowLimit:
		return nil, fault.Unprocessable("too_many_files", "An inventory holds at most 5,000 files.")
	case len(inventory.Folders) > folderLimit:
		return nil, invalid("lists too many folders")
	case inventory.Limit != "" && !slices.Contains(limits, inventory.Limit):
		return nil, invalid("names an unknown limit")
	case !inventory.Complete && inventory.Limit == "":
		return nil, invalid("is incomplete without naming a limit")
	}

	for _, folder := range inventory.Folders {
		if (folder.Path != "" && release.CheckPath(folder.Path) != nil) || folder.Files < 0 || folder.Bytes < 0 {
			return nil, invalid("lists an invalid folder")
		}
	}

	findings := make([]finding, 0, len(inventory.Candidates))
	seen := make(map[string]bool, len(inventory.Candidates))

	for _, candidate := range inventory.Candidates {
		if release.CheckPath(candidate.Path) != nil || seen[candidate.Path] {
			return nil, invalid("has an invalid or repeated path")
		}

		seen[candidate.Path] = true

		found, err := checkCandidate(detector, candidate)

		if err != nil {
			return nil, err
		}

		findings = append(findings, found)
	}

	return findings, nil
}

// checkCandidate withholds everything in which it finds a credential, because the agent should have replaced it.
func checkCandidate(detector *sensitive.Detector, candidate protocol.Candidate) (finding, error) {
	found := finding{path: candidate.Path, size: candidate.Size, modified: candidate.Modified}
	reason := discovery.Reason(candidate.Withheld)

	if candidate.Size < 0 || (candidate.Digest != "" && !digestPattern.MatchString(candidate.Digest)) {
		return found, fault.Invalid("The inventory describes a file incorrectly.")
	}

	// An agent that is newer than this server may know another reason. It is a reason all the same.
	if reason != "" && !slices.Contains(discovery.Reasons(), reason) {
		reason = discovery.Credentials
	}

	// Empty content is lost in transit, but its digest is not.
	if reason == "" && candidate.Content == nil && candidate.Digest == release.HashContent(nil) {
		candidate.Content = []byte{}
	}

	collected := reason == "" && candidate.Content != nil

	// The digest of content with credentials is keyed, and nobody but the agent can calculate it.
	if collected && (candidate.Digest == "" ||
		len(candidate.Findings) == 0 && release.HashContent(candidate.Content) != candidate.Digest) {
		return found, fault.Invalid("The inventory's content does not match its digest.")
	}

	if err := checkFindings(candidate); err != nil {
		return found, err
	}

	if collected {
		reason = discovery.Judge(candidate.Path, candidate.Content)
		found.content = candidate.Content
		found.credentials = candidate.Findings

		if reason == "" && len(detector.Inspect(candidate.Path, candidate.Content).Findings) > 0 {
			reason = discovery.Credentials
			candidate.Digest = ""
		}
	} else if _, protected := detector.Name(candidate.Path); protected && reason != discovery.World {
		reason = discovery.Credentials
	}

	if reason != "" {
		found.withheld = pointer(string(reason))
		found.content = nil
		found.credentials = nil
	}

	// The digest of a short secret would let somebody confirm a guess, and this server cannot tell whether it is keyed.
	if candidate.Digest != "" && reason != discovery.Credentials {
		found.digest = &candidate.Digest
	}

	return found, nil
}

// checkFindings refuses findings that do not describe the content beside them.
func checkFindings(candidate protocol.Candidate) error {
	invalid := fault.Invalid("The inventory describes a credential incorrectly.")

	if len(candidate.Findings) > findingLimit {
		return invalid
	}

	referred := map[string]bool{}

	if candidate.Content != nil && len(candidate.Findings) > 0 {
		for _, reference := range resolve.Scan(candidate.Content) {
			referred[reference.Name] = true
		}
	}

	for _, found := range candidate.Findings {
		size := len(found.Reference)

		for _, key := range found.Key {
			size += len(key)
		}

		known := slices.Contains(sensitive.Kinds(), found.Kind) &&
			slices.Contains(sensitive.Confidences(), found.Confidence)

		if !known || found.Line < 0 || size > describedLimit || len(found.Key) > patch.MaxDepth {
			return invalid
		}

		if candidate.Content != nil && !referred[found.Reference] {
			return invalid
		}
	}

	return nil
}

// locate confirms that the agent holds the instance, and that the release belongs to it. The instance cannot be placed
// elsewhere before the transaction ends.
func locate(
	ctx context.Context,
	tx pgx.Tx,
	spot place,
	agent uuid.UUID,
	placement int64,
	source uuid.UUID,
) (place, error) {
	const find = `
		SELECT application_id, environment_id, placement FROM instances
		WHERE workspace_id = $1 AND id = $2 AND agent_id = $3 AND removed_at IS NULL FOR SHARE`

	const confirm = `
		SELECT EXISTS (SELECT 1 FROM releases
			WHERE workspace_id = $1 AND id = $2 AND application_id = $3 AND environment_id = $4)`

	var current int64
	var belongs bool

	err := tx.QueryRow(ctx, find, spot.workspace, spot.instance, agent).
		Scan(&spot.application, &spot.environment, &current)

	if errors.Is(err, pgx.ErrNoRows) {
		return spot, fault.Missing("instance")
	}

	if err != nil {
		return spot, fmt.Errorf("read instance: %w", err)
	}

	if current != placement {
		return spot, fault.Conflict("placement_superseded", "The instance was placed again since.")
	}

	err = tx.QueryRow(ctx, confirm, spot.workspace, source, spot.application, spot.environment).Scan(&belongs)

	if err != nil {
		return spot, fmt.Errorf("read release: %w", err)
	}

	if !belongs {
		return spot, fault.Missing("release")
	}

	return spot, nil
}

func (handler *Handler) store(
	ctx context.Context,
	tx pgx.Tx,
	spot place,
	source uuid.UUID,
	inventory protocol.Inventory,
	findings []finding,
) error {
	const prepare = `
		INSERT INTO discovery_inventories (instance_id, workspace_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`

	const lock = `
		SELECT least($2::timestamptz, now()), searched_at IS NULL OR placement <> $3 OR searched_at < least($2, now()),
			searched_at IS NULL OR requested_at IS NOT NULL
		FROM discovery_inventories WHERE instance_id = $1 FOR UPDATE`

	const conclude = `
		UPDATE discovery_inventories SET searched_at = $2, placement = $3, release_id = $4, complete = $5, limited = $6,
			files = $7, folders = $8, requested_at = CASE WHEN $9 >= request THEN NULL ELSE requested_at END
		WHERE instance_id = $1`

	if _, err := tx.Exec(ctx, prepare, spot.instance, spot.workspace); err != nil {
		return fmt.Errorf("prepare search: %w", err)
	}

	var at time.Time
	var newer, awaited bool

	err := tx.QueryRow(ctx, lock, spot.instance, inventory.At, inventory.Placement).Scan(&at, &newer, &awaited)

	if err != nil {
		return fmt.Errorf("read search: %w", err)
	}

	if !newer {
		return nil
	}

	changed, dropped, err := handler.merge(ctx, tx, spot, source, at, inventory.Complete, findings)

	if err != nil {
		return err
	}

	if dropped != "" {
		inventory.Limit = dropped
		inventory.Complete = inventory.Complete && dropped == discovery.LimitContent
	}

	folders, err := json.Marshal(describeFolders(inventory, findings))

	if err != nil {
		return fmt.Errorf("encode folders: %w", err)
	}

	_, err = tx.Exec(
		ctx, conclude, spot.instance, at, inventory.Placement, source, inventory.Complete, pointer(inventory.Limit),
		len(findings), folders, inventory.Request,
	)

	if err != nil {
		return fmt.Errorf("store search: %w", err)
	}

	if !changed && !awaited {
		return nil
	}

	return events.Append(ctx, tx, events.Event{
		Workspace: spot.workspace, Type: "inventory.updated", Resource: spot.instance, Scope: spot.application,
		Environment: &spot.environment,
	})
}

// describeFolders keeps what the agent counted. An agent that named no folders still gets the largest contributors.
func describeFolders(inventory protocol.Inventory, findings []finding) []protocol.Folder {
	if len(inventory.Folders) > 0 {
		return inventory.Folders
	}

	totals := map[string]*protocol.Folder{}

	for _, found := range findings {
		name := path.Dir(found.path)

		if name == "." {
			name = ""
		}

		if totals[name] == nil {
			totals[name] = &protocol.Folder{Path: name}
		}

		totals[name].Files++
		totals[name].Bytes += found.size
	}

	folders := make([]protocol.Folder, 0, len(totals))

	for _, folder := range totals {
		folders = append(folders, *folder)
	}

	slices.SortFunc(folders, func(first, second protocol.Folder) int {
		return cmp.Or(
			cmp.Compare(second.Bytes, first.Bytes), cmp.Compare(second.Files, first.Files),
			strings.Compare(first.Path, second.Path),
		)
	})

	return folders[:min(len(folders), folderLimit)]
}

// merge brings the stored files up to date. It returns whether anything changed, and which limit left something out.
func (handler *Handler) merge(
	ctx context.Context,
	tx pgx.Tx,
	spot place,
	source uuid.UUID,
	at time.Time,
	complete bool,
	findings []finding,
) (bool, string, error) {
	stored, err := listKnown(ctx, tx, spot.instance)

	if err != nil {
		return false, "", err
	}

	owned, err := listOwned(ctx, tx, source)

	if err != nil {
		return false, "", err
	}

	// A release that owns a path decides about it, whatever a search that began earlier says.
	findings = slices.DeleteFunc(findings, func(found finding) bool { return owned[found.path] })

	reported := make(map[string]bool, len(findings))

	for _, found := range findings {
		reported[found.path] = true
	}

	var remaining int
	var held int64

	managed, gone := []uuid.UUID{}, []uuid.UUID{}

	for name, file := range stored {
		if reported[name] {
			continue
		}

		switch {
		case owned[name]:
			if file.state != "managed" {
				managed = append(managed, file.id)
			}
		case file.state == "gone":
		case complete:
			gone = append(gone, file.id)
		default:
			remaining++
			held += max(file.held, 0)
		}
	}

	limit := ""

	if allowed := max(storedLimit-remaining, 0); len(findings) > allowed {
		findings = findings[:allowed]
		limit = discovery.LimitStored
	}

	changed := len(managed)+len(gone) > 0

	for index := range findings {
		found := &findings[index]
		altered, err := handler.settle(ctx, tx, spot, found, stored[found.path], &held)

		if err != nil {
			return false, "", err
		}

		if found.content != nil && !found.keep && found.sealed.Ciphertext == nil && limit == "" {
			limit = discovery.LimitContent
		}

		changed = changed || altered
	}

	if err := retire(ctx, tx, managed, gone); err != nil {
		return false, "", err
	}

	return changed, limit, save(ctx, tx, spot, at, findings)
}

// settle gives a reported file its ID and seals its content unless the same content is stored already.
func (handler *Handler) settle(
	ctx context.Context,
	tx pgx.Tx,
	spot place,
	found *finding,
	earlier *known,
	held *int64,
) (bool, error) {
	if earlier == nil {
		id, err := uuid.NewV7()

		if err != nil {
			return false, fmt.Errorf("create file ID: %w", err)
		}

		found.id = id
	} else {
		found.id = earlier.id
		found.version = earlier.version
	}

	altered := earlier == nil || !equal(earlier.digest, found.digest) || !equal(earlier.withheld, found.withheld) ||
		earlier.state == "managed" || earlier.state == "gone"

	if found.content == nil {
		return altered, nil
	}

	size := int64(len(found.content))

	if *held+size > contentLimit {
		return altered, nil
	}

	*held += size

	// Empty content has an envelope as well, so the size alone does not tell whether there is one.
	// The same digest can come with other references, because the rules may have changed.
	if earlier != nil && earlier.held >= 0 && equal(earlier.digest, found.digest) && len(found.credentials) == 0 {
		found.keep = true

		return altered, nil
	}

	found.version++

	text, err := json.Marshal(collected{Content: string(found.content), Findings: found.credentials})

	if err != nil {
		return false, fmt.Errorf("encode discovered content: %w", err)
	}

	sealed, err := handler.vault.Seal(ctx, tx, Contents, spot.workspace, found.id, found.version, string(text))

	if err != nil {
		return false, fmt.Errorf("seal discovered content: %w", err)
	}

	found.sealed = sealed

	return true, nil
}

func listKnown(ctx context.Context, tx pgx.Tx, instance uuid.UUID) (map[string]*known, error) {
	const statement = `
		SELECT path, id, digest, withheld, version, state, CASE WHEN ciphertext IS NULL THEN -1 ELSE size END
		FROM discovery_files WHERE instance_id = $1 ORDER BY id FOR UPDATE`

	rows, err := tx.Query(ctx, statement, instance)

	if err != nil {
		return nil, fmt.Errorf("read stored files: %w", err)
	}

	defer rows.Close()

	stored := map[string]*known{}

	for rows.Next() {
		var name string
		var file known

		err := rows.Scan(&name, &file.id, &file.digest, &file.withheld, &file.version, &file.state, &file.held)

		if err != nil {
			return nil, fmt.Errorf("read stored files: %w", err)
		}

		stored[name] = &file
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read stored files: %w", err)
	}

	return stored, nil
}

func listOwned(ctx context.Context, tx pgx.Tx, source uuid.UUID) (map[string]bool, error) {
	const statement = `
		SELECT path FROM release_files WHERE release_id = $1
		UNION SELECT path FROM release_assets WHERE release_id = $1`

	rows, err := tx.Query(ctx, statement, source)

	if err != nil {
		return nil, fmt.Errorf("read released files: %w", err)
	}

	names, err := pgx.CollectRows(rows, pgx.RowTo[string])

	if err != nil {
		return nil, fmt.Errorf("read released files: %w", err)
	}

	owned := make(map[string]bool, len(names))

	for _, name := range names {
		owned[name] = true
	}

	return owned, nil
}

// retire marks files that a release owns or that no longer exist. Their content has no further use.
func retire(ctx context.Context, tx pgx.Tx, managed []uuid.UUID, gone []uuid.UUID) error {
	const statement = `
		UPDATE discovery_files SET managed = id = ANY ($1::uuid[]), gone = NOT id = ANY ($1::uuid[]), ciphertext = NULL,
			nonce = NULL, wrapped_key = NULL, key_nonce = NULL, key_id = NULL, expires_at = NULL,
			adoption = NULL, adoption_code = NULL, adoption_message = NULL, adoption_draft_id = NULL,
			draft_id = CASE WHEN id = ANY ($1::uuid[]) THEN draft_id END
		WHERE id = ANY ($1::uuid[] || $2::uuid[])`

	if len(managed)+len(gone) == 0 {
		return nil
	}

	if _, err := tx.Exec(ctx, statement, managed, gone); err != nil {
		return fmt.Errorf("retire discovered files: %w", err)
	}

	return nil
}

// save writes every reported file with one statement. A file that a release owned and gave up is a candidate again. Other
// content has to be adopted anew.
func save(ctx context.Context, tx pgx.Tx, spot place, at time.Time, findings []finding) error {
	statement := `
		INSERT INTO discovery_files AS f (id, workspace_id, instance_id, path, digest, size, modified_at, first_at,
			latest_at, withheld, version, ciphertext, nonce, wrapped_key, key_nonce, key_id, expires_at, dismissed)
		SELECT n.id, $1, $2, n.path, n.digest, n.size, n.modified, $3, $3, n.withheld, n.version, n.ciphertext, n.nonce,
			n.wrapped, n.binding, n.key, CASE WHEN n.ciphertext IS NOT NULL THEN now() + $4::interval END, n.path IN (
				SELECT o.path FROM instances i JOIN discovery_files o ON o.instance_id = i.id
				WHERE i.application_id = $18 AND i.environment_id = $19 AND o.dismissed
			)
		FROM unnest($5::uuid[], $6::text[], $7::text[], $8::bigint[], $9::timestamptz[], $10::text[], $11::integer[],
			$12::bytea[], $13::bytea[], $14::bytea[], $15::bytea[], $16::text[])
			AS n (id, path, digest, size, modified, withheld, version, ciphertext, nonce, wrapped, binding, key)
		ON CONFLICT (instance_id, path) DO UPDATE SET digest = excluded.digest, size = excluded.size,
			modified_at = excluded.modified_at, latest_at = excluded.latest_at, withheld = excluded.withheld,
			version = excluded.version, managed = false, gone = false,
			draft_id = CASE WHEN f.managed THEN NULL ELSE f.draft_id END,
			` + retainAdoption("adoption", "adoption_code", "adoption_message", "adoption_draft_id") + `,
			ciphertext = CASE WHEN f.id = ANY ($17::uuid[]) THEN f.ciphertext ELSE excluded.ciphertext END,
			nonce = CASE WHEN f.id = ANY ($17) THEN f.nonce ELSE excluded.nonce END,
			wrapped_key = CASE WHEN f.id = ANY ($17) THEN f.wrapped_key ELSE excluded.wrapped_key END,
			key_nonce = CASE WHEN f.id = ANY ($17) THEN f.key_nonce ELSE excluded.key_nonce END,
			key_id = CASE WHEN f.id = ANY ($17) THEN f.key_id ELSE excluded.key_id END,
			expires_at = CASE WHEN f.id = ANY ($17) THEN now() + $4::interval ELSE excluded.expires_at END`

	count := len(findings)

	if count == 0 {
		return nil
	}

	ids, names := make([]uuid.UUID, count), make([]string, count)
	digests, withheld, keys := make([]*string, count), make([]*string, count), make([]*string, count)
	sizes, versions := make([]int64, count), make([]int, count)
	times := make([]time.Time, count)
	ciphertexts, nonces := make([][]byte, count), make([][]byte, count)
	wrapped, bindings := make([][]byte, count), make([][]byte, count)
	kept := []uuid.UUID{}

	for index, found := range findings {
		ids[index] = found.id
		names[index] = found.path
		digests[index] = found.digest
		sizes[index] = found.size
		times[index] = found.modified
		withheld[index] = found.withheld
		versions[index] = found.version

		if found.keep {
			kept = append(kept, found.id)
		}

		if found.sealed.Ciphertext != nil {
			ciphertexts[index] = found.sealed.Ciphertext
			nonces[index] = found.sealed.Nonce
			wrapped[index] = found.sealed.Wrapped
			bindings[index] = found.sealed.Binding
			keys[index] = &found.sealed.KeyID
		}
	}

	_, err := tx.Exec(
		ctx, statement, spot.workspace, spot.instance, at, retention, ids, names, digests, sizes, times, withheld,
		versions, ciphertexts, nonces, wrapped, bindings, keys, kept, spot.application, spot.environment,
	)

	if err != nil {
		return fmt.Errorf("store discovered files: %w", err)
	}

	return nil
}

// retainAdoption returns assignments that keep columns of a file while the reason for what they say remains.
func retainAdoption(columns ...string) string {
	assignments := make([]string, len(columns))

	for index, column := range columns {
		assignments[index] = column + ` = CASE WHEN f.adoption_code = '` + CodeMany + `'
				OR (f.digest IS NOT DISTINCT FROM excluded.digest AND f.withheld IS NOT DISTINCT FROM excluded.withheld)
				THEN f.` + column + ` END`
	}

	return strings.Join(assignments, ", ")
}

func equal(first *string, second *string) bool {
	if first == nil || second == nil {
		return first == second
	}

	return *first == *second
}

// pointer returns nil for an empty text.
func pointer(text string) *string {
	if text == "" {
		return nil
	}

	return &text
}
