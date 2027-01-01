package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/extension"
)

type activation struct {
	ID        uuid.UUID
	Workspace uuid.UUID
	Scope     uuid.UUID
	VersionID uuid.UUID

	PackageID string
	Version   string
	Digest    string
	State     string

	Manifest extension.Manifest

	Settings       json.RawMessage
	FailureCount   int
	CircuitUntil   *time.Time
	DegradedReason *string
	UpdatedAt      time.Time
}

const activationColumns = `a.id, a.workspace_id, a.scope_id, a.package_id, a.version_id, a.state,
	a.settings::text, a.failure_count, a.circuit_until, a.degraded_reason, a.updated_at,
	v.version, v.digest, v.manifest::text`

func scanActivation(row pgx.Row) (activation, error) {
	var (
		act      activation
		settings string
		manifest string
	)

	err := row.Scan(
		&act.ID, &act.Workspace, &act.Scope, &act.PackageID, &act.VersionID, &act.State,
		&settings, &act.FailureCount, &act.CircuitUntil, &act.DegradedReason, &act.UpdatedAt,
		&act.Version, &act.Digest, &manifest,
	)
	if err != nil {
		return activation{}, err
	}

	act.Settings = json.RawMessage(settings)
	if err := json.Unmarshal([]byte(manifest), &act.Manifest); err != nil {
		return activation{}, fmt.Errorf("read stored plugin manifest: %w", err)
	}

	return act, nil
}

func loadActivation(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
) (activation, error) {
	const query = `SELECT ` + activationColumns + `
		FROM extension_activations a
		JOIN extension_package_versions v ON v.id = a.version_id
		WHERE a.workspace_id = $1 AND a.id = $2`

	act, err := scanActivation(source.QueryRow(ctx, query, workspace, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return activation{}, fault.Missing("activation")
	}

	if err != nil {
		return activation{}, fmt.Errorf("read activation: %w", err)
	}

	return act, nil
}

func loadActivationByID(ctx context.Context, source database.Source, id uuid.UUID) (activation, error) {
	const query = `SELECT ` + activationColumns + `
		FROM extension_activations a
		JOIN extension_package_versions v ON v.id = a.version_id
		WHERE a.id = $1`

	act, err := scanActivation(source.QueryRow(ctx, query, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return activation{}, fault.Missing("activation")
	}

	if err != nil {
		return activation{}, fmt.Errorf("read activation: %w", err)
	}

	return act, nil
}

type approvals struct {
	Permissions map[string]bool
	Hosts       map[string]bool
	Events      []string
	Storage     int64
	HasStorage  bool
	Schedules   []extension.Schedule
}

func loadApprovals(ctx context.Context, source database.Source, act activation) (approvals, error) {
	const query = `SELECT kind, value FROM extension_approvals
		WHERE workspace_id = $1 AND activation_id = $2 AND state = 'approved'`

	rows, err := source.Query(ctx, query, act.Workspace, act.ID)
	if err != nil {
		return approvals{}, fmt.Errorf("read extension approvals: %w", err)
	}

	defer rows.Close()

	result := approvals{
		Permissions: make(map[string]bool),
		Hosts:       make(map[string]bool),
	}

	for rows.Next() {
		var kind, value string
		if err := rows.Scan(&kind, &value); err != nil {
			return approvals{}, fmt.Errorf("read extension approvals: %w", err)
		}

		switch kind {
		case "permission":
			result.Permissions[value] = true
		case "outbound_host":
			result.Hosts[strings.ToLower(value)] = true
		case "event":
			result.Events = append(result.Events, value)
		case "storage":
			var limit int64
			if _, err := fmt.Sscanf(value, "%d", &limit); err == nil && limit > 0 {
				if limit > extension.MaxStorageBytes {
					limit = extension.MaxStorageBytes
				}

				result.Storage = limit
				result.HasStorage = true
			}
		case "schedule":
			var item extension.Schedule
			if err := json.Unmarshal([]byte(value), &item); err == nil && item.Name != "" {
				result.Schedules = append(result.Schedules, item)
			}
		}
	}

	if err := rows.Err(); err != nil {
		return approvals{}, fmt.Errorf("read extension approvals: %w", err)
	}

	return result, nil
}

func (service *Service) nonSecretSettings(ctx context.Context, act activation) map[string]string {
	settings := make(map[string]string)

	for name, definition := range act.Manifest.Settings {
		if definition.Secret || definition.Default == nil {
			continue
		}

		if encoded, err := json.Marshal(definition.Default); err == nil {
			settings[name] = scalarText(encoded)
		}
	}

	if len(act.Settings) > 0 {
		var stored map[string]any
		if err := json.Unmarshal(act.Settings, &stored); err == nil {
			for name, value := range stored {
				if encoded, err := json.Marshal(value); err == nil {
					settings[name] = scalarText(encoded)
				}
			}
		}
	}

	rows, err := service.pool.Query(ctx, `
		SELECT key, value::text FROM extension_activation_settings
		WHERE workspace_id = $1 AND activation_id = $2 AND NOT secret`, act.Workspace, act.ID)
	if err != nil {
		return settings
	}

	defer rows.Close()

	for rows.Next() {
		var name, value string
		if err := rows.Scan(&name, &value); err == nil {
			if definition, found := act.Manifest.Settings[name]; !found || !definition.Secret {
				settings[name] = scalarText([]byte(value))
			}
		}
	}

	return settings
}

func scalarText(encoded []byte) string {
	trimmed := strings.TrimSpace(string(encoded))
	if strings.HasPrefix(trimmed, `"`) {
		var value string
		if err := json.Unmarshal([]byte(trimmed), &value); err == nil {
			return value
		}
	}

	return trimmed
}

func manifestAPICompatible(manifest *extension.Manifest) bool {
	return manifest.API == extension.APIVersion
}

func incompatibleAPIReason(manifest *extension.Manifest) string {
	return "api_incompatible: the plugin requires extension API " + manifest.API +
		", but this server supports " + extension.APIVersion
}

func incompatibleAPIFailure(manifest *extension.Manifest) error {
	failure := fault.New(
		http.StatusServiceUnavailable, "extension_degraded",
		"The plugin requires an extension API that this server does not support.",
	)
	failure.Details = map[string]any{"reason": incompatibleAPIReason(manifest)}

	return failure
}

func (service *Service) reconcileAPICompatibility(ctx context.Context) {
	lifted, err := service.pool.Exec(ctx, `
		UPDATE extension_activations a
		SET state = CASE WHEN a.pending_version_id IS NOT NULL THEN 'update_pending' ELSE 'active' END,
			failure_count = 0, failure_window_at = NULL, circuit_until = NULL, degraded_reason = NULL,
			revision = revision + 1, updated_at = now()
		FROM extension_package_versions v
		WHERE a.version_id = v.id AND a.state = 'degraded'
			AND a.degraded_reason LIKE 'api_incompatible%'
			AND coalesce(v.manifest->>'api', '') = $1`, extension.APIVersion)

	if err != nil && ctx.Err() == nil {
		service.logger.WarnContext(ctx, "Incompatible extension degradations could not be lifted.", "error", err)
	} else if lifted.RowsAffected() > 0 {
		service.logger.InfoContext(ctx, "Lifted extension activations degraded by an incompatible API version.",
			"count", lifted.RowsAffected())
	}

	degraded, err := service.pool.Exec(ctx, `
		UPDATE extension_activations a
		SET state = 'degraded', circuit_until = NULL,
			degraded_reason = 'api_incompatible: the plugin requires extension API ' || (v.manifest->>'api') ||
				', but this server supports ' || $1,
			revision = revision + 1, updated_at = now()
		FROM extension_package_versions v
		WHERE a.version_id = v.id AND a.state IN ('active', 'update_pending')
			AND coalesce(v.manifest->>'api', '') <> $1`, extension.APIVersion)

	if err != nil && ctx.Err() == nil {
		service.logger.WarnContext(ctx, "Incompatible extension activations could not be degraded.", "error", err)
	} else if degraded.RowsAffected() > 0 {
		service.logger.InfoContext(ctx, "Degraded extension activations for an incompatible API version.",
			"count", degraded.RowsAffected())
	}
}

func degradedError(act activation) error {
	retry := time.Second
	reason := "The plugin backend is unavailable."

	if act.DegradedReason != nil && strings.HasPrefix(*act.DegradedReason, "api_incompatible") {
		reason = "The plugin requires an extension API that this server does not support."
	} else if act.CircuitUntil != nil {
		wait := time.Until(*act.CircuitUntil)
		if wait > time.Second {
			retry = wait
		}

		reason = "The plugin backend is degraded. Try again later or retry it from the extension settings."
	}

	failure := fault.New(http.StatusServiceUnavailable, "extension_degraded", reason)
	failure.Wait = retry

	if act.CircuitUntil != nil {
		failure.Details = map[string]any{"retryUntil": act.CircuitUntil.UTC()}
	}

	return failure
}

func (service *Service) ensureRunnable(
	ctx context.Context,
	source database.Source,
	act activation,
) (activation, error) {
	runnable, err := service.ensureRunnableState(ctx, source, act)
	if err != nil {
		return runnable, err
	}

	if err := service.checkDependencies(ctx, source, runnable); err != nil {
		return runnable, err
	}

	return runnable, nil
}

func (service *Service) checkDependencies(ctx context.Context, source database.Source, act activation) error {
	for dependency, dependencyRange := range act.Manifest.Dependencies {
		const query = `SELECT v.version, a.state
			FROM extension_activations a
			JOIN scopes s ON s.workspace_id = a.workspace_id AND s.id = $3
			JOIN extension_package_versions v ON v.id = a.version_id
			WHERE a.workspace_id = $1 AND a.package_id = $2 AND a.scope_id = ANY (s.lineage)
			ORDER BY array_position(s.lineage, a.scope_id) DESC LIMIT 1`

		var versionText string
		var state string

		err := source.QueryRow(ctx, query, act.Workspace, dependency, act.Scope).Scan(&versionText, &state)
		if errors.Is(err, pgx.ErrNoRows) {
			return fault.Conflict(
				"dependency_unsatisfied",
				"Plugin "+act.Manifest.ID+" needs "+dependency+" "+dependencyRange+" active here, but it is not.",
			).Detailed(map[string]any{"dependency": dependency, "range": dependencyRange})
		}

		if err != nil {
			return fmt.Errorf("read dependency activation: %w", err)
		}

		if state != "active" && state != "update_pending" && state != "degraded" {
			return fault.Conflict(
				"dependency_unsatisfied",
				"Plugin "+act.Manifest.ID+" needs "+dependency+" "+dependencyRange+" active here, but it is not.",
			).Detailed(map[string]any{"dependency": dependency, "range": dependencyRange})
		}

		parsedRange, rangeErr := extension.ParseRange(dependencyRange)
		parsedVersion, versionErr := extension.ParseVersion(versionText)

		if rangeErr != nil || versionErr != nil || !parsedRange.Matches(parsedVersion) {
			return fault.Conflict(
				"dependency_unsatisfied",
				"Plugin "+act.Manifest.ID+" needs "+dependency+" "+dependencyRange+", but "+versionText+
					" is active here.",
			).Detailed(map[string]any{"dependency": dependency, "range": dependencyRange})
		}
	}

	return nil
}

func (service *Service) ensureRunnableState(
	ctx context.Context,
	source database.Source,
	act activation,
) (activation, error) {
	if !manifestAPICompatible(&act.Manifest) {
		return act, incompatibleAPIFailure(&act.Manifest)
	}

	switch act.State {
	case "active", "update_pending":
		return act, nil
	case "degraded":
		if act.CircuitUntil != nil && time.Now().UTC().Before(*act.CircuitUntil) {
			return act, degradedError(act)
		}

		tag, err := source.Exec(ctx, `
			UPDATE extension_activations
			SET state = 'active', failure_count = 0, failure_window_at = NULL, circuit_until = NULL,
				degraded_reason = NULL, revision = revision + 1, updated_at = now()
			WHERE id = $1 AND state = 'degraded' AND (circuit_until IS NULL OR circuit_until <= now())`, act.ID)
		if err != nil {
			return act, fmt.Errorf("close degraded circuit: %w", err)
		}

		if tag.RowsAffected() > 0 {
			reloaded, err := loadActivationByID(ctx, source, act.ID)
			if err != nil {
				return act, err
			}

			return reloaded, nil
		}

		reloaded, err := loadActivationByID(ctx, source, act.ID)
		if err != nil {
			return act, err
		}

		if reloaded.State == "active" || reloaded.State == "update_pending" {
			return reloaded, nil
		}

		return reloaded, degradedError(reloaded)
	default:
		return act, fault.New(
			http.StatusConflict, "extension_inactive", "The plugin activation is not active in this workspace.",
		)
	}
}

func failureMessage(kind string) string {
	switch kind {
	case "deadline_exceeded":
		return "invocation exceeded its deadline"
	case "memory_exhausted":
		return "guest ran out of memory"
	case "trap":
		return "guest trapped"
	case "guest_exit":
		return "guest exited unexpectedly"
	case "invalid_module", "unsupported_import", "missing_export", "malformed":
		return "backend module is not valid"
	case "limit_exceeded":
		return "invocation exceeded a limit"
	default:
		return "backend invocation failed"
	}
}

func (service *Service) recordFailure(ctx context.Context, act activation, kind, message string) {
	reason := strings.TrimSpace(kind + ": " + message)
	if len(reason) > 300 {
		reason = reason[:300]
	}

	var failures int
	err := service.pool.QueryRow(ctx, `
		UPDATE extension_activations
		SET failure_count = CASE
				WHEN failure_window_at IS NOT NULL AND failure_window_at >= now() - interval '1 minute'
				THEN failure_count + 1 ELSE 1 END,
			failure_window_at = CASE
				WHEN failure_window_at IS NOT NULL AND failure_window_at >= now() - interval '1 minute'
				THEN failure_window_at ELSE now() END,
			revision = revision + 1,
			updated_at = now()
		WHERE id = $1 AND state IN ('active', 'update_pending')
		RETURNING failure_count`, act.ID).Scan(&failures)

	if err != nil {
		return
	}

	if failures < 5 {
		return
	}

	exponent := failures - 5
	if exponent > 6 {
		exponent = 6
	}

	cooldown := time.Minute
	for range exponent {
		cooldown *= 2
		if cooldown > time.Hour {
			cooldown = time.Hour
		}
	}

	_, err = service.pool.Exec(ctx, `
		UPDATE extension_activations
		SET state = 'degraded', circuit_until = now() + make_interval(secs => $2), degraded_reason = $3,
			revision = revision + 1, updated_at = now()
		WHERE id = $1 AND state IN ('active', 'update_pending')`,
		act.ID, cooldown.Seconds(), reason)
	if err != nil {
		service.logger.WarnContext(ctx, "Extension circuit could not open.", "activation", act.ID, "error", err)
	}
}

func (service *Service) recordSuccess(ctx context.Context, act activation) {
	_, _ = service.pool.Exec(ctx, `
		UPDATE extension_activations
		SET failure_count = 0, failure_window_at = NULL, revision = revision + 1, updated_at = now()
		WHERE id = $1 AND (failure_count > 0 OR failure_window_at IS NOT NULL)`, act.ID)
}

func (service *Service) writeLog(
	ctx context.Context,
	act activation,
	invocationID uuid.UUID,
	level string,
	message string,
) error {
	switch level {
	case "debug", "info", "warn", "error":
	default:
		level = "info"
	}

	if len(message) > 8192 {
		message = truncateUTF8(message, 8192)
	}

	_, err := service.pool.Exec(ctx, `
		INSERT INTO extension_logs (workspace_id, activation_id, invocation_id, level, message)
		VALUES ($1, $2, $3, $4, $5)`, act.Workspace, act.ID, invocationID, level, message)

	return err
}

func truncateUTF8(value string, limit int) string {
	if len(value) <= limit {
		return value
	}

	cut := limit
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}

	return value[:cut]
}
