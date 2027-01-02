package configuration

import (
	"context"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// span holds the revisions that a revert takes back, after floor and up to ceiling. Entries return to their content at
// floor. Base is the revision that the draft starts from.
type span struct {
	floor, ceiling, base int64
}

// standing says what the caller may do with one entry and whether its environment or its scope is archived.
type standing struct {
	readable, writable, enforceable, archived, frozen bool
}

// skipReasons explains each code of a skipped entry.
var skipReasons = map[string]string{
	"changed_since":        "A later revision changed this entry again.",
	"forbidden":            "You need the config.read and config.write permissions where this entry is held.",
	"enforcement":          "This entry is or was mandatory, so changing it needs the config.enforce permission.",
	"environment_archived": "The environment of this entry is archived.",
	"scope_archived":       "The application or group that holds this entry is archived or deleted.",
	"invalid_selector":     "An application, group, or workspace that this entry selected is no longer beneath it.",
	"secret_unavailable":   "The secret or version is not available to you here.",
	"asset_unavailable":    "The content of this asset version was deleted, or is not available to you.",
	"template_unavailable": "The template version is not available here.",
}

func (handler *Handler) RevertRevision(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	number int64,
) {
	ctx := r.Context()

	var body generated.RevertRequest

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if body.Title == nil {
		body.Title = new(fmt.Sprintf("Revert to revision %d", number))

		if body.Mode == generated.RevertModeUndo {
			body.Title = new(fmt.Sprintf("Undo revision %d", number))
		}
	}

	if err := checkText("title", *body.Title); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var result generated.RevertResult

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		result, err = draftRevert(ctx, tx, workspace, number, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, result)
}

// draftRevert fills a new draft with what returns entries to their earlier content. Every read stops at the draft's
// base, so whatever is published meanwhile becomes an ordinary conflict.
func draftRevert(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	number int64,
	body generated.RevertRequest,
) (generated.RevertResult, error) {
	draft, err := startDraft(ctx, tx, workspace, *body.Title)

	if err != nil {
		return generated.RevertResult{}, err
	}

	covered, err := admitRevert(ctx, tx, workspace, number, draft.BaseRevision, body)

	if err != nil {
		return generated.RevertResult{}, err
	}

	changes, skipped, incomplete, err := planRevert(ctx, tx, workspace, covered, body)

	if err != nil {
		return generated.RevertResult{}, err
	}

	if len(changes) == 0 {
		return generated.RevertResult{}, fault.Unprocessable(
			"nothing_to_revert", "No entry that you may change here differs from its earlier content.",
		).Detailed(map[string]any{"skipped": skipped, "incomplete": incomplete})
	}

	if err := copyVersions(ctx, tx, draft.ID, changes); err != nil {
		return generated.RevertResult{}, err
	}

	if err := creditEditor(ctx, tx, workspace, draft.ID); err != nil {
		return generated.RevertResult{}, err
	}

	details := map[string]any{
		"mode": body.Mode, "revision": number, "changeCount": len(changes), "skippedCount": len(skipped),
	}

	if err := recordDraft(ctx, tx, workspace, draft.ID, "draft.created", details); err != nil {
		return generated.RevertResult{}, err
	}

	draft, err = findDraft(ctx, tx, workspace, draft.ID)

	return generated.RevertResult{Draft: draft, Skipped: skipped, Incomplete: incomplete}, err
}

// admitRevert authorises the chosen place and returns the revisions to take back. The caller's permissions on each
// entry are checked with the entry.
func admitRevert(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	number int64,
	base int64,
	body generated.RevertRequest,
) (span, error) {
	const known = "SELECT EXISTS (SELECT 1 FROM environments WHERE workspace_id = $1 AND id = $2)"

	if err := access.Anywhere(ctx, tx, workspace, access.ConfigRead); err != nil {
		return span{}, err
	}

	if number > base {
		return span{}, fault.Missing("revision")
	}

	if body.ScopeID != nil {
		err := access.Require(ctx, tx, access.Request{
			Workspace: workspace, Permission: access.ConfigRead, Scope: *body.ScopeID, Environment: body.EnvironmentID,
		})

		if err != nil {
			return span{}, err
		}
	} else if body.EnvironmentID != nil {
		var exists bool

		if err := tx.QueryRow(ctx, known, workspace, *body.EnvironmentID).Scan(&exists); err != nil {
			return span{}, fmt.Errorf("read environment: %w", err)
		}

		if !exists {
			return span{}, fault.Missing("environment")
		}
	}

	if body.Mode == generated.RevertModeRestore {
		return span{floor: number, ceiling: base, base: base}, nil
	}

	revision, err := findRevision(ctx, tx, workspace, number)

	if err != nil {
		return span{}, err
	}

	if revision.Move != nil {
		return span{}, fault.Unprocessable(
			"revision_moved", "This revision moved an application or group and wrote no entries. Move it back instead.",
		)
	}

	return span{floor: number - 1, ceiling: number, base: base}, nil
}

// planRevert returns the versions to restore, deletions included, and what is left out. Incomplete tells whether
// something is left out that the caller cannot read.
func planRevert(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	covered span,
	body generated.RevertRequest,
) (changes []record, skipped []generated.RevertSkip, incomplete bool, err error) {
	const statement = "SELECT " + entryColumns + " FROM %s WHERE e.id = ANY ($1) ORDER BY e.path, e.id"

	skipped = []generated.RevertSkip{}

	standings, err := readStandings(ctx, tx, workspace, covered, body)

	if err != nil {
		return nil, nil, false, err
	}

	readable := make([]uuid.UUID, 0, len(standings))

	for id, standing := range standings {
		if standing.readable {
			readable = append(readable, id)
		}
	}

	query := fmt.Sprintf(statement, entrySources(2))

	present, err := queryRecords(ctx, tx, query, readable, covered.base)

	if err != nil {
		return nil, nil, false, err
	}

	former, err := queryRecords(ctx, tx, query, readable, covered.floor)

	if err != nil {
		return nil, nil, false, err
	}

	earlier := make(map[uuid.UUID]record, len(former))

	for _, found := range former {
		earlier[*found.entry] = found
	}

	skip := func(found record, code string) {
		skipped = append(skipped, generated.RevertSkip{
			EntryID: *found.entry, ScopeID: found.scope, EnvironmentID: found.environment, Kind: found.kind,
			Path: found.path, Code: code, Message: skipReasons[code],
		})
	}

	candidates := make([]record, 0, len(present))

	for _, found := range present {
		wanted, exists := earlier[*found.entry]

		if !exists {
			wanted = found
			wanted.deleted = true
		}

		if (found.deleted && wanted.deleted) || (found.deleted == wanted.deleted && samePayload(found, wanted)) {
			continue
		}

		standing := standings[*found.entry]
		enforced := (found.mandatory && !found.deleted) || (wanted.mandatory && !wanted.deleted)

		switch {
		case body.Mode == generated.RevertModeUndo && *found.revision != covered.ceiling:
			skip(found, "changed_since")
		case !standing.writable:
			skip(found, "forbidden")
		case standing.frozen:
			skip(found, "scope_archived")
		case enforced && !standing.enforceable:
			skip(found, "enforcement")
		case standing.archived && !wanted.deleted:
			skip(found, "environment_archived")
		default:
			candidates = append(candidates, wanted)
		}
	}

	refused, err := refuseReferences(ctx, tx, workspace, candidates)

	if err != nil {
		return nil, nil, false, err
	}

	for index, wanted := range candidates {
		if refused[index] == "" {
			changes = append(changes, wanted)
		} else {
			skip(wanted, refused[index])
		}
	}

	return changes, skipped, len(readable) < len(standings), nil
}

// readStandings finds the entries that a revision in the span wrote within the chosen scope and environment.
func readStandings(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	covered span,
	body generated.RevertRequest,
) (map[uuid.UUID]standing, error) {
	statement := `
		SELECT e.id, ` + readableEntry(ctx, 7) + `,
			` + access.ScopedClause(ctx, "e.scope_id", "e.environment_id", 7) + `
				AND ` + access.ScopedClause(ctx, "e.scope_id", "e.environment_id", 9) + `,
			` + access.ScopedClause(ctx, "e.scope_id", "e.environment_id", 11) + `, coalesce(stage.archived_at IS NOT NULL, false),
			s.archived_at IS NOT NULL
		FROM ` + entrySources(2) + `
		JOIN scopes s ON s.id = e.scope_id
		LEFT JOIN environments stage ON stage.id = e.environment_id
		WHERE e.workspace_id = $1 AND ($3::uuid IS NULL OR $3 = ANY (s.lineage))
			AND ($4::uuid IS NULL OR e.environment_id = $4) AND EXISTS (
				SELECT 1 FROM entry_versions written
				WHERE written.entry_id = e.id AND written.revision > $5 AND written.revision <= $6
			)`

	subject := access.Subject(ctx)

	rows, err := tx.Query(
		ctx, statement, workspace, covered.base, body.ScopeID, body.EnvironmentID, covered.floor, covered.ceiling,
		subject, access.Allowed(ctx, access.ConfigRead), subject, access.Allowed(ctx, access.ConfigWrite),
		subject, access.Allowed(ctx, access.ConfigEnforce),
	)

	if err != nil {
		return nil, fmt.Errorf("read changed entries: %w", err)
	}

	var id uuid.UUID
	var found standing

	standings := map[uuid.UUID]standing{}
	fields := []any{&id, &found.readable, &found.writable, &found.enforceable, &found.archived, &found.frozen}

	_, err = pgx.ForEachRow(rows, fields, func() error {
		standings[id] = found

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("read changed entries: %w", err)
	}

	return standings, nil
}

// refuseReferences returns for each version the code of the first reference that no longer holds, or an empty string.
func refuseReferences(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	versions []record,
) ([]string, error) {
	refused := make([]string, len(versions))

	for _, check := range []struct {
		code string

		find func(context.Context, database.Source, uuid.UUID, []record) ([]bool, error)
	}{
		{"invalid_selector", usableSelectors},
		{"template_unavailable", usableTemplates},
		{"secret_unavailable", usableSecrets},
		{"asset_unavailable", usableAssets},
	} {
		usable, err := check.find(ctx, tx, workspace, versions)

		if err != nil {
			return nil, err
		}

		for index := range versions {
			if refused[index] == "" && !usable[index] && !versions[index].deleted {
				refused[index] = check.code
			}
		}
	}

	return refused, nil
}

// usableSelectors tells for each version whether every scope it selects is the entry's own or beneath it.
func usableSelectors(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	versions []record,
) ([]bool, error) {
	const statement = `
		SELECT DISTINCT holder.id, beneath.id FROM scopes beneath
		JOIN scopes holder ON holder.id = ANY (beneath.lineage)
		WHERE beneath.workspace_id = $1 AND beneath.id = ANY ($2) AND holder.id = ANY ($3)`

	var selected, holders []uuid.UUID

	usable := make([]bool, len(versions))

	for _, version := range versions {
		selectors := selectedScopes(version)

		if len(selectors) > 0 {
			selected = append(selected, selectors...)
			holders = append(holders, version.scope)
		}
	}

	covered := map[[2]uuid.UUID]bool{}

	if len(selected) > 0 {
		rows, err := source.Query(ctx, statement, workspace, selected, holders)

		if err != nil {
			return nil, fmt.Errorf("read selected scopes: %w", err)
		}

		var pair [2]uuid.UUID

		_, err = pgx.ForEachRow(rows, []any{&pair[0], &pair[1]}, func() error {
			covered[pair] = true

			return nil
		})

		if err != nil {
			return nil, fmt.Errorf("read selected scopes: %w", err)
		}
	}

	for index, version := range versions {
		usable[index] = true

		for _, scope := range selectedScopes(version) {
			usable[index] = usable[index] && covered[[2]uuid.UUID{version.scope, scope}]
		}
	}

	return usable, nil
}

func selectedScopes(version record) []uuid.UUID {
	return append(append(make([]uuid.UUID, 0, len(version.include)+len(version.exclude)), version.include...),
		version.exclude...)
}

// copyVersions writes published versions into an empty draft as they are, and keeps their assets from collection.
func copyVersions(ctx context.Context, tx pgx.Tx, draft uuid.UUID, versions []record) error {
	const statement = `
		INSERT INTO draft_changes (id, workspace_id, draft_id, scope_id, environment_id, kind, path, deleted, mandatory,
			include, exclude, digest, executable, template, patch, literal, secret_id, secret_version, workload,
			asset_id, asset_version, allowed)
		SELECT wanted.change, e.workspace_id, $1::uuid, e.scope_id, e.environment_id, v.kind, e.path, false, v.mandatory,
			v.include, v.exclude, v.digest, v.executable, v.template, v.patch, v.literal, v.secret_id, v.secret_version,
			v.workload, v.asset_id, v.asset_version, v.allowed
		FROM unnest($2::uuid[], $3::uuid[], $4::bigint[], $5::boolean[]) AS wanted (change, entry, revision, deleted)
		JOIN entries e ON e.id = wanted.entry
		JOIN entry_versions v ON v.entry_id = e.id AND v.revision = wanted.revision
		WHERE NOT wanted.deleted
		UNION ALL
		SELECT wanted.change, e.workspace_id, $1::uuid, e.scope_id, e.environment_id, v.kind, e.path, true, false, '{}', '{}',
			NULL, false, false, NULL, NULL, NULL, NULL, NULL, NULL, NULL, '{}'
		FROM unnest($2::uuid[], $3::uuid[], $4::bigint[], $5::boolean[]) AS wanted (change, entry, revision, deleted)
		JOIN entries e ON e.id = wanted.entry
		JOIN entry_versions v ON v.entry_id = e.id AND v.revision = wanted.revision
		WHERE wanted.deleted`

	changes := make([]uuid.UUID, len(versions))
	entries := make([]uuid.UUID, len(versions))
	revisions := make([]int64, len(versions))
	deletions := make([]bool, len(versions))

	for index, version := range versions {
		id, err := uuid.NewV7()

		if err != nil {
			return fmt.Errorf("create change ID: %w", err)
		}

		changes[index] = id
		entries[index] = *version.entry
		revisions[index] = *version.revision
		deletions[index] = version.deleted
	}

	assets, pinned := listAssets(versions)

	if err := holdAssets(ctx, tx, assets, pinned, true); err != nil {
		return err
	}

	copied, err := tx.Exec(ctx, statement, draft, changes, entries, revisions, deletions)

	if err != nil {
		return fmt.Errorf("copy entry versions: %w", err)
	}

	if copied.RowsAffected() != int64(len(versions)) {
		return fmt.Errorf("copied %d of %d entry versions", copied.RowsAffected(), len(versions))
	}

	return nil
}
