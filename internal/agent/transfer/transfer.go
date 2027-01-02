// Package transfer sends and receives large files in parts. It knows neither what the files are nor how the control
// plane is reached, so that every kind of transfer shares one way of resuming, verifying, and giving up.
package transfer

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/vontask/runtime/internal/protocol"
)

// Plane is what a transfer needs from the control plane. An error that carries a code of the control plane is a
// *Refusal.
type Plane interface {
	// Claim waits for one end to work on.
	Claim(ctx context.Context, query protocol.TransferQuery) (protocol.TransferOffer, error)

	// Renew extends a claim and reports progress.
	Renew(ctx context.Context, id string, renewal protocol.TransferRenewal) (protocol.TransferDirective, error)

	// Finish reports how the transfer ended. Repeating it succeeds.
	Finish(ctx context.Context, id string, result protocol.TransferResult) error

	Route
}

// Route carries parts between the two ends. The relay through the control plane is always available.
type Route interface {
	// Wanted waits for the offsets of parts that the receiver asks for.
	Wanted(ctx context.Context, id string, wanted protocol.TransferWanted) ([]int64, error)

	// Send delivers one part. It returns once the receiver's side has taken all of it.
	Send(ctx context.Context, id string, attempt int64, part Part, content io.Reader) error

	// Fetch asks for one part and returns nil when none arrived in time. The caller closes the content.
	Fetch(ctx context.Context, id string, attempt int64, offset int64) (*Arrival, error)
}

// Part describes one part that is sent.
type Part struct {
	Offset int64

	Size int64

	Digest string
}

// Arrival is one part that is being received.
type Arrival struct {
	io.ReadCloser

	Digest string
}

// Ends opens what transfers of one purpose read from and write to.
type Ends interface {
	Source(ctx context.Context, transfer protocol.Transfer) (Source, error)

	// Target opens what an earlier attempt received, or fails with ErrAbsent if there is nothing.
	Target(ctx context.Context, transfer protocol.Transfer) (Target, error)

	// Begin opens an empty target and deletes any earlier one. Needed is how many bytes are still to come for all
	// transfers, for which there must be space.
	Begin(ctx context.Context, transfer protocol.Transfer, needed int64) (Target, error)

	// Placed reports whether the content is in place already. It is asked when the agent was interrupted while placing.
	Placed(ctx context.Context, transfer protocol.Transfer, digest string) (bool, error)

	// Discard deletes what an end has kept for itself, when the transfer is no longer wanted.
	Discard(transfer protocol.Transfer) error
}

// Source is content that is read in parts, in any order and by several readers.
type Source interface {
	io.ReaderAt
	io.Closer

	Size() int64

	// Stamp identifies this state of the content after a restart. An empty stamp means that it cannot be told.
	Stamp() string

	// Check fails with CodeChanged when the content is no longer what it was when it was opened.
	Check() error
}

// Discreet is a source that knows whether it may hold a secret that Runtime rendered.
type Discreet interface {
	Rendered() bool
}

// Growing is a source that is created while it is sent. Its Size means nothing before Result does.
type Growing interface {
	Source

	// Bound is the most that the content is expected to have.
	Bound() int64

	// Fill creates the content, at most the given number of bytes ahead of what Await was asked for.
	Fill(ctx context.Context, ahead int64) error

	// Await returns how much of a run of bytes exists, once all of it does or the content has turned out to be shorter.
	Await(ctx context.Context, offset int64, size int64) (int64, error)

	// Result returns the size and the digest once the content is complete.
	Result() (int64, string, bool)

	// Release says that nothing before a position will be read again.
	Release(position int64) error
}

// Target is content that arrives in parts, in any order and from several writers.
type Target interface {
	io.ReaderAt
	io.WriterAt
	io.Closer

	// Sync makes everything written so far durable.
	Sync() error

	// Place puts the verified content where it belongs. It calls permit when nothing but the final step is left, and
	// does nothing if that fails. ErrBusy means that placing can be tried again.
	Place(ctx context.Context, permit func(ctx context.Context) error) error
}

const (
	// CodeChanged ends a transfer whose source did not stay as it was.
	CodeChanged = "source_changed"

	codeLost = "transfer_lost"

	codeEnded = "transfer_ended"

	codePaused = "transfer_paused"

	codeMissing = "not_found"

	codeUnwanted = "part_unwanted"
)

// ErrBusy means that something else is using what the content belongs to.
var ErrBusy = errors.New("the destination is in use")

// ErrAbsent means that no earlier attempt has left anything.
var ErrAbsent = errors.New("nothing has been received")

// ErrSpace means that the content does not fit at present.
var ErrSpace = errors.New("the machine does not have enough free space")

var (
	errReleased = errors.New("the Runtime server has taken the claim back")

	errLapsed = errors.New("the claim could not be renewed in time")

	errTired = errors.New("a part failed too often")
)

// Refusal is an answer of the control plane.
type Refusal struct {
	Code string

	Cause error
}

func (refusal *Refusal) Error() string {
	return refusal.Cause.Error()
}

func (refusal *Refusal) Unwrap() error {
	return refusal.Cause
}

// Fault is a failure that no repetition solves. The transfer ends with its code.
type Fault struct {
	Code string

	Cause error
}

func (fault *Fault) Error() string {
	return fmt.Sprintf("%s: %v", fault.Code, fault.Cause)
}

func (fault *Fault) Unwrap() error {
	return fault.Cause
}

func refused(err error, codes ...string) bool {
	var refusal *Refusal

	if !errors.As(err, &refusal) {
		return false
	}

	for _, code := range codes {
		if refusal.Code == code {
			return true
		}
	}

	return false
}

// final reports whether an answer means that this attempt is over.
func final(err error) bool {
	return refused(err, codeLost, codeEnded, codePaused, codeMissing)
}
