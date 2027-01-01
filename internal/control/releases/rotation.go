package releases

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// rotationBatch bounds the applications that one request releases, because each one is resolved again.
const rotationBatch = 20

// place is an application in one environment. Pages continue after one.
type place struct {
	Application uuid.UUID `json:"application"`

	Environment uuid.UUID `json:"environment"`
}

// usage is how one application uses a secret.
type usage struct {
	place

	release uuid.UUID

	revision int64

	deployed bool

	version int

	pending *uuid.UUID
}

func (usage usage) outdated(latest int) bool {
	return usage.version < latest && usage.pending == nil
}

// ListSecretUsage lists the release that each application runs, or its newest one when it runs none.
func (handler *Handler) ListSecretUsage(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	secret generated.SecretID,
	params generated.ListSecretUsageParams,
) {
	ctx := r.Context()
	latest, err := findLatest(ctx, handler.pool, workspace, secret)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	found, next, err := handler.listUsage(ctx, workspace, secret, latest, params.Cursor, limit)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items := make([]generated.SecretUsage, 0, len(found))

	for _, used := range found {
		state, err := assessUsage(ctx, handler.pool, workspace, secret, latest, used)

		if err != nil {
			httpapi.Fail(w, r, err)

			return
		}

		items = append(items, generated.SecretUsage{
			ApplicationID:    used.Application,
			EnvironmentID:    used.Environment,
			ReleaseID:        used.release,
			Version:          used.version,
			State:            state,
			Deployed:         used.deployed,
			PendingReleaseID: used.pending,
		})
	}

	httpapi.Respond(w, r, http.StatusOK, generated.SecretUsagePage{Items: items, NextCursor: next})
}

// ReleaseSecret creates a release with the newest version of a secret for each application that lacks one. A release
// changes nothing until somebody deploys it, and that passes the same policies as any other.
func (handler *Handler) ReleaseSecret(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	secret generated.SecretID,
	params generated.ReleaseSecretParams,
) {
	ctx := r.Context()
	latest, err := findLatest(ctx, handler.pool, workspace, secret)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	found, next, err := handler.listUsage(ctx, workspace, secret, latest, params.Cursor, rotationBatch)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items := []generated.SecretRelease{}

	for _, used := range found {
		if !used.outdated(latest) {
			continue
		}

		item, err := handler.renewRelease(ctx, workspace, secret, used.place)

		if err != nil {
			httpapi.Fail(w, r, err)

			return
		}

		if item != nil {
			items = append(items, *item)
		}
	}

	httpapi.Respond(w, r, http.StatusOK, generated.SecretReleasePage{Items: items, NextCursor: next})
}

// renewRelease releases one application, or returns nil when it is no longer outdated. Each has its own transaction, so
// one that cannot be released does not undo the others.
func (handler *Handler) renewRelease(
	ctx context.Context,
	workspace uuid.UUID,
	secret uuid.UUID,
	place place,
) (*generated.SecretRelease, error) {
	const serial = "SELECT pg_advisory_xact_lock(hashtextextended('secret-release:' || $1::text || $2::text, 0))"

	var created *generated.Release

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		// Parallel requests must not release the same application twice.
		if _, err := tx.Exec(ctx, serial, place.Application, place.Environment); err != nil {
			return fmt.Errorf("lock application: %w", err)
		}

		latest, err := findLatest(ctx, tx, workspace, secret)

		if err != nil {
			return err
		}

		found, err := readUsage(ctx, tx, workspace, secret, latest, &place, nil, 1)

		if err != nil || len(found) == 0 || !found[0].outdated(latest) {
			return err
		}

		state, err := assessUsage(ctx, tx, workspace, secret, latest, found[0])

		if err != nil {
			return err
		}

		if state == generated.SecretUsageStatePinned {
			return fault.Conflict("version_pinned", "Its configuration names an older version of the secret.")
		}

		release, err := Create(ctx, tx, workspace, generated.ReleaseCreate{
			ApplicationID: place.Application, EnvironmentID: place.Environment, Revision: &found[0].revision,
		}, nil)

		created = &release

		return err
	})

	item := &generated.SecretRelease{ApplicationID: place.Application, EnvironmentID: place.Environment}

	var refused *fault.Error

	if errors.As(err, &refused) && refused.Status < http.StatusInternalServerError {
		item.Code = &refused.Code
		item.Message = &refused.Message

		return item, nil
	}

	if err != nil || created == nil {
		return nil, err
	}

	item.Release = created

	return item, nil
}

// findLatest returns the newest version of a secret whose name the caller may read.
func findLatest(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	secret uuid.UUID,
) (int, error) {
	const statement = `
		SELECT scope_id, environment_id, latest_version FROM secrets WHERE workspace_id = $1 AND id = $2`

	var latest int

	request := access.Request{Workspace: workspace}
	row := source.QueryRow(ctx, statement, workspace, secret)
	err := row.Scan(&request.Scope, &request.Environment, &latest)

	if errors.Is(err, pgx.ErrNoRows) {
		return 0, fault.Missing("secret")
	}

	if err != nil {
		return 0, fmt.Errorf("read secret: %w", err)
	}

	held, err := access.Held(ctx, source, request)

	if err != nil {
		return 0, err
	}

	if !slices.Contains(held, access.SecretRead) {
		return 0, fault.Missing("secret")
	}

	return latest, nil
}

func (handler *Handler) listUsage(
	ctx context.Context,
	workspace uuid.UUID,
	secret uuid.UUID,
	latest int,
	cursor *string,
	limit int,
) ([]usage, *string, error) {
	after, err := httpapi.Position[place](cursor)

	if err != nil {
		return nil, nil, err
	}

	found, err := readUsage(ctx, handler.pool, workspace, secret, latest, nil, after, limit+1)

	if err != nil {
		return nil, nil, err
	}

	return httpapi.Paginate(found, limit, func(used usage) place {
		return used.place
	})
}

// readUsage reads the applications whose releases the caller may read, or only the one at a place.
func readUsage(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	secret uuid.UUID,
	latest int,
	only *place,
	after *place,
	limit int,
) ([]usage, error) {
	statement := `
		WITH places AS (
			SELECT DISTINCT r.application_id, r.environment_id
			FROM release_secrets used JOIN releases r ON r.id = used.release_id
			WHERE used.workspace_id = $1 AND used.secret_id = $2
		)
		SELECT p.application_id, p.environment_id, base.id, base.revision, base.deployed, held.version, newer.id
		FROM places p
		JOIN environments e ON e.id = p.environment_id AND e.archived_at IS NULL
		JOIN scopes s ON s.id = p.application_id AND s.archived_at IS NULL
		CROSS JOIN LATERAL (
			SELECT r.id, r.revision, t.active_release_id IS NOT NULL AS deployed
			FROM releases r LEFT JOIN targets t
				ON t.application_id = r.application_id AND t.environment_id = r.environment_id
			WHERE r.application_id = p.application_id AND r.environment_id = p.environment_id
				AND (t.active_release_id IS NULL OR r.id = t.active_release_id)
			ORDER BY r.id DESC LIMIT 1
		) AS base
		CROSS JOIN LATERAL (
			SELECT min(u.version) AS version FROM release_secrets u WHERE u.release_id = base.id AND u.secret_id = $2
		) AS held
		LEFT JOIN LATERAL (
			SELECT r.id FROM releases r
			WHERE r.application_id = p.application_id AND r.environment_id = p.environment_id AND r.id > base.id
				AND (SELECT min(u.version) FROM release_secrets u WHERE u.release_id = r.id AND u.secret_id = $2) = $3
			ORDER BY r.id DESC LIMIT 1
		) AS newer ON true
		WHERE held.version IS NOT NULL
			AND ($4::uuid IS NULL OR (p.application_id, p.environment_id) = ($4, $5::uuid))
			AND ($6::uuid IS NULL OR (p.application_id, p.environment_id) > ($6, $7::uuid))
			AND ` + access.ScopedClause(ctx, "p.application_id", "p.environment_id", 8) + `
		ORDER BY p.application_id, p.environment_id LIMIT $10`

	arguments := []any{workspace, secret, latest, nil, nil, nil, nil}

	if only != nil {
		arguments[3], arguments[4] = only.Application, only.Environment
	}

	if after != nil {
		arguments[5], arguments[6] = after.Application, after.Environment
	}

	arguments = append(arguments, access.Subject(ctx), access.Allowed(ctx, access.ReleaseRead), limit)

	rows, err := source.Query(ctx, statement, arguments...)

	if err != nil {
		return nil, fmt.Errorf("read secret usage: %w", err)
	}

	found, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (used usage, err error) {
		err = row.Scan(
			&used.Application, &used.Environment, &used.release, &used.revision, &used.deployed, &used.version,
			&used.pending,
		)

		return used, err
	})

	if err != nil {
		return nil, fmt.Errorf("read secret usage: %w", err)
	}

	return found, nil
}

// assessUsage resolves the configuration of an outdated application, because only that shows whether it names a version.
func assessUsage(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	secret uuid.UUID,
	latest int,
	used usage,
) (generated.SecretUsageState, error) {
	if used.version >= latest {
		return generated.SecretUsageStateCurrent, nil
	}

	if used.pending != nil {
		return generated.SecretUsageStateReleased, nil
	}

	resolved, err := configuration.ResolveRevision(
		ctx, source, workspace, used.Application, used.Environment, &used.revision,
	)

	var refused *fault.Error

	// A configuration that no longer resolves is reported when somebody tries to release it.
	if errors.As(err, &refused) && refused.Status < http.StatusInternalServerError {
		return generated.SecretUsageStateOutdated, nil
	}

	if err != nil {
		return "", err
	}

	for _, variable := range resolved.Result.Manifest.Variables {
		if variable.Secret != nil && variable.Secret.ID == secret.String() && variable.Secret.Version < latest {
			return generated.SecretUsageStatePinned, nil
		}
	}

	return generated.SecretUsageStateOutdated, nil
}
