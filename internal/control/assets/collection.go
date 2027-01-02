package assets

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/recoveries"
)

const (
	collectInterval = time.Hour

	storeLimit = 2 * time.Minute

	// batchSize bounds the rows that one transaction locks.
	batchSize = 200

	// needed is true for a release, r, that runs, is on its way, or could be returned to. The last ten deployments of a
	// target keep their releases whatever the rule says. A restart changes no release, so it does not count towards them.
	needed = `(
		EXISTS (SELECT 1 FROM targets t WHERE t.active_release_id = r.id)
		OR EXISTS (SELECT 1 FROM instances i WHERE i.desired_release_id = r.id AND i.removed_at IS NULL)
		OR EXISTS (SELECT 1 FROM instance_observations o JOIN instances i ON i.id = o.instance_id
			WHERE o.release_id = r.id AND i.removed_at IS NULL)
		OR EXISTS (SELECT 1 FROM operations o WHERE o.release_id = r.id AND o.state IN ('queued', 'leased'))
		OR EXISTS (SELECT 1 FROM deployments d WHERE (d.release_id = r.id OR d.previous_release_id = r.id)
			AND (d.finished_at IS NULL OR (SELECT count(*) FROM deployments n
				WHERE n.application_id = d.application_id AND n.environment_id = d.environment_id
					AND n.kind = 'release' AND n.id > d.id) < 10)))`

	// outdated is true for a release, r, that the rule gives up. The third and fourth parameters are its release limits.
	outdated = `(
		r.expired_at IS NULL AND ($3::int IS NOT NULL OR $4::int IS NOT NULL)
		AND EXISTS (SELECT 1 FROM release_assets u WHERE u.release_id = r.id)
		AND ($3::int IS NULL OR (SELECT count(*) FROM releases n WHERE n.application_id = r.application_id
			AND n.environment_id = r.environment_id AND n.id > r.id) >= $3::int)
		AND ($4::int IS NULL OR r.created_at < now() - make_interval(days => $4::int))
		AND NOT ` + needed + `)`

	// reached is true for a version, v, that something still uses.
	reached = `(` + held + ` OR EXISTS (` + using + `))`

	// using finds the releases, r, that keep a version, v.
	using = `
		SELECT 1 FROM release_assets u JOIN releases r ON r.id = u.release_id
		WHERE u.asset_id = v.asset_id AND u.version = v.version AND r.expired_at IS NULL`

	// held is true for a version, v, that something other than a release uses. A newer version counts as the newest only
	// once it is confirmed. Versions from live files are left out of that, because nobody chose to keep them. The second parameter is the oldest kept revision. An entry counts when it held the version at
	// that revision or later.
	held = `(
		v.source_instance_id IS NULL AND EXISTS (
			SELECT 1 FROM assets a WHERE a.id = v.asset_id AND a.archived_at IS NULL AND NOT EXISTS (
				SELECT 1 FROM asset_versions n
				WHERE n.asset_id = a.id AND n.version > v.version AND n.verification = 'confirmed'
					AND n.source_instance_id IS NULL))
		OR EXISTS (SELECT 1 FROM draft_changes c JOIN drafts d ON d.id = c.draft_id
			WHERE c.asset_id = v.asset_id AND c.asset_version = v.version AND d.state IN ('open', 'submitted'))
		OR EXISTS (SELECT 1 FROM entry_versions x
			WHERE x.asset_id = v.asset_id AND x.asset_version = v.version AND NOT EXISTS (
				SELECT 1 FROM entry_versions n
				WHERE n.entry_id = x.entry_id AND n.revision > x.revision AND n.revision <= $2::bigint)))`
)

// Run deletes unreachable content until the context ends. Several servers may run it at once.
func (handler *Handler) Run(ctx context.Context) {
	if !handler.shelf.Assigned() {
		return
	}

	var requests sync.WaitGroup

	requests.Go(func() { handler.followRequests(ctx) })

	requests.Go(func() { handler.followExaminations(ctx) })

	defer requests.Wait()

	ticker := time.NewTicker(collectInterval)

	defer ticker.Stop()

	for {
		if err := handler.CollectAssets(ctx); err != nil && ctx.Err() == nil {
			handler.logger.WarnContext(ctx, "Unused assets could not be collected.", "error", err)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (handler *Handler) discardObject(ctx context.Context, found object) error {
	limited, cancel := context.WithTimeout(ctx, storeLimit)

	defer cancel()

	place, err := handler.shelf.Find(limited, found.profile)

	if err != nil {
		return err
	}

	return place.Discard(limited, found.key)
}

// CollectAssets expires releases, marks what nothing reaches, and deletes what stayed unreachable for the grace period.
func (handler *Handler) CollectAssets(ctx context.Context) error {
	const statement = "SELECT DISTINCT workspace_id FROM asset_objects"

	workspaces, err := collect(ctx, handler.pool, pgx.RowTo[uuid.UUID], statement)

	if err != nil {
		return err
	}

	var failures []error

	for _, workspace := range workspaces {
		if err := handler.collectWorkspace(ctx, workspace); err != nil {
			failures = append(failures, fmt.Errorf("workspace %s: %w", workspace, err))
		}
	}

	return errors.Join(failures...)
}

func (handler *Handler) collectWorkspace(ctx context.Context, workspace uuid.UUID) error {
	rule, err := findRule(ctx, handler.pool, workspace)

	if err != nil {
		return err
	}

	err = handler.drain(ctx, func(tx pgx.Tx) (int, error) {
		return expireReleases(ctx, tx, workspace, rule)
	})

	if err != nil {
		return err
	}

	// Revisions are only ever added, so a value read now keeps more than it has to later, never less.
	oldest, err := findOldest(ctx, handler.pool, workspace, rule)

	if err != nil {
		return err
	}

	err = handler.drain(ctx, func(tx pgx.Tx) (int, error) {
		return markVersions(ctx, tx, workspace, oldest)
	})

	if err != nil {
		return err
	}

	err = handler.drain(ctx, func(tx pgx.Tx) (int, error) {
		return releaseVersions(ctx, tx, workspace, oldest, rule.GraceDays)
	})

	if err != nil {
		return err
	}

	err = handler.drain(ctx, func(tx pgx.Tx) (int, error) {
		return retireObjects(ctx, tx, workspace)
	})

	if err != nil {
		return err
	}

	return handler.deleteObjects(ctx, workspace)
}

// drain repeats a step in separate transactions until it finds less than a full batch.
func (handler *Handler) drain(ctx context.Context, step func(tx pgx.Tx) (int, error)) error {
	for {
		var count int

		err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
			count, err = step(tx)

			return err
		})

		if err != nil || count < batchSize {
			return err
		}
	}
}

// findOldest returns the oldest revision the rule keeps, or zero when it keeps every one.
func findOldest(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	rule generated.ContentRetention,
) (int64, error) {
	const statement = `
		SELECT coalesce(min(r.number), w.revision) FROM workspaces w
		LEFT JOIN revisions r ON r.workspace_id = w.id
			AND (r.number > w.revision - $2::int OR r.created_at > now() - make_interval(days => $3::int))
		WHERE w.id = $1 GROUP BY w.id`

	if rule.RevisionCount == nil && rule.RevisionDays == nil {
		return 0, nil
	}

	var oldest int64

	row := source.QueryRow(ctx, statement, workspace, rule.RevisionCount, rule.RevisionDays)

	if err := row.Scan(&oldest); err != nil {
		return 0, fmt.Errorf("read oldest kept revision: %w", err)
	}

	return oldest, nil
}

// expireReleases gives up releases that the rule does not keep. This step and the two after it lock rows first and
// decide in a second statement, because only a new snapshot includes what the previous holder of a lock committed.
func expireReleases(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	rule generated.ContentRetention,
) (int, error) {
	const lock = `
		SELECT r.id FROM releases r
		WHERE r.workspace_id = $1 AND ` + outdated + `
		ORDER BY r.id LIMIT $2 FOR UPDATE OF r SKIP LOCKED`

	const expire = `
		UPDATE releases r SET expired_at = now() WHERE r.id = ANY ($1) AND NOT ` + needed + `
		RETURNING r.id, r.application_id, r.environment_id`

	if rule.ReleaseCount == nil && rule.ReleaseDays == nil {
		return 0, nil
	}

	locked, err := collect(
		ctx, tx, pgx.RowTo[uuid.UUID], lock, workspace, batchSize, rule.ReleaseCount, rule.ReleaseDays,
	)

	if err != nil {
		return 0, err
	}

	scan := func(row pgx.CollectableRow) (audit.Record, error) {
		record := audit.Record{Workspace: workspace, Action: "release.expired", Kind: "release"}
		err := row.Scan(&record.Resource, &record.Scope, &record.Environment)

		return record, err
	}

	records, err := collect(ctx, tx, scan, expire, locked)

	if err != nil {
		return 0, err
	}

	return len(locked), writeRecords(ctx, tx, records)
}

// markVersions records which versions nothing reaches. It locks the rows before it decides, so that a reference
// committed meanwhile is seen, and it skips rows that another transaction holds so that it never waits for them. A
// publication locks versions in this order as well, so the two cannot deadlock.
func markVersions(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	oldest int64,
) (int, error) {
	const lock = `
		SELECT v.asset_id, v.version FROM asset_versions v
		WHERE v.workspace_id = $1 AND v.object_id IS NOT NULL
			AND (v.unreferenced_at IS NULL) <> ` + reached + `
		ORDER BY v.asset_id, v.version LIMIT $3 FOR UPDATE OF v SKIP LOCKED`

	const mark = `
		UPDATE asset_versions v SET unreferenced_at = CASE WHEN v.unreferenced_at IS NULL THEN now() END
		FROM unnest($3::uuid[], $4::int[]) AS locked (asset, version)
		WHERE v.workspace_id = $1 AND v.asset_id = locked.asset AND v.version = locked.version
			AND (v.unreferenced_at IS NULL) <> ` + reached

	var assets []uuid.UUID
	var versions []int

	_, err := collect(ctx, tx, func(row pgx.CollectableRow) (int, error) {
		var asset uuid.UUID
		var version int

		err := row.Scan(&asset, &version)

		assets = append(assets, asset)
		versions = append(versions, version)

		return version, err
	}, lock, workspace, oldest, batchSize)

	if err != nil || len(assets) == 0 {
		return 0, err
	}

	if _, err := tx.Exec(ctx, mark, workspace, oldest, assets, versions); err != nil {
		return 0, fmt.Errorf("mark unreferenced assets: %w", err)
	}

	return len(assets), nil
}

// releaseVersions separates versions from content they no longer deserve. The versions themselves stay as history.
func releaseVersions(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	oldest int64,
	grace int,
) (int, error) {
	const lock = `
		SELECT v.asset_id, v.version FROM asset_versions v
		WHERE v.workspace_id = $1 AND v.object_id IS NOT NULL
			AND v.unreferenced_at < now() - make_interval(days => $3::int) AND NOT ` + reached + `
		ORDER BY v.asset_id, v.version LIMIT $4 FOR UPDATE OF v SKIP LOCKED`

	const release = `
		UPDATE asset_versions v SET object_id = NULL
		FROM assets owner, unnest($3::uuid[], $4::int[]) AS locked (asset, version)
		WHERE v.workspace_id = $1 AND v.asset_id = locked.asset AND v.version = locked.version
			AND owner.id = v.asset_id AND NOT ` + reached + `
		RETURNING owner.id, owner.scope_id, owner.name, v.version, v.digest, v.size`

	var assets []uuid.UUID
	var versions []int

	_, err := collect(ctx, tx, func(row pgx.CollectableRow) (int, error) {
		var asset uuid.UUID
		var version int

		err := row.Scan(&asset, &version)

		assets = append(assets, asset)
		versions = append(versions, version)

		return version, err
	}, lock, workspace, oldest, grace, batchSize)

	if err != nil || len(assets) == 0 {
		return 0, err
	}

	scan := func(row pgx.CollectableRow) (audit.Record, error) {
		var name, digest string
		var version int
		var size int64

		record := audit.Record{Workspace: workspace, Action: "asset.collected", Kind: "asset"}
		err := row.Scan(&record.Resource, &record.Scope, &name, &version, &digest, &size)

		record.Details = map[string]any{"name": name, "version": version, "digest": digest, "size": size}

		return record, err
	}

	records, err := collect(ctx, tx, scan, release, workspace, oldest, assets, versions)

	if err != nil {
		return 0, err
	}

	return len(assets), writeRecords(ctx, tx, records)
}

func writeRecords(ctx context.Context, tx pgx.Tx, records []audit.Record) error {
	for _, record := range records {
		if err := audit.Write(ctx, tx, record); err != nil {
			return err
		}
	}

	return nil
}

// retireObjects stops new versions from using content that no version uses.
func retireObjects(ctx context.Context, tx pgx.Tx, workspace uuid.UUID) (int, error) {
	const lock = `
		SELECT o.id FROM asset_objects o
		WHERE o.workspace_id = $1 AND o.discarded_at IS NULL
			AND NOT EXISTS (SELECT 1 FROM asset_versions v WHERE v.object_id = o.id)
		ORDER BY o.id LIMIT $2 FOR UPDATE SKIP LOCKED`

	const retire = `
		UPDATE asset_objects o SET discarded_at = now()
		WHERE o.id = ANY ($1) AND NOT EXISTS (SELECT 1 FROM asset_versions v WHERE v.object_id = o.id)`

	locked, err := collect(ctx, tx, pgx.RowTo[uuid.UUID], lock, workspace, batchSize)

	if err != nil || len(locked) == 0 {
		return 0, err
	}

	if _, err := tx.Exec(ctx, retire, locked); err != nil {
		return 0, fmt.Errorf("retire asset objects: %w", err)
	}

	return len(locked), nil
}

// deleteObjects removes bytes before the row that remembers them, so a crash in between only repeats the deletion. While
// a backup of the control plane runs, its copy of the database may still refer to them, so they wait for the next pass.
func (handler *Handler) deleteObjects(ctx context.Context, workspace uuid.UUID) error {
	const list = `
		SELECT id, size, profile, key FROM asset_objects
		WHERE workspace_id = $1 AND discarded_at IS NOT NULL ORDER BY discarded_at`

	const remove = "DELETE FROM asset_objects WHERE id = $1 AND discarded_at IS NOT NULL"

	scan := func(row pgx.CollectableRow) (found object, err error) {
		err = row.Scan(&found.id, &found.size, &found.profile, &found.key)

		return found, err
	}

	discarded, err := collect(ctx, handler.pool, scan, list, workspace)

	if err != nil {
		return err
	}

	// The order matters: a backup that begins after this question already sees the objects as discarded.
	held, err := recoveries.Holds(ctx, handler.pool)

	if err != nil || held {
		return err
	}

	var failures []error

	for _, found := range discarded {
		if err := handler.discardObject(ctx, found); err != nil {
			failures = append(failures, err)

			continue
		}

		if _, err := handler.pool.Exec(ctx, remove, found.id); err != nil {
			failures = append(failures, fmt.Errorf("remove asset object: %w", err))
		}
	}

	return errors.Join(failures...)
}
