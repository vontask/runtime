package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"slices"
	"time"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

const (
	// observations is how many changes one request may carry, and freight how many bytes of their content.
	observations = 100

	freight = 2 << 20
)

// label returns a value that differs when a summary says something new.
func label(summary protocol.Observation) string {
	summary.At = time.Time{}
	summary.Changes = nil
	summary.Settled = nil

	content, _ := json.Marshal(summary)

	return release.HashContent(content)
}

// parcelled is one observation with what has to be remembered once it was accepted.
type parcelled struct {
	item    *instance
	summary string

	entries []consigned

	// observations holds one for each release that Runtime has replaced since, and the present one last.
	observations []protocol.Observation

	size int

	// partial is true when the instance has more to send.
	partial bool
}

// consigned is one path as it was sent. State identifies the change, or is empty for a path that agrees again.
type consigned struct {
	key, state string

	wanted protocol.AcceptedChange
}

// relay sends live changes as they are found, and again until the control plane has stored them.
func (agent *Agent) relay(ctx context.Context) {
	delay := newBackoff()
	delay.limit = auditing

	for {
		select {
		case <-ctx.Done():
			return
		case <-agent.observed:
		}

		if !agent.barrier.pass(ctx) {
			return
		}

		agent.working(1)
		complete, err := agent.submit(ctx)
		agent.working(-1)

		if err != nil && isTransient(err) {
			agent.sever()
			notify(agent.observed)
		}

		if err == nil && complete {
			delay.reset()

			continue
		}

		if err != nil && ctx.Err() == nil {
			agent.logger.Warn("Live changes were not accepted. They are kept and will be sent again.", "error", err)
		}

		if !pause(ctx, agent.clock, delay.next()) {
			return
		}

		notify(agent.observed)
	}
}

// submit sends everything outstanding once and reports whether the control plane stored all of it. One request that is
// refused does not hold back the others.
func (agent *Agent) submit(ctx context.Context) (bool, error) {
	complete := true

	var refusal error
	var batch []parcelled

	count, size := 0, 0

	send := func() error {
		if len(batch) == 0 {
			return nil
		}

		stored, err := agent.offer(ctx, batch)
		complete = complete && stored
		batch, count, size = nil, 0, 0

		if err != nil && !isTransient(err) {
			refusal = err

			return nil
		}

		return err
	}

	for _, item := range agent.snapshot() {
		for item.unsent.Load() {
			// The next look announces what an operation holds back now.
			if !item.attempt() {
				complete = false

				break
			}

			next, exists := agent.gather(item)

			item.free()

			if !exists {
				break
			}

			if count+len(next.entries) > observations || size+next.size > freight {
				if err := send(); err != nil {
					return false, err
				}
			}

			batch = append(batch, next)
			count += len(next.entries)
			size += next.size

			if !next.partial {
				break
			}

			// The rest depends on what this part leaves behind.
			if err := send(); err != nil {
				return false, err
			}

			if !complete {
				break
			}
		}
	}

	if err := send(); err != nil {
		return false, err
	}

	return complete && refusal == nil, refusal
}

// gather collects what the control plane lacks about one instance. The caller must hold busy.
func (agent *Agent) gather(item *instance) (parcelled, bool) {
	watch := item.watch

	if watch == nil || !watch.whole || watch.summary.Placement != item.settlement().Placement {
		return parcelled{}, false
	}

	next := parcelled{item: item, summary: label(watch.summary)}
	releases := make(map[string][]string)

	for _, key := range slices.Sorted(maps.Keys(watch.past)) {
		former := watch.past[key].Release
		releases[former] = append(releases[former], key)
	}

	for _, former := range slices.Sorted(maps.Keys(releases)) {
		observation := watch.summary
		observation.ReleaseID = former

		agent.pack(&next, observation, releases[former])
	}

	agent.pack(&next, watch.summary, watch.list())

	return next, len(next.entries) > 0 || next.summary != watch.header.Acknowledged
}

// pack adds one observation with the tracks that the control plane lacks, as far as there is room.
func (agent *Agent) pack(next *parcelled, observation protocol.Observation, keys []string) {
	item := next.item
	watch := item.watch

	for _, key := range keys {
		track := watch.find(key)

		if track.Release == "" && !track.outstanding() {
			continue
		}

		if len(next.entries) >= observations || next.size >= freight {
			next.partial = true

			break
		}

		entry := consigned{key: key, wanted: protocol.AcceptedChange{InstanceID: item.id, Path: track.Change.Path}}

		if track.Release == "" && !track.Active && track.Change.Action != protocol.DriftRestore {
			next.entries = append(next.entries, entry)
			observation.Settled = append(observation.Settled, entry.wanted.Path)

			continue
		}

		change, err := watch.carry(track)

		// The next look captures the file again.
		if err != nil {
			track.Captured = track.Captured && !errors.Is(err, errCorrupt) && !errors.Is(err, fs.ErrNotExist)

			agent.logger.Error("Reading a captured change failed.", "instance", item.id, "error", err)

			continue
		}

		entry.state = track.identify()
		entry.wanted.Digest = change.Digest
		entry.wanted.Form = change.Form

		next.entries = append(next.entries, entry)
		next.size += len(change.Patch) + len(change.Content)
		observation.Changes = append(observation.Changes, change)
	}

	next.observations = append(next.observations, observation)
}

// offer sends one request and remembers exactly what the control plane has stored.
func (agent *Agent) offer(ctx context.Context, batch []parcelled) (bool, error) {
	request := protocol.ObservationBatch{Observations: make([]protocol.Observation, 0, len(batch))}

	if held := agent.charter.current(); held != nil {
		request.PolicyVersion = held.version
	}

	for _, next := range batch {
		request.Observations = append(request.Observations, next.observations...)
	}

	receipt, err := agent.client.Observe(ctx, request)

	if err != nil {
		return false, err
	}

	complete := true

	for _, next := range batch {
		stored, err := agent.settle(ctx, next, receipt.Accepted)

		if err != nil {
			agent.logger.Error("Recording what was accepted failed.", "instance", next.item.id, "error", err)
		}

		complete = complete && stored && err == nil
	}

	return complete, nil
}

func (agent *Agent) settle(ctx context.Context, next parcelled, accepted []protocol.AcceptedChange) (bool, error) {
	scope, cancel := context.WithTimeout(ctx, respite)

	defer cancel()

	// Sending it again is harmless.
	if err := next.item.acquire(scope); err != nil {
		return false, nil
	}

	defer next.item.free()

	watch := next.item.watch

	if watch == nil {
		return true, nil
	}

	complete := true
	reading := agent.tenure.read()

	for _, entry := range next.entries {
		track, state := watch.find(entry.key), entry.state

		if !slices.Contains(accepted, entry.wanted) {
			complete = false

			continue
		}

		if track == nil {
			continue
		}

		if track.Release != "" {
			// An operation can have replaced another edit of the same file meanwhile.
			if track.identify() != state {
				complete = false

				continue
			}

			if err := watch.drop(track); err != nil {
				return false, err
			}

			continue
		}

		// Whatever happened since is outstanding on its own.
		switch {
		case state == "":
			track.Reported = false
		case track.identify() == state && !track.Active:
			track.Acknowledged = state
			track.Reported = false
		default:
			track.Acknowledged = state
			track.Reported = true
		}

		if track.spent(reading) {
			if err := watch.drop(track); err != nil {
				return false, err
			}

			continue
		}

		if err := watch.store(track, nil); err != nil {
			return false, err
		}
	}

	if !complete {
		return false, nil
	}

	watch.header.Acknowledged = next.summary
	watch.header.Damaged = false

	if err := watch.save(); err != nil {
		return false, err
	}

	outstanding := next.partial || len(watch.past) > 0 || label(watch.summary) != next.summary

	for _, track := range watch.tracks {
		outstanding = outstanding || track.outstanding()
	}

	next.item.unsent.Store(outstanding)

	return true, nil
}
