package transfers

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/events"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/protection"
	"github.com/vontask/runtime/internal/protocol"
)

// Kinds of ends.
const (
	KindClient = "client"

	KindAgent = "agent"

	KindObject = "object"
)

const (
	stateWaiting = "waiting"

	stateRunning = "running"

	statePaused = "paused"

	stateVerifying = "verifying"

	statePlacing = "placing"

	stateSucceeded = "succeeded"

	stateFailed = "failed"

	stateCancelled = "cancelled"

	stateExpired = "expired"
)

const (
	routeStorage = "storage"
)

const (
	reasonAway = "participant_away"

	reasonSlot = "no_slot"
)

const (
	// partFloor is the part size unless the operator prefers another, and partLeast is the smallest that stores accept
	// before the last part. partCount stays below the 10,000 parts that S3 accepts.
	partFloor = 16 << 20

	partLeast = 5 << 20

	partUnit = 1 << 20

	partCount = 9000

	// longestPause is how long a transfer without progress is kept, however often it is paused.
	longestPause = 7 * 24 * time.Hour

	transferColumns = `
		t.id, t.workspace_id, t.purpose, t.class, t.state, t.reason, t.code, t.route, t.size, t.part_size, t.digest,
		t.calculated, t.received, t.rate, t.spans, t.progress, t.progress_format, t.profile, t.object_key,
		t.session, t.author_kind, t.author_id, t.author_name, t.owner_id, t.owner_name, t.created_at, t.started_at,
		t.progressed_at, t.expires_at, t.finished_at, t.verified`

	endColumns = `
		e.transfer_id, e.side, e.kind, e.scope_id, e.environment_id, e.permission, e.agent_id, e.instance_id,
		e.placement, e.details, e.attempt, e.claimed_at, coalesce(e.claimed_until > clock_timestamp(), false),
		e.claimed_at < clock_timestamp() - interval '30 seconds'`
)

// Details describe a file of an instance, or name an object.
type Details struct {
	Volume string `json:"volume,omitempty"`

	Path string `json:"path,omitempty"`

	Reveal bool `json:"reveal,omitempty"`

	Protected []protection.Rule `json:"protected,omitempty"`

	Managed bool `json:"managed,omitempty"`

	Replace bool `json:"replace,omitempty"`

	Expected *string `json:"expected,omitempty"`

	Snapshot bool `json:"snapshot,omitempty"`

	// Archive means that Path is a folder, which is packed while it is sent.
	Archive bool `json:"archive,omitempty"`

	// Rendered is set once the source has said that it holds something Runtime rendered.
	Rendered bool `json:"rendered,omitempty"`

	// Disclosed is set once the audit log says that a client receives the content.
	Disclosed bool `json:"disclosed,omitempty"`

	// ManifestOf names the archive transfer whose file list a backup sends as a separate object.
	ManifestOf string `json:"manifestOf,omitempty"`

	// Exclude lists paths left out of a backup archive.
	Exclude []string `json:"exclude,omitempty"`

	// Volumes selects the persistent volumes included in a backup archive.
	Volumes []string `json:"volumes,omitempty"`

	// TreeID, TreePass, and TreeCommit describe one pass of a tree move or clone.
	TreeID string `json:"treeId,omitempty"`

	TreePass string `json:"treePass,omitempty"`

	TreeCommit bool `json:"treeCommit,omitempty"`
}

// End is one of the two sides of a transfer. Agent, Instance, and Placement are set only for an agent. An end without a
// permission belongs to the author alone.
type End struct {
	Kind string

	Scope uuid.UUID

	Environment *uuid.UUID

	Permission access.Permission

	Agent uuid.UUID

	Instance uuid.UUID

	Placement int64

	Details Details

	side protocol.TransferSide

	attempt int64

	claimed bool

	// overdue means that the claim is older than the time for which one end waits for the other.
	overdue bool
}

// Transfer is the record of one large file on its way.
type Transfer struct {
	ID uuid.UUID

	Workspace uuid.UUID

	Purpose string

	Class int

	State string

	Reason *string

	Code *string

	Route string

	Size *int64

	PartSize *int64

	Digest *string

	Received int64

	Author access.Principal

	Source End

	Target End

	calculated *string

	rate int64

	spans []protocol.TransferSpan

	progress []byte

	format *string

	// profile and key say where an object is stored.
	profile *string

	key *string

	session *string

	created time.Time

	started *time.Time

	progressed time.Time

	expires time.Time

	finished *time.Time

	// verified is how far the server has read an object back, or nil unless parts went straight to storage.
	verified *int64
}

// Draft describes a transfer that is about to begin.
type Draft struct {
	Workspace uuid.UUID

	Purpose string

	Class int

	Source End

	Target End

	// Size is nil until the source has found out. Digest may be declared later.
	Size *int64

	Digest string

	// Profile names the storage of a target in storage, whatever later transfers use.
	Profile string

	// Internal allows the system to be the author. Whoever sets it has decided what may be moved, because the system holds
	// no permissions that could be checked.
	Internal bool

	// Key names the object that a target in storage is written to. It must contain the ID as its last element.
	Key func(id uuid.UUID) string
}

// Ended reports whether the transfer has reached a final state.
func (transfer *Transfer) Ended() bool {
	return transfer.finished != nil
}

// Succeeded reports whether the content is in place.
func (transfer *Transfer) Succeeded() bool {
	return transfer.State == stateSucceeded
}

// Verifying reports whether the server still has to read back what was sent straight to storage.
func (transfer *Transfer) Verifying() bool {
	return transfer.verified != nil && !transfer.Ended()
}

// Expires returns when the transfer ends unless it makes progress.
func (transfer *Transfer) Expires() time.Time {
	return transfer.expires
}

func (transfer *Transfer) complete() bool {
	return transfer.Size != nil && transfer.Received == *transfer.Size
}

func (transfer *Transfer) end(side protocol.TransferSide) *End {
	if side == protocol.TransferSource {
		return &transfer.Source
	}

	return &transfer.Target
}

// live reports whether an end takes part at present. Storage always does.
func (end *End) live() bool {
	return end.Kind == KindObject || end.claimed
}

// supplied reports whether an agent sends the content to storage. Nobody asks for the parts then, and the server
// finishes the object by itself.
func (transfer *Transfer) supplied() bool {
	return transfer.Source.Kind == KindAgent && transfer.Target.Kind == KindObject
}

// needs reports whether the transfer cannot continue without the given end.
func (transfer *Transfer) needs(side protocol.TransferSide) bool {
	return side == protocol.TransferTarget || !transfer.complete() || transfer.Digest == nil
}

// delivered reports whether a client has been sent everything, so that only its silence or its approval is missing.
func (transfer *Transfer) delivered() bool {
	return transfer.Target.Kind == KindClient && transfer.complete() && transfer.Digest != nil &&
		transfer.Source.Details.Disclosed
}

// passed returns the offset before which a client cannot ask for an archive again. Some of what was sent stays
// available, because a connection that breaks loses what was on its way.
func (transfer *Transfer) passed() int64 {
	const reserve = 2

	if !transfer.Source.Details.Archive || len(transfer.spans) == 0 || transfer.spans[0].Offset != 0 {
		return 0
	}

	return max(transfer.spans[0].Size / *transfer.PartSize - reserve, 0) * *transfer.PartSize
}

// partAt returns the size of the part at an offset, or false when no part begins there. Until the size of the content is
// known, every part counts as a full one.
func (transfer *Transfer) partAt(offset int64) (int64, bool) {
	if transfer.PartSize != nil && transfer.Size == nil {
		return *transfer.PartSize, offset >= 0 && offset%*transfer.PartSize == 0
	}

	if transfer.Size == nil || offset < 0 || offset >= *transfer.Size || offset%*transfer.PartSize != 0 {
		return 0, false
	}

	return min(*transfer.PartSize, *transfer.Size-offset), true
}

// ChoosePart returns whole mebibytes: the preferred size, or as much more as it takes for the content to fit in the
// number of parts that storage accepts, and never more than the largest request. It reports false when the content
// cannot fit within both.
func (limits Limits) ChoosePart(size int64) (int64, bool) {
	needed := size / partCount

	if size%partCount > 0 {
		needed++
	}

	needed = (needed + partUnit - 1) / partUnit * partUnit

	preferred := (max(limits.Part, partLeast) + partUnit - 1) / partUnit * partUnit
	part := max(preferred, needed)

	if limits.Request == 0 {
		return part, true
	}

	ceiling := limits.Request / partUnit * partUnit

	return min(part, ceiling), needed <= ceiling
}

// Begin records a transfer that its author may make, and audits nothing until it starts. The caller has checked what
// the ends refer to.
func (handler *Handler) Begin(ctx context.Context, tx pgx.Tx, draft Draft) (*Transfer, error) {
	const serialise = "SELECT pg_advisory_xact_lock(hashtextextended('transfers' || $1::text, 0))"

	const count = "SELECT count(*) FROM transfers WHERE workspace_id = $1 AND finished_at IS NULL"

	const insert = `
		INSERT INTO transfers (id, workspace_id, purpose, class, state, reason, size, part_size, digest, object_key,
			author_kind, author_id, author_name, owner_id, owner_name, expires_at, profile)
		VALUES ($1, $2, $3, $4, 'waiting', 'participant_away', $5, $6, nullif($7, ''), $8, $9, $10, $11, $12,
			nullif($13, ''), now() + $14::interval, nullif($15, ''))`

	const connect = `
		INSERT INTO transfer_ends (transfer_id, side, workspace_id, kind, scope_id, environment_id, permission, agent_id,
			instance_id, placement, details)
		VALUES ($1, $2, $3, $4, $5, $6, nullif($7, ''), $8, $9, $10, $11)`

	ends := []*End{&draft.Source, &draft.Target}
	author := access.Current(ctx)
	exempt := draft.Internal && author.Kind == access.KindSystem

	for _, end := range ends {
		if !exempt {
			if err := admit(ctx, tx, draft.Workspace, end); err != nil {
				return nil, err
			}
		}

		if end.Kind != KindAgent {
			continue
		}

		able, err := Able(ctx, tx, end.Agent)

		if err != nil {
			return nil, err
		}

		if !able {
			return nil, fault.Conflict("transfer_unsupported", "The agent of this instance cannot take part in transfers.")
		}
	}

	if _, err := tx.Exec(ctx, serialise, draft.Workspace); err != nil {
		return nil, fmt.Errorf("lock transfers: %w", err)
	}

	var open int

	if err := tx.QueryRow(ctx, count, draft.Workspace).Scan(&open); err != nil {
		return nil, fmt.Errorf("count transfers: %w", err)
	}

	if open >= handler.limits.Workspace {
		return nil, fault.New(
			http.StatusTooManyRequests, "transfer_limit",
			"This workspace has too many unfinished transfers. Finish or cancel one first.",
		).Detailed(map[string]any{"limit": handler.limits.Workspace})
	}

	var part *int64

	if draft.Size != nil {
		if handler.exceeds(*draft.Size) {
			return nil, handler.oversized()
		}

		chosen, fits := handler.limits.ChoosePart(*draft.Size)

		if !fits {
			return nil, handler.unsendable()
		}

		part = &chosen
	}

	id, err := uuid.NewV7()

	if err != nil {
		return nil, fmt.Errorf("create transfer ID: %w", err)
	}

	var key *string

	if draft.Key != nil {
		key = new(draft.Key(id))
	}

	_, err = tx.Exec(
		ctx, insert, id, draft.Workspace, draft.Purpose, draft.Class, draft.Size, part, draft.Digest, key, author.Kind,
		author.ID, author.Name, optional(author.Owner), author.OwnerName, handler.limits.Expiry,
		draft.Profile,
	)

	if err != nil {
		return nil, fmt.Errorf("create transfer: %w", err)
	}

	for index, side := range []protocol.TransferSide{protocol.TransferSource, protocol.TransferTarget} {
		end := ends[index]

		var placement *int64

		if end.Kind == KindAgent {
			placement = &end.Placement
		}

		_, err := tx.Exec(
			ctx, connect, id, side, draft.Workspace, end.Kind, optional(end.Scope), end.Environment, end.Permission,
			optional(end.Agent), optional(end.Instance), placement, end.Details,
		)

		if err != nil {
			return nil, fmt.Errorf("create end of transfer: %w", err)
		}

		if end.Kind == KindAgent {
			if err := notify(ctx, tx, end.Agent); err != nil {
				return nil, err
			}
		}
	}

	return find(ctx, tx, draft.Workspace, id, false)
}

// Able reports whether an agent takes part in transfers.
func Able(ctx context.Context, source database.Source, agent uuid.UUID) (bool, error) {
	const statement = "SELECT EXISTS (SELECT 1 FROM agents WHERE id = $1 AND revoked_at IS NULL AND $2 = ANY (capabilities))"

	var able bool

	if err := source.QueryRow(ctx, statement, agent, protocol.CapabilityTransfers).Scan(&able); err != nil {
		return false, fmt.Errorf("read capabilities of agent: %w", err)
	}

	return able, nil
}

// Find reads one transfer without checking who asks.
func (handler *Handler) Find(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
) (*Transfer, error) {
	return find(ctx, source, workspace, id, false)
}

func find(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
	lock bool,
) (*Transfer, error) {
	statement := "SELECT " + transferColumns + " FROM transfers t WHERE t.workspace_id = $1 AND t.id = $2"

	if lock {
		statement += " FOR UPDATE"
	}

	found, err := collect(ctx, source, scanTransfer, statement, workspace, id)

	if err != nil {
		return nil, err
	}

	if len(found) == 0 {
		return nil, fault.Missing("transfer")
	}

	return found[0], attach(ctx, source, found, lock)
}

// attach reads the ends in a second statement, so that a caller who holds the lock sees what the previous one wrote.
func attach(ctx context.Context, source database.Source, transfers []*Transfer, lock bool) error {
	statement := "SELECT " + endColumns + " FROM transfer_ends e WHERE e.transfer_id = ANY ($1) ORDER BY e.transfer_id, e.side"

	if lock {
		statement += " FOR UPDATE"
	}

	index := make(map[uuid.UUID]*Transfer, len(transfers))
	keys := make([]uuid.UUID, len(transfers))

	for position, transfer := range transfers {
		index[transfer.ID] = transfer
		keys[position] = transfer.ID
	}

	_, err := collect(ctx, source, func(row pgx.CollectableRow) (bool, error) {
		var id uuid.UUID
		var scope, agent, instance *uuid.UUID
		var permission *string
		var placement *int64
		var overdue *bool
		var claimed *time.Time
		var end End

		err := row.Scan(
			&id, &end.side, &end.Kind, &scope, &end.Environment, &permission, &agent, &instance, &placement, &end.Details,
			&end.attempt, &claimed, &end.claimed, &overdue,
		)

		if err != nil {
			return false, err
		}

		end.Scope, end.Agent, end.Instance = value(scope), value(agent), value(instance)
		end.Permission = access.Permission(value(permission))
		end.Placement, end.overdue = value(placement), value(overdue)

		*index[id].end(end.side) = end

		return true, nil
	}, statement, keys)

	return err
}

func scanTransfer(row pgx.CollectableRow) (*Transfer, error) {
	found := &Transfer{}

	var owner *uuid.UUID
	var name *string

	err := row.Scan(
		&found.ID, &found.Workspace, &found.Purpose, &found.Class, &found.State, &found.Reason, &found.Code, &found.Route,
		&found.Size, &found.PartSize, &found.Digest, &found.calculated, &found.Received, &found.rate, &found.spans,
		&found.progress, &found.format, &found.profile, &found.key, &found.session, &found.Author.Kind,
		&found.Author.ID, &found.Author.Name, &owner, &name, &found.created, &found.started, &found.progressed, &found.expires,
		&found.finished, &found.verified,
	)

	found.Author.Owner, found.Author.OwnerName = value(owner), value(name)

	if found.Author.Kind == access.KindToken {
		found.Author.Workspace = found.Workspace
	}

	return found, err
}

// alter changes one transfer while it is locked.
func (handler *Handler) alter(
	ctx context.Context,
	workspace uuid.UUID,
	id uuid.UUID,
	change func(tx pgx.Tx, transfer *Transfer) error,
) error {
	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		transfer, err := find(ctx, tx, workspace, id, true)

		if err != nil {
			return err
		}

		return change(tx, transfer)
	})
}

// move gives a transfer another state that is not final. The first move to running is what the audit log calls started.
func move(ctx context.Context, tx pgx.Tx, transfer *Transfer, state string, reason string) error {
	const statement = `
		UPDATE transfers SET state = $2, reason = nullif($3, ''), rate = CASE WHEN $2 = 'running' THEN rate ELSE 0 END,
			started_at = CASE WHEN $2 = 'running' THEN coalesce(started_at, now()) ELSE started_at END
		WHERE id = $1`

	if transfer.State == state && value(transfer.Reason) == reason {
		return nil
	}

	if _, err := tx.Exec(ctx, statement, transfer.ID, state, reason); err != nil {
		return fmt.Errorf("change state of transfer: %w", err)
	}

	transfer.State, transfer.Reason = state, optional(reason)

	if state == stateRunning && transfer.started == nil {
		transfer.started = new(time.Now())

		record := describe(transfer, "transfer.started")

		if err := audit.Write(access.Attach(ctx, transfer.Author), tx, record); err != nil {
			return err
		}
	} else if err := publish(ctx, tx, transfer); err != nil {
		return err
	}

	return notify(ctx, tx, transfer.ID)
}

// publish tells the workspace that the state changed. Actions that the audit log records publish an event of their own.
func publish(ctx context.Context, tx pgx.Tx, transfer *Transfer) error {
	place := principalEnd(transfer)

	return events.Append(ctx, tx, events.Event{
		Workspace: transfer.Workspace, Type: "transfer.changed", Resource: transfer.ID, Scope: place.Scope,
		Environment: place.Environment,
	})
}

// finish ends a transfer. The principal of the context is recorded as whoever ended it.
func finish(ctx context.Context, tx pgx.Tx, transfer *Transfer, state string, code string) error {
	const statement = `
		UPDATE transfers SET state = $2, code = nullif($3, ''), reason = NULL, rate = 0, finished_at = now() WHERE id = $1`

	const release = "DELETE FROM transfer_relays WHERE transfer_id = $1"

	if _, err := tx.Exec(ctx, statement, transfer.ID, state, code); err != nil {
		return fmt.Errorf("end transfer: %w", err)
	}

	if _, err := tx.Exec(ctx, release, transfer.ID); err != nil {
		return fmt.Errorf("end transfer: %w", err)
	}

	transfer.State, transfer.Code, transfer.Reason, transfer.finished = state, optional(code), nil, new(time.Now())

	record := describe(transfer, "transfer.failed")
	record.Outcome, record.Code = audit.Failed, code

	switch state {
	case stateSucceeded:
		record.Action, record.Outcome = "transfer.completed", audit.Succeeded
	case stateCancelled:
		record.Action, record.Outcome = "transfer.cancelled", audit.Succeeded

		if code != "" {
			record.Outcome = audit.Denied
		}
	}

	if err := audit.Write(ctx, tx, record); err != nil {
		return err
	}

	if err := settleUpload(ctx, tx, transfer); err != nil {
		return err
	}

	for _, end := range []*End{&transfer.Source, &transfer.Target} {
		if end.Kind != KindAgent {
			continue
		}

		if err := notify(ctx, tx, end.Agent); err != nil {
			return err
		}
	}

	return notify(ctx, tx, transfer.ID)
}

// describe names the path only of the end whose scope the record belongs to, because its readers may not see the other.
func describe(transfer *Transfer, action string) audit.Record {
	place := principalEnd(transfer)
	details := map[string]any{"purpose": transfer.Purpose, "route": transfer.Route}

	if transfer.Size != nil {
		details["size"] = *transfer.Size
	}

	if transfer.Digest != nil {
		details["digest"] = *transfer.Digest
	}

	for side, end := range map[string]*End{"source": &transfer.Source, "target": &transfer.Target} {
		described := map[string]any{"kind": end.Kind}

		if end.Instance != uuid.Nil {
			described["instanceId"] = end.Instance
		}

		if end == place && end.Details.Path != "" {
			described["path"] = end.Details.Path
		}

		details[side] = described
	}

	return audit.Record{
		Workspace: transfer.Workspace, Action: action, Kind: "transfer", Resource: transfer.ID, Scope: place.Scope,
		Environment: place.Environment, Details: details,
	}
}

// principalEnd is the end that is changed, or the one that is read when the content goes to a client.
func principalEnd(transfer *Transfer) *End {
	if transfer.Target.Permission != "" {
		return &transfer.Target
	}

	return &transfer.Source
}

func (handler *Handler) exceeds(size int64) bool {
	return (handler.limits.Size > 0 && size > handler.limits.Size) || size > math.MaxInt64-partFloor
}

func (handler *Handler) oversized() error {
	return fault.New(
		http.StatusRequestEntityTooLarge, "transfer_too_large", "The content is larger than this installation allows.",
	).Detailed(map[string]any{"setting": "RUNTIME_TRANSFER_LIMIT_BYTES", "limit": handler.limits.Size})
}

func (handler *Handler) unsendable() error {
	ceiling := handler.limits.Request / partUnit * partUnit

	return fault.New(
		http.StatusRequestEntityTooLarge, "transfer_too_large",
		"The content cannot be sent in requests as small as the proxy in front of this installation accepts.",
	).Detailed(map[string]any{"setting": "RUNTIME_TRANSFER_REQUEST_BYTES", "limit": ceiling * partCount})
}

func collect[Item any](
	ctx context.Context,
	source database.Source,
	scan pgx.RowToFunc[Item],
	statement string,
	arguments ...any,
) ([]Item, error) {
	rows, err := source.Query(ctx, statement, arguments...)

	if err != nil {
		return nil, fmt.Errorf("query transfers: %w", err)
	}

	items, err := pgx.CollectRows(rows, scan)

	if err != nil {
		return nil, fmt.Errorf("query transfers: %w", err)
	}

	return items, nil
}

func optional[Value comparable](present Value) *Value {
	var zero Value

	if present == zero {
		return nil
	}

	return &present
}

func value[Value any](pointer *Value) Value {
	if pointer == nil {
		var zero Value

		return zero
	}

	return *pointer
}

func isCode(err error, code string) bool {
	var failure *fault.Error

	return errors.As(err, &failure) && failure.Code == code
}
