package configuration

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/intake"
	"github.com/vontask/runtime/internal/patch"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
)

const fileLimit = 1 << 20

func (handler *Handler) ListChanges(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	draft generated.DraftPath,
	params generated.ListChangesParams,
) {
	const statement = `
		SELECT ` + changeColumns + ` FROM` + changeSources + `
		WHERE x.workspace_id = $1 AND x.draft_id = $2 AND ($3::uuid IS NULL OR x.id > $3)
		ORDER BY x.id LIMIT $4`

	ctx := r.Context()

	if _, err := findDraft(ctx, handler.pool, workspace, draft); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	after, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)

	records, err := queryRecords(ctx, handler.pool, statement, workspace, draft, after, limit+1)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	records, next, err := httpapi.Paginate(records, limit, func(found record) uuid.UUID {
		return *found.change
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items := make([]generated.Change, len(records))

	for index, found := range records {
		items[index] = found.publicChange()
	}

	httpapi.Respond(w, r, http.StatusOK, generated.ChangePage{Items: items, NextCursor: next})
}

func (handler *Handler) ReadChange(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	draft generated.DraftPath,
	id uuid.UUID,
) {
	ctx := r.Context()

	if _, err := findDraft(ctx, handler.pool, workspace, draft); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	found, err := findChange(ctx, handler.pool, workspace, draft, id)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.sendRecord(w, r, workspace, found)
}

func (handler *Handler) RemoveChange(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	draft generated.DraftPath,
	id uuid.UUID,
) {
	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		return editDraft(ctx, tx, workspace, draft, func() ([]record, error) {
			found, err := findChange(ctx, tx, workspace, draft, id)

			if err != nil {
				return nil, err
			}

			if _, err := tx.Exec(ctx, "DELETE FROM draft_changes WHERE id = $1", id); err != nil {
				return nil, fmt.Errorf("remove change: %w", err)
			}

			return []record{found}, nil
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

func (handler *Handler) PutChange(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	draft generated.DraftPath,
) {
	ctx := r.Context()

	var body generated.ChangePut

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var change record

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		change, err = handler.putChange(ctx, tx, workspace, draft, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, change.publicChange())
}

// putChange is the only way in which content enters a draft.
func (handler *Handler) putChange(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	draft uuid.UUID,
	body generated.ChangePut,
) (record, error) {
	change, content, err := parseChange(body)

	if err != nil {
		return record{}, err
	}

	return handler.storeChange(ctx, tx, workspace, draft, change, submission{
		content: content, inherit: body.Template == nil, choice: intake.NewChoice(body.Credentials),
	})
}

// storeChange examines a change and writes it to the draft, together with the variables that extraction adds.
func (handler *Handler) storeChange(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	draft uuid.UUID,
	change record,
	given submission,
) (record, error) {
	change.draft = draft

	err := editDraft(ctx, tx, workspace, draft, func() (_ []record, err error) {
		if err := admitChange(ctx, tx, workspace, change); err != nil {
			return nil, err
		}

		change, err = pinAsset(ctx, tx, workspace, change)

		if err != nil {
			return nil, err
		}

		examined, added, err := handler.examineChange(ctx, tx, workspace, draft, change, given)

		if err != nil {
			return nil, err
		}

		if examined.change.digest != nil {
			if _, err := StoreBlob(ctx, tx, workspace, examined.content); err != nil {
				return nil, err
			}
		}

		change, err = saveChange(ctx, tx, workspace, draft, examined.change)

		if err != nil {
			return nil, err
		}

		written := []record{change}

		for _, variable := range added {
			saved, err := saveChange(ctx, tx, workspace, draft, variable)

			if err != nil {
				return nil, err
			}

			written = append(written, saved)
		}

		change.report = examined.describe(written)

		return written, nil
	})

	return change, err
}

// parseChange checks everything that needs no database and returns a file's bytes separately.
func parseChange(body generated.ChangePut) (record, []byte, error) {
	change := record{
		scope:       body.ScopeID,
		environment: body.EnvironmentID,
		kind:        body.Kind,
		path:        body.Path,
		include:     []uuid.UUID{},
		exclude:     []uuid.UUID{},
		deleted:     body.Delete != nil && *body.Delete,
	}

	if err := checkKey(change.kind, change.path); err != nil {
		return record{}, nil, err
	}

	if err := checkPayload(body, change.deleted); err != nil {
		return record{}, nil, err
	}

	if body.Template != nil && (change.deleted || change.kind != generated.EntryKindPatch) {
		return record{}, nil, fault.Invalid("Only an override has the template property. A file has its own.")
	}

	if change.deleted {
		return change, nil, nil
	}

	change.mandatory = body.Mandatory != nil && *body.Mandatory

	if body.Include != nil {
		change.include = append(change.include, *body.Include...)
	}

	if body.Exclude != nil {
		change.exclude = append(change.exclude, *body.Exclude...)
	}

	if len(change.include) > 0 && len(change.exclude) > 0 {
		return record{}, nil, fault.Invalid("A change cannot use both include and exclude.")
	}

	switch change.kind {
	case generated.EntryKindFile:
		content, err := decodeFile(*body.File)

		if err != nil {
			return record{}, nil, err
		}

		digest := release.HashContent(content)

		change.digest = &digest
		change.executable = body.File.Executable != nil && *body.File.Executable
		change.template = body.File.Template != nil && *body.File.Template

		return change, content, nil
	case generated.EntryKindPatch:
		change.patch = *body.Patch
		change.template = body.Template != nil && *body.Template

		return change, nil, checkPatch(change.path, change.patch)
	case generated.EntryKindVariable:
		return change, nil, assignSource(&change, *body.Variable)
	case generated.EntryKindWorkload:
		change.workload = *body.Workload

		return change, nil, checkWorkload(change.workload)
	case generated.EntryKindAsset:
		change.asset.id = &body.Asset.ID
		change.asset.version = body.Asset.Version
		change.executable = body.Asset.Executable != nil && *body.Asset.Executable
	}

	return change, nil, nil
}

func checkKey(kind generated.EntryKind, path string) error {
	switch kind {
	case generated.EntryKindVariable:
		if !resolve.ValidVariableName(path) {
			return fault.Unprocessable(
				resolve.CodeEntry, "Variable names use lowercase letters, digits, and hyphens, joined by dots.",
			)
		}

		if strings.HasPrefix(path, resolve.Prefix) {
			return fault.Unprocessable(resolve.CodeReserved, "Names starting with runtime. are supplied by the agent.")
		}
	case generated.EntryKindWorkload:
		if path != resolve.WorkloadPath {
			return fault.Unprocessable(resolve.CodePath, "A workload entry's path must be workload.")
		}
	default:
		if err := release.CheckPath(path); err != nil {
			return fault.Unprocessable(resolve.CodePath, "The path cannot be written on every supported filesystem.")
		}
	}

	return nil
}

// checkPayload requires the property named by the kind and no other.
func checkPayload(body generated.ChangePut, deleted bool) error {
	for _, property := range []struct {
		kind generated.EntryKind

		present bool
	}{
		{generated.EntryKindFile, body.File != nil},
		{generated.EntryKindPatch, body.Patch != nil},
		{generated.EntryKindVariable, body.Variable != nil},
		{generated.EntryKindWorkload, body.Workload != nil},
		{generated.EntryKindAsset, body.Asset != nil},
	} {
		wanted := property.kind == body.Kind && !deleted

		if wanted && !property.present {
			return fault.Invalid("This change needs the " + string(property.kind) + " property.")
		}

		if !wanted && property.present {
			return fault.Invalid("This change cannot have the " + string(property.kind) + " property.")
		}
	}

	return nil
}

func decodeFile(input generated.FileInput) ([]byte, error) {
	if (input.Text == nil) == (input.Base64 == nil) {
		return nil, fault.Invalid("A file needs exactly one of text and base64.")
	}

	var content []byte

	if input.Text != nil {
		content = []byte(*input.Text)
	} else {
		decoded, err := base64.StdEncoding.DecodeString(*input.Base64)

		if err != nil {
			return nil, fault.Invalid("The file is not valid base64.")
		}

		content = decoded
	}

	if len(content) > fileLimit {
		return nil, refuseSize()
	}

	return content, nil
}

func checkPatch(path string, content []byte) error {
	if _, err := patch.DetectFormat(path); err != nil {
		return explainPatch(err)
	}

	if _, err := patch.ParsePatch(content); err != nil {
		return explainPatch(err)
	}

	return nil
}

func explainPatch(err error) error {
	var failure *patch.Error

	if !errors.As(err, &failure) {
		return fmt.Errorf("check patch: %w", err)
	}

	message := "The override cannot be used: " + failure.Reason + "."

	if failure.Path != "" {
		message = "The override cannot be used at " + failure.Path + ": " + failure.Reason + "."
	}

	return fault.Unprocessable(string(failure.Code), message)
}

func checkWorkload(content []byte) error {
	if len(content) > fileLimit {
		return fault.New(http.StatusRequestEntityTooLarge, "workload_too_large", "A workload is limited to 1 MiB.")
	}

	var document map[string]json.RawMessage

	if err := json.Unmarshal(content, &document); err != nil || document == nil {
		return fault.Unprocessable(resolve.CodeWorkload, "A workload must be a JSON object.")
	}

	if _, err := resolve.ReadTemplate(content); err != nil {
		return fault.Unprocessable(resolve.CodeWorkload, "Invalid workload: "+err.Error()+".")
	}

	return nil
}

func assignSource(change *record, source generated.VariableSource) error {
	if (source.Literal == nil) == (source.Secret == nil) {
		return fault.Invalid("A variable needs exactly one of literal and secret.")
	}

	if source.Literal != nil {
		// PostgreSQL text cannot hold this byte, and silently removing it would change the value.
		if strings.ContainsRune(*source.Literal, 0) {
			return fault.Invalid("A literal cannot contain a null character.")
		}

		change.literal = source.Literal

		return nil
	}

	change.secret = &source.Secret.ID
	change.version = source.Secret.Version

	return nil
}

// admitChange authorises a change and checks what it refers to.
func admitChange(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, change record) error {
	const archived = `
		SELECT EXISTS (SELECT 1 FROM environments WHERE workspace_id = $1 AND id = $2 AND archived_at IS NOT NULL)`

	const selected = `
		SELECT count(*) = cardinality($3::uuid[]) FROM unnest($3::uuid[]) AS wanted (id)
		JOIN scopes s ON s.id = wanted.id AND s.workspace_id = $1 AND $2 = ANY (s.lineage)`

	const published = `
		SELECT EXISTS (
			SELECT 1 FROM entries e JOIN entry_versions v ON v.entry_id = e.id AND v.revision = e.revision
			WHERE e.scope_id = $1 AND e.environment_id IS NOT DISTINCT FROM $2 AND e.path = $3 AND e.family = $4
				AND NOT v.deleted
		)`

	if change.scope == uuid.Nil {
		return fault.Missing("scope")
	}

	request := access.Request{
		Workspace:   workspace,
		Permission:  access.ConfigWrite,
		Scope:       change.scope,
		Environment: change.environment,
	}

	if mandate, ok := entrusted(ctx); ok {
		places := []Place{change.changedPlace()}

		if err := mandate.AdmitPlaces(ctx, tx, workspace, access.ConfigWrite, places); err != nil {
			return err
		}
	} else if err := access.Require(ctx, tx, request); err != nil {
		return err
	}

	if err := protectMandatory(ctx, tx, workspace, change); err != nil {
		return err
	}

	var holds bool

	if change.deleted {
		row := tx.QueryRow(ctx, published, change.scope, change.environment, change.path, change.keyFamily())

		if err := row.Scan(&holds); err != nil {
			return fmt.Errorf("read published entry: %w", err)
		}

		if !holds {
			return fault.Unprocessable("nothing_to_delete", "No published entry has this application, group, or workspace, environment, and path.")
		}

		return nil
	}

	if err := tx.QueryRow(ctx, archived, workspace, change.environment).Scan(&holds); err != nil {
		return fmt.Errorf("read environment: %w", err)
	}

	if holds {
		return fault.Conflict("environment_archived", "This environment is archived.")
	}

	selectors := append(change.include, change.exclude...)

	if err := tx.QueryRow(ctx, selected, workspace, change.scope, selectors).Scan(&holds); err != nil {
		return fmt.Errorf("read selected scopes: %w", err)
	}

	if !holds {
		return fault.Unprocessable("invalid_selector", "Every selected application or group must be the one that "+
			"holds the entry, or beneath it.")
	}

	if err := checkTemplates(ctx, tx, workspace, []record{change}); err != nil {
		return err
	}

	if change.secret == nil {
		return nil
	}

	return checkSecrets(ctx, tx, workspace, []record{change})
}

func (record record) keyFamily() string {
	switch record.kind {
	case generated.EntryKindVariable, generated.EntryKindWorkload:
		return string(record.kind)
	}

	return "content"
}

// checkSecrets confirms that each referenced secret belongs to the entry's scope or an ancestor and to no narrower
// environment, and that the caller may use it at its own scope. A secret with a staged value for the draft is part of what
// the draft proposes, so whoever may publish the draft may use it there. The application will receive the value, so inheriting
// the scope is not enough: a developer of one application must not obtain a secret shared by others.
func checkSecrets(ctx context.Context, source database.Source, workspace uuid.UUID, changes []record) error {
	usable, err := usableSecrets(ctx, source, workspace, changes)

	if err != nil {
		return err
	}

	if slices.Contains(usable, false) {
		return fault.Unprocessable(
			"secret_unavailable",
			"A referenced secret or version does not exist, belongs to another application, group, or workspace or to another environment, or is not "+
				"available to you.",
		)
	}

	return nil
}

// usableSecrets tells for each change whether it may keep its reference. One without a reference always may.
func usableSecrets(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	changes []record,
) ([]bool, error) {
	statement := `
		SELECT wanted.position FROM unnest($2::uuid[], $3::uuid[], $4::uuid[], $5::int[], $8::int[], $9::uuid[])
			AS wanted (secret, scope, environment, version, position, draft)
		JOIN secrets n ON n.workspace_id = $1 AND n.id = wanted.secret
		JOIN scopes s ON s.workspace_id = $1 AND s.id = wanted.scope
		WHERE n.scope_id = ANY (s.lineage)
			AND (n.environment_id IS NULL OR n.environment_id = wanted.environment)
			AND (wanted.version IS NULL OR wanted.version <= n.latest_version)
			AND ((n.latest_version > 0 AND ` + access.ScopedClause(ctx, "n.scope_id", "n.environment_id", 6) + `) OR EXISTS (
				SELECT 1 FROM secret_stages g WHERE g.secret_id = n.id AND g.draft_id = wanted.draft
			))`

	var secrets, scopes, environments []*uuid.UUID
	var versions []*int
	var positions []int
	var drafts []uuid.UUID

	usable := make([]bool, len(changes))

	for index, change := range changes {
		// A conversion keeps the secret of the published entry, and needs more than permission to read it.
		usable[index] = change.secret == nil || change.conversion != nil

		if usable[index] {
			continue
		}

		secrets = append(secrets, change.secret)
		scopes = append(scopes, &change.scope)
		environments = append(environments, change.environment)
		versions = append(versions, change.version)
		positions = append(positions, index)
		drafts = append(drafts, change.draft)
	}

	if len(secrets) == 0 {
		return usable, nil
	}

	subject := access.Subject(ctx)
	roles := access.Allowed(ctx, access.SecretUse)

	rows, err := source.Query(
		ctx, statement, workspace, secrets, scopes, environments, versions, subject, roles, positions, drafts,
	)

	if err != nil {
		return nil, fmt.Errorf("read referenced secrets: %w", err)
	}

	if err := markUsable(rows, usable); err != nil {
		return nil, fmt.Errorf("read referenced secrets: %w", err)
	}

	return usable, nil
}

// markUsable sets the positions that the rows hold.
func markUsable(rows pgx.Rows, usable []bool) error {
	var position int

	_, err := pgx.ForEachRow(rows, []any{&position}, func() error {
		usable[position] = true

		return nil
	})

	return err
}

func saveChange(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	draft uuid.UUID,
	change record,
) (record, error) {
	const statement = `
		INSERT INTO draft_changes AS c (id, workspace_id, draft_id, scope_id, environment_id, kind, path, deleted,
			mandatory, include, exclude, digest, executable, template, patch, literal, secret_id, secret_version,
			workload, asset_id, asset_version, allowed)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22)
		ON CONFLICT (draft_id, scope_id, environment_id, family, path) DO UPDATE SET kind = excluded.kind,
			deleted = excluded.deleted, mandatory = excluded.mandatory, include = excluded.include,
			exclude = excluded.exclude, digest = excluded.digest, executable = excluded.executable,
			template = excluded.template, patch = excluded.patch, literal = excluded.literal,
			secret_id = excluded.secret_id, secret_version = excluded.secret_version, workload = excluded.workload,
			asset_id = excluded.asset_id, asset_version = excluded.asset_version, conversion = NULL,
			allowed = excluded.allowed, updated_at = now()
		RETURNING id`

	id, err := uuid.NewV7()

	if err != nil {
		return record{}, fmt.Errorf("create change ID: %w", err)
	}

	row := tx.QueryRow(
		ctx,
		statement,
		id,
		workspace,
		draft,
		change.scope,
		change.environment,
		change.kind,
		change.path,
		change.deleted,
		change.mandatory,
		change.include,
		change.exclude,
		change.digest,
		change.executable,
		change.template,
		change.patch,
		change.literal,
		change.secret,
		change.version,
		change.workload,
		change.asset.id,
		change.asset.version,
		append([]string{}, change.allowed...),
	)

	if err := row.Scan(&id); err != nil {
		return record{}, fmt.Errorf("save change: %w", err)
	}

	return findChange(ctx, tx, workspace, draft, id)
}

func findChange(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	draft uuid.UUID,
	id uuid.UUID,
) (record, error) {
	const statement = `
		SELECT ` + changeColumns + ` FROM` + changeSources + `
		WHERE x.workspace_id = $1 AND x.draft_id = $2 AND x.id = $3`

	records, err := queryRecords(ctx, source, statement, workspace, draft, id)

	if err != nil {
		return record{}, err
	}

	if len(records) == 0 {
		return record{}, fault.Missing("change")
	}

	return records[0], nil
}
