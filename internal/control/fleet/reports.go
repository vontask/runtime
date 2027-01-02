package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/events"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

const driftLimit = 200

// observation is the stored form of a reported instance. Its names match the columns of instance_observations.
type observation struct {
	Instance uuid.UUID `json:"instance_id"`

	State protocol.State `json:"state"`

	Ready bool `json:"ready"`

	Release *uuid.UUID `json:"release_id"`

	Message *string `json:"message"`

	Started *time.Time `json:"started_at"`

	Ports []release.Port `json:"ports"`

	Drifted []string `json:"drifted"`

	Pending []protocol.PendingHook `json:"pending_hooks"`
}

// assignment is an instance the agent holds, with its last observation.
type assignment struct {
	id uuid.UUID

	application uuid.UUID

	environment uuid.UUID

	placement int64

	provider string

	state *string

	ready *bool

	release *uuid.UUID

	pending []protocol.PendingHook
}

// matches reports whether an observation belongs to this assignment. An agent that lost its record reports no placement,
// which is unambiguous only while the instance has never been placed twice.
func (item assignment) matches(placement int64) bool {
	return placement == item.placement || (placement == 0 && item.placement == 1)
}

// acceptReport replaces an agent's observed state. A report older than the last accepted one changes nothing.
func (handler *Handler) acceptReport(
	ctx context.Context,
	caller agentIdentity,
	report protocol.Report,
) (protocol.Verdict, error) {
	const lock = `
		SELECT report_sequence, reported_at, memory_bytes, cpu_millis, labels FROM agents
		WHERE id = $1 AND revoked_at IS NULL FOR NO KEY UPDATE`

	const update = `
		UPDATE agents SET report_sequence = $2, reported_at = $3, build = $4, platform = $5, labels = $6,
			memory_bytes = $7, cpu_millis = $8, protocol = $9, capabilities = $10
		WHERE id = $1`

	const forget = "DELETE FROM instance_observations WHERE agent_id = $1 AND instance_id = ANY ($2)"

	var verdict protocol.Verdict

	if err := checkReport(report); err != nil {
		return verdict, err
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		var sequence, memory, cpu int64
		var reported *time.Time
		var labels map[string]string

		err := tx.QueryRow(ctx, lock, caller.id).Scan(&sequence, &reported, &memory, &cpu, &labels)

		if errors.Is(err, pgx.ErrNoRows) {
			return refusedCredential()
		}

		if err != nil {
			return fmt.Errorf("lock agent: %w", err)
		}

		if report.Sequence <= sequence {
			return nil
		}

		now, err := handler.clock(ctx, tx)

		if err != nil {
			return err
		}

		if report.Labels == nil {
			report.Labels = map[string]string{}
		}

		abilities := make([]string, 0, len(report.Capabilities))

		for _, capability := range report.Capabilities[:min(len(report.Capabilities), 64)] {
			abilities = append(abilities, cleanText(string(capability), 100))
		}

		err = runStatement(
			ctx, tx, "store report", update, caller.id, report.Sequence, now, cleanText(report.Build, 100),
			cleanText(report.Platform, 100), report.Labels, report.Capacity.MemoryBytes, report.Capacity.CPUMillis,
			caller.version, abilities,
		)

		if err != nil {
			return err
		}

		if err := storeProviders(ctx, tx, caller, report.Providers); err != nil {
			return err
		}

		missing, err := findMissing(ctx, tx, caller, report)

		if err != nil {
			return err
		}

		if err := runStatement(ctx, tx, "forget observations", forget, caller.id, missing); err != nil {
			return err
		}

		if err := storeObservations(ctx, tx, caller, report.Instances, now); err != nil {
			return err
		}

		if err := storeUsage(ctx, tx, caller, report.Usage, now); err != nil {
			return err
		}

		if err := storeMetrics(ctx, tx, caller, report.Metrics, now); err != nil {
			return err
		}

		if err := storeCrashes(ctx, tx, caller, report.Crashes); err != nil {
			return err
		}

		if err := storeRemains(ctx, tx, caller, report.Retained, now); err != nil {
			return err
		}

		if err := storeMoved(ctx, tx, caller, report.Moved, now); err != nil {
			return err
		}

		verdict.Fenced, err = findFenced(ctx, tx, caller, report.Instances)

		if err != nil {
			return err
		}

		returned := reported == nil || !reported.After(freshAfter(now))

		if !returned && len(missing) == 0 {
			return nil
		}

		if returned {
			event := events.Event{Workspace: caller.workspace, Type: "agent.updated", Resource: caller.id}

			if err := events.Append(ctx, tx, event); err != nil {
				return err
			}
		}

		return notifyWaiter(ctx, tx, uuid.Nil)
	})

	return verdict, err
}

// findFenced returns the reported instances that now belong to another agent or to a newer placement. An unknown or
// removed instance is not fenced, because nothing else can be running it.
func findFenced(
	ctx context.Context,
	tx pgx.Tx,
	caller agentIdentity,
	reported []protocol.Instance,
) ([]protocol.Fence, error) {
	const statement = `
		SELECT i.id, i.placement, i.agent_id IS NOT DISTINCT FROM $3,
			EXISTS (
				SELECT 1 FROM instance_migrations m
				WHERE m.workspace_id = i.workspace_id AND m.kind = 'relocate' AND m.instance_id = i.id
					AND m.source_agent_id = $3 AND m.source_placement = h.placement
					AND m.switched_at IS NOT NULL)
		FROM unnest($2::uuid[], $4::bigint[]) AS h (id, placement)
		JOIN instances i ON i.id = h.id AND i.workspace_id = $1
		WHERE i.removed_at IS NULL AND i.placement > 0 ORDER BY i.id`

	ids := make([]uuid.UUID, 0, len(reported))
	reportedPlacements := make([]int64, 0, len(reported))
	held := make(map[uuid.UUID]int64, len(reported))

	for _, instance := range reported {
		if id, err := uuid.Parse(instance.ID); err == nil {
			ids = append(ids, id)
			reportedPlacements = append(reportedPlacements, instance.Placement)
			held[id] = instance.Placement
		}
	}

	var fenced []protocol.Fence
	var item assignment
	var owned, retain bool

	rows, err := tx.Query(ctx, statement, caller.workspace, ids, caller.id, reportedPlacements)

	if err != nil {
		return nil, fmt.Errorf("find fenced instances: %w", err)
	}

	_, err = pgx.ForEachRow(rows, []any{&item.id, &item.placement, &owned, &retain}, func() error {
		if !owned || !item.matches(held[item.id]) {
			fenced = append(fenced, protocol.Fence{InstanceID: item.id.String(), Placement: item.placement, Retain: retain})
		}

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("find fenced instances: %w", err)
	}

	return fenced, nil
}

// storeMoved updates the measured size of data that relocations left on this machine. A report can only describe a
// placement that a relocation recorded, so an agent cannot invent entries.
func storeMoved(
	ctx context.Context,
	tx pgx.Tx,
	caller agentIdentity,
	reported []protocol.Moved,
	now time.Time,
) error {
	const statement = `
		UPDATE moved_data d SET
			files = item.files,
			volumes = coalesce(item.volumes, '[]'::jsonb),
			files_bytes = item."filesBytes",
			measured_at = CASE WHEN item."filesBytes" IS NOT NULL OR item.volumes IS NOT NULL
				THEN $4::timestamptz END,
			reported_at = $4::timestamptz
		FROM jsonb_to_recordset($2::jsonb) AS item (
			"instanceId" uuid, placement bigint, files boolean, volumes jsonb, "filesBytes" bigint)
		WHERE d.workspace_id = $1 AND d.agent_id = $3 AND d.instance_id = item."instanceId"
			AND d.placement = item.placement AND d.erased_at IS NULL`

	filtered := make([]protocol.Moved, 0, min(len(reported), 1000))

	for _, entry := range reported[:min(len(reported), 1000)] {
		id, err := uuid.Parse(entry.InstanceID)

		if err != nil || entry.Placement <= 0 || entry.FilesBytes != nil && *entry.FilesBytes < 0 {
			continue
		}

		volumes := []protocol.Storage{}

		for _, volume := range entry.Volumes {
			if release.ValidVolume(volume.Name) && (volume.Bytes == nil || *volume.Bytes >= 0) {
				volumes = append(volumes, volume)
			}
		}

		filtered = append(filtered, protocol.Moved{
			InstanceID: id.String(), Placement: entry.Placement, Files: entry.Files, Volumes: volumes,
			FilesBytes: entry.FilesBytes,
		})
	}

	if len(filtered) == 0 {
		return nil
	}

	content, err := json.Marshal(filtered)

	if err != nil {
		return fmt.Errorf("encode moved data: %w", err)
	}

	return runStatement(ctx, tx, "store moved data", statement, caller.workspace, string(content), caller.id, now)
}

func checkReport(report protocol.Report) error {
	if report.Sequence < 1 || report.Capacity.MemoryBytes < 0 || report.Capacity.CPUMillis < 0 {
		return fault.Invalid("The report needs a positive sequence and a capacity that is not negative.")
	}

	names := map[string]bool{}

	for _, provider := range report.Providers {
		if provider.Name == "" || len(provider.Name) > 63 || names[provider.Name] {
			return fault.Invalid("The names of what the machine runs instances with must be unique and have between 1 and 63 characters.")
		}

		if provider.Limit != nil && (*provider.Limit < 0 || *provider.Limit > math.MaxInt32) {
			return fault.Invalid("The instance limit for what the machine runs instances with is out of range.")
		}

		names[provider.Name] = true
	}

	for _, instance := range report.Instances {
		if err := checkInstance(instance); err != nil {
			return err
		}
	}

	if err := checkUsage(report.Usage); err != nil {
		return err
	}

	return CheckLabels(report.Labels)
}

func checkInstance(instance protocol.Instance) error {
	switch instance.State {
	case protocol.StateStarting, protocol.StateRunning, protocol.StateStopped, protocol.StateFailed,
		protocol.StateDamaged, protocol.StateManaged:
		return nil
	default:
		return fault.Invalid("An instance has an unknown state.")
	}
}

func storeProviders(ctx context.Context, tx pgx.Tx, caller agentIdentity, reported []protocol.Provider) error {
	const remove = "DELETE FROM agent_providers WHERE agent_id = $1 AND name <> ALL ($2)"

	const store = `
		INSERT INTO agent_providers (workspace_id, agent_id, name, available, message, capabilities, instance_limit)
		SELECT $1, $2, item.name, item.available, item.message, item.capabilities, item."limit"
		FROM jsonb_to_recordset($3::jsonb)
			AS item (name text, available boolean, message text, capabilities text[], "limit" integer)
		ON CONFLICT (agent_id, name) DO UPDATE SET available = excluded.available, message = excluded.message,
			capabilities = excluded.capabilities, instance_limit = excluded.instance_limit`

	names := make([]string, len(reported))
	providers := make([]provider, len(reported))

	for index, item := range reported {
		capabilities := make([]string, len(item.Capabilities))

		for position, capability := range item.Capabilities {
			capabilities[position] = cleanText(string(capability), 63)
		}

		names[index] = item.Name
		providers[index] = provider{
			Name:         item.Name,
			Available:    item.Available,
			Message:      optionalText(cleanText(item.Message, messageLimit)),
			Capabilities: capabilities,
			Limit:        item.Limit,
		}
	}

	content, err := json.Marshal(providers)

	if err != nil {
		return fmt.Errorf("encode providers: %w", err)
	}

	if err := runStatement(ctx, tx, "remove providers", remove, caller.id, names); err != nil {
		return err
	}

	return runStatement(ctx, tx, "store providers", store, caller.workspace, caller.id, string(content))
}

// findMissing returns observed instances the agent no longer has. An omission proves nothing while the instance's
// provider is unavailable or absent.
func findMissing(
	ctx context.Context,
	tx pgx.Tx,
	caller agentIdentity,
	report protocol.Report,
) ([]uuid.UUID, error) {
	assigned, err := loadAssignments(ctx, tx, caller)

	if err != nil {
		return nil, err
	}

	listed := make(map[string]int64, len(report.Instances))
	answered := make(map[string]bool, len(report.Providers))

	for _, instance := range report.Instances {
		listed[instance.ID] = instance.Placement
	}

	for _, provider := range report.Providers {
		answered[provider.Name] = provider.Available
	}

	missing := []uuid.UUID{}

	for _, item := range assigned {
		placement, exists := listed[item.id.String()]

		if item.state != nil && (!exists || !item.matches(placement)) && answered[item.provider] {
			missing = append(missing, item.id)
		}
	}

	return missing, nil
}

func loadAssignments(ctx context.Context, tx pgx.Tx, caller agentIdentity) ([]assignment, error) {
	const statement = `
		SELECT i.id, i.application_id, i.environment_id, i.placement, i.provider, o.state, o.ready, o.release_id,
			coalesce(o.pending_hooks, '[]')
		FROM instances i LEFT JOIN instance_observations o ON o.instance_id = i.id
		WHERE i.agent_id = $1 AND i.workspace_id = $2 AND i.removed_at IS NULL`

	scan := func(row pgx.CollectableRow) (item assignment, err error) {
		err = row.Scan(
			&item.id, &item.application, &item.environment, &item.placement, &item.provider, &item.state, &item.ready,
			&item.release, &item.pending,
		)

		return item, err
	}

	return collectRows(ctx, tx, scan, "load assigned instances", statement, caller.id, caller.workspace)
}

// storeObservations ignores instances that are not assigned to the agent, and those of an earlier placement.
func storeObservations(
	ctx context.Context,
	tx pgx.Tx,
	caller agentIdentity,
	reported []protocol.Instance,
	now time.Time,
) error {
	const store = `
		INSERT INTO instance_observations (instance_id, workspace_id, agent_id, state, ready, release_id, message,
			started_at, ports, drifted, pending_hooks, reported_at)
		SELECT item.instance_id, $1, $2, item.state, item.ready, item.release_id, item.message, item.started_at,
			item.ports, item.drifted, item.pending_hooks, $4
		FROM jsonb_to_recordset($3::jsonb) AS item (instance_id uuid, state text, ready boolean, release_id uuid,
			message text, started_at timestamptz, ports jsonb, drifted text[], pending_hooks jsonb)
		ORDER BY item.instance_id
		ON CONFLICT (instance_id) DO UPDATE SET agent_id = excluded.agent_id, state = excluded.state,
			ready = excluded.ready, release_id = excluded.release_id, message = excluded.message,
			started_at = excluded.started_at, ports = excluded.ports, drifted = excluded.drifted,
			pending_hooks = excluded.pending_hooks, reported_at = excluded.reported_at`

	assigned, err := loadAssignments(ctx, tx, caller)

	if err != nil {
		return err
	}

	index := make(map[string]assignment, len(assigned))

	for _, item := range assigned {
		index[item.id.String()] = item
	}

	var accepted []observation
	var changed []assignment

	for _, instance := range reported {
		known, exists := index[instance.ID]

		if !exists || !known.matches(instance.Placement) {
			continue
		}

		// A repeated instance would make the statement below fail.
		delete(index, instance.ID)

		seen := observeInstance(known.id, instance)
		accepted = append(accepted, seen)

		if pointed(known.state, "") != string(seen.State) || known.ready == nil || *known.ready != seen.Ready ||
			!sameRelease(known.release, seen.Release) || !slices.Equal(known.pending, seen.Pending) {
			changed = append(changed, known)
		}
	}

	if len(accepted) == 0 {
		return nil
	}

	content, err := json.Marshal(accepted)

	if err != nil {
		return fmt.Errorf("encode observations: %w", err)
	}

	err = runStatement(ctx, tx, "store observations", store, caller.workspace, caller.id, string(content), now)

	if err != nil {
		return err
	}

	for _, item := range changed {
		err := events.Append(ctx, tx, events.Event{
			Workspace:   caller.workspace,
			Type:        "instance.updated",
			Resource:    item.id,
			Scope:       item.application,
			Environment: &item.environment,
		})

		if err != nil {
			return err
		}
	}

	if len(changed) == 0 {
		return nil
	}

	return notifyWaiter(ctx, tx, uuid.Nil)
}

func observeInstance(id uuid.UUID, instance protocol.Instance) observation {
	seen := observation{
		Instance: id,
		State:    instance.State,
		Ready:    instance.Ready,
		Message:  optionalText(cleanText(instance.Message, messageLimit)),
		Started:  instance.StartedAt,
		Ports:    []release.Port{},
		Drifted:  []string{},
		Pending:  describePending(instance.PendingHooks),
	}

	if confirmed, err := uuid.Parse(instance.ReleaseID); err == nil {
		seen.Release = &confirmed
	}

	for _, port := range instance.Ports {
		port.Name = cleanText(port.Name, 100)
		port.Address = cleanText(port.Address, 15)
		port.Protocol = cleanText(port.Protocol, 10)
		seen.Ports = append(seen.Ports, port)
	}

	for _, path := range instance.Drifted[:min(len(instance.Drifted), driftLimit)] {
		seen.Drifted = append(seen.Drifted, cleanText(path, 1024))
	}

	return seen
}

func sameRelease(first *uuid.UUID, second *uuid.UUID) bool {
	if first == nil || second == nil {
		return first == second
	}

	return *first == *second
}
