package configuration

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
)

// protectMandatory requires access.ConfigEnforce for a change that makes an entry mandatory or touches one that is.
func protectMandatory(ctx context.Context, source database.Source, workspace uuid.UUID, change record) error {
	const statement = `
		SELECT EXISTS (
			SELECT 1 FROM entries e JOIN entry_versions v ON v.entry_id = e.id AND v.revision = e.revision
			WHERE e.scope_id = $1 AND e.environment_id IS NOT DISTINCT FROM $2 AND e.path = $3 AND e.family = $4
				AND v.mandatory AND NOT v.deleted
		)`

	enforced := change.mandatory

	if !enforced {
		row := source.QueryRow(ctx, statement, change.scope, change.environment, change.path, change.keyFamily())

		if err := row.Scan(&enforced); err != nil {
			return fmt.Errorf("read mandatory entry: %w", err)
		}
	}

	if !enforced {
		return nil
	}

	return access.Require(ctx, source, access.Request{
		Workspace:   workspace,
		Permission:  access.ConfigEnforce,
		Scope:       change.scope,
		Environment: change.environment,
	})
}

// requireEnforcement repeats that check for whoever publishes the draft, against the entries published by then.
func requireEnforcement(ctx context.Context, source database.Source, workspace uuid.UUID, draft uuid.UUID) error {
	statement := `
		SELECT NOT EXISTS (
			SELECT 1 FROM draft_changes c
			LEFT JOIN entries e ON e.scope_id = c.scope_id AND e.environment_id IS NOT DISTINCT FROM c.environment_id
				AND e.family = c.family AND e.path = c.path
			LEFT JOIN entry_versions v ON v.entry_id = e.id AND v.revision = e.revision AND NOT v.deleted
			WHERE c.workspace_id = $1 AND c.draft_id = $2 AND (c.mandatory OR v.mandatory)
				AND NOT ` + access.ScopedClause(ctx, "c.scope_id", "c.environment_id", 3) + `)`

	var allowed bool

	subject := access.Subject(ctx)
	authority := access.Allowed(ctx, access.ConfigEnforce)

	if err := source.QueryRow(ctx, statement, workspace, draft, subject, authority).Scan(&allowed); err != nil {
		return fmt.Errorf("authorise mandatory entries: %w", err)
	}

	if !allowed {
		return fault.Forbidden(
			"You need the " + string(access.ConfigEnforce) + " permission for every mandatory entry in this draft.",
		)
	}

	return nil
}
