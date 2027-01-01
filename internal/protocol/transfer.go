package protocol

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/vontask/runtime/internal/protection"
)

// PathTransfers is below which agents claim, report, and relay transfers of large files.
const PathTransfers = "/agent/v1/transfers"

// HeaderDigest carries the digest of one part in the form that RFC 9530 defines.
const HeaderDigest = "Content-Digest"

// CapabilityTransfers means that the agent takes part in transfers of large files.
const CapabilityTransfers Capability = "transfers"

// TransferSide names one of the two ends of a transfer.
type TransferSide string

const (
	TransferSource TransferSide = "source"

	TransferTarget TransferSide = "target"
)

// TransferPhase is what an agent is doing with its end.
type TransferPhase string

const (
	TransferMoving TransferPhase = "moving"

	TransferVerifying TransferPhase = "verifying"

	// TransferPlacing asks whether the complete and verified content may be put in place.
	TransferPlacing TransferPhase = "placing"
)

const (
	// TransferSpace and TransferRetry are the reasons for which an agent gives its end back for a while.
	TransferSpace = "insufficient_space"

	TransferRetry = "retrying"
)

// TransferQuery asks for one end of a transfer to work on.
type TransferQuery struct {
	WaitSeconds int `json:"waitSeconds"`

	// Urgent limits the answer to deployments and final passes, for which every agent keeps one place free.
	Urgent bool `json:"urgent,omitempty"`

	// Fresh says that the agent has just started and works on nothing, so that claims from before are over.
	Fresh bool `json:"fresh,omitempty"`

	// Held lists the transfers whose files this agent keeps without a claim.
	Held []string `json:"held,omitempty"`
}

// TransferOffer answers a query. An offer without a transfer means that the wait has ended.
type TransferOffer struct {
	Transfer *Transfer `json:"transfer,omitempty"`

	// Ended lists held transfers whose files must be deleted. Unknown lists those that the server has no record of.
	Ended []string `json:"ended,omitempty"`

	Unknown []string `json:"unknown,omitempty"`
}

// Transfer gives an agent one end for LeaseDuration.
type Transfer struct {
	ID string `json:"id"`

	// Attempt fences the claim. Every request about the transfer repeats it.
	Attempt int64 `json:"attempt"`

	Side TransferSide `json:"side"`

	// Purpose selects what the agent reads from or writes to.
	Purpose string `json:"purpose"`

	Route string `json:"route"`

	// Size and PartSize are absent until the source has reported how large the content is.
	Size *int64 `json:"size,omitempty"`

	PartSize int64 `json:"partSize,omitempty"`

	// Parts is how many parts may be in flight.
	Parts int `json:"parts"`

	File TransferFile `json:"file"`
}

// TransferFile is a file of an instance.
type TransferFile struct {
	InstanceID string `json:"instanceId"`

	Placement int64 `json:"placement"`

	Volume string `json:"volume,omitempty"`

	Path string `json:"path"`

	// Reveal allows a file that may hold a secret to be read, and Managed allows an owned file to be replaced.
	Reveal bool `json:"reveal,omitempty"`

	Protected []protection.Rule `json:"protected,omitempty"`

	Managed bool `json:"managed,omitempty"`

	Replace bool `json:"replace,omitempty"`

	// Expected is the digest that a replaced file, or the source of an asset, must still have.
	Expected *string `json:"expected,omitempty"`

	// Snapshot copies the file on its machine before any of it is sent.
	Snapshot bool `json:"snapshot,omitempty"`

	// Archive means that the path is a folder, whose content is packed while it is sent. Entries and Bytes limit what is
	// packed, and zero leaves a limit to the agent.
	Archive bool `json:"archive,omitempty"`

	Entries int `json:"entries,omitempty"`

	Bytes int64 `json:"bytes,omitempty"`

	// ManifestOf names the archive transfer whose file list this transfer reads on the agent.
	ManifestOf string `json:"manifestOf,omitempty"`

	// Exclude lists paths left out of a backup archive.
	Exclude []string `json:"exclude,omitempty"`

	// Volumes selects the persistent volumes that a backup includes. Empty includes every volume of the instance.
	Volumes []string `json:"volumes,omitempty"`

	// TreeID names the whole multi-pass tree job that several transfers share. An empty value uses the transfer ID.
	TreeID string `json:"treeId,omitempty"`

	// TreePass is initial or final for a relocation, or copy for a clone or a complete one-pass tree.
	TreePass string `json:"treePass,omitempty"`

	// TreeCommit says whether the destination may place the verified result into the live instance paths.
	TreeCommit bool `json:"treeCommit,omitempty"`
}

// TransferSpan is a run of received bytes.
type TransferSpan struct {
	Offset int64 `json:"offset"`

	Size int64 `json:"size"`
}

// TransferRenewal extends a claim and reports progress.
type TransferRenewal struct {
	Attempt int64 `json:"attempt"`

	Phase TransferPhase `json:"phase"`

	// Size is what the source found, and Digest what either end has calculated for the whole content.
	Size *int64 `json:"size,omitempty"`

	Digest string `json:"digest,omitempty"`

	// Bound is the most that content of a still unknown size is expected to have. It decides how large the parts are.
	Bound int64 `json:"bound,omitempty"`

	// Rendered says that the source holds something that Runtime rendered, which may be a secret.
	Rendered bool `json:"rendered,omitempty"`

	// Received lists what the target holds, in order.
	Received []TransferSpan `json:"received,omitempty"`

	// Yield gives the claim back for a while, for the reason named.
	Yield string `json:"yield,omitempty"`
}

// TransferDirective tells an agent what has become of the transfer.
type TransferDirective struct {
	Size *int64 `json:"size,omitempty"`

	PartSize int64 `json:"partSize,omitempty"`

	// Digest is what the source declared for the whole content, once it has.
	Digest string `json:"digest,omitempty"`

	// Received is how many bytes the target holds.
	Received int64 `json:"received"`

	// Passed is the offset before which nothing will be asked for again.
	Passed int64 `json:"passed,omitempty"`

	// Wanted means that somebody waits for a part or may ask for one again, even if the target once held all of them.
	Wanted bool `json:"wanted,omitempty"`

	// Placing allows the target to put the content in place. The transfer can no longer be cancelled.
	Placing bool `json:"placing,omitempty"`

	// Released means that the claim has ended although the transfer continues. The agent may be offered it again.
	Released bool `json:"released,omitempty"`
}

// TransferWanted asks which parts the receiver waits for. Sending lists those the sender is already dealing with.
type TransferWanted struct {
	Attempt int64 `json:"attempt"`

	WaitSeconds int `json:"waitSeconds"`

	Sending []int64 `json:"sending,omitempty"`
}

// TransferOffsets answers which parts are wanted.
type TransferOffsets struct {
	Offsets []int64 `json:"offsets"`
}

// TransferResult ends a transfer. Code is empty when the content is in place.
type TransferResult struct {
	Attempt int64 `json:"attempt"`

	Code string `json:"code,omitempty"`

	Digest string `json:"digest,omitempty"`

	// ListDigest, Entries, and Bytes describe the verified tree manifest of a tree transfer.
	ListDigest string `json:"listDigest,omitempty"`

	Entries int64 `json:"entries,omitempty"`

	Bytes int64 `json:"bytes,omitempty"`
}

// FormatDigest returns the value of HeaderDigest for a SHA-256 digest in hexadecimal.
func FormatDigest(digest string) string {
	content, _ := hex.DecodeString(digest)

	return "sha-256=:" + base64.StdEncoding.EncodeToString(content) + ":"
}

// ParseDigest returns the SHA-256 digest in hexadecimal that a header carries, among digests of other kinds.
func ParseDigest(header string) (string, error) {
	for _, member := range strings.Split(header, ",") {
		name, encoded, _ := strings.Cut(strings.TrimSpace(member), "=")

		if !strings.EqualFold(name, "sha-256") {
			continue
		}

		content, err := base64.StdEncoding.DecodeString(strings.Trim(encoded, ":"))

		if err != nil || len(content) != 32 {
			break
		}

		return hex.EncodeToString(content), nil
	}

	return "", errors.New("the header carries no SHA-256 digest")
}
