package imports

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/transfers"
)

const (
	surveyBatch = 200

	surveyWorkers = 8
)

// finding is what the storage said about one file.
type finding struct {
	entry *entry

	size int64

	code string

	err error
}

// survey finds every object and reads every directory before anything is published. It reports whether that ended the
// import.
func (job *job) survey(ctx context.Context) (bool, error) {
	const proceed = "UPDATE asset_imports SET state = 'running' WHERE id = $1"

	for {
		batch, err := job.list(ctx, []string{entryPending}, 0, surveyBatch)

		if err != nil {
			return false, err
		}

		if len(batch) == 0 {
			break
		}

		if err := job.examine(ctx, batch); err != nil {
			return false, err
		}

		for _, item := range batch {
			if !item.directory {
				continue
			}

			if ended, err := job.expand(ctx, item); err != nil || ended {
				return ended, err
			}
		}
	}

	err := job.advance(ctx, func(tx pgx.Tx) error {
		if err := job.compare(ctx, tx); err != nil {
			return err
		}

		_, err := tx.Exec(ctx, proceed, job.id)

		return err
	})

	if err != nil || !job.trial {
		return false, err
	}

	return true, job.finish(ctx)
}

// examine measures the files of a batch, and keeps what it found even if the storage fails for some of them.
func (job *job) examine(ctx context.Context, batch []*entry) error {
	var waiting sync.WaitGroup

	queue := make(chan *finding)
	found := make([]*finding, 0, len(batch))

	for _, item := range batch {
		if !item.directory {
			found = append(found, &finding{entry: item})
		}
	}

	if len(found) == 0 {
		return nil
	}

	for range min(surveyWorkers, len(found)) {
		waiting.Go(func() {
			for next := range queue {
				job.measure(ctx, next)
			}
		})
	}

	for _, next := range found {
		queue <- next
	}

	close(queue)

	waiting.Wait()

	return job.report(ctx, found)
}

func (job *job) measure(ctx context.Context, found *finding) {
	item := found.entry
	size, err := job.store.Measure(ctx, item.key())

	switch {
	case errors.Is(err, asset.ErrMissing):
		found.code = string(transfers.CodeMissing)
	case err != nil:
		found.err = fmt.Errorf("measure object: %w", err)
	case item.size != nil && *item.size != size:
		found.code = string(transfers.CodeMismatch)
	case size == 0:
		found.code = codeEmpty
	case !job.handler.content.FitsArrival(size):
		found.size, found.code = size, codeLarge
	default:
		found.size = size
	}
}

func (job *job) report(ctx context.Context, found []*finding) error {
	const record = `
		UPDATE asset_import_entries e SET state = CASE WHEN f.code = '' THEN 'ready' ELSE 'blocked' END,
			code = nullif(f.code, ''), size = coalesce(nullif(f.size, 0), e.size),
			stored = f.code = '' AND EXISTS (
				SELECT 1 FROM asset_origins o JOIN asset_objects c
					ON c.workspace_id = o.workspace_id AND c.digest = o.digest
				WHERE o.workspace_id = e.workspace_id AND o.profile = $5 AND o.key = f.key AND o.size = f.size
					AND c.discarded_at IS NULL)
		FROM unnest($2::int[], $3::text[], $4::bigint[], $6::text[]) AS f (position, code, size, key)
		WHERE e.import_id = $1 AND e.position = f.position AND e.state = 'pending'`

	var failures []error
	var positions []int
	var codes, keys []string
	var sizes []int64

	for _, item := range found {
		if item.err != nil {
			failures = append(failures, item.err)

			continue
		}

		positions = append(positions, item.entry.position)
		codes = append(codes, item.code)
		sizes = append(sizes, item.size)
		keys = append(keys, item.entry.key())
	}

	if len(positions) > 0 {
		err := job.advance(ctx, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, record, job.id, positions, codes, sizes, job.profile, keys)

			return err
		})

		if err != nil {
			return fmt.Errorf("record findings: %w", err)
		}
	}

	if len(failures) > 0 {
		return failures[0]
	}

	return nil
}

// expand replaces a directory by its files, and reports whether what it says ended the import.
func (job *job) expand(ctx context.Context, item *entry) (bool, error) {
	const place = "SELECT max(position), count(*) FROM asset_import_entries WHERE import_id = $1"

	const expanded = `
		UPDATE asset_import_entries SET state = 'expanded' WHERE import_id = $1 AND position = $2 AND state = 'pending'`

	members, err := unfold(ctx, job.store, item.digest, item.legacy, job.handler.entries)

	var rejection transfers.Rejection

	switch {
	case errors.Is(err, errUnsafe):
		return true, job.condemn(ctx, item, codeUnsafe)
	case errors.Is(err, errCrowded):
		return true, job.condemn(ctx, item, codeCrowded)
	case errors.As(err, &rejection):
		return false, job.block(ctx, item, string(rejection))
	case err != nil:
		return false, err
	}

	names := map[string]int{}

	for _, next := range members {
		names[title(item.name+"/"+next.Path, false)]++
	}

	crowded := false

	err = job.advance(ctx, func(tx pgx.Tx) error {
		var last, count int

		if err := tx.QueryRow(ctx, place, job.id).Scan(&last, &count); err != nil {
			return fmt.Errorf("count entries of import: %w", err)
		}

		if crowded = count+len(members) > job.handler.entries; crowded {
			return nil
		}

		if _, err := tx.Exec(ctx, expanded, job.id, item.position); err != nil {
			return fmt.Errorf("expand directory: %w", err)
		}

		added := make([]*entry, len(members))

		for index, next := range members {
			name := title(item.name+"/"+next.Path, false)

			if names[name] > 1 {
				name = title(item.name+"/"+next.Path, true)
			}

			added[index] = &entry{
				position: last + index + 1, scope: item.scope, path: item.path + "/" + next.Path, name: name,
				digest: next.Digest, legacy: item.legacy, state: entryPending,
			}
		}

		return insert(ctx, tx, job.workspace, job.id, added)
	})

	if err == nil && crowded {
		return true, job.condemn(ctx, item, codeCrowded)
	}

	return false, err
}

// condemn ends an import because of what a directory says, before anything of it was published.
func (job *job) condemn(ctx context.Context, item *entry, code string) error {
	return errors.Join(job.block(ctx, item, code), job.end(ctx, stateFailed, code))
}

// compare blocks files of different content that would become versions of one asset, since their order says nothing.
func (job *job) compare(ctx context.Context, tx pgx.Tx) error {
	const statement = `
		UPDATE asset_import_entries e SET state = 'blocked', code = $2
		WHERE e.import_id = $1 AND e.state = 'ready' AND EXISTS (
			SELECT 1 FROM asset_import_entries o
			WHERE o.import_id = e.import_id AND o.scope_id = e.scope_id AND o.name = e.name AND NOT o.directory
				AND (o.md5 IS DISTINCT FROM e.md5 OR o.legacy <> e.legacy))`

	if _, err := tx.Exec(ctx, statement, job.id, codeConflict); err != nil {
		return fmt.Errorf("compare names of import: %w", err)
	}

	return nil
}

// finish ends an import of which nothing is left to do.
func (job *job) finish(ctx context.Context) error {
	const statement = `
		SELECT EXISTS (SELECT 1 FROM asset_import_entries WHERE import_id = $1 AND state IN ('blocked', 'cancelled'))`

	return job.change(ctx, func(tx pgx.Tx) error {
		var blocked bool

		if err := tx.QueryRow(ctx, statement, job.id).Scan(&blocked); err != nil {
			return fmt.Errorf("read outcome of import: %w", err)
		}

		state := stateSucceeded

		if blocked {
			state = stateIncomplete
		}

		return job.handler.conclude(ctx, tx, summary{
			id: job.id, workspace: job.workspace, profile: job.profile, commit: job.commit, trial: job.trial,
			scopes: job.scopes, state: state,
		})
	})
}

// block records why an entry cannot be imported.
func (job *job) block(ctx context.Context, item *entry, code string) error {
	const statement = `
		UPDATE asset_import_entries SET state = 'blocked', code = $3, progress = NULL
		WHERE import_id = $1 AND position = $2`

	return job.advance(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, statement, job.id, item.position, code); err != nil {
			return fmt.Errorf("block entry of import: %w", err)
		}

		return nil
	})
}

// insert adds entries in bulk.
func insert(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID, added []*entry) error {
	columns := []string{
		"import_id", "position", "workspace_id", "scope_id", "path", "name", "md5", "directory", "legacy", "size",
		"state", "code",
	}

	_, err := tx.CopyFrom(ctx, pgx.Identifier{"asset_import_entries"}, columns, pgx.CopyFromSlice(
		len(added), func(index int) ([]any, error) {
			item := added[index]

			return []any{
				id, item.position, workspace, item.scope, item.path, item.name, optional(item.digest), item.directory,
				item.legacy, item.size, item.state, optional(item.code),
			}, nil
		},
	))

	if err != nil {
		return fmt.Errorf("add entries of import: %w", err)
	}

	return nil
}
