// Package bundles carries decisions of the control plane to agents.
//
// This file stands in for the package that builds policy bundles. It holds only what discovery needs from it.
package bundles

import (
	"context"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/protocol"
)

// Decision is what the control plane has decided about one instance besides its policy.
type Decision struct {
	Rulings []protocol.Ruling

	Suspended bool

	// Request changes when somebody asks for another search.
	Request int64
}

// Decisions returns the decisions about an agent's instances, by instance.
type Decisions interface {
	ListDecisions(ctx context.Context, source database.Source, agent uuid.UUID) (map[uuid.UUID]Decision, error)
}
