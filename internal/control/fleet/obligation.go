package fleet

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

// Position is where policies look for an instance.
type Position struct {
	Instance uuid.UUID

	Application uuid.UUID

	Environment uuid.UUID
}

// Obligation is what a policy may have to do to an instance after prolonged noncompliance.
type Obligation struct {
	Action generated.LoopResponse

	// Needs are the capabilities without which a provider cannot do it.
	Needs []protocol.Capability
}

// Obligations returns what applies to each instance, and leaves out those with nothing to enforce.
type Obligations func(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	positions []Position,
) (map[uuid.UUID]Obligation, error)

// findObligations returns nothing when no policy can oblige anybody.
func (handler *Handler) findObligations(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	positions []Position,
) (map[uuid.UUID]Obligation, error) {
	if handler.obligations == nil || len(positions) == 0 {
		return nil, nil
	}

	found, err := handler.obligations(ctx, source, workspace, positions)

	if err != nil {
		return nil, fmt.Errorf("read obligations: %w", err)
	}

	return found, nil
}

// forgoes lists what the provider lacks to carry out the action.
func (chosen provider) forgoes(owed Obligation) []string {
	missing := []string{}

	for _, capability := range owed.Needs {
		if !chosen.offers(capability) {
			missing = append(missing, string(capability))
		}
	}

	return missing
}

// enforces reports why the machine cannot take an instance with the obligation, or nil when it can.
func (host *machine) enforces(name string, owed Obligation) *reason {
	offered, exists := host.find(name)

	if !exists {
		return nil
	}

	missing := offered.forgoes(owed)

	if len(missing) == 0 {
		return nil
	}

	message := fmt.Sprintf(
		"A live change policy asks for %s after prolonged noncompliance, which running with %s cannot do without %s.",
		owed.Action, name, strings.Join(missing, ", "),
	)

	return &reason{generated.CapacityReasonCodeNoncomplianceUnsupported, message}
}

// flagUnenforced marks instances whose provider cannot do what their policy asks for. The providers are those that
// their agents last reported, by instance. An instance without one is left alone.
func (handler *Handler) flagUnenforced(
	ctx context.Context,
	workspace uuid.UUID,
	listed []generated.Instance,
) error {
	const read = `
		SELECT i.id, p.name, p.capabilities FROM instances i
		JOIN agent_providers p ON p.agent_id = i.agent_id AND p.name = i.provider
		WHERE i.id = ANY ($1)`

	positions := make([]Position, len(listed))

	for index, instance := range listed {
		positions[index] = Position{
			Instance: instance.ID, Application: instance.ApplicationID, Environment: instance.EnvironmentID,
		}
	}

	owed, err := handler.findObligations(ctx, handler.pool, workspace, positions)

	if err != nil || len(owed) == 0 {
		return err
	}

	identifiers := make([]uuid.UUID, 0, len(owed))

	for instance := range owed {
		identifiers = append(identifiers, instance)
	}

	rows, err := handler.pool.Query(ctx, read, identifiers)

	if err != nil {
		return fmt.Errorf("read instance providers: %w", err)
	}

	defer rows.Close()

	offers := make(map[uuid.UUID]provider, len(owed))

	for rows.Next() {
		var instance uuid.UUID
		var offered provider

		if err := rows.Scan(&instance, &offered.Name, &offered.Capabilities); err != nil {
			return fmt.Errorf("read instance providers: %w", err)
		}

		offers[instance] = offered
	}

	if err := rows.Err(); err != nil {
		return fmt.Errorf("read instance providers: %w", err)
	}

	for index := range listed {
		instance := &listed[index]
		offered, known := offers[instance.ID]

		if !known {
			continue
		}

		if missing := offered.forgoes(owed[instance.ID]); len(missing) > 0 {
			instance.Unenforced = &generated.UnenforcedAction{
				Action: owed[instance.ID].Action, Provider: offered.Name, Missing: missing,
			}
		}
	}

	return nil
}
