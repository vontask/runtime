package discovery

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
)

// Memory says why a path must not be adopted without a person.
type Memory struct {
	// Managed is true when the configuration has or had the path, or a release of the target contained it.
	Managed bool

	// Dismissed is true when somebody dismissed the path on any instance of the target.
	Dismissed bool
}

// Recall returns what is remembered about paths of one target. Paths without a memory are absent. It authorises
// nothing.
func Recall(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	target configuration.Destination,
	paths []string,
) (map[string]Memory, error) {
	// Entries stay after their removal, and an entry of a shared scope counts for every application beneath it.
	const statement = `
		WITH wanted AS (SELECT DISTINCT path FROM unnest($4::text[]) AS given (path)), remembered AS (
			SELECT w.path,
				w.path IN (
					SELECT e.path FROM scopes s JOIN entries e ON e.scope_id = ANY (s.lineage)
					WHERE s.workspace_id = $1 AND s.id = $2 AND e.family = 'content'
						AND (e.environment_id IS NULL OR e.environment_id = $3)
				) OR EXISTS (
					SELECT 1 FROM releases r JOIN release_files f ON f.release_id = r.id
					WHERE r.workspace_id = $1 AND r.application_id = $2 AND r.environment_id = $3 AND f.path = w.path
				) OR EXISTS (
					SELECT 1 FROM releases r JOIN release_assets f ON f.release_id = r.id
					WHERE r.workspace_id = $1 AND r.application_id = $2 AND r.environment_id = $3 AND f.path = w.path
				) AS managed,
				w.path IN (
					SELECT f.path FROM instances i JOIN discovery_files f ON f.instance_id = i.id
					WHERE i.workspace_id = $1 AND i.application_id = $2 AND i.environment_id = $3 AND f.dismissed
				) AS dismissed
			FROM wanted w
		)
		SELECT path, managed, dismissed FROM remembered WHERE managed OR dismissed`

	rows, err := source.Query(ctx, statement, workspace, target.Application, target.Environment, paths)

	if err != nil {
		return nil, fmt.Errorf("read remembered paths: %w", err)
	}

	var name string
	var memory Memory

	memories := map[string]Memory{}

	_, err = pgx.ForEachRow(rows, []any{&name, &memory.Managed, &memory.Dismissed}, func() error {
		memories[name] = memory

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("read remembered paths: %w", err)
	}

	return memories, nil
}
