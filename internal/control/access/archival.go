package access

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
)

// frozen holds the permissions that have no effect in an archived scope. The others still read it, manage access to it,
// restore it, or concern instances that are being retired. Handlers that change a scope itself check for that.
var frozen = map[Permission]bool{
	ConfigWrite: true, ConfigPublish: true, ConfigEnforce: true, ReleaseCreate: true, SecretWrite: true,
	DeploymentCreate: true, TargetWrite: true,
}

// RefuseArchived fails when the scope is archived or deleted. A zero scope means the root, which never is.
func RefuseArchived(ctx context.Context, source database.Source, workspace uuid.UUID, scope uuid.UUID) error {
	const statement = "SELECT archived_at IS NOT NULL FROM scopes WHERE workspace_id = $1 AND id = $2"

	var archived bool

	err := source.QueryRow(ctx, statement, workspace, scope).Scan(&archived)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("read archived scope: %w", err)
	}

	if archived {
		return RefuseScope("This application or group is archived. Restore it first.")
	}

	return nil
}

// RefuseScope is the error for every change that an archived scope does not allow.
func RefuseScope(message string) error {
	return fault.Conflict("scope_archived", message)
}
