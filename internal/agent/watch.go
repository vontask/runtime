package agent

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vontask/runtime/internal/deploy"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// loopDirectory holds what the agent knows about live changes, beside the instance's files.
const loopDirectory = "loop"

const (
	headerName = "state.json"

	trackPrefix = "path-"

	bodyPrefix = "content-"
)

// watch is what the agent knows about the live changes of one instance. Only the holder of busy may use it.
type watch struct {
	directory string

	header header
	tracks map[string]*track

	// past holds changes that Runtime replaced before the control plane had them, by key.
	past map[string]*track

	// known holds what files looked like when they were last read. It is rebuilt after a restart by reading them again.
	known map[string]deploy.Signature

	// sightings holds differences that have not settled, and same the digests that differ without a different meaning.
	sightings map[string]sighting
	same      map[string]string

	// assets remembers which files of the baseline are assets, as far as anybody asked.
	assets map[string]bool

	// heirs holds the files that may have replaced a missing asset, by the asset's path.
	heirs map[string]heir

	// unsteady holds every path whose content differed in the last look.
	unsteady map[string]bool

	notices map[string][]protocol.Diagnostic

	// audited is the audit whose findings were taken into account.
	audited time.Duration

	// whole is true once a look has compared every path with the current baseline and policy.
	whole bool

	// summary is what the last look found, without its changes.
	summary protocol.Observation
}

// header is the part of the state that concerns no single path.
type header struct {
	// Release and Tree name the baseline, and Rules the policy that captured content depends on.
	Release string `json:"release"`

	Tree string `json:"tree"`

	Rules string `json:"rules"`

	// Rebuilding forbids restorations until every file was compared again after the state had been damaged. Damaged is
	// true until the control plane knows.
	Rebuilding bool `json:"rebuilding,omitempty"`

	Damaged bool `json:"damaged,omitempty"`

	// Held is true from before an operation replaces files until every file was compared again. A file that agrees
	// then does so because of Runtime.
	Held bool `json:"held,omitempty"`

	// Absent says since when managed files have been missing, by path.
	Absent map[string]vacancy `json:"absent,omitempty"`

	// Authors names the sessions that wrote content, by path.
	Authors map[string]authorship `json:"authors,omitempty"`

	// Acknowledged identifies the last summary that the control plane has.
	Acknowledged string `json:"acknowledged,omitempty"`
}

type authorship struct {
	Session string `json:"session"`

	Digest string `json:"digest"`
}

type vacancy struct {
	Since time.Duration `json:"since"`

	At time.Time `json:"at"`
}

type sighting struct {
	digest  string
	reading time.Duration
	at      time.Time
}

// track is the history of one path. Its captured content is in a file of its own.
type track struct {
	Change protocol.Change `json:"change"`

	// Digest is that of the live file. The one in Change may be keyed.
	Digest string `json:"digest,omitempty"`

	Body string `json:"body,omitempty"`

	// Release is set once Runtime has replaced the content, and names the release that it differed from.
	Release string `json:"release,omitempty"`

	// Since is the reading at which the path first disagreed, and Restored the one of the last restoration.
	Since time.Duration `json:"since"`

	Restored time.Duration `json:"restored,omitempty"`

	// Strikes counts restorations in a row that the application undid at once.
	Strikes int `json:"strikes,omitempty"`

	// Active is true while the live file differs, and Captured once its content was compared under the current policy.
	Active bool `json:"active,omitempty"`

	Captured bool `json:"captured,omitempty"`

	// Attempted is true from before a restoration until its outcome is recorded.
	Attempted bool `json:"attempted,omitempty"`

	// Kept is true after a ruling left this content in place.
	Kept bool `json:"kept,omitempty"`

	// Reported is true once the control plane has a change of this path that it does not know the end of.
	Reported bool `json:"reported,omitempty"`

	// Acknowledged identifies the last state of the change that the control plane has.
	Acknowledged string `json:"acknowledged,omitempty"`
}

// captured is the part of a change that can be large.
type captured struct {
	Patch json.RawMessage `json:"patch,omitempty"`

	Content []byte `json:"content,omitempty"`
}

func newWatch(directory string) *watch {
	return &watch{
		directory: directory,
		tracks:    make(map[string]*track),
		past:      make(map[string]*track),
		known:     make(map[string]deploy.Signature),
		sightings: make(map[string]sighting),
		same:      make(map[string]string),
		assets:    make(map[string]bool),
		heirs:     make(map[string]heir),
		unsteady:  make(map[string]bool),
		notices:   make(map[string][]protocol.Diagnostic),
	}
}

// state returns the watch of an instance, from disk the first time. Damaged state is set aside and rebuilt.
func (agent *Agent) state(item *instance) (*watch, error) {
	if item.watch != nil {
		return item.watch, nil
	}

	watch := newWatch(filepath.Join(item.directory, loopDirectory))
	err := watch.load()

	if errors.Is(err, errCorrupt) {
		agent.logger.Error("The state of live changes is damaged and is rebuilt.", "instance", item.id, "error", err)

		aside := filepath.Join(item.directory, loopDirectory+".damaged")

		if err := os.RemoveAll(aside); err != nil {
			return nil, err
		}

		if err := os.Rename(watch.directory, aside); err != nil {
			return nil, err
		}

		watch = newWatch(watch.directory)
		watch.header = header{Rebuilding: true, Damaged: true}

		if err := watch.save(); err != nil {
			return nil, err
		}

		agent.note(protocol.Record{
			Action: protocol.ActionRebuild, Phase: protocol.PhaseObserved, InstanceID: item.id,
		}, essential)

		err = nil
	}

	if err != nil {
		return nil, err
	}

	for _, track := range watch.tracks {
		agent.tenure.raise(max(track.Since, track.Restored))
	}

	for _, gone := range watch.header.Absent {
		agent.tenure.raise(gone.Since)
	}

	item.watch = watch

	return watch, nil
}

func (watch *watch) load() error {
	entries, err := os.ReadDir(watch.directory)

	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}

	err = readRecord(filepath.Join(watch.directory, headerName), &watch.header)

	// The header is written first, so tracks without one mean that it was lost.
	if errors.Is(err, fs.ErrNotExist) && len(entries) > 0 {
		return errCorrupt
	}

	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	bodies := make(map[string]bool)

	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), trackPrefix) {
			continue
		}

		var track track

		if err := readRecord(filepath.Join(watch.directory, entry.Name()), &track); err != nil {
			return err
		}

		if entry.Name() != track.name() {
			return errCorrupt
		}

		bodies[track.Body] = true
		watch.shelf(&track)[track.key()] = &track
	}

	// An interruption can leave content that no track names, and unfinished writes.
	for _, entry := range entries {
		if entry.Name() != headerName && !strings.HasPrefix(entry.Name(), trackPrefix) && !bodies[entry.Name()] {
			_ = os.Remove(filepath.Join(watch.directory, entry.Name()))
		}
	}

	return nil
}

// key identifies a track. A path can have one for each release that it differed from.
func (track *track) key() string {
	if track.Release == "" {
		return track.Change.Path
	}

	return track.Change.Path + "\n" + track.Release
}

func (track *track) name() string {
	return trackPrefix + release.HashContent([]byte(track.key()))[:32] + ".json"
}

func (watch *watch) shelf(track *track) map[string]*track {
	if track.Release == "" {
		return watch.tracks
	}

	return watch.past
}

// find returns the track with a key, or nil.
func (watch *watch) find(key string) *track {
	if track := watch.tracks[key]; track != nil {
		return track
	}

	return watch.past[key]
}

func (watch *watch) save() error {
	if err := os.MkdirAll(watch.directory, 0o700); err != nil {
		return err
	}

	return writeRecord(filepath.Join(watch.directory, headerName), watch.header)
}

// store writes one track, after its content when that is new.
func (watch *watch) store(track *track, body *captured) error {
	former := track.Body

	if body != nil {
		track.Body = ""
	}

	if body != nil && (len(body.Patch) > 0 || len(body.Content) > 0) {
		content, err := json.Marshal(body)

		if err != nil {
			return err
		}

		track.Body = bodyPrefix + release.HashContent(append([]byte(track.key()+"\n"), content...))[:32] + ".json"

		if err := writeContent(filepath.Join(watch.directory, track.Body), content); err != nil {
			return err
		}
	}

	if err := writeRecord(filepath.Join(watch.directory, track.name()), track); err != nil {
		return err
	}

	watch.shelf(track)[track.key()] = track

	if former != "" && former != track.Body {
		_ = os.Remove(filepath.Join(watch.directory, former))
	}

	return nil
}

// drop forgets a track. It goes before its content, so an interruption cannot leave a track without it.
func (watch *watch) drop(track *track) error {
	if track == nil {
		return nil
	}

	if err := os.Remove(filepath.Join(watch.directory, track.name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	delete(watch.shelf(track), track.key())

	if track.Body != "" {
		_ = os.Remove(filepath.Join(watch.directory, track.Body))
	}

	return nil
}

// retire ends a change whose content Runtime has replaced. What the control plane lacks about it is kept until it
// arrives, and what it has stays undecided there.
func (watch *watch) retire(live *track) error {
	if live.identify() != live.Acknowledged {
		change, err := watch.carry(live)

		if err != nil {
			return err
		}

		past := &track{Change: live.Change, Digest: live.Digest, Since: live.Since, Release: watch.header.Release}

		if err := watch.store(past, &captured{Patch: change.Patch, Content: change.Content}); err != nil {
			return err
		}
	}

	return watch.drop(live)
}

// carry returns the change of a track with its content.
func (watch *watch) carry(track *track) (protocol.Change, error) {
	change := track.Change

	if track.Body == "" {
		return change, nil
	}

	var body captured

	if err := readRecord(filepath.Join(watch.directory, track.Body), &body); err != nil {
		return change, err
	}

	change.Patch = body.Patch
	change.Content = body.Content

	return change, nil
}

// align starts over when the baseline or the policy is another one. A new policy does not make a change younger.
func (watch *watch) align(active deploy.Pointer, mandate *mandate) error {
	moved := watch.header.Release != active.Release || watch.header.Tree != active.Tree

	if !moved && watch.header.Rules == mandate.digest {
		return nil
	}

	clear(watch.sightings)
	clear(watch.same)
	clear(watch.notices)

	watch.whole = false

	if moved {
		clear(watch.assets)
	}

	// The tracks change first. After an interruption in between, the header still asks for the same again.
	for _, track := range maps.Clone(watch.tracks) {
		// A promotion replaced the content, so whatever differs now is a new change.
		if moved && (track.Active || track.Change.Action == protocol.DriftRestore) {
			if err := watch.retire(track); err != nil {
				return err
			}

			continue
		}

		if moved && !track.Reported {
			if err := watch.drop(track); err != nil {
				return err
			}

			continue
		}

		if !track.Active {
			continue
		}

		track.Captured = false
		track.Kept = false
		track.Change.Action = ""
		track.Change.Due = nil

		if err := watch.store(track, nil); err != nil {
			return err
		}
	}

	if moved {
		watch.header.Held = false
		watch.header.Absent = nil
	}

	watch.header.Release = active.Release
	watch.header.Tree = active.Tree
	watch.header.Rules = mandate.digest

	return watch.save()
}

// identify returns a value that differs when the control plane should hear about the change again.
func (track *track) identify() string {
	change := track.Change
	due := change.Due != nil
	change.Latest = time.Time{}
	change.Due = nil

	content, _ := json.Marshal(struct {
		Change protocol.Change
		Due    bool
	}{change, due})

	return release.HashContent(content)
}

// outstanding reports whether the control plane lacks something about the path.
func (track *track) outstanding() bool {
	if track.Active || track.Change.Action == protocol.DriftRestore {
		return track.Captured && track.identify() != track.Acknowledged
	}

	return track.Reported
}

// spent reports whether nothing about the path matters any more.
func (track *track) spent(reading time.Duration) bool {
	return !track.Active && !track.outstanding() && (track.Restored == 0 || reading-track.Restored > contested)
}
