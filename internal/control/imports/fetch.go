package imports

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/assets"
	"github.com/vontask/runtime/internal/control/storage"
	"github.com/vontask/runtime/internal/control/transfers"
)

const (
	fetchBatch = 64

	fetchWorkers = 4

	// tolerance is how many files in a row may fail for now before the others wait as well.
	tolerance = 8
)

// entry is one file or directory of an import.
type entry struct {
	position int

	scope uuid.UUID

	path string

	name string

	digest string

	directory bool

	legacy bool

	size *int64

	state string

	code string

	transfer *uuid.UUID

	progress []byte

	format *string

	offset *int64
}

func (entry *entry) key() string {
	return locate(entry.digest, entry.directory, entry.legacy)
}

func (job *job) list(ctx context.Context, states []string, after int, limit int) ([]*entry, error) {
	const statement = `
		SELECT position, scope_id, path, name, md5, directory, legacy, size, state, transfer_id, progress,
			progress_format, progress_offset
		FROM asset_import_entries WHERE import_id = $1 AND state = ANY ($2) AND position > $3
		ORDER BY position LIMIT $4`

	rows, err := job.handler.pool.Query(ctx, statement, job.id, states, after, limit)

	if err != nil {
		return nil, fmt.Errorf("list entries of import: %w", err)
	}

	found, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*entry, error) {
		var found entry

		err := row.Scan(
			&found.position, &found.scope, &found.path, &found.name, &found.digest, &found.directory, &found.legacy,
			&found.size, &found.state, &found.transfer, &found.progress, &found.format, &found.offset,
		)

		return &found, err
	})

	if err != nil {
		return nil, fmt.Errorf("list entries of import: %w", err)
	}

	return found, nil
}

// round is one pass over the files that are left.
type round struct {
	mutex sync.Mutex

	// active holds the objects being read, so that a file with the same content can use the result.
	active map[string]bool

	progressed bool

	remaining bool

	failures int

	err error
}

// admit reports whether a file may start, and the caller calls settle afterwards.
func (round *round) admit(key string) bool {
	round.mutex.Lock()

	defer round.mutex.Unlock()

	if round.active[key] {
		round.remaining = true

		return false
	}

	round.active[key] = true

	return true
}

func (round *round) settle(key string, err error) {
	round.mutex.Lock()

	defer round.mutex.Unlock()

	delete(round.active, key)

	if err == nil {
		round.progressed, round.failures = true, 0

		return
	}

	round.remaining = true

	// A transfer that a person paused says nothing about the storage.
	if !isCode(err, "transfer_paused") {
		round.failures++
		round.err = err

		return
	}

	if round.err == nil {
		round.err = err
	}
}

func (round *round) exhausted() bool {
	round.mutex.Lock()

	defer round.mutex.Unlock()

	if round.failures < tolerance {
		return false
	}

	round.remaining = true

	return true
}

// fetch passes over the files until each is published or blocked, or until none of them can continue for now.
func (job *job) fetch(ctx context.Context) error {
	for {
		pass, err := job.pass(ctx)

		if err != nil {
			return err
		}

		if err := ctx.Err(); err != nil {
			return err
		}

		if isRefused(pass.err) {
			return pass.err
		}

		if !pass.remaining {
			return job.finish(ctx)
		}

		if !pass.progressed {
			return pass.err
		}
	}
}

func (job *job) pass(ctx context.Context) (*round, error) {
	var working sync.WaitGroup

	defer working.Wait()

	pass := &round{active: map[string]bool{}}
	places := make(chan struct{}, fetchWorkers)
	after := 0

	for {
		batch, err := job.list(ctx, []string{entryReady, entryRunning}, after, fetchBatch)

		if err != nil {
			return nil, err
		}

		for _, item := range batch {
			after = item.position
			places <- struct{}{}

			if ctx.Err() != nil || pass.exhausted() {
				working.Wait()

				return pass, nil
			}

			key := item.key()

			if !pass.admit(key) {
				<-places

				continue
			}

			working.Go(func() {
				defer func() { <-places }()

				pass.settle(key, job.carry(ctx, item))
			})
		}

		if len(batch) < fetchBatch {
			working.Wait()

			return pass, nil
		}
	}
}

// carry publishes one file or records why it cannot be. An error means that it is left for later.
func (job *job) carry(ctx context.Context, item *entry) error {
	arrival := assets.Arrival{
		Workspace: job.workspace, Scope: item.scope, Name: item.name, Label: job.label, Size: value(item.size),
		Path: item.path, Source: job.profile + "\n" + item.key(),
	}

	if item.transfer == nil {
		if done, err := job.begin(ctx, item, arrival); err != nil || done {
			return err
		}
	}

	transfer, err := job.handler.core.Draw(ctx, job.workspace, *item.transfer, &origin{
		job: job, entry: item, arrival: arrival,
	})

	if err != nil {
		return err
	}

	if transfer.Succeeded() {
		return job.advance(ctx, func(tx pgx.Tx) error {
			return job.handler.credit(ctx, tx, job.id, item.position, transfer)
		})
	}

	// Losing the permission ends the whole import, while a person may cancel a single transfer.
	if err := job.permit(ctx, job.handler.pool); err != nil {
		return err
	}

	code := "transfer_" + transfer.State

	if transfer.Code != nil && transfer.State == stateFailed {
		code = *transfer.Code
	}

	return job.block(ctx, item, code)
}

// begin publishes content that the workspace already holds, or records a transfer. It reports whether it is done.
func (job *job) begin(ctx context.Context, item *entry, arrival assets.Arrival) (bool, error) {
	const known = `
		SELECT digest, converted FROM asset_origins
		WHERE workspace_id = $1 AND profile = $2 AND key = $3 AND size = $4`

	const reuse = `
		UPDATE asset_import_entries SET state = 'published', stored = true, converted = $3, asset_id = $4, version = $5
		WHERE import_id = $1 AND position = $2`

	const start = `
		UPDATE asset_import_entries SET state = 'running', stored = false, transfer_id = $3
		WHERE import_id = $1 AND position = $2`

	place, err := job.handler.content.PlaceArrival(ctx)

	if err != nil {
		return false, err
	}

	done := false

	err = job.advance(ctx, func(tx pgx.Tx) error {
		var digest string
		var converted bool

		if err := job.permit(ctx, tx); err != nil {
			return err
		}

		err := tx.QueryRow(ctx, known, job.workspace, job.profile, item.key(), item.size).Scan(&digest, &converted)

		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("read origin: %w", err)
		}

		if err == nil {
			published, held, err := job.handler.content.ReuseArrival(ctx, tx, arrival, digest)

			if err != nil {
				return err
			}

			if held {
				done = true

				_, err := tx.Exec(ctx, reuse, job.id, item.position, converted, published.Asset, published.Version)

				return err
			}
		}

		id, err := job.handler.content.BeginArrival(ctx, tx, place, arrival)

		if err != nil {
			return err
		}

		item.transfer = &id

		_, err = tx.Exec(ctx, start, job.id, item.position, id)

		return err
	})

	if isCode(err, "transfer_too_large") {
		return true, job.block(ctx, item, codeLarge)
	}

	return done, err
}

// credit records what a transfer has published, and where its content came from.
func (handler *Handler) credit(
	ctx context.Context,
	tx pgx.Tx,
	id uuid.UUID,
	position int,
	transfer *transfers.Transfer,
) error {
	const record = `
		UPDATE asset_import_entries SET state = 'published', asset_id = $3, version = $4, progress = NULL
		WHERE import_id = $1 AND position = $2
		RETURNING md5, legacy, converted, (SELECT profile FROM asset_imports WHERE id = $1)`

	const remember = `
		INSERT INTO asset_origins (workspace_id, profile, key, size, digest, converted) VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (workspace_id, profile, key)
			DO UPDATE SET size = excluded.size, digest = excluded.digest, converted = excluded.converted`

	published, err := handler.content.SettleArrival(ctx, tx, transfer)

	if err != nil {
		return err
	}

	var digest, profile string
	var legacy, converted bool

	err = tx.QueryRow(ctx, record, id, position, published.Asset, published.Version).
		Scan(&digest, &legacy, &converted, &profile)

	if err != nil {
		return fmt.Errorf("record asset of import: %w", err)
	}

	_, err = tx.Exec(
		ctx, remember, transfer.Workspace, profile, locate(digest, false, legacy), transfer.Size, transfer.Digest,
		converted,
	)

	if err != nil {
		return fmt.Errorf("record origin: %w", err)
	}

	return nil
}

// origin reads one object of DVC for a transfer, and compares it with its pointer.
type origin struct {
	job *job

	entry *entry

	arrival assets.Arrival

	digest *digest
}

func (origin *origin) Open(ctx context.Context, offset int64) (io.ReadCloser, error) {
	body, err := origin.job.store.Open(ctx, origin.entry.key(), offset)

	if errors.Is(err, asset.ErrMissing) {
		return nil, transfers.CodeMissing
	}

	if err != nil {
		code, message := asset.Explain(err, "s3:GetObject")

		return nil, storage.Unavailable(code, message, err)
	}

	return body, nil
}

func (origin *origin) Write(content []byte) (int, error) {
	return origin.digest.Write(content)
}

// Resume goes back to the last part that was recorded.
func (origin *origin) Resume(offset int64) bool {
	item := origin.entry

	if offset == 0 {
		origin.digest = newDigest(item.legacy)

		return true
	}

	if value(item.offset) != offset {
		return false
	}

	origin.digest = restore(item.legacy, item.progress, value(item.format), offset)

	return origin.digest != nil
}

func (origin *origin) Save(ctx context.Context, tx pgx.Tx, offset int64) error {
	const statement = `
		UPDATE asset_import_entries SET progress = $3, progress_format = $4, progress_offset = $5
		WHERE import_id = $1 AND position = $2`

	state, format, err := origin.digest.save()

	if err != nil {
		return err
	}

	item := origin.entry

	if _, err := tx.Exec(ctx, statement, origin.job.id, item.position, state, format, offset); err != nil {
		return fmt.Errorf("record digest of import: %w", err)
	}

	item.progress, item.format, item.offset = state, &format, &offset

	return nil
}

func (origin *origin) Judge(ctx context.Context, tx pgx.Tx, _ string) error {
	const statement = "UPDATE asset_import_entries SET converted = $3 WHERE import_id = $1 AND position = $2"

	equal, converted := origin.digest.matches(origin.entry.digest)

	if !equal {
		return transfers.CodeMismatch
	}

	if _, err := tx.Exec(ctx, statement, origin.job.id, origin.entry.position, converted); err != nil {
		return fmt.Errorf("record comparison: %w", err)
	}

	return origin.job.handler.content.AcceptArrival(ctx, tx, *origin.entry.transfer, origin.arrival)
}
