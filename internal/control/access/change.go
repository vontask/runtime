package access

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Change describes one administrative change that a workspace may require approval for.
type Change struct {
	Workspace uuid.UUID

	// Action is the resource kind and a verb, such as grant.create.
	Action string

	Resource uuid.UUID

	Places []Place

	// Relocates marks a scope move, which can take everything beneath the first place away from the policies above it.
	Relocates bool

	// Content is what an approval covers besides the fields above. It holds the previous state where there is one and
	// leaves out generated IDs and times. It must never contain a secret value.
	Content map[string]any

	// Impact identifies what the change does beyond its content, such as what applications would receive after a move.
	// An approval lapses when it differs. It is empty for a change that does nothing else.
	Impact string
}

// Place is where a change takes effect. A zero scope means the workspace root, and no environment means all of them.
type Place struct {
	Scope uuid.UUID `json:"scope"`

	Environment *uuid.UUID `json:"environment"`
}

// Equals compares the environments themselves, not the pointers to them.
func (place Place) Equals(other Place) bool {
	if place.Environment == nil || other.Environment == nil {
		return place.Scope == other.Scope && place.Environment == other.Environment
	}

	return place.Scope == other.Scope && *place.Environment == *other.Environment
}

// Gate decides whether an administrative change may proceed. Call it in the transaction that makes the change, after
// authorising and validating it and before writing anything. An error cancels the change.
type Gate interface {
	AdmitChange(ctx context.Context, tx pgx.Tx, change Change) error
}
