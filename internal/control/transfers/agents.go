package transfers

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	// candidateCount is how many transfers one look for work considers.
	candidateCount = 5

	// spanLimit is more runs than a transfer has parts.
	spanLimit = partCount + 1

	// awaited is true for a transfer, t, one of whose parts somebody waits for.
	awaited = "EXISTS (SELECT 1 FROM transfer_relays r WHERE r.transfer_id = t.id AND r." + fresh + ")"

	// present is true for an agent, a, that has reported recently enough to take part.
	present = "a.revoked_at IS NULL AND a.reported_at > now() - interval '90 seconds'"
)

var codePattern = regexp.MustCompile(`^[a-z][a-z_]{0,63}$`)

// courier is an agent that has proved its identity.
type courier struct {
	id uuid.UUID

	workspace uuid.UUID
}

// ServeAgent answers a request below protocol.PathTransfers from an agent that the caller has authenticated.
func (handler *Handler) ServeAgent(w http.ResponseWriter, r *http.Request, agent uuid.UUID, workspace uuid.UUID) error {
	control := http.NewResponseController(w)

	_ = control.SetReadDeadline(time.Now().Add(stallLimit))
	_ = control.SetWriteDeadline(time.Now().Add(holdLimit + stallLimit))

	caller := courier{id: agent, workspace: workspace}
	segments := strings.Split(strings.TrimPrefix(r.URL.Path, protocol.PathTransfers+"/"), "/")

	if len(segments) == 1 && segments[0] == "claims" && r.Method == http.MethodPost {
		return serve(w, r, func(ctx context.Context, query protocol.TransferQuery) (any, error) {
			return handler.offer(ctx, caller, query)
		})
	}

	id, err := uuid.Parse(segments[0])

	if err != nil || len(segments) < 2 {
		return fault.Missing("endpoint")
	}

	switch route := r.Method + " " + segments[1]; {
	case len(segments) == 3 && (route == "GET parts" || route == "PUT parts"):
		return handler.servePart(w, r, caller, id, segments[2])
	case len(segments) != 2:
	case route == "POST renewals":
		return serve(w, r, func(ctx context.Context, renewal protocol.TransferRenewal) (any, error) {
			return handler.renew(ctx, caller, id, renewal)
		})
	case route == "POST wanted":
		return serve(w, r, func(ctx context.Context, wanted protocol.TransferWanted) (any, error) {
			return handler.want(ctx, caller, id, wanted)
		})
	case route == "POST results":
		return serve(w, r, func(ctx context.Context, result protocol.TransferResult) (any, error) {
			return struct{}{}, handler.settleResult(ctx, caller, id, result)
		})
	}

	return fault.Missing("endpoint")
}

// serve decodes a message. It accepts unknown properties, because a newer agent may add them.
func serve[Message any](
	w http.ResponseWriter,
	r *http.Request,
	work func(ctx context.Context, message Message) (any, error),
) error {
	var message Message

	if err := json.NewDecoder(r.Body).Decode(&message); err != nil {
		return fault.Invalid("The request body is not valid JSON for this endpoint.")
	}

	// The server watches the connection while the request waits, and a deadline would look like an agent that has left.
	_ = http.NewResponseController(w).SetReadDeadline(time.Time{})

	answer, err := work(r.Context(), message)

	if err != nil {
		return err
	}

	w.Header().Set("Cache-Control", "no-store")

	httpapi.Respond(w, r, http.StatusOK, answer)

	return nil
}

// offer waits for one end that the agent can work on. It holds no database connection while it waits.
func (handler *Handler) offer(
	ctx context.Context,
	caller courier,
	query protocol.TransferQuery,
) (protocol.TransferOffer, error) {
	signal, leave := handler.signals.join(caller.id)

	defer leave()

	deadline := time.Now().Add(min(time.Duration(max(query.WaitSeconds, 0))*time.Second, holdLimit))

	if query.Fresh {
		const forget = "UPDATE transfer_ends SET claimed_until = NULL WHERE agent_id = $1 AND claimed_until > now()"

		if _, err := handler.pool.Exec(ctx, forget, caller.id); err != nil {
			return protocol.TransferOffer{}, fmt.Errorf("release claims of agent: %w", err)
		}
	}

	offer, err := handler.recall(ctx, caller, query.Held)

	if err != nil || len(offer.Ended) > 0 {
		return offer, err
	}

	for {
		offer.Transfer, err = handler.claimEnd(ctx, caller, query.Urgent)

		if err != nil || offer.Transfer != nil {
			return offer, err
		}

		again, err := handler.wait(ctx, signal, deadline)

		if err != nil || !again {
			return offer, err
		}

		// A transfer that ended while this offer waited is named at once, so that its files are not kept until the next
		// offer comes round.
		recalled, err := handler.recall(ctx, caller, query.Held)

		if err != nil {
			return offer, err
		}

		if len(recalled.Ended) > 0 || len(recalled.Unknown) > 0 {
			return recalled, nil
		}
	}
}

// recall tells an agent which of the files it keeps are no longer needed.
func (handler *Handler) recall(ctx context.Context, caller courier, held []string) (protocol.TransferOffer, error) {
	const statement = `
		SELECT h.id::text, t.id IS NULL
		FROM unnest($2::uuid[]) AS h (id)
		LEFT JOIN transfer_ends e ON e.transfer_id = h.id AND e.agent_id = $1
		LEFT JOIN transfers t ON t.id = e.transfer_id
		WHERE t.id IS NULL OR t.finished_at IS NOT NULL
		GROUP BY h.id, t.id`

	var offer protocol.TransferOffer

	if len(held) == 0 {
		return offer, nil
	}

	keys := make([]uuid.UUID, 0, len(held))

	for _, name := range held[:min(len(held), 1000)] {
		if key, err := uuid.Parse(name); err == nil {
			keys = append(keys, key)
		}
	}

	_, err := collect(ctx, handler.pool, func(row pgx.CollectableRow) (string, error) {
		var name string
		var unknown bool

		err := row.Scan(&name, &unknown)

		if unknown {
			offer.Unknown = append(offer.Unknown, name)
		} else {
			offer.Ended = append(offer.Ended, name)
		}

		return name, err
	}, statement, caller.id, keys)

	return offer, err
}

// claimEnd gives the agent an end of the transfer whose turn it is, or nil when there is nothing to do.
func (handler *Handler) claimEnd(ctx context.Context, caller courier, urgent bool) (*protocol.Transfer, error) {
	const statement = `
		SELECT t.id, e.side FROM transfer_ends e
		JOIN transfers t ON t.id = e.transfer_id
		JOIN transfer_ends o ON o.transfer_id = e.transfer_id AND o.side <> e.side
		LEFT JOIN agents a ON a.id = o.agent_id
		WHERE e.agent_id = $1 AND t.finished_at IS NULL AND t.state <> 'paused' AND (NOT $2 OR t.class <= 1)
			AND (e.claimed_until IS NULL OR e.claimed_until < now()) AND (e.retry_at IS NULL OR e.retry_at <= now())
			AND CASE e.side
				WHEN 'source' THEN t.received IS DISTINCT FROM t.size OR t.digest IS NULL OR ` + awaited + `
				ELSE t.size IS NOT NULL END
			AND ((e.side = 'target' AND t.received = t.size AND t.digest IS NOT NULL) OR CASE o.kind
				WHEN 'object' THEN true
				WHEN 'client' THEN o.claimed_until > now() OR (e.side = 'source' AND t.received = t.size)
				ELSE ` + present + ` END)
		ORDER BY t.class, t.served_at NULLS FIRST, t.id LIMIT $3`

	type candidate struct {
		id uuid.UUID

		side protocol.TransferSide
	}

	found, err := collect(ctx, handler.pool, func(row pgx.CollectableRow) (found candidate, err error) {
		err = row.Scan(&found.id, &found.side)

		return found, err
	}, statement, caller.id, urgent, candidateCount)

	if err != nil {
		return nil, err
	}

	for _, candidate := range found {
		claimed, err := handler.claimSide(ctx, caller, candidate.id, candidate.side)

		if claimed != nil || err != nil {
			return claimed, err
		}
	}

	return nil, nil
}

func (handler *Handler) claimSide(
	ctx context.Context,
	caller courier,
	id uuid.UUID,
	side protocol.TransferSide,
) (*protocol.Transfer, error) {
	const claim = `
		UPDATE transfer_ends SET attempt = attempt + 1, claimed_at = clock_timestamp(), retry_at = NULL,
			claimed_until = clock_timestamp() + $3::interval
		WHERE transfer_id = $1 AND side = $2 RETURNING attempt`

	const serve = "UPDATE transfers SET served_at = clock_timestamp() WHERE id = $1"

	var claimed *protocol.Transfer

	err := handler.alter(ctx, caller.workspace, id, func(tx pgx.Tx, transfer *Transfer) error {
		end := transfer.end(side)

		if transfer.Ended() || transfer.State == statePaused || end.claimed || end.Agent != caller.id {
			return nil
		}

		stopped, err := handler.examine(ctx, tx, transfer)

		if err != nil || stopped {
			return err
		}

		if err := tx.QueryRow(ctx, claim, transfer.ID, side, protocol.LeaseDuration).Scan(&end.attempt); err != nil {
			return fmt.Errorf("claim end of transfer: %w", err)
		}

		if _, err := tx.Exec(ctx, serve, transfer.ID); err != nil {
			return fmt.Errorf("claim end of transfer: %w", err)
		}

		end.claimed = true
		claimed = handler.assign(transfer, end)

		return enliven(ctx, tx, transfer)
	})

	if isCode(err, "not_found") {
		return nil, nil
	}

	return claimed, err
}

func (handler *Handler) assign(transfer *Transfer, end *End) *protocol.Transfer {
	details := end.Details

	return &protocol.Transfer{
		ID: transfer.ID.String(), Attempt: end.attempt, Side: end.side, Purpose: transfer.Purpose, Route: transfer.Route,
		Size: transfer.Size, PartSize: value(transfer.PartSize), Parts: handler.limits.Parts,
		File: protocol.TransferFile{
			InstanceID: end.Instance.String(), Placement: end.Placement, Volume: details.Volume, Path: details.Path,
			Reveal: details.Reveal, Managed: details.Managed, Replace: details.Replace, Expected: details.Expected,
			Snapshot: details.Snapshot, Archive: details.Archive, Entries: handler.archives.Entries,
			Bytes: handler.archives.Bytes, Protected: details.Protected, ManifestOf: details.ManifestOf,
			Exclude: details.Exclude, Volumes: details.Volumes,
			TreeID: details.TreeID, TreePass: details.TreePass, TreeCommit: details.TreeCommit,
		},
	}
}

// examine ends a transfer that may not continue, and returns whether it did. Once the content is being put in place,
// nothing can stop it.
func (handler *Handler) examine(ctx context.Context, tx pgx.Tx, transfer *Transfer) (bool, error) {
	const placed = `
		SELECT EXISTS (SELECT 1 FROM instances WHERE id = $1 AND agent_id = $2 AND placement = $3 AND removed_at IS NULL)`

	if transfer.State == statePlacing {
		return false, nil
	}

	if err := handler.authorise(ctx, tx, transfer); err != nil {
		return refuse(ctx, tx, transfer, err)
	}

	for _, end := range []*End{&transfer.Source, &transfer.Target} {
		if end.Kind != KindAgent {
			continue
		}

		// A relocation and a clone copy into an instance that has not been placed at the destination yet.
		if end == &transfer.Target && isTreePurpose(transfer.Purpose) {
			continue
		}

		var current bool

		if err := tx.QueryRow(ctx, placed, end.Instance, end.Agent, end.Placement).Scan(&current); err != nil {
			return false, fmt.Errorf("read placement: %w", err)
		}

		if !current {
			return true, fail(ctx, tx, transfer, "instance_moved")
		}
	}

	return false, nil
}

// fail ends a transfer for a reason that nobody chose.
func fail(ctx context.Context, tx pgx.Tx, transfer *Transfer, code string) error {
	return finish(access.Attach(ctx, access.System), tx, transfer, stateFailed, code)
}

// renew extends a claim, records progress, and tells the agent what has become of the transfer. A refusal that also
// ends the transfer is returned after the change has been committed.
func (handler *Handler) renew(
	ctx context.Context,
	caller courier,
	id uuid.UUID,
	renewal protocol.TransferRenewal,
) (protocol.TransferDirective, error) {
	const extend = `
		UPDATE transfer_ends SET claimed_until = clock_timestamp() + $3::interval WHERE transfer_id = $1 AND side = $2`

	const wanted = "SELECT " + awaited + " FROM transfers t WHERE t.id = $1"

	var directive protocol.TransferDirective
	var refused error

	err := handler.alter(ctx, caller.workspace, id, func(tx pgx.Tx, transfer *Transfer) error {
		end, err := transfer.claimedBy(caller, renewal.Attempt)

		if err != nil {
			return err
		}

		if err := ended(transfer); err != nil {
			refused = err

			return retreat(ctx, tx, transfer, end, 0)
		}

		stopped, err := handler.examine(ctx, tx, transfer)

		if err != nil {
			return err
		}

		if !stopped {
			stopped, err = handler.learn(ctx, tx, transfer, end, renewal)
		}

		if err != nil {
			return err
		}

		if stopped {
			refused = ended(transfer)

			return nil
		}

		directive = protocol.TransferDirective{
			Size: transfer.Size, PartSize: value(transfer.PartSize), Digest: value(transfer.Digest),
			Received: transfer.Received, Placing: transfer.State == statePlacing && end.side == protocol.TransferTarget,
			Passed: transfer.passed(),
		}

		if transfer.Target.Kind == KindClient && end.side == protocol.TransferSource {
			if err := tx.QueryRow(ctx, wanted, transfer.ID).Scan(&directive.Wanted); err != nil {
				return fmt.Errorf("read requests for parts: %w", err)
			}

			// A client that has everything may still have lost some of it, and must not wait for another claim then.
			directive.Wanted = directive.Wanted || transfer.Target.live()
		}

		if renewal.Yield != "" {
			directive.Released = true

			if err := retreat(ctx, tx, transfer, end, 30*time.Second); err != nil || transfer.State == statePlacing {
				return err
			}

			return move(ctx, tx, transfer, stateWaiting, reasonOf(renewal.Yield))
		}

		// An end that waits for the other gives its place to a transfer that can move.
		other := transfer.end(opposite(end.side))

		if end.overdue && transfer.State == stateWaiting && transfer.needs(other.side) && !other.live() {
			directive.Released = true

			return retreat(ctx, tx, transfer, end, 5*time.Second+rand.N(25*time.Second))
		}

		if _, err := tx.Exec(ctx, extend, transfer.ID, end.side, protocol.LeaseDuration); err != nil {
			return fmt.Errorf("renew claim: %w", err)
		}

		end.claimed = true

		return enliven(ctx, tx, transfer)
	})

	if err != nil {
		return protocol.TransferDirective{}, err
	}

	return directive, refused
}

func reasonOf(yield string) string {
	if yield == protocol.TransferSpace {
		return protocol.TransferSpace
	}

	return protocol.TransferRetry
}

func opposite(side protocol.TransferSide) protocol.TransferSide {
	if side == protocol.TransferSource {
		return protocol.TransferTarget
	}

	return protocol.TransferSource
}

// retreat ends a claim, after which the agent is not offered the transfer for a while.
func retreat(ctx context.Context, tx pgx.Tx, transfer *Transfer, end *End, delay time.Duration) error {
	const statement = `
		UPDATE transfer_ends SET claimed_until = NULL, retry_at = clock_timestamp() + $3::interval
		WHERE transfer_id = $1 AND side = $2`

	if _, err := tx.Exec(ctx, statement, transfer.ID, end.side, delay); err != nil {
		return fmt.Errorf("release end of transfer: %w", err)
	}

	return nil
}

// learn records what an agent reported, and returns true when that has ended the transfer.
func (handler *Handler) learn(
	ctx context.Context,
	tx pgx.Tx,
	transfer *Transfer,
	end *End,
	renewal protocol.TransferRenewal,
) (bool, error) {
	if transfer.State == statePlacing {
		return false, nil
	}

	if end.side == protocol.TransferSource {
		return handler.learnSource(ctx, tx, transfer, renewal)
	}

	if err := handler.learnTarget(ctx, tx, transfer, renewal); err != nil {
		return false, err
	}

	if renewal.Phase == protocol.TransferMoving && transfer.State == stateVerifying {
		return false, move(ctx, tx, transfer, stateRunning, "")
	}

	if renewal.Phase == protocol.TransferMoving || !transfer.complete() {
		return false, nil
	}

	if transfer.Digest == nil || renewal.Digest == "" {
		return false, move(ctx, tx, transfer, stateVerifying, "")
	}

	if renewal.Digest != *transfer.Digest {
		return true, mismatch(ctx, tx, transfer, renewal.Digest)
	}

	if renewal.Phase == protocol.TransferPlacing {
		return false, move(ctx, tx, transfer, statePlacing, "")
	}

	return false, move(ctx, tx, transfer, stateVerifying, "")
}

func (handler *Handler) learnSource(
	ctx context.Context,
	tx pgx.Tx,
	transfer *Transfer,
	renewal protocol.TransferRenewal,
) (bool, error) {
	const record = "UPDATE transfers SET size = $2, part_size = $3, digest = $4 WHERE id = $1"

	size, digest := transfer.Size, transfer.Digest

	if renewal.Size != nil && size != nil && *size != *renewal.Size {
		return true, fail(ctx, tx, transfer, "source_changed")
	}

	if renewal.Digest != "" && digest != nil && *digest != renewal.Digest {
		return true, fail(ctx, tx, transfer, "source_changed")
	}

	if renewal.Digest != "" && !digestPattern.MatchString(renewal.Digest) {
		return false, fault.Invalid("The digest is not valid.")
	}

	if value(renewal.Size) < 0 || renewal.Bound < 0 {
		return false, fault.Invalid("The size is not valid.")
	}

	if handler.exceeds(value(renewal.Size)) {
		return true, fail(ctx, tx, transfer, "transfer_too_large")
	}

	if renewal.Rendered && !transfer.Source.Details.Rendered {
		if err := learnRendered(ctx, tx, transfer); err != nil {
			return false, err
		}

		// The author may see such content only with one more permission.
		if stopped, err := handler.examine(ctx, tx, transfer); err != nil || stopped {
			return stopped, err
		}
	}

	part := transfer.PartSize

	if part == nil && (renewal.Size != nil || renewal.Bound > 0) {
		// A bound is only a ceiling, so content of unknown size is refused by its real size alone.
		chosen, fits := handler.limits.ChoosePart(max(value(renewal.Size), renewal.Bound))

		if !fits && renewal.Size != nil {
			return true, fail(ctx, tx, transfer, "transfer_too_large")
		}

		part = &chosen
	}

	learned := part != transfer.PartSize

	if size == nil && renewal.Size != nil {
		size, learned = renewal.Size, true
	}

	if digest == nil && renewal.Digest != "" {
		digest, learned = &renewal.Digest, true
	}

	if !learned {
		return false, nil
	}

	transfer.Size, transfer.PartSize, transfer.Digest = size, part, digest

	if _, err := tx.Exec(ctx, record, transfer.ID, size, part, digest); err != nil {
		return false, fmt.Errorf("record source: %w", err)
	}

	if transfer.Target.Kind == KindAgent {
		if err := notify(ctx, tx, transfer.Target.Agent); err != nil {
			return false, err
		}
	}

	if transfer.State == stateRunning && transfer.delivered() {
		return false, move(ctx, tx, transfer, stateVerifying, "")
	}

	return false, notify(ctx, tx, transfer.ID)
}

var digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (handler *Handler) learnTarget(
	ctx context.Context,
	tx pgx.Tx,
	transfer *Transfer,
	renewal protocol.TransferRenewal,
) error {
	const statement = `
		UPDATE transfers SET received = $2, spans = $3, rate = $4, calculated = coalesce(nullif($5, ''), calculated),
			progressed_at = CASE WHEN $2 > received THEN now() ELSE progressed_at END,
			expires_at = CASE WHEN $2 > received THEN greatest(expires_at, now() + $6::interval) ELSE expires_at END
		WHERE id = $1`

	if renewal.Digest != "" && !digestPattern.MatchString(renewal.Digest) {
		return fault.Invalid("The digest is not valid.")
	}

	received, last := int64(0), int64(0)

	for _, span := range renewal.Received {
		if len(renewal.Received) > spanLimit || span.Offset < last || span.Size <= 0 ||
			span.Size > value(transfer.Size)-span.Offset {
			return fault.Invalid("The received parts are not valid.")
		}

		last = span.Offset + span.Size
		received += span.Size
	}

	if received == transfer.Received && renewal.Digest == value(transfer.calculated) {
		return nil
	}

	speed := transfer.rate

	if received > transfer.Received {
		speed = smooth(speed, received-transfer.Received, time.Since(transfer.progressed))
	}

	spans := renewal.Received

	if spans == nil {
		spans = []protocol.TransferSpan{}
	}

	_, err := tx.Exec(
		ctx, statement, transfer.ID, received, spans, speed, renewal.Digest, handler.limits.Expiry,
	)

	if err != nil {
		return fmt.Errorf("record progress: %w", err)
	}

	transfer.Received, transfer.spans = received, spans

	return notify(ctx, tx, transfer.ID)
}

// claimedBy returns the end that an attempt of an agent holds.
func (transfer *Transfer) claimedBy(caller courier, attempt int64) (*End, error) {
	mine := false

	for _, end := range []*End{&transfer.Source, &transfer.Target} {
		if end.Kind != KindAgent || end.Agent != caller.id {
			continue
		}

		mine = true

		if end.attempt == attempt {
			return end, nil
		}
	}

	if !mine {
		return nil, fault.Missing("transfer")
	}

	return nil, fault.Conflict("transfer_lost", "Another attempt holds this end of the transfer.")
}

// want waits for the parts that the receiver asks for and the sender is not dealing with yet.
func (handler *Handler) want(
	ctx context.Context,
	caller courier,
	id uuid.UUID,
	wanted protocol.TransferWanted,
) (protocol.TransferOffsets, error) {
	const statement = `
		SELECT position FROM transfer_relays
		WHERE transfer_id = $1 AND NOT position = ANY (coalesce($2::bigint[], '{}')) AND ` + fresh + `
		ORDER BY position LIMIT $3`

	signal, leave := handler.signals.join(id)

	defer leave()

	deadline := time.Now().Add(min(time.Duration(max(wanted.WaitSeconds, 0))*time.Second, holdLimit))
	answer := protocol.TransferOffsets{Offsets: []int64{}}

	signaled := false

	for {
		transfer, err := handler.lookup(ctx, caller, id, wanted.Attempt, protocol.TransferSource)

		if err != nil {
			return answer, err
		}

		if transfer.supplied() {
			answer.Offsets = handler.lacking(transfer, wanted.Sending)
		} else {
			answer.Offsets, err = collect(
				ctx, handler.pool, pgx.RowTo[int64], statement, id, wanted.Sending, max(handler.limits.Parts, 1),
			)
		}

		if err != nil || len(answer.Offsets) > 0 {
			return answer, err
		}

		// Parts that are still listed as sending may have finished while this request waited. Returning after a change
		// lets the sender ask again with its current list, rather than hiding a part that is wanted once more.
		if signaled && len(wanted.Sending) > 0 {
			return answer, nil
		}

		timer := time.NewTimer(min(time.Until(deadline), pollInterval))

		signaled = false

		select {
		case <-ctx.Done():
			timer.Stop()

			return answer, ctx.Err()
		case <-handler.closing:
			timer.Stop()

			return answer, nil
		case <-signal:
			signaled = true
		case <-timer.C:
		}

		timer.Stop()

		if !time.Now().Before(deadline) {
			return answer, nil
		}
	}
}

// lookup returns a transfer for whose given side an attempt holds a valid claim.
func (handler *Handler) lookup(
	ctx context.Context,
	caller courier,
	id uuid.UUID,
	attempt int64,
	side protocol.TransferSide,
) (*Transfer, error) {
	found, err := find(ctx, handler.pool, caller.workspace, id, false)

	if err != nil {
		return nil, err
	}

	end := found.end(side)

	if end.Kind != KindAgent || end.Agent != caller.id {
		return nil, fault.Missing("transfer")
	}

	if end.attempt != attempt || !end.claimed {
		if err := ended(found); err != nil {
			return nil, err
		}

		return nil, fault.Conflict("transfer_lost", "The claim on this end of the transfer has lapsed.")
	}

	return found, ended(found)
}

func (handler *Handler) servePart(
	w http.ResponseWriter,
	r *http.Request,
	caller courier,
	id uuid.UUID,
	position string,
) error {
	attempt, err := strconv.ParseInt(r.URL.Query().Get("attempt"), 10, 64)

	if err != nil {
		return fault.Invalid("The attempt is not valid.")
	}

	offset, err := strconv.ParseInt(position, 10, 64)

	if err != nil {
		return fault.Invalid("The offset is not valid.")
	}

	control := http.NewResponseController(w)

	if r.Method == http.MethodGet {
		_ = control.SetReadDeadline(time.Time{})

		found, err := handler.lookup(r.Context(), caller, id, attempt, protocol.TransferTarget)

		if err != nil {
			return err
		}

		return handler.accept(w, r, found, offset)
	}

	_ = control.SetWriteDeadline(time.Time{})

	digest, err := protocol.ParseDigest(r.Header.Get(protocol.HeaderDigest))

	if err != nil {
		return fault.Invalid("The part has no valid digest.")
	}

	found, err := handler.lookup(r.Context(), caller, id, attempt, protocol.TransferSource)

	if err != nil {
		return err
	}

	// The permission ends with every part, not only with the next renewal.
	if err := handler.confirm(r.Context(), found); err != nil {
		return err
	}

	size, exists := found.partAt(offset)

	if !exists || (r.ContentLength >= 0 && r.ContentLength != size) {
		return missized(size)
	}

	if found.supplied() {
		err = handler.accumulate(w, r, found, Part{Offset: offset, Digest: digest}, size)
	} else {
		err = handler.carry(r.Context(), w, r, found, passage{offset: offset, size: size, digest: digest, wait: 5 * time.Second})
	}

	if err != nil {
		return err
	}

	w.WriteHeader(http.StatusNoContent)

	return nil
}

// settleResult ends a transfer as an agent reports it. Repeating the report succeeds.
func (handler *Handler) settleResult(
	ctx context.Context,
	caller courier,
	id uuid.UUID,
	result protocol.TransferResult,
) error {
	if result.Code != "" && !codePattern.MatchString(result.Code) {
		return fault.Invalid("The code is not valid.")
	}

	return handler.alter(ctx, caller.workspace, id, func(tx pgx.Tx, transfer *Transfer) error {
		end, err := transfer.claimedBy(caller, result.Attempt)

		if err != nil {
			return err
		}

		if transfer.Ended() {
			if transfer.Succeeded() == (result.Code == "") {
				return nil
			}

			return ended(transfer)
		}

		if result.Code != "" {
			// A sender cannot undo what the receiver is already putting in place.
			if transfer.State == statePlacing && end.side == protocol.TransferSource {
				return settled(transfer)
			}

			return finish(ctx, tx, transfer, stateFailed, result.Code)
		}

		if transfer.State != statePlacing || end.side != protocol.TransferTarget {
			return fault.Conflict("transfer_incomplete", "The content may not be in place yet.")
		}

		if result.Digest != value(transfer.Digest) {
			return fault.Conflict("digest_mismatch", "The content in place is not what the transfer declared.")
		}

		if result.ListDigest != "" || result.Entries > 0 || result.Bytes > 0 {
			if _, err := tx.Exec(ctx, `
				UPDATE transfers SET tree_list_digest = nullif($2, ''), tree_entries = $3, tree_bytes = $4
				WHERE id = $1`, transfer.ID, result.ListDigest, result.Entries, result.Bytes); err != nil {
				return fmt.Errorf("record tree summary: %w", err)
			}
		}

		return finish(ctx, tx, transfer, stateSucceeded, "")
	})
}
