package agent

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/vontask/runtime/internal/agent/console"
	"github.com/vontask/runtime/internal/agent/files"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/protocol/channel"
)

const (
	// listening separates searches for applications whose output is not being recorded yet.
	listening = 2 * time.Second

	// memory limits the stored output of one instance in bytes, and remembrance its age.
	memory = 8 << 20

	remembrance = 7 * 24 * time.Hour

	// torrent is how many bytes of output are recorded for each second, and swell what may come at once.
	torrent = 1 << 20

	swell = 4 << 20

	// utterance bounds one command in bytes, and recollection the lines of one search.
	utterance = 4096

	recollection = 1000
)

// Teller is implemented by a provider that declares the output capability.
type Teller interface {
	// Follow passes on what the application has written from a time on, and then what it writes, until it exits or the
	// context ends. It begins with the first line that has the time itself, if that line is still kept. Every line is
	// passed on in order, and one whose text cannot be given is passed on as dropped. It returns nil once no more
	// output follows.
	Follow(ctx context.Context, instance string, after time.Time, tell func(line protocol.Line) error) error
}

// register keeps the output of one application and how far recording has come.
type register interface {
	Last() console.Mark

	Record(line protocol.Line, mark console.Mark) error

	Break(at time.Time) error
}

// audience records the output of every application on this machine. Recording does not depend on anybody watching, so
// that the reason for a crash can still be found afterwards.
type audience struct {
	mutex sync.Mutex
	logs  map[string]*recording
}

// recording is guarded by the mutex of its audience. The log guards itself.
type recording struct {
	log *console.Log

	// active is true while the output is being followed, and heard names the last process that was followed to its end.
	active bool
	heard  string

	// watchers counts the sessions that are reading.
	watchers int
}

// listen follows applications until ctx ends.
func (agent *Agent) listen(ctx context.Context) {
	var followers sync.WaitGroup

	defer func() {
		followers.Wait()
		agent.audience.close()
	}()

	next := time.Duration(0)

	for {
		for _, item := range agent.snapshot() {
			agent.attend(ctx, item, &followers)
		}

		if agent.clock.Elapsed() >= next {
			agent.silence()

			next = agent.clock.Elapsed() + sweeping
		}

		if !pause(ctx, agent.clock, listening) {
			return
		}
	}
}

// attend starts following an application unless that already happens or its last process has been heard completely.
func (agent *Agent) attend(ctx context.Context, item *instance, followers *sync.WaitGroup) {
	provider := agent.providers[item.settlement().Provider]
	teller, able := provider.(Teller)

	if !able || !hasCapability(provider, protocol.CapabilityOutput) {
		return
	}

	if _, err := os.Stat(item.directory); err != nil {
		return
	}

	current, err := agent.audience.open(agent.recordings(item.id), item.id)

	if err != nil {
		agent.logger.Error("Opening stored console output failed.", "instance", item.id, "error", err)

		return
	}

	var known recording

	agent.audience.update(func() { known = *current })

	if known.active {
		return
	}

	item.mutex.Lock()

	observed := item.observed

	item.mutex.Unlock()

	// Reports are seconds apart, which somebody who is watching a restart would notice.
	if known.watchers > 0 {
		scope, cancel := context.WithTimeout(ctx, observing)

		if fresh, err := provider.Observe(scope, item.id); err == nil {
			observed = fresh
		}

		cancel()
	}

	if !observed.Exists || observed.Process == "" || observed.Process == known.heard {
		return
	}

	agent.audience.update(func() { current.active = true })

	followers.Go(func() {
		err := agent.transcribe(ctx, teller, item, current.log)

		if err == nil {
			err = agent.exhaust(ctx, provider, item.id, observed.Process, current.log)
		}

		if err != nil && ctx.Err() == nil {
			agent.logger.Warn("Following console output failed and will be retried.", "instance", item.id)
		}

		agent.audience.update(func() {
			current.active = false

			if err == nil {
				current.heard = observed.Process
			}
		})
	})
}

// exhaust notes that a process was heard to its end. An engine also ends the stream when it cannot read its own log
// any further. The process is still running then, and what it writes next must be followed as well.
func (agent *Agent) exhaust(
	ctx context.Context,
	provider Provider,
	instance, process string,
	log *console.Log,
) error {
	scope, cancel := context.WithTimeout(ctx, observing)

	defer cancel()

	observed, err := provider.Observe(scope, instance)

	if err != nil {
		return err
	}

	if observed.Process == process && observed.running() {
		return errors.New("the engine ended the output of a running application")
	}

	return log.Finish()
}

// transcribe reads the same rendition as crash reporting. Never start an unfiltered recording when it is unavailable.
func (agent *Agent) transcribe(ctx context.Context, teller Teller, item *instance, log *console.Log) error {
	if err := item.acquire(ctx); err != nil {
		return err
	}

	revision := item.active()
	masks, err := agent.masks(item)

	item.free()

	if err != nil {
		return err
	}

	if masks == nil {
		return errors.New("the release has no record of its secrets")
	}

	filter := newFilter(masks)

	return agent.follow(ctx, teller, item.id, log, func(line *protocol.Line) error {
		if item.active() != revision {
			return errors.New("the active release changed during recording")
		}

		filter.apply(line)

		return nil
	})
}

func (agent *Agent) masks(item *instance) ([]string, error) {
	engine, err := agent.open(item)

	if err != nil {
		return nil, err
	}

	defer engine.Close()

	tree, err := engine.Active()

	if err != nil {
		return nil, err
	}

	return engine.Masks(tree)
}

// limiter allows a steady rate with bursts.
type limiter struct {
	allowance float64
	filled    time.Duration

	// dropped counts the lines that are not recorded, and at is when the last of them was written.
	dropped int64
	at      time.Time
}

func (limiter *limiter) admit(now time.Duration, size int) bool {
	cost := float64(size)

	limiter.allowance = min(swell, limiter.allowance+torrent*(now-limiter.filled).Seconds())
	limiter.filled = now

	if cost > limiter.allowance {
		return false
	}

	limiter.allowance -= cost

	return true
}

// follow records output no faster than a fixed rate. What exceeds it is counted instead, because an application must
// not be able to occupy the disk of its machine through its console. Every line is either recorded or counted, and the
// position that is stored with it says so. After an interruption the provider therefore repeats exactly what was lost.
func (agent *Agent) follow(
	ctx context.Context,
	teller Teller,
	instance string,
	log register,
	filter func(*protocol.Line) error,
) error {
	anchor := log.Last()

	position := anchor
	repeats := 0
	joined := anchor.At.IsZero()
	limiter := limiter{allowance: swell, filled: agent.clock.Elapsed()}

	var recording sync.Mutex

	// A failure keeps the count, which is not part of the stored position either.
	settle := func() error {
		if limiter.dropped == 0 {
			return nil
		}

		if err := log.Record(protocol.Line{At: limiter.at, Dropped: limiter.dropped}, position); err != nil {
			return err
		}

		limiter.dropped = 0

		return nil
	}

	scope, cancel := context.WithCancelCause(ctx)

	var settling sync.WaitGroup

	// An application may fall silent after a flood, and whoever watches should still learn that lines are missing.
	settling.Go(func() {
		for pause(scope, agent.clock, listening) {
			recording.Lock()

			err := settle()

			recording.Unlock()

			// Following again reports the failure and reads what could not be counted once more.
			if err != nil {
				cancel(err)

				return
			}
		}
	})

	err := teller.Follow(scope, instance, anchor.At, func(line protocol.Line) error {
		recording.Lock()

		defer recording.Unlock()

		size := len(line.Text) + 32

		// A repeated line passes the filter too, because a secret may continue in the line after it.
		if err := filter(&line); err != nil {
			return err
		}

		if !joined && !line.At.IsZero() {
			joined = true

			// The provider begins with the lines at the stored time. Only those that were handled already are repeated.
			if line.At.Equal(anchor.At) {
				repeats = anchor.Count
			} else if !anchor.Ended {
				if err := log.Break(line.At); err != nil {
					return err
				}
			}
		}

		if repeats > 0 {
			repeats--

			return nil
		}

		next := position.Advance(line.At)

		// Nobody knows when it was written, so it takes the newest time that is known.
		if line.At = cmp.Or(line.At, position.At); line.At.IsZero() {
			line.At = agent.clock.Now()
		}

		if line.Dropped > 0 || !limiter.admit(agent.clock.Elapsed(), size) {
			limiter.dropped += max(line.Dropped, 1)
			limiter.at = line.At
			position = next

			return nil
		}

		if err := settle(); err != nil {
			return err
		}

		if err := log.Record(line, next); err != nil {
			return err
		}

		position = next

		return nil
	})

	failure := context.Cause(scope)

	cancel(nil)
	settling.Wait()

	return errors.Join(err, failure, settle())
}

func (audience *audience) update(change func()) {
	audience.mutex.Lock()

	defer audience.mutex.Unlock()

	change()
}

func (audience *audience) open(directory string, id string) (*recording, error) {
	audience.mutex.Lock()

	defer audience.mutex.Unlock()

	if current := audience.logs[id]; current != nil {
		return current, nil
	}

	log, err := console.Open(directory, memory)

	if err != nil {
		return nil, err
	}

	if audience.logs == nil {
		audience.logs = make(map[string]*recording)
	}

	current := &recording{log: log}

	audience.logs[id] = current

	return current, nil
}

func (audience *audience) close() {
	audience.mutex.Lock()

	defer audience.mutex.Unlock()

	for id, current := range audience.logs {
		_ = current.log.Close()

		delete(audience.logs, id)
	}
}

// recordings returns where the output of an instance is stored, away from the files that its application can reach.
func (agent *Agent) recordings(id string) string {
	return filepath.Join(agent.settings.Directory, "filtered-consoles", id)
}

// silence deletes output that is too old, or whose instance is gone.
func (agent *Agent) silence() {
	entries, err := os.ReadDir(agent.recordings(""))

	if errors.Is(err, fs.ErrNotExist) {
		return
	}

	if err != nil {
		agent.logger.Error("Looking for old console output failed.", "error", err)

		return
	}

	for _, entry := range entries {
		if !identifier.MatchString(entry.Name()) {
			continue
		}

		if err := agent.neglect(entry.Name()); err != nil {
			agent.logger.Error("Deleting old console output failed and will be retried.",
				"instance", entry.Name(), "error", err)
		}
	}
}

func (agent *Agent) neglect(id string) error {
	audience := &agent.audience
	location := agent.recordings(id)

	current, err := audience.open(location, id)

	if err != nil {
		return err
	}

	audience.mutex.Lock()

	defer audience.mutex.Unlock()

	_, err = os.Stat(filepath.Join(agent.settings.Directory, "instances", id))

	if current.active || current.watchers > 0 || !errors.Is(err, fs.ErrNotExist) {
		return current.log.Expire(agent.clock.Now().Add(-remembrance))
	}

	delete(audience.logs, id)

	return errors.Join(current.log.Close(), os.RemoveAll(location))
}

// recite sends stored output, and what follows it when the session asks for that.
func (agent *Agent) recite(
	ctx context.Context,
	stream *channel.Stream,
	item *instance,
	request protocol.ConsoleRequest,
) error {
	provider := agent.providers[item.settlement().Provider]

	if _, able := provider.(Teller); !able || !hasCapability(provider, protocol.CapabilityOutput) {
		return &files.Refusal{Code: codeUnsupported, Message: "What the instance runs with has no console output."}
	}

	current, err := agent.audience.open(agent.recordings(item.id), item.id)

	if err != nil {
		return err
	}

	agent.audience.update(func() { current.watchers++ })

	defer agent.audience.update(func() { current.watchers-- })

	var output protocol.Output

	if request.After != nil {
		output, err = current.log.Read(*request.After)
	} else {
		output, err = current.log.Search(request.Before, request.Search, min(max(request.Tail, 0), recollection))
	}

	// A reader that falls behind makes the write wait. What is deleted meanwhile is reported as lost by the next read,
	// so nothing has to be kept for it in memory.
	for err == nil {
		if err := channel.WriteMessage(stream, output); err != nil {
			return err
		}

		if !request.Follow {
			return stream.Finish()
		}

		if err := current.log.Wait(ctx, output.Next); err != nil {
			return err
		}

		output, err = current.log.Read(output.Next)
	}

	return err
}

// command passes one line to the application. It is written nowhere on this machine.
func (agent *Agent) command(ctx context.Context, stream *channel.Stream, item *instance, line string) error {
	provider := agent.providers[item.settlement().Provider]
	speaker, able := provider.(Console)

	if !able || !hasCapability(provider, protocol.CapabilityConsole) {
		return &files.Refusal{Code: codeUnsupported, Message: "What the instance runs with accepts no console commands."}
	}

	if line == "" || len(line) > utterance || strings.ContainsAny(line, "\r\n\x00") {
		return &files.Refusal{Code: codeInvalid, Message: "A command is one line that is not empty."}
	}

	limited, cancel := context.WithTimeout(ctx, observing)

	defer cancel()

	observed, err := provider.Observe(limited, item.id)

	if err != nil {
		return err
	}

	if !observed.running() {
		return &files.Refusal{Code: codeStopped, Message: "The application is not running."}
	}

	if err := speaker.Send(limited, item.id, line); err != nil {
		return err
	}

	if err := channel.WriteMessage(stream, struct{}{}); err != nil {
		return err
	}

	return stream.Finish()
}
