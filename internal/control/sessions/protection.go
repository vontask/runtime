package sessions

import (
	"context"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/protocol"
)

// FileAccess checks the origins of inherited values and policies. The agent can identify a rendered file but
// cannot identify which of the release's credentials survived a live edit. Require access to all of them.
func FileAccess(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	instance uuid.UUID,
) (protocol.Protection, bool, error) {
	statement := `
		SELECT ARRAY(
			SELECT DISTINCT p.path FROM policies p
			WHERE p.workspace_id = i.workspace_id AND p.kind = 'protected' AND p.deleted_at IS NULL
				AND p.scope_id = ANY (s.lineage) AND (p.environment_id IS NULL OR p.environment_id = i.environment_id)
				AND (p.instance_id IS NULL OR p.instance_id = i.id)
				AND NOT ` + access.Clause("p.scope_id", "p.environment_id", 3) + `
			ORDER BY p.path
		), ` + access.Clause("i.application_id", "i.environment_id", 3) + ` AND NOT EXISTS (
			SELECT 1 FROM release_secrets used JOIN secrets n ON n.id = used.secret_id
			WHERE used.workspace_id = i.workspace_id AND used.release_id IN (o.release_id, i.desired_release_id)
				AND NOT ` + access.Clause("n.scope_id", "n.environment_id", 3) + `
		), $5 = ANY (a.capabilities)
		FROM instances i JOIN scopes s ON s.id = i.application_id JOIN agents a ON a.id = i.agent_id
		LEFT JOIN instance_observations o ON o.instance_id = i.id
		WHERE i.workspace_id = $1 AND i.id = $2`

	var paths []string
	var reveal, supported bool

	row := source.QueryRow(
		ctx, statement, workspace, instance, access.Current(ctx).ID, access.Roles(access.SecretReveal),
		protocol.CapabilityProtection,
	)

	if err := row.Scan(&paths, &reveal, &supported); err != nil {
		return nil, false, fmt.Errorf("check file protection: %w", err)
	}

	if len(paths) > 0 && !supported {
		return nil, false, fault.Conflict("unsupported", "The agent cannot enforce protected paths.")
	}

	return paths, reveal, nil
}

// ProtectedPaths returns the paths that policies protect from the caller, by instance. It is for content that the
// control plane already holds, where no agent has to enforce anything.
func ProtectedPaths(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	instances []uuid.UUID,
) (map[uuid.UUID]protocol.Protection, error) {
	statement := `
		SELECT i.id, p.path FROM instances i JOIN scopes s ON s.id = i.application_id
		JOIN policies p ON p.workspace_id = i.workspace_id AND p.kind = 'protected' AND p.deleted_at IS NULL
			AND p.scope_id = ANY (s.lineage) AND (p.environment_id IS NULL OR p.environment_id = i.environment_id)
			AND (p.instance_id IS NULL OR p.instance_id = i.id)
		WHERE i.workspace_id = $1 AND i.id = ANY ($2) AND NOT ` + access.Clause("p.scope_id", "p.environment_id", 3)

	rows, err := source.Query(
		ctx, statement, workspace, instances, access.Current(ctx).ID, access.Roles(access.SecretReveal),
	)

	if err != nil {
		return nil, fmt.Errorf("read protected paths: %w", err)
	}

	var instance uuid.UUID
	var path string

	protected := map[uuid.UUID]protocol.Protection{}

	_, err = pgx.ForEachRow(rows, []any{&instance, &path}, func() error {
		protected[instance] = append(protected[instance], path)

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("read protected paths: %w", err)
	}

	return protected, nil
}

func Protected() error {
	return fault.New(http.StatusForbidden, "secret_protected", "This request reaches a protected file or folder.")
}
