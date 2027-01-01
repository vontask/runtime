package agent

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	extract "github.com/vontask/runtime/internal/capture"
	"github.com/vontask/runtime/internal/deploy"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	// peering is the time between looks at managed files.
	peering = 4 * time.Second

	// lookers is how many instances are looked at together.
	lookers = 4

	// hesitation is how long an instance is left alone after a look at it failed.
	hesitation = time.Minute

	// heaviest is the largest content that leaves the machine.
	heaviest = 256 << 10

	// contested is how soon after a restoration another change counts as the application's answer to it.
	contested = 10 * time.Minute

	// yielding is the wait before the second restoration of a contested file. It doubles up to surrender.
	yielding = 30 * time.Second

	surrender = time.Hour

	// vanishing is how long a file must be gone before it counts as missing, because replacing one often deletes it
	// first.
	vanishing = time.Minute
)

const (
	codeState = "state_invalid"

	codeContested = "restore_contested"

	codeVolatile = "volatile_unmatched"

	codeSource = "source_missing"
)

const (
	reasonBinary = "binary"

	reasonSize = "too_large"

	reasonMalformed = "malformed"
)

// errUnsteady means that a file changed while it was being looked at.
var errUnsteady = errors.New("the file is still changing")

// glance looks for live changes in the instances whose policy asks for it. It costs nothing for all others.
func (agent *Agent) glance(ctx context.Context) {
	slots := make(chan struct{}, lookers)

	var group sync.WaitGroup

	defer group.Wait()

	for pause(ctx, agent.clock, peering) {
		held := agent.charter.current()

		// Without a policy that verifies, nothing is decided and nothing is forgotten.
		if held == nil {
			continue
		}

		for _, item := range agent.snapshot() {
			mandate := held.mandates[item.id]
			idle := mandate == nil || !mandate.detects

			if (idle && item.unwatched.Load()) || agent.clock.Elapsed() < time.Duration(item.glance.Load()) {
				continue
			}

			select {
			case <-ctx.Done():
				return
			case slots <- struct{}{}:
			}

			// Whoever holds the instance may be changing its files.
			if !item.attempt() {
				<-slots

				continue
			}

			group.Go(func() {
				agent.working(1)

				defer func() {
					item.free()

					<-slots

					agent.working(-1)
				}()

				var err error

				if idle {
					err = agent.ignore(item)
				} else {
					err = agent.look(ctx, item, mandate)
				}

				if err != nil {
					agent.logger.Error("Looking for live changes failed and will be retried.",
						"instance", item.id, "error", err)

					item.glance.Store(int64(agent.clock.Elapsed() + hesitation))
				}
			})
		}
	}
}

// ignore forgets the live changes of an instance whose policy asks for no detection.
func (agent *Agent) ignore(item *instance) error {
	for _, name := range []string{loopDirectory, loopDirectory + ".damaged"} {
		if err := os.RemoveAll(filepath.Join(item.directory, name)); err != nil {
			return err
		}
	}

	item.watch = nil

	item.unsent.Store(false)
	item.differing.Store(0)
	item.unwatched.Store(true)

	return nil
}

// look compares the managed files of one instance and acts on what differs. The caller must hold busy.
func (agent *Agent) look(ctx context.Context, item *instance, mandate *mandate) error {
	item.mutex.Lock()

	settled := item.settled
	audited := item.audited
	sound := item.recovered && item.damage == "" && item.fence <= settled.Placement

	item.mutex.Unlock()

	if !sound || settled.Interrupted || settled.Fenced > 0 || settled.Placement != mandate.Placement {
		return nil
	}

	provider := agent.providers[settled.Provider]

	if _, err := os.Stat(item.directory); err != nil || provider == nil {
		return nil
	}

	engine, err := agent.open(item)

	if errors.Is(err, ErrAbsent) {
		return nil
	}

	if err != nil {
		return err
	}

	defer engine.Close()

	pending, err := engine.Pending()

	if err != nil || pending {
		return err
	}

	state, err := engine.State()

	if err != nil || state.Active.Release == "" {
		return err
	}

	watch, err := agent.state(item)

	if err != nil {
		return err
	}

	// An audit reads every file, so it also finds an edit that left the size and time as they were.
	if watch.audited != audited {
		watch.audited = audited

		for _, path := range item.drift() {
			if !watch.unsteady[path] {
				delete(watch.known, path)
			}
		}
	}

	view := &view{agent: agent, item: item, engine: engine, watch: watch, mandate: mandate}

	if err := view.survey(state.Active); err != nil {
		return err
	}

	if err := view.act(ctx); err != nil {
		return err
	}

	view.publish()

	// Every look at files that a provider holds is a remote request.
	if hasCapability(provider, protocol.CapabilityDirectory) {
		next := auditing

		if len(watch.sightings) > 0 {
			next = peering
		}

		item.glance.Store(int64(agent.clock.Elapsed() + next))
	}

	return nil
}

// preserve captures every edit, settled or not, right before an operation replaces managed files. The caller must hold
// busy. A failure costs the record of an edit but never the operation, whose engine backs up what it replaces.
func (agent *Agent) preserve(item *instance, engine *deploy.Engine) {
	if err := agent.rescue(item, engine); err != nil {
		agent.logger.Error("Recording live changes before replacing them failed.", "instance", item.id, "error", err)
	}
}

func (agent *Agent) rescue(item *instance, engine *deploy.Engine) error {
	var mandate *mandate

	if held := agent.charter.current(); held != nil {
		mandate = held.mandates[item.id]
	}

	detects := mandate != nil && mandate.detects && mandate.Placement == item.settlement().Placement

	if !detects && item.unwatched.Load() {
		return nil
	}

	pending, err := engine.Pending()

	if err != nil {
		return err
	}

	state, err := engine.State()

	if err != nil || state.Active.Release == "" {
		return err
	}

	watch, err := agent.state(item)

	if err != nil {
		return err
	}

	if detects && !pending {
		view := &view{agent: agent, item: item, engine: engine, watch: watch, mandate: mandate, hasty: true}
		err = view.survey(state.Active)
	}

	if len(watch.tracks) == 0 {
		return err
	}

	watch.header.Held = true

	return errors.Join(err, watch.save())
}

func (item *instance) drift() []string {
	item.mutex.Lock()

	defer item.mutex.Unlock()

	return item.drifted
}

// view is one look at an instance.
type view struct {
	agent   *Agent
	item    *instance
	engine  *deploy.Engine
	watch   *watch
	mandate *mandate

	reading time.Duration
	now     time.Time

	// marked is false when the live directory may not be the one that Runtime wrote to.
	marked bool

	// hasty is true when edits are captured although they have not settled.
	hasty bool

	managed, missing int

	// owned holds the paths of the baseline.
	owned map[string]bool
}

// survey looks at the files and brings the tracks up to date with the baseline, the policy, and what was found.
func (view *view) survey(active deploy.Pointer) error {
	view.reading = view.agent.tenure.read()
	view.now = view.agent.clock.Now().UTC().Round(0)

	view.item.unwatched.Store(false)

	if err := view.watch.align(active, view.mandate); err != nil {
		return err
	}

	findings, err := view.engine.Survey(view.watch.known)

	if err != nil {
		return err
	}

	view.marked, err = view.engine.Marked()

	if err != nil {
		return err
	}

	view.managed = len(findings)

	return view.compare(findings)
}

// compare brings the tracks up to date with what the survey found.
func (view *view) compare(findings []deploy.Finding) error {
	watch := view.watch
	known := make(map[string]deploy.Signature, len(findings))
	unsteady := make(map[string]bool)

	view.owned = make(map[string]bool, len(findings))

	for _, found := range findings {
		view.owned[found.Path] = true
	}

	if err := view.await(findings); err != nil {
		return err
	}

	var differing []string

	earlier := view.item.drift()

	for _, found := range findings {
		// Nothing is known about a file that could not be read, so nothing changes for it.
		if found.Failure != nil {
			unsteady[found.Path] = watch.unsteady[found.Path]

			if slices.Contains(earlier, found.Path) {
				differing = append(differing, found.Path)
			}

			view.agent.logger.Warn("A managed file could not be read.", "instance", view.item.id, "error", found.Failure)

			continue
		}

		differs := found.Missing || found.Special || found.Signature.Digest != found.Entry.Digest

		if !found.Missing && !found.Special {
			known[found.Path] = found.Signature
		}

		if differs {
			unsteady[found.Path] = true
		}

		settled := false
		rule, err := view.cover(found.Path, differs)

		if err != nil {
			return err
		}

		switch {
		case rule == nil:
			delete(watch.sightings, found.Path)

			err = watch.drop(watch.tracks[found.Path])
		case !differs:
			err = view.agree(found.Path)
		default:
			settled, err = view.examine(found, rule)
		}

		if err != nil {
			return err
		}

		// What an audit found stays listed until a look has seen the file agree again.
		listed := slices.Contains(earlier, found.Path) && (differs || !watch.unsteady[found.Path])

		if settled || listed {
			differing = append(differing, found.Path)
		}
	}

	watch.known = known
	watch.unsteady = unsteady
	watch.whole = true

	for _, path := range watch.list() {
		if view.owned[path] {
			continue
		}

		if err := view.agree(path); err != nil {
			return err
		}
	}

	view.list(differing)

	if !watch.header.Held {
		return nil
	}

	watch.header.Held = false

	return watch.save()
}

// await notes since when files have been missing.
func (view *view) await(findings []deploy.Finding) error {
	absent := make(map[string]vacancy)

	for _, found := range findings {
		if !found.Missing {
			continue
		}

		gone, exists := view.watch.header.Absent[found.Path]

		if !exists {
			gone = vacancy{Since: view.reading, At: view.now}
		}

		absent[found.Path] = gone

		if view.reading-gone.Since >= vanishing {
			view.missing++
		}
	}

	if maps.Equal(absent, view.watch.header.Absent) {
		return nil
	}

	view.watch.header.Absent = absent

	return view.watch.save()
}

// cover returns the rule for a path, or nil when Loop does not compare it. Assets need a rule that includes them.
func (view *view) cover(path string, differs bool) (*protocol.LoopRule, error) {
	rule := view.mandate.rule(path)

	if rule == nil || rule.Assets || !differs {
		return rule, nil
	}

	binary, err := view.binary(path)

	if err != nil || binary {
		return nil, err
	}

	return rule, nil
}

// binary reports whether a path of the baseline is an asset.
func (view *view) binary(path string) (bool, error) {
	binary, exists := view.watch.assets[path]

	if exists {
		return binary, nil
	}

	source, err := view.engine.Source(path)

	if err != nil && !errors.Is(err, deploy.ErrNoSource) {
		return false, err
	}

	binary = source.Withheld == extract.Asset
	view.watch.assets[path] = binary

	return binary, nil
}

// list replaces the paths that reports name as drifted.
func (view *view) list(paths []string) {
	if slices.Equal(paths, view.item.drift()) {
		return
	}

	view.agent.drift(view.item, view.watch.header.Release, paths)
	view.item.update(func() { view.item.drifted = paths })

	notify(view.agent.changed)
}

// agree notes that a path matches the release, or means the same.
func (view *view) agree(path string) error {
	watch := view.watch

	delete(watch.sightings, path)

	if _, exists := watch.header.Authors[path]; exists {
		delete(watch.header.Authors, path)

		if err := watch.save(); err != nil {
			return err
		}
	}

	track, exists := watch.tracks[path]

	if !exists {
		return nil
	}

	if track.Active && !track.Attempted && watch.header.Held {
		return watch.retire(track)
	}

	if track.Active {
		track.Active = false

		// The agent was interrupted after it had restored the file.
		if track.Attempted {
			track.Attempted = false
			track.Restored = view.reading
			track.Change.Action = protocol.DriftRestore
			track.Change.Due = nil
		}

		if track.Change.Action != protocol.DriftRestore {
			track.Change.Action = ""
		}

		if err := watch.store(track, nil); err != nil {
			return err
		}
	}

	if track.spent(view.reading) {
		return watch.drop(track)
	}

	return nil
}

// examine follows a file that differs until it has settled, and then captures it. It reports whether the difference
// has settled.
func (view *view) examine(found deploy.Finding, rule *protocol.LoopRule) (bool, error) {
	watch := view.watch
	digest := found.Signature.Digest
	track, exists := watch.tracks[found.Path]

	if found.Special {
		digest = "special"
	}

	active := exists && track.Active && track.Digest == found.Signature.Digest &&
		found.Missing == (track.Change.Form == protocol.FormMissing)

	if active && track.Captured {
		replaced, err := view.replaced(found, track, rule)

		if err != nil || !replaced {
			return true, err
		}
	}

	if digest != "" && watch.same[found.Path] == digest {
		return true, view.agree(found.Path)
	}

	seen, exists := watch.sightings[found.Path]

	if !exists || seen.digest != digest {
		seen = sighting{digest: digest, reading: view.reading, at: view.now}
		watch.sightings[found.Path] = seen
	}

	needed := time.Duration(rule.SettleSeconds) * time.Second

	if view.hasty {
		needed = 0
	}

	if found.Missing {
		gone := watch.header.Absent[found.Path]
		seen = sighting{digest: digest, reading: gone.Since, at: gone.At}
		needed = max(needed, vanishing)
	}

	// Content that had settled is only compared again.
	if !active && view.reading-seen.reading < needed {
		return false, nil
	}

	change, body, err := view.capture(found, rule)

	if errors.Is(err, errUnsteady) {
		delete(watch.sightings, found.Path)

		return false, nil
	}

	if err != nil {
		return false, err
	}

	delete(watch.sightings, found.Path)

	if change.Form == "" {
		watch.same[found.Path] = digest

		return true, view.agree(found.Path)
	}

	return true, view.record(found, rule, seen, change, body)
}

// record stores a captured change as the newest one of its path.
func (view *view) record(
	found deploy.Finding,
	rule *protocol.LoopRule,
	seen sighting,
	change protocol.Change,
	body captured,
) error {
	watch := view.watch

	var next track

	if earlier := watch.tracks[found.Path]; earlier != nil {
		next = *earlier
	}

	same := next.Active && next.Digest == found.Signature.Digest &&
		sameSuccessor(next.Change.Successor, change.Successor)

	undone := next.Change.Action == protocol.DriftRestore && !next.Active && next.outstanding()

	change.First = next.Change.First
	change.Latest = next.Change.Latest
	change.Count = next.Change.Count

	// A restoration that nobody has heard of yet is part of the same history.
	if !next.Active && !undone {
		change.First = seen.at
		change.Count = 0
	}

	if !next.Active || next.Kept {
		next.Since = seen.reading
	}

	if !same {
		change.Latest = seen.at
		change.Count++
	}

	if !next.Active && next.Restored > 0 {
		if seen.reading-next.Restored < contested {
			next.Strikes++
		} else {
			next.Strikes = 0
		}
	}

	change.Origin = protocol.Origin{Kind: "unknown"}

	if author, exists := watch.header.Authors[found.Path]; exists {
		if author.Digest == found.Signature.Digest {
			change.Origin = protocol.Origin{Kind: "session", SessionID: author.Session}
		} else {
			delete(watch.header.Authors, found.Path)

			if err := watch.save(); err != nil {
				return err
			}
		}
	}

	change.PolicyID = rule.PolicyID
	change.PolicyVersion = rule.PolicyVersion

	next.Change = change
	next.Digest = found.Signature.Digest
	next.Active = true
	next.Captured = true
	next.Attempted = false
	next.Kept = false

	return watch.store(&next, &body)
}

// capture reads a file a second time and describes what may leave the machine. The form is empty when the file means
// the same as before.
func (view *view) capture(found deploy.Finding, rule *protocol.LoopRule) (protocol.Change, captured, error) {
	change := protocol.Change{
		Path:       found.Path,
		Digest:     found.Signature.Digest,
		Baseline:   found.Entry.Digest,
		Size:       found.Signature.Size,
		Executable: found.Entry.Executable,
	}

	withhold := func(reason string) (protocol.Change, captured, error) {
		change.Form = protocol.FormWithheld
		change.Withheld = []protocol.Withholding{{Reason: reason}}

		return change, captured{}, nil
	}

	delete(view.watch.notices, found.Path)

	if found.Missing {
		successor, err := view.inherit(found, rule)

		change.Form = protocol.FormMissing
		change.Successor = successor

		return change, captured{}, err
	}

	if found.Special {
		return withhold(reasonBinary)
	}

	live, executable, err := readLive(view.engine.Location(), found)

	if err != nil {
		return change, captured{}, err
	}

	change.Executable = executable

	asset, err := view.binary(found.Path)

	if err != nil {
		return change, captured{}, err
	}

	if _, protected := view.mandate.detector.Name(found.Path); protected && asset {
		change.Digest, err = view.agent.sealer.seal(change.Digest)

		if err != nil {
			return change, captured{}, err
		}

		return withhold(reasonCredential)
	}

	if asset {
		change.Form = protocol.FormAsset

		return change, captured{}, nil
	}

	// Nobody has looked into such a file for credentials.
	if found.Signature.Size > heaviest {
		if change.Digest, err = view.agent.sealer.seal(change.Digest); err != nil {
			return change, captured{}, err
		}

		return withhold(reasonSize)
	}

	source, err := view.engine.Source(found.Path)

	if errors.Is(err, deploy.ErrNoSource) {
		view.watch.notices[found.Path] = []protocol.Diagnostic{{
			Code: codeSource, Path: found.Path, PolicyID: rule.PolicyID,
			Message: "The active release was prepared before references could be restored. Deploy it again.",
		}}

		return view.obscure(change, reasonMalformed)
	}

	if err != nil {
		return change, captured{}, err
	}

	compare := extract.Compare

	if rule.Replace {
		compare = extract.Transcribe
	}

	result, err := compare(source, live, rule.Volatile)

	// The error may quote the file, so it is neither returned nor logged.
	if err != nil {
		return view.obscure(change, reasonMalformed)
	}

	for _, item := range result.Unmatched {
		view.watch.notices[found.Path] = append(view.watch.notices[found.Path], protocol.Diagnostic{
			Code: codeVolatile, Path: found.Path, PolicyID: rule.PolicyID,
			Message: fmt.Sprintf("The volatile key %q matches nothing in the file.", strings.Join(item.Key, ".")),
		})
	}

	change.Form = result.Form
	change.Template = result.Template
	change.Withheld = result.Withheld

	return view.protect(change, captured{Patch: result.Patch, Content: result.Content}, source, live)
}

// obscure withholds a file whose content could not be judged, which includes the credentials that it may hold.
func (view *view) obscure(change protocol.Change, reason string) (protocol.Change, captured, error) {
	var err error

	change.Form = protocol.FormWithheld
	change.Withheld = []protocol.Withholding{{Reason: reason}}
	change.Digest, err = view.agent.sealer.seal(change.Digest)

	if err == nil {
		change.Baseline, err = view.agent.sealer.seal(change.Baseline)
	}

	return change, captured{}, err
}

// readLive returns a file that still has the content that was found, without content that is too large to send.
func readLive(directory string, found deploy.Finding) ([]byte, bool, error) {
	root, err := os.OpenRoot(directory)

	if err != nil {
		return nil, false, err
	}

	defer root.Close()

	file, err := root.Open(found.Path)

	if errors.Is(err, os.ErrNotExist) {
		return nil, false, errUnsteady
	}

	if err != nil {
		return nil, false, err
	}

	defer file.Close()

	info, err := file.Stat()

	if err != nil {
		return nil, false, err
	}

	if !info.Mode().IsRegular() {
		return nil, false, errUnsteady
	}

	var content bytes.Buffer

	hash := sha256.New()
	_, err = io.Copy(io.MultiWriter(hash, &limited{buffer: &content}), file)

	if err != nil {
		return nil, false, err
	}

	if hex.EncodeToString(hash.Sum(nil)) != found.Signature.Digest {
		return nil, false, errUnsteady
	}

	executable := info.Mode()&0o100 != 0

	if runtime.GOOS == "windows" {
		executable = found.Entry.Executable
	}

	return content.Bytes(), executable, nil
}

// limited keeps no more than may be captured and accepts the rest.
type limited struct {
	buffer *bytes.Buffer
}

func (writer *limited) Write(chunk []byte) (int, error) {
	if writer.buffer.Len() <= heaviest {
		writer.buffer.Write(chunk)
	}

	return len(chunk), nil
}

// publish works out what the control plane should hear about the instance.
func (view *view) publish() {
	watch := view.watch

	// The state is complete again once everything that differs was compared.
	if watch.header.Rebuilding && len(watch.sightings) == 0 {
		watch.header.Rebuilding = false

		if err := watch.save(); err != nil {
			view.agent.logger.Error("Recording live changes failed.", "instance", view.item.id, "error", err)
		}
	}

	watch.summary = protocol.Observation{
		InstanceID:  view.item.id,
		Placement:   view.mandate.Placement,
		ReleaseID:   watch.header.Release,
		At:          view.now,
		Managed:     view.managed,
		Missing:     view.missing,
		Unmarked:    !view.marked,
		Diagnostics: view.diagnose(),
	}

	differing := 0
	unsent := len(watch.past) > 0 || label(watch.summary) != watch.header.Acknowledged

	for _, track := range watch.tracks {
		if track.Active {
			differing++
		}

		unsent = unsent || track.outstanding()
	}

	view.item.differing.Store(int64(differing))
	view.item.unsent.Store(unsent)

	if unsent {
		notify(view.agent.observed)
	}
}

func (view *view) diagnose() []protocol.Diagnostic {
	watch := view.watch
	diagnostics := slices.Clone(view.mandate.diagnostics)

	if watch.header.Damaged {
		diagnostics = append(diagnostics, protocol.Diagnostic{
			Code: codeState, Message: "The record of live changes was damaged. It was rebuilt from the active release.",
		})
	}

	if view.item.settlement().Lapse.Raised > 0 {
		diagnostics = append(diagnostics, protocol.Diagnostic{
			Code: "noncompliant", Message: "The agent has lacked current policy or space for evidence for too long.",
		})
	}

	for _, path := range watch.list() {
		track := watch.tracks[path]

		if track.Active && track.Strikes > 0 {
			diagnostics = append(diagnostics, protocol.Diagnostic{
				Code: codeContested, Path: path, PolicyID: track.Change.PolicyID,
				Message: "The application changes this file again after every restoration. The agent waits longer each time.",
			})
		}

		diagnostics = append(diagnostics, watch.notices[path]...)
	}

	for path, notices := range watch.notices {
		if watch.tracks[path] == nil {
			diagnostics = append(diagnostics, notices...)
		}
	}

	slices.SortStableFunc(diagnostics, func(first, second protocol.Diagnostic) int {
		return cmp.Or(
			strings.Compare(first.Path, second.Path), strings.Compare(first.Code, second.Code),
			strings.Compare(first.Message, second.Message),
		)
	})

	return diagnostics
}
