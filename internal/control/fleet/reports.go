package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
}

// assignment is an instance the agent holds, with its last observation.
type assignment struct {
	id uuid.UUID

	application uuid.UUID

	environment uuid.UUID

	provider string

	state *string

	ready *bool

	release *uuid.UUID
}

// acceptReport replaces an agent's observed state. A report older than the last accepted one changes nothing.
func (handler *Handler) acceptReport(ctx context.Context, caller agentIdentity, report protocol.Report) error {
	const lock = `
		SELECT report_sequence, reported_at, memory_bytes, cpu_millis, labels FROM agents
		WHERE id = $1 AND revoked_at IS NULL FOR NO KEY UPDATE`

	const update = `
		UPDATE agents SET report_sequence = $2, reported_at = $3, build = $4, platform = $5, labels = $6,
			memory_bytes = $7, cpu_millis = $8, protocol = $9
		WHERE id = $1`

	const forget = "DELETE FROM instance_observations WHERE agent_id = $1 AND instance_id = ANY ($2)"

	if err := checkReport(report); err != nil {
		return err
	}

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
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

		err = runStatement(
			ctx, tx, "store report", update, caller.id, report.Sequence, now, cleanText(report.Build, 100),
			cleanText(report.Platform, 100), report.Labels, report.Capacity.MemoryBytes, report.Capacity.CPUMillis,
			caller.version,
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
}

func checkReport(report protocol.Report) error {
	if report.Sequence < 1 || report.Capacity.MemoryBytes < 0 || report.Capacity.CPUMillis < 0 {
		return fault.Invalid("The report needs a positive sequence and a capacity that is not negative.")
	}

	names := map[string]bool{}

	for _, provider := range report.Providers {
		if provider.Name == "" || len(provider.Name) > 63 || names[provider.Name] {
			return fault.Invalid("Provider names must be unique and have between 1 and 63 characters.")
		}

		names[provider.Name] = true
	}

	for _, instance := range report.Instances {
		if err := checkInstance(instance); err != nil {
			return err
		}
	}

	return checkLabels(report.Labels)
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
		INSERT INTO agent_providers (workspace_id, agent_id, name, available, message, capabilities)
		SELECT $1, $2, item.name, item.available, item.message, item.capabilities
		FROM jsonb_to_recordset($3::jsonb) AS item (name text, available boolean, message text, capabilities text[])
		ON CONFLICT (agent_id, name) DO UPDATE SET available = excluded.available, message = excluded.message,
			capabilities = excluded.capabilities`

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

	listed := make(map[string]bool, len(report.Instances))
	answered := make(map[string]bool, len(report.Providers))

	for _, instance := range report.Instances {
		listed[instance.ID] = true
	}

	for _, provider := range report.Providers {
		answered[provider.Name] = provider.Available
	}

	missing := []uuid.UUID{}

	for _, item := range assigned {
		if item.state != nil && !listed[item.id.String()] && answered[item.provider] {
			missing = append(missing, item.id)
		}
	}

	return missing, nil
}

func loadAssignments(ctx context.Context, tx pgx.Tx, caller agentIdentity) ([]assignment, error) {
	const statement = `
		SELECT i.id, i.application_id, i.environment_id, i.provider, o.state, o.ready, o.release_id
		FROM instances i LEFT JOIN instance_observations o ON o.instance_id = i.id
		WHERE i.agent_id = $1 AND i.workspace_id = $2 AND i.removed_at IS NULL`

	scan := func(row pgx.CollectableRow) (item assignment, err error) {
		err = row.Scan(
			&item.id, &item.application, &item.environment, &item.provider, &item.state, &item.ready, &item.release,
		)

		return item, err
	}

	return collectRows(ctx, tx, scan, "load assigned instances", statement, caller.id, caller.workspace)
}

// storeObservations ignores instances that are not assigned to the agent.
func storeObservations(
	ctx context.Context,
	tx pgx.Tx,
	caller agentIdentity,
	reported []protocol.Instance,
	now time.Time,
) error {
	const store = `
		INSERT INTO instance_observations (instance_id, workspace_id, agent_id, state, ready, release_id, message,
			started_at, ports, drifted, reported_at)
		SELECT item.instance_id, $1, $2, item.state, item.ready, item.release_id, item.message, item.started_at,
			item.ports, item.drifted, $4
		FROM jsonb_to_recordset($3::jsonb) AS item (instance_id uuid, state text, ready boolean, release_id uuid,
			message text, started_at timestamptz, ports jsonb, drifted text[])
		ORDER BY item.instance_id
		ON CONFLICT (instance_id) DO UPDATE SET agent_id = excluded.agent_id, state = excluded.state,
			ready = excluded.ready, release_id = excluded.release_id, message = excluded.message,
			started_at = excluded.started_at, ports = excluded.ports, drifted = excluded.drifted,
			reported_at = excluded.reported_at`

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

		if !exists {
			continue
		}

		// A repeated instance would make the statement below fail.
		delete(index, instance.ID)

		seen := observeInstance(known.id, instance)
		accepted = append(accepted, seen)

		if pointed(known.state, "") != string(seen.State) || known.ready == nil || *known.ready != seen.Ready ||
			!sameRelease(known.release, seen.Release) {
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
	}

	if confirmed, err := uuid.Parse(instance.ReleaseID); err == nil {
		seen.Release = &confirmed
	}

	for _, port := range instance.Ports {
		port.Name = cleanText(port.Name, 100)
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
