package agent

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vontask/runtime/internal/agent/transfer"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	// offerRepeat is how often a file is offered again whose transfer has begun, because that transfer can expire.
	offerRepeat = time.Minute

	offerLongest = 10 * time.Minute

	// offerRenewal gives the server time to settle a request whose transfer has ended. If the file is still wanted, or
	// again, it is offered then.
	offerRenewal = 10 * time.Second

	searchSize = 1 << 20

	// shortestSecret leaves out values that occur in almost every binary by chance.
	shortestSecret = 4

	// shortestLine leaves out the punctuation of a secret with several lines.
	shortestLine = 16
)

// Codes of uploads that end because the file must not leave the machine.
const (
	codeExcluded = "policy_excluded"

	codeDisclosing = "secret_present"

	codeUnrecorded = "secrets_unknown"
)

// wanted is a file that a mandate asks for, down to its content.
type wanted struct {
	instance string

	placement int64

	file protocol.WantedFile
}

// supply is what the agent knows about a wanted file.
type supply struct {
	// due is when to offer it, and zero once the server has nothing left to ask for.
	due time.Time

	failures int

	// stamp and forms say which state of the file was searched for which secrets, so that a later attempt need not
	// read all of it again.
	stamp string

	forms [sha256.Size]byte
}

// supplies holds the mandates in use and the files that they ask for.
type supplies struct {
	mutex sync.Mutex

	mandates map[string]protocol.Mandate

	files map[wanted]*supply

	// asked is told when a mandate asks for something new.
	asked chan struct{}
}

// Demand takes the mandates of a policy bundle into use for uploads. It replaces those before.
func (agent *Agent) Demand(mandates []protocol.Mandate) {
	stock := agent.supplies

	stock.mutex.Lock()

	defer stock.mutex.Unlock()

	known := stock.files
	now := agent.clock.Now()

	stock.mandates = make(map[string]protocol.Mandate, len(mandates))
	stock.files = make(map[wanted]*supply)

	for _, mandate := range mandates {
		stock.mandates[mandate.InstanceID] = mandate

		for _, file := range mandate.Uploads {
			key := wanted{instance: mandate.InstanceID, placement: mandate.Placement, file: file}
			entry := known[key]

			if entry == nil {
				entry = &supply{}
			}

			if entry.due.IsZero() {
				entry.due = now
			}

			stock.files[key] = entry
		}
	}

	select {
	case stock.asked <- struct{}{}:
	default:
	}
}

// supplyFiles offers wanted files to the server until the context ends. The server begins a transfer for each that it
// still needs, which then takes its turn among the others.
func (agent *Agent) supplyFiles(ctx context.Context) {
	for ctx.Err() == nil {
		key, delay := agent.supplies.next(agent.clock.Now())

		if delay == 0 {
			agent.offerFile(ctx, key)

			continue
		}

		select {
		case <-ctx.Done():
		case <-agent.supplies.asked:
		case <-agent.clock.After(delay):
		}
	}
}

// next returns the file that is due first, or how long none is.
func (supplies *supplies) next(now time.Time) (wanted, time.Duration) {
	supplies.mutex.Lock()

	defer supplies.mutex.Unlock()

	var first wanted
	var due time.Time

	for key, entry := range supplies.files {
		if !entry.due.IsZero() && (due.IsZero() || entry.due.Before(due)) {
			first, due = key, entry.due
		}
	}

	if due.IsZero() {
		return first, time.Hour
	}

	return first, max(due.Sub(now), 0)
}

func (agent *Agent) offerFile(ctx context.Context, key wanted) {
	var answer protocol.UploadAnswer

	_, err := agent.client.exchange(ctx, patience, protocol.PathUploads, protocol.UploadOffer{
		InstanceID: key.instance, Placement: key.placement, WantedFile: key.file,
	}, &answer)

	if ctx.Err() != nil {
		return
	}

	agent.supplies.mutex.Lock()

	defer agent.supplies.mutex.Unlock()

	entry := agent.supplies.files[key]

	if entry == nil {
		return
	}

	var failure *Failure

	switch {
	case errors.As(err, &failure) && failure.Code == "not_found", err == nil && answer.State == protocol.UploadStored:
		entry.due, entry.failures = time.Time{}, 0
	case err != nil:
		span := min(offerRepeat/2<<min(entry.failures, 10), offerLongest)

		entry.failures++
		entry.due = agent.clock.Now().Add(span/2 + rand.N(span/2+1))

		agent.logger.Warn("A file that the Runtime server wants could not be offered.", "path", key.file.Path, "error", err)
	default:
		delay := max(time.Duration(answer.RetrySeconds)*time.Second, 5*time.Second)

		if answer.State == protocol.UploadBegun {
			delay = offerRepeat
		}

		entry.due, entry.failures = agent.clock.Now().Add(delay), 0
	}
}

// assetEnds reads live files whose content becomes an asset. The agent decides again whether each may leave the
// machine, because the server alone must not be able to fetch what the policy leaves out.
type assetEnds struct {
	files *fileEnds
}

// Source opens a file only after it has been read completely, so that no part of a file with a secret is ever sent.
func (ends *assetEnds) Source(ctx context.Context, current protocol.Transfer) (transfer.Source, error) {
	agent := ends.files.agent
	key, err := agent.supplies.recognise(current)

	if err != nil {
		return nil, err
	}

	// What the server says about the file must not widen what may be read.
	current.File = protocol.TransferFile{InstanceID: key.instance, Placement: key.placement, Path: key.file.Path}

	tree, item, err := ends.files.enter(current)

	if err != nil {
		return nil, err
	}

	original, err := tree.Original(current.File.Path)

	if err != nil {
		return nil, errors.Join(altered(err), tree.Close())
	}

	source := &fileSource{Original: original, tree: tree}
	forms, err := agent.guarded(ctx, item)

	if err == nil {
		err = agent.supplies.examine(ctx, key, source, forms)
	}

	if err != nil {
		return nil, errors.Join(err, source.Close())
	}

	return source, nil
}

func (ends *assetEnds) Target(context.Context, protocol.Transfer) (transfer.Target, error) {
	return nil, refuseTarget()
}

func (ends *assetEnds) Begin(context.Context, protocol.Transfer, int64) (transfer.Target, error) {
	return nil, refuseTarget()
}

func (ends *assetEnds) Placed(context.Context, protocol.Transfer, string) (bool, error) {
	return false, refuseTarget()
}

// Discard has nothing to delete, because the live file itself is read. The file no longer has a transfer, so it is
// offered again soon if a mandate still asks for it.
func (ends *assetEnds) Discard(current protocol.Transfer) error {
	agent := ends.files.agent
	supplies := agent.supplies

	supplies.mutex.Lock()

	defer supplies.mutex.Unlock()

	if entry := supplies.files[pinpoint(current)]; entry != nil {
		entry.due = agent.clock.Now().Add(offerRenewal)

		select {
		case supplies.asked <- struct{}{}:
		default:
		}
	}

	return nil
}

// pinpoint returns the wanted file that a transfer describes, which matches none unless the transfer is of a live file.
func pinpoint(current protocol.Transfer) wanted {
	file := current.File
	key := wanted{instance: file.InstanceID, placement: file.Placement}

	if file.Expected != nil && current.Size != nil && file.Volume == "" && !file.Archive {
		key.file = protocol.WantedFile{Path: file.Path, Digest: *file.Expected, Size: *current.Size}
	}

	return key
}

func refuseTarget() error {
	return &transfer.Fault{Code: "transfer_unsupported", Cause: errors.New("assets do not arrive as transfers")}
}

// recognise returns the wanted file that a transfer is about. A transfer that arrives before the mandate that explains
// it waits.
func (supplies *supplies) recognise(current protocol.Transfer) (wanted, error) {
	supplies.mutex.Lock()

	defer supplies.mutex.Unlock()

	key := pinpoint(current)

	if supplies.files[key] == nil {
		return wanted{}, errors.New("no mandate in use asks for this file")
	}

	if !consents(supplies.mandates[key.instance], key.file.Path) {
		return wanted{}, &transfer.Fault{Code: codeExcluded, Cause: errors.New("the policy does not include this file")}
	}

	return key, nil
}

// consents reports whether the policy of an instance lets the content of a binary leave it.
func consents(mandate protocol.Mandate, name string) bool {
	for _, rule := range mandate.Rules {
		if rule.Covers(name) {
			if rule.Assets && rule.Mode != protocol.LoopDisabled {
				return true
			}

			break
		}
	}

	if mandate.Discovery == nil {
		return false
	}

	for _, rule := range slices.Backward(mandate.Discovery.Rules) {
		if protocol.MatchPath(rule.Pattern, name) {
			return !rule.Exclude
		}
	}

	return false
}

// guarded returns every form of the secrets that the release in use holds.
func (agent *Agent) guarded(ctx context.Context, item *instance) ([][]byte, error) {
	limited, cancel := context.WithTimeout(ctx, lenience)

	defer cancel()

	if err := item.acquire(limited); err != nil {
		return nil, fmt.Errorf("%w: %w", transfer.ErrBusy, err)
	}

	defer item.free()

	engine, err := agent.open(item)

	if err != nil {
		return nil, err
	}

	defer engine.Close()

	tree, err := engine.Active()

	if err != nil {
		return nil, err
	}

	masks, err := engine.Masks(tree)

	if err != nil {
		return nil, err
	}

	if masks == nil {
		return nil, &transfer.Fault{
			Code: codeUnrecorded, Cause: errors.New("an earlier version of the agent did not record the secrets of this release"),
		}
	}

	return outline(masks), nil
}

// outline returns what to search a binary for, sorted and without repetitions.
func outline(masks []string) [][]byte {
	var forms []string

	for _, mask := range masks {
		pieces := []string{mask, strings.TrimSpace(mask)}

		for line := range strings.Lines(mask) {
			line = strings.TrimSpace(line)

			// The first and last line of a key in PEM form are the same for everybody.
			if len(line) >= shortestLine && !strings.HasPrefix(line, "-----") {
				pieces = append(pieces, line)
			}
		}

		for _, piece := range pieces {
			if len(piece) >= shortestSecret {
				forms = append(forms, disguise(piece)...)
			}
		}
	}

	slices.Sort(forms)

	forms = slices.Compact(forms)
	outlined := make([][]byte, len(forms))

	for index, form := range forms {
		outlined[index] = []byte(form)
	}

	return outlined
}

// examine reads the whole file and fails unless it is the wanted one and holds no secret. The result stays valid until
// the file or the secrets change.
func (supplies *supplies) examine(ctx context.Context, key wanted, source transfer.Source, forms [][]byte) error {
	changed := &transfer.Fault{Code: transfer.CodeChanged, Cause: errors.New("the file is not the wanted one any more")}

	if source.Size() != key.file.Size {
		return changed
	}

	encoded, err := json.Marshal(forms)

	if err != nil {
		return err
	}

	stamp, fingerprint := source.Stamp(), sha256.Sum256(encoded)

	if stamp != "" && supplies.examined(key, stamp, fingerprint, false) {
		return nil
	}

	digest, found, err := search(ctx, io.NewSectionReader(source, 0, source.Size()), forms)

	if err != nil {
		return err
	}

	if err := source.Check(); err != nil {
		return err
	}

	if found {
		return &transfer.Fault{Code: codeDisclosing, Cause: errors.New("the file holds a secret of the release")}
	}

	if digest != key.file.Digest {
		return changed
	}

	supplies.examined(key, stamp, fingerprint, true)

	return nil
}

// examined reports whether a file was found harmless in this state, or records that it was.
func (supplies *supplies) examined(key wanted, stamp string, forms [sha256.Size]byte, record bool) bool {
	supplies.mutex.Lock()

	defer supplies.mutex.Unlock()

	entry := supplies.files[key]

	if entry == nil {
		return false
	}

	if record {
		entry.stamp, entry.forms = stamp, forms
	}

	return entry.stamp == stamp && entry.forms == forms
}

// search returns the digest of the content and whether it holds one of the forms, also across the limits of a chunk.
func search(ctx context.Context, content io.Reader, forms [][]byte) (string, bool, error) {
	overlap := 0

	for _, form := range forms {
		overlap = max(overlap, len(form)-1)
	}

	buffer := make([]byte, overlap+searchSize)
	whole := sha256.New()
	kept := 0

	for {
		if err := ctx.Err(); err != nil {
			return "", false, cmp.Or(context.Cause(ctx), err)
		}

		count, err := io.ReadFull(content, buffer[kept:])
		window := buffer[:kept+count]

		_, _ = whole.Write(window[kept:])

		for _, form := range forms {
			if bytes.Contains(window, form) {
				return "", true, nil
			}
		}

		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return hex.EncodeToString(whole.Sum(nil)), false, nil
		}

		if err != nil {
			return "", false, fmt.Errorf("read file: %w", err)
		}

		kept = copy(buffer, window[max(len(window)-overlap, 0):])
	}
}
