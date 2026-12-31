package audit

import (
	"context"
	"fmt"
	"math"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/keyring"
	"github.com/vontask/runtime/internal/ledger"
)

// walk is one pass over a chain inside a single snapshot.
type walk struct {
	sealer *Sealer

	tx pgx.Tx

	chain uuid.UUID

	// memories holds links that servers remember sealing.
	memories []ledger.Link

	trust keyring.Trust

	known *ledger.Link

	progress func() error

	// lenient keeps going after a problem to find how much of each segment is proven.
	lenient bool

	past past

	link ledger.Link

	// signed is the newest link of the segment that a valid signature covers.
	signed ledger.Link

	// claimed means that the only problem is a mismatch with the link the caller supplied.
	claimed bool

	// segments describes every segment as this pass found it. The newest one has no end yet.
	segments []ledger.Segment

	result Verification
}

func (walk *walk) run(ctx context.Context) (Verification, error) {
	if err := walk.tick(); err != nil {
		return walk.result, err
	}

	current, _, err := readState(ctx, walk.tx, walk.chain, "")

	if err != nil {
		return walk.result, err
	}

	if current.head.Sequence > 0 {
		walk.result.Head = &current.head
	}

	past, problem, err := readPast(ctx, walk.tx, walk.chain, walk.trust.Past)

	if err != nil {
		return walk.result, err
	}

	if problem != nil {
		walk.fail(problem.Code, problem.Sequence, problem.Message)
	}

	walk.past = past
	walk.result.Breaks = past.history.Breaks
	walk.result.Segments = past.history.Segments

	if walk.stopped() {
		return walk.result, nil
	}

	anchor, err := walk.begin(ctx)

	if err != nil || walk.stopped() {
		return walk.result, err
	}

	closed := past.history.Segments
	first := 0

	if anchor.Sequence > 0 {
		first = past.history.Find(anchor.Sequence)
		walk.segments = slices.Clone(closed[:first])
	}

	for index := first; index <= len(closed); index++ {
		start := past.history.Start(index, past.origin)
		walk.link = later(start, anchor)
		walk.signed = walk.link

		walk.compare()

		if walk.stopped() {
			return walk.result, nil
		}

		if index < len(closed) {
			err = walk.revisit(ctx, closed[index])
		} else {
			err = walk.proceed(ctx, start, current.head)
		}

		if err != nil || walk.stopped() {
			return walk.result, err
		}
	}

	return walk.result, walk.sweep(ctx)
}

// begin returns the link that the latest pruning left, or an empty one when the chain starts from its first record or
// the pruning cannot be trusted.
func (walk *walk) begin(ctx context.Context) (ledger.Link, error) {
	const statement = "SELECT EXISTS (SELECT 1 FROM audit_seals WHERE chain = $1 AND sequence <= $2)"

	var found bool

	anchor, err := readAnchor(ctx, walk.tx, walk.chain, walk.trust.Current)

	if err != nil || anchor.Sequence == 0 {
		return ledger.Link{}, err
	}

	if walk.known != nil && walk.known.Sequence < anchor.Sequence {
		return ledger.Link{}, fault.Conflict(
			"sequence_pruned", "The records around this checkpoint were pruned, so it can no longer be compared.",
		)
	}

	if walk.past.damaged(anchor) {
		return ledger.Link{}, nil
	}

	if !walk.trust.Current.Accepts(anchor, ledger.PurposePrune, title(walk.chain)) {
		walk.fail(ledger.CodeSignature, anchor.Sequence, "This installation's key did not sign the last pruning.")

		return ledger.Link{}, nil
	}

	if err := walk.tx.QueryRow(ctx, statement, walk.chain, anchor.Sequence).Scan(&found); err != nil {
		return ledger.Link{}, fmt.Errorf("read pruned audit seals: %w", err)
	}

	if found {
		walk.fail(ledger.CodeGap, anchor.Sequence, "Seals exist before the start of the chain.")

		return ledger.Link{}, nil
	}

	walk.result.Pruned = &anchor

	return anchor.Link(), nil
}

func (walk *walk) stopped() bool {
	return walk.result.Problem != nil && !walk.lenient
}

// revisit checks that a closed segment is still what the history describes.
func (walk *walk) revisit(ctx context.Context, segment ledger.Segment) error {
	sound, err := walk.trace(ctx, segment.Proven.Sequence)

	if err != nil || walk.stopped() {
		return err
	}

	if sound && walk.link != segment.Proven {
		walk.fail(ledger.CodeTruncated, walk.link.Sequence, "Records that an earlier break left proven were removed.")

		sound = false
	}

	if walk.stopped() {
		return nil
	}

	if !sound {
		segment.Proven = walk.signed
	}

	evidence, err := walk.gather(ctx, segment.Proven.Sequence, segment.End)

	if err != nil {
		return err
	}

	if sound && evidence != segment.Unproven {
		walk.fail(
			ledger.CodeEvidence, segment.Proven.Sequence, "Records that an earlier break left unproven were changed.",
		)
	}

	segment.Unproven = evidence
	walk.segments = append(walk.segments, segment)
	walk.result.Unproven += evidence.Records

	known := walk.known

	if known != nil && known.Sequence > segment.Proven.Sequence && known.Sequence <= segment.End {
		walk.claimed = walk.result.Problem == nil

		walk.fail(ledger.CodeDiverged, known.Sequence, "A break lost or damaged the checkpoint you supplied.")
	}

	return nil
}

// proceed checks the newest segment up to the signed head.
func (walk *walk) proceed(ctx context.Context, start ledger.Link, head ledger.Checkpoint) error {
	sound, err := walk.trace(ctx, math.MaxInt64)

	if err != nil || walk.stopped() {
		return err
	}

	if sound {
		if err := walk.finish(ctx, head); err != nil || walk.stopped() {
			return err
		}
	}

	if !walk.lenient {
		return nil
	}

	if head.Sequence > 0 && walk.link == head.Link() &&
		walk.trust.Current.Accepts(head, ledger.PurposeHead, title(walk.chain)) {
		walk.signed = walk.link
	}

	evidence, err := walk.gather(ctx, walk.signed.Sequence, math.MaxInt64)

	walk.segments = append(walk.segments, ledger.Segment{
		Number: int64(len(walk.segments)) + 1, Start: start, Proven: walk.signed, Unproven: evidence,
	})

	return err
}

// trace follows the links up to a sequence and reports whether all of them hold.
func (walk *walk) trace(ctx context.Context, through int64) (bool, error) {
	for {
		first := walk.link.Sequence
		seals, err := readSeals(ctx, walk.tx, walk.chain, first, through, verifyBatch)

		if err != nil || len(seals) == 0 {
			return true, err
		}

		last := seals[len(seals)-1].link.Sequence
		checkpoints, err := readCheckpoints(ctx, walk.tx, walk.chain, ledger.PurposeHead, first, last)

		if err != nil {
			return false, err
		}

		for _, stored := range seals {
			next, problem, err := followSeal(walk.link, stored)

			if err != nil {
				return false, err
			}

			if problem != nil {
				walk.fail(problem.Code, problem.Sequence, problem.Message)

				return false, nil
			}

			walk.result.Checked++

			walk.link = next

			for len(checkpoints) > 0 && checkpoints[0].Sequence == next.Sequence {
				if !walk.confirm(checkpoints[0]) {
					return false, nil
				}

				checkpoints = checkpoints[1:]
			}

			walk.compare()

			if walk.stopped() {
				return false, nil
			}
		}

		if err := walk.tick(); err != nil {
			return false, err
		}
	}
}

func (walk *walk) confirm(checkpoint ledger.Checkpoint) bool {
	if !walk.trust.Past.Accepts(checkpoint, ledger.PurposeHead, title(walk.chain)) {
		walk.fail(ledger.CodeSignature, checkpoint.Sequence, "This installation's key did not sign this checkpoint.")

		return false
	}

	if checkpoint.Link() != walk.link {
		walk.fail(ledger.CodeDiverged, checkpoint.Sequence, "The chain differs from a signed checkpoint.")

		return false
	}

	walk.signed = walk.link

	return true
}

// gather returns the digest of the stored rows after one sequence and up to another, whatever state they are in.
func (walk *walk) gather(ctx context.Context, after int64, through int64) (ledger.Evidence, error) {
	var evidence ledger.Evidence

	for {
		seals, err := readSeals(ctx, walk.tx, walk.chain, after, through, verifyBatch)

		if err != nil || len(seals) == 0 {
			return evidence, err
		}

		for _, stored := range seals {
			content, err := stored.content()

			if err != nil {
				return evidence, err
			}

			evidence = evidence.Add(stored.link, content)
		}

		after = seals[len(seals)-1].link.Sequence

		if err := walk.tick(); err != nil {
			return evidence, err
		}
	}
}

// compare runs after every other check of a link, so a broken chain is never mistaken for a wrong claim.
func (walk *walk) compare() {
	if walk.result.Problem != nil || walk.known == nil || walk.known.Sequence != walk.link.Sequence {
		return
	}

	if walk.known.Hash != walk.link.Hash {
		walk.claimed = true

		walk.fail(ledger.CodeDiverged, walk.link.Sequence, "The chain differs from the checkpoint you supplied.")
	}
}

func (walk *walk) finish(ctx context.Context, head ledger.Checkpoint) error {
	last := walk.link.Sequence
	beyond, err := readCheckpoints(ctx, walk.tx, walk.chain, ledger.PurposeHead, last, math.MaxInt64)

	if err != nil {
		return err
	}

	if len(beyond) > 0 {
		walk.fail(ledger.CodeTruncated, last, "Records after this sequence were removed.")

		return nil
	}

	problem := conclude(walk.chain, head, walk.link, newest(walk.memories).Sequence, walk.trust.Current)

	if problem == nil {
		problem, err = recall(ctx, walk.tx, walk.chain, walk.memories, walk.past)
	}

	if err != nil {
		return err
	}

	if problem != nil {
		walk.fail(problem.Code, problem.Sequence, problem.Message)

		return nil
	}

	if walk.known != nil && walk.known.Sequence > last {
		walk.claimed = true

		walk.fail(ledger.CodeTruncated, last, "The chain ends here, before the checkpoint you supplied.")
	}

	return nil
}
