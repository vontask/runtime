package configuration

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
	"github.com/vontask/runtime/internal/template"
)

// batchLimit bounds the file bytes held while resolving many targets. One target may exceed it alone.
const batchLimit = 64 << 20

// layerKey identifies the entries of one scope. A nil environment means the general layer.
type layerKey struct {
	scope uuid.UUID

	environment uuid.UUID
}

// slotKey is what a draft's change conflicts on. Files, assets, patches, and exclusions share a family.
type slotKey struct {
	layer layerKey

	family string

	path string
}

type scope struct {
	kind generated.ScopeKind

	slug string

	lineage []uuid.UUID

	// archive is the scope whose archiving covers this one, or zero while it is in use.
	archive uuid.UUID
}

// hierarchy holds the scopes of one revision by ID.
type hierarchy map[uuid.UUID]scope

// region selects part of a hierarchy: every scope beneath the subtrees, and the ancestors of those and of the places.
type region struct {
	subtrees []uuid.UUID

	places []uuid.UUID
}

// target is one application in one environment. A partial target is a scope without applications or a workspace without
// environments. Only overrides of mandatory entries are meaningful there, because lower layers are missing.
type target struct {
	scope uuid.UUID

	environment uuid.UUID

	partial bool
}

// snapshot holds every entry that can reach the scopes in its tree, read with a fixed number of queries however many
// entries and applications there are. File bytes are read later, in batches.
type snapshot struct {
	workspace uuid.UUID

	revision int64

	tree hierarchy

	// former is the hierarchy that the published layers apply to. It is the same tree unless a scope is about to move.
	former hierarchy

	published map[layerKey][]record

	// drafted replaces published where a draft applies. It shares every layer the draft leaves alone.
	drafted map[layerKey][]record

	origins map[string]record

	// supplied holds file contents that are not stored yet, by digest.
	supplied map[string][]byte

	// templates holds the pinned template versions. It is nil until the first resolution needs them.
	templates map[template.Reference]template.Definition

	// bindings holds the entries that datastore bindings add to a scope's layer. They are read at the current binding
	// state and pin exact output versions, so a release never resolves a newer value on its own.
	bindings map[layerKey][]resolve.Entry
}

// resolution is what one target resolves to.
type resolution struct {
	result resolve.Result

	violations []resolve.Violation
}

// loadTree reads the hierarchy as it was at a revision. Slugs, kinds, and archiving are always the present ones: a slug
// only labels provenance and messages, a kind never changes, and archiving decides only what must resolve now. A scope created later appears where it was created, which has no
// effect on what the revision resolves to for any other scope.
func loadTree(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	revision int64,
	covered region,
) (hierarchy, error) {
	// The stored lineages are those of the latest revision. Checking for later moves in the same statement keeps both
	// parts consistent while another transaction moves something.
	const present = `
		SELECT id, kind, slug, lineage, coalesce(archive_id, '00000000-0000-0000-0000-000000000000') FROM scopes
		WHERE workspace_id = $1 AND (lineage && $3 OR id IN (
			SELECT unnest(seed.lineage) FROM scopes seed WHERE seed.workspace_id = $1 AND seed.id = ANY ($3 || $4)
		)) AND NOT EXISTS (SELECT 1 FROM scope_moves WHERE workspace_id = $1 AND revision > $2)`

	const past = `
		WITH RECURSIVE former AS (
			SELECT DISTINCT ON (scope_id) scope_id, former_id FROM scope_moves
			WHERE workspace_id = $1 AND revision > $2 ORDER BY scope_id, revision
		), homes AS MATERIALIZED (
			SELECT s.id, s.kind, s.slug, coalesce(f.former_id, s.parent_id) AS parent_id,
				coalesce(s.archive_id, '00000000-0000-0000-0000-000000000000') AS archive_id
			FROM scopes s LEFT JOIN former f ON f.scope_id = s.id WHERE s.workspace_id = $1
		), tree AS (
			SELECT id, kind, slug, ARRAY[id] AS lineage, archive_id FROM homes WHERE parent_id IS NULL
			UNION ALL
			SELECT h.id, h.kind, h.slug, t.lineage || h.id, h.archive_id FROM tree t JOIN homes h ON h.parent_id = t.id
		)
		SELECT id, kind, slug, lineage, archive_id FROM tree
		WHERE lineage && $3 OR id IN (SELECT unnest(seed.lineage) FROM tree seed WHERE seed.id = ANY ($3 || $4))`

	// A nil list would be sent as null, which matches nothing.
	subtrees, places := append([]uuid.UUID{}, covered.subtrees...), append([]uuid.UUID{}, covered.places...)

	for _, statement := range []string{present, past} {
		tree, err := queryTree(ctx, source, statement, workspace, revision, subtrees, places)

		if err != nil || len(tree) > 0 {
			return tree, err
		}
	}

	return hierarchy{}, nil
}

func queryTree(ctx context.Context, source database.Source, statement string, arguments ...any) (hierarchy, error) {
	rows, err := source.Query(ctx, statement, arguments...)

	if err != nil {
		return nil, fmt.Errorf("read scope tree: %w", err)
	}

	var id uuid.UUID
	var item scope

	tree := hierarchy{}

	_, err = pgx.ForEachRow(rows, []any{&id, &item.kind, &item.slug, &item.lineage, &item.archive}, func() error {
		item.lineage = slices.Clone(item.lineage)
		tree[id] = item

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("read scope tree: %w", err)
	}

	return tree, nil
}

func loadSnapshot(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	revision int64,
	tree hierarchy,
	environments []uuid.UUID,
) (*snapshot, error) {
	statement := `
		SELECT ` + entryColumns + ` FROM` + entrySources(2) + `
		WHERE e.workspace_id = $1 AND e.scope_id = ANY ($3)
			AND (e.environment_id IS NULL OR e.environment_id = ANY ($4)) AND NOT x.deleted`

	scopes := slices.Collect(maps.Keys(tree))
	records, err := queryRecords(ctx, source, statement, workspace, revision, scopes, environments)

	if err != nil {
		return nil, err
	}

	loaded := &snapshot{
		workspace: workspace,
		revision:  revision,
		tree:      tree,
		former:    tree,
		published: map[layerKey][]record{},
		origins:   make(map[string]record, len(records)),
	}

	for _, found := range records {
		key := found.layerKey()

		loaded.published[key] = append(loaded.published[key], found)
		loaded.origins[found.sourceID()] = found
	}

	loaded.drafted = loaded.published

	if err := loaded.loadBindings(ctx, source, scopes, environments); err != nil {
		return nil, err
	}

	return loaded, nil
}

// loadBindings reads the datastore bindings that reach the loaded scopes. Each binding contributes a synthetic
// variable and, for a file item, a template file that refers to that variable.
func (snapshot *snapshot) loadBindings(
	ctx context.Context,
	source database.Source,
	scopes []uuid.UUID,
	environments []uuid.UUID,
) error {
	const statement = `
		SELECT b.id, b.scope_id, b.environment_id, i.output_name, i.kind, i.path, i.source, i.literal,
			i.secret_id, i.secret_version
		FROM datastore_bindings b
		JOIN datastore_binding_items i ON i.workspace_id = b.workspace_id AND i.binding_id = b.id
		WHERE b.workspace_id = $1 AND b.scope_id = ANY ($2)
			AND (b.environment_id IS NULL OR b.environment_id = ANY ($3))
		ORDER BY b.scope_id, b.environment_id NULLS FIRST, b.id, i.output_name, i.kind, i.path`

	snapshot.bindings = map[layerKey][]resolve.Entry{}

	// A rollback below the datastores migration leaves no bindings to apply while revisions still resolve.
	var present bool

	if err := source.QueryRow(ctx, "SELECT to_regclass('datastore_bindings') IS NOT NULL").Scan(&present); err != nil {
		return fmt.Errorf("check datastore bindings table: %w", err)
	}

	if !present {
		return nil
	}

	rows, err := source.Query(ctx, statement, snapshot.workspace, scopes, environments)

	if err != nil {
		return fmt.Errorf("read datastore bindings: %w", err)
	}

	var bindingID, scopeID uuid.UUID
	var environmentID, secretID *uuid.UUID
	var outputName, kind, path, source_ string
	var literal sql.NullString
	var secretVersion sql.NullInt32

	_, err = pgx.ForEachRow(rows, []any{
		&bindingID, &scopeID, &environmentID, &outputName, &kind, &path, &source_, &literal, &secretID, &secretVersion,
	}, func() error {
		key := layerKey{scope: scopeID}

		if environmentID != nil {
			key.environment = *environmentID
		}

		variable := path

		if kind == "file" {
			variable = "datastore." + bindingID.String() + "." + outputName
		}

		entry := resolve.Entry{
			ID:   "datastore:" + bindingID.String() + ":" + outputName + ":" + kind,
			Kind: resolve.KindVariable, Path: variable,
		}

		if source_ == "secret" && secretID != nil && secretVersion.Valid {
			entry.Secret = &release.Secret{ID: secretID.String(), Version: int(secretVersion.Int32)}
		} else if literal.Valid {
			value := literal.String
			entry.Literal = &value
		}

		snapshot.bindings[key] = append(snapshot.bindings[key], entry)

		if kind == "file" {
			snapshot.bindings[key] = append(snapshot.bindings[key], resolve.Entry{
				ID:   "datastore:" + bindingID.String() + ":" + outputName + ":" + kind + ":file",
				Kind: resolve.KindFile, Path: path, Content: []byte("${" + variable + "}"), Template: true,
			})
		}

		return nil
	})

	if err != nil {
		return fmt.Errorf("read datastore bindings: %w", err)
	}

	return nil
}

// applyDraft overlays changes without altering the published layers.
func (snapshot *snapshot) applyDraft(changes []record) {
	replaced := map[layerKey]map[slotKey]record{}

	for _, change := range changes {
		key := change.layerKey()

		if replaced[key] == nil {
			replaced[key] = map[slotKey]record{}
		}

		replaced[key][change.slotKey()] = change
		snapshot.origins[change.sourceID()] = change
	}

	snapshot.drafted = maps.Clone(snapshot.published)

	for key, slots := range replaced {
		layer := []record{}

		for _, found := range snapshot.published[key] {
			if _, ok := slots[found.slotKey()]; !ok {
				layer = append(layer, found)
			}
		}

		for _, change := range slots {
			if !change.deleted {
				layer = append(layer, change)
			}
		}

		snapshot.drafted[key] = layer
	}
}

// findPublished returns the live entry that a change replaces.
func (snapshot *snapshot) findPublished(change record) (record, bool) {
	slot := change.slotKey()

	for _, found := range snapshot.published[slot.layer] {
		if found.slotKey() == slot {
			return found, true
		}
	}

	return record{}, false
}

// scopePath returns the readable path that the API shows, which is empty for the root.
func (tree hierarchy) scopePath(id uuid.UUID) string {
	lineage := tree[id].lineage

	if len(lineage) == 0 {
		return ""
	}

	slugs := make([]string, 0, len(lineage))

	for _, ancestor := range lineage[1:] {
		slugs = append(slugs, tree[ancestor].slug)
	}

	return strings.Join(slugs, "/")
}

// layerKeys lists a target's layers from least to most specific.
func (tree hierarchy) layerKeys(target target) []layerKey {
	lineage := tree[target.scope].lineage
	keys := make([]layerKey, 0, 2*len(lineage))

	for _, ancestor := range lineage {
		keys = append(keys, layerKey{scope: ancestor})

		if target.environment != uuid.Nil {
			keys = append(keys, layerKey{scope: ancestor, environment: target.environment})
		}
	}

	return keys
}

// sameLineages reports whether two hierarchies hold the same scopes in the same places, archived alike.
func (tree hierarchy) sameLineages(other hierarchy) bool {
	return maps.EqualFunc(tree, other, func(left scope, right scope) bool {
		return left.archive == right.archive && slices.Equal(left.lineage, right.lineage)
	})
}

// resolveTargets resolves each target with and without the draft or move. Visit runs concurrently and receives each index
// once. A caller with many targets must not keep a resolution, which would keep its content in memory.
func (snapshot *snapshot) resolveTargets(
	ctx context.Context,
	source database.Source,
	targets []target,
	visit func(index int, before resolution, after resolution),
) error {
	if err := snapshot.loadTemplates(ctx, source); err != nil {
		return err
	}

	content := map[string][]byte{}

	maps.Copy(content, snapshot.supplied)

	for start := 0; start < len(targets); {
		wanted, end := snapshot.selectBatch(targets, start)

		if err := loadContent(ctx, source, snapshot.workspace, wanted, content); err != nil {
			return err
		}

		published := snapshot.former.buildLayers(snapshot.published, targets[start:end], content)
		drafted := snapshot.tree.buildLayers(snapshot.drafted, targets[start:end], content)

		var workers sync.WaitGroup

		slots := make(chan struct{}, runtime.GOMAXPROCS(0))

		for index := start; index < end && ctx.Err() == nil; index++ {
			slots <- struct{}{}

			workers.Go(func() {
				defer func() {
					<-slots
				}()

				before := snapshot.resolveTarget(snapshot.former, targets[index], published)
				after := snapshot.resolveTarget(snapshot.tree, targets[index], drafted)

				visit(index, before, after)
			})
		}

		workers.Wait()

		if err := ctx.Err(); err != nil {
			return err
		}

		start = end
	}

	return nil
}

// selectBatch returns the file digests that a run of targets needs, stopping before they exceed the limit.
func (snapshot *snapshot) selectBatch(targets []target, start int) (map[string]bool, int) {
	var total int64

	wanted := map[string]bool{}
	counted := map[layerKey]bool{}

	for index := start; index < len(targets); index++ {
		added := map[string]int64{}
		fresh := []layerKey{}

		keys := append(snapshot.former.layerKeys(targets[index]), snapshot.tree.layerKeys(targets[index])...)

		for _, key := range keys {
			if counted[key] || slices.Contains(fresh, key) {
				continue
			}

			fresh = append(fresh, key)

			for _, layers := range []map[layerKey][]record{snapshot.published, snapshot.drafted} {
				for _, found := range layers[key] {
					if found.digest != nil && !wanted[*found.digest] {
						added[*found.digest] = *found.size
					}
				}
			}
		}

		for _, size := range added {
			total += size
		}

		if index > start && total > batchLimit {
			return wanted, index
		}

		for digest := range added {
			wanted[digest] = true
		}

		for _, key := range fresh {
			counted[key] = true
		}
	}

	return wanted, len(targets)
}

// loadContent makes content hold exactly the wanted blobs, keeping those an earlier batch already read.
func loadContent(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	wanted map[string]bool,
	content map[string][]byte,
) error {
	const statement = "SELECT digest, content FROM blobs WHERE workspace_id = $1 AND digest = ANY ($2)"

	maps.DeleteFunc(content, func(digest string, _ []byte) bool {
		return !wanted[digest]
	})

	missing := []string{}

	for digest := range wanted {
		if _, ok := content[digest]; !ok {
			missing = append(missing, digest)
		}
	}

	if len(missing) == 0 {
		return nil
	}

	rows, err := source.Query(ctx, statement, workspace, missing)

	if err != nil {
		return fmt.Errorf("read file contents: %w", err)
	}

	var digest string
	var file []byte

	_, err = pgx.ForEachRow(rows, []any{&digest, &file}, func() error {
		if release.HashContent(file) != digest {
			return fmt.Errorf("the stored content of %s is damaged", digest)
		}

		content[digest] = file

		return nil
	})

	if err != nil {
		return fmt.Errorf("read file contents: %w", err)
	}

	if len(content) != len(wanted) {
		return fmt.Errorf("%d referenced files have no stored content", len(wanted)-len(content))
	}

	return nil
}

// buildLayers converts each layer once, so targets that inherit it share the result.
func (tree hierarchy) buildLayers(
	layers map[layerKey][]record,
	targets []target,
	content map[string][]byte,
) map[layerKey]resolve.Layer {
	built := map[layerKey]resolve.Layer{}

	for _, target := range targets {
		for _, key := range tree.layerKeys(target) {
			if _, ok := built[key]; ok || len(layers[key]) == 0 {
				continue
			}

			layer := resolve.Layer{
				ScopeID:     key.scope.String(),
				ScopePath:   tree.scopePath(key.scope),
				Environment: key.environment != uuid.Nil,
				Entries:     make([]resolve.Entry, 0, len(layers[key])),
			}

			for _, found := range layers[key] {
				layer.Entries = append(layer.Entries, found.resolverEntry(content))
			}

			built[key] = layer
		}
	}

	return built
}

func (snapshot *snapshot) resolveTarget(
	tree hierarchy,
	target target,
	layers map[layerKey]resolve.Layer,
) resolution {
	input := resolve.Input{Chain: renderIDs(tree[target.scope].lineage), Templates: snapshot.templates}

	keys := tree.layerKeys(target)

	for _, key := range keys {
		if layer, ok := layers[key]; ok {
			input.Layers = append(input.Layers, layer)
		}
	}

	for _, key := range keys {
		if entries := snapshot.bindings[key]; len(entries) > 0 {
			input.Layers = append(input.Layers, resolve.Layer{
				ScopeID: key.scope.String(), ScopePath: tree.scopePath(key.scope),
				Environment: key.environment != uuid.Nil, Entries: entries,
			})
		}
	}

	result, violations := resolve.Resolve(input)

	if target.partial {
		violations = slices.DeleteFunc(violations, func(violation resolve.Violation) bool {
			return violation.Code != resolve.CodeMandatory
		})
	}

	return resolution{result: result, violations: violations}
}

func (record record) layerKey() layerKey {
	key := layerKey{scope: record.scope}

	if record.environment != nil {
		key.environment = *record.environment
	}

	return key
}

func (record record) slotKey() slotKey {
	return slotKey{layer: record.layerKey(), family: record.keyFamily(), path: record.path}
}

// sourceID identifies the version to the resolver. Draft and published versions of one entry differ.
func (record record) sourceID() string {
	if record.change != nil {
		return record.change.String()
	}

	return record.entry.String()
}

func (record record) resolverEntry(content map[string][]byte) resolve.Entry {
	entry := resolve.Entry{
		ID:         record.sourceID(),
		Kind:       resolve.Kind(record.kind),
		Path:       record.path,
		Executable: record.executable,
		Template:   record.template,
		Literal:    record.literal,
		Include:    renderIDs(record.include),
		Exclude:    renderIDs(record.exclude),
		Mandatory:  record.mandatory,
	}

	if record.revision != nil {
		entry.Revision = *record.revision
	}

	switch record.kind {
	case generated.EntryKindFile:
		// Loading the content checked the digest. Hashing it for every target that inherits the file would dominate
		// the time a large preview or move takes.
		entry.Content = content[*record.digest]
		entry.Verified = *record.digest
	case generated.EntryKindPatch:
		entry.Content = record.patch
	case generated.EntryKindWorkload:
		entry.Content = record.workload
	case generated.EntryKindVariable:
		entry.Secret = record.exactSecret()

		if record.conversion != nil {
			record.convertEntry(&entry)
		}
	case generated.EntryKindAsset:
		asset := record.asset

		entry.Asset = &resolve.Asset{
			ID: asset.id.String(), Version: *asset.version, Digest: *asset.digest, Size: *asset.size,
		}
	}

	return entry
}

// exactSecret pins the newest version when the entry names none.
func (record record) exactSecret() *release.Secret {
	if record.secret == nil {
		return nil
	}

	exact := &release.Secret{ID: record.secret.String(), Version: 1}

	if record.latest != nil {
		// A secret that only its draft can see gets its first version by the publication.
		exact.Version = max(1, *record.latest)
	}

	if record.version != nil {
		exact.Version = *record.version
	}

	return exact
}

func renderIDs(ids []uuid.UUID) []string {
	rendered := make([]string, len(ids))

	for index, id := range ids {
		rendered[index] = id.String()
	}

	return rendered
}
