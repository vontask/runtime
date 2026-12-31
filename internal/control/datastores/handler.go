// Package datastores keeps a workspace's registry of datastores, their named outputs and their bindings to configuration.
package datastores

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/events"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/identity"
	"github.com/vontask/runtime/internal/control/quotas"
	"github.com/vontask/runtime/internal/control/secrets"
	"github.com/vontask/runtime/internal/release"
)

const outputPattern = `^[a-z0-9][a-z0-9-]*$`

var outputNamePattern = regexp.MustCompile(outputPattern)

const datastoreColumns = `d.id, d.scope_id, d.owner_id, d.owner_name, d.name, d.description, d.engine,
	d.endpoint_host, d.endpoint_port, d.endpoint_database, d.endpoint_options, d.driver, d.archived_at, d.created_at,
	d.updated_at,
	ARRAY(SELECT ds.scope_id FROM datastore_scopes ds
		WHERE ds.workspace_id = d.workspace_id AND ds.datastore_id = d.id ORDER BY ds.scope_id)`

const outputColumns = `o.name, o.description, o.secret, o.latest_version, o.value, o.created_at, o.updated_at`

// Options configures a Handler.
type Options struct {
	Vault *secrets.Vault

	Gate access.Gate

	Drivers *Drivers
}

// Handler serves the datastore registry, outputs, bindings, and driver operations.
type Handler struct {
	pool *pgxpool.Pool

	vault *secrets.Vault

	gate access.Gate

	drivers *Drivers
}

func NewHandler(pool *pgxpool.Pool, options Options) *Handler {
	drivers := options.Drivers

	if drivers == nil {
		drivers = NewDrivers()
	}

	return &Handler{pool: pool, vault: options.Vault, gate: options.Gate, drivers: drivers}
}

type scannable interface {
	Scan(dest ...any) error
}

type datastoreRecord struct {
	generated.Datastore

	options map[string]string
}

func scanDatastore(row scannable) (datastoreRecord, error) {
	var found datastoreRecord
	var host, database string
	var options []byte

	err := row.Scan(
		&found.ID, &found.ScopeID, &found.OwnerID, &found.OwnerName, &found.Name, &found.Description, &found.Engine,
		&host, &found.Endpoint.Port, &database, &options, &found.Driver,
		&found.ArchivedAt, &found.CreatedAt, &found.UpdatedAt, &found.ScopeIds,
	)

	if err != nil {
		return found, err
	}

	found.Endpoint.Host = &host
	found.Endpoint.Database = &database
	found.options = map[string]string{}

	if len(options) > 0 {
		if err := json.Unmarshal(options, &found.options); err != nil {
			return found, fmt.Errorf("decode endpoint options: %w", err)
		}
	}

	if len(found.options) > 0 {
		found.Endpoint.Options = &found.options
	}

	if found.ScopeIds == nil {
		found.ScopeIds = []uuid.UUID{}
	}

	return found, nil
}

func (handler *Handler) ListDatastores(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListDatastoresParams,
) {
	statement := `
		SELECT ` + datastoreColumns + ` FROM datastores d
		WHERE d.workspace_id = $1 AND d.archived_at IS NULL AND ($2::uuid IS NULL OR d.id < $2)
			AND ($3::uuid IS NULL OR EXISTS (
				SELECT 1 FROM datastore_scopes ds JOIN scopes s ON s.workspace_id = ds.workspace_id AND s.id = $3
				WHERE ds.workspace_id = d.workspace_id AND ds.datastore_id = d.id AND ds.scope_id = ANY (s.lineage)))
			AND ` + access.Clause("d.scope_id", "NULL::uuid", 4) + `
		ORDER BY d.id DESC LIMIT $6`

	ctx := r.Context()
	space := uuid.UUID(workspace)

	if err := access.Anywhere(ctx, handler.pool, space, access.DatastoreUse); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	before, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	subject, roles := access.Current(ctx).ID, access.Roles(access.DatastoreUse)

	rows, err := handler.pool.Query(ctx, statement, space, before, params.ScopeID, subject, roles, limit+1)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list datastores: %w", err))

		return
	}

	found, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (generated.Datastore, error) {
		record, err := scanDatastore(row)

		return record.Datastore, err
	})

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list datastores: %w", err))

		return
	}

	items, next, err := httpapi.Paginate(found, limit, func(item generated.Datastore) uuid.UUID {
		return item.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.DatastorePage{Items: items, NextCursor: next})
}

func (handler *Handler) CreateDatastore(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()

	var body generated.DatastoreCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var created generated.Datastore

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		var err error

		created, err = handler.create(ctx, tx, uuid.UUID(workspace), body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, created)
}

func (handler *Handler) create(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.DatastoreCreate,
) (generated.Datastore, error) {
	if err := identity.RequireFresh(ctx, tx); err != nil {
		return generated.Datastore{}, err
	}

	if err := access.Require(ctx, tx, access.Request{
		Workspace: workspace, Permission: access.DatastoreCreate, Scope: body.ScopeID,
	}); err != nil {
		return generated.Datastore{}, err
	}

	name := strings.TrimSpace(body.Name)
	description := valueOf(body.Description)

	if name == "" || hasControls(name) || strings.TrimSpace(body.Engine) == "" || hasControls(body.Engine) ||
		hasControls(description) {
		return generated.Datastore{}, fault.Invalid("A datastore needs a name and an engine, without control characters.")
	}

	endpoint, options, err := cleanEndpoint(body.Endpoint)

	if err != nil {
		return generated.Datastore{}, err
	}

	driver := strings.TrimSpace(valueOf(body.Driver))

	if driver == "" {
		driver = "external"
	}

	if hasControls(driver) || strings.ContainsAny(driver, " \t") {
		return generated.Datastore{}, fault.Invalid("The driver name cannot contain control characters or spaces.")
	}

	var scopes []uuid.UUID

	if body.ScopeIds != nil {
		scopes = *body.ScopeIds
	}

	if len(scopes) == 0 {
		scopes = []uuid.UUID{body.ScopeID}
	}

	if err := checkScopes(ctx, tx, workspace, scopes); err != nil {
		return generated.Datastore{}, err
	}

	id, err := uuid.NewV7()

	if err != nil {
		return generated.Datastore{}, fmt.Errorf("create datastore ID: %w", err)
	}

	if err := handler.gate.AdmitChange(ctx, tx, access.Change{
		Workspace: workspace, Action: "datastore.created", Resource: id,
		Places: []access.Place{{Scope: body.ScopeID}},
		Content: map[string]any{
			"name": name, "engine": body.Engine, "driver": driver, "endpointHost": valueOf(endpoint.Host),
			"endpointPort": endpoint.Port, "scopeIds": scopes,
		},
	}); err != nil {
		return generated.Datastore{}, err
	}

	author := access.Current(ctx)

	if err := quotas.Check(ctx, tx, quotas.Request{
		Workspace: workspace, Resource: quotas.ResourceDatastores, Scope: body.ScopeID, Amount: 1,
	}); err != nil {
		return generated.Datastore{}, err
	}

	encoded, err := json.Marshal(options)

	if err != nil {
		return generated.Datastore{}, fmt.Errorf("encode endpoint options: %w", err)
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO datastores (id, workspace_id, scope_id, owner_id, owner_name, name, description, engine,
			endpoint_host, endpoint_port, endpoint_database, endpoint_options, driver, creator_kind, creator_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`,
		id, workspace, body.ScopeID, author.Identifier(), author.Name, name, description, body.Engine,
		valueOf(endpoint.Host), endpoint.Port, valueOf(endpoint.Database), encoded, driver, author.Kind,
		author.Identifier(),
	)

	if err != nil {
		if strings.Contains(err.Error(), "datastores_name") {
			return generated.Datastore{}, fault.Conflict("datastore_exists", "This workspace already has a datastore with that name.")
		}

		return generated.Datastore{}, fmt.Errorf("insert datastore: %w", err)
	}

	for _, scope := range scopes {
		if _, err := tx.Exec(ctx, `
			INSERT INTO datastore_scopes (workspace_id, datastore_id, scope_id) VALUES ($1, $2, $3)`,
			workspace, id, scope); err != nil {
			return generated.Datastore{}, fmt.Errorf("insert datastore scope: %w", err)
		}
	}

	created, err := loadDatastore(ctx, tx, workspace, id)

	if err != nil {
		return generated.Datastore{}, err
	}

	if err := record(ctx, tx, workspace, id, body.ScopeID, "datastore.created", map[string]any{
		"name": name, "engine": body.Engine, "driver": driver,
	}); err != nil {
		return generated.Datastore{}, err
	}

	return created.Datastore, events.Append(ctx, tx, events.Event{
		Workspace: workspace, Type: "datastore.created", Resource: id, Scope: body.ScopeID,
	})
}

func (handler *Handler) GetDatastore(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.DatastorePath,
) {
	found, err := findDatastore(r.Context(), handler.pool, uuid.UUID(workspace), uuid.UUID(id), access.DatastoreUse)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, found.Datastore)
}

func (handler *Handler) UpdateDatastore(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.DatastorePath,
) {
	ctx := r.Context()

	var body generated.DatastoreUpdate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var changed generated.Datastore

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		space := uuid.UUID(workspace)
		datastoreID := uuid.UUID(id)

		if err := identity.RequireFresh(ctx, tx); err != nil {
			return err
		}

		current, err := findDatastore(ctx, tx, space, datastoreID, access.DatastoreCreate)

		if err != nil {
			return err
		}

		if body.Description != nil && hasControls(*body.Description) {
			return fault.Invalid("The description cannot contain control characters.")
		}

		name := current.Name
		description := current.Description
		driver := current.Driver

		if body.Name != nil {
			name = strings.TrimSpace(*body.Name)

			if name == "" || hasControls(name) {
				return fault.Invalid("A datastore needs a name without control characters.")
			}
		}

		if body.Description != nil {
			description = *body.Description
		}

		if body.Driver != nil {
			driver = strings.TrimSpace(*body.Driver)

			if driver == "" || hasControls(driver) || strings.ContainsAny(driver, " \t") {
				return fault.Invalid("The driver name cannot contain control characters or spaces.")
			}
		}

		endpoint := current.Endpoint
		options := current.options

		if body.Endpoint != nil {
			endpoint, options, err = cleanEndpoint(*body.Endpoint)

			if err != nil {
				return err
			}
		}

		encoded, err := json.Marshal(options)

		if err != nil {
			return fmt.Errorf("encode endpoint options: %w", err)
		}

		scopes := current.ScopeIds

		if body.ScopeIds != nil {
			scopes = *body.ScopeIds

			if len(scopes) == 0 {
				return fault.Invalid("A datastore needs at least one scope that may use it.")
			}

			if err := checkScopes(ctx, tx, space, scopes); err != nil {
				return err
			}
		}

		if err := handler.gate.AdmitChange(ctx, tx, access.Change{
			Workspace: space, Action: "datastore.updated", Resource: datastoreID,
			Places: []access.Place{{Scope: current.ScopeID}},
			Content: map[string]any{
				"name": name, "description": description, "driver": driver, "endpoint": endpoint, "scopeIds": scopes,
			},
		}); err != nil {
			return err
		}

		_, err = tx.Exec(ctx, `
			UPDATE datastores SET name = $3, description = $4, endpoint_host = $5, endpoint_port = $6,
				endpoint_database = $7, endpoint_options = $8, driver = $9, updated_at = now()
			WHERE workspace_id = $1 AND id = $2`,
			space, datastoreID, name, description, valueOf(endpoint.Host), endpoint.Port, valueOf(endpoint.Database),
			encoded, driver,
		)

		if err != nil {
			if strings.Contains(err.Error(), "datastores_name") {
				return fault.Conflict("datastore_exists", "This workspace already has a datastore with that name.")
			}

			return fmt.Errorf("update datastore: %w", err)
		}

		if body.ScopeIds != nil {
			if err := replaceScopes(ctx, tx, space, datastoreID, scopes); err != nil {
				return err
			}
		}

		updated, err := loadDatastore(ctx, tx, space, datastoreID)

		if err != nil {
			return err
		}

		changed = updated.Datastore

		if err := record(ctx, tx, space, datastoreID, current.ScopeID, "datastore.updated", map[string]any{
			"name": name, "driver": driver,
		}); err != nil {
			return err
		}

		return events.Append(ctx, tx, events.Event{
			Workspace: space, Type: "datastore.updated", Resource: datastoreID, Scope: current.ScopeID,
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, changed)
}

func (handler *Handler) DeleteDatastore(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.DatastorePath,
) {
	ctx := r.Context()
	space := uuid.UUID(workspace)
	datastoreID := uuid.UUID(id)

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := identity.RequireFresh(ctx, tx); err != nil {
			return err
		}

		current, err := findDatastore(ctx, tx, space, datastoreID, access.DatastoreDestroy)

		if err != nil {
			return err
		}

		var used int

		if err := tx.QueryRow(ctx, `
			SELECT count(*) FROM datastore_bindings WHERE workspace_id = $1 AND datastore_id = $2`,
			space, datastoreID).Scan(&used); err != nil {
			return fmt.Errorf("count datastore bindings: %w", err)
		}

		if used > 0 {
			return fault.Conflict("datastore_in_use", "Remove every binding before you remove this datastore.")
		}

		if err := handler.gate.AdmitChange(ctx, tx, access.Change{
			Workspace: space, Action: "datastore.deleted", Resource: datastoreID,
			Places:  []access.Place{{Scope: current.ScopeID}},
			Content: map[string]any{"name": current.Name},
		}); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, "DELETE FROM datastores WHERE workspace_id = $1 AND id = $2", space, datastoreID); err != nil {
			return fmt.Errorf("delete datastore: %w", err)
		}

		if err := audit.Write(ctx, tx, audit.Record{
			Workspace: space, Action: "datastore.deleted", Kind: "datastore", Resource: datastoreID,
			Scope: current.ScopeID, Details: map[string]any{"name": current.Name},
		}); err != nil {
			return err
		}

		return events.Append(ctx, tx, events.Event{
			Workspace: space, Type: "datastore.deleted", Resource: datastoreID, Scope: current.ScopeID,
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (handler *Handler) ListDatastoreOutputs(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.DatastorePath,
) {
	ctx := r.Context()
	space := uuid.UUID(workspace)
	datastoreID := uuid.UUID(id)

	if _, err := findDatastore(ctx, handler.pool, space, datastoreID, access.DatastoreUse); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, err := loadOutputs(ctx, handler.pool, space, datastoreID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.DatastoreOutputList{Items: items})
}

func (handler *Handler) PutDatastoreOutput(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.DatastorePath,
	outputName generated.DatastoreOutputPath,
) {
	ctx := r.Context()

	var body generated.DatastoreOutputPut

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var stored generated.DatastoreOutput

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := identity.RequireFresh(ctx, tx); err != nil {
			return err
		}

		space, datastoreID := uuid.UUID(workspace), uuid.UUID(id)

		if _, err := findDatastore(ctx, tx, space, datastoreID, access.DatastoreCreate); err != nil {
			return err
		}

		if err := checkOutputName(outputName); err != nil {
			return err
		}

		description := valueOf(body.Description)

		if hasControls(description) || strings.TrimSpace(description) != description {
			return fault.Invalid("An output description cannot contain control characters or surrounding spaces.")
		}

		var err error

		stored, err = handler.storeOutput(
			ctx, tx, space, datastoreID, outputName, body.Secret, description, body.Value, "datastore.output_set",
		)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, stored)
}

func (handler *Handler) RotateDatastoreOutput(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.DatastorePath,
	outputName generated.DatastoreOutputPath,
) {
	ctx := r.Context()

	var body generated.DatastoreOutputRotate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var stored generated.DatastoreOutput
	var driverFailure *fault.Error

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := identity.RequireFresh(ctx, tx); err != nil {
			return err
		}

		space, datastoreID := uuid.UUID(workspace), uuid.UUID(id)

		current, err := findDatastore(ctx, tx, space, datastoreID, access.DatastoreCreate)

		if err != nil {
			return err
		}

		if current.ArchivedAt != nil {
			return fault.Conflict("datastore_archived", "Restore the datastore before rotating its outputs.")
		}

		if strings.TrimSpace(body.Value) == "" {
			return fault.Invalid("Give the new value.")
		}

		var secretFlag bool
		var description string

		err = tx.QueryRow(ctx, `
			SELECT secret, description FROM datastore_outputs
			WHERE workspace_id = $1 AND datastore_id = $2 AND name = $3`,
			space, datastoreID, outputName).Scan(&secretFlag, &description)

		if errors.Is(err, pgx.ErrNoRows) {
			return fault.Missing("datastore output")
		}

		if err != nil {
			return fmt.Errorf("read datastore output: %w", err)
		}

		if secretFlag {
			failure, driverErr := handler.rotateDriverCredential(ctx, tx, space, current, outputName, body.Value)

			if driverErr != nil {
				return driverErr
			}

			if failure != nil {
				driverFailure = failure

				// The failed driver operation is recorded and committed without changing the output.
				return nil //nolint:nilerr
			}
		}

		stored, err = handler.updateOutputValue(
			ctx, tx, space, datastoreID, outputName, secretFlag, description, body.Value, "datastore.output_rotated",
		)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if driverFailure != nil {
		httpapi.Fail(w, r, driverFailure)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, stored)
}

func (handler *Handler) RevealDatastoreOutput(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.DatastorePath,
	outputName generated.DatastoreOutputPath,
) {
	ctx := r.Context()
	space, datastoreID := uuid.UUID(workspace), uuid.UUID(id)

	var revealed generated.DatastoreOutputRevealed

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := identity.RequireFresh(ctx, tx); err != nil {
			return err
		}

		current, err := findDatastore(ctx, tx, space, datastoreID, access.DatastoreReveal)

		if err != nil {
			return err
		}

		var secretFlag bool
		var value *string
		var secretID *uuid.UUID
		var version int

		err = tx.QueryRow(ctx, `
			SELECT secret, value, secret_id, latest_version FROM datastore_outputs
			WHERE workspace_id = $1 AND datastore_id = $2 AND name = $3`,
			space, datastoreID, outputName).Scan(&secretFlag, &value, &secretID, &version)

		if errors.Is(err, pgx.ErrNoRows) {
			return fault.Missing("datastore output")
		}

		if err != nil {
			return fmt.Errorf("read datastore output: %w", err)
		}

		plain := ""

		if secretFlag {
			reference := release.Secret{ID: secretID.String(), Version: version}
			values, err := handler.vault.Open(ctx, tx, space, []release.Secret{reference})

			if err != nil {
				return err
			}

			plain = values[reference]
		} else if value != nil {
			plain = *value
		}

		if err := audit.Write(ctx, tx, audit.Record{
			Workspace: space, Action: "datastore.output_revealed", Kind: "datastore", Resource: datastoreID,
			Scope: current.ScopeID, Details: map[string]any{"name": outputName, "secret": secretFlag, "version": version},
		}); err != nil {
			return err
		}

		revealed = generated.DatastoreOutputRevealed{Name: outputName, Version: version, Value: plain}

		return nil
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.Header().Set("Cache-Control", "no-store")

	httpapi.Respond(w, r, http.StatusOK, revealed)
}

func (handler *Handler) storeOutput(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	datastoreID uuid.UUID,
	name string,
	secretFlag bool,
	description string,
	value string,
	action string,
) (generated.DatastoreOutput, error) {
	var existingSecret bool

	err := tx.QueryRow(ctx, `
		SELECT secret FROM datastore_outputs WHERE workspace_id = $1 AND datastore_id = $2 AND name = $3 FOR UPDATE`,
		workspace, datastoreID, name).Scan(&existingSecret)

	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return generated.DatastoreOutput{}, fmt.Errorf("read datastore output: %w", err)
	}

	if err == nil && existingSecret != secretFlag {
		return generated.DatastoreOutput{}, fault.Conflict(
			"output_kind_changed", "An output cannot change between a secret and a public value.",
		)
	}

	if err == nil {
		return handler.updateOutputValue(ctx, tx, workspace, datastoreID, name, secretFlag, description, value, action)
	}

	if secretFlag {
		if _, err := handler.createSecretOutput(ctx, tx, workspace, datastoreID, name, description, value); err != nil {
			return generated.DatastoreOutput{}, err
		}
	} else {
		_, err = tx.Exec(ctx, `
			INSERT INTO datastore_outputs (workspace_id, datastore_id, name, description, secret, latest_version, value)
			VALUES ($1, $2, $3, $4, false, 1, $5)`,
			workspace, datastoreID, name, description, value)

		if err != nil {
			return generated.DatastoreOutput{}, fmt.Errorf("insert datastore output: %w", err)
		}
	}

	stored, err := readOutput(ctx, tx, workspace, datastoreID, name)

	if err != nil {
		return stored, err
	}

	return stored, record(ctx, tx, workspace, datastoreID, uuid.Nil, action, map[string]any{
		"output": name, "secret": secretFlag, "version": stored.LatestVersion,
	})
}

func (handler *Handler) createSecretOutput(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	datastoreID uuid.UUID,
	name string,
	description string,
	value string,
) (uuid.UUID, error) {
	var scope uuid.UUID

	if err := tx.QueryRow(ctx, "SELECT scope_id FROM datastores WHERE workspace_id = $1 AND id = $2",
		workspace, datastoreID).Scan(&scope); err != nil {
		return uuid.Nil, fmt.Errorf("read datastore scope: %w", err)
	}

	secretID, err := uuid.NewV7()

	if err != nil {
		return uuid.Nil, fmt.Errorf("create secret ID: %w", err)
	}

	secretName := "datastore." + datastoreID.String() + "." + name

	if _, err := tx.Exec(ctx, `
		INSERT INTO secrets (id, workspace_id, scope_id, environment_id, name, latest_version)
		VALUES ($1, $2, $3, NULL, $4, 1)`,
		secretID, workspace, scope, secretName); err != nil {
		return uuid.Nil, fmt.Errorf("insert secret for datastore output: %w", err)
	}

	if err := handler.storeSecretVersion(ctx, tx, workspace, secretID, 1, value); err != nil {
		return uuid.Nil, err
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO datastore_outputs (workspace_id, datastore_id, name, description, secret, latest_version, secret_id)
		VALUES ($1, $2, $3, $4, true, 1, $5)`,
		workspace, datastoreID, name, description, secretID)

	if err != nil {
		return uuid.Nil, fmt.Errorf("insert datastore output: %w", err)
	}

	return secretID, nil
}

func (handler *Handler) updateOutputValue(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	datastoreID uuid.UUID,
	name string,
	secretFlag bool,
	description string,
	value string,
	action string,
) (generated.DatastoreOutput, error) {
	if secretFlag {
		var secretID uuid.UUID
		var version int

		err := tx.QueryRow(ctx, `
			UPDATE secrets s SET latest_version = s.latest_version + 1, updated_at = now()
			FROM datastore_outputs o
			WHERE o.workspace_id = $1 AND o.datastore_id = $2 AND o.name = $3 AND o.secret_id = s.id
				AND s.workspace_id = o.workspace_id
			RETURNING s.id, s.latest_version`,
			workspace, datastoreID, name).Scan(&secretID, &version)

		if errors.Is(err, pgx.ErrNoRows) {
			return generated.DatastoreOutput{}, fault.Missing("datastore output")
		}

		if err != nil {
			return generated.DatastoreOutput{}, fmt.Errorf("advance datastore output secret: %w", err)
		}

		if err := handler.storeSecretVersion(ctx, tx, workspace, secretID, version, value); err != nil {
			return generated.DatastoreOutput{}, err
		}

		_, err = tx.Exec(ctx, `
			UPDATE datastore_outputs SET latest_version = $4, description = $5, updated_at = now()
			WHERE workspace_id = $1 AND datastore_id = $2 AND name = $3`,
			workspace, datastoreID, name, version, description)

		if err != nil {
			return generated.DatastoreOutput{}, fmt.Errorf("update datastore output: %w", err)
		}
	} else {
		var version int

		err := tx.QueryRow(ctx, `
			UPDATE datastore_outputs SET value = $4, latest_version = latest_version + 1, description = $5,
				updated_at = now()
			WHERE workspace_id = $1 AND datastore_id = $2 AND name = $3
			RETURNING latest_version`,
			workspace, datastoreID, name, value, description).Scan(&version)

		if errors.Is(err, pgx.ErrNoRows) {
			return generated.DatastoreOutput{}, fault.Missing("datastore output")
		}

		if err != nil {
			return generated.DatastoreOutput{}, fmt.Errorf("update datastore output: %w", err)
		}
	}

	stored, err := readOutput(ctx, tx, workspace, datastoreID, name)

	if err != nil {
		return stored, err
	}

	return stored, record(ctx, tx, workspace, datastoreID, uuid.Nil, action, map[string]any{
		"output": name, "secret": secretFlag, "version": stored.LatestVersion,
	})
}

func (handler *Handler) storeSecretVersion(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	secretID uuid.UUID,
	version int,
	value string,
) error {
	sealed, err := handler.vault.Seal(ctx, tx, secrets.Versions, workspace, secretID, version, value)

	if err != nil {
		return err
	}

	id, err := uuid.NewV7()

	if err != nil {
		return fmt.Errorf("create secret version ID: %w", err)
	}

	author := access.Current(ctx)

	_, err = tx.Exec(ctx, `
		INSERT INTO secret_versions (id, workspace_id, secret_id, version, ciphertext, nonce, wrapped_key, key_nonce,
			key_id, author_kind, author_id, author_name)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
		id, workspace, secretID, version, sealed.Ciphertext, sealed.Nonce, sealed.Wrapped, sealed.Binding, sealed.KeyID,
		author.Kind, author.Identifier(), author.Name)

	if err != nil {
		return fmt.Errorf("store datastore output secret version: %w", err)
	}

	return nil
}

func (handler *Handler) rotateDriverCredential(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	current datastoreRecord,
	outputName string,
	value string,
) (*fault.Error, error) {
	driver, found := handler.drivers.Find(current.Driver)

	if !found || current.Driver == "external" {
		// An externally managed datastore keeps its credential outside Runtime. Storing the new output value still
		// makes it available as an exact secret version; the administrator updates the server itself.
		return nil, nil
	}

	operationID, err := uuid.NewV7()

	if err != nil {
		return nil, fmt.Errorf("create operation ID: %w", err)
	}

	databaseName := valueOf(current.Endpoint.Database)

	if err := handler.gate.AdmitChange(ctx, tx, access.Change{
		Workspace: workspace, Action: "datastore.operation_requested", Resource: operationID,
		Places: []access.Place{{Scope: current.ScopeID}},
		Content: map[string]any{
			"datastoreId": current.ID, "action": "rotate_credential", "database": databaseName, "account": outputName,
		},
	}); err != nil {
		return nil, err
	}

	outcome, driverErr := driver.RotateCredential(ctx, Spec{
		RequestID: operationID, Workspace: workspace, Datastore: current.ID, Engine: current.Engine,
		Host: valueOf(current.Endpoint.Host), Port: current.Endpoint.Port,
		EndpointDatabase: databaseName, Options: current.options,
		Database: databaseName, Account: outputName, Password: value,
	})

	state := "succeeded"

	var result []byte
	var failureCode, failureMessage *string
	var failure *fault.Error

	if driverErr == nil {
		result, err = json.Marshal(map[string]any{
			"database": outcome.Database, "account": outcome.Account, "state": outcome.State, "details": outcome.Details,
		})

		if err != nil {
			return nil, fmt.Errorf("encode driver outcome: %w", err)
		}

		if secretBearing(result, value) {
			result = nil
			driverErr = &DriverError{
				Code: CodeDriverInvalidResponse, Message: "The driver result contained a credential and was rejected.",
			}
		}
	}

	if driverErr != nil {
		state = "failed"
		code, message := driverFailureDetails(driverErr, value)
		failureCode, failureMessage = &code, &message
		failure = fault.Conflict(code, message)
	}

	author := access.Current(ctx)

	if _, err := tx.Exec(ctx, `
		INSERT INTO datastore_operations (id, workspace_id, datastore_id, driver, action, state, database_name,
			account_name, result, failure_code, failure_message, author_kind, author_id, author_name, completed_at)
		VALUES ($1, $2, $3, $4, 'rotate_credential', $5, $6, $7, $8, $9, $10, $11, $12, $13, now())`,
		operationID, workspace, current.ID, current.Driver, state, databaseName, outputName, result,
		failureCode, failureMessage, author.Kind, author.Identifier(), author.Name); err != nil {
		return nil, fmt.Errorf("insert datastore operation: %w", err)
	}

	if err := audit.Write(ctx, tx, audit.Record{
		Workspace: workspace, Action: "datastore.operation_" + state, Kind: "datastore", Resource: current.ID,
		Scope: current.ScopeID,
		Details: map[string]any{
			"operationId": operationID, "driver": current.Driver, "action": "rotate_credential", "state": state,
			"database": databaseName, "account": outputName, "failureCode": failureCode,
		},
	}); err != nil {
		return nil, err
	}

	if err := events.Append(ctx, tx, events.Event{
		Workspace: workspace, Type: "datastore.operation_" + state, Resource: current.ID, Scope: current.ScopeID,
	}); err != nil {
		return nil, err
	}

	return failure, nil
}

func loadOutputs(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	datastoreID uuid.UUID,
) ([]generated.DatastoreOutput, error) {
	rows, err := source.Query(ctx, `
		SELECT `+outputColumns+` FROM datastore_outputs o
		WHERE o.workspace_id = $1 AND o.datastore_id = $2 ORDER BY o.name`, workspace, datastoreID)

	if err != nil {
		return nil, fmt.Errorf("list datastore outputs: %w", err)
	}

	return pgx.CollectRows(rows, scanOutput)
}

func readOutput(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	datastoreID uuid.UUID,
	name string,
) (generated.DatastoreOutput, error) {
	rows, err := source.Query(ctx, `
		SELECT `+outputColumns+` FROM datastore_outputs o
		WHERE o.workspace_id = $1 AND o.datastore_id = $2 AND o.name = $3`, workspace, datastoreID, name)

	if err != nil {
		return generated.DatastoreOutput{}, fmt.Errorf("read datastore output: %w", err)
	}

	found, err := pgx.CollectExactlyOneRow(rows, scanOutput)

	if errors.Is(err, pgx.ErrNoRows) {
		return generated.DatastoreOutput{}, fault.Missing("datastore output")
	}

	return found, err
}

func scanOutput(row pgx.CollectableRow) (generated.DatastoreOutput, error) {
	var found generated.DatastoreOutput

	err := row.Scan(
		&found.Name, &found.Description, &found.Secret, &found.LatestVersion, &found.Value, &found.CreatedAt,
		&found.UpdatedAt,
	)

	return found, err
}

func findDatastore(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
	permission access.Permission,
) (datastoreRecord, error) {
	const statement = `SELECT ` + datastoreColumns + ` FROM datastores d WHERE d.workspace_id = $1 AND d.id = $2`

	rows, err := source.Query(ctx, statement, workspace, id)

	if err != nil {
		return datastoreRecord{}, fmt.Errorf("read datastore: %w", err)
	}

	found, err := pgx.CollectExactlyOneRow(rows, func(row pgx.CollectableRow) (datastoreRecord, error) {
		return scanDatastore(row)
	})

	if errors.Is(err, pgx.ErrNoRows) {
		return datastoreRecord{}, fault.Missing("datastore")
	}

	if err != nil {
		return datastoreRecord{}, fmt.Errorf("read datastore: %w", err)
	}

	if err := access.Require(ctx, source, access.Request{
		Workspace: workspace, Permission: permission, Scope: found.ScopeID,
	}); err != nil {
		return datastoreRecord{}, err
	}

	return found, nil
}

func loadDatastore(ctx context.Context, source database.Source, workspace uuid.UUID, id uuid.UUID) (datastoreRecord, error) {
	const statement = `SELECT ` + datastoreColumns + ` FROM datastores d WHERE d.workspace_id = $1 AND d.id = $2`

	rows, err := source.Query(ctx, statement, workspace, id)

	if err != nil {
		return datastoreRecord{}, fmt.Errorf("read datastore: %w", err)
	}

	found, err := pgx.CollectExactlyOneRow(rows, func(row pgx.CollectableRow) (datastoreRecord, error) {
		return scanDatastore(row)
	})

	if errors.Is(err, pgx.ErrNoRows) {
		return datastoreRecord{}, fault.Missing("datastore")
	}

	if err != nil {
		return datastoreRecord{}, fmt.Errorf("read datastore: %w", err)
	}

	return found, nil
}

func checkOutputName(name string) error {
	if !outputNamePattern.MatchString(name) || len(name) > 100 {
		return fault.Invalid("An output name uses lowercase letters, digits, and hyphens, such as db-password.")
	}

	return nil
}

func cleanEndpoint(endpoint generated.DatastoreEndpoint) (generated.DatastoreEndpoint, map[string]string, error) {
	host := valueOf(endpoint.Host)
	database := valueOf(endpoint.Database)
	cleaned := generated.DatastoreEndpoint{Host: &host, Port: endpoint.Port, Database: &database}

	options := map[string]string{}

	if endpoint.Options != nil {
		for key, value := range *endpoint.Options {
			if hasControls(key) || hasControls(value) || key == "" || len(key) > 100 || len(value) > 2000 {
				return cleaned, nil, fault.Invalid("Endpoint options need names and values without control characters.")
			}

			options[key] = value
		}
	}

	if len(options) > 50 {
		return cleaned, nil, fault.Invalid("A datastore endpoint has at most 50 options.")
	}

	for _, text := range []string{host, database} {
		if hasControls(text) {
			return cleaned, nil, fault.Invalid("The endpoint cannot contain control characters.")
		}
	}

	if len(host) > 255 || len(database) > 255 {
		return cleaned, nil, fault.Invalid("The endpoint host and database name are too long.")
	}

	if cleaned.Port != nil && (*cleaned.Port < 1 || *cleaned.Port > 65535) {
		return cleaned, nil, fault.Invalid("The endpoint port must be between 1 and 65535.")
	}

	if len(options) > 0 {
		cleaned.Options = &options
	}

	return cleaned, options, nil
}

func checkScopes(ctx context.Context, source database.Source, workspace uuid.UUID, scopes []uuid.UUID) error {
	if len(scopes) == 0 || len(scopes) > 100 {
		return fault.Invalid("Name between one and 100 scopes that may use the datastore.")
	}

	var count int

	if err := source.QueryRow(ctx, `
		SELECT count(DISTINCT id) FROM scopes WHERE workspace_id = $1 AND id = ANY ($2)`,
		workspace, scopes).Scan(&count); err != nil {
		return fmt.Errorf("read scopes: %w", err)
	}

	if count != len(uniqueScopes(scopes)) {
		return fault.Invalid("Every scope that may use the datastore must belong to this workspace.")
	}

	return nil
}

func uniqueScopes(scopes []uuid.UUID) []uuid.UUID {
	seen := map[uuid.UUID]bool{}
	unique := make([]uuid.UUID, 0, len(scopes))

	for _, scope := range scopes {
		if !seen[scope] {
			seen[scope] = true
			unique = append(unique, scope)
		}
	}

	return unique
}

func replaceScopes(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	datastoreID uuid.UUID,
	scopes []uuid.UUID,
) error {
	if _, err := tx.Exec(ctx, "DELETE FROM datastore_scopes WHERE workspace_id = $1 AND datastore_id = $2",
		workspace, datastoreID); err != nil {
		return fmt.Errorf("replace datastore scopes: %w", err)
	}

	for _, scope := range uniqueScopes(scopes) {
		if _, err := tx.Exec(ctx, `
			INSERT INTO datastore_scopes (workspace_id, datastore_id, scope_id) VALUES ($1, $2, $3)`,
			workspace, datastoreID, scope); err != nil {
			return fmt.Errorf("insert datastore scope: %w", err)
		}
	}

	return nil
}

func hasControls(text string) bool {
	return strings.ContainsFunc(text, unicode.IsControl)
}

func record(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	datastoreID uuid.UUID,
	scope uuid.UUID,
	action string,
	details map[string]any,
) error {
	return audit.Write(ctx, tx, audit.Record{
		Workspace: workspace, Action: action, Kind: "datastore", Resource: datastoreID, Scope: scope, Details: details,
	})
}
