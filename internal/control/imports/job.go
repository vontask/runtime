package imports

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/transfers"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	retryFloor = 2 * time.Second

	retryCeiling = time.Minute
)

// errLost means that the import has ended or that another server has taken it over.
var errLost = errors.New("the import belongs to somebody else")

// job is one import that this server works on.
type job struct {
	handler *Handler

	id uuid.UUID

	workspace uuid.UUID

	profile string

	commit string

	label *string

	trial bool

	scopes []uuid.UUID

	state string

	author access.Principal

	attempt int64

	// overdue means that the import has made no progress for too long and waits for no transfer.
	overdue bool

	store asset.Store
}

// claim takes over an import that nobody works on, or returns nil.
func (handler *Handler) claim(ctx context.Context) (*job, error) {
	const statement = `
		UPDATE asset_imports i SET attempt = attempt + 1, claimed_until = clock_timestamp() + $1::interval
		WHERE id = (
			SELECT id FROM asset_imports
			WHERE finished_at IS NULL AND (claimed_until IS NULL OR claimed_until < clock_timestamp())
				AND (retry_at IS NULL OR retry_at <= now())
			ORDER BY created_at LIMIT 1 FOR UPDATE SKIP LOCKED
		)
		RETURNING id, workspace_id, profile, commit_id, label, trial, scopes, state, attempt, author_kind, author_id,
			author_name, owner_id, owner_name, expires_at <= now() AND NOT EXISTS (
				SELECT 1 FROM asset_import_entries e JOIN transfers t ON t.id = e.transfer_id
				WHERE e.import_id = i.id AND t.finished_at IS NULL)`

	var owner *uuid.UUID
	var name *string

	found := &job{handler: handler}

	err := handler.pool.QueryRow(ctx, statement, protocol.LeaseDuration).Scan(
		&found.id, &found.workspace, &found.profile, &found.commit, &found.label, &found.trial, &found.scopes,
		&found.state, &found.attempt, &found.author.Kind, &found.author.ID, &found.author.Name, &owner, &name,
		&found.overdue,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("claim import: %w", err)
	}

	found.author.Owner, found.author.OwnerName = value(owner), value(name)
	found.author = restoreImportAuthor(found.author, found.workspace)

	return found, nil
}

// restoreImportAuthor fills the context fields that an import row does not store.
func restoreImportAuthor(author access.Principal, workspace uuid.UUID) access.Principal {
	if author.Kind == access.KindToken || author.Kind == access.KindPlugin {
		author.Workspace = workspace
	}

	if author.Kind == access.KindPlugin {
		author.Activation = author.ID
	}

	return author
}

// run works in the name of the author for as long as the claim holds.
func (job *job) run(ctx context.Context) {
	logger := job.handler.logger.With("import", job.id)
	kept, stop := job.keep(access.Attach(ctx, job.author))
	err := job.work(kept)

	stop()

	if err == nil || errors.Is(err, errLost) || errors.Is(context.Cause(kept), errLost) {
		return
	}

	// The work may have been interrupted. A claim that cannot be released lapses.
	limited, cancel := context.WithTimeout(context.WithoutCancel(ctx), protocol.RenewInterval)

	defer cancel()

	if isRefused(err) {
		if err = job.end(limited, stateCancelled, codeForbidden); err == nil || errors.Is(err, errLost) {
			return
		}
	}

	if ctx.Err() == nil && !isCode(err, "transfer_paused") {
		logger.WarnContext(ctx, "An import has to wait.", "error", err)
	}

	if err := job.release(limited, err, ctx.Err() != nil); err != nil {
		logger.WarnContext(ctx, "The claim on an import could not be released.", "error", err)
	}
}

// keep renews the claim until the caller stops it, and ends the returned context when the claim is lost.
func (job *job) keep(ctx context.Context) (context.Context, func()) {
	kept, cancel := context.WithCancelCause(ctx)
	until := time.Now().Add(protocol.LeaseDuration)

	var renewing sync.WaitGroup

	renewing.Go(func() {
		ticker := time.NewTicker(protocol.RenewInterval)

		defer ticker.Stop()

		for {
			select {
			case <-kept.Done():
				return
			case <-ticker.C:
			}

			next := time.Now().Add(protocol.LeaseDuration)
			limited, stop := context.WithTimeout(kept, protocol.RenewInterval)
			err := job.renew(limited)

			stop()

			if err == nil {
				until = next

				continue
			}

			if isRefused(err) {
				err = errors.Join(job.end(kept, stateCancelled, codeForbidden), errLost)
			}

			if errors.Is(err, errLost) || time.Now().Add(protocol.RenewInterval).After(until) {
				cancel(errLost)

				return
			}
		}
	})

	return kept, func() {
		cancel(nil)

		renewing.Wait()
	}
}

func (job *job) renew(ctx context.Context) error {
	const statement = "UPDATE asset_imports SET claimed_until = clock_timestamp() + $2::interval WHERE id = $1"

	return job.change(ctx, func(tx pgx.Tx) error {
		if err := job.permit(ctx, tx); err != nil {
			return err
		}

		_, err := tx.Exec(ctx, statement, job.id, protocol.LeaseDuration)

		return err
	})
}

// permit repeats the check that began the import, because a grant or the author's token may have ended.
func (job *job) permit(ctx context.Context, source database.Source) error {
	statement := `
		SELECT ($1 <> 'token' OR EXISTS (
				SELECT 1 FROM tokens WHERE id = $3 AND revoked_at IS NULL
					AND (expires_at IS NULL OR expires_at > now())))
			AND NOT EXISTS (SELECT 1 FROM unnest($2::uuid[]) AS place (id)
				WHERE NOT ` + access.ScopedClause(ctx, "place.id", "NULL::uuid", 3) + `)`

	var allowed bool

	roles := access.Allowed(ctx, access.ConfigWrite)
	err := source.QueryRow(ctx, statement, job.author.Kind, job.scopes, job.author.ID, roles).Scan(&allowed)

	if err != nil {
		return fmt.Errorf("read permission of import: %w", err)
	}

	if !allowed {
		return fault.Forbidden("The author of this import may no longer publish its assets.")
	}

	return nil
}

// change runs in a transaction that holds the import, and fails once the claim has been lost.
func (job *job) change(ctx context.Context, work func(tx pgx.Tx) error) error {
	const statement = "SELECT 1 FROM asset_imports WHERE id = $1 AND attempt = $2 AND finished_at IS NULL FOR UPDATE"

	return database.Transact(ctx, job.handler.pool, func(tx pgx.Tx) error {
		var held int

		err := tx.QueryRow(ctx, statement, job.id, job.attempt).Scan(&held)

		if errors.Is(err, pgx.ErrNoRows) {
			return errLost
		}

		if err != nil {
			return fmt.Errorf("lock import: %w", err)
		}

		return work(tx)
	})
}

// advance is a change that counts as progress.
func (job *job) advance(ctx context.Context, work func(tx pgx.Tx) error) error {
	const statement = `
		UPDATE asset_imports SET expires_at = now() + $2::interval, failures = 0, reason = NULL WHERE id = $1`

	return job.change(ctx, func(tx pgx.Tx) error {
		if err := work(tx); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, statement, job.id, job.handler.core.Lifetime()); err != nil {
			return fmt.Errorf("extend import: %w", err)
		}

		return nil
	})
}

// release lets any server continue, at once after an interruption and otherwise after a delay. The delay does not grow
// when this server lacks the storage, or it would hold up another server that has it.
func (job *job) release(ctx context.Context, cause error, interrupted bool) error {
	const read = "SELECT failures FROM asset_imports WHERE id = $1"

	const statement = `
		UPDATE asset_imports SET claimed_until = NULL, reason = nullif($2, ''), retry_at = now() + $3::interval,
			failures = failures + $4
		WHERE id = $1`

	return job.change(ctx, func(tx pgx.Tx) error {
		var failures int

		if err := tx.QueryRow(ctx, read, job.id).Scan(&failures); err != nil {
			return fmt.Errorf("read failures of import: %w", err)
		}

		var delay time.Duration
		var reason string
		var added int

		if !interrupted {
			if isCode(cause, "storage_missing") {
				failures = 0
			} else {
				added = 1
			}

			delay = min(retryFloor<<min(failures, 10), retryCeiling)
			delay = delay/2 + rand.N(delay)
			reason = explain(cause)
		}

		_, err := tx.Exec(ctx, statement, job.id, reason, delay, added)

		return err
	})
}

// explain turns an error into a code that is safe to show.
func explain(err error) string {
	var known *fault.Error

	if errors.As(err, &known) {
		return known.Code
	}

	code, _ := asset.Explain(err, "s3:GetObject")

	return code
}

// work continues the import wherever it stands. It returns nil once the import has ended.
func (job *job) work(ctx context.Context) error {
	if err := job.permit(ctx, job.handler.pool); err != nil {
		return err
	}

	if job.overdue {
		return job.end(ctx, stateFailed, codeExpired)
	}

	place, err := job.handler.shelf.Find(ctx, job.workspace, job.profile)

	if err != nil {
		return err
	}

	job.store = place

	if job.state == stateSurveying {
		if ended, err := job.survey(ctx); err != nil || ended {
			return err
		}
	}

	return job.fetch(ctx)
}

// end stops whatever is left of the import.
func (job *job) end(ctx context.Context, state string, code string) error {
	// Nobody asked for this, so the system did it.
	ctx = access.Attach(ctx, access.System)

	return job.change(ctx, func(tx pgx.Tx) error {
		return job.handler.conclude(ctx, tx, summary{
			id: job.id, workspace: job.workspace, profile: job.profile, commit: job.commit, trial: job.trial,
			scopes: job.scopes, state: state, code: code,
		})
	})
}

// summary describes how an import ends.
type summary struct {
	id uuid.UUID

	workspace uuid.UUID

	profile string

	commit string

	trial bool

	scopes []uuid.UUID

	state string

	code string
}

// conclude ends an import that the transaction has locked, with everything of it that is unfinished.
func (handler *Handler) conclude(ctx context.Context, tx pgx.Tx, ending summary) error {
	const open = `
		SELECT position, transfer_id FROM asset_import_entries
		WHERE import_id = $1 AND state = 'running' AND transfer_id IS NOT NULL ORDER BY transfer_id`

	const stop = `
		UPDATE asset_import_entries SET state = 'cancelled'
		WHERE import_id = $1 AND (state IN ('pending', 'running') OR (state = 'ready' AND NOT $2))`

	const finish = `
		UPDATE asset_imports SET state = $2, code = nullif($3, ''), reason = NULL, claimed_until = NULL,
			retry_at = NULL, finished_at = now()
		WHERE id = $1`

	const count = `
		SELECT count(*) FILTER (WHERE state <> 'expanded'), count(*) FILTER (WHERE state = 'published'),
			count(*) FILTER (WHERE state = 'blocked')
		FROM asset_import_entries WHERE import_id = $1`

	type working struct {
		position int
		transfer uuid.UUID
	}

	rows, err := tx.Query(ctx, open, ending.id)

	if err != nil {
		return fmt.Errorf("read transfers of import: %w", err)
	}

	unfinished, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (working, error) {
		var found working

		err := row.Scan(&found.position, &found.transfer)

		return found, err
	})

	if err != nil {
		return fmt.Errorf("read transfers of import: %w", err)
	}

	for _, item := range unfinished {
		transfer, err := transfers.Lock(ctx, tx, ending.workspace, item.transfer)

		if err != nil {
			return err
		}

		if transfer.Succeeded() {
			if err := handler.credit(ctx, tx, ending.id, item.position, transfer); err != nil {
				return err
			}

			continue
		}

		if !transfer.Ended() {
			if err := transfers.Cancel(ctx, tx, transfer); err != nil {
				return err
			}
		}
	}

	if _, err := tx.Exec(ctx, stop, ending.id, ending.trial); err != nil {
		return fmt.Errorf("end entries of import: %w", err)
	}

	if _, err := tx.Exec(ctx, finish, ending.id, ending.state, ending.code); err != nil {
		return fmt.Errorf("end import: %w", err)
	}

	var files, published, blocked int

	if err := tx.QueryRow(ctx, count, ending.id).Scan(&files, &published, &blocked); err != nil {
		return fmt.Errorf("count entries of import: %w", err)
	}

	record := ending.describe("import.completed")

	record.Details["files"], record.Details["published"], record.Details["blocked"] = files, published, blocked

	switch ending.state {
	case stateCancelled:
		record.Action = "import.cancelled"

		if ending.code != "" {
			record.Outcome, record.Code = audit.Denied, ending.code
		}
	case stateFailed:
		record.Outcome, record.Code = audit.Failed, ending.code
	case stateIncomplete:
		record.Outcome, record.Code = audit.Failed, "files_blocked"
	}

	return audit.Write(ctx, tx, record)
}

// describe leaves out the names of files, because its readers may not see every scope.
func (summary summary) describe(action string) audit.Record {
	record := audit.Record{
		Workspace: summary.workspace, Action: action, Kind: "import", Resource: summary.id,
		Details: map[string]any{"profile": summary.profile, "commit": summary.commit, "dryRun": summary.trial},
	}

	if len(summary.scopes) == 1 {
		record.Scope = summary.scopes[0]
	}

	return record
}
