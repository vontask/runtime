package transfers

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

// request is a part that a client wants to send to storage itself. The digest is MD5 in base64.
type request struct {
	offset int64

	size int64

	digest string
}

// stock is what the store holds of an unfinished upload.
type stock struct {
	// tags has the entity tag of every usable part by its offset.
	tags map[int64]string

	// received is where the first gap begins.
	received int64
}

// Offered reports whether clients may send parts for a purpose straight to the storage of a profile.
func (handler *Handler) Offered(ctx context.Context, purpose string, profile string) (bool, error) {
	verifier, able := handler.publishers[purpose].(Verifier)

	if !able || !handler.limits.Storage {
		return false, nil
	}

	return verifier.Offers(ctx, profile)
}

func (handler *Handler) CreateTransferAddresses(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.TransferPath,
) {
	var body generated.TransferAddressRequest

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	wanted := make([]request, len(body.Parts))

	for index, part := range body.Parts {
		wanted[index] = request{offset: part.Offset, digest: part.Digest}
	}

	issued, err := handler.invite(r.Context(), workspace, id, wanted)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.Header().Set("Cache-Control", "no-store")

	httpapi.Respond(w, r, http.StatusOK, issued)
}

// invite lets the author of a transfer send parts to storage without the server.
func (handler *Handler) invite(
	ctx context.Context,
	workspace uuid.UUID,
	id uuid.UUID,
	wanted []request,
) (generated.TransferAddressList, error) {
	var issued generated.TransferAddressList

	found, err := handler.possess(ctx, workspace, id)

	if err != nil {
		return issued, err
	}

	if err := handler.confirm(ctx, found); err != nil {
		return issued, err
	}

	if err := ended(found); err != nil {
		return issued, err
	}

	if found.Verifying() {
		return issued, settled(found)
	}

	offered := found.Source.Kind == KindClient && found.Target.Kind == KindObject && found.profile != nil

	if offered {
		offered, err = handler.Offered(ctx, found.Purpose, *found.profile)
	}

	if err != nil {
		return issued, err
	}

	if !offered {
		return issued, fault.Conflict("transfer_unsupported", "Send the parts of this transfer through the server.")
	}

	for index := range wanted {
		part := &wanted[index]
		size, exists := found.partAt(part.offset)

		if !exists {
			return issued, missized(value(found.PartSize))
		}

		if sum, err := base64.StdEncoding.DecodeString(part.digest); err != nil || len(sum) != md5.Size {
			return issued, fault.Invalid("The digest of a part must be MD5 in base64.").
				Detailed(map[string]any{"field": "parts"})
		}

		part.size = size
	}

	if err := handler.divert(ctx, found); err != nil {
		return issued, err
	}

	claim, err := handler.reserve(ctx, found, anywhere)

	if err != nil {
		return issued, err
	}

	defer handler.release(ctx, claim)

	kept, stop := handler.keep(ctx, claim.hold(handler))

	defer stop()

	return handler.issue(kept, claim, wanted)
}

// divert puts a transfer on the storage route for good. The server stops calculating its digest, because it no longer
// sees every byte.
func (handler *Handler) divert(ctx context.Context, found *Transfer) error {
	const statement = `
		UPDATE transfers SET route = 'storage', progress = NULL, progress_format = NULL WHERE id = $1`

	if found.Route == routeStorage {
		return nil
	}

	return handler.alter(ctx, found.Workspace, found.ID, func(tx pgx.Tx, transfer *Transfer) error {
		if err := ended(transfer); err != nil {
			return err
		}

		// The request that holds the claim would record a digest for its part.
		if transfer.Target.claimed {
			return contested()
		}

		if _, err := tx.Exec(ctx, statement, transfer.ID); err != nil {
			return fmt.Errorf("change route of transfer: %w", err)
		}

		return nil
	})
}

// issue signs an address for each part that the store lacks. Some stores lose a part when replacing it fails, so one that
// is there never receives a new address.
func (handler *Handler) issue(
	ctx context.Context,
	claim *claim,
	wanted []request,
) (generated.TransferAddressList, error) {
	const record = `
		UPDATE transfers SET addressed_until = greatest(addressed_until, clock_timestamp() + $2::interval) WHERE id = $1`

	issued := generated.TransferAddressList{Items: []generated.TransferAddress{}, Held: []int64{}}
	transfer := claim.transfer

	if transfer.Verifying() {
		return issued, settled(transfer)
	}

	_, store, err := handler.locate(ctx, transfer)

	if err != nil {
		return issued, err
	}

	if transfer.session == nil {
		if err := handler.open(ctx, claim, store); err != nil {
			return issued, err
		}
	}

	held, err := handler.survey(ctx, claim, store)

	if err != nil {
		return issued, err
	}

	for _, part := range wanted {
		if _, stored := held.tags[part.offset]; stored {
			issued.Held = append(issued.Held, part.offset)

			continue
		}

		signed, err := store.Sign(ctx, transfer.piece(part.offset), part.size, part.digest)

		if err != nil {
			return issued, unavailable(err)
		}

		issued.Items = append(issued.Items, generated.TransferAddress{
			Offset: part.offset, Size: part.size, URL: signed.URL, Headers: signed.Headers,
		})
	}

	issued.ExpiresAt = time.Now().Add(asset.AddressLifetime)

	// Cleanup has to know of the addresses before anybody can use them.
	return issued, handler.alter(ctx, transfer.Workspace, transfer.ID, func(tx pgx.Tx, current *Transfer) error {
		if err := claim.check(current); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, record, current.ID, asset.AddressLifetime); err != nil {
			return fmt.Errorf("record addresses: %w", err)
		}

		return nil
	})
}

// survey asks the store what it holds and records it, because nobody reports a part that was sent straight there.
func (handler *Handler) survey(ctx context.Context, claim *claim, store asset.Store) (stock, error) {
	held, err := handler.count(ctx, claim.transfer, store)

	if errors.Is(err, asset.ErrSession) {
		return stock{}, errors.Join(handler.restart(ctx, claim, true), incomplete(0))
	}

	if err != nil {
		return stock{}, err
	}

	return held, handler.note(ctx, claim, held.received)
}

func (handler *Handler) count(ctx context.Context, transfer *Transfer, store asset.Store) (stock, error) {
	held := stock{tags: map[int64]string{}}

	if transfer.session == nil {
		return held, nil
	}

	limited, cancel := context.WithTimeout(ctx, storeLimit)

	defer cancel()

	stored, err := store.Survey(limited, *transfer.key, *transfer.session)

	if errors.Is(err, asset.ErrSession) {
		return held, err
	}

	if err != nil {
		return held, unavailable(err)
	}

	for _, part := range stored {
		offset := int64(part.Number-1) * *transfer.PartSize

		if size, exists := transfer.partAt(offset); exists && size == part.Size {
			held.tags[offset] = part.Tag
		}
	}

	held.advance(transfer)

	return held, nil
}

// advance moves the first gap past every part that is there.
func (stock *stock) advance(transfer *Transfer) {
	for {
		size, exists := transfer.partAt(stock.received)

		if _, stored := stock.tags[stock.received]; !exists || !stored {
			return
		}

		stock.received += size
	}
}

// note records how much of the object is there without a gap.
func (handler *Handler) note(ctx context.Context, claim *claim, received int64) error {
	const statement = `
		UPDATE transfers SET received = $2, rate = $3,
			progressed_at = CASE WHEN $2 > received THEN now() ELSE progressed_at END,
			expires_at = CASE WHEN $2 > received THEN greatest(expires_at, now() + $4::interval) ELSE expires_at END
		WHERE id = $1`

	return handler.alter(ctx, claim.transfer.Workspace, claim.transfer.ID, func(tx pgx.Tx, current *Transfer) error {
		if err := claim.check(current); err != nil {
			return err
		}

		if current.Received == received {
			return nil
		}

		speed := current.rate

		if received > current.Received {
			speed = smooth(speed, received-current.Received, time.Since(current.progressed))
		}

		if _, err := tx.Exec(ctx, statement, current.ID, received, speed, handler.limits.Expiry); err != nil {
			return fmt.Errorf("record parts in storage: %w", err)
		}

		return nil
	})
}

// supplement writes a part that a client could not send to storage itself.
func (handler *Handler) supplement(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	claim *claim,
	part Part,
	size int64,
) error {
	transfer := claim.transfer

	finish := func() error {
		return handler.alter(ctx, transfer.Workspace, transfer.ID, func(tx pgx.Tx, _ *Transfer) error {
			return errors.Join(unclaim(ctx, tx, claim), notify(ctx, tx, transfer.ID))
		})
	}

	if transfer.Verifying() {
		drain(r.Body)

		return finish()
	}

	_, store, err := handler.locate(ctx, transfer)

	if err != nil {
		return err
	}

	if transfer.session == nil {
		if err := handler.open(ctx, claim, store); err != nil {
			return err
		}
	}

	held, err := handler.survey(ctx, claim, store)

	if err != nil {
		return err
	}

	if part.Strict && held.received != part.Offset {
		return incomplete(held.received)
	}

	if _, stored := held.tags[part.Offset]; stored {
		drain(r.Body)

		return finish()
	}

	tag, err := handler.feed(ctx, w, r, claim, store, part, size, nil)

	if err != nil {
		return err
	}

	held.tags[part.Offset] = tag
	held.advance(transfer)

	// The part is stored, so a client that has just left finds it recorded.
	ctx = context.WithoutCancel(ctx)

	if err := handler.note(ctx, claim, held.received); err != nil {
		return err
	}

	return finish()
}

// holdings returns the received runs. Storage receives relayed parts in order, and is asked about any others.
func (handler *Handler) holdings(ctx context.Context, transfer *Transfer) ([]protocol.TransferSpan, error) {
	if transfer.Target.Kind != KindObject {
		return transfer.spans, nil
	}

	held := stock{received: transfer.Received}

	if transfer.Route == routeStorage && !transfer.Ended() && !transfer.Verifying() {
		_, store, err := handler.locate(ctx, transfer)

		if err != nil {
			return nil, err
		}

		held, err = handler.count(ctx, transfer, store)

		// The next request for an address or a part begins again.
		if errors.Is(err, asset.ErrSession) {
			return nil, nil
		}

		if err != nil {
			return nil, err
		}
	}

	var spans []protocol.TransferSpan

	if held.received > 0 {
		spans = append(spans, protocol.TransferSpan{Size: held.received})
	}

	offsets := make([]int64, 0, len(held.tags))

	for offset := range held.tags {
		if offset > held.received {
			offsets = append(offsets, offset)
		}
	}

	slices.Sort(offsets)

	for _, offset := range offsets {
		size, _ := transfer.partAt(offset)
		last := len(spans) - 1

		if last >= 0 && spans[last].Offset+spans[last].Size == offset {
			spans[last].Size += size

			continue
		}

		spans = append(spans, protocol.TransferSpan{Offset: offset, Size: size})
	}

	return spans, nil
}

// assemble finishes an object whose parts did not all pass through the server, and has it verified.
func (handler *Handler) assemble(ctx context.Context, found *Transfer) error {
	claim, err := handler.reserve(ctx, found, anywhere)

	if err != nil {
		return err
	}

	ctx, stop := handler.keep(ctx, claim.hold(handler))

	defer stop()

	err = handler.unite(ctx, claim)

	handler.release(ctx, claim)

	if withdrawn(err) {
		return handler.confirm(ctx, found)
	}

	if err != nil {
		return err
	}

	select {
	case handler.arrivals <- struct{}{}:
	default:
	}

	return nil
}

// unite relies on what the store lists, never on what the client says it has sent.
func (handler *Handler) unite(ctx context.Context, claim *claim) error {
	const record = `
		UPDATE transfers SET verified = 0, received = size, progress = NULL, progress_format = NULL, progressed_at = now()
		WHERE id = $1`

	transfer := claim.transfer

	if transfer.Verifying() {
		return nil
	}

	publisher, store, err := handler.locate(ctx, transfer)

	if err != nil {
		return err
	}

	verifier, able := publisher.(Verifier)

	if !able {
		return fmt.Errorf("transfers for %q cannot be verified", transfer.Purpose)
	}

	if err := handler.join(ctx, claim, store); err != nil {
		return err
	}

	return handler.alter(ctx, transfer.Workspace, transfer.ID, func(tx pgx.Tx, current *Transfer) error {
		if err := claim.check(current); err != nil {
			return err
		}

		if err := handler.authorise(ctx, tx, current); err != nil {
			return err
		}

		if err := verifier.Declare(ctx, tx, current); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, record, current.ID); err != nil {
			return fmt.Errorf("record complete object: %w", err)
		}

		return move(ctx, tx, current, stateVerifying, "")
	})
}

// join makes one object of the parts, unless an earlier attempt already has.
func (handler *Handler) join(ctx context.Context, claim *claim, store asset.Store) error {
	transfer := claim.transfer
	held, err := handler.count(ctx, transfer, store)

	if errors.Is(err, asset.ErrSession) {
		size, err := store.Measure(ctx, *transfer.key)

		if errors.Is(err, asset.ErrMissing) {
			return errors.Join(handler.restart(ctx, claim, true), incomplete(0))
		}

		if err == nil && size != *transfer.Size {
			err = io.ErrUnexpectedEOF
		}

		if err != nil {
			return unavailable(err)
		}

		return nil
	}

	if err != nil {
		return err
	}

	if err := handler.note(ctx, claim, held.received); err != nil {
		return err
	}

	if held.received != *transfer.Size {
		return incomplete(held.received)
	}

	tags := make([]string, 0, len(held.tags))

	for offset := int64(0); offset < *transfer.Size; offset += *transfer.PartSize {
		tags = append(tags, held.tags[offset])
	}

	limited, cancel := context.WithTimeout(ctx, finishLimit)

	defer cancel()

	// The store refuses a tag that no longer matches, so a part that was replaced in between cannot slip in.
	err = store.Finish(limited, asset.Whole{
		Key: *transfer.key, Session: *transfer.session, Tags: tags, Size: *transfer.Size,
	})

	if err != nil {
		return unavailable(err)
	}

	return nil
}
