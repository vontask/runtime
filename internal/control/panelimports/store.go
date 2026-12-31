package panelimports

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

type itemSpec struct {
	Kind       generated.PanelImportItemKind
	SourceID   string
	SourceName string
	Action     generated.PanelImportItemAction
	Status     generated.PanelImportItemStatus
	TargetKind string
	TargetID   *uuid.UUID
	Message    string
	Details    map[string]any
}

func (handler *Handler) recordItem(
	ctx context.Context,
	workspaceID uuid.UUID,
	importID uuid.UUID,
	item itemSpec,
) error {
	details := item.Details

	if details == nil {
		details = map[string]any{}
	}

	encoded, err := json.Marshal(details)

	if err != nil {
		return fmt.Errorf("encode panel import item: %w", err)
	}

	id, err := uuid.NewV7()

	if err != nil {
		return fmt.Errorf("create panel import item ID: %w", err)
	}

	_, err = handler.pool.Exec(ctx, `
		INSERT INTO panel_import_items (id, workspace_id, import_id, kind, source_id, source_name, action, status,
			target_kind, target_id, message, details)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		ON CONFLICT (import_id, kind, source_id) DO UPDATE SET
			source_name = excluded.source_name, action = excluded.action, status = excluded.status,
			target_kind = excluded.target_kind, target_id = coalesce(excluded.target_id, panel_import_items.target_id),
			message = excluded.message, details = excluded.details, updated_at = now()`,
		id, workspaceID, importID, string(item.Kind), item.SourceID, item.SourceName, string(item.Action),
		string(item.Status), item.TargetKind, item.TargetID, item.Message, encoded)

	if err != nil {
		return fmt.Errorf("record panel import item: %w", err)
	}

	return nil
}

func (handler *Handler) mapping(
	ctx context.Context,
	source database.Source,
	connectionID uuid.UUID,
	kind string,
	sourceID string,
) (*uuid.UUID, string, bool, error) {
	var targetID *uuid.UUID
	var fingerprint *string

	err := source.QueryRow(ctx, `
		SELECT target_id, fingerprint FROM panel_import_objects
		WHERE connection_id = $1 AND kind = $2 AND source_id = $3`, connectionID, kind, sourceID).
		Scan(&targetID, &fingerprint)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", false, nil
	}

	if err != nil {
		return nil, "", false, fmt.Errorf("read panel import mapping: %w", err)
	}

	value := ""

	if fingerprint != nil {
		value = *fingerprint
	}

	return targetID, value, true, nil
}

func (handler *Handler) saveMapping(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID uuid.UUID,
	connectionID uuid.UUID,
	kind string,
	sourceID string,
	targetID *uuid.UUID,
	fingerprint string,
) error {
	var printValue *string

	if fingerprint != "" {
		value := fingerprint
		printValue = &value
	}

	_, err := tx.Exec(ctx, `
		INSERT INTO panel_import_objects (workspace_id, connection_id, kind, source_id, target_id, fingerprint)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (connection_id, kind, source_id) DO UPDATE SET
			target_id = coalesce(excluded.target_id, panel_import_objects.target_id),
			fingerprint = excluded.fingerprint, updated_at = now()`,
		workspaceID, connectionID, kind, sourceID, targetID, printValue)

	if err != nil {
		return fmt.Errorf("save panel import mapping: %w", err)
	}

	return nil
}
