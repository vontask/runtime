package templates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/egg"
)

func (handler *Handler) ListTemplateVersions(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.TemplatePath,
	params generated.ListTemplateVersionsParams,
) {
	const statement = `
		SELECT ` + versionColumns + ` FROM template_versions v
		WHERE v.workspace_id = $1 AND v.template_id = $2 AND ($3::int IS NULL OR v.version < $3)
		ORDER BY v.version DESC LIMIT $4`

	ctx := r.Context()

	if _, err := find(ctx, handler.pool, workspace, id); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	before, err := httpapi.Position[int](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	found, err := collect(ctx, handler.pool, scanVersion, statement, workspace, id, before, limit+1)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := httpapi.Paginate(found, limit, func(item generated.TemplateVersion) int {
		return item.Version
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.TemplateVersionPage{Items: items, NextCursor: next})
}

func (handler *Handler) GetTemplateVersion(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.TemplatePath,
	number int,
) {
	ctx := r.Context()
	statement := `
		SELECT ` + versionColumns + `, v.definition, v.report
		FROM template_versions v JOIN templates t ON t.id = v.template_id
		WHERE v.workspace_id = $1 AND v.template_id = $2 AND v.version = $3 AND ` + configuration.ReadableTemplate(ctx, 4)

	subject, roles := access.Subject(ctx), access.Allowed(ctx, access.ConfigRead)

	scan := func(row pgx.CollectableRow) (generated.TemplateVersion, error) {
		var found generated.TemplateVersion
		var definition, report []byte

		if err := row.Scan(append(versionFields(&found), &definition, &report)...); err != nil {
			return found, err
		}

		found.Definition = (*generated.TemplateDefinition)(&definition)

		if report == nil {
			return found, nil
		}

		return found, json.Unmarshal(report, &found.Report)
	}

	found, err := collect(ctx, handler.pool, scan, statement, workspace, id, number, subject, roles)

	if err == nil && len(found) == 0 {
		err = fault.Missing("template version")
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, found[0])
}

func (handler *Handler) CreateTemplateVersion(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.TemplatePath,
) {
	ctx := r.Context()

	var body generated.TemplateVersionCreate
	var stored generated.TemplateVersion

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		stored, err = handler.AddVersion(ctx, tx, workspace, id, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, stored)
}

// AddVersion adds a version to a template as the context's principal. It returns the newest one when that already has
// the same definition.
func (handler *Handler) AddVersion(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	body generated.TemplateVersionCreate,
) (generated.TemplateVersion, error) {
	var stored generated.TemplateVersion

	fresh, err := prepare(body.Definition, body.Note)

	if err != nil {
		return stored, err
	}

	found, err := hold(ctx, tx, workspace, id)

	if err != nil {
		return stored, err
	}

	examined, err := handler.examine(ctx, tx, workspace, found, fresh, body.Credentials)

	if err != nil {
		return stored, err
	}

	stored, err = add(ctx, tx, workspace, found, examined)

	if err != nil || stored.Version == found.LatestVersion {
		return stored, err
	}

	found.LatestVersion = stored.Version

	return stored, record(ctx, tx, workspace, found, "template.version_created", map[string]any{
		"digest": examined.digest,
	})
}

// add stores the next version. When the newest has the same definition, it returns that one instead.
func add(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	found generated.Template,
	fresh version,
) (generated.TemplateVersion, error) {
	const newest = "SELECT " + versionColumns + " FROM template_versions v WHERE v.template_id = $1 AND v.version = $2"

	const insert = `
		INSERT INTO template_versions AS v (workspace_id, template_id, version, digest, definition, note, origin, report,
			author_kind, author_id, author_name, allowed)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) RETURNING ` + versionColumns

	const allow = "UPDATE template_versions SET allowed = $3 WHERE template_id = $1 AND version = $2"

	const advance = "UPDATE templates SET latest_version = $2, updated_at = now() WHERE id = $1"

	existing, err := collect(ctx, tx, scanVersion, newest, found.ID, found.LatestVersion)

	if err != nil {
		return generated.TemplateVersion{}, err
	}

	if len(existing) == 1 && existing[0].Digest == fresh.digest {
		if _, err := tx.Exec(ctx, allow, found.ID, found.LatestVersion, fresh.allowed); err != nil {
			return generated.TemplateVersion{}, fmt.Errorf("record decisions: %w", err)
		}

		existing[0].Credentials = fresh.credentials

		return existing[0], nil
	}

	var report []byte

	if fresh.report != nil {
		if report, err = json.Marshal(fresh.report); err != nil {
			return generated.TemplateVersion{}, fmt.Errorf("encode report: %w", err)
		}
	}

	author := access.Current(ctx)
	number := found.LatestVersion + 1

	stored, err := collect(
		ctx, tx, scanVersion, insert, workspace, found.ID, number, fresh.digest, fresh.content, fresh.note, fresh.origin,
		report, author.Kind, author.Identifier(), author.Name, fresh.allowed,
	)

	if err != nil {
		return generated.TemplateVersion{}, err
	}

	if _, err := tx.Exec(ctx, advance, found.ID, number); err != nil {
		return generated.TemplateVersion{}, fmt.Errorf("advance template: %w", err)
	}

	stored[0].Credentials = fresh.credentials

	return stored[0], nil
}

// ImportTemplate converts an Egg. The Egg is untrusted, and nothing in it runs here.
func (handler *Handler) ImportTemplate(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	var body generated.TemplateImport

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	result, err := handler.Import(r.Context(), workspace, body)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, result)
}

// Import converts and optionally stores an Egg as the context's principal. The Egg is untrusted, and nothing in it
// runs here. It is the work behind ImportTemplate, for callers inside the control plane.
func (handler *Handler) Import(
	ctx context.Context,
	workspace uuid.UUID,
	body generated.TemplateImport,
) (generated.TemplateConversion, error) {
	// Converting costs time, so it is not done for callers who could not store the result.
	if err := admit(ctx, handler.pool, workspace, body.ScopeID); err != nil {
		return generated.TemplateConversion{}, err
	}

	port := egg.DefaultPort

	if body.Port != nil {
		port = *body.Port
	}

	converted, err := egg.Convert([]byte(body.Content), port)

	if errors.Is(err, egg.ErrInvalid) {
		err = fault.Unprocessable("egg_invalid", "The Egg cannot be imported: "+err.Error()+".")
	}

	if err != nil {
		return generated.TemplateConversion{}, err
	}

	result, fresh, err := describe(converted)

	if err != nil {
		return generated.TemplateConversion{}, err
	}

	if body.Name != nil {
		result.Name = *body.Name
	}

	if body.Description != nil {
		if hasControls(*body.Description) {
			return generated.TemplateConversion{}, refuseText()
		}

		result.Description = *body.Description
	}

	if body.Note != nil {
		if hasControls(*body.Note) {
			return generated.TemplateConversion{}, refuseText()
		}

		fresh.note = body.Note
	}

	if body.Preview != nil && *body.Preview {
		result.Credentials, err = handler.survey(ctx, handler.pool, workspace, body.ScopeID, fresh)

		return result, err
	}

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		stored, err := place(ctx, tx, workspace, body, result)

		if err != nil {
			return err
		}

		examined, err := handler.examine(ctx, tx, workspace, stored, fresh, body.Credentials)

		if err != nil {
			return err
		}

		added, err := add(ctx, tx, workspace, stored, examined)

		if err != nil {
			return err
		}

		stored.LatestVersion = added.Version
		result.Template = &stored
		result.Definition, result.Credentials = examined.content, examined.credentials

		details := map[string]any{"digest": examined.digest, "origin": converted.Version}

		for _, finding := range converted.Findings {
			count, _ := details[string(finding.Outcome)].(int)
			details[string(finding.Outcome)] = count + 1
		}

		return record(ctx, tx, workspace, stored, "template.imported", details)
	})

	if err != nil {
		return generated.TemplateConversion{}, err
	}

	return result, nil
}

// place returns the template that receives an imported version.
func place(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.TemplateImport,
	result generated.TemplateConversion,
) (generated.Template, error) {
	if body.TemplateID != nil {
		found, err := hold(ctx, tx, workspace, *body.TemplateID)

		if err != nil || body.Description == nil {
			return found, err
		}

		updated, err := collect(
			ctx, tx, scanTemplate,
			`UPDATE templates AS t SET description = $3, updated_at = now()
			WHERE t.workspace_id = $1 AND t.id = $2 RETURNING `+templateColumns,
			workspace, *body.TemplateID, *body.Description,
		)

		if err != nil {
			return found, err
		}

		return updated[0], nil
	}

	return create(ctx, tx, workspace, generated.Template{
		ScopeID: body.ScopeID, Name: result.Name, Description: result.Description,
	})
}

func describe(converted egg.Conversion) (generated.TemplateConversion, version, error) {
	content, err := json.Marshal(converted.Definition)

	if err != nil {
		return generated.TemplateConversion{}, version{}, fmt.Errorf("encode template: %w", err)
	}

	fresh, err := prepare(content, nil)

	if err != nil {
		return generated.TemplateConversion{}, version{}, err
	}

	fresh.origin = &converted.Version
	fresh.report = make([]generated.TemplateFinding, len(converted.Findings))

	for index, finding := range converted.Findings {
		fresh.report[index] = generated.TemplateFinding{
			Outcome: generated.TemplateFindingOutcome(finding.Outcome), Field: finding.Field, Message: finding.Message,
		}
	}

	return generated.TemplateConversion{
		Name:        converted.Name,
		Description: converted.Description,
		Origin:      converted.Version,
		Definition:  fresh.content,
		Report:      fresh.report,
	}, fresh, nil
}

func versionFields(found *generated.TemplateVersion) []any {
	return []any{
		&found.TemplateID, &found.Version, &found.Digest, &found.Note, &found.Origin, &found.Author.Kind,
		&found.Author.ID, &found.Author.Name, &found.CreatedAt,
	}
}

func scanVersion(row pgx.CollectableRow) (generated.TemplateVersion, error) {
	var found generated.TemplateVersion

	err := row.Scan(versionFields(&found)...)

	return found, err
}
