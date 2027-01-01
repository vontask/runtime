package configuration

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/intake"
)

// attemptLimit bounds validation restarts. Each one means that another publication affecting the same targets, or a
// change to their scopes, committed first.
const attemptLimit = 20

// ErrMoved means that a validated snapshot no longer describes what publishing would produce. Retry starts over on it.
var ErrMoved = errors.New("the configuration changed during validation")

// proposal is a draft that passed validation against one snapshot.
type proposal struct {
	draft generated.Draft

	changes []record

	// effective lists the changes that differ from what is already published.
	effective []uuid.UUID

	impact impact
}

// edition describes a new revision. The draft is nil for a move.
type edition struct {
	workspace uuid.UUID

	number int64

	message string

	draft *uuid.UUID

	changes int

	origin Origin
}

func (handler *Handler) PublishDraft(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.DraftPath,
) {
	ctx := r.Context()

	var body generated.DraftPublish

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if body.Message != nil {
		if err := checkText("message", *body.Message); err != nil {
			httpapi.Fail(w, r, err)

			return
		}
	}

	revision, err := handler.Publish(ctx, Request{
		Workspace: workspace,
		Draft:     id,
		Origin:    OriginUser,
		Message:   body.Message,
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, revision)
}

// Publish turns a draft into a revision as the context's principal. Only this and moving a scope create revisions.
//
// It validates without holding a lock, then commits under the workspace lock only if nothing that could change the
// outcome was committed in between.
func (handler *Handler) Publish(ctx context.Context, request Request) (generated.Revision, error) {
	var revision generated.Revision

	err := Retry(func() error {
		var validated proposal

		err := ReadSnapshot(ctx, handler.pool, func(tx pgx.Tx) (err error) {
			validated, err = handler.validateDraft(ctx, tx, request)

			return err
		})

		if err != nil {
			return err
		}

		return database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
			revision, err = handler.commitDraft(ctx, tx, request, validated)

			return err
		})
	})

	return revision, err
}

// Retry repeats an attempt to validate and commit for as long as it returns ErrMoved, up to a limit.
func Retry(attempt func() error) error {
	for range attemptLimit {
		if err := attempt(); !errors.Is(err, ErrMoved) {
			return err
		}
	}

	return fault.Conflict(
		"publication_busy", "Other changes to the same applications kept being published first. Try again.",
	)
}

func (handler *Handler) validateDraft(ctx context.Context, tx pgx.Tx, request Request) (proposal, error) {
	workspace, id := request.Workspace, request.Draft
	draft, err := findDraft(ctx, tx, workspace, id)

	if err != nil {
		return proposal{}, err
	}

	changes, err := loadChanges(ctx, tx, workspace, id)

	if err != nil {
		return proposal{}, err
	}

	validated := proposal{draft: draft, changes: changes}

	if err := admitDraft(ctx, tx, request, draft, changes); err != nil {
		return proposal{}, err
	}

	// Repeating a publication whose response was lost returns the revision it created.
	if draft.State == generated.Published {
		return validated, nil
	}

	if err := handler.revealValues(ctx, tx, workspace, changes); err != nil {
		return proposal{}, err
	}

	validated.impact, err = measureImpact(ctx, tx, workspace, changes)

	if err != nil {
		return proposal{}, err
	}

	conflicts, err := traceMoves(ctx, tx, workspace, id, changes, validated.impact)

	if err != nil {
		return proposal{}, err
	}

	if err := refuseConflicts(conflicts); err != nil {
		return proposal{}, err
	}

	obstacles, err := traceConversions(ctx, tx, validated.impact.snapshot, changes)

	if err != nil {
		return proposal{}, err
	}

	findings, err := handler.examineDraft(ctx, tx, workspace, changes)

	if err != nil {
		return proposal{}, err
	}

	if err := intake.Refuse(findings); err != nil {
		return proposal{}, err
	}

	introduced := slices.DeleteFunc(validated.impact.violations, func(violation generated.Violation) bool {
		return !violation.Introduced
	})

	if err := refuseViolations(append(introduced, obstacles...)); err != nil {
		return proposal{}, err
	}

	for _, change := range changes {
		published, exists := validated.impact.snapshot.findPublished(change)

		if (change.deleted && exists) || (!change.deleted && (!exists || change.stage != nil || !samePayload(published, change))) {
			validated.effective = append(validated.effective, *change.change)
		}
	}

	return validated, nil
}

// admitDraft checks everything that validation does not: the caller's permissions, conflicts, and references.
func admitDraft(
	ctx context.Context,
	source database.Source,
	request Request,
	draft generated.Draft,
	changes []record,
) error {
	const statement = `
		SELECT EXISTS (
			SELECT 1 FROM draft_changes c JOIN environments e ON e.id = c.environment_id
			WHERE c.draft_id = $1 AND NOT c.deleted AND e.archived_at IS NOT NULL
		), EXISTS (
			SELECT 1 FROM draft_changes c JOIN scopes s ON s.id = c.scope_id
			WHERE c.draft_id = $1 AND s.archived_at IS NOT NULL
		)`

	workspace := request.Workspace

	if err := requireChanges(ctx, source, workspace, draft.ID, access.ConfigPublish); err != nil {
		return err
	}

	if err := requireEnforcement(ctx, source, workspace, draft.ID); err != nil {
		return err
	}

	if err := requireConversions(ctx, source, changes); err != nil {
		return err
	}

	if draft.State == generated.Published {
		return nil
	}

	expected := generated.Open

	if request.Proposal != uuid.Nil {
		expected = generated.Submitted
	}

	if draft.State != expected {
		return closedDraft()
	}

	if len(changes) == 0 {
		return fault.Unprocessable("empty_draft", "This draft has no changes to publish.")
	}

	conflicts, err := findConflicts(ctx, source, workspace, draft.ID)

	if err != nil {
		return err
	}

	if err := refuseConflicts(conflicts); err != nil {
		return err
	}

	var archived, frozen bool

	if err := source.QueryRow(ctx, statement, draft.ID).Scan(&archived, &frozen); err != nil {
		return fmt.Errorf("read places of draft: %w", err)
	}

	if frozen {
		return access.RefuseScope("This draft changes an archived application or group.")
	}

	if archived {
		return fault.Conflict("environment_archived", "This draft changes an archived environment.")
	}

	if err := checkVerified(changes); err != nil {
		return err
	}

	if err := checkAssets(ctx, source, workspace, changes); err != nil {
		return err
	}

	if err := checkTemplates(ctx, source, workspace, changes); err != nil {
		return err
	}

	return checkSecrets(ctx, source, workspace, changes)
}

// commitDraft holds the workspace lock that also serialises scope changes, so revision numbers have no gaps.
func (handler *Handler) commitDraft(
	ctx context.Context,
	tx pgx.Tx,
	request Request,
	validated proposal,
) (generated.Revision, error) {
	const lock = "SELECT revision FROM workspaces WHERE id = $1 FOR NO KEY UPDATE"

	const converge = `
		SELECT max(e.revision) FROM draft_changes c
		JOIN entries e ON e.scope_id = c.scope_id AND e.environment_id IS NOT DISTINCT FROM c.environment_id
			AND e.family = c.family AND e.path = c.path
		WHERE c.draft_id = $1`

	const finish = "UPDATE drafts SET state = 'published', revision = $2, updated_at = $3 WHERE id = $1"

	var head int64

	workspace := request.Workspace

	if err := tx.QueryRow(ctx, lock, workspace).Scan(&head); err != nil {
		return generated.Revision{}, fmt.Errorf("lock workspace: %w", err)
	}

	draft, err := lockDraft(ctx, tx, workspace, validated.draft.ID)

	if err != nil {
		return generated.Revision{}, err
	}

	if err := admitDraft(ctx, tx, request, draft, validated.changes); err != nil {
		return generated.Revision{}, err
	}

	if draft.State == generated.Published {
		return findRevision(ctx, tx, workspace, *draft.Revision)
	}

	if !draft.UpdatedAt.Equal(validated.draft.UpdatedAt) {
		return generated.Revision{}, ErrMoved
	}

	assets, versions := listAssets(validated.changes)

	// The lock decides. The earlier check only spares a lengthy validation.
	if err := HoldAssets(ctx, tx, assets, versions); err != nil {
		return generated.Revision{}, err
	}

	if err := validated.confirmImpact(ctx, tx, head); err != nil {
		return generated.Revision{}, err
	}

	var policies []map[string]any

	if handler.gate != nil {
		publication, err := validated.describePublication(request)

		if err != nil {
			return generated.Revision{}, err
		}

		policies, err = handler.gate.AdmitPublication(ctx, tx, publication)

		if err != nil {
			return generated.Revision{}, err
		}
	}

	number := head + 1

	// Content that is already published needs no new revision, so the draft joins the one that wrote it.
	if len(validated.effective) == 0 {
		if err := tx.QueryRow(ctx, converge, draft.ID).Scan(&number); err != nil {
			return generated.Revision{}, fmt.Errorf("read published revision: %w", err)
		}
	} else if err := handler.writeRevision(ctx, tx, request, validated, number, policies); err != nil {
		return generated.Revision{}, err
	}

	if handler.vault != nil {
		if err := handler.vault.SettleStages(ctx, tx, workspace, draft.ID); err != nil {
			return generated.Revision{}, err
		}
	}

	if _, err := tx.Exec(ctx, finish, draft.ID, number, time.Now()); err != nil {
		return generated.Revision{}, fmt.Errorf("close draft: %w", err)
	}

	return findRevision(ctx, tx, workspace, number)
}

func (proposal proposal) confirmImpact(ctx context.Context, tx pgx.Tx, head int64) error {
	covered := region{subtrees: changedScopes(proposal.changes)}

	return confirmSnapshot(ctx, tx, proposal.impact.snapshot, proposal.impact.environments, covered, head)
}

// confirmSnapshot returns ErrMoved unless every input of a validated result is unchanged: the scopes and environments
// it covered, and the entries that reach them.
func confirmSnapshot(
	ctx context.Context,
	tx pgx.Tx,
	validated *snapshot,
	stages []uuid.UUID,
	covered region,
	head int64,
) error {
	const statement = `
		SELECT EXISTS (
			SELECT 1 FROM entry_versions v JOIN entries e ON e.id = v.entry_id
			WHERE v.workspace_id = $1 AND v.revision > $2 AND e.scope_id = ANY ($3)
		)`

	workspace := validated.workspace
	tree, err := loadTree(ctx, tx, workspace, head, covered)

	if err != nil {
		return err
	}

	environments, err := listEnvironments(ctx, tx, workspace)

	if err != nil {
		return err
	}

	if !tree.sameLineages(validated.former) || !slices.Equal(environments, stages) {
		return ErrMoved
	}

	if head == validated.revision {
		return nil
	}

	var affected bool

	scopes := slices.Collect(maps.Keys(tree))

	if err := tx.QueryRow(ctx, statement, workspace, validated.revision, scopes).Scan(&affected); err != nil {
		return fmt.Errorf("read newer revisions: %w", err)
	}

	if affected {
		return ErrMoved
	}

	return nil
}

// writeRevision stores every effective change under one number with its audit record and event.
func (handler *Handler) writeRevision(
	ctx context.Context,
	tx pgx.Tx,
	request Request,
	validated proposal,
	number int64,
	policies []map[string]any,
) error {
	const claim = `
		INSERT INTO entries AS e (id, workspace_id, scope_id, environment_id, family, path, revision)
		SELECT wanted.entry, c.workspace_id, c.scope_id, c.environment_id, c.family, c.path, $3
		FROM unnest($1::uuid[], $2::uuid[]) AS wanted (change, entry) JOIN draft_changes c ON c.id = wanted.change
		ON CONFLICT (scope_id, environment_id, family, path) DO UPDATE SET revision = excluded.revision`

	// A deletion keeps the selectors it ends, so it stays invisible to applications the entry never applied to. A draft
	// holds no value for a conversion, so what each one settled on comes from the parameters.
	const store = `
		INSERT INTO entry_versions (workspace_id, entry_id, revision, kind, deleted, mandatory, include, exclude,
			digest, executable, template, patch, literal, secret_id, secret_version, workload,
			asset_id, asset_version, allowed)
		SELECT c.workspace_id, e.id, $2, c.kind, c.deleted, c.mandatory,
			CASE WHEN c.deleted THEN coalesce(ended.include, '{}') ELSE c.include END,
			CASE WHEN c.deleted THEN coalesce(ended.exclude, '{}') ELSE c.exclude END,
			c.digest, c.executable, c.template, c.patch,
			CASE WHEN c.conversion IS NULL THEN c.literal ELSE settled.literal END,
			CASE WHEN c.conversion IS NULL THEN c.secret_id ELSE settled.secret END,
			CASE WHEN c.conversion IS NULL THEN c.secret_version END,
			c.workload, c.asset_id, c.asset_version,
			CASE WHEN settled.allowed IS NULL THEN c.allowed ELSE ARRAY[settled.allowed] END
		FROM draft_changes c
		JOIN entries e ON e.scope_id = c.scope_id AND e.environment_id IS NOT DISTINCT FROM c.environment_id
			AND e.family = c.family AND e.path = c.path
		LEFT JOIN LATERAL (
			SELECT v.include, v.exclude FROM entry_versions v WHERE v.entry_id = e.id ORDER BY v.revision DESC LIMIT 1
		) ended ON true
		LEFT JOIN unnest($3::uuid[], $4::text[], $5::uuid[], $6::text[])
			AS settled (change, literal, secret, allowed)
			ON settled.change = c.id
		WHERE c.id = ANY ($1)`

	workspace, message := request.Workspace, request.Message
	entries := make([]uuid.UUID, len(validated.effective))

	for index := range entries {
		id, err := uuid.NewV7()

		if err != nil {
			return fmt.Errorf("create entry ID: %w", err)
		}

		entries[index] = id
	}

	text := validated.draft.Title

	if message != nil && *message != "" {
		text = *message
	}

	count := len(validated.effective)

	id, err := insertRevision(ctx, tx, edition{
		workspace: workspace,
		number:    number,
		message:   text,
		draft:     &validated.draft.ID,
		changes:   count,
		origin:    request.Origin,
	})

	if err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, claim, validated.effective, entries, number); err != nil {
		return fmt.Errorf("advance entries: %w", err)
	}

	settled, err := handler.settleConversions(ctx, tx, workspace, validated)

	if err != nil {
		return err
	}

	var changes []uuid.UUID
	var literals, allowed []*string
	var secrets []*uuid.UUID

	for _, item := range settled {
		changes = append(changes, *item.change.change)
		literals = append(literals, item.literal)
		secrets = append(secrets, item.secret)

		// Whoever turned a secret into plaintext has decided about the value already.
		if item.literal == nil {
			allowed = append(allowed, nil)
		} else {
			place := intake.IdentifyVariable(item.change.path)
			allowed = append(allowed, &place)
		}
	}

	stored, err := tx.Exec(ctx, store, validated.effective, number, changes, literals, secrets, allowed)

	if err != nil {
		return fmt.Errorf("store entry versions: %w", err)
	}

	if stored.RowsAffected() != int64(count) {
		return fmt.Errorf("stored %d of %d entry versions", stored.RowsAffected(), count)
	}

	details := map[string]any{
		"number":       number,
		"origin":       request.Origin,
		"baseRevision": validated.draft.BaseRevision,
		"draftId":      validated.draft.ID,
		"changeCount":  count,
	}

	provenance, err := readProvenance(ctx, tx, validated.draft.ID)

	if err != nil {
		return err
	}

	if provenance != nil {
		details["loop"] = provenance
	}

	scope, environment := validated.commonPlace()

	// A nil list would be stored as null instead of an array.
	if policies == nil {
		policies = []map[string]any{}
	}

	err = audit.Write(ctx, tx, audit.Record{
		Workspace:   workspace,
		Action:      "revision.published",
		Policies:    policies,
		Kind:        "revision",
		Resource:    id,
		Scope:       scope,
		Environment: environment,
		Revision:    number,
		Details:     details,
	})

	if err != nil {
		return err
	}

	return recordConversions(ctx, tx, workspace, settled, number)
}

// insertRevision creates the next revision of a locked workspace, by the context's principal.
func insertRevision(ctx context.Context, tx pgx.Tx, edition edition) (uuid.UUID, error) {
	const create = `
		INSERT INTO revisions (id, workspace_id, number, message, draft_id, change_count, author_kind, author_id,
			author_name, origin)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`

	const advance = "UPDATE workspaces SET revision = $2 WHERE id = $1"

	id, err := uuid.NewV7()

	if err != nil {
		return uuid.Nil, fmt.Errorf("create revision ID: %w", err)
	}

	author := access.Current(ctx)

	_, err = tx.Exec(
		ctx,
		create,
		id,
		edition.workspace,
		edition.number,
		edition.message,
		edition.draft,
		edition.changes,
		author.Kind,
		author.Identifier(),
		author.Name,
		edition.origin,
	)

	if err != nil {
		return uuid.Nil, fmt.Errorf("create revision: %w", err)
	}

	if _, err := tx.Exec(ctx, advance, edition.workspace, edition.number); err != nil {
		return uuid.Nil, fmt.Errorf("advance workspace: %w", err)
	}

	return id, nil
}

// commonPlace returns the deepest scope that contains every effective change, and their environment when they share
// one. It decides who may read the audit record and receive the event.
func (proposal proposal) commonPlace() (uuid.UUID, *uuid.UUID) {
	var shared []uuid.UUID
	var environment *uuid.UUID

	first := true

	for _, change := range proposal.changes {
		if !slices.Contains(proposal.effective, *change.change) {
			continue
		}

		lineage := proposal.impact.snapshot.tree[change.scope].lineage

		if first {
			first = false
			shared = lineage
			environment = change.environment

			continue
		}

		length := 0

		for length < len(shared) && length < len(lineage) && shared[length] == lineage[length] {
			length++
		}

		shared = shared[:length]

		if !equalOptional(environment, change.environment) {
			environment = nil
		}
	}

	return shared[len(shared)-1], environment
}

// samePayload reports whether publishing the change would write a version equal to the live one.
func samePayload(published record, change record) bool {
	return change.conversion == nil &&
		published.kind == change.kind &&
		published.mandatory == change.mandatory &&
		published.executable == change.executable &&
		published.template == change.template &&
		slices.Equal(published.include, change.include) &&
		slices.Equal(published.exclude, change.exclude) &&
		equalOptional(published.digest, change.digest) &&
		equalOptional(published.literal, change.literal) &&
		equalOptional(published.secret, change.secret) &&
		equalOptional(published.version, change.version) &&
		equalOptional(published.asset.id, change.asset.id) &&
		equalOptional(published.asset.version, change.asset.version) &&
		bytes.Equal(published.patch, change.patch) &&
		bytes.Equal(published.workload, change.workload) &&
		!slices.ContainsFunc(change.allowed, func(place string) bool {
			return !slices.Contains(published.allowed, place)
		})
}
