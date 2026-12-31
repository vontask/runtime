package datastores

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/events"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
)

type bindingItemRecord struct {
	output string

	kind string

	path string

	source string

	pinnedVersion int

	literal *string

	secretID *uuid.UUID

	secretVersion *int
}

func (handler *Handler) ListDatastoreBindings(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.DatastorePath,
	params generated.ListDatastoreBindingsParams,
) {
	ctx := r.Context()
	space, datastoreID := uuid.UUID(workspace), uuid.UUID(id)

	if _, err := findDatastore(ctx, handler.pool, space, datastoreID, access.DatastoreUse); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	after, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	bindings, err := loadBindings(ctx, handler.pool, space, datastoreID, after, limit+1)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := httpapi.Paginate(bindings, limit, func(binding generated.DatastoreBinding) uuid.UUID {
		return binding.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.DatastoreBindingPage{Items: items, NextCursor: next})
}

func (handler *Handler) GetDatastoreBinding(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.DatastorePath,
	bindingID generated.DatastoreBindingPath,
) {
	ctx := r.Context()
	space, datastoreID := uuid.UUID(workspace), uuid.UUID(id)

	if _, err := findDatastore(ctx, handler.pool, space, datastoreID, access.DatastoreUse); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	binding, err := loadBinding(ctx, handler.pool, space, datastoreID, uuid.UUID(bindingID))

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, binding)
}

func (handler *Handler) CreateDatastoreBinding(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.DatastorePath,
) {
	ctx := r.Context()

	var body generated.DatastoreBindingCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var created generated.DatastoreBinding

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		space, datastoreID := uuid.UUID(workspace), uuid.UUID(id)

		current, err := findDatastore(ctx, tx, space, datastoreID, access.DatastoreUse)

		if err != nil {
			return err
		}

		if current.ArchivedAt != nil {
			return fault.Conflict("datastore_archived", "Restore the datastore before binding it.")
		}

		if err := requireBindingAccess(ctx, tx, space, datastoreID, body.ScopeID, body.EnvironmentID); err != nil {
			return err
		}

		records, err := buildItems(ctx, tx, space, datastoreID, body.Items)

		if err != nil {
			return err
		}

		bindingID, err := uuid.NewV7()

		if err != nil {
			return fmt.Errorf("create binding ID: %w", err)
		}

		items := describeItems(records)

		if err := handler.gate.AdmitChange(ctx, tx, access.Change{
			Workspace: space, Action: "datastore.binding_created", Resource: bindingID,
			Places: []access.Place{{Scope: body.ScopeID, Environment: body.EnvironmentID}},
			Content: map[string]any{
				"datastoreId": datastoreID, "scopeId": body.ScopeID, "environmentId": body.EnvironmentID,
				"items": itemFacts(items),
			},
		}); err != nil {
			return err
		}

		_, err = tx.Exec(ctx, `
			INSERT INTO datastore_bindings (id, workspace_id, datastore_id, scope_id, environment_id)
			VALUES ($1, $2, $3, $4, $5)`,
			bindingID, space, datastoreID, body.ScopeID, body.EnvironmentID)

		if err != nil {
			if strings.Contains(err.Error(), "datastore_bindings") && strings.Contains(err.Error(), "duplicate key") {
				return fault.Conflict("binding_exists", "This scope already has a binding for this datastore and environment.")
			}

			return fmt.Errorf("insert datastore binding: %w", err)
		}

		if err := insertItems(ctx, tx, space, bindingID, datastoreID, records); err != nil {
			return err
		}

		created, err = loadBinding(ctx, tx, space, datastoreID, bindingID)

		if err != nil {
			return err
		}

		if err := audit.Write(ctx, tx, audit.Record{
			Workspace: space, Action: "datastore.binding_created", Kind: "datastore", Resource: datastoreID,
			Scope: body.ScopeID, Environment: body.EnvironmentID,
			Details: map[string]any{"bindingId": bindingID, "items": itemFacts(items)},
		}); err != nil {
			return err
		}

		return events.Append(ctx, tx, events.Event{
			Workspace: space, Type: "datastore.binding_created", Resource: bindingID, Scope: body.ScopeID,
			Environment: body.EnvironmentID,
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, created)
}

func (handler *Handler) UpdateDatastoreBinding(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.DatastorePath,
	bindingID generated.DatastoreBindingPath,
) {
	ctx := r.Context()

	var body generated.DatastoreBindingUpdate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var changed generated.DatastoreBinding

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		space, datastoreID, binding := uuid.UUID(workspace), uuid.UUID(id), uuid.UUID(bindingID)

		current, err := findDatastore(ctx, tx, space, datastoreID, access.DatastoreUse)

		if err != nil {
			return err
		}

		if current.ArchivedAt != nil {
			return fault.Conflict("datastore_archived", "Restore the datastore before changing its bindings.")
		}

		var scope uuid.UUID
		var environment *uuid.UUID

		err = tx.QueryRow(ctx, `
			SELECT scope_id, environment_id FROM datastore_bindings
			WHERE workspace_id = $1 AND datastore_id = $2 AND id = $3`,
			space, datastoreID, binding).Scan(&scope, &environment)

		if errors.Is(err, pgx.ErrNoRows) {
			return fault.Missing("binding")
		}

		if err != nil {
			return fmt.Errorf("read datastore binding: %w", err)
		}

		if err := access.Require(ctx, tx, access.Request{
			Workspace: space, Permission: access.ConfigWrite, Scope: scope, Environment: environment,
		}); err != nil {
			return err
		}

		records, err := buildItems(ctx, tx, space, datastoreID, body.Items)

		if err != nil {
			return err
		}

		items := describeItems(records)

		if err := handler.gate.AdmitChange(ctx, tx, access.Change{
			Workspace: space, Action: "datastore.binding_updated", Resource: binding,
			Places: []access.Place{{Scope: scope, Environment: environment}},
			Content: map[string]any{
				"datastoreId": datastoreID, "scopeId": scope, "environmentId": environment, "items": itemFacts(items),
			},
		}); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
			DELETE FROM datastore_binding_items WHERE workspace_id = $1 AND binding_id = $2`, space, binding); err != nil {
			return fmt.Errorf("clear datastore binding items: %w", err)
		}

		if err := insertItems(ctx, tx, space, binding, datastoreID, records); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
			UPDATE datastore_bindings SET updated_at = now() WHERE workspace_id = $1 AND id = $2`, space, binding); err != nil {
			return fmt.Errorf("update datastore binding: %w", err)
		}

		changed, err = loadBinding(ctx, tx, space, datastoreID, binding)

		if err != nil {
			return err
		}

		if err := audit.Write(ctx, tx, audit.Record{
			Workspace: space, Action: "datastore.binding_updated", Kind: "datastore", Resource: datastoreID,
			Scope: scope, Environment: environment,
			Details: map[string]any{"bindingId": binding, "items": itemFacts(items)},
		}); err != nil {
			return err
		}

		return events.Append(ctx, tx, events.Event{
			Workspace: space, Type: "datastore.binding_updated", Resource: binding, Scope: scope, Environment: environment,
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, changed)
}

func (handler *Handler) DeleteDatastoreBinding(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.DatastorePath,
	bindingID generated.DatastoreBindingPath,
) {
	ctx := r.Context()
	space, datastoreID, binding := uuid.UUID(workspace), uuid.UUID(id), uuid.UUID(bindingID)

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if _, err := findDatastore(ctx, tx, space, datastoreID, access.DatastoreUse); err != nil {
			return err
		}

		var scope uuid.UUID
		var environment *uuid.UUID

		err := tx.QueryRow(ctx, `
			SELECT scope_id, environment_id FROM datastore_bindings
			WHERE workspace_id = $1 AND datastore_id = $2 AND id = $3`,
			space, datastoreID, binding).Scan(&scope, &environment)

		if errors.Is(err, pgx.ErrNoRows) {
			return fault.Missing("binding")
		}

		if err != nil {
			return fmt.Errorf("read datastore binding: %w", err)
		}

		if err := access.Require(ctx, tx, access.Request{
			Workspace: space, Permission: access.ConfigWrite, Scope: scope, Environment: environment,
		}); err != nil {
			return err
		}

		if err := handler.gate.AdmitChange(ctx, tx, access.Change{
			Workspace: space, Action: "datastore.binding_deleted", Resource: binding,
			Places:  []access.Place{{Scope: scope, Environment: environment}},
			Content: map[string]any{"datastoreId": datastoreID, "scopeId": scope},
		}); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
			DELETE FROM datastore_bindings WHERE workspace_id = $1 AND datastore_id = $2 AND id = $3`,
			space, datastoreID, binding); err != nil {
			return fmt.Errorf("delete datastore binding: %w", err)
		}

		if err := audit.Write(ctx, tx, audit.Record{
			Workspace: space, Action: "datastore.binding_deleted", Kind: "datastore", Resource: datastoreID,
			Scope: scope, Environment: environment, Details: map[string]any{"bindingId": binding},
		}); err != nil {
			return err
		}

		return events.Append(ctx, tx, events.Event{
			Workspace: space, Type: "datastore.binding_deleted", Resource: binding, Scope: scope, Environment: environment,
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (handler *Handler) GetDatastoreUsage(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.DatastorePath,
) {
	ctx := r.Context()
	space, datastoreID := uuid.UUID(workspace), uuid.UUID(id)

	if _, err := findDatastore(ctx, handler.pool, space, datastoreID, access.DatastoreUse); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	bindings, err := loadBindings(ctx, handler.pool, space, datastoreID, nil, 0)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.DatastoreUsage{
		DatastoreID: datastoreID, Bindings: bindings, Total: len(bindings),
	})
}

func requireBindingAccess(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	datastoreID uuid.UUID,
	scope uuid.UUID,
	environment *uuid.UUID,
) error {
	if scope == uuid.Nil {
		return fault.Invalid("Give the scope that receives the binding.")
	}

	if err := access.Require(ctx, source, access.Request{
		Workspace: workspace, Permission: access.ConfigWrite, Scope: scope, Environment: environment,
	}); err != nil {
		return err
	}

	var available bool

	err := source.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM datastore_scopes ds
			JOIN scopes s ON s.workspace_id = ds.workspace_id AND s.id = $3
			WHERE ds.workspace_id = $1 AND ds.datastore_id = $2 AND ds.scope_id = ANY (s.lineage))`,
		workspace, datastoreID, scope).Scan(&available)

	if err != nil {
		return fmt.Errorf("read datastore availability: %w", err)
	}

	if !available {
		return fault.Forbidden("This datastore is not available to that scope.")
	}

	return nil
}

func buildItems(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	datastoreID uuid.UUID,
	puts []generated.DatastoreBindingItemPut,
) ([]bindingItemRecord, error) {
	if len(puts) == 0 || len(puts) > 100 {
		return nil, fault.Invalid("A binding needs between one and 100 items.")
	}

	records := make([]bindingItemRecord, 0, len(puts))
	seen := map[string]bool{}

	for _, put := range puts {
		kind := string(put.Kind)

		if kind != "variable" && kind != "file" {
			return nil, fault.Invalid("A binding item is either a variable or a file.")
		}

		switch kind {
		case "variable":
			if !resolve.ValidVariableName(put.Path) {
				return nil, fault.Invalid("A variable name uses lowercase letters, digits, and hyphens in segments joined by dots.")
			}
		case "file":
			if err := release.CheckPath(put.Path); err != nil {
				return nil, fault.Invalid("The file path is not valid for a release: " + err.Error() + ".")
			}
		}

		key := kind + "\x00" + put.Path

		if seen[key] {
			return nil, fault.Invalid("A binding cannot write the same path twice.")
		}

		seen[key] = true

		var secretFlag bool
		var value *string
		var secretID *uuid.UUID
		var version int

		err := source.QueryRow(ctx, `
			SELECT secret, value, secret_id, latest_version FROM datastore_outputs
			WHERE workspace_id = $1 AND datastore_id = $2 AND name = $3`,
			workspace, datastoreID, put.Output).Scan(&secretFlag, &value, &secretID, &version)

		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fault.Invalid("The datastore has no output called " + put.Output + ".")
		}

		if err != nil {
			return nil, fmt.Errorf("read datastore output: %w", err)
		}

		record := bindingItemRecord{
			output: put.Output, kind: kind, path: put.Path, pinnedVersion: version,
		}

		if secretFlag {
			secretVersion := version
			record.source = "secret"
			record.secretID = secretID
			record.secretVersion = &secretVersion
		} else {
			record.source = "literal"
			record.literal = value
		}

		records = append(records, record)
	}

	return records, nil
}

func insertItems(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	bindingID uuid.UUID,
	datastoreID uuid.UUID,
	records []bindingItemRecord,
) error {
	for _, item := range records {
		if _, err := tx.Exec(ctx, `
			INSERT INTO datastore_binding_items (workspace_id, binding_id, datastore_id, output_name, kind, path, source,
				pinned_version, literal, secret_id, secret_version)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
			workspace, bindingID, datastoreID, item.output, item.kind, item.path, item.source, item.pinnedVersion,
			item.literal, item.secretID, item.secretVersion); err != nil {
			return fmt.Errorf("insert datastore binding item: %w", err)
		}
	}

	return nil
}

func describeItems(records []bindingItemRecord) []generated.DatastoreBindingItem {
	items := make([]generated.DatastoreBindingItem, 0, len(records))

	for _, item := range records {
		items = append(items, generated.DatastoreBindingItem{
			Output: item.output, Kind: generated.DatastoreBindingItemKind(item.kind), Path: item.path,
			PinnedVersion: item.pinnedVersion, Source: generated.DatastoreBindingItemSource(item.source),
		})
	}

	return items
}

func itemFacts(items []generated.DatastoreBindingItem) []map[string]any {
	facts := make([]map[string]any, 0, len(items))

	for _, item := range items {
		facts = append(facts, map[string]any{
			"output": item.Output, "kind": item.Kind, "path": item.Path, "pinnedVersion": item.PinnedVersion,
			"source": item.Source,
		})
	}

	return facts
}

func loadBinding(
	ctx context.Context,
	source interface {
		Query(context.Context, string, ...any) (pgx.Rows, error)
	},
	workspace uuid.UUID,
	datastoreID uuid.UUID,
	bindingID uuid.UUID,
) (generated.DatastoreBinding, error) {
	bindings, err := loadBindingsWhere(ctx, source, workspace, datastoreID, bindingID, nil, 0)

	if err != nil {
		return generated.DatastoreBinding{}, err
	}

	if len(bindings) == 0 {
		return generated.DatastoreBinding{}, fault.Missing("binding")
	}

	return bindings[0], nil
}

func loadBindings(
	ctx context.Context,
	source interface {
		Query(context.Context, string, ...any) (pgx.Rows, error)
	},
	workspace uuid.UUID,
	datastoreID uuid.UUID,
	after *uuid.UUID,
	limit int,
) ([]generated.DatastoreBinding, error) {
	return loadBindingsWhere(ctx, source, workspace, datastoreID, uuid.Nil, after, limit)
}

func loadBindingsWhere(
	ctx context.Context,
	source interface {
		Query(context.Context, string, ...any) (pgx.Rows, error)
	},
	workspace uuid.UUID,
	datastoreID uuid.UUID,
	bindingID uuid.UUID,
	after *uuid.UUID,
	limit int,
) ([]generated.DatastoreBinding, error) {
	statement := `
		SELECT b.id, b.datastore_id, b.scope_id, b.environment_id, b.created_at, b.updated_at
		FROM datastore_bindings b
		WHERE b.workspace_id = $1 AND b.datastore_id = $2
			AND ($3::uuid IS NULL OR b.id = $3)
			AND ($4::uuid IS NULL OR b.id < $4)
		ORDER BY b.id DESC
		LIMIT $5`

	limitValue := limit

	if limitValue <= 0 {
		limitValue = 100000
	}

	rows, err := source.Query(ctx, statement, workspace, datastoreID, nullUUID(bindingID), after, limitValue)

	if err != nil {
		return nil, fmt.Errorf("list datastore bindings: %w", err)
	}

	bindings, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (generated.DatastoreBinding, error) {
		var binding generated.DatastoreBinding

		err := row.Scan(
			&binding.ID, &binding.DatastoreID, &binding.ScopeID, &binding.EnvironmentID, &binding.CreatedAt,
			&binding.UpdatedAt,
		)

		return binding, err
	})

	if err != nil {
		return nil, fmt.Errorf("list datastore bindings: %w", err)
	}

	if len(bindings) == 0 {
		return []generated.DatastoreBinding{}, nil
	}

	ids := make([]uuid.UUID, 0, len(bindings))

	for _, binding := range bindings {
		ids = append(ids, binding.ID)
	}

	return collectBindingsWithItems(ctx, source, workspace, bindings, ids)
}

func collectBindingsWithItems(
	ctx context.Context,
	source interface {
		Query(context.Context, string, ...any) (pgx.Rows, error)
	},
	workspace uuid.UUID,
	bindings []generated.DatastoreBinding,
	ids []uuid.UUID,
) ([]generated.DatastoreBinding, error) {
	rows, err := source.Query(ctx, `
		SELECT binding_id, output_name, kind, path, pinned_version, source
		FROM datastore_binding_items
		WHERE workspace_id = $1 AND binding_id = ANY ($2)
		ORDER BY binding_id, output_name, kind, path`, workspace, ids)

	if err != nil {
		return nil, fmt.Errorf("list datastore binding items: %w", err)
	}

	items := map[uuid.UUID][]generated.DatastoreBindingItem{}

	for rows.Next() {
		var bindingID uuid.UUID
		var item generated.DatastoreBindingItem
		var kind, source string

		if err := rows.Scan(
			&bindingID, &item.Output, &kind, &item.Path, &item.PinnedVersion, &source,
		); err != nil {
			rows.Close()

			return nil, fmt.Errorf("scan datastore binding item: %w", err)
		}

		item.Kind = generated.DatastoreBindingItemKind(kind)
		item.Source = generated.DatastoreBindingItemSource(source)
		items[bindingID] = append(items[bindingID], item)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list datastore binding items: %w", err)
	}

	for index := range bindings {
		bindings[index].Items = items[bindings[index].ID]

		if bindings[index].Items == nil {
			bindings[index].Items = []generated.DatastoreBindingItem{}
		}
	}

	return bindings, nil
}

func nullUUID(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}

	return &id
}
