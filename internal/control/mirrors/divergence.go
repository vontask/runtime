package mirrors

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/storer"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/identity"
	"github.com/vontask/runtime/internal/control/mirrors/remote"
)

// ancestryLimit is how many commits are searched for the expected one.
const ancestryLimit = 1000

// tip is the end of a branch.
type tip struct {
	hash plumbing.Hash

	tree plumbing.Hash

	objects storer.EncodedObjectStorer

	// origin is nil when the commit belongs to no mirror.
	origin *header

	// foreign marks a format that this version cannot continue.
	foreign bool
}

// divergence is stored with the workspace that the commit names.
type divergence struct {
	generated.MirrorDivergence

	Workspace *uuid.UUID `json:"workspaceId,omitempty"`
}

// diverge stops the mirror until a person has decided. It is recorded once for each commit that nobody expected.
func (handler *Handler) diverge(ctx context.Context, claimed *job, target remote.Target, found *tip) error {
	const statement = `
		UPDATE mirrors SET divergence = $3, next_at = now() + make_interval(secs => $4), attempts = 0,
			failing_since = NULL, code = NULL, lease_id = NULL, leased_until = NULL, announced = true
		WHERE id = $1 AND lease_id = $2`

	noticed, err := handler.inspect(ctx, claimed, target, found)

	if err != nil {
		return err
	}

	former := claimed.divergence
	repeated := former != nil && former.Commit == noticed.Commit && former.Code == noticed.Code

	if repeated {
		noticed.DetectedAt = former.DetectedAt
	}

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, statement, claimed.id, claimed.lease, noticed, checkInterval.Seconds())

		if err != nil {
			return fmt.Errorf("record divergence: %w", err)
		}

		if tag.RowsAffected() == 0 || repeated {
			return nil
		}

		details := map[string]any{"commit": noticed.Commit}

		if claimed.commit != nil {
			details["expectedCommit"] = *claimed.commit
		}

		return note(ctx, tx, claimed, audit.Record{
			Action: "mirror.diverged", Outcome: audit.Failed, Code: string(noticed.Code), Details: details,
		})
	})
}

// inspect names the reason why a commit was not expected, and whether the mirror can continue from it.
func (handler *Handler) inspect(
	ctx context.Context,
	claimed *job,
	target remote.Target,
	found *tip,
) (*divergence, error) {
	const facts = `
		SELECT w.revision, EXISTS (
			SELECT 1 FROM mirror_recoveries r
			WHERE r.workspace_id = w.id AND r.started AND r.source ->> 'workspaceId' = $2
		)
		FROM workspaces w WHERE w.id = $1`

	noticed := &divergence{MirrorDivergence: generated.MirrorDivergence{
		Code: generated.MirrorHistoryRewritten, Commit: found.hash.String(), ExpectedCommit: claimed.commit,
		DetectedAt: time.Now().UTC(), Acceptable: true,
	}}

	source := ""

	if found.origin != nil {
		noticed.Workspace = &found.origin.Workspace.ID
		noticed.Revision = &found.origin.Revision.Number
		source = found.origin.Workspace.ID.String()
	}

	var published int64
	var recovered bool

	err := handler.pool.QueryRow(ctx, facts, claimed.workspace, source).Scan(&published, &recovered)

	if err != nil {
		return nil, fmt.Errorf("read mirror origin: %w", err)
	}

	switch {
	case found.foreign:
		noticed.Code, noticed.Acceptable = generated.MirrorForeignRepository, false

		return noticed, nil
	case found.origin != nil && found.origin.Workspace.ID != claimed.workspace:
		noticed.Code, noticed.Acceptable = generated.MirrorOtherWorkspace, recovered

		return noticed, nil
	case found.origin != nil && found.origin.Revision.Number > published:
		noticed.Code = generated.MirrorRevisionAhead

		return noticed, nil
	}

	descends := false

	if claimed.commit != nil {
		descends, err = handler.follows(ctx, target, found.hash, plumbing.NewHash(*claimed.commit))

		if err != nil {
			return nil, err
		}
	}

	switch {
	case descends:
		noticed.Code = generated.MirrorForeignCommits
	case found.origin == nil:
		noticed.Code, noticed.Acceptable = generated.MirrorForeignRepository, false
	}

	return noticed, nil
}

// follows reports whether a commit has another among its recent ancestors.
func (handler *Handler) follows(
	ctx context.Context,
	target remote.Target,
	head plumbing.Hash,
	wanted plumbing.Hash,
) (bool, error) {
	limited, cancel := context.WithTimeout(ctx, transferTimeout)

	defer cancel()

	// If the branch moves between two requests, the next attempt finds it as it is then.
	_, objects, err := handler.client.FetchObjects(limited, target, remote.Selection{
		Commit: head, Depth: ancestryLimit, Filter: packp.FilterTreeDepth(0),
	})

	if err != nil {
		return false, err
	}

	queue := []plumbing.Hash{head}
	seen := map[plumbing.Hash]bool{head: true}

	for index := 0; index < len(queue); index++ {
		if queue[index] == wanted {
			return true, nil
		}

		commit, err := object.GetCommit(objects, queue[index])

		// The commits before the limit were not downloaded.
		if err != nil {
			continue
		}

		for _, parent := range commit.ParentHashes {
			if seen[parent] {
				continue
			}

			seen[parent] = true
			queue = append(queue, parent)
		}
	}

	return false, nil
}

// load reads a mirror without a lease. The lock is a locking clause, or empty.
func load(ctx context.Context, source database.Source, workspace uuid.UUID, lock string) (*job, error) {
	rows, err := source.Query(ctx, "SELECT "+jobColumns+" FROM mirrors m WHERE m.workspace_id = $1"+lock, workspace)

	if err != nil {
		return nil, fmt.Errorf("read mirror: %w", err)
	}

	found, err := pgx.CollectExactlyOneRow(rows, scanJob)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fault.Missing("mirror")
	}

	if err != nil {
		return nil, fmt.Errorf("read mirror: %w", err)
	}

	return found, nil
}

func (handler *Handler) AcceptMirrorDivergence(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
) {
	ctx := r.Context()

	var body generated.MirrorAcceptance

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	accepted, err := handler.accept(ctx, workspace, body.Commit)

	respond(w, r, http.StatusOK, accepted, err)
}

// accept looks at the repository again, because what the person saw can be out of date.
func (handler *Handler) accept(ctx context.Context, workspace uuid.UUID, hash string) (generated.Mirror, error) {
	const statement = `
		UPDATE mirrors SET accepted = $2, divergence = NULL, pending = NULL, fingerprint = '', revision = $3,
			lease_id = NULL, leased_until = NULL, next_at = now(), attempts = 0, failing_since = NULL, code = NULL,
			updated_at = now()
		WHERE id = $1`

	var changed generated.Mirror

	if err := govern(ctx, handler.pool, workspace); err != nil {
		return changed, err
	}

	if err := identity.RequireFresh(ctx, handler.pool); err != nil {
		return changed, err
	}

	found, err := load(ctx, handler.pool, workspace, "")

	if err != nil {
		return changed, err
	}

	if found.divergence == nil {
		return changed, fault.Conflict("mirror_not_diverged", "The mirror has not diverged, so there is nothing to accept.")
	}

	noticed, err := handler.examine(ctx, found, hash)

	if err != nil {
		return changed, err
	}

	revision := found.revision

	switch {
	case noticed.Workspace != nil && *noticed.Workspace != workspace:
		revision = 0
	case revision == 0 && noticed.Revision != nil && noticed.Code != generated.MirrorRevisionAhead:
		// A mirror that was set up again continues where the repository stands.
		revision = *noticed.Revision
	}

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		current, err := load(ctx, tx, workspace, " FOR UPDATE")

		if err != nil {
			return err
		}

		same := current.id == found.id && current.address == found.address && current.branch == found.branch

		if !same || current.divergence == nil {
			return movedOn()
		}

		if _, err := tx.Exec(ctx, statement, current.id, hash, revision); err != nil {
			return fmt.Errorf("accept divergence: %w", err)
		}

		if changed, err = find(ctx, tx, workspace); err != nil {
			return err
		}

		return record(ctx, tx, workspace, changed, "mirror.divergence_accepted", map[string]any{
			"commit": hash, "code": noticed.Code,
		})
	})

	return changed, err
}

func (handler *Handler) examine(ctx context.Context, found *job, hash string) (*divergence, error) {
	limited, cancel := context.WithTimeout(ctx, testTimeout)

	defer cancel()

	target, err := handler.reach(limited, found)

	if err != nil {
		return nil, translate(err)
	}

	head, err := handler.peek(limited, target)

	if err != nil {
		return nil, translate(err)
	}

	if head == nil || head.hash.String() != hash {
		return nil, movedOn()
	}

	noticed, err := handler.inspect(limited, found, target, head)

	if err != nil {
		return nil, translate(err)
	}

	if !noticed.Acceptable {
		return nil, fault.Conflict(
			"mirror_foreign", "The branch does not hold a mirror of this workspace. Use an empty branch instead.",
		)
	}

	return noticed, nil
}

func movedOn() error {
	return fault.Conflict("mirror_moved", "The branch no longer ends with this commit. Look at the mirror again.")
}

// translate answers a caller who waits for the repository.
func translate(err error) error {
	code := remote.Code(err)

	if code == "" {
		return err
	}

	return fault.Unprocessable(code, *explain(&code))
}
