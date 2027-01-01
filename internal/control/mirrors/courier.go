package mirrors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/events"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/mirrors/remote"
	"github.com/vontask/runtime/internal/control/secrets"
)

const (
	defaultPollInterval = 2 * time.Second

	// workers bounds how many slow repositories can hold back the others.
	workers = 4

	leaseTime = 2 * time.Minute

	// transferTimeout bounds one conversation with a host.
	transferTimeout = 10 * time.Minute

	// checkInterval is how often a mirror without new revisions is compared with its repository.
	checkInterval = 15 * time.Minute

	retryDelay = 30 * time.Second

	retryCeiling = time.Hour

	// noticeAttempts is how many failures in a row are recorded, so one lost connection is not.
	noticeAttempts = 3

	// batchRevisions and batchBytes end a push, so that a long history makes visible progress.
	batchRevisions = 100
	batchBytes     = 64 << 20

	// contentLimit is the size in KiB up to which files are downloaded with the newest commit. Only mirror.json is read.
	contentLimit = 4

	codeInternal = "internal_error"
	codeFormat   = "format_unsupported"
)

// errLost means that another server has the mirror now, or that somebody changed it.
var errLost = errors.New("the mirror is no longer leased")

// job is a mirror with what reaching its repository needs.
type job struct {
	id uuid.UUID

	workspace uuid.UUID

	lease *uuid.UUID

	address string

	branch string

	included bool

	hosts []string

	version int

	sealed secrets.Envelope

	revision int64

	commit *string

	fingerprint string

	pending *pending

	accepted *string

	divergence *divergence

	attempts int

	// announced is set from a recorded failure or divergence until the next success.
	announced bool
}

const jobColumns = `m.id, m.workspace_id, m.lease_id, m.url, m.branch, m.include_allowed, m.host_keys, m.version,
	m.ciphertext, m.nonce, m.wrapped_key, m.key_nonce, coalesce(m.key_id, ''), m.revision, m.commit, m.fingerprint,
	m.pending, m.accepted, m.divergence, m.attempts, m.announced`

func scanJob(row pgx.CollectableRow) (*job, error) {
	var found job

	err := row.Scan(
		&found.id, &found.workspace, &found.lease, &found.address, &found.branch, &found.included, &found.hosts,
		&found.version, &found.sealed.Ciphertext, &found.sealed.Nonce, &found.sealed.Wrapped, &found.sealed.Binding,
		&found.sealed.KeyID, &found.revision, &found.commit, &found.fingerprint, &found.pending, &found.accepted,
		&found.divergence, &found.attempts, &found.announced,
	)

	return &found, err
}

// pending is a commit that is about to become the end of the branch.
type pending struct {
	Commit string `json:"commit"`

	Revision int64 `json:"revision"`

	Fingerprint string `json:"fingerprint"`

	Omissions []generated.MirrorOmission `json:"omissions"`
}

// Run copies mirrors and carries out recoveries until the context ends. Every server does, and leases divide the work.
func (handler *Handler) Run(ctx context.Context) {
	var tasks sync.WaitGroup

	for range workers {
		tasks.Go(func() {
			handler.repeat(ctx, handler.Copy)
		})
	}

	tasks.Go(func() {
		handler.repeat(ctx, handler.Recover)
	})

	tasks.Wait()
}

func (handler *Handler) repeat(ctx context.Context, work func(context.Context) error) {
	ticker := time.NewTicker(handler.options.PollInterval)

	defer ticker.Stop()

	for {
		if err := work(ctx); err != nil && ctx.Err() == nil {
			handler.options.Logger.ErrorContext(ctx, "Git mirrors could not be processed.", "error", err)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Copy brings every mirror up to date that is due.
func (handler *Handler) Copy(ctx context.Context) error {
	for ctx.Err() == nil {
		claimed, err := handler.claim(ctx)

		if err != nil || claimed == nil {
			return err
		}

		if err := handler.serve(ctx, claimed); err != nil {
			return err
		}
	}

	return nil
}

func (handler *Handler) claim(ctx context.Context) (*job, error) {
	const statement = `
		WITH due AS (
			SELECT m.id FROM mirrors m JOIN workspaces w ON w.id = m.workspace_id
			WHERE m.enabled AND m.ciphertext IS NOT NULL AND (m.leased_until IS NULL OR m.leased_until < now()) AND (
				m.next_at <= now() OR (w.revision > m.revision AND m.attempts = 0 AND m.divergence IS NULL)
			)
			ORDER BY m.next_at LIMIT 1 FOR UPDATE OF m SKIP LOCKED
		)
		UPDATE mirrors m SET lease_id = $1, leased_until = now() + make_interval(secs => $2)
		FROM due WHERE m.id = due.id RETURNING ` + jobColumns

	rows, err := handler.pool.Query(ctx, statement, uuid.New(), leaseTime.Seconds())

	if err != nil {
		return nil, fmt.Errorf("claim mirror: %w", err)
	}

	claimed, err := pgx.CollectExactlyOneRow(rows, scanJob)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("claim mirror: %w", err)
	}

	return claimed, nil
}

// serve copies one mirror and records how that ended. Losing the lease stops the work, because the settings with which
// it began may no longer apply.
func (handler *Handler) serve(ctx context.Context, claimed *job) error {
	const renew = `
		UPDATE mirrors SET leased_until = now() + make_interval(secs => $3) WHERE id = $1 AND lease_id = $2`

	held, release := handler.sustain(ctx, renew, claimed.id, *claimed.lease)
	err := handler.advance(held, claimed)
	lost := held.Err() != nil

	release()

	// A server that is stopping leaves the mirror to the next one, which waits for the lease to end.
	if ctx.Err() != nil || lost || errors.Is(err, errLost) {
		return nil //nolint:nilerr // Whoever has the mirror next records how it ends.
	}

	if err != nil {
		return handler.postpone(ctx, claimed, err)
	}

	return nil
}

// sustain renews a lease until the returned function is called. The context ends when the lease is lost.
func (handler *Handler) sustain(
	ctx context.Context,
	renew string,
	id uuid.UUID,
	lease uuid.UUID,
) (context.Context, func()) {
	held, cancel := context.WithCancel(ctx)
	done := make(chan struct{})

	go func() {
		defer close(done)

		ticker := time.NewTicker(leaseTime / 4)

		defer ticker.Stop()

		for {
			select {
			case <-held.Done():
				return
			case <-ticker.C:
			}

			tag, err := handler.pool.Exec(held, renew, id, lease, leaseTime.Seconds())

			if err != nil || tag.RowsAffected() == 0 {
				cancel()

				return
			}
		}
	}()

	return held, func() {
		cancel()

		<-done
	}
}

// reach decrypts the credential and names the branch.
func (handler *Handler) reach(ctx context.Context, found *job) (remote.Target, error) {
	target := remote.Target{Branch: found.branch, Hosts: found.hosts}

	var err error

	if target.Address, err = remote.ParseAddress(found.address); err != nil {
		return target, fmt.Errorf("read mirror address: %w", err)
	}

	if found.sealed.Ciphertext == nil {
		return target, &remote.Failure{Code: codeCredential}
	}

	text, err := handler.options.Vault.Unseal(ctx, Credentials, found.workspace, found.id, found.version, found.sealed)

	// The reason stays here, because every cause needs the same answer from a person.
	if err != nil || json.Unmarshal([]byte(text), &target.Credential) != nil {
		return target, &remote.Failure{Code: remote.CodeCredential}
	}

	return target, nil
}

// peek downloads the end of the branch without the content of its larger files.
func (handler *Handler) peek(ctx context.Context, target remote.Target) (*tip, error) {
	limited, cancel := context.WithTimeout(ctx, transferTimeout)

	defer cancel()

	hash, objects, err := handler.client.FetchObjects(limited, target, remote.Selection{
		Depth: 1, Filter: packp.FilterBlobLimit(contentLimit, packp.BlobLimitPrefixKibi),
	})

	if err != nil || hash.IsZero() {
		return nil, err
	}

	commit, origin, err := readOrigin(objects, hash)

	if err != nil && !errors.Is(err, errFormat) {
		return nil, &remote.Failure{Code: remote.CodeProtocol}
	}

	return &tip{hash: hash, tree: commit.TreeHash, objects: objects, origin: origin, foreign: err != nil}, nil
}

// advance compares the branch with what Runtime knows of it and adds what it lacks.
func (handler *Handler) advance(ctx context.Context, claimed *job) error {
	target, err := handler.reach(ctx, claimed)

	if err != nil {
		return err
	}

	found, err := handler.peek(ctx, target)

	if err != nil {
		return err
	}

	builder := newBuilder(claimed.workspace, handler.options.Policies, claimed.included)
	current := position{revision: claimed.revision, fingerprint: claimed.fingerprint}

	switch {
	case found == nil:
		// Nothing can be lost in a branch that does not exist, so the whole history is written again.
		current.revision, current.fingerprint = 0, ""
	case claimed.pending != nil && claimed.pending.Commit == found.hash.String():
		// The host took the last push, and only its answer was lost.
		if err := handler.confirm(ctx, claimed, *claimed.pending); err != nil {
			return err
		}

		current.revision, current.fingerprint = claimed.pending.Revision, claimed.pending.Fingerprint
	case claimed.expects(found.hash.String()):
	default:
		return handler.diverge(ctx, claimed, target, found)
	}

	if found != nil {
		current.head, current.tree = found.hash, found.tree

		if err := builder.adopt(found.objects, found.tree); err != nil {
			return &remote.Failure{Code: remote.CodeProtocol}
		}
	}

	for {
		next, err := handler.assemble(ctx, builder, current)

		if err != nil {
			return err
		}

		if next == nil {
			return handler.settle(ctx, claimed, current)
		}

		if next.head != current.head {
			if err := handler.push(ctx, claimed, builder, target, current, *next); err != nil {
				return err
			}
		}

		current = *next
	}
}

func (claimed *job) expects(hash string) bool {
	return (claimed.commit != nil && *claimed.commit == hash) || (claimed.accepted != nil && *claimed.accepted == hash)
}

// position is how far a repository has come.
type position struct {
	head plumbing.Hash

	tree plumbing.Hash

	revision int64

	fingerprint string

	omissions []generated.MirrorOmission
}

// assemble builds the next commits after a position, or returns nil when nothing is missing. Everything is read from one
// state of the database, and no transaction waits for the repository.
func (handler *Handler) assemble(ctx context.Context, builder *builder, from position) (*position, error) {
	const latest = "SELECT revision FROM workspaces WHERE id = $1"

	var next *position

	options := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}

	err := pgx.BeginTxFunc(ctx, handler.pool, options, func(tx pgx.Tx) (err error) {
		var published int64

		if err := tx.QueryRow(ctx, latest, builder.workspace).Scan(&published); err != nil {
			return fmt.Errorf("read latest revision: %w", err)
		}

		if from.revision < published {
			next, err = builder.addRevisions(ctx, tx, from, min(published, from.revision+batchRevisions))
		} else {
			next, err = builder.addState(ctx, tx, from, published)
		}

		return err
	})

	return next, err
}

func (builder *builder) addRevisions(
	ctx context.Context,
	source database.Source,
	from position,
	through int64,
) (*position, error) {
	reached := from
	reached.fingerprint = ""

	for reached.revision < through && builder.size < batchBytes {
		loaded, err := readSnapshot(ctx, source, builder.workspace, reached.revision+1, true)

		if err != nil {
			return nil, err
		}

		if _, err := builder.resolve(ctx, source, loaded); err != nil {
			return nil, err
		}

		reached.tree, reached.omissions, err = builder.build(ctx, source, loaded)

		if err != nil {
			return nil, err
		}

		reached.head, err = builder.commit(loaded, reached.tree, reached.head, false)

		if err != nil {
			return nil, err
		}

		reached.revision++
	}

	return &reached, nil
}

// addState builds a commit for what changed without a revision. It returns nil when nothing did, and the same head when
// the change does not show in the repository.
func (builder *builder) addState(
	ctx context.Context,
	source database.Source,
	from position,
	revision int64,
) (*position, error) {
	loaded, err := readSnapshot(ctx, source, builder.workspace, revision, false)

	if err != nil {
		return nil, err
	}

	policies, err := builder.resolve(ctx, source, loaded)

	if err != nil {
		return nil, err
	}

	fingerprint, err := loaded.fingerprint(policies, builder.included)

	if err != nil || fingerprint == from.fingerprint {
		return nil, err
	}

	reached := position{head: from.head, revision: revision, fingerprint: fingerprint}
	reached.tree, reached.omissions, err = builder.build(ctx, source, loaded)

	if err != nil || reached.tree == from.tree {
		return &reached, err
	}

	reached.head, err = builder.commit(loaded, reached.tree, from.head, true)

	return &reached, err
}

func (reached position) describe() pending {
	return pending{
		Commit: reached.head.String(), Revision: reached.revision, Fingerprint: reached.fingerprint,
		Omissions: reached.omissions,
	}
}

// push announces the commit in the database before the host gets it, so that a lost answer is understood later.
func (handler *Handler) push(
	ctx context.Context,
	claimed *job,
	builder *builder,
	target remote.Target,
	from position,
	next position,
) error {
	const announce = "UPDATE mirrors SET pending = $3 WHERE id = $1 AND lease_id = $2"

	pack, err := builder.pack()

	if err != nil {
		return err
	}

	tag, err := handler.pool.Exec(ctx, announce, claimed.id, claimed.lease, next.describe())

	if err != nil {
		return fmt.Errorf("announce push: %w", err)
	}

	if tag.RowsAffected() == 0 {
		return errLost
	}

	limited, cancel := context.WithTimeout(ctx, transferTimeout)

	defer cancel()

	if err := handler.client.PushCommits(limited, target, from.head, next.head, pack); err != nil {
		return err
	}

	return handler.confirm(ctx, claimed, next.describe())
}

// confirm records a commit that the repository has.
func (handler *Handler) confirm(ctx context.Context, claimed *job, reached pending) error {
	const statement = `
		UPDATE mirrors SET revision = $3, commit = $4, fingerprint = $5, omissions = $6, mirrored_at = now(),
			pending = NULL, accepted = NULL, divergence = NULL
		WHERE id = $1 AND lease_id = $2`

	if reached.Omissions == nil {
		reached.Omissions = []generated.MirrorOmission{}
	}

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(
			ctx, statement, claimed.id, claimed.lease, reached.Revision, reached.Commit, reached.Fingerprint,
			reached.Omissions,
		)

		if err != nil {
			return fmt.Errorf("confirm push: %w", err)
		}

		if tag.RowsAffected() == 0 {
			return errLost
		}

		return events.Append(ctx, tx, events.Event{
			Workspace: claimed.workspace, Type: "mirror.advanced", Resource: claimed.id,
		})
	})
}

// settle ends a successful pass. It stores the position again, because an accepted commit may already have been right.
func (handler *Handler) settle(ctx context.Context, claimed *job, reached position) error {
	const statement = `
		UPDATE mirrors SET checked_at = now(), next_at = now() + make_interval(secs => $3), attempts = 0,
			failing_since = NULL, code = NULL, lease_id = NULL, leased_until = NULL, pending = NULL, accepted = NULL,
			divergence = NULL, commit = $4, revision = $5, mirrored_at = coalesce(mirrored_at, now()), fingerprint = $6,
			omissions = coalesce($7::jsonb, omissions), announced = false
		WHERE id = $1 AND lease_id = $2`

	var omissions []byte

	if reached.omissions != nil {
		content, err := json.Marshal(reached.omissions)

		if err != nil {
			return fmt.Errorf("encode omissions: %w", err)
		}

		omissions = content
	}

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(
			ctx, statement, claimed.id, claimed.lease, checkInterval.Seconds(), reached.head.String(), reached.revision,
			reached.fingerprint, omissions,
		)

		if err != nil {
			return fmt.Errorf("record mirror: %w", err)
		}

		if tag.RowsAffected() == 0 || !claimed.announced {
			return nil
		}

		return note(ctx, tx, claimed, audit.Record{Action: "mirror.recovered", Details: map[string]any{}})
	})
}

// postpone schedules another attempt. Revisions stay in the database, so the mirror is tried for as long as it exists.
func (handler *Handler) postpone(ctx context.Context, claimed *job, failure error) error {
	const statement = `
		UPDATE mirrors SET attempts = attempts + 1, next_at = now() + make_interval(secs => $3), code = $4,
			failing_since = coalesce(failing_since, now()), lease_id = NULL, leased_until = NULL,
			announced = announced OR $5
		WHERE id = $1 AND lease_id = $2`

	code := remote.Code(failure)

	if code == "" {
		code = codeInternal

		handler.options.Logger.ErrorContext(
			ctx, "A Git mirror could not be copied.", "mirror", claimed.id, "error", failure,
		)
	}

	attempts := claimed.attempts + 1

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(
			ctx, statement, claimed.id, claimed.lease, backoff(attempts).Seconds(), code, attempts == noticeAttempts,
		)

		if err != nil {
			return fmt.Errorf("postpone mirror: %w", err)
		}

		if tag.RowsAffected() == 0 || attempts != noticeAttempts {
			return nil
		}

		handler.options.Logger.WarnContext(
			ctx, "A Git mirror cannot be copied.", "mirror", claimed.id, "code", code, "attempts", attempts,
		)

		return note(ctx, tx, claimed, audit.Record{
			Action: "mirror.failed", Outcome: audit.Failed, Code: code, Details: map[string]any{"attempts": attempts},
		})
	})
}

// backoff doubles up to the ceiling and spreads the attempts over the second half of each step.
func backoff(attempts int) time.Duration {
	step := min(retryDelay<<min(attempts-1, 10), retryCeiling)

	return step/2 + rand.N(step/2)
}

func note(ctx context.Context, tx pgx.Tx, claimed *job, record audit.Record) error {
	record.Workspace, record.Kind, record.Resource = claimed.workspace, "mirror", claimed.id
	record.Details["host"] = hostOf(claimed.address)
	record.Details["branch"] = claimed.branch

	return audit.Write(access.Attach(ctx, access.System), tx, record)
}
