// Package templates keeps versioned descriptions of applications. Configuration pins their versions, and the resolver
// alone turns one into a release.
package templates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/intake"
	"github.com/vontask/runtime/internal/control/quotas"
	"github.com/vontask/runtime/internal/control/secrets"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
	"github.com/vontask/runtime/internal/template"
)

const (
	templateColumns = `t.id, t.scope_id, t.name, t.description, t.latest_version, t.created_at, t.updated_at,
		t.archived_at`

	versionColumns = `v.template_id, v.version, v.digest, v.note, v.origin, v.author_kind, v.author_id, v.author_name,
		v.created_at`
)

// Handler serves templates and their versions.
type Handler struct {
	pool *pgxpool.Pool

	vault *secrets.Vault

	policies intake.Policies
}

// NewHandler takes the vault that receives extracted credentials, and the policies for examining definitions.
func NewHandler(pool *pgxpool.Pool, vault *secrets.Vault, policies intake.Policies) *Handler {
	return &Handler{pool: pool, vault: vault, policies: policies}
}

func (handler *Handler) ListTemplates(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListTemplatesParams,
) {
	ctx := r.Context()
	statement := `
		SELECT ` + templateColumns + ` FROM templates t
		WHERE t.workspace_id = $1 AND ($2::uuid IS NULL OR t.id < $2) AND ($3::uuid IS NULL OR t.scope_id = $3)
			AND ($4 OR t.archived_at IS NULL) AND ` + configuration.ReadableTemplate(ctx, 5) + `
		ORDER BY t.id DESC LIMIT $7`

	if err := access.Anywhere(ctx, handler.pool, workspace, access.ConfigRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	before, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	archived := params.Archived != nil && *params.Archived
	subject, roles := access.Subject(ctx), access.Allowed(ctx, access.ConfigRead)

	found, err := collect(
		ctx, handler.pool, scanTemplate, statement, workspace, before, params.ScopeID, archived, subject, roles, limit+1,
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := httpapi.Paginate(found, limit, func(item generated.Template) uuid.UUID {
		return item.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.TemplatePage{Items: items, NextCursor: next})
}

func (handler *Handler) GetTemplate(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.TemplatePath,
) {
	found, err := find(r.Context(), handler.pool, workspace, id)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, found)
}

func (handler *Handler) CreateTemplate(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()

	var body generated.TemplateCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var created generated.Template

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		created, err = handler.AddTemplate(ctx, tx, workspace, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, created)
}

// AddTemplate creates a template with its first version as the context's principal.
func (handler *Handler) AddTemplate(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.TemplateCreate,
) (generated.Template, error) {
	created := generated.Template{ScopeID: body.ScopeID, Name: body.Name}

	if body.Description != nil {
		created.Description = *body.Description
	}

	fresh, err := prepare(body.Definition, body.Note)

	if err != nil {
		return created, err
	}

	if created, err = create(ctx, tx, workspace, created); err != nil {
		return created, err
	}

	examined, err := handler.examine(ctx, tx, workspace, created, fresh, body.Credentials)

	if err != nil {
		return created, err
	}

	if _, err := add(ctx, tx, workspace, created, examined); err != nil {
		return created, err
	}

	created.LatestVersion, created.Credentials = 1, examined.credentials

	return created, record(ctx, tx, workspace, created, "template.created", map[string]any{"digest": examined.digest})
}

func (handler *Handler) UpdateTemplate(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.TemplatePath,
) {
	const statement = `
		UPDATE templates t SET name = coalesce($2, name), description = coalesce($3, description), updated_at = now()
		WHERE id = $1 RETURNING ` + templateColumns

	ctx := r.Context()

	var body generated.TemplateUpdate
	var changed generated.Template

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if _, err := hold(ctx, tx, workspace, id); err != nil {
			return err
		}

		for _, text := range []*string{body.Name, body.Description} {
			if text != nil && hasControls(*text) {
				return refuseText()
			}
		}

		if body.Name != nil && strings.TrimSpace(*body.Name) == "" {
			return fault.Invalid("A template needs a name.")
		}

		found, err := collect(ctx, tx, scanTemplate, statement, id, body.Name, body.Description)

		if err != nil {
			return explain(err)
		}

		changed = found[0]

		return record(ctx, tx, workspace, changed, "template.updated", nil)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, changed)
}

func (handler *Handler) ArchiveTemplate(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.TemplatePath,
) {
	const statement = "UPDATE templates SET archived_at = now(), updated_at = now() WHERE id = $1"

	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		found, err := hold(ctx, tx, workspace, id)

		if errors.Is(err, errArchived) {
			return nil
		}

		if err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, statement, id); err != nil {
			return fmt.Errorf("archive template: %w", err)
		}

		return record(ctx, tx, workspace, found, "template.archived", nil)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

func (handler *Handler) RestoreTemplate(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.TemplatePath,
) {
	ctx := r.Context()
	var restored generated.Template

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT 1 FROM templates WHERE workspace_id = $1 AND id = $2 FOR UPDATE",
			workspace, id); err != nil {
			return fmt.Errorf("lock template: %w", err)
		}

		found, err := find(ctx, tx, workspace, id)

		if err != nil {
			return err
		}

		if err := admit(ctx, tx, workspace, found.ScopeID); err != nil {
			return err
		}

		if found.ArchivedAt == nil {
			restored = found

			return nil
		}

		updated, err := collect(
			ctx, tx, scanTemplate,
			`UPDATE templates AS t SET archived_at = NULL, updated_at = now()
			WHERE t.workspace_id = $1 AND t.id = $2 RETURNING `+templateColumns,
			workspace, id,
		)

		if err != nil {
			return explain(err)
		}

		restored = updated[0]

		return record(ctx, tx, workspace, restored, "template.restored", nil)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, restored)
}

func (handler *Handler) ListTemplateUses(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.TemplatePath,
	params generated.ListTemplateUsesParams,
) {
	ctx := r.Context()

	statement := `
		SELECT e.id, e.scope_id, scope_path(s.lineage), e.environment_id, (x.workload->'template'->>'version')::int
		FROM entries e JOIN entry_versions x ON x.entry_id = e.id AND x.revision = e.revision
		JOIN scopes s ON s.id = e.scope_id
		WHERE e.workspace_id = $1 AND e.family = 'workload' AND NOT x.deleted
			AND x.workload->'template'->>'id' = $2::text AND ($3::uuid IS NULL OR e.id > $3)
			AND ` + access.ScopedClause(ctx, "e.scope_id", "e.environment_id", 4) + `
		ORDER BY e.id LIMIT $6`

	if _, err := find(ctx, handler.pool, workspace, id); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	after, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	subject, roles := access.Subject(ctx), access.Allowed(ctx, access.ConfigRead)

	scan := func(row pgx.CollectableRow) (found generated.TemplateUse, err error) {
		err = row.Scan(&found.EntryID, &found.ScopeID, &found.ScopePath, &found.EnvironmentID, &found.Version)

		return found, err
	}

	found, err := collect(
		ctx, handler.pool, scan, statement, workspace, id.String(), after, subject, roles, limit+1,
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := httpapi.Paginate(found, limit, func(item generated.TemplateUse) uuid.UUID {
		return item.EntryID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.TemplateUsePage{Items: items, NextCursor: next})
}

func find(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
) (generated.Template, error) {
	statement := `
		SELECT ` + templateColumns + ` FROM templates t
		WHERE t.workspace_id = $1 AND t.id = $2 AND ` + configuration.ReadableTemplate(ctx, 3)

	subject, roles := access.Subject(ctx), access.Allowed(ctx, access.ConfigRead)
	found, err := collect(ctx, source, scanTemplate, statement, workspace, id, subject, roles)

	if err == nil && len(found) == 0 {
		err = fault.Missing("template")
	}

	if err != nil {
		return generated.Template{}, err
	}

	return found[0], nil
}

// errArchived is a refusal that only archiving again may ignore.
var errArchived = fault.Conflict("template_archived", "This template is archived.")

// hold authorises a change to a template and keeps others from changing it until the transaction ends.
func hold(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID) (generated.Template, error) {
	const lock = "SELECT 1 FROM templates WHERE workspace_id = $1 AND id = $2 FOR UPDATE"

	if _, err := tx.Exec(ctx, lock, workspace, id); err != nil {
		return generated.Template{}, fmt.Errorf("lock template: %w", err)
	}

	found, err := find(ctx, tx, workspace, id)

	if err != nil {
		return found, err
	}

	if err := admit(ctx, tx, workspace, found.ScopeID); err != nil {
		return found, err
	}

	if found.ArchivedAt != nil {
		return found, errArchived
	}

	return found, nil
}

func admit(ctx context.Context, source database.Source, workspace uuid.UUID, scope uuid.UUID) error {
	if scope == uuid.Nil {
		return fault.Missing("scope")
	}

	return access.Require(ctx, source, access.Request{
		Workspace: workspace, Permission: access.ConfigWrite, Scope: scope,
	})
}

func create(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	wanted generated.Template,
) (generated.Template, error) {
	const statement = `
		INSERT INTO templates AS t (id, workspace_id, scope_id, name, description, creator_kind, creator_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING ` + templateColumns

	if err := admit(ctx, tx, workspace, wanted.ScopeID); err != nil {
		return wanted, err
	}

	if hasControls(wanted.Name) || hasControls(wanted.Description) {
		return wanted, refuseText()
	}

	if strings.TrimSpace(wanted.Name) == "" {
		return wanted, fault.Invalid("A template needs a name.")
	}

	if err := quotas.Check(ctx, tx, quotas.Request{
		Workspace: workspace, Resource: quotas.ResourceTemplates, Scope: wanted.ScopeID, Amount: 1,
	}); err != nil {
		return wanted, err
	}

	id, err := uuid.NewV7()

	if err != nil {
		return wanted, fmt.Errorf("create template ID: %w", err)
	}

	author := access.Author(ctx)
	found, err := collect(
		ctx, tx, scanTemplate, statement, id, workspace, wanted.ScopeID, wanted.Name, wanted.Description,
		author.Kind, author.Identifier(),
	)

	if err != nil {
		return wanted, explain(err)
	}

	return found[0], nil
}

func explain(err error) error {
	if database.Constraint(err) == "templates_name" {
		return fault.Conflict("name_taken", "Another template at this application, group, or workspace already has this name.")
	}

	return err
}

func refuseText() error {
	return fault.Invalid("A name, description, or note cannot contain control characters.")
}

func hasControls(text string) bool {
	return strings.ContainsFunc(text, func(letter rune) bool {
		return unicode.IsControl(letter) && letter != '\n' && letter != '\t' && letter != '\r'
	})
}

func record(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	found generated.Template,
	action string,
	details map[string]any,
) error {
	described := map[string]any{"name": found.Name, "version": found.LatestVersion}

	for name, value := range details {
		described[name] = value
	}

	return audit.Write(ctx, tx, audit.Record{
		Workspace: workspace, Action: action, Kind: "template", Resource: found.ID, Scope: found.ScopeID,
		Details: described,
	})
}

func collect[Item any](
	ctx context.Context,
	source database.Source,
	scan pgx.RowToFunc[Item],
	statement string,
	arguments ...any,
) ([]Item, error) {
	rows, err := source.Query(ctx, statement, arguments...)

	if err != nil {
		return nil, fmt.Errorf("query templates: %w", err)
	}

	items, err := pgx.CollectRows(rows, scan)

	if err != nil {
		return nil, fmt.Errorf("query templates: %w", err)
	}

	return items, nil
}

func scanTemplate(row pgx.CollectableRow) (generated.Template, error) {
	var found generated.Template

	err := row.Scan(
		&found.ID, &found.ScopeID, &found.Name, &found.Description, &found.LatestVersion, &found.CreatedAt,
		&found.UpdatedAt, &found.ArchivedAt,
	)

	return found, err
}

// version is a definition that passed every check and is ready to be stored.
type version struct {
	content []byte

	digest string

	note *string

	origin *string

	report []generated.TemplateFinding

	// allowed names the places that may hold what looks like a credential.
	allowed []string

	credentials *generated.CredentialReport
}

// prepare checks a definition as a whole. The stored form is the one the digest covers.
func prepare(content []byte, note *string) (version, error) {
	definition, err := template.Parse(content)

	if err != nil {
		return version{}, fault.Unprocessable("template_invalid", "The definition cannot be used: "+err.Error()+".")
	}

	if note != nil && hasControls(*note) {
		return version{}, refuseText()
	}

	violations := []map[string]any{}

	for _, violation := range resolve.CheckTemplate(definition) {
		violations = append(violations, map[string]any{
			"code": violation.Code, "path": violation.Path, "message": violation.Message,
		})
	}

	if len(violations) > 0 {
		return version{}, fault.Unprocessable(
			"template_invalid", fmt.Sprintf("The definition cannot be used: %s", violations[0]["message"]),
		).Detailed(map[string]any{"violations": violations})
	}

	encoded, err := json.Marshal(definition)

	if err != nil {
		return version{}, fmt.Errorf("encode template: %w", err)
	}

	if strings.Contains(string(encoded), `\u0000`) {
		return version{}, fault.Unprocessable("template_invalid", "The definition cannot contain a null character.")
	}

	return version{content: encoded, digest: release.HashContent(encoded), note: note}, nil
}
