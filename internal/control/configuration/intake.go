package configuration

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/intake"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/sensitive"
)

const (
	// allowancePermission is needed where an entry is held to keep a value readable that looks like a credential.
	allowancePermission = access.SecretDeclassify

	// inspectionLimit bounds the files in bytes that are held in memory while a draft is examined.
	inspectionLimit = 32 << 20
)

// submission is what accompanies a change on its way into a draft.
type submission struct {
	// content holds the bytes of a file.
	content []byte

	// inherit keeps the template setting of the patch that this one replaces.
	inherit bool

	choice intake.Choice
}

// examination is a change after every decision about its content was carried out.
type examination struct {
	change record

	content []byte

	verdict intake.Verdict

	// held names the secret that took each extracted value, by the ID of the finding.
	held map[string]extraction
}

type extraction struct {
	secret uuid.UUID

	name string
}

// describe returns what the caller learns. Written holds the change itself and the variables that were added with it.
func (examination examination) describe(written []record) *generated.CredentialReport {
	report := &generated.CredentialReport{
		Warnings:  intake.Attribute(intake.Present(examination.verdict.Warnings), *written[0].change),
		Extracted: []generated.CredentialExtraction{},
	}

	for _, place := range examination.verdict.Extracted {
		held := examination.held[place.ID]
		shown := generated.CredentialExtraction{ID: place.ID, SecretID: held.secret, Name: held.name}

		for _, change := range written {
			if change.secret != nil && *change.secret == held.secret {
				shown.ChangeID = change.change
			}
		}

		report.Extracted = append(report.Extracted, shown)
	}

	return report
}

// subject returns the content that people entered, or false for a version without any. Content holds a file's bytes.
func (record record) subject(content []byte) (intake.Subject, bool) {
	subject := intake.Subject{Kind: intake.Kind(record.kind), Path: record.path, Template: record.template}

	switch {
	case record.deleted:
		return subject, false
	case record.kind == generated.EntryKindFile:
		subject.Content = content
	case record.kind == generated.EntryKindPatch:
		subject.Content = record.patch
	case record.kind == generated.EntryKindWorkload:
		subject.Content = record.workload
	case record.literal != nil:
		subject.Content = []byte(*record.literal)
	default:
		return subject, false
	}

	return subject, true
}

// examineChange applies decisions to the credentials in a change. It refuses the change while one needs a decision, and
// returns the variables that have to join the draft for the values it extracted.
func (handler *Handler) examineChange(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	draft uuid.UUID,
	change record,
	given submission,
) (examination, []record, error) {
	examined := examination{change: change, content: given.content, held: map[string]extraction{}}

	if _, readable := change.subject(given.content); !readable {
		return examined, nil, nil
	}

	earlier, err := findEarlier(ctx, tx, workspace, draft, change)

	if err != nil {
		return examined, nil, err
	}

	if change.kind == generated.EntryKindPatch && given.inherit {
		change.template = len(earlier) > 0 && earlier[0].kind == change.kind && earlier[0].template
		examined.change = change
	}

	location := intake.Locate(change.scope, change.environment)
	policy, err := intake.Resolve(ctx, handler.policies, tx, workspace, location)

	if err != nil {
		return examined, nil, err
	}

	detector := sensitive.NewDetector(policy.Rules)
	memory, err := recall(ctx, tx, workspace, detector, earlier)

	if err != nil {
		return examined, nil, err
	}

	if _, entrusted := entrusted(ctx); entrusted {
		if err := recallPublished(ctx, tx, workspace, detector, change, memory); err != nil {
			return examined, nil, err
		}
	}

	subject, _ := change.subject(given.content)
	examined.verdict, err = given.choice.Settle(policy, memory, subject.Examine(detector))

	if err != nil {
		return examined, nil, err
	}

	if err := examined.verdict.Refuse(); err != nil {
		return examined, nil, err
	}

	if err := recordDecisions(ctx, tx, workspace, draft, change, examined.verdict); err != nil {
		return examined, nil, err
	}

	added, err := handler.extractValues(ctx, tx, workspace, draft, &examined, earlier)

	if err != nil {
		return examined, nil, err
	}

	stored, _ := examined.change.subject(examined.content)
	examined.change.allowed = examined.verdict.Accept(detector, stored)

	return examined, added, nil
}

// findEarlier returns the versions that a change replaces: the one in the draft first, then the published one.
func findEarlier(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	draft uuid.UUID,
	change record,
) ([]record, error) {
	const drafted = `
		SELECT ` + changeColumns + ` FROM` + changeSources + `
		WHERE x.workspace_id = $1 AND x.draft_id = $2 AND x.scope_id = $3 AND x.environment_id IS NOT DISTINCT FROM $4
			AND x.family = $5 AND x.path = $6 AND NOT x.deleted`

	published := `
		SELECT ` + entryColumns + ` FROM` + entrySources(2) + `
		WHERE e.workspace_id = $1 AND e.scope_id = $3 AND e.environment_id IS NOT DISTINCT FROM $4 AND e.family = $5
			AND e.path = $6 AND NOT x.deleted`

	place := []any{change.scope, change.environment, change.keyFamily(), change.path}
	found, err := queryRecords(ctx, source, drafted, append([]any{workspace, draft}, place...)...)

	if err != nil {
		return nil, err
	}

	live, err := queryRecords(ctx, source, published, append([]any{workspace, int64(math.MaxInt64)}, place...)...)

	return append(found, live...), err
}

// recall collects the values that earlier versions of an entry were allowed to hold.
func recall(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	detector *sensitive.Detector,
	earlier []record,
) (intake.Memory, error) {
	memory := intake.Memory{}

	for _, version := range earlier {
		if len(version.allowed) == 0 {
			continue
		}

		var content []byte

		if version.digest != nil {
			var err error

			content, err = ReadBlob(ctx, source, workspace, *version.digest)

			if err != nil {
				return nil, err
			}
		}

		if subject, readable := version.subject(content); readable {
			memory.Recall(detector, subject, version.allowed)
		}
	}

	return memory, nil
}

// recallPublished adds the credentials that published versions of the file already show in plain text, at the entry's
// scope or above it. Loop has to be able to repeat them, because it decides about changes and not about what was there.
func recallPublished(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	detector *sensitive.Detector,
	change record,
	memory intake.Memory,
) error {
	statement := `
		SELECT ` + entryColumns + ` FROM` + entrySources(2) + `
		JOIN scopes place ON place.id = $3
		WHERE e.workspace_id = $1 AND e.scope_id = ANY (place.lineage) AND e.family = $4 AND e.path = $5
			AND (e.environment_id IS NULL OR e.environment_id IS NOT DISTINCT FROM $6) AND NOT x.deleted`

	published, err := queryRecords(
		ctx, source, statement, workspace, int64(math.MaxInt64), change.scope, change.keyFamily(), change.path,
		change.environment,
	)

	if err != nil {
		return err
	}

	for _, version := range published {
		var content []byte

		if version.digest != nil {
			content, err = ReadBlob(ctx, source, workspace, *version.digest)

			if err != nil {
				return err
			}
		}

		subject, readable := version.subject(content)

		if !readable {
			continue
		}

		for _, place := range subject.Examine(detector) {
			memory.Learn(place)
		}
	}

	return nil
}

// recordDecisions checks who may decide, and records what they allowed. The vault records the secrets it creates.
func recordDecisions(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	draft uuid.UUID,
	change record,
	verdict intake.Verdict,
) error {
	request := access.Request{
		Workspace: workspace, Permission: protectionPermission, Scope: change.scope, Environment: change.environment,
	}

	if len(verdict.Extracted) > 0 {
		if err := access.Require(ctx, tx, request); err != nil {
			return err
		}
	}

	if len(verdict.Allowed) == 0 {
		return nil
	}

	request.Permission = allowancePermission

	if err := access.Require(ctx, tx, request); err != nil {
		return err
	}

	return audit.Write(ctx, tx, audit.Record{
		Workspace:   workspace,
		Action:      "credential.allowed",
		Kind:        "draft",
		Resource:    draft,
		Scope:       change.scope,
		Environment: change.environment,
		Details: map[string]any{
			"kind": change.kind, "path": change.path, "count": len(verdict.Allowed),
			"findings": intake.Describe(verdict.Allowed),
		},
	})
}

// extractValues stores the chosen values as secrets and puts references in their place. A variable refers to its secret
// directly. Everything else gets a variable for each value, in the same draft.
func (handler *Handler) extractValues(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	draft uuid.UUID,
	examined *examination,
	earlier []record,
) ([]record, error) {
	places := examined.verdict.Extracted

	if len(places) == 0 {
		return nil, nil
	}

	var added []record

	change := &examined.change
	names := make(map[string]string, len(places))
	known := make(map[string]extraction, len(places))

	for _, place := range places {
		held, repeated := known[place.Secret()]

		if repeated {
			names[place.ID], examined.held[place.ID] = held.name, held

			continue
		}

		wanted := record{
			scope: change.scope, environment: change.environment, kind: generated.EntryKindVariable,
			path: place.Reference, include: change.include, exclude: change.exclude,
		}

		if change.kind == generated.EntryKindVariable {
			wanted.path = change.path
		} else {
			var err error

			earlier, err = findEarlier(ctx, tx, workspace, draft, wanted)

			if err != nil {
				return nil, err
			}
		}

		current, err := handler.matchSecret(ctx, tx, workspace, wanted, place, earlier)

		if err != nil {
			return nil, err
		}

		if current != nil {
			wanted.secret, wanted.version = current.secret, current.version
			held = extraction{secret: *current.secret, name: wanted.path}
		} else {
			name, err := chooseName(ctx, tx, workspace, *change, wanted.path)

			if err != nil {
				return nil, err
			}

			secret, err := handler.vault.Deposit(ctx, tx, workspace, generated.SecretCreate{
				ScopeID: change.scope, EnvironmentID: change.environment, Name: name, Value: place.Secret(),
			})

			if err != nil {
				return nil, err
			}

			wanted.secret = &secret.ID

			if change.kind != generated.EntryKindVariable {
				wanted.path = name
				added = append(added, wanted)
			}

			held = extraction{secret: secret.ID, name: wanted.path}
		}

		if change.kind == generated.EntryKindVariable {
			change.literal, change.secret, change.version = nil, wanted.secret, wanted.version
		}

		names[place.ID], examined.held[place.ID], known[place.Secret()] = held.name, held, held
	}

	if change.kind == generated.EntryKindVariable {
		return nil, nil
	}

	return added, examined.replace(names)
}

// replace writes the references into the content, which then has to pass the checks of any other content again.
func (examination *examination) replace(names map[string]string) error {
	change := &examination.change
	subject, _ := change.subject(examination.content)
	content, err := subject.Replace(examination.verdict.Extracted, names)

	if err != nil {
		return err
	}

	switch change.kind {
	case generated.EntryKindFile:
		if len(content) > fileLimit {
			return refuseSize()
		}

		digest := release.HashContent(content)

		examination.content = content
		change.digest, change.template = &digest, true
	case generated.EntryKindPatch:
		change.patch, change.template = content, true

		return checkPatch(change.path, content)
	case generated.EntryKindWorkload:
		change.workload = content

		return checkWorkload(content)
	}

	return nil
}

// matchSecret returns an earlier variable that already refers to a secret with exactly this value, so that entering the
// same content repeatedly creates one secret. The answer would let the caller test guesses, so it is only given to
// somebody who may read the value.
func (handler *Handler) matchSecret(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	wanted record,
	place intake.Place,
	earlier []record,
) (*record, error) {
	statement := `
		SELECT coalesce($3, n.latest_version) FROM secrets n WHERE n.workspace_id = $1 AND n.id = $2 AND ` +
		access.ScopedClause(ctx, "n.scope_id", "n.environment_id", 4)

	if len(earlier) == 0 || earlier[0].secret == nil || earlier[0].conversion != nil ||
		!slices.Equal(earlier[0].include, wanted.include) || !slices.Equal(earlier[0].exclude, wanted.exclude) {
		return nil, nil
	}

	var version int

	found := earlier[0]
	subject, roles := access.Subject(ctx), access.Allowed(ctx, access.SecretReveal)
	err := tx.QueryRow(ctx, statement, workspace, *found.secret, found.version, subject, roles).Scan(&version)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read secret: %w", err)
	}

	reference := release.Secret{ID: found.secret.String(), Version: version}
	values, err := handler.vault.Open(ctx, tx, workspace, []release.Secret{reference})

	if err != nil {
		return nil, err
	}

	if values[reference] != place.Secret() {
		return nil, nil
	}

	return &found, nil
}

// chooseName returns the proposed name, or one derived from it when something already uses that. A variable that exists
// anywhere above or beneath the place is never taken over.
func chooseName(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	change record,
	proposed string,
) (string, error) {
	const statement = `
		SELECT EXISTS (
			SELECT 1 FROM secrets n
			WHERE n.workspace_id = $1 AND n.scope_id = $2 AND n.environment_id IS NOT DISTINCT FROM $3 AND n.name = $4
		) OR ($5 AND (EXISTS (
			SELECT 1 FROM entries e JOIN scopes held ON held.id = e.scope_id, scopes place
			WHERE place.id = $2 AND e.workspace_id = $1 AND e.family = 'variable' AND e.path = $4
				AND (held.id = ANY (place.lineage) OR place.id = ANY (held.lineage))
		) OR EXISTS (
			SELECT 1 FROM draft_changes c JOIN drafts d ON d.id = c.draft_id AND d.state IN ('open', 'submitted')
			JOIN scopes held ON held.id = c.scope_id, scopes place
			WHERE place.id = $2 AND c.workspace_id = $1 AND c.family = 'variable' AND c.path = $4
				AND (held.id = ANY (place.lineage) OR place.id = ANY (held.lineage))
		)))`

	const attempts = 1000

	// A literal that becomes a secret keeps its variable, so only the name of the secret has to be free.
	defines := change.kind != generated.EntryKindVariable

	for count := range attempts {
		name := proposed

		if count > 0 {
			place := strings.Join([]string{change.path, proposed, strconv.Itoa(count)}, "\x00")
			name += "-" + release.HashContent([]byte(place))[:8]
		}

		var taken bool

		row := tx.QueryRow(ctx, statement, workspace, change.scope, change.environment, name, defines)

		if err := row.Scan(&taken); err != nil {
			return "", fmt.Errorf("read names: %w", err)
		}

		if !taken {
			return name, nil
		}
	}

	return "", fault.Conflict(
		"secret_exists", "Too many secrets already share this name in this application, group, or workspace and environment.",
	)
}

// examineDraft examines a draft again, because rules may have changed since its content was entered. It returns the
// findings that need a decision.
func (handler *Handler) examineDraft(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	changes []record,
) ([]generated.CredentialFinding, error) {
	policies, err := handler.resolvePolicies(ctx, source, workspace, changes)

	if err != nil {
		return nil, err
	}

	findings := []generated.CredentialFinding{}
	content := map[string][]byte{}

	for start := 0; start < len(changes); {
		var size int64

		end := start
		wanted := map[string]bool{}

		for ; end < len(changes) && (end == start || size < inspectionLimit); end++ {
			if change := changes[end]; change.digest != nil {
				wanted[*change.digest] = true
				size += *change.size
			}
		}

		if err := loadContent(ctx, source, workspace, wanted, content); err != nil {
			return nil, err
		}

		for _, change := range changes[start:end] {
			var file []byte

			if change.digest != nil {
				file = content[*change.digest]
			}

			subject, readable := change.subject(file)
			policy := policies[intake.Locate(change.scope, change.environment)]

			if !readable || policy.Warn {
				continue
			}

			undecided := slices.DeleteFunc(
				subject.Examine(sensitive.NewDetector(policy.Rules)), func(place intake.Place) bool {
					return !place.Pressing() || slices.Contains(change.allowed, place.ID)
				},
			)

			findings = append(findings, intake.Attribute(intake.Present(undecided), *change.change)...)
		}

		start = end
	}

	return findings, nil
}

func (handler *Handler) resolvePolicies(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	changes []record,
) (map[intake.Location]intake.Policy, error) {
	if handler.policies == nil || len(changes) == 0 {
		return nil, nil
	}

	unique := map[intake.Location]bool{}
	locations := []intake.Location{}

	for _, change := range changes {
		location := intake.Locate(change.scope, change.environment)

		if !unique[location] {
			unique[location] = true
			locations = append(locations, location)
		}
	}

	return handler.policies.ResolveIntake(ctx, source, workspace, locations)
}

// traceCredentials returns a violation for every change that publication would refuse because of its credentials.
func (handler *Handler) traceCredentials(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	changes []record,
) ([]generated.Violation, error) {
	findings, err := handler.examineDraft(ctx, source, workspace, changes)

	if err != nil {
		return nil, err
	}

	counts := map[uuid.UUID]int{}

	for _, finding := range findings {
		counts[*finding.ChangeID]++
	}

	violations := []generated.Violation{}

	for _, change := range changes {
		count := counts[*change.change]

		if count == 0 {
			continue
		}

		message := "This change seems to hold a credential. Decide what happens to it before publishing."

		if count > 1 {
			message = fmt.Sprintf(
				"This change seems to hold credentials in %d places. "+
					"Decide what happens to them before publishing.", count,
			)
		}

		violations = append(violations, generated.Violation{
			Code: intake.CodeDetected, Introduced: true, Path: &change.path, ChangeID: change.change,
			EnvironmentID: change.environment, Message: message,
		})
	}

	return violations, nil
}

func (handler *Handler) DecideChangeCredentials(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	draft generated.DraftPath,
	id uuid.UUID,
) {
	ctx := r.Context()

	var body generated.CredentialDecisions

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var change record

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if _, err := lockDraft(ctx, tx, workspace, draft); err != nil {
			return err
		}

		found, err := findChange(ctx, tx, workspace, draft, id)

		if err != nil {
			return err
		}

		given := submission{choice: intake.NewChoice(&body)}

		if found.digest != nil {
			given.content, err = ReadBlob(ctx, tx, workspace, *found.digest)

			if err != nil {
				return err
			}
		}

		if _, readable := found.subject(given.content); !readable || found.conversion != nil {
			return fault.Unprocessable("nothing_to_decide", "This change holds no content that is examined.")
		}

		change, err = handler.storeChange(ctx, tx, workspace, draft, found, given)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, change.publicChange())
}

func refuseSize() error {
	return fault.New(http.StatusRequestEntityTooLarge, "file_too_large", "A file entry is limited to 1 MiB.")
}
