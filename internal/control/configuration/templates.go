package configuration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/intake"
	"github.com/vontask/runtime/internal/resolve"
	"github.com/vontask/runtime/internal/template"
)

// ReadableTemplate returns a condition that keeps a template, t, when the caller may read configuration at a scope above
// or beneath the template's own, because that is where they can meet it. Parameters are the caller's ID and their roles,
// starting at first. A plugin also needs its approved permission at the template's scope.
func ReadableTemplate(ctx context.Context, first int) string {
	grant := `EXISTS (
		SELECT 1 FROM grants held JOIN scopes covered ON covered.id = held.scope_id
		JOIN scopes owner ON owner.id = t.scope_id
		WHERE held.workspace_id = t.workspace_id AND held.subject_id = $` + strconv.Itoa(first) + `
			AND held.authority && $` + strconv.Itoa(first+1) + `::text[]
			AND (covered.id = ANY (owner.lineage) OR owner.id = ANY (covered.lineage)))`

	principal := access.Current(ctx)

	if principal.Kind != access.KindPlugin {
		return grant
	}

	approval := access.PluginClause(ctx, "t.scope_id", "NULL::uuid", first)

	if principal.Caller == nil {
		return approval
	}

	return "(" + grant + " AND " + approval + ")"
}

func refuseTemplate() error {
	return fault.Unprocessable(
		"template_unavailable", "The template or its version does not exist, or belongs to an application, group, or workspace outside this one.",
	)
}

// checkTemplates confirms that every pinned version exists, and that its template belongs to the entry's scope or an
// ancestor. An archived template can only stay where an entry has used it before.
func checkTemplates(ctx context.Context, source database.Source, workspace uuid.UUID, changes []record) error {
	usable, err := usableTemplates(ctx, source, workspace, changes)

	if err != nil {
		return err
	}

	if slices.Contains(usable, false) {
		return refuseTemplate()
	}

	return nil
}

// usableTemplates tells for each change whether it may keep its pin. One without a pin always may.
func usableTemplates(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	changes []record,
) ([]bool, error) {
	const statement = `
		SELECT wanted.position FROM unnest($2::uuid[], $3::int[], $4::uuid[], $5::uuid[], $6::int[])
			AS wanted (template, version, scope, environment, position)
		JOIN templates t ON t.workspace_id = $1 AND t.id = wanted.template
		JOIN template_versions v ON v.template_id = t.id AND v.version = wanted.version
		JOIN scopes s ON s.workspace_id = $1 AND s.id = wanted.scope
		WHERE t.scope_id = ANY (s.lineage) AND (t.archived_at IS NULL OR EXISTS (
			SELECT 1 FROM entries e JOIN entry_versions x ON x.entry_id = e.id
			WHERE e.scope_id = wanted.scope AND e.environment_id IS NOT DISTINCT FROM wanted.environment
				AND e.family = 'workload' AND x.workload->'template'->>'id' = t.id::text))`

	var templates, scopes []uuid.UUID
	var environments []*uuid.UUID
	var versions, positions []int

	usable := make([]bool, len(changes))

	for index, change := range changes {
		usable[index] = true

		if change.kind != generated.EntryKindWorkload || change.deleted {
			continue
		}

		reference, err := resolve.ReadTemplate(change.workload)

		if err != nil {
			return nil, fault.Unprocessable(resolve.CodeWorkload, "Invalid workload: "+err.Error()+".")
		}

		if reference == nil {
			continue
		}

		usable[index] = false

		id, err := uuid.Parse(reference.ID)

		if err != nil {
			continue
		}

		templates = append(templates, id)
		versions = append(versions, reference.Version)
		scopes = append(scopes, change.scope)
		environments = append(environments, change.environment)
		positions = append(positions, index)
	}

	if len(templates) == 0 {
		return usable, nil
	}

	rows, err := source.Query(ctx, statement, workspace, templates, versions, scopes, environments, positions)

	if err != nil {
		return nil, fmt.Errorf("read pinned templates: %w", err)
	}

	if err := markUsable(rows, usable); err != nil {
		return nil, fmt.Errorf("read pinned templates: %w", err)
	}

	return usable, nil
}

// loadTemplates reads every template version that an entry of the snapshot pins. The resolver reports a pin that is
// missing from the result.
func (snapshot *snapshot) loadTemplates(ctx context.Context, source database.Source) error {
	const statement = `
		SELECT v.template_id, v.version, v.definition FROM template_versions v
		WHERE v.workspace_id = $1 AND (v.template_id, v.version) IN (SELECT * FROM unnest($2::uuid[], $3::int[]))`

	if snapshot.templates != nil {
		return nil
	}

	snapshot.templates = map[template.Reference]template.Definition{}

	var templates []uuid.UUID
	var versions []int

	for _, layers := range []map[layerKey][]record{snapshot.published, snapshot.drafted} {
		for _, records := range layers {
			for _, found := range records {
				if found.kind != generated.EntryKindWorkload {
					continue
				}

				reference, err := resolve.ReadTemplate(found.workload)

				if err != nil || reference == nil {
					continue
				}

				if id, err := uuid.Parse(reference.ID); err == nil {
					templates = append(templates, id)
					versions = append(versions, reference.Version)
				}
			}
		}
	}

	if len(templates) == 0 {
		return nil
	}

	rows, err := source.Query(ctx, statement, snapshot.workspace, templates, versions)

	if err != nil {
		return fmt.Errorf("read pinned templates: %w", err)
	}

	var id uuid.UUID
	var version int
	var content []byte

	_, err = pgx.ForEachRow(rows, []any{&id, &version, &content}, func() error {
		definition, err := template.Parse(content)

		snapshot.templates[template.Reference{ID: id.String(), Version: version}] = definition

		return err
	})

	if err != nil {
		return fmt.Errorf("read pinned templates: %w", err)
	}

	return nil
}

// definedSource describes where a variable's value comes from. A default of a template has no entry of its own.
func (snapshot *snapshot) definedSource(definition resolve.Definition) *generated.VariableSource {
	if found, ok := snapshot.origins[definition.Origin.EntryID]; ok {
		if source := found.variableSource(); source != nil {
			return source
		}
	}

	if definition.Secret != nil {
		if id, err := uuid.Parse(definition.Secret.ID); err == nil {
			version := definition.Secret.Version

			return &generated.VariableSource{Secret: &generated.SecretReference{ID: id, Version: &version}}
		}
	}

	return &generated.VariableSource{Literal: definition.Literal}
}

func (handler *Handler) ApplyTemplate(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	draft generated.DraftPath,
) {
	ctx := r.Context()

	var body generated.TemplateApply

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	written := generated.ChangeList{Items: []generated.Change{}}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if _, err := lockDraft(ctx, tx, workspace, draft); err != nil {
			return err
		}

		pin, err := pinTemplate(ctx, tx, workspace, draft, body)

		if err != nil {
			return err
		}

		var undecided []generated.CredentialFinding

		changes := []generated.ChangePut{pin}

		if body.Variables != nil {
			for _, variable := range *body.Variables {
				changes = append(changes, generated.ChangePut{
					ScopeID:       body.ScopeID,
					EnvironmentID: body.EnvironmentID,
					Kind:          generated.EntryKindVariable,
					Path:          variable.Name,
					Variable:      &variable.Source,
				})
			}
		}

		for _, change := range changes {
			change.Credentials = body.Credentials

			saved, err := handler.putChange(ctx, tx, workspace, draft, change)

			// One refusal names everything that needs a decision.
			if found, detected := intake.Detected(err); detected {
				undecided = append(undecided, found...)

				continue
			}

			if err != nil {
				return err
			}

			written.Items = append(written.Items, saved.publicChange())
		}

		return intake.Refuse(undecided)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, written)
}

// pinTemplate returns the workload change that uses a template version and keeps everything else the entry already says,
// in the draft or else as published.
func pinTemplate(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	draft uuid.UUID,
	body generated.TemplateApply,
) (generated.ChangePut, error) {
	choose := `
		SELECT t.latest_version FROM templates t
		WHERE t.workspace_id = $1 AND t.id = $2 AND ` + ReadableTemplate(ctx, 3)

	const present = `
		SELECT c.workload, c.mandatory, c.include, c.exclude FROM draft_changes c
		WHERE c.draft_id = $1 AND c.scope_id = $2 AND c.environment_id IS NOT DISTINCT FROM $3 AND c.family = 'workload'
			AND NOT c.deleted`

	const published = `
		SELECT v.workload, v.mandatory, v.include, v.exclude FROM entries e
		JOIN entry_versions v ON v.entry_id = e.id AND v.revision = e.revision
		WHERE e.workspace_id = $1 AND e.scope_id = $2 AND e.environment_id IS NOT DISTINCT FROM $3
			AND e.family = 'workload' AND NOT v.deleted`

	change := generated.ChangePut{
		ScopeID:       body.ScopeID,
		EnvironmentID: body.EnvironmentID,
		Kind:          generated.EntryKindWorkload,
		Path:          resolve.WorkloadPath,
	}

	// The entry is read below, so the permission has to be checked before that.
	err := access.Require(ctx, tx, access.Request{
		Workspace: workspace, Permission: access.ConfigWrite, Scope: body.ScopeID, Environment: body.EnvironmentID,
	})

	if err != nil {
		return change, err
	}

	var latest int

	subject, roles := access.Subject(ctx), access.Allowed(ctx, access.ConfigRead)
	err = tx.QueryRow(ctx, choose, workspace, body.TemplateID, subject, roles).Scan(&latest)

	if errors.Is(err, pgx.ErrNoRows) {
		return change, refuseTemplate()
	}

	if err != nil {
		return change, fmt.Errorf("read template: %w", err)
	}

	if body.Version != nil {
		latest = *body.Version
	}

	var content []byte
	var mandatory bool
	var include, exclude []uuid.UUID

	fields := []any{&content, &mandatory, &include, &exclude}
	err = tx.QueryRow(ctx, present, draft, body.ScopeID, body.EnvironmentID).Scan(fields...)

	if errors.Is(err, pgx.ErrNoRows) {
		err = tx.QueryRow(ctx, published, workspace, body.ScopeID, body.EnvironmentID).Scan(fields...)
	}

	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return change, fmt.Errorf("read workload: %w", err)
	}

	workload := map[string]json.RawMessage{}

	if len(content) > 0 {
		if err := json.Unmarshal(content, &workload); err != nil {
			return change, fmt.Errorf("decode workload: %w", err)
		}
	}

	workload["template"], err = json.Marshal(template.Reference{ID: body.TemplateID.String(), Version: latest})

	if err != nil {
		return change, fmt.Errorf("encode template reference: %w", err)
	}

	encoded, err := json.Marshal(workload)

	if err != nil {
		return change, fmt.Errorf("encode workload: %w", err)
	}

	change.Workload = (*generated.WorkloadDocument)(&encoded)
	change.Mandatory = &mandatory

	if len(include) > 0 {
		change.Include = &include
	}

	if len(exclude) > 0 {
		change.Exclude = &exclude
	}

	return change, nil
}
