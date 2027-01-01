package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/extension/host"
	"github.com/vontask/runtime/sdk/plugin/abi"
)

const eventCollectBatch = 500

type collectedEvent struct {
	transaction string
	id          int64
	eventType   string
	resourceID  *uuid.UUID
	scopeID     *uuid.UUID
	environment *uuid.UUID
	at          time.Time
}

func eventMatches(patterns []string, eventType string) bool {
	for _, pattern := range patterns {
		if pattern == "*" {
			return true
		}

		matched, err := path.Match(pattern, eventType)
		if err == nil && matched {
			return true
		}
	}

	return false
}

func (service *Service) collectEvents(ctx context.Context) error {
	enabled, err := service.effectiveEnabled(ctx, service.pool)
	if err != nil || !enabled {
		return err
	}

	rows, err := service.pool.Query(ctx, `
		SELECT DISTINCT a.id FROM extension_activations a
		JOIN extension_approvals ap ON ap.workspace_id = a.workspace_id AND ap.activation_id = a.id
		WHERE a.state IN ('active', 'update_pending') AND ap.kind = 'event' AND ap.state = 'approved'
		ORDER BY a.id LIMIT 100`)
	if err != nil {
		return fmt.Errorf("find event activations: %w", err)
	}

	var activations []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			rows.Close()

			return fmt.Errorf("find event activations: %w", err)
		}

		activations = append(activations, id)
	}
	rows.Close()

	if err := rows.Err(); err != nil {
		return fmt.Errorf("find event activations: %w", err)
	}

	for _, id := range activations {
		if err := service.collectActivationEvents(ctx, id); err != nil {
			return err
		}
	}

	return nil
}

func (service *Service) collectActivationEvents(ctx context.Context, activationID uuid.UUID) error {
	return database.Transact(ctx, service.pool, func(tx pgx.Tx) error {
		const setup = `
			SELECT a.workspace_id,
				coalesce((SELECT min(decided_at) FROM extension_approvals
					WHERE workspace_id = a.workspace_id AND activation_id = a.id AND kind = 'event'
						AND state = 'approved'), a.created_at)
			FROM extension_activations a
			WHERE a.id = $1 AND a.state IN ('active', 'update_pending')`

		var workspace uuid.UUID
		var approvalStart time.Time
		err := tx.QueryRow(ctx, setup, activationID).Scan(&workspace, &approvalStart)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}

		if err != nil {
			return fmt.Errorf("read event activation: %w", err)
		}

		rows, err := tx.Query(ctx, `
			SELECT value FROM extension_approvals
			WHERE workspace_id = $1 AND activation_id = $2 AND kind = 'event' AND state = 'approved'`,
			workspace, activationID)
		if err != nil {
			return fmt.Errorf("read event approvals: %w", err)
		}

		var patterns []string
		for rows.Next() {
			var value string
			if err := rows.Scan(&value); err != nil {
				rows.Close()

				return fmt.Errorf("read event approvals: %w", err)
			}

			patterns = append(patterns, value)
		}
		rows.Close()

		if err := rows.Err(); err != nil {
			return fmt.Errorf("read event approvals: %w", err)
		}

		if len(patterns) == 0 {
			return nil
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO extension_event_cursors (activation_id, workspace_id)
			VALUES ($1, $2) ON CONFLICT (activation_id) DO NOTHING`, activationID, workspace); err != nil {
			return fmt.Errorf("create event cursor: %w", err)
		}

		var transaction string
		var lastID int64
		err = tx.QueryRow(ctx, `
			SELECT event_transaction::text, event_id FROM extension_event_cursors
			WHERE activation_id = $1 FOR UPDATE`, activationID).Scan(&transaction, &lastID)
		if err != nil {
			return fmt.Errorf("lock event cursor: %w", err)
		}

		const read = `
			SELECT e.transaction::text, e.id, e.type, e.resource_id, e.scope_id, e.environment_id, e.at
			FROM events e
			WHERE e.workspace_id = $1 AND (e.transaction, e.id) > ($2::text::xid8, $3::bigint)
				AND e.transaction < ` + database.Settled + `
				AND e.at >= $4
			ORDER BY e.transaction, e.id LIMIT $5`

		eventRows, err := tx.Query(ctx, read, workspace, transaction, lastID, approvalStart, eventCollectBatch)
		if err != nil {
			return fmt.Errorf("read events for extension: %w", err)
		}

		events, err := pgx.CollectRows(eventRows, func(row pgx.CollectableRow) (collectedEvent, error) {
			var item collectedEvent
			err := row.Scan(
				&item.transaction, &item.id, &item.eventType, &item.resourceID, &item.scopeID, &item.environment, &item.at,
			)

			return item, err
		})
		if err != nil {
			return fmt.Errorf("read events for extension: %w", err)
		}

		if len(events) == 0 {
			return nil
		}

		freshAfter := time.Now().UTC().Add(-service.freshness)
		last := events[len(events)-1]

		for _, item := range events {
			if item.at.Before(freshAfter) || !eventMatches(patterns, item.eventType) {
				continue
			}

			id, err := uuid.NewV7()
			if err != nil {
				return err
			}

			if _, err := tx.Exec(ctx, `
				INSERT INTO extension_event_deliveries (id, workspace_id, activation_id, event_transaction, event_id,
					type, resource_id, scope_id, environment_id)
				VALUES ($1, $2, $3, $4::text::xid8, $5, $6, $7, $8, $9)
				ON CONFLICT (activation_id, event_transaction, event_id) DO NOTHING`,
				id, workspace, activationID, item.transaction, item.id, item.eventType, item.resourceID, item.scopeID,
				item.environment); err != nil {
				return fmt.Errorf("store extension event delivery: %w", err)
			}
		}

		_, err = tx.Exec(ctx, `
			UPDATE extension_event_cursors SET event_transaction = $2::text::xid8, event_id = $3
			WHERE activation_id = $1`, activationID, last.transaction, last.id)
		if err != nil {
			return fmt.Errorf("advance event cursor: %w", err)
		}

		return nil
	})
}

type deliveryRow struct {
	id          uuid.UUID
	workspace   uuid.UUID
	activation  uuid.UUID
	transaction string
	eventID     int64
	eventType   string
	resourceID  *uuid.UUID
	scopeID     *uuid.UUID
	environment *uuid.UUID
	attempts    int
	lease       uuid.UUID
}

func (service *Service) claimDelivery(ctx context.Context) (*deliveryRow, error) {
	lease := service.deliveryLease()
	leaseID := uuid.New()

	const claim = `
		UPDATE extension_event_deliveries d
		SET lease_id = $1, leased_until = now() + make_interval(secs => $2)
		WHERE d.id = (
			SELECT c.id FROM extension_event_deliveries c
			JOIN extension_activations a ON a.id = c.activation_id AND a.state IN ('active', 'update_pending')
			WHERE c.state = 'pending' AND c.next_at <= now()
				AND (c.leased_until IS NULL OR c.leased_until < now())
				AND EXISTS (SELECT 1 FROM extension_settings s WHERE s.singleton AND s.enabled)
			ORDER BY c.next_at, c.id LIMIT 1 FOR UPDATE OF c SKIP LOCKED
		)
		RETURNING d.id, d.workspace_id, d.activation_id, d.event_transaction::text, d.event_id, d.type,
			d.resource_id, d.scope_id, d.environment_id, d.attempts, d.lease_id`

	var row deliveryRow
	err := service.pool.QueryRow(ctx, claim, leaseID, lease.Seconds()).Scan(
		&row.id, &row.workspace, &row.activation, &row.transaction, &row.eventID, &row.eventType,
		&row.resourceID, &row.scopeID, &row.environment, &row.attempts, &row.lease,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("claim extension event delivery: %w", err)
	}

	return &row, nil
}

func (service *Service) deliveryLease() time.Duration {
	lease := service.lease
	if lease < 90*time.Second {
		lease = 90 * time.Second
	}

	return lease
}

func (service *Service) deliverEvents(ctx context.Context) error {
	enabled, err := service.effectiveEnabled(ctx, service.pool)
	if err != nil || !enabled {
		return err
	}

	for range 10 {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		row, err := service.claimDelivery(ctx)
		if err != nil || row == nil {
			return err
		}

		if err := service.deliverEvent(ctx, *row); err != nil {
			service.logger.WarnContext(
				ctx, "Extension event delivery failed.", "activation", row.activation, "delivery", row.id, "error", err,
			)
		}
	}

	return nil
}

func permissionForEvent(eventType string) (access.Permission, bool) {
	switch {
	case strings.HasPrefix(eventType, "instance."), strings.HasPrefix(eventType, "inventory."):
		return access.InstanceRead, true
	case strings.HasPrefix(eventType, "deployment."), strings.HasPrefix(eventType, "operation."),
		eventType == "bulk_operation.progressed":
		return access.OperationRead, true
	case strings.HasPrefix(eventType, "backup."), strings.HasPrefix(eventType, "transfer."):
		return access.BackupRead, true
	case strings.HasPrefix(eventType, "agent."):
		return access.AgentRead, true
	case eventType == "target.updated", eventType == "mirror.advanced", strings.HasPrefix(eventType, "proposal."),
		strings.HasPrefix(eventType, "attention."), strings.HasPrefix(eventType, "draft."):
		return access.ConfigRead, true
	default:
		return "", false
	}
}

var blockedPluginPermissions = map[string]bool{
	"secret.reveal": true, "secret.declassify": true, "datastore.reveal": true,
	"access.manage": true, "token.manage": true, "proposal.review": true, "governance.override": true,
}

func (service *Service) eventPermitted(
	ctx context.Context,
	act activation,
	approved approvals,
	row deliveryRow,
) (bool, error) {
	if !eventMatches(approved.Events, row.eventType) {
		return false, nil
	}

	permission, known := permissionForEvent(row.eventType)
	if !known || blockedPluginPermissions[string(permission)] || !approved.Permissions[string(permission)] {
		return false, nil
	}

	scope := uuid.Nil
	if row.scopeID != nil {
		scope = *row.scopeID
	}

	if scope == uuid.Nil {
		err := service.pool.QueryRow(ctx, "SELECT root_scope_id FROM workspaces WHERE id = $1", act.Workspace).Scan(&scope)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}

		if err != nil {
			return false, fmt.Errorf("read workspace root: %w", err)
		}
	}

	var covered bool
	err := service.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM scopes s
			WHERE s.workspace_id = $1 AND s.id = $2 AND $3 = ANY (s.lineage))`,
		act.Workspace, scope, act.Scope).Scan(&covered)
	if err != nil {
		return false, fmt.Errorf("check event scope: %w", err)
	}

	return covered, nil
}

type eventData struct {
	ID          string     `json:"id"`
	Type        string     `json:"type"`
	ResourceID  *uuid.UUID `json:"resourceId,omitempty"`
	ScopeID     *uuid.UUID `json:"scopeId,omitempty"`
	Environment *uuid.UUID `json:"environmentId,omitempty"`
	At          time.Time  `json:"at"`
}

func (service *Service) deliverEvent(ctx context.Context, row deliveryRow) error {
	act, err := loadActivationByID(ctx, service.pool, row.activation)
	if isMissing(err) {
		return nil
	}

	if err != nil {
		return err
	}

	runnable, err := service.ensureRunnable(ctx, service.pool, act)
	if err != nil {
		var failure *fault.Error
		if errors.As(err, &failure) {
			if failure.Code == "extension_inactive" {
				return service.releaseDelivery(ctx, row)
			}

			if failure.Code == "extension_degraded" {
				delay := service.lease
				if failure.Wait > 0 {
					delay = failure.Wait
				}

				return service.deferDelivery(ctx, row, delay)
			}
		}

		return service.releaseDelivery(ctx, row)
	}

	act = runnable
	approved, err := loadApprovals(ctx, service.pool, act)
	if err != nil {
		return service.releaseDelivery(ctx, row)
	}

	permitted, err := service.eventPermitted(ctx, act, approved, row)
	if err != nil {
		return service.releaseDelivery(ctx, row)
	}

	if !permitted {
		return service.finishDelivery(ctx, row, "failed", "permission_denied", row.attempts)
	}

	var eventAt time.Time
	err = service.pool.QueryRow(ctx, `
		SELECT at FROM events WHERE workspace_id = $1 AND transaction = $2::text::xid8 AND id = $3`,
		row.workspace, row.transaction, row.eventID).Scan(&eventAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return service.finishDelivery(ctx, row, "failed", "event_expired", row.attempts)
	}

	if err != nil {
		return service.releaseDelivery(ctx, row)
	}

	data, err := json.Marshal(eventData{
		ID: fmt.Sprintf("%s-%d", row.transaction, row.eventID), Type: row.eventType, ResourceID: row.resourceID,
		ScopeID: row.scopeID, Environment: row.environment, At: eventAt,
	})
	if err != nil {
		return service.releaseDelivery(ctx, row)
	}

	_, invokeErr := service.invoke(ctx, act, invokeRequest{
		kind: abi.TypeEvent, invocationID: uuid.New(), payload: abi.Event{Type: row.eventType, Data: data},
	})
	if ctx.Err() != nil {
		return service.releaseDelivery(ctx, row)
	}

	if invokeErr != nil {
		if host.KindOf(invokeErr) == host.KindGuest {
			service.recordFailure(ctx, act, "guest_error", "event handler returned an error")
		}

		code := failureCode(invokeErr)
		attempts := row.attempts + 1

		if attempts >= maxDeliveryAttempts {
			return service.finishDelivery(ctx, row, "failed", code, attempts)
		}

		return service.retryDelivery(ctx, row, attempts, code)
	}

	service.recordSuccess(ctx, act)

	return service.finishDelivery(ctx, row, "delivered", "", row.attempts+1)
}

func failureCode(err error) string {
	var typed *host.Error
	if errors.As(err, &typed) && typed.Code != "" {
		return truncateUTF8(typed.Code, 120)
	}

	kind := string(host.KindOf(err))
	if kind == "" {
		kind = "failed"
	}

	return kind
}

func (service *Service) releaseDelivery(ctx context.Context, row deliveryRow) error {
	_, err := service.pool.Exec(ctx, `
		UPDATE extension_event_deliveries SET lease_id = NULL, leased_until = NULL
		WHERE id = $1 AND lease_id = $2`, row.id, row.lease)

	return err
}

func (service *Service) deferDelivery(ctx context.Context, row deliveryRow, delay time.Duration) error {
	_, err := service.pool.Exec(ctx, `
		UPDATE extension_event_deliveries SET lease_id = NULL, leased_until = NULL,
			next_at = now() + make_interval(secs => $3)
		WHERE id = $1 AND lease_id = $2`, row.id, row.lease, delay.Seconds())

	return err
}

func (service *Service) retryDelivery(ctx context.Context, row deliveryRow, attempts int, code string) error {
	delay := retryDelay(attempts)
	_, err := service.pool.Exec(ctx, `
		UPDATE extension_event_deliveries SET lease_id = NULL, leased_until = NULL, attempts = $3,
			last_error = $4, next_at = now() + make_interval(secs => $5)
		WHERE id = $1 AND lease_id = $2`, row.id, row.lease, attempts, code, delay.Seconds())

	return err
}

func (service *Service) finishDelivery(ctx context.Context, row deliveryRow, state, code string, attempts int) error {
	_, err := service.pool.Exec(ctx, `
		UPDATE extension_event_deliveries SET state = $3, lease_id = NULL, leased_until = NULL, attempts = $4,
			last_error = nullif($5, '')
		WHERE id = $1 AND lease_id = $2`, row.id, row.lease, state, attempts, code)

	return err
}

func retryDelay(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}

	if attempts > 10 {
		attempts = 10
	}

	delay := time.Second << attempts
	if delay > time.Hour {
		delay = time.Hour
	}

	return delay
}

func isMissing(err error) bool {
	var failure *fault.Error

	return errors.As(err, &failure) && failure.Code == "not_found"
}
