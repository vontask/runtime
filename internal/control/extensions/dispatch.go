package extensions

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/extension"
)

// RunningActivation holds what dispatch needs to call one activation: its running version, manifest, approved
// requests, effective non-secret settings, and decrypted secrets. Secrets must never be logged or returned to a
// client.
type RunningActivation struct {
	ActivationID uuid.UUID
	WorkspaceID  uuid.UUID
	ScopeID      uuid.UUID
	PackageID    string
	Version      string
	VersionID    uuid.UUID
	Digest       string
	State        string
	Revision     int64
	Manifest     *extension.Manifest

	ApprovedPermissions   []string
	ApprovedOutboundHosts []string
	ApprovedEvents        []string
	ApprovedSchedules     []extension.Schedule
	ApprovedStorageBytes  int64

	Settings map[string]any
	Secrets  map[string]string

	FailureCount   int
	CircuitUntil   *time.Time
	DegradedReason *string
}

func effectiveSettings(
	ctx context.Context, source database.Source, record activationRecord, manifest *extension.Manifest,
) (map[string]any, error) {
	stored, err := loadNonSecretSettings(ctx, source, record.WorkspaceID, record.ID)

	if err != nil {
		return nil, err
	}

	values := map[string]any{}

	for key, setting := range manifest.Settings {
		if setting.Secret {
			continue
		}

		if setting.Default != nil {
			values[key] = normalizeStoredValue(setting, setting.Default)
		}
	}

	for key, value := range stored {
		setting, found := manifest.Settings[key]

		if found && !setting.Secret {
			values[key] = normalizeStoredValue(setting, value)
		}
	}

	return values, nil
}

// RunningActivation returns the activation with its running version, approved requests, settings, and secrets.
func (handler *Handler) RunningActivation(
	ctx context.Context, workspace uuid.UUID, activationID uuid.UUID,
) (RunningActivation, error) {
	var result RunningActivation

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		record, err := lockActivation(ctx, tx, workspace, activationID)

		if err != nil {
			return err
		}

		record, err = settleExpiredCircuit(ctx, tx, record)

		if err != nil {
			return err
		}

		version, err := loadVersionRecord(ctx, tx, record.VersionID)

		if err != nil {
			return err
		}

		approvals, err := loadApprovals(ctx, tx, workspace, activationID)

		if err != nil {
			return err
		}

		running := RunningActivation{
			ActivationID: record.ID, WorkspaceID: record.WorkspaceID, ScopeID: record.ScopeID,
			PackageID: record.PackageID, Version: version.Version, VersionID: version.ID, Digest: version.Digest,
			State: record.State, Revision: record.Revision, Manifest: &version.Manifest,
			ApprovedPermissions: []string{}, ApprovedOutboundHosts: []string{}, ApprovedEvents: []string{},
			ApprovedSchedules: []extension.Schedule{}, FailureCount: record.FailureCount,
			CircuitUntil: record.CircuitUntil, DegradedReason: record.DegradedReason,
		}

		for _, approval := range approvals {
			if approval.State != "approved" {
				continue
			}

			switch approval.Kind {
			case "permission":
				running.ApprovedPermissions = append(running.ApprovedPermissions, approval.Value)
			case "outbound_host":
				running.ApprovedOutboundHosts = append(running.ApprovedOutboundHosts, approval.Value)
			case "event":
				running.ApprovedEvents = append(running.ApprovedEvents, approval.Value)
			case "schedule":
				schedule, err := parseScheduleApproval(approval.Value)

				if err != nil {
					return err
				}

				running.ApprovedSchedules = append(running.ApprovedSchedules, schedule)
			case "storage":
				bytes, err := strconv.ParseInt(approval.Value, 10, 64)

				if err == nil {
					running.ApprovedStorageBytes = bytes
				}
			}
		}

		settings, err := effectiveSettings(ctx, tx, record, &version.Manifest)

		if err != nil {
			return err
		}

		secretsMap, err := handler.loadSecrets(ctx, tx, record)

		if err != nil {
			return err
		}

		running.Settings = settings
		running.Secrets = secretsMap
		result = running

		return nil
	})

	if err != nil {
		return RunningActivation{}, err
	}

	return result, nil
}

func boundedReason(code, message string) string {
	code = truncateUTF8(strings.TrimSpace(code), 100)
	message = truncateUTF8(strings.TrimSpace(message), 500)

	if message == "" {
		return code
	}

	if code == "" {
		return message
	}

	return code + ": " + message
}

func circuitDelay(failureCount int) time.Duration {
	exponent := failureCount - 5

	if exponent < 0 {
		exponent = 0
	}

	if exponent > 6 {
		exponent = 6
	}

	minutes := 1 << exponent

	if minutes > 60 {
		minutes = 60
	}

	return time.Duration(minutes) * time.Minute
}

// RecordActivationFailure counts one failed call. The fifth failure within a minute, and each further failure during
// an open circuit, degrades the activation and opens the circuit for an exponentially longer cool-down.
func (handler *Handler) RecordActivationFailure(
	ctx context.Context, workspace uuid.UUID, activationID uuid.UUID, code string, message string,
) (bool, error) {
	opened := false

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		record, err := lockActivation(ctx, tx, workspace, activationID)

		if err != nil {
			return err
		}

		if record.State != "active" && record.State != "update_pending" && record.State != "degraded" {
			return fault.Conflict("invalid_state", "The activation is not running.")
		}

		now := time.Now()
		count := record.FailureCount + 1
		window := now

		if record.FailureWindowAt != nil && now.Sub(*record.FailureWindowAt) <= time.Minute {
			window = *record.FailureWindowAt
		} else {
			count = 1
		}

		state := record.State
		var circuitUntil *time.Time
		var reason *string

		if count >= 5 {
			until := now.Add(circuitDelay(count))
			text := boundedReason(code, message)
			circuitUntil = &until
			reason = &text
			state = "degraded"
			opened = true
		}

		const update = `UPDATE extension_activations
			SET state = $2, failure_count = $3, failure_window_at = $4, circuit_until = $5,
				degraded_reason = $6, revision = revision + 1, updated_at = now()
			WHERE id = $1`

		if _, err := tx.Exec(
			ctx, update, activationID, state, count, window, circuitUntil, reason,
		); err != nil {
			return fmt.Errorf("record activation failure: %w", err)
		}

		return nil
	})

	if err != nil {
		return false, err
	}

	return opened, nil
}

// OpenActivationCircuit immediately degrades an activation and refuses calls for its cool-down.
func (handler *Handler) OpenActivationCircuit(
	ctx context.Context, workspace uuid.UUID, activationID uuid.UUID, code string, message string,
) error {
	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		record, err := lockActivation(ctx, tx, workspace, activationID)

		if err != nil {
			return err
		}

		if record.State != "active" && record.State != "update_pending" && record.State != "degraded" {
			return fault.Conflict("invalid_state", "Only a running activation can enter the circuit breaker.")
		}

		now := time.Now()
		until := now.Add(time.Minute)
		count := record.FailureCount

		if count < 5 {
			count = 5
		}

		text := boundedReason(code, message)

		const update = `UPDATE extension_activations
			SET state = 'degraded', failure_count = $2, failure_window_at = $3, circuit_until = $4,
				degraded_reason = $5, revision = revision + 1, updated_at = now()
			WHERE id = $1`

		if _, err := tx.Exec(ctx, update, activationID, count, now, until, text); err != nil {
			return fmt.Errorf("open activation circuit: %w", err)
		}

		return nil
	})
}

// CloseActivationCircuit clears a degraded activation and its failure counters so it can run again.
func (handler *Handler) CloseActivationCircuit(ctx context.Context, workspace uuid.UUID, activationID uuid.UUID) error {
	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		record, err := lockActivation(ctx, tx, workspace, activationID)

		if err != nil {
			return err
		}

		if record.State != "active" && record.State != "update_pending" && record.State != "degraded" {
			return fault.Conflict("invalid_state", "Only a running activation can close its circuit.")
		}

		state := record.State

		if state == "degraded" {
			state = "active"
		}

		const update = `UPDATE extension_activations
			SET state = $2, failure_count = 0, failure_window_at = NULL, circuit_until = NULL,
				degraded_reason = NULL, revision = revision + 1, updated_at = now()
			WHERE id = $1`

		if _, err := tx.Exec(ctx, update, activationID, state); err != nil {
			return fmt.Errorf("close activation circuit: %w", err)
		}

		return nil
	})
}

// RecordActivationSuccess resets the failure count after a successful call.
func (handler *Handler) RecordActivationSuccess(ctx context.Context, workspace uuid.UUID, activationID uuid.UUID) error {
	const update = `UPDATE extension_activations
		SET failure_count = 0, failure_window_at = NULL, revision = revision + 1, updated_at = now()
		WHERE workspace_id = $1 AND id = $2 AND (failure_count > 0 OR failure_window_at IS NOT NULL)`

	if _, err := handler.pool.Exec(ctx, update, workspace, activationID); err != nil {
		return fmt.Errorf("record activation success: %w", err)
	}

	return nil
}
