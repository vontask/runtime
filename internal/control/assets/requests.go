package assets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/protections"
	"github.com/vontask/runtime/internal/control/storage"
	"github.com/vontask/runtime/internal/control/transfers"
	"github.com/vontask/runtime/internal/protection"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	followInterval = 5 * time.Second

	// offerDelay is how long an agent waits before it offers the same file again.
	offerDelay = 30 * time.Second

	// takeoverDelay is how long an upload may stand still while its agent is away before another instance with the same
	// content takes over.
	takeoverDelay = 10 * time.Minute

	// liveLimit bounds the open uploads from agents in one workspace, so that people can still begin theirs.
	liveLimit = 20

	// wantedLimit bounds what one mandate lists. The others follow once these are settled.
	wantedLimit = 100

	requestRetention = 30 * 24 * time.Hour

	offerSize = 16 << 10

	nameLimit = 100
)

const (
	stateWanted = "wanted"

	stateStored = "stored"
)

// requestColumns describe a request, r.
const requestColumns = `
	r.id, r.workspace_id, r.instance_id, r.placement, r.path, r.digest, r.size, r.scope_id, r.name, r.label, r.holder,
	r.reference, r.state, r.transfer_id, coalesce(r.code, ''), r.asset_id, r.version, r.author_kind, r.author_id,
	r.author_name, r.owner_id, r.owner_name`

var (
	digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

	unsuitable = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
)

// Refresher issues new policy bundles, which tell agents what is wanted from them.
type Refresher interface {
	Refresh(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, agents []uuid.UUID) error
}

// Wish describes one file of an instance whose content should become a version of an asset. Only this exact content is
// accepted.
type Wish struct {
	Workspace uuid.UUID

	// Holder is the feature that asks, and Reference its own record of the file.
	Holder string

	Reference uuid.UUID

	Instance uuid.UUID

	Placement int64

	Path string

	Digest string

	Size int64

	Scope uuid.UUID

	Name string

	Label *string
}

// Errand is a wish with what has become of it.
type Errand struct {
	Wish

	ID uuid.UUID

	// Code is why the content will not arrive. The same content can be requested again.
	Code string

	// Published is nil until the content is an asset.
	Published *Published

	state string

	transfer *uuid.UUID

	author access.Principal
}

// Open reports whether the content may still arrive.
func (errand Errand) Open() bool {
	return errand.state == stateWanted
}

// Receipt is the newest request for a record, with what keeps its stored content from being published.
type Receipt struct {
	Errand

	// Checking is true while the content is still verified or examined for credentials.
	Checking bool

	// Held is true while somebody has to decide about credentials in the content.
	Held bool
}

// Awaiter continues what waits for content. It is called whenever a request for it has ended, and whenever the content
// may have become publishable, in the same transaction.
type Awaiter interface {
	ResumeAssets(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, digest string) error
}

// Announce names what issues policy bundles. Call it before the handler serves anything.
func (handler *Handler) Announce(refresher Refresher) {
	handler.refresher = refresher
}

// Notify names what waits for content. Call it before the handler serves anything.
func (handler *Handler) Notify(awaiter Awaiter) {
	handler.awaiter = awaiter
}

func (handler *Handler) inform(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, digest string) error {
	if handler.awaiter == nil {
		return nil
	}

	return handler.awaiter.ResumeAssets(ctx, tx, workspace, digest)
}

// DeriveName turns the last segment of a path into a name that an asset can have.
func DeriveName(file string) string {
	name := strings.TrimLeft(unsuitable.ReplaceAllString(path.Base(file), "-"), "._-")

	if name == "" {
		return "file"
	}

	return name[:min(len(name), nameLimit)]
}

// RequestContent asks for a file in the name of the current principal, or returns the open request of the same holder
// for the same file. Content that the workspace already holds is published at once.
func (handler *Handler) RequestContent(ctx context.Context, tx pgx.Tx, wish Wish) (Errand, error) {
	const insert = `
		INSERT INTO asset_requests (id, workspace_id, instance_id, placement, path, digest, size, scope_id, name, label,
			holder, reference, author_kind, author_id, author_name, owner_id, owner_name)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)`

	if err := handler.checkWish(wish); err != nil {
		return Errand{}, err
	}

	if err := lockUploads(ctx, tx, wish.Workspace); err != nil {
		return Errand{}, err
	}

	held, err := findErrand(ctx, tx, wish.Workspace, wish.Holder, wish.Reference)

	if err != nil {
		return Errand{}, err
	}

	if held != nil && held.Open() {
		if held.repeats(wish) {
			return *held, nil
		}

		if err := handler.WithdrawContent(ctx, tx, wish.Workspace, wish.Holder, wish.Reference); err != nil {
			return Errand{}, err
		}
	}

	id, err := uuid.NewV7()

	if err != nil {
		return Errand{}, fmt.Errorf("create request ID: %w", err)
	}

	errand := Errand{Wish: wish, ID: id, state: stateWanted, author: access.Current(ctx)}
	origin, err := findOrigin(ctx, tx, errand)

	if err != nil {
		return Errand{}, err
	}

	if err := errand.admit(ctx, tx, origin); err != nil {
		return Errand{}, err
	}

	author := errand.author

	var owner *uuid.UUID

	if author.Owner != uuid.Nil {
		owner = &author.Owner
	}

	_, err = tx.Exec(
		ctx, insert, id, wish.Workspace, wish.Instance, wish.Placement, wish.Path, wish.Digest, wish.Size, wish.Scope,
		wish.Name, wish.Label, wish.Holder, wish.Reference, author.Kind, author.Identifier(), author.Name, owner,
		author.OwnerName,
	)

	if err != nil {
		return Errand{}, fmt.Errorf("request asset content: %w", err)
	}

	if err := audit.Write(ctx, tx, errand.describe(origin)); err != nil {
		return Errand{}, err
	}

	stored, err := handler.reuse(ctx, tx, &errand)

	if err != nil || stored || handler.refresher == nil {
		return errand, err
	}

	return errand, handler.refresher.Refresh(ctx, tx, wish.Workspace, []uuid.UUID{origin.agent})
}

func (handler *Handler) checkWish(wish Wish) error {
	if !namePattern.MatchString(wish.Name) {
		return fault.Invalid("The asset name is not valid.")
	}

	if !digestPattern.MatchString(wish.Digest) || wish.Size <= 0 {
		return fault.Invalid("The digest or the size of the file is not valid.")
	}

	if !handler.FitsArrival(wish.Size) {
		return fault.New(
			http.StatusRequestEntityTooLarge, "asset_too_large", "The asset is larger than this installation allows.",
		).Detailed(map[string]any{"limit": handler.limit})
	}

	return nil
}

func (errand Errand) repeats(wish Wish) bool {
	return errand.Instance == wish.Instance && errand.Placement == wish.Placement && errand.Path == wish.Path &&
		errand.Digest == wish.Digest && errand.Size == wish.Size && errand.Scope == wish.Scope && errand.Name == wish.Name
}

// FindContent returns the newest request of a holder for one of its records, or nil when there is none.
func (handler *Handler) FindContent(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	holder string,
	reference uuid.UUID,
) (*Errand, error) {
	return findErrand(ctx, source, workspace, holder, reference)
}

func findErrand(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	holder string,
	reference uuid.UUID,
) (*Errand, error) {
	const statement = "SELECT " + requestColumns + ` FROM asset_requests r
		WHERE r.workspace_id = $1 AND r.holder = $2 AND r.reference = $3 ORDER BY r.id DESC LIMIT 1`

	found, err := collect(ctx, source, scanErrand, statement, workspace, holder, reference)

	if err != nil || len(found) == 0 {
		return nil, err
	}

	return &found[0], nil
}

// ListContent returns the newest request of a holder for each of its records. Withdrawn requests, and those whose content
// has gone since, are left out.
func (handler *Handler) ListContent(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	holder string,
	references []uuid.UUID,
) (map[uuid.UUID]Receipt, error) {
	const statement = `
		SELECT r.*, coalesce(v.verification = 'declared' OR v.examination = 'pending', false),
			coalesce(v.examination = 'held', false)
		FROM (
			SELECT DISTINCT ON (r.reference) ` + requestColumns + ` FROM asset_requests r
			WHERE r.workspace_id = $1 AND r.holder = $2 AND r.reference = ANY ($3) ORDER BY r.reference, r.id DESC
		) r LEFT JOIN asset_versions v ON v.asset_id = r.asset_id AND v.version = r.version
		WHERE r.state <> 'withdrawn'
			AND (r.state <> 'stored' OR v.object_id IS NOT NULL OR v.verification = 'declared')`

	receipts := map[uuid.UUID]Receipt{}

	if len(references) == 0 {
		return receipts, nil
	}

	found, err := collect(ctx, source, func(row pgx.CollectableRow) (receipt Receipt, err error) {
		receipt.Errand, err = readErrand(row, &receipt.Checking, &receipt.Held)

		return receipt, err
	}, statement, workspace, holder, references)

	for _, receipt := range found {
		receipts[receipt.Reference] = receipt
	}

	return receipts, err
}

// WithdrawContent ends the open request of a holder for one of its records, together with its transfer. It does nothing
// when there is none.
func (handler *Handler) WithdrawContent(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	holder string,
	reference uuid.UUID,
) error {
	const withdraw = `
		UPDATE asset_requests SET state = 'withdrawn', finished_at = now() WHERE id = $1 AND state = 'wanted'`

	// ServeUpload takes the same lock, so no transfer begins after this has looked for one.
	if err := lockUploads(ctx, tx, workspace); err != nil {
		return err
	}

	errand, err := findErrand(ctx, tx, workspace, holder, reference)

	if err != nil || errand == nil || !errand.Open() {
		return err
	}

	if errand.transfer != nil {
		if _, err := stopTransfer(ctx, tx, workspace, *errand.transfer); err != nil {
			return err
		}
	}

	if _, err := tx.Exec(ctx, withdraw, errand.ID); err != nil {
		return fmt.Errorf("withdraw request: %w", err)
	}

	return nil
}

// ListWanted returns what the mandates of an agent ask for, by instance.
func (handler *Handler) ListWanted(
	ctx context.Context,
	source database.Source,
	agent uuid.UUID,
) (map[uuid.UUID][]protocol.WantedFile, error) {
	const statement = `
		SELECT instance_id, path, digest, size FROM (
			SELECT r.instance_id, r.path, r.digest, r.size,
				row_number() OVER (PARTITION BY r.instance_id ORDER BY min(r.id::text)) AS position
			FROM asset_requests r JOIN instances i ON i.id = r.instance_id
			WHERE i.agent_id = $1 AND i.placement = r.placement AND i.removed_at IS NULL AND r.state = 'wanted'
			GROUP BY r.instance_id, r.path, r.digest, r.size
		) w WHERE position <= $2 ORDER BY instance_id, position`

	wanted := map[uuid.UUID][]protocol.WantedFile{}

	_, err := collect(ctx, source, func(row pgx.CollectableRow) (bool, error) {
		var instance uuid.UUID
		var file protocol.WantedFile

		if err := row.Scan(&instance, &file.Path, &file.Digest, &file.Size); err != nil {
			return false, err
		}

		wanted[instance] = append(wanted[instance], file)

		return true, nil
	}, statement, agent, wantedLimit)

	return wanted, err
}

// ServeUpload answers an agent that the caller has authenticated. An agent learns nothing about a file that was not
// requested from it.
func (handler *Handler) ServeUpload(
	w http.ResponseWriter,
	r *http.Request,
	agent uuid.UUID,
	workspace uuid.UUID,
) error {
	var offer protocol.UploadOffer

	ctx := r.Context()

	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, offerSize)).Decode(&offer); err != nil {
		return fault.Invalid("The request body is not valid JSON for this endpoint.")
	}

	instance, err := uuid.Parse(offer.InstanceID)

	if err != nil {
		return fault.Missing("upload")
	}

	place, err := handler.shelf.Assign(ctx)

	if err != nil {
		return err
	}

	var answer protocol.UploadAnswer
	var refused error

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		answer, refused, err = handler.acceptOffer(ctx, tx, place, agent, workspace, instance, offer)

		return err
	})

	if err = errors.Join(err, refused); err != nil {
		return err
	}

	w.Header().Set("Cache-Control", "no-store")

	httpapi.Respond(w, r, http.StatusOK, answer)

	return nil
}

// acceptOffer returns a refusal separately when it has ended the request, which has to be committed.
func (handler *Handler) acceptOffer(
	ctx context.Context,
	tx pgx.Tx,
	place storage.Place,
	agent uuid.UUID,
	workspace uuid.UUID,
	instance uuid.UUID,
	offer protocol.UploadOffer,
) (protocol.UploadAnswer, error, error) {
	const statement = "SELECT " + requestColumns + `
		FROM asset_requests r JOIN instances i ON i.id = r.instance_id
		WHERE r.workspace_id = $1 AND r.instance_id = $2 AND r.placement = $3 AND r.path = $4 AND r.digest = $5
			AND r.size = $6 AND r.state = 'wanted' AND i.agent_id = $7 AND i.placement = r.placement
			AND i.removed_at IS NULL
		ORDER BY r.transfer_id NULLS LAST, r.id FOR UPDATE OF r`

	waiting := protocol.UploadAnswer{State: protocol.UploadWaiting, RetrySeconds: int(offerDelay / time.Second)}

	if err := lockUploads(ctx, tx, workspace); err != nil {
		return waiting, nil, err
	}

	errands, err := collect(
		ctx, tx, scanErrand, statement, workspace, instance, offer.Placement, offer.Path, offer.Digest, offer.Size, agent,
	)

	if err != nil {
		return waiting, nil, err
	}

	if len(errands) == 0 {
		return waiting, nil, fault.Missing("upload")
	}

	errand := errands[0]

	// The follower puts the request back if this transfer has ended without a result.
	if errand.transfer != nil {
		return protocol.UploadAnswer{State: protocol.UploadBegun}, nil, nil
	}

	origin, err := findOrigin(ctx, tx, errand)

	if err != nil {
		return waiting, nil, err
	}

	if refused, err := handler.verify(ctx, tx, errand, origin); refused != nil || err != nil {
		return waiting, refused, err
	}

	stored, err := handler.reuse(ctx, tx, &errand)

	if err != nil {
		return waiting, nil, err
	}

	if stored {
		return protocol.UploadAnswer{State: protocol.UploadStored}, nil, nil
	}

	free, err := yieldContent(ctx, tx, errand)

	if err != nil || !free {
		return waiting, nil, err
	}

	err = handler.beginLive(ctx, tx, place, errand, origin)

	var limit *fault.Error

	// Begin checks both limits before it writes anything.
	if errors.As(err, &limit) && limit.Code == "transfer_limit" {
		return waiting, nil, nil
	}

	if limit != nil && limit.Code == "transfer_too_large" {
		return waiting, fault.Missing("upload"), handler.fail(ctx, tx, errand, "asset_too_large")
	}

	return protocol.UploadAnswer{State: protocol.UploadBegun}, nil, err
}

// yieldContent reports whether an upload may begin. The same content is sent once at a time, and an upload that its
// agent has abandoned gives way.
func yieldContent(ctx context.Context, tx pgx.Tx, errand Errand) (bool, error) {
	const rival = `
		SELECT r.id, t.id, t.progressed_at < now() - $3::interval
			AND (a.revoked_at IS NOT NULL OR a.reported_at IS NULL OR a.reported_at < now() - interval '90 seconds')
		FROM asset_requests r JOIN transfers t ON t.id = r.transfer_id AND t.finished_at IS NULL
		JOIN instances i ON i.id = r.instance_id LEFT JOIN agents a ON a.id = i.agent_id
		WHERE r.workspace_id = $1 AND r.digest = $2 AND r.state = 'wanted' LIMIT 1`

	const release = "UPDATE asset_requests SET transfer_id = NULL WHERE id = $1"

	const count = `
		SELECT count(*) FROM asset_requests r JOIN transfers t ON t.id = r.transfer_id AND t.finished_at IS NULL
		WHERE r.workspace_id = $1 AND r.state = 'wanted'`

	var request, transfer uuid.UUID
	var abandoned *bool

	err := tx.QueryRow(ctx, rival, errand.Workspace, errand.Digest, takeoverDelay).Scan(&request, &transfer, &abandoned)

	if err == nil {
		if abandoned == nil || !*abandoned {
			return false, nil
		}

		stopped, err := stopTransfer(access.Attach(ctx, access.System), tx, errand.Workspace, transfer)

		if err != nil || !stopped {
			return false, err
		}

		if _, err := tx.Exec(ctx, release, request); err != nil {
			return false, fmt.Errorf("release request: %w", err)
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("read uploads of content: %w", err)
	}

	var open int

	if err := tx.QueryRow(ctx, count, errand.Workspace).Scan(&open); err != nil {
		return false, fmt.Errorf("count uploads from agents: %w", err)
	}

	return open < liveLimit, nil
}

// beginLive begins the transfer in the name of whoever made the request.
func (handler *Handler) beginLive(
	ctx context.Context,
	tx pgx.Tx,
	place storage.Place,
	errand Errand,
	origin origin,
) error {
	const insert = "INSERT INTO asset_uploads (id, workspace_id, scope_id, name, label) VALUES ($1, $2, $3, $4, $5)"

	const connect = "UPDATE asset_requests SET transfer_id = $2 WHERE id = $1"

	protected, err := errand.protect(ctx, tx)

	if err != nil {
		return err
	}

	begun, err := handler.core.Begin(access.Attach(ctx, errand.author), tx, transfers.Draft{
		Workspace: errand.Workspace, Purpose: purpose, Class: 3, Size: &errand.Size, Digest: errand.Digest,
		Source: transfers.End{
			Kind: transfers.KindAgent, Scope: origin.application, Environment: &origin.environment,
			Permission: access.FileRead, Agent: origin.agent, Instance: errand.Instance, Placement: errand.Placement,
			Details: transfers.Details{Path: errand.Path, Expected: &errand.Digest, Protected: protected},
		},
		Target: transfers.End{
			Kind: transfers.KindObject, Scope: errand.Scope, Permission: access.ConfigWrite,
			Details: transfers.Details{Path: errand.Name},
		},
		Profile:  place.Profile,
		Internal: true,
		Key: func(id uuid.UUID) string {
			return place.Key(errand.Workspace, errand.Digest[:2], errand.Digest, id.String())
		},
	})

	if err != nil {
		return err
	}

	_, err = tx.Exec(ctx, insert, begun.ID, errand.Workspace, errand.Scope, errand.Name, errand.Label)

	if err != nil {
		return fmt.Errorf("create upload: %w", err)
	}

	if _, err := tx.Exec(ctx, connect, errand.ID, begun.ID); err != nil {
		return fmt.Errorf("connect request with transfer: %w", err)
	}

	return nil
}

// satisfy settles the request that a transfer was begun for, in the transaction that publishes its content.
func satisfy(ctx context.Context, tx pgx.Tx, transfer *transfers.Transfer) error {
	const settle = `
		UPDATE asset_requests r SET state = 'stored', asset_id = u.asset_id, version = u.version, finished_at = now()
		FROM asset_uploads u WHERE u.id = $1 AND r.transfer_id = u.id AND r.state = 'wanted'`

	if _, err := tx.Exec(ctx, settle, transfer.ID); err != nil {
		return fmt.Errorf("settle request: %w", err)
	}

	return nil
}

// reuse settles a request with content that the workspace already holds. The caller holds the request, which has no
// transfer.
func (handler *Handler) reuse(ctx context.Context, tx pgx.Tx, errand *Errand) (bool, error) {
	const settle = `
		UPDATE asset_requests SET state = 'stored', asset_id = $2, version = $3, finished_at = now() WHERE id = $1`

	published, found, err := handler.ReuseArrival(access.Attach(ctx, errand.author), tx, Arrival{
		Workspace: errand.Workspace, Scope: errand.Scope, Name: errand.Name, Label: errand.Label, Size: errand.Size,
		Path: errand.Path, Instance: errand.Instance,
	}, errand.Digest)

	if err != nil || !found {
		return false, err
	}

	if _, err := tx.Exec(ctx, settle, errand.ID, published.Asset, published.Version); err != nil {
		return false, fmt.Errorf("settle request: %w", err)
	}

	errand.state, errand.Published = stateStored, &published

	return true, handler.inform(ctx, tx, errand.Workspace, errand.Digest)
}

// followRequests settles requests that no agent settles, until the context ends.
func (handler *Handler) followRequests(ctx context.Context) {
	ticker := time.NewTicker(followInterval)

	defer ticker.Stop()

	for {
		if err := handler.FollowRequests(ctx); err != nil && ctx.Err() == nil {
			handler.logger.WarnContext(ctx, "Requests for live files could not be settled.", "error", err)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// FollowRequests settles requests whose transfer ended without a result, whose instance has moved, or whose content has
// arrived in another way, and forgets old ones. Several servers may call it at once.
func (handler *Handler) FollowRequests(ctx context.Context) error {
	// An expired transfer only means that the agent was away for long, so the content is still wanted.
	const resume = `
		UPDATE asset_requests r SET transfer_id = NULL FROM transfers t
		WHERE t.id = r.transfer_id AND r.state = 'wanted' AND t.state = 'expired'`

	const broken = `
		SELECT ` + requestColumns + `, CASE
				WHEN t.id IS NULL THEN 'instance_moved'
				WHEN t.state = 'cancelled' THEN coalesce(t.code, 'cancelled')
				ELSE coalesce(t.code, 'upload_failed') END
		FROM asset_requests r JOIN instances i ON i.id = r.instance_id LEFT JOIN transfers t ON t.id = r.transfer_id
		WHERE r.state = 'wanted' AND (t.state IN ('failed', 'cancelled') OR (r.transfer_id IS NULL AND (
			i.agent_id IS NULL OR i.placement <> r.placement OR i.removed_at IS NOT NULL)))
		ORDER BY r.id LIMIT $1 FOR UPDATE OF r SKIP LOCKED`

	const present = `
		SELECT ` + requestColumns + ` FROM asset_requests r
		WHERE r.state = 'wanted' AND r.transfer_id IS NULL AND EXISTS (
			SELECT 1 FROM asset_versions v JOIN asset_objects o ON o.id = v.object_id AND o.discarded_at IS NULL
			WHERE o.workspace_id = r.workspace_id AND o.digest = r.digest AND v.verification = 'confirmed')
		ORDER BY r.id LIMIT 1 FOR UPDATE OF r SKIP LOCKED`

	const forget = "DELETE FROM asset_requests WHERE finished_at < now() - $1::interval"

	if _, err := handler.pool.Exec(ctx, resume); err != nil {
		return fmt.Errorf("resume requests: %w", err)
	}

	if _, err := handler.pool.Exec(ctx, forget, requestRetention); err != nil {
		return fmt.Errorf("forget requests: %w", err)
	}

	ctx = access.Attach(ctx, access.System)

	err := handler.drain(ctx, func(tx pgx.Tx) (int, error) {
		found, err := collect(ctx, tx, func(row pgx.CollectableRow) (Errand, error) {
			var cause string

			errand, err := readErrand(row, &cause)

			errand.Code = cause

			return errand, err
		}, broken, batchSize)

		if err != nil {
			return 0, err
		}

		for _, errand := range found {
			if err := handler.fail(ctx, tx, errand, errand.Code); err != nil {
				return 0, err
			}
		}

		return len(found), nil
	})

	if err != nil {
		return err
	}

	// Each has a transaction of its own, because publishing locks the asset.
	for more := true; more; {
		err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
			found, err := collect(ctx, tx, scanErrand, present)

			if err != nil || len(found) == 0 {
				more = false

				return err
			}

			origin, err := findOrigin(ctx, tx, found[0])

			if err != nil {
				return err
			}

			if refused, err := handler.verify(ctx, tx, found[0], origin); refused != nil || err != nil {
				return err
			}

			// The content can have been collected since the statement above.
			more, err = handler.reuse(ctx, tx, &found[0])

			return err
		})

		if err != nil {
			return err
		}
	}

	return nil
}

// verify repeats the checks of the author, who may have lost a permission since. A refusal has ended the request, and
// is returned beside a check that failed.
func (handler *Handler) verify(ctx context.Context, tx pgx.Tx, errand Errand, origin origin) (error, error) {
	err := errand.admit(ctx, tx, origin)

	var refused *fault.Error

	if !errors.As(err, &refused) || refused.Status >= http.StatusInternalServerError {
		return nil, err
	}

	return fault.Missing("upload"), handler.fail(ctx, tx, errand, "forbidden")
}

// admit requires what reading the file and changing the destination take. The server decides itself for the system.
func (errand Errand) admit(ctx context.Context, source database.Source, origin origin) error {
	author := errand.author

	if author.Kind == access.KindSystem {
		return nil
	}

	if err := transfers.Usable(ctx, source, author); err != nil {
		return err
	}

	ctx = access.Attach(ctx, author)

	err := access.Require(ctx, source, access.Request{
		Workspace: errand.Workspace, Permission: access.FileRead, Scope: origin.application,
		Environment: &origin.environment, Instance: errand.Instance,
	})

	if err != nil {
		return err
	}

	if _, err := errand.protect(ctx, source); err != nil {
		return err
	}

	return access.Require(ctx, source, access.Request{
		Workspace: errand.Workspace, Permission: access.ConfigWrite, Scope: errand.Scope,
	})
}

// protect returns the paths that the author may not reach, and refuses a request for one of them. A transfer has to
// record them, because it ends when they change.
func (errand Errand) protect(ctx context.Context, source database.Source) ([]protection.Rule, error) {
	if errand.author.Kind == access.KindSystem {
		return nil, nil
	}

	ctx = access.Attach(ctx, errand.author)
	permitted, err := protections.Permit(ctx, source, errand.Workspace, errand.Instance)

	if err != nil {
		return nil, err
	}

	guard, err := protection.New(permitted.Rules)

	if err != nil {
		return nil, fmt.Errorf("compile protected paths: %w", err)
	}

	if rule, covered := guard.Match("", errand.Path); covered {
		return nil, protections.Refuse("", errand.Path, rule)
	}

	return permitted.Rules, nil
}

func (handler *Handler) fail(ctx context.Context, tx pgx.Tx, errand Errand, code string) error {
	const statement = "UPDATE asset_requests SET state = 'failed', code = $2, finished_at = now() WHERE id = $1"

	origin, err := findOrigin(ctx, tx, errand)

	if err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, statement, errand.ID, code); err != nil {
		return fmt.Errorf("end request: %w", err)
	}

	record := errand.describe(origin)
	record.Outcome, record.Code = audit.Failed, code

	if err := audit.Write(access.Attach(ctx, access.System), tx, record); err != nil {
		return err
	}

	return handler.inform(ctx, tx, errand.Workspace, errand.Digest)
}

// describe belongs to the application, whose readers may see the path.
func (errand Errand) describe(origin origin) audit.Record {
	return audit.Record{
		Workspace: errand.Workspace, Action: "asset.requested", Kind: "instance", Resource: errand.Instance,
		Scope: origin.application, Environment: &origin.environment, Details: map[string]any{
			"path": errand.Path, "digest": errand.Digest, "size": errand.Size, "name": errand.Name, "holder": errand.Holder,
			"scopeId": errand.Scope,
		},
	}
}

// origin is where the instance of a request belongs at present.
type origin struct {
	application uuid.UUID

	environment uuid.UUID

	// agent is zero when the instance has none.
	agent uuid.UUID
}

func findOrigin(ctx context.Context, source database.Source, errand Errand) (origin, error) {
	const statement = `
		SELECT application_id, environment_id, coalesce(agent_id, '00000000-0000-0000-0000-000000000000')
		FROM instances WHERE workspace_id = $1 AND id = $2`

	var found origin

	err := source.QueryRow(ctx, statement, errand.Workspace, errand.Instance).
		Scan(&found.application, &found.environment, &found.agent)

	if errors.Is(err, pgx.ErrNoRows) {
		return origin{}, fault.Missing("instance")
	}

	if err != nil {
		return origin{}, fmt.Errorf("read instance: %w", err)
	}

	return found, nil
}

// lockUploads serialises the decisions about which uploads begin in a workspace.
func lockUploads(ctx context.Context, tx pgx.Tx, workspace uuid.UUID) error {
	const statement = "SELECT pg_advisory_xact_lock(hashtextextended('asset_uploads' || $1::text, 0))"

	if _, err := tx.Exec(ctx, statement, workspace); err != nil {
		return fmt.Errorf("lock uploads: %w", err)
	}

	return nil
}

// stopTransfer cancels a transfer, and returns false when it can no longer be cancelled.
func stopTransfer(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID) (bool, error) {
	transfer, err := transfers.Lock(ctx, tx, workspace, id)

	if err != nil || transfer.Ended() {
		return false, err
	}

	return true, transfers.Cancel(ctx, tx, transfer)
}

// readErrand reads the request columns of a row, and whatever follows them into the extra fields.
func readErrand(row pgx.CollectableRow, extra ...any) (Errand, error) {
	var errand Errand
	var asset, author, owner *uuid.UUID
	var version *int
	var name *string

	err := row.Scan(append([]any{
		&errand.ID, &errand.Workspace, &errand.Instance, &errand.Placement, &errand.Path, &errand.Digest, &errand.Size,
		&errand.Scope, &errand.Name, &errand.Label, &errand.Holder, &errand.Reference, &errand.state, &errand.transfer,
		&errand.Code, &asset, &version, &errand.author.Kind, &author, &errand.author.Name, &owner, &name,
	}, extra...)...)

	if asset != nil && version != nil {
		errand.Published = &Published{Asset: *asset, Version: *version}
	}

	if author != nil {
		errand.author.ID = *author
	}

	if owner != nil {
		errand.author.Owner = *owner
	}

	if name != nil {
		errand.author.OwnerName = *name
	}

	if errand.author.Kind == access.KindToken {
		errand.author.Workspace = errand.Workspace
	}

	return errand, err
}

func scanErrand(row pgx.CollectableRow) (Errand, error) {
	return readErrand(row)
}
