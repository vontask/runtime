package extensions

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const maxLogLineBytes = 4096

type logPosition struct {
	At time.Time `json:"at"`
	ID int64     `json:"id"`
}

func validLogLevel(level string) bool {
	return level == "debug" || level == "info" || level == "warn" || level == "error"
}

func truncateUTF8(text string, limit int) string {
	if len(text) <= limit {
		return text
	}

	cut := limit

	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}

	return text[:cut]
}

// WriteActivationLog appends a bounded log line for an activation. It is used by dispatch and host calls.
func (handler *Handler) WriteActivationLog(
	ctx context.Context,
	workspace uuid.UUID,
	activation uuid.UUID,
	invocation uuid.UUID,
	level string,
	message string,
) error {
	if !validLogLevel(level) {
		return errors.New("log level must be debug, info, warn, or error")
	}

	message = truncateUTF8(message, maxLogLineBytes)

	var invocationID *uuid.UUID

	if invocation != uuid.Nil {
		value := invocation
		invocationID = &value
	}

	const insert = `INSERT INTO extension_logs (workspace_id, activation_id, invocation_id, level, message)
		VALUES ($1, $2, $3, $4, $5)`

	if _, err := handler.pool.Exec(ctx, insert, workspace, activation, invocationID, level, message); err != nil {
		return fmt.Errorf("write activation log: %w", err)
	}

	return nil
}

// ListExtensionLogs returns the latest log lines of an activation, newest first.
func (handler *Handler) ListExtensionLogs(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	activationID openapi_types.UUID,
	params generated.ListExtensionLogsParams,
) {
	ctx := r.Context()
	limit := httpapi.Limit((*int)(params.Limit))

	after, err := httpapi.Position[logPosition]((*string)(params.Cursor))

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var afterAt *time.Time
	var afterID *int64

	if after != nil {
		afterAt = &after.At
		afterID = &after.ID
	}

	var result generated.ExtensionLogPage

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		record, err := loadActivation(ctx, tx, workspaceID, activationID)

		if err != nil {
			return err
		}

		if err := requireActivationRead(ctx, tx, workspaceID, record); err != nil {
			return err
		}

		const query = `SELECT id, invocation_id, at, level, message FROM extension_logs
			WHERE workspace_id = $1 AND activation_id = $2
				AND ($3::timestamptz IS NULL OR (at, id) < ($3::timestamptz, $4::bigint))
			ORDER BY at DESC, id DESC LIMIT $5`

		rows, err := tx.Query(ctx, query, workspaceID, activationID, afterAt, afterID, limit+1)

		if err != nil {
			return fmt.Errorf("read activation logs: %w", err)
		}

		items := make([]generated.ExtensionLog, 0, limit+1)

		for rows.Next() {
			var item generated.ExtensionLog

			if err := rows.Scan(
				&item.ID, &item.InvocationID, &item.At, &item.Level, &item.Message,
			); err != nil {
				rows.Close()

				return fmt.Errorf("read activation log: %w", err)
			}

			items = append(items, item)
		}

		if err := rows.Err(); err != nil {
			rows.Close()

			return fmt.Errorf("read activation logs: %w", err)
		}

		rows.Close()

		positions := make([]logPosition, len(items))

		for index, item := range items {
			positions[index] = logPosition{At: item.At, ID: item.ID}
		}

		chosen, next, err := httpapi.Paginate(positions, limit, func(item logPosition) logPosition {
			return item
		})

		if err != nil {
			return err
		}

		page := make([]generated.ExtensionLog, 0, len(chosen))

		for _, position := range chosen {
			for _, item := range items {
				if item.ID == position.ID {
					page = append(page, item)

					break
				}
			}
		}

		result = generated.ExtensionLogPage{Items: page, NextCursor: next}

		return nil
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, result)
}

func missingActivation() error {
	return fault.Missing("activation")
}
