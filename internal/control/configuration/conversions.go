package configuration

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const (
	// listLimit bounds the applications and revisions that a preview names for each variable. It counts all of them.
	listLimit = 100

	// valueLimit is the longest value, in characters, that a secret can hold.
	valueLimit = 64 << 10
)

// selection asks for published variables to be converted. A nil draft means that they are published directly.
type selection struct {
	workspace uuid.UUID

	target generated.ConversionTarget

	entries []uuid.UUID

	draft *uuid.UUID
}

// conversion is a selection measured on one snapshot.
type conversion struct {
	selection

	revision int64

	sources []record

	// changes holds one intention for each source, in the same order.
	changes []record

	// blockers is keyed by the ID of the change, and history by that of the entry.
	blockers map[uuid.UUID][]generated.ConversionBlocker

	history map[uuid.UUID]generated.ConversionHistory

	violations []generated.Violation

	measured impact
}

func (handler *Handler) PreviewVariableConversion(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
) {
	ctx := r.Context()

	var body generated.ConversionPreviewCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	wanted := selection{workspace: workspace, target: body.To, entries: body.EntryIds, draft: body.DraftID}

	var planned conversion

	err := ReadSnapshot(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		planned, err = handler.planConversion(ctx, tx, wanted)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	preview := planned.publicPreview()

	if body.To == generated.ConversionPlaintext && planned.refuseBlocked() == nil {
		token, expiry, err := handler.issueConfirmation(ctx, planned)

		if err != nil {
			httpapi.Fail(w, r, err)

			return
		}

		preview.Confirmation = &token
		preview.ConfirmationExpiresAt = &expiry
	}

	w.Header().Set("Cache-Control", "no-store")

	httpapi.Respond(w, r, http.StatusOK, preview)
}

func (handler *Handler) ConvertVariables(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()

	var body generated.ConversionCreate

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

	wanted := selection{workspace: workspace, target: body.To, entries: body.EntryIds, draft: body.DraftID}

	var converted generated.Conversion

	err := Retry(func() error {
		var planned conversion

		err := ReadSnapshot(ctx, handler.pool, func(tx pgx.Tx) (err error) {
			planned, err = handler.planConversion(ctx, tx, wanted)

			if err != nil {
				return err
			}

			// A person confirmed one state. If it changed, that explains the refusal better than what blocks it now.
			if err := planned.checkConfirmation(ctx, tx, body.Confirmation); err != nil {
				return err
			}

			return planned.refuseBlocked()
		})

		if err != nil {
			return err
		}

		return database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
			converted, err = handler.applyConversion(ctx, tx, planned, body)

			return err
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, converted)
}

// planConversion authorises a selection and finds everything that converting it would do and everything that prevents
// it. The transaction must be one consistent view of the database.
func (handler *Handler) planConversion(ctx context.Context, tx pgx.Tx, wanted selection) (conversion, error) {
	planned := conversion{selection: wanted, blockers: map[uuid.UUID][]generated.ConversionBlocker{}}
	revision, err := chooseRevision(ctx, tx, wanted.workspace, nil)

	if err != nil {
		return conversion{}, err
	}

	planned.revision = revision
	planned.sources, err = findSources(ctx, tx, wanted, revision)

	if err != nil {
		return conversion{}, err
	}

	planned.changes, err = intendConversions(planned.sources, wanted.target)

	if err != nil {
		return conversion{}, err
	}

	if err := planned.admitSelection(ctx, tx); err != nil {
		return conversion{}, err
	}

	drafted, err := planned.loadDrafted(ctx, tx)

	if err != nil {
		return conversion{}, err
	}

	if err := handler.revealValues(ctx, tx, wanted.workspace, planned.changes); err != nil {
		return conversion{}, err
	}

	planned.findBlockers()

	if err := planned.measureChanges(ctx, tx, drafted); err != nil {
		return conversion{}, err
	}

	if wanted.target == generated.ConversionSecret {
		planned.history, err = countPlaintext(ctx, tx, wanted.workspace, planned.sources)
	}

	return planned, err
}

// findSources reads the live version of every selected entry in the order of the selection.
func findSources(ctx context.Context, tx pgx.Tx, wanted selection, revision int64) ([]record, error) {
	statement := `
		SELECT ` + entryColumns + ` FROM` + entrySources(2) + `
		WHERE e.workspace_id = $1 AND e.id = ANY ($3) AND NOT x.deleted AND ` + readableEntry(ctx, 4) + `
		ORDER BY array_position($3::uuid[], e.id)`

	if err := access.Anywhere(ctx, tx, wanted.workspace, access.ConfigRead); err != nil {
		return nil, err
	}

	subject := access.Subject(ctx)
	roles := access.Allowed(ctx, access.ConfigRead)
	sources, err := queryRecords(ctx, tx, statement, wanted.workspace, revision, wanted.entries, subject, roles)

	if err != nil {
		return nil, err
	}

	known := make(map[uuid.UUID]bool, len(sources))

	for _, found := range sources {
		known[*found.entry] = true
	}

	missing := []map[string]any{}

	for _, id := range wanted.entries {
		if !known[id] {
			missing = append(missing, map[string]any{"entryId": id, "code": "not_found"})
		}
	}

	if len(missing) > 0 {
		return nil, fault.Missing("variable").Detailed(map[string]any{"entries": missing})
	}

	return sources, nil
}

// intendConversions derives the changes that a draft would hold. Everything but the source stays as it is published.
func intendConversions(sources []record, target generated.ConversionTarget) ([]record, error) {
	changes := make([]record, len(sources))

	for index, source := range sources {
		id, err := uuid.NewV7()

		if err != nil {
			return nil, fmt.Errorf("create change ID: %w", err)
		}

		change := source

		change.change = &id
		change.revision = nil
		change.conversion = &target
		change.literal = nil

		if target == generated.ConversionSecret {
			change.secret = nil
			change.label = nil
			change.version = nil
			change.latest = nil
		} else if source.secret != nil {
			change.version = &source.exactSecret().Version
		}

		changes[index] = change
	}

	return changes, nil
}

// admitSelection checks every permission that the conversion needs, and names the variables for which one is missing.
func (conversion conversion) admitSelection(ctx context.Context, source database.Source) error {
	if err := requirePlaces(ctx, source, access.ConfigWrite, conversion.changes); err != nil {
		return err
	}

	mandatory := slices.DeleteFunc(slices.Clone(conversion.changes), func(change record) bool {
		return !change.mandatory
	})

	if err := requirePlaces(ctx, source, access.ConfigEnforce, mandatory); err != nil {
		return err
	}

	if conversion.draft == nil {
		if err := requirePlaces(ctx, source, access.ConfigPublish, conversion.changes); err != nil {
			return err
		}
	}

	return requireConversions(ctx, source, conversion.changes)
}

// loadDrafted returns what the chosen draft already changes, and blocks variables that it changes too.
func (conversion conversion) loadDrafted(ctx context.Context, source database.Source) ([]record, error) {
	if conversion.draft == nil {
		return nil, nil
	}

	draft, err := findDraft(ctx, source, conversion.workspace, *conversion.draft)

	if err != nil {
		return nil, err
	}

	if !ownsDraft(ctx, draft) {
		return nil, fault.Forbidden("Only the draft's author can edit it.")
	}

	if draft.State != generated.Open {
		return nil, closedDraft()
	}

	drafted, err := loadChanges(ctx, source, conversion.workspace, draft.ID)

	if err != nil {
		return nil, err
	}

	occupied := make(map[slotKey]bool, len(drafted))

	for _, change := range drafted {
		occupied[change.slotKey()] = true
	}

	for index, change := range conversion.changes {
		if occupied[change.slotKey()] {
			conversion.blockChange(change, "already_drafted", "The draft already changes this variable.")
		}

		if *conversion.sources[index].revision > draft.BaseRevision {
			conversion.blockChange(
				change, "conflict", "The variable was published after the draft was started. Use a new draft.",
			)
		}
	}

	return drafted, nil
}

func (conversion conversion) blockChange(change record, code string, message string) {
	blocker := generated.ConversionBlocker{Code: code, Message: message}

	conversion.blockers[*change.change] = append(conversion.blockers[*change.change], blocker)
}

// findBlockers checks each variable on its own.
func (conversion conversion) findBlockers() {
	for index, source := range conversion.sources {
		change := conversion.changes[index]

		switch {
		case source.kind != generated.EntryKindVariable:
			conversion.blockChange(change, "not_a_variable", "Only variables can be converted.")
		case conversion.target == generated.ConversionPlaintext && source.secret == nil:
			conversion.blockChange(change, "already_plaintext", "The variable does not refer to a secret.")
		case conversion.target == generated.ConversionPlaintext:
			if strings.ContainsRune(*change.disclosed, 0) {
				conversion.blockChange(
					change, "value_unsupported", "The value contains a null character, which a variable cannot hold.",
				)
			}
		case source.literal == nil:
			conversion.blockChange(change, "already_secret", "The variable already refers to a secret.")
		case *source.literal == "":
			conversion.blockChange(change, "value_empty", "The value is empty, and a secret needs one.")
		case utf8.RuneCountInString(*source.literal) > valueLimit:
			conversion.blockChange(
				change, "value_too_large", "The value is longer than the 65,536 characters that a secret can hold.",
			)
		}
	}
}

// measureChanges resolves every affected application with the conversions and what the draft already changes. A
// violation counts only when the conversions cause it. What the draft violates without them concerns its publication.
func (conversion *conversion) measureChanges(ctx context.Context, tx pgx.Tx, drafted []record) error {
	const statement = "SELECT id FROM environments WHERE workspace_id = $1 AND archived_at IS NOT NULL"

	convertible := map[uuid.UUID]record{}

	for _, change := range conversion.changes {
		if len(conversion.blockers[*change.change]) == 0 {
			convertible[*change.change] = change
			drafted = append(drafted, change)
		}
	}

	present := drafted[:len(drafted)-len(convertible)]
	measured, err := measureImpact(ctx, tx, conversion.workspace, drafted)

	if err != nil {
		return err
	}

	conversion.measured = measured
	conversion.violations = measured.violations

	if len(present) > 0 {
		earlier, err := measureImpact(ctx, tx, conversion.workspace, present)

		if err != nil {
			return err
		}

		conversion.violations = subtractViolations(measured.violations, earlier.violations)
	}

	rows, err := tx.Query(ctx, statement, conversion.workspace)

	if err != nil {
		return fmt.Errorf("read archived environments: %w", err)
	}

	archived, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

	if err != nil {
		return fmt.Errorf("read archived environments: %w", err)
	}

	for _, change := range convertible {
		if change.environment != nil && slices.Contains(archived, *change.environment) {
			conversion.blockChange(change, "environment_archived", "The variable belongs to an archived environment.")
		}
	}

	obstacles, err := traceConversions(ctx, tx, measured.snapshot, drafted)

	if err != nil {
		return err
	}

	for _, obstacle := range obstacles {
		if change, ok := convertible[*obstacle.ChangeID]; ok {
			conversion.blockChange(change, obstacle.Code, obstacle.Message)
		}
	}

	return nil
}

// subtractViolations marks a violation as introduced only when the other list lacks it.
func subtractViolations(violations []generated.Violation, present []generated.Violation) []generated.Violation {
	remaining := slices.Clone(violations)

	for index, violation := range remaining {
		repeats := func(other generated.Violation) bool {
			return other.Code == violation.Code &&
				other.Message == violation.Message &&
				equalOptional(other.Path, violation.Path) &&
				equalOptional(other.ApplicationID, violation.ApplicationID) &&
				equalOptional(other.EnvironmentID, violation.EnvironmentID)
		}

		remaining[index].Introduced = violation.Introduced && !slices.ContainsFunc(present, repeats)
	}

	return remaining
}

// refuseBlocked returns an error that names every variable that cannot be converted, or every violation that the
// conversion would introduce.
func (conversion conversion) refuseBlocked() error {
	failures := []map[string]any{}
	codes := map[string]bool{}
	code := "conversion_blocked"

	for _, change := range conversion.changes {
		for _, blocker := range conversion.blockers[*change.change] {
			codes[blocker.Code] = true

			failures = append(failures, map[string]any{
				"entryId": change.entry, "name": change.path, "code": blocker.Code, "message": blocker.Message,
			})
		}
	}

	if len(failures) == 0 {
		introduced := slices.DeleteFunc(slices.Clone(conversion.violations), func(violation generated.Violation) bool {
			return !violation.Introduced
		})

		return refuseViolations(introduced)
	}

	if len(codes) == 1 {
		for shared := range codes {
			code = shared
		}
	}

	refused := fault.Unprocessable(code, "Nothing was converted. The details name each variable that prevents it.")

	return refused.Detailed(map[string]any{"entries": failures})
}

// applyConversion adds the planned changes to the chosen draft, or to a new one that it publishes at once. It returns
// ErrMoved when the plan no longer holds.
func (handler *Handler) applyConversion(
	ctx context.Context,
	tx pgx.Tx,
	planned conversion,
	body generated.ConversionCreate,
) (generated.Conversion, error) {
	const lock = "SELECT revision FROM workspaces WHERE id = $1 FOR NO KEY UPDATE"

	var head int64

	if err := tx.QueryRow(ctx, lock, planned.workspace).Scan(&head); err != nil {
		return generated.Conversion{}, fmt.Errorf("lock workspace: %w", err)
	}

	if err := planned.admitSelection(ctx, tx); err != nil {
		return generated.Conversion{}, err
	}

	if planned.target == generated.ConversionPlaintext {
		if head != planned.revision {
			return generated.Conversion{}, ErrMoved
		}

		if err := planned.useConfirmation(ctx, tx, *body.Confirmation); err != nil {
			return generated.Conversion{}, err
		}
	}

	if planned.draft != nil {
		if err := planned.insertChanges(ctx, tx, *planned.draft); err != nil {
			return generated.Conversion{}, err
		}

		return planned.publicConversion(planned.sources, nil), nil
	}

	draft, err := startDraft(ctx, tx, planned.workspace, planned.describeSelection())

	if err != nil {
		return generated.Conversion{}, err
	}

	if err := planned.insertChanges(ctx, tx, draft.ID); err != nil {
		return generated.Conversion{}, err
	}

	draft, err = findDraft(ctx, tx, planned.workspace, draft.ID)

	if err != nil {
		return generated.Conversion{}, err
	}

	request := Request{Workspace: planned.workspace, Draft: draft.ID, Origin: OriginUser, Message: body.Message}
	validated := proposal{draft: draft, changes: planned.changes, impact: planned.measured}

	for _, change := range planned.changes {
		validated.effective = append(validated.effective, *change.change)
	}

	revision, err := handler.commitDraft(ctx, tx, request, validated)

	if err != nil {
		return generated.Conversion{}, err
	}

	published, err := findSources(ctx, tx, planned.selection, revision.Number)

	if err != nil {
		return generated.Conversion{}, err
	}

	return planned.publicConversion(published, &revision), nil
}

func (conversion conversion) describeSelection() string {
	subject := "a variable"

	if len(conversion.changes) > 1 {
		subject = fmt.Sprintf("%d variables", len(conversion.changes))
	}

	if conversion.target == generated.ConversionPlaintext {
		return "Turn " + subject + " into plaintext"
	}

	return "Protect " + subject
}

// insertChanges records the intentions in an open draft. It stores no value, and for plaintext the exact version.
func (conversion conversion) insertChanges(ctx context.Context, tx pgx.Tx, draft uuid.UUID) error {
	const statement = `
		INSERT INTO draft_changes (id, workspace_id, draft_id, scope_id, environment_id, kind, path, mandatory, include,
			exclude, secret_id, secret_version, conversion)
		SELECT wanted.change, e.workspace_id, $2, e.scope_id, e.environment_id, 'variable', e.path, v.mandatory,
			v.include, v.exclude, wanted.secret, wanted.version, $7
		FROM unnest($3::uuid[], $4::uuid[], $5::uuid[], $6::int[]) AS wanted (change, entry, secret, version)
		JOIN entries e ON e.id = wanted.entry AND e.workspace_id = $1
		JOIN entry_versions v ON v.entry_id = e.id AND v.revision = e.revision AND NOT v.deleted
		ON CONFLICT DO NOTHING`

	workspace := conversion.workspace
	count := len(conversion.changes)
	ids, entries := make([]uuid.UUID, count), make([]uuid.UUID, count)
	secrets, versions := make([]*uuid.UUID, count), make([]*int, count)

	for index, change := range conversion.changes {
		ids[index] = *change.change
		entries[index] = *change.entry
		secrets[index] = change.secret
		versions[index] = change.version
	}

	return editDraft(ctx, tx, workspace, draft, func() ([]record, error) {
		stored, err := tx.Exec(ctx, statement, workspace, draft, ids, entries, secrets, versions, conversion.target)

		if err != nil {
			return nil, fmt.Errorf("record conversions: %w", err)
		}

		// Another request changed the draft or an entry since the plan was made.
		if stored.RowsAffected() != int64(count) {
			return nil, ErrMoved
		}

		return conversion.changes, nil
	})
}

// countPlaintext counts the places that keep the present value of each variable and can never be changed.
func countPlaintext(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	sources []record,
) (map[uuid.UUID]generated.ConversionHistory, error) {
	const statement = `
		WITH wanted AS MATERIALIZED (
			SELECT e.id, e.scope_id, e.environment_id, e.path, v.literal
			FROM entries e JOIN entry_versions v ON v.entry_id = e.id AND v.revision = e.revision
			WHERE e.workspace_id = $1 AND e.id = ANY ($2) AND v.literal IS NOT NULL
		), used AS MATERIALIZED (
			SELECT r.environment_id, a.lineage, item.value->>'name' AS name, item.value->>'literal' AS literal
			FROM releases r
			JOIN scopes a ON a.id = r.application_id
			CROSS JOIN LATERAL (SELECT convert_from(r.manifest, 'UTF8')::jsonb->'variables' AS variables) manifest
			CROSS JOIN LATERAL jsonb_array_elements(
				CASE WHEN jsonb_typeof(manifest.variables) = 'array' THEN manifest.variables ELSE '[]' END
			) item
			WHERE r.workspace_id = $1 AND a.lineage && ARRAY(SELECT scope_id FROM wanted)
				AND item.value->>'name' IN (SELECT path FROM wanted) AND item.value->>'literal' IS NOT NULL
		)
		SELECT w.id,
			ARRAY(
				SELECT v.revision FROM entry_versions v WHERE v.entry_id = w.id AND v.literal = w.literal
				ORDER BY v.revision DESC LIMIT $3
			),
			(SELECT count(*) FROM entry_versions v WHERE v.entry_id = w.id AND v.literal = w.literal),
			(
				SELECT count(*) FROM draft_changes c
				WHERE c.workspace_id = $1 AND c.scope_id = w.scope_id
					AND c.environment_id IS NOT DISTINCT FROM w.environment_id AND c.family = 'variable'
					AND c.path = w.path AND c.literal = w.literal
			),
			(
				SELECT count(*) FROM used u
				WHERE u.name = w.path AND u.literal = w.literal AND w.scope_id = ANY (u.lineage)
					AND (w.environment_id IS NULL OR w.environment_id = u.environment_id)
			)
		FROM wanted w`

	entries := make([]uuid.UUID, len(sources))

	for index, found := range sources {
		entries[index] = *found.entry
	}

	rows, err := source.Query(ctx, statement, workspace, entries, listLimit)

	if err != nil {
		return nil, fmt.Errorf("count earlier plaintext: %w", err)
	}

	history := make(map[uuid.UUID]generated.ConversionHistory, len(entries))

	_, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (id uuid.UUID, err error) {
		var found generated.ConversionHistory

		err = row.Scan(&id, &found.RevisionNumbers, &found.RevisionCount, &found.DraftCount, &found.ReleaseCount)
		history[id] = found

		return id, err
	})

	if err != nil {
		return nil, fmt.Errorf("count earlier plaintext: %w", err)
	}

	return history, nil
}

func (conversion conversion) publicPreview() generated.ConversionPreview {
	preview := generated.ConversionPreview{
		To:           conversion.target,
		BaseRevision: conversion.revision,
		Items:        make([]generated.ConversionItem, len(conversion.sources)),
		Violations:   conversion.violations,
	}

	for index, source := range conversion.sources {
		id := *conversion.changes[index].change
		uses := conversion.measured.uses[id]

		preview.Items[index] = generated.ConversionItem{
			EntryID:          *source.entry,
			Name:             source.path,
			ScopeID:          source.scope,
			EnvironmentID:    source.environment,
			Mandatory:        source.mandatory,
			Secret:           conversion.changes[index].secretReference(),
			ApplicationCount: len(uses),
			Applications:     append([]generated.ConversionApplication{}, uses[:min(len(uses), listLimit)]...),
			History:          conversion.findHistory(*source.entry),
			Blockers:         append([]generated.ConversionBlocker{}, conversion.blockers[id]...),
		}
	}

	return preview
}

// publicConversion describes what was converted. Published holds the present entries, whose secrets it names.
func (conversion conversion) publicConversion(published []record, revision *generated.Revision) generated.Conversion {
	converted := generated.Conversion{
		To:       conversion.target,
		Revision: revision,
		DraftID:  conversion.draft,
		Items:    make([]generated.ConvertedVariable, len(conversion.sources)),
	}

	for index, source := range conversion.sources {
		reference := conversion.changes[index].secretReference()

		if reference == nil {
			reference = published[index].secretReference()
		}

		converted.Items[index] = generated.ConvertedVariable{
			EntryID:       *source.entry,
			Name:          source.path,
			ScopeID:       source.scope,
			EnvironmentID: source.environment,
			Secret:        reference,
			History:       conversion.findHistory(*source.entry),
		}
	}

	return converted
}

func (conversion conversion) findHistory(entry uuid.UUID) *generated.ConversionHistory {
	history, ok := conversion.history[entry]

	if !ok {
		return nil
	}

	return &history
}
