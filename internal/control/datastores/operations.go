package datastores

import (
	"context"
	"encoding/json"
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
	"github.com/vontask/runtime/internal/control/identity"
)

func (handler *Handler) ListDatastoreOperations(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.DatastorePath,
	params generated.ListDatastoreOperationsParams,
) {
	ctx := r.Context()
	space, datastoreID := uuid.UUID(workspace), uuid.UUID(id)

	if _, err := findDatastore(ctx, handler.pool, space, datastoreID, access.DatastoreUse); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	before, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)

	rows, err := handler.pool.Query(ctx, `
		SELECT id, datastore_id, driver, action, state, database_name, account_name, result, failure_code,
			failure_message, author_kind, author_id, author_name, created_at, completed_at
		FROM datastore_operations
		WHERE workspace_id = $1 AND datastore_id = $2 AND ($3::uuid IS NULL OR id < $3)
		ORDER BY id DESC LIMIT $4`, space, datastoreID, before, limit+1)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list datastore operations: %w", err))

		return
	}

	items, err := pgx.CollectRows(rows, scanOperation)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list datastore operations: %w", err))

		return
	}

	page, next, err := httpapi.Paginate(items, limit, func(item generated.DatastoreOperation) uuid.UUID {
		return item.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.DatastoreOperationPage{Items: page, NextCursor: next})
}

func (handler *Handler) CreateDatastoreOperation(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.DatastorePath,
) {
	ctx := r.Context()

	var body generated.DatastoreOperationCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	space, datastoreID := uuid.UUID(workspace), uuid.UUID(id)

	var stored generated.DatastoreOperation
	var driverFailure *fault.Error

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := identity.RequireFresh(ctx, tx); err != nil {
			return err
		}

		action := string(body.Action)
		permission := access.DatastoreCreate

		if action == "archive" || action == "remove" || action == "retire_credential" {
			permission = access.DatastoreDestroy
		}

		current, err := findDatastore(ctx, tx, space, datastoreID, permission)

		if err != nil {
			return err
		}

		if current.ArchivedAt != nil {
			return fault.Conflict("datastore_archived", "Restore the datastore before it can do more work.")
		}

		driver, found := handler.drivers.Find(current.Driver)

		if !found {
			return fault.Conflict(
				"driver_unavailable",
				"No driver named "+current.Driver+" is available on this server for "+current.Engine+". Register, adopt, and manage the database by hand instead.",
			)
		}

		databaseName := valueOf(body.Database)
		accountName := valueOf(body.Account)
		password := valueOf(body.Password)

		if hasControls(databaseName) || hasControls(accountName) || len(databaseName) > 255 || len(accountName) > 255 {
			return fault.Invalid("The database and account names cannot contain control characters.")
		}

		if databaseName == "" {
			return fault.Invalid("Give the database name.")
		}

		if (action == "rotate_credential" || action == "retire_credential") && accountName == "" {
			return fault.Invalid("Give the account whose credential this action applies to.")
		}

		if action == "rotate_credential" && strings.TrimSpace(password) == "" {
			return fault.Invalid("Give the new password for the credential rotation.")
		}

		operationID, err := uuid.NewV7()

		if err != nil {
			return fmt.Errorf("create operation ID: %w", err)
		}

		if err := handler.gate.AdmitChange(ctx, tx, access.Change{
			Workspace: space, Action: "datastore.operation_requested", Resource: operationID,
			Places:  []access.Place{{Scope: current.ScopeID}},
			Content: map[string]any{"datastoreId": datastoreID, "action": action, "database": databaseName, "account": accountName},
		}); err != nil {
			return err
		}

		spec := Spec{
			RequestID: operationID, Workspace: space, Datastore: datastoreID, Engine: current.Engine,
			Host: valueOf(current.Endpoint.Host), Port: current.Endpoint.Port,
			EndpointDatabase: valueOf(current.Endpoint.Database), Options: current.options,
			Database: databaseName, Account: accountName, Password: password,
		}

		outcome, driverErr := runDriver(ctx, driver, action, spec)

		author := access.Current(ctx)
		state := "succeeded"

		var result []byte
		var failureCode, failureMessage *string

		if driverErr == nil {
			result, err = json.Marshal(map[string]any{
				"database": outcome.Database, "account": outcome.Account, "state": outcome.State,
				"details": outcome.Details,
			})

			if err != nil {
				return fmt.Errorf("encode driver outcome: %w", err)
			}

			if secretBearing(result, password) {
				result = nil
				driverErr = &DriverError{
					Code: CodeDriverInvalidResponse, Message: "The driver result contained a credential and was rejected.",
				}
			}
		}

		if driverErr != nil {
			state = "failed"
			code, message := driverFailureDetails(driverErr, password)

			failureCode, failureMessage = &code, &message
			driverFailure = fault.Conflict(code, message)
		}

		_, err = tx.Exec(ctx, `
			INSERT INTO datastore_operations (id, workspace_id, datastore_id, driver, action, state, database_name,
				account_name, result, failure_code, failure_message, author_kind, author_id, author_name, completed_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, now())`,
			operationID, space, datastoreID, current.Driver, action, state, databaseName, accountName, result,
			failureCode, failureMessage, author.Kind, author.Identifier(), author.Name)

		if err != nil {
			return fmt.Errorf("insert datastore operation: %w", err)
		}

		stored, err = readOperation(ctx, tx, space, datastoreID, operationID)

		if err != nil {
			return err
		}

		if err := audit.Write(ctx, tx, audit.Record{
			Workspace: space, Action: "datastore.operation_" + state, Kind: "datastore", Resource: datastoreID,
			Scope: current.ScopeID,
			Details: map[string]any{
				"operationId": operationID, "driver": current.Driver, "action": action, "state": state,
				"database": databaseName, "account": accountName, "failureCode": failureCode,
			},
		}); err != nil {
			return err
		}

		return events.Append(ctx, tx, events.Event{
			Workspace: space, Type: "datastore.operation_" + state, Resource: datastoreID, Scope: current.ScopeID,
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if driverFailure != nil {
		httpapi.Fail(w, r, driverFailure)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, stored)
}

func runDriver(ctx context.Context, driver Driver, action string, spec Spec) (Outcome, error) {
	switch action {
	case "create":
		return driver.Create(ctx, spec)
	case "adopt":
		return driver.Adopt(ctx, spec)
	case "archive":
		return driver.Archive(ctx, spec)
	case "remove":
		return driver.Remove(ctx, spec)
	case "rotate_credential":
		return driver.RotateCredential(ctx, spec)
	case "retire_credential":
		return driver.RetireCredential(ctx, spec)
	default:
		return Outcome{}, &DriverError{Code: CodeDriverFailed, Message: "The driver operation is not recognised."}
	}
}

func driverFailureDetails(err error, password string) (string, string) {
	code := CodeDriverFailed
	message := err.Error()

	var failure *DriverError

	if errors.As(err, &failure) && failure.Code != "" {
		code = failure.Code
		message = failure.Message
	}

	if password != "" {
		message = strings.ReplaceAll(message, password, "[redacted]")
	}

	message = strings.TrimSpace(message)

	if len(message) > 300 {
		message = message[:300]
	}

	if message == "" {
		message = "The driver could not complete the operation."
	}

	return code, message
}

func readOperation(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	datastoreID uuid.UUID,
	operationID uuid.UUID,
) (generated.DatastoreOperation, error) {
	rows, err := source.Query(ctx, `
		SELECT id, datastore_id, driver, action, state, database_name, account_name, result, failure_code,
			failure_message, author_kind, author_id, author_name, created_at, completed_at
		FROM datastore_operations WHERE workspace_id = $1 AND datastore_id = $2 AND id = $3`,
		workspace, datastoreID, operationID)

	if err != nil {
		return generated.DatastoreOperation{}, fmt.Errorf("read datastore operation: %w", err)
	}

	found, err := pgx.CollectExactlyOneRow(rows, scanOperation)

	if errors.Is(err, pgx.ErrNoRows) {
		return generated.DatastoreOperation{}, fault.Missing("datastore operation")
	}

	if err != nil {
		return generated.DatastoreOperation{}, fmt.Errorf("read datastore operation: %w", err)
	}

	return found, nil
}

func scanOperation(row pgx.CollectableRow) (generated.DatastoreOperation, error) {
	var found generated.DatastoreOperation
	var action, state string
	var result []byte
	var authorKind string

	err := row.Scan(
		&found.ID, &found.DatastoreID, &found.Driver, &action, &state, &found.Database, &found.Account, &result,
		&found.FailureCode, &found.FailureMessage, &authorKind, &found.Author.ID, &found.Author.Name, &found.CreatedAt,
		&found.CompletedAt,
	)

	if err != nil {
		return found, err
	}

	found.Action = generated.DatastoreOperationAction(action)
	found.State = generated.DatastoreOperationState(state)
	found.Author.Kind = generated.ActorKind(authorKind)

	if len(result) > 0 {
		decoded := map[string]any{}

		if err := json.Unmarshal(result, &decoded); err != nil {
			return found, fmt.Errorf("decode operation result: %w", err)
		}

		found.Result = &decoded
	}

	return found, nil
}

func valueOf(text *string) string {
	if text == nil {
		return ""
	}

	return *text
}
