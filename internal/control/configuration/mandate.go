package configuration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/release"
)

// Loop is the principal of what Loop does by itself. It holds no grant, so everything outside a mandate is refused.
var Loop = access.Principal{Kind: access.KindSystem, Name: "Loop"}

// Mandate is Loop's authority over the draft of one application and environment. It replaces grants, which Loop has
// none of, and nothing else: conflicts, violations, mandatory entries, references, and the gate are checked as for
// everybody.
type Mandate interface {
	// Target returns the application and environment whose draft the mandate covers.
	Target() (uuid.UUID, uuid.UUID)

	// AdmitPlaces returns an error unless policy lets Loop write to or publish at every place now. It runs inside each
	// transaction that relies on it.
	AdmitPlaces(
		ctx context.Context,
		source database.Source,
		workspace uuid.UUID,
		permission access.Permission,
		places []Place,
	) error
}

type mandateKey struct{}

// Entrust returns a context in which Loop acts with a mandate.
func Entrust(ctx context.Context, mandate Mandate) context.Context {
	return context.WithValue(access.Attach(ctx, Loop), mandateKey{}, mandate)
}

// entrusted returns the mandate that applies. One that travelled into the context of somebody else does not.
func entrusted(ctx context.Context) (Mandate, bool) {
	mandate, ok := ctx.Value(mandateKey{}).(Mandate)

	return mandate, ok && access.Current(ctx) == Loop
}

// Entrusted reports whether Loop acts with a mandate.
func Entrusted(ctx context.Context) bool {
	_, ok := entrusted(ctx)

	return ok
}

// entrustedTarget returns the application of the mandate that applies, or nil without one.
func entrustedTarget(ctx context.Context) *uuid.UUID {
	mandate, ok := entrusted(ctx)

	if !ok {
		return nil
	}

	application, _ := mandate.Target()

	return &application
}

// assignTarget ties a new draft to the target of the mandate that applies. Without one it does nothing.
func assignTarget(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	const assign = "UPDATE drafts SET loop_application_id = $2, loop_environment_id = $3 WHERE id = $1"

	mandate, ok := entrusted(ctx)

	if !ok {
		return nil
	}

	application, environment := mandate.Target()

	if _, err := tx.Exec(ctx, assign, id, application, environment); err != nil {
		return fmt.Errorf("assign draft to Loop: %w", err)
	}

	return nil
}

// Composition is the complete content of a draft that turns live changes into configuration.
type Composition struct {
	Workspace uuid.UUID

	Title string

	Changes []generated.ChangePut

	// Stages lists the staged secrets that publishing the draft turns into versions.
	Stages []uuid.UUID

	// Authors are the people behind the live changes, who count as authors of the draft. An unknown one is recorded.
	Authors []access.Principal

	// Provenance says which instances, releases, and paths the changes came from. A revision's audit record repeats it.
	Provenance map[string]any
}

// ComposeDraft replaces the content of a draft, or creates one when the ID is zero, as the context's principal. With a
// mandate it also reaches Loop's draft while that is under review, because every approval names the content it was for.
func (handler *Handler) ComposeDraft(
	ctx context.Context,
	tx pgx.Tx,
	id uuid.UUID,
	composition Composition,
) (uuid.UUID, error) {
	const describe = `
		UPDATE drafts SET provenance = $2, base_revision = $3, title = $4, composed_at = updated_at WHERE id = $1`

	const release = "UPDATE secret_stages SET draft_id = NULL WHERE draft_id = $1"

	const bind = "UPDATE secret_stages SET draft_id = $2 WHERE workspace_id = $1 AND id = ANY ($3)"

	const contribute = `
		INSERT INTO draft_contributors (workspace_id, draft_id, kind, principal_id, name)
		VALUES ($1, $2, $3, $4, $5) ON CONFLICT DO NOTHING`

	workspace := composition.Workspace

	if id == uuid.Nil {
		draft, err := startDraft(ctx, tx, workspace, composition.Title)

		if err != nil {
			return uuid.Nil, err
		}

		id = draft.ID

		if err := recordDraft(ctx, tx, workspace, id, "draft.created", nil); err != nil {
			return uuid.Nil, err
		}

		if err := assignTarget(ctx, tx, id); err != nil {
			return uuid.Nil, err
		}
	} else if _, err := lockDraft(ctx, tx, workspace, id); err != nil {
		return uuid.Nil, err
	}

	if _, err := tx.Exec(ctx, "DELETE FROM draft_changes WHERE draft_id = $1", id); err != nil {
		return uuid.Nil, fmt.Errorf("clear draft: %w", err)
	}

	if _, err := tx.Exec(ctx, release, id); err != nil {
		return uuid.Nil, fmt.Errorf("release staged secrets: %w", err)
	}

	if _, err := tx.Exec(ctx, bind, workspace, id, composition.Stages); err != nil {
		return uuid.Nil, fmt.Errorf("bind staged secrets: %w", err)
	}

	if err := storeContents(ctx, tx, workspace, composition.Changes); err != nil {
		return uuid.Nil, err
	}

	for _, change := range composition.Changes {
		if _, err := handler.putChange(ctx, tx, workspace, id, change); err != nil {
			return uuid.Nil, err
		}
	}

	for _, author := range composition.Authors {
		if _, err := tx.Exec(ctx, contribute, workspace, id, author.Kind, author.ID, author.Name); err != nil {
			return uuid.Nil, fmt.Errorf("record contributor: %w", err)
		}
	}

	revision, err := chooseRevision(ctx, tx, workspace, nil)

	if err != nil {
		return uuid.Nil, err
	}

	if _, err := tx.Exec(ctx, describe, id, composition.Provenance, revision, composition.Title); err != nil {
		return uuid.Nil, fmt.Errorf("describe draft: %w", err)
	}

	return id, nil
}

// AbandonDraft discards an open draft that did not lead to anything.
func (handler *Handler) AbandonDraft(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID) error {
	const statement = "UPDATE drafts SET state = 'discarded', updated_at = clock_timestamp() WHERE id = $1"

	draft, err := lockDraft(ctx, tx, workspace, id)

	if err != nil {
		return err
	}

	if _, ok := entrusted(ctx); !ok && !ownsDraft(ctx, draft) {
		return fault.Forbidden("Only the draft's author can discard it.")
	}

	if draft.State != generated.Open {
		return closedDraft()
	}

	if _, err := tx.Exec(ctx, statement, id); err != nil {
		return fmt.Errorf("discard draft: %w", err)
	}

	return recordDraft(ctx, tx, workspace, id, "draft.discarded", nil)
}

// DiscardUnused discards a draft that ComposeDraft wrote for a person if nobody has used it, and reports whether it did. A
// composed draft names the time of its composition, every later edit advances the time of the update, and a draft that was
// ever under review has a proposal. Any other draft stays as it is.
func (handler *Handler) DiscardUnused(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
) (bool, error) {
	const lock = "SELECT 1 FROM drafts WHERE workspace_id = $1 AND id = $2 FOR UPDATE"

	const statement = `
		UPDATE drafts d SET state = 'discarded', updated_at = clock_timestamp()
		WHERE d.workspace_id = $1 AND d.id = $2 AND d.state = 'open'
			AND d.loop_application_id IS NULL AND d.updated_at = d.composed_at
			AND NOT EXISTS (SELECT 1 FROM proposals p WHERE p.draft_id = d.id)`

	// Whoever edits, proposes, or publishes a draft locks it first. The statement after the lock sees what they committed.
	if _, err := tx.Exec(ctx, lock, workspace, id); err != nil {
		return false, fmt.Errorf("lock unused draft: %w", err)
	}

	discarded, err := tx.Exec(ctx, statement, workspace, id)

	if err != nil {
		return false, fmt.Errorf("discard unused draft: %w", err)
	}

	if discarded.RowsAffected() == 0 {
		return false, nil
	}

	return true, recordDraft(ctx, tx, workspace, id, "draft.discarded", nil)
}

// storeContents stores every file in digest order, as StoreBlob requires.
func storeContents(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, changes []generated.ChangePut) error {
	contents := [][]byte{}

	for _, change := range changes {
		if change.File != nil && change.File.Text != nil {
			contents = append(contents, []byte(*change.File.Text))
		}
	}

	slices.SortFunc(contents, func(left []byte, right []byte) int {
		return strings.Compare(release.HashContent(left), release.HashContent(right))
	})

	for _, content := range contents {
		if _, err := StoreBlob(ctx, tx, workspace, content); err != nil {
			return err
		}
	}

	return nil
}

// findEntrusted is findDraft for Loop, which sees only its own draft of the target.
func findEntrusted(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
	mandate Mandate,
) (generated.Draft, error) {
	const statement = `
		SELECT ` + draftColumns + ` FROM drafts d
		WHERE d.workspace_id = $1 AND d.id = $2 AND d.loop_application_id = $3 AND d.loop_environment_id = $4`

	application, environment := mandate.Target()
	rows, err := source.Query(ctx, statement, workspace, id, application, environment)

	if err != nil {
		return generated.Draft{}, fmt.Errorf("read draft: %w", err)
	}

	draft, err := pgx.CollectExactlyOneRow(rows, scanDraft)

	if errors.Is(err, pgx.ErrNoRows) {
		return generated.Draft{}, fault.Missing("draft")
	}

	if err != nil {
		return generated.Draft{}, fmt.Errorf("read draft: %w", err)
	}

	return draft, nil
}

// admitEntrusted asks the mandate about every change of a draft.
func admitEntrusted(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
	permission access.Permission,
	mandate Mandate,
) error {
	const statement = `
		SELECT scope_id, environment_id, family, path FROM draft_changes
		WHERE workspace_id = $1 AND draft_id = $2 ORDER BY id`

	rows, err := source.Query(ctx, statement, workspace, id)

	if err != nil {
		return fmt.Errorf("read draft places: %w", err)
	}

	places, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (place Place, err error) {
		err = row.Scan(&place.Scope, &place.Environment, &place.Family, &place.Path)

		return place, err
	})

	if err != nil {
		return fmt.Errorf("read draft places: %w", err)
	}

	return mandate.AdmitPlaces(ctx, source, workspace, permission, places)
}

// findNumbered is findRevision for Loop, which may read nothing but needs to know what it created.
func findNumbered(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	number int64,
) (generated.Revision, error) {
	const statement = "SELECT id, draft_id FROM revisions WHERE workspace_id = $1 AND number = $2"

	revision := generated.Revision{Number: number}
	err := source.QueryRow(ctx, statement, workspace, number).Scan(&revision.ID, &revision.DraftID)

	if err != nil {
		return generated.Revision{}, fmt.Errorf("read revision: %w", err)
	}

	return revision, nil
}

// readProvenance returns where the live changes of a draft came from, or nil for any other draft.
func readProvenance(ctx context.Context, source database.Source, draft uuid.UUID) (*json.RawMessage, error) {
	var provenance *json.RawMessage

	err := source.QueryRow(ctx, "SELECT provenance FROM drafts WHERE id = $1", draft).Scan(&provenance)

	if err != nil {
		return nil, fmt.Errorf("read draft provenance: %w", err)
	}

	return provenance, nil
}
