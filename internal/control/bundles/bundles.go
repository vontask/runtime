// Package bundles holds the part of the policy bundle contract that the Loop control plane needs.
//
// It stands in for the package that builds, signs, and serves bundles, which has the same declarations.
package bundles

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/protocol"
)

// Decision is what a bundle carries for one instance besides its policy.
type Decision struct {
	Rulings []protocol.Ruling

	Suspended bool

	// Request is the number of the latest search that somebody asked for.
	Request int64
}

// Decisions returns the decisions about an agent's instances, by instance.
type Decisions interface {
	ListDecisions(ctx context.Context, source database.Source, agent uuid.UUID) (map[uuid.UUID]Decision, error)
}

// Handler would build the bundles. This one has none to refresh.
type Handler struct{}

// Refresh issues new bundles to the agents in the transaction that changed a decision.
func (handler *Handler) Refresh(_ context.Context, _ pgx.Tx, _ uuid.UUID, _ []uuid.UUID) error {
	return nil
}
