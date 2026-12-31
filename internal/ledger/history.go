package ledger

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strconv"
	"time"
)

const (
	// CauseReview means that somebody with permission accepted a break and gave a reason.
	CauseReview = "review"

	// CauseRestore means that Runtime found the database restored or moved and could not prove that nothing was lost.
	CauseRestore = "restore"

	// CauseKey means that an administrator gave up a lost master key, so nothing it signed can be continued.
	CauseKey = "key"
)

// Stride separates segments. A new one starts after the next multiple, so it never repeats a number that a lost record
// may have had.
const Stride = 1_000_000_000

// History accounts for every segment a chain has closed. Runtime signs a new one, which repeats the earlier ones, for
// each break. The newest segment starts from its digest, so no later link holds without it.
type History struct {
	Version int `json:"version"`

	Chain string `json:"chain"`

	// Segments lists the closed segments in order.
	Segments []Segment `json:"segments"`

	Breaks []Break `json:"breaks"`
}

// Account is a history as it is stored and sent. The statement signs the digest of the exact bytes.
type Account struct {
	Document []byte `json:"document"`

	Statement Checkpoint `json:"statement"`
}

// Segment is a closed part of a chain.
type Segment struct {
	Number int64 `json:"number"`

	// Start is the link that its first record follows.
	Start Link `json:"start"`

	// Proven is the last link that a valid signature covers. It equals Start when nothing is proven.
	Proven Link `json:"proven"`

	// End is the last number the segment could have used.
	End int64 `json:"end"`

	// Unproven covers what was stored after Proven when the segment closed. A later change to it is found.
	Unproven Evidence `json:"unproven"`
}

// Evidence identifies stored rows without vouching for them.
type Evidence struct {
	Records int64 `json:"records"`

	Digest Hash `json:"digest"`
}

// Add covers one more row. A nil record is one that was missing.
func (evidence Evidence) Add(stored Link, record []byte) Evidence {
	content := []byte(`{"hash":"` + stored.Hash.String() + `","record":`)

	if record == nil {
		record = []byte("null")
	}

	content = append(content, record...)
	content = append(content, `,"sequence":`...)
	content = append(strconv.AppendInt(content, stored.Sequence, 10), '}')

	next := Link{Sequence: evidence.Records, Hash: evidence.Digest}.Extend(content)

	return Evidence{Records: next.Sequence, Digest: next.Hash}
}

// Break is the reason a segment was closed and the next one started.
type Break struct {
	// Segment is the one that the break started.
	Segment int64 `json:"segment"`

	Cause string `json:"cause"`

	Code string `json:"code"`

	// Sequence is where the closed chain stopped being provable.
	Sequence int64 `json:"sequence"`

	Reason string `json:"reason,omitempty"`

	Actor Actor `json:"actor"`

	At time.Time `json:"at"`

	// Known is the newest link that a server remembers sealing, if that is beyond what is proven.
	Known *Link `json:"known,omitempty"`

	// Strays counts records that no seal protected. The new segment seals them.
	Strays int64 `json:"strays"`
}

// Actor is who accepted a break.
type Actor struct {
	Kind string `json:"kind"`

	ID string `json:"id,omitempty"`

	Name string `json:"name"`
}

// Write returns the document and the link that the new segment starts from.
func (history History) Write(after int64) ([]byte, Link, error) {
	document, err := json.Marshal(history)

	if err != nil {
		return nil, Link{}, fmt.Errorf("encode audit history: %w", err)
	}

	return document, Link{Sequence: after, Hash: sha256.Sum256(document)}, nil
}

// Read returns the history if the keys signed it for the chain, or the reason it cannot be trusted.
func (account Account) Read(keys Keys, chain string) (History, *Problem) {
	var history History

	statement := account.Statement

	valid := keys.Accepts(statement, PurposeRestart, chain) && statement.Hash == sha256.Sum256(account.Document) &&
		json.Unmarshal(account.Document, &history) == nil && history.Version == Version && history.Chain == chain &&
		len(history.Segments) > 0 && len(history.Breaks) > 0

	if !valid {
		return History{}, &Problem{
			Code: CodeSignature, Sequence: statement.Sequence,
			Message: "The account of earlier breaks has no valid signature.",
		}
	}

	return history, nil
}

// Find returns the index of the closed segment that holds a sequence. For one in the newest segment it returns the
// number of closed segments.
func (history History) Find(sequence int64) int {
	for index, segment := range history.Segments {
		if sequence <= segment.End {
			return index
		}
	}

	return len(history.Segments)
}

// Start returns the link that a segment follows. Origin is the start of the newest one, which no document can hold
// because it contains the document's own digest.
func (history History) Start(index int, origin Link) Link {
	if index < len(history.Segments) {
		return history.Segments[index].Start
	}

	return origin
}
