// Package idempotency makes a repeated creation request return the original resource.
package idempotency

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/fault"
)

// Claim identifies one creation request.
type Claim struct {
	Workspace uuid.UUID

	// Action separates endpoints, such as release.create.
	Action string

	// Key is the Idempotency-Key header. A nil key always creates.
	Key *string

	// Body is the decoded request. The same key with a different body is rejected.
	Body any

	// Resource is the ID the new resource will have.
	Resource uuid.UUID
}

// Reserve returns the resource to use and whether the caller must create it. Call it before inserting, in the same
// transaction. A concurrent request with the same key waits for this transaction to finish.
func Reserve(ctx context.Context, tx pgx.Tx, claim Claim) (uuid.UUID, bool, error) {
	const insert = `
		INSERT INTO idempotency_keys (workspace_id, principal_id, action, key, digest, resource_id)
		VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT DO NOTHING`

	const read = `
		SELECT resource_id, digest = $5 FROM idempotency_keys
		WHERE workspace_id = $1 AND principal_id = $2 AND action = $3 AND key = $4`

	if claim.Key == nil {
		return claim.Resource, true, nil
	}

	body, err := json.Marshal(claim.Body)

	if err != nil {
		return uuid.Nil, false, fmt.Errorf("encode idempotent request: %w", err)
	}

	digest := sha256.Sum256(body)
	principal := access.Current(ctx).ID

	if current := access.Current(ctx); current.Kind == access.KindPlugin {
		principal = current.ID

		if current.Caller != nil {
			principal = current.Caller.ID
		}
	}

	tag, err := tx.Exec(
		ctx, insert, claim.Workspace, principal, claim.Action, *claim.Key, digest[:], claim.Resource,
	)

	if err != nil {
		return uuid.Nil, false, fmt.Errorf("reserve idempotency key: %w", err)
	}

	if tag.RowsAffected() == 1 {
		return claim.Resource, true, nil
	}

	var resource uuid.UUID
	var matches bool

	row := tx.QueryRow(ctx, read, claim.Workspace, principal, claim.Action, *claim.Key, digest[:])

	if err := row.Scan(&resource, &matches); err != nil {
		return uuid.Nil, false, fmt.Errorf("read idempotency key: %w", err)
	}

	if !matches {
		return uuid.Nil, false, fault.Conflict(
			"idempotency_mismatch", "This idempotency key was already used for a different request.",
		)
	}

	return resource, false, nil
}
