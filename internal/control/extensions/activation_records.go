package extensions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/extension"
	"github.com/vontask/runtime/internal/update"
)

type activationRecord struct {
	ID                uuid.UUID
	WorkspaceID       uuid.UUID
	ScopeID           uuid.UUID
	PackageID         string
	VersionID         uuid.UUID
	PreviousVersionID *uuid.UUID
	PendingVersionID  *uuid.UUID
	State             string
	Settings          []byte
	Revision          int64
	FailureCount      int
	FailureWindowAt   *time.Time
	CircuitUntil      *time.Time
	DegradedReason    *string
	CreatedByKind     string
	CreatedByID       *uuid.UUID
	CreatedByName     string
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

type versionRecord struct {
	ID       uuid.UUID
	Package  string
	Version  string
	Digest   string
	State    string
	Manifest extension.Manifest
}

type approvalRecord struct {
	ID                 uuid.UUID
	WorkspaceID        uuid.UUID
	ActivationID       uuid.UUID
	Kind               string
	Value              string
	State              string
	RequestedVersionID uuid.UUID
	RequestedAt        time.Time
	DecidedByKind      *string
	DecidedByID        *uuid.UUID
	DecidedByName      *string
	DecidedAt          *time.Time
	Reason             *string
}

type approvalRequest struct {
	Kind  string
	Value string
}

const activationColumns = `id, workspace_id, scope_id, package_id, version_id, previous_version_id,
	pending_version_id, state, settings, revision, failure_count, failure_window_at, circuit_until, degraded_reason,
	created_by_kind, created_by_id, created_by_name, created_at, updated_at`

const activationAliasedColumns = `a.id, a.workspace_id, a.scope_id, a.package_id, a.version_id,
	a.previous_version_id, a.pending_version_id, a.state, a.settings, a.revision, a.failure_count,
	a.failure_window_at, a.circuit_until, a.degraded_reason, a.created_by_kind, a.created_by_id, a.created_by_name,
	a.created_at, a.updated_at`

func scanActivation(row pgx.Row) (activationRecord, error) {
	var record activationRecord

	err := row.Scan(
		&record.ID, &record.WorkspaceID, &record.ScopeID, &record.PackageID, &record.VersionID,
		&record.PreviousVersionID, &record.PendingVersionID, &record.State, &record.Settings, &record.Revision,
		&record.FailureCount, &record.FailureWindowAt, &record.CircuitUntil, &record.DegradedReason,
		&record.CreatedByKind, &record.CreatedByID, &record.CreatedByName, &record.CreatedAt, &record.UpdatedAt,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return activationRecord{}, fault.Missing("activation")
	}

	if err != nil {
		return activationRecord{}, fmt.Errorf("read activation: %w", err)
	}

	return record, nil
}

func loadActivation(
	ctx context.Context, source database.Source, workspace uuid.UUID, activationID uuid.UUID,
) (activationRecord, error) {
	const query = `SELECT ` + activationColumns + ` FROM extension_activations
		WHERE workspace_id = $1 AND id = $2`

	return scanActivation(source.QueryRow(ctx, query, workspace, activationID))
}

func lockActivation(
	ctx context.Context, tx pgx.Tx, workspace uuid.UUID, activationID uuid.UUID,
) (activationRecord, error) {
	const query = `SELECT ` + activationColumns + ` FROM extension_activations
		WHERE workspace_id = $1 AND id = $2 FOR UPDATE`

	return scanActivation(tx.QueryRow(ctx, query, workspace, activationID))
}

func loadVersionRecord(
	ctx context.Context, source database.Source, versionID uuid.UUID,
) (versionRecord, error) {
	const query = `SELECT id, package_id, version, digest, state, manifest
		FROM extension_package_versions WHERE id = $1`

	var record versionRecord
	var manifestData []byte

	err := source.QueryRow(ctx, query, versionID).Scan(
		&record.ID, &record.Package, &record.Version, &record.Digest, &record.State, &manifestData,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return versionRecord{}, fault.Missing("package version")
	}

	if err != nil {
		return versionRecord{}, fmt.Errorf("read package version: %w", err)
	}

	if err := json.Unmarshal(manifestData, &record.Manifest); err != nil {
		return versionRecord{}, fmt.Errorf("decode package manifest: %w", err)
	}

	return record, nil
}

func runtimeCompatible(serverVersion string, manifest *extension.Manifest) bool {
	if _, err := update.ParseVersion(serverVersion); err != nil {
		return true
	}

	server, err := extension.ParseVersion(serverVersion)

	if err != nil {
		return true
	}

	versionRange, err := extension.ParseRange(manifest.Runtime)

	return err == nil && versionRange.Matches(server)
}

func (handler *Handler) compatibleVersion(manifest *extension.Manifest) bool {
	return runtimeCompatible(handler.options.Version, manifest)
}

func (handler *Handler) resolveVersion(
	ctx context.Context, source database.Source, packageID string, requested *string,
) (versionRecord, error) {
	if requested != nil {
		const query = `SELECT id, package_id, version, digest, state, manifest
			FROM extension_package_versions WHERE package_id = $1 AND version = $2`

		var record versionRecord
		var manifestData []byte

		err := source.QueryRow(ctx, query, packageID, *requested).Scan(
			&record.ID, &record.Package, &record.Version, &record.Digest, &record.State, &manifestData,
		)

		if errors.Is(err, pgx.ErrNoRows) {
			return versionRecord{}, fault.Missing("package version")
		}

		if err != nil {
			return versionRecord{}, fmt.Errorf("read package version: %w", err)
		}

		if record.State != "installed" {
			return versionRecord{}, fault.Conflict(
				"version_removed", "Version "+record.Version+" of "+packageID+" was removed.",
			)
		}

		if err := json.Unmarshal(manifestData, &record.Manifest); err != nil {
			return versionRecord{}, fmt.Errorf("decode package manifest: %w", err)
		}

		if record.Manifest.Kind != extension.KindPlugin {
			return versionRecord{}, fault.Conflict(
				"not_a_plugin", packageID+" is not a plugin package.",
			)
		}

		if !handler.compatibleVersion(&record.Manifest) {
			return versionRecord{}, fault.Conflict(
				"runtime_incompatible",
				"The package requires Runtime "+record.Manifest.Runtime+", but this server is "+
					handler.options.Version+".",
			)
		}

		return record, nil
	}

	const query = `SELECT v.id, v.package_id, v.version, v.digest, v.state, v.manifest
		FROM extension_package_versions v
		JOIN extension_packages p ON p.id = v.package_id
		WHERE v.package_id = $1 AND v.state = 'installed' AND p.kind = 'plugin'`

	rows, err := source.Query(ctx, query, packageID)

	if err != nil {
		return versionRecord{}, fmt.Errorf("read installed plugin versions: %w", err)
	}

	records, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (versionRecord, error) {
		var record versionRecord
		var manifestData []byte

		err := row.Scan(
			&record.ID, &record.Package, &record.Version, &record.Digest, &record.State, &manifestData,
		)

		if err != nil {
			return versionRecord{}, err
		}

		if err := json.Unmarshal(manifestData, &record.Manifest); err != nil {
			return versionRecord{}, err
		}

		return record, nil
	})

	if err != nil {
		return versionRecord{}, fmt.Errorf("read installed plugin versions: %w", err)
	}

	candidates := make([]versionRecord, 0, len(records))

	for _, record := range records {
		if handler.compatibleVersion(&record.Manifest) {
			candidates = append(candidates, record)
		}
	}

	if len(candidates) == 0 {
		return versionRecord{}, fault.Conflict(
			"no_compatible_version", "No installed version of "+packageID+" can run on this server.",
		)
	}

	sort.Slice(candidates, func(first, second int) bool {
		left, leftErr := extension.ParseVersion(candidates[first].Version)
		right, rightErr := extension.ParseVersion(candidates[second].Version)

		if leftErr != nil || rightErr != nil {
			return candidates[first].Version > candidates[second].Version
		}

		return left.Compare(right) > 0
	})

	return candidates[0], nil
}

func requestedApprovals(manifest *extension.Manifest) []approvalRequest {
	requests := make([]approvalRequest, 0)

	if manifest.Kind != extension.KindPlugin {
		return requests
	}

	if manifest.Requests != nil {
		for _, permission := range manifest.Requests.Permissions {
			requests = append(requests, approvalRequest{Kind: "permission", Value: permission})
		}

		for _, host := range manifest.Requests.OutboundHosts {
			requests = append(requests, approvalRequest{Kind: "outbound_host", Value: host})
		}

		for _, event := range manifest.Requests.Events {
			requests = append(requests, approvalRequest{Kind: "event", Value: event})
		}

		for _, item := range manifest.Requests.Schedules {
			encoded, _ := json.Marshal(generated.ExtensionScheduleRequest{
				Name: item.Name, Cron: item.Cron, TimeZone: item.TimeZone,
			})
			requests = append(requests, approvalRequest{Kind: "schedule", Value: string(encoded)})
		}
	}

	storageBytes := extension.DefaultStorageBytes

	if manifest.Requests != nil && manifest.Requests.Storage != nil {
		storageBytes = manifest.Requests.Storage.EffectiveBytes()
	}

	requests = append(requests, approvalRequest{Kind: "storage", Value: strconv.FormatInt(storageBytes, 10)})

	return requests
}

func approvalKey(kind, value string) string {
	return kind + "\x00" + value
}

func loadApprovals(
	ctx context.Context, source database.Source, workspace uuid.UUID, activationID uuid.UUID,
) ([]approvalRecord, error) {
	const query = `SELECT a.id, a.workspace_id, a.activation_id, a.kind, a.value, a.state,
		a.requested_version_id, a.requested_at, a.decided_by_kind, a.decided_by_id, a.decided_by_name,
		a.decided_at, a.reason
		FROM extension_approvals a
		WHERE a.workspace_id = $1 AND a.activation_id = $2
		ORDER BY a.kind, a.value`

	rows, err := source.Query(ctx, query, workspace, activationID)

	if err != nil {
		return nil, fmt.Errorf("read approvals: %w", err)
	}

	records, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (approvalRecord, error) {
		var record approvalRecord

		err := row.Scan(
			&record.ID, &record.WorkspaceID, &record.ActivationID, &record.Kind, &record.Value, &record.State,
			&record.RequestedVersionID, &record.RequestedAt, &record.DecidedByKind, &record.DecidedByID,
			&record.DecidedByName, &record.DecidedAt, &record.Reason,
		)

		return record, err
	})

	if err != nil {
		return nil, fmt.Errorf("read approvals: %w", err)
	}

	return records, nil
}

func describeApproval(
	ctx context.Context, source database.Source, record approvalRecord,
) (generated.ExtensionApproval, error) {
	version, err := loadVersionRecord(ctx, source, record.RequestedVersionID)

	if err != nil {
		return generated.ExtensionApproval{}, err
	}

	result := generated.ExtensionApproval{
		ID: record.ID, ActivationID: record.ActivationID, Kind: generated.ExtensionApprovalKind(record.Kind),
		Value: record.Value, State: generated.ExtensionApprovalState(record.State),
		RequestedVersion: version.Version, RequestedVersionID: record.RequestedVersionID,
		RequestedAt: record.RequestedAt, DecidedAt: record.DecidedAt, Reason: record.Reason,
	}

	if record.DecidedByKind != nil && record.DecidedByName != nil {
		result.DecidedBy = &generated.Actor{
			Kind: generated.ActorKind(*record.DecidedByKind), ID: record.DecidedByID, Name: *record.DecidedByName,
		}
	}

	return result, nil
}

func (handler *Handler) extensionsEnabledAt(ctx context.Context, source database.Source) (bool, error) {
	state, err := loadState(ctx, source, "")

	if err != nil {
		return false, err
	}

	return state.Enabled && !handler.options.Disabled, nil
}

func (handler *Handler) describeActivation(
	ctx context.Context, source database.Source, record activationRecord,
) (generated.ExtensionActivation, error) {
	version, err := loadVersionRecord(ctx, source, record.VersionID)

	if err != nil {
		return generated.ExtensionActivation{}, err
	}

	nonSecret := map[string]any{}

	if len(record.Settings) > 0 {
		if err := json.Unmarshal(record.Settings, &nonSecret); err != nil {
			return generated.ExtensionActivation{}, fmt.Errorf("decode activation settings: %w", err)
		}
	}

	if nonSecret == nil {
		nonSecret = map[string]any{}
	}

	var pending int

	const countPending = `SELECT count(*) FROM extension_approvals
		WHERE workspace_id = $1 AND activation_id = $2 AND state = 'pending'`

	if err := source.QueryRow(ctx, countPending, record.WorkspaceID, record.ID).Scan(&pending); err != nil {
		return generated.ExtensionActivation{}, fmt.Errorf("count pending approvals: %w", err)
	}

	const permissionQuery = `SELECT value FROM extension_approvals
		WHERE workspace_id = $1 AND activation_id = $2 AND kind = 'permission' AND state = 'approved'
			AND requested_version_id = $3 ORDER BY value`

	permissionRows, err := source.Query(ctx, permissionQuery, record.WorkspaceID, record.ID, record.VersionID)

	if err != nil {
		return generated.ExtensionActivation{}, fmt.Errorf("read approved permissions: %w", err)
	}

	approvedPermissions, err := pgx.CollectRows(permissionRows, pgx.RowTo[string])

	if err != nil {
		return generated.ExtensionActivation{}, fmt.Errorf("read approved permissions: %w", err)
	}

	if approvedPermissions == nil {
		approvedPermissions = []string{}
	}

	manifest := managedManifest(&version.Manifest)
	result := generated.ExtensionActivation{
		ID: record.ID, ScopeID: record.ScopeID, PackageID: record.PackageID, Version: version.Version,
		VersionID: record.VersionID, Digest: version.Digest, State: generated.ExtensionActivationState(record.State),
		Settings: nonSecret, Revision: record.Revision, FailureCount: record.FailureCount,
		CircuitUntil: record.CircuitUntil, DegradedReason: record.DegradedReason, Manifest: manifest,
		ApprovedPermissions: approvedPermissions, PendingApprovals: pending, CreatedAt: record.CreatedAt,
		UpdatedAt: record.UpdatedAt,
	}

	if record.PreviousVersionID != nil {
		previous, err := loadVersionRecord(ctx, source, *record.PreviousVersionID)

		if err != nil {
			return generated.ExtensionActivation{}, err
		}

		result.PreviousVersion = &previous.Version
		result.PreviousVersionID = record.PreviousVersionID
	}

	if record.PendingVersionID != nil {
		pendingVersion, err := loadVersionRecord(ctx, source, *record.PendingVersionID)

		if err != nil {
			return generated.ExtensionActivation{}, err
		}

		result.PendingVersion = &pendingVersion.Version
		result.PendingVersionID = record.PendingVersionID
	}

	if record.CreatedByKind != "" {
		result.CreatedBy = &generated.Actor{
			Kind: generated.ActorKind(record.CreatedByKind), ID: record.CreatedByID, Name: record.CreatedByName,
		}
	}

	return result, nil
}

func requireActivationRead(
	ctx context.Context, source database.Source, workspace uuid.UUID, record activationRecord,
) error {
	return access.Require(ctx, source, access.Request{
		Workspace: workspace, Permission: access.ConfigRead, Scope: record.ScopeID,
	})
}

func requireActivationManage(
	ctx context.Context, source database.Source, workspace uuid.UUID, record activationRecord,
) error {
	return access.Require(ctx, source, access.Request{
		Workspace: workspace, Permission: access.ScopeManage, Scope: record.ScopeID,
	})
}

func (handler *Handler) checkRevision(record activationRecord, revision int64) error {
	if record.Revision != revision {
		return fault.Conflict(
			"extension_activation_changed", "The activation changed since you read it. Read it again.",
		)
	}

	return nil
}

func (handler *Handler) admitActivation(
	ctx context.Context, tx pgx.Tx, record activationRecord, action string, content map[string]any,
) error {
	if handler.options.Gate == nil {
		return nil
	}

	return handler.options.Gate.AdmitChange(ctx, tx, access.Change{
		Workspace: record.WorkspaceID, Action: action, Resource: record.ID,
		Places: []access.Place{{Scope: record.ScopeID}}, Content: content,
	})
}

func writeActivationAudit(
	ctx context.Context, tx pgx.Tx, record activationRecord, action string, details map[string]any,
) error {
	return audit.Write(ctx, tx, audit.Record{
		Workspace: record.WorkspaceID, Action: action, Kind: "extension_activation", Resource: record.ID,
		Scope: record.ScopeID, Details: details,
	})
}

func bumpActivationRevision(ctx context.Context, tx pgx.Tx, activationID uuid.UUID) error {
	const update = `UPDATE extension_activations SET revision = revision + 1, updated_at = now() WHERE id = $1`

	if _, err := tx.Exec(ctx, update, activationID); err != nil {
		return fmt.Errorf("raise activation revision: %w", err)
	}

	return nil
}

func parseScheduleApproval(value string) (extension.Schedule, error) {
	var decoded generated.ExtensionScheduleRequest

	if err := json.Unmarshal([]byte(value), &decoded); err != nil {
		return extension.Schedule{}, fmt.Errorf("decode approved schedule: %w", err)
	}

	return extension.Schedule{Name: decoded.Name, Cron: decoded.Cron, TimeZone: decoded.TimeZone}, nil
}

func (handler *Handler) effectiveActivationAt(
	ctx context.Context, source database.Source, workspace uuid.UUID, packageID string, scopeID uuid.UUID,
) (*activationRecord, error) {
	const query = `SELECT ` + activationAliasedColumns + `
		FROM extension_activations a
		JOIN scopes s ON s.workspace_id = a.workspace_id AND s.id = $3
		WHERE a.workspace_id = $1 AND a.package_id = $2 AND a.scope_id = ANY (s.lineage)
		ORDER BY array_position(s.lineage, a.scope_id) DESC LIMIT 1`

	record, err := scanActivation(source.QueryRow(ctx, query, workspace, packageID, scopeID))

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		var failure *fault.Error

		if errors.As(err, &failure) && failure.Code == "not_found" {
			return nil, nil
		}

		return nil, err
	}

	return &record, nil
}

func runningState(state string) bool {
	return state == "active" || state == "degraded" || state == "update_pending"
}

func dependencyBlocker(manifest *extension.Manifest, packageID string, version *versionRecord) string {
	dependencyRange, found := manifest.Dependencies[packageID]

	if !found {
		return ""
	}

	if version == nil {
		return dependencyRange
	}

	parsedRange, err := extension.ParseRange(dependencyRange)

	if err != nil {
		return dependencyRange
	}

	parsedVersion, err := extension.ParseVersion(version.Version)

	if err != nil || !parsedRange.Matches(parsedVersion) {
		return dependencyRange
	}

	return ""
}

func (handler *Handler) checkDependencies(
	ctx context.Context, source database.Source, workspace uuid.UUID, scopeID uuid.UUID, manifest *extension.Manifest,
) error {
	for dependency, dependencyRange := range manifest.Dependencies {
		effective, err := handler.effectiveActivationAt(ctx, source, workspace, dependency, scopeID)

		if err != nil {
			return err
		}

		if effective == nil || !runningState(effective.State) {
			return fault.Conflict(
				"dependency_unsatisfied",
				"Plugin "+manifest.ID+" needs "+dependency+" "+dependencyRange+" active here, but it is not.",
			).Detailed(map[string]any{"dependency": dependency, "range": dependencyRange})
		}

		version, err := loadVersionRecord(ctx, source, effective.VersionID)

		if err != nil {
			return err
		}

		parsedRange, rangeErr := extension.ParseRange(dependencyRange)
		parsedVersion, versionErr := extension.ParseVersion(version.Version)

		if rangeErr != nil || versionErr != nil || !parsedRange.Matches(parsedVersion) {
			return fault.Conflict(
				"dependency_unsatisfied",
				"Plugin "+manifest.ID+" needs "+dependency+" "+dependencyRange+", but "+version.Version+
					" is active here.",
			).Detailed(map[string]any{"dependency": dependency, "range": dependencyRange})
		}
	}

	return nil
}

func (handler *Handler) dependantBlockers(
	ctx context.Context, source database.Source, workspace uuid.UUID, record activationRecord,
	candidate *versionRecord,
) ([]generated.ExtensionDependant, error) {
	const query = `SELECT a.id, a.scope_id, a.version_id, v.package_id, v.version, v.manifest
		FROM extension_activations a
		JOIN extension_package_versions v ON v.id = a.version_id
		WHERE a.workspace_id = $1 AND a.id <> $2 AND a.state IN ('active', 'degraded', 'update_pending')`

	rows, err := source.Query(ctx, query, workspace, record.ID)

	if err != nil {
		return nil, fmt.Errorf("read dependants: %w", err)
	}

	type dependantRow struct {
		id        uuid.UUID
		scopeID   uuid.UUID
		versionID uuid.UUID
		packageID string
		version   string
		manifest  extension.Manifest
	}

	collect := func(row pgx.CollectableRow) (dependantRow, error) {
		var item dependantRow
		var manifestData []byte

		err := row.Scan(&item.id, &item.scopeID, &item.versionID, &item.packageID, &item.version, &manifestData)

		if err != nil {
			return dependantRow{}, err
		}

		if err := json.Unmarshal(manifestData, &item.manifest); err != nil {
			return dependantRow{}, err
		}

		return item, nil
	}

	dependants, err := pgx.CollectRows(rows, collect)

	if err != nil {
		return nil, fmt.Errorf("read dependants: %w", err)
	}

	blockers := make([]generated.ExtensionDependant, 0)

	for _, dependant := range dependants {
		dependencyRange, depends := dependant.manifest.Dependencies[record.PackageID]

		if !depends {
			continue
		}

		// Only a dependant whose scope is covered by this activation can be affected.
		var lineage []uuid.UUID

		const lineageQuery = "SELECT lineage FROM scopes WHERE workspace_id = $1 AND id = $2"

		if err := source.QueryRow(ctx, lineageQuery, workspace, dependant.scopeID).Scan(&lineage); err != nil {
			return nil, fmt.Errorf("read dependant scope: %w", err)
		}

		if !slices.Contains(lineage, record.ScopeID) {
			continue
		}

		parsedRange, rangeErr := extension.ParseRange(dependencyRange)

		if rangeErr != nil {
			continue
		}

		if candidate != nil {
			parsedVersion, versionErr := extension.ParseVersion(candidate.Version)

			if versionErr != nil || !parsedRange.Matches(parsedVersion) {
				blockers = append(blockers, generated.ExtensionDependant{
					PackageID: dependant.packageID, Version: dependant.version, VersionID: dependant.versionID,
					Range: dependencyRange,
				})
			}

			continue
		}

		// Removing or deactivating is allowed only when another running activation of the package still satisfies
		// the dependant at its scope.
		const remainingQuery = `SELECT v.version
			FROM extension_activations a
			JOIN extension_package_versions v ON v.id = a.version_id
			WHERE a.workspace_id = $1 AND a.package_id = $2 AND a.id <> $3
				AND a.scope_id = ANY ($4) AND a.state IN ('active', 'degraded', 'update_pending')
			ORDER BY array_position($4, a.scope_id) DESC`

		remainingRows, err := source.Query(ctx, remainingQuery, workspace, record.PackageID, record.ID, lineage)

		if err != nil {
			return nil, fmt.Errorf("read other dependency activations: %w", err)
		}

		satisfied := false

		for remainingRows.Next() {
			var versionText string

			if err := remainingRows.Scan(&versionText); err != nil {
				remainingRows.Close()

				return nil, fmt.Errorf("read other dependency activation: %w", err)
			}

			parsedVersion, versionErr := extension.ParseVersion(versionText)

			if versionErr == nil && parsedRange.Matches(parsedVersion) {
				satisfied = true

				break
			}
		}

		if err := remainingRows.Err(); err != nil {
			remainingRows.Close()

			return nil, fmt.Errorf("read other dependency activation: %w", err)
		}

		remainingRows.Close()

		if !satisfied {
			blockers = append(blockers, generated.ExtensionDependant{
				PackageID: dependant.packageID, Version: dependant.version, VersionID: dependant.versionID,
				Range: dependencyRange,
			})
		}
	}

	return blockers, nil
}

func dependantMessage(blockers []generated.ExtensionDependant) string {
	names := make([]string, len(blockers))

	for index, blocker := range blockers {
		names[index] = blocker.PackageID + " " + blocker.Range
	}

	return "Active plugins depend on this activation: " + strings.Join(names, ", ") + "."
}

func (handler *Handler) ensureActivationsEnabled() error {
	if handler.options.Disabled {
		// Management remains possible while disabled; this helper only records that runtime work is paused.
		return nil
	}

	return nil
}

func (handler *Handler) listAvailable(
	ctx context.Context, source database.Source, workspace uuid.UUID,
) ([]generated.ExtensionAvailablePlugin, error) {
	if err := access.Require(ctx, source, access.Request{
		Workspace: workspace, Permission: access.ScopeManage,
	}); err != nil {
		return nil, err
	}

	const query = `SELECT v.id, v.package_id, v.version, v.manifest
		FROM extension_package_versions v
		JOIN extension_packages p ON p.id = v.package_id
		WHERE v.state = 'installed' AND p.kind = 'plugin'
		ORDER BY v.package_id, v.version`

	rows, err := source.Query(ctx, query)

	if err != nil {
		return nil, fmt.Errorf("read available plugins: %w", err)
	}

	type item struct {
		id        uuid.UUID
		packageID string
		version   string
		manifest  extension.Manifest
	}

	records, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (item, error) {
		var found item
		var manifestData []byte

		err := row.Scan(&found.id, &found.packageID, &found.version, &manifestData)

		if err != nil {
			return item{}, err
		}

		if err := json.Unmarshal(manifestData, &found.manifest); err != nil {
			return item{}, err
		}

		return found, nil
	})

	if err != nil {
		return nil, fmt.Errorf("read available plugins: %w", err)
	}

	sort.Slice(records, func(first, second int) bool {
		if records[first].packageID != records[second].packageID {
			return records[first].packageID < records[second].packageID
		}

		left, leftErr := extension.ParseVersion(records[first].version)
		right, rightErr := extension.ParseVersion(records[second].version)

		if leftErr != nil || rightErr != nil {
			return records[first].version > records[second].version
		}

		return left.Compare(right) > 0
	})

	items := make([]generated.ExtensionAvailablePlugin, 0, len(records))

	for _, found := range records {
		compatible := handler.compatibleVersion(&found.manifest)

		if !compatible {
			continue
		}

		items = append(items, generated.ExtensionAvailablePlugin{
			PackageID: found.packageID, VersionID: found.id, Version: found.version, Name: found.manifest.Name,
			Description: found.manifest.Description, Manifest: managedManifest(&found.manifest),
			Requests: requestSummary(&found.manifest), Compatible: compatible,
		})
	}

	return items, nil
}

// settleExpiredCircuit makes a degraded activation active again once its cool-down has elapsed.
func settleExpiredCircuit(ctx context.Context, tx pgx.Tx, record activationRecord) (activationRecord, error) {
	if record.State != "degraded" || record.CircuitUntil == nil || record.CircuitUntil.After(time.Now()) {
		return record, nil
	}

	const update = `UPDATE extension_activations
		SET state = 'active', failure_count = 0, failure_window_at = NULL, circuit_until = NULL,
			degraded_reason = NULL, updated_at = now()
		WHERE workspace_id = $1 AND id = $2`

	if _, err := tx.Exec(ctx, update, record.WorkspaceID, record.ID); err != nil {
		return activationRecord{}, fmt.Errorf("close expired circuit: %w", err)
	}

	record.State = "active"
	record.FailureCount = 0
	record.FailureWindowAt = nil
	record.CircuitUntil = nil
	record.DegradedReason = nil
	record.UpdatedAt = time.Now()

	return record, nil
}

func activationFault(code, message string) error {
	return fault.New(http.StatusConflict, code, message)
}

func (handler *Handler) checkDependantList(
	ctx context.Context, source database.Source, record activationRecord, candidate *versionRecord,
) error {
	blockers, err := handler.dependantBlockers(ctx, source, record.WorkspaceID, record, candidate)

	if err != nil {
		return err
	}

	if len(blockers) > 0 {
		return fault.New(http.StatusConflict, "activation_in_use", dependantMessage(blockers)).
			Detailed(map[string]any{"dependants": blockers})
	}

	return nil
}

func (handler *Handler) updateDependencyState(
	ctx context.Context, source database.Source, workspace uuid.UUID, scopeID uuid.UUID, packageID string,
	version *versionRecord, manifest *extension.Manifest,
) error {
	if err := handler.checkDependencies(ctx, source, workspace, scopeID, manifest); err != nil {
		return err
	}

	return nil
}
