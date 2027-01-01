package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/events"
	"github.com/moby/moby/client"

	"github.com/vontask/runtime/internal/protocol"
)

const (
	// recounted is how many lines are read from the end of a crashed application's output.
	recounted = "500"

	// draught bounds what is held of them before secrets are replaced, which can make the text longer or shorter.
	draught = 4 * protocol.OutputLimit

	// reminiscence is how many events the engine keeps until it stops.
	reminiscence = 256

	// killed is the exit code after SIGKILL. The kernel sends that at the memory limit, which Docker can fail to report.
	killed = 137
)

// Watch follows the engine's events. They come in order, so a container's start and its use of too much memory are known
// before its exit. Before new events, the engine repeats those since the given time that it still remembers.
func (docker *Docker) Watch(ctx context.Context, since time.Time, tell func(exit Exit)) error {
	scope, cancel := context.WithCancel(ctx)

	defer cancel()

	filters := client.Filters{}.Add("type", string(events.ContainerEventType)).Add("label", labelInstance)
	options := client.EventsListOptions{Filters: filters}

	var began time.Time

	if !since.IsZero() {
		var err error

		if began, err = docker.now(ctx); err != nil {
			return err
		}

		options.Since = formatInstant(since)
	}

	stream := docker.engine.Events(scope, options)
	started := make(map[string]time.Time)
	exhausted := make(map[string]bool)
	signalled := make(map[string]bool)

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-stream.Err:
			return fmt.Errorf("follow engine events: %w", err)
		case message := <-stream.Messages:
			id := message.Actor.ID
			at := time.Unix(0, message.TimeNano).UTC()

			switch message.Action {
			case events.ActionStart:
				started[id] = at
				delete(signalled, id)
			case events.ActionKill:
				signalled[id] = true
			case events.ActionOOM:
				exhausted[id] = true
			case events.ActionDestroy:
				delete(started, id)
				delete(exhausted, id)
				delete(signalled, id)
			case events.ActionDie:
				// Which operation asked for an earlier exit is no longer known, but somebody did.
				asked := signalled[id] && at.Before(began)

				if !asked && !docker.foreign(message.Actor.Attributes) {
					code, _ := strconv.Atoi(message.Actor.Attributes["exitCode"])

					tell(Exit{
						Instance:  message.Actor.Attributes[labelInstance],
						Process:   id + "@" + at.Format(time.RFC3339Nano),
						Started:   started[id],
						At:        at,
						Code:      code,
						Exhausted: exhausted[id],
					})
				}

				delete(started, id)
				delete(exhausted, id)
				delete(signalled, id)
			}
		}
	}
}

// now returns the engine's own time, which stamps its events.
func (docker *Docker) now(ctx context.Context) (time.Time, error) {
	result, err := docker.engine.Info(ctx, client.InfoOptions{})

	if err != nil {
		return time.Time{}, fmt.Errorf("reach docker engine: %w", err)
	}

	at, err := time.Parse(time.RFC3339Nano, result.Info.SystemTime)

	if err != nil {
		return time.Time{}, fmt.Errorf("read the engine's time: %w", err)
	}

	return at, nil
}

// severed reports whether the engine has restarted since a container exited. It then no longer remembers the exit. An
// engine that has forgotten it for the number of events since cannot tell, and the exit counts as the application's own.
func (docker *Docker) severed(ctx context.Context, id string, at time.Time) (bool, error) {
	now, err := docker.now(ctx)

	if err != nil {
		return false, err
	}

	scope, cancel := context.WithCancel(ctx)

	defer cancel()

	// The engine ends the stream at once, because the time has passed.
	stream := docker.engine.Events(scope, client.EventsListOptions{
		Since: formatInstant(time.Unix(1, 0)), Until: formatInstant(now),
	})

	count := 0

	for {
		select {
		case err := <-stream.Err:
			if errors.Is(err, io.EOF) {
				return count < reminiscence, nil
			}

			return false, fmt.Errorf("read engine events: %w", err)
		case message := <-stream.Messages:
			count++

			if message.Actor.ID == id && message.Action == events.ActionDie &&
				!time.Unix(0, message.TimeNano).Before(at.Add(-time.Second)) {
				return false, nil
			}
		}
	}
}

// Examine ignores a container that the engine restarts itself.
func (docker *Docker) Examine(ctx context.Context, instance string) (*Exit, error) {
	items, err := docker.mine(ctx, instance)

	if err != nil || len(items) == 0 || items[0].Labels[labelSupervised] == "" {
		return nil, err
	}

	result, err := docker.engine.ContainerInspect(ctx, items[0].ID, client.ContainerInspectOptions{})

	if err != nil {
		return nil, fmt.Errorf("inspect container: %w", err)
	}

	state := result.Container.State

	// An earlier attempt to replace the container ended before it was started.
	if state != nil && state.Status == container.StateCreated {
		return &Exit{Instance: instance, Process: items[0].ID + "@" + state.StartedAt}, nil
	}

	if state == nil || state.Status != container.StateExited {
		return nil, nil
	}

	started, err := time.Parse(time.RFC3339Nano, state.StartedAt)

	if err != nil {
		return nil, fmt.Errorf("read when the container started: %w", err)
	}

	finished, err := time.Parse(time.RFC3339Nano, state.FinishedAt)

	if err != nil {
		return nil, fmt.Errorf("read when the container exited: %w", err)
	}

	severed, err := docker.severed(ctx, items[0].ID, finished)

	if err != nil {
		return nil, err
	}

	return &Exit{
		Severed:   severed,
		Instance:  instance,
		Process:   items[0].ID + "@" + state.StartedAt,
		Started:   started,
		At:        finished.UTC(),
		Code:      state.ExitCode,
		Exhausted: state.OOMKilled,
	}, nil
}

// Recall reads the engine's log, which survives the exit.
func (docker *Docker) Recall(ctx context.Context, exit Exit) (string, error) {
	id, _, _ := strings.Cut(exit.Process, "@")
	options := client.ContainerLogsOptions{
		ShowStdout: true, ShowStderr: true, Timestamps: true, Tail: recounted, Until: formatInstant(exit.At.Add(time.Second)),
	}

	if !exit.Started.IsZero() {
		options.Since = formatInstant(exit.Started)
	}

	output, err := docker.engine.ContainerLogs(ctx, id, options)

	if err != nil {
		return "", fmt.Errorf("read container log: %w", err)
	}

	defer output.Close()

	var lines []string

	size := 0

	err = separateLog(output, func(line protocol.Line) error {
		if line.Dropped > 0 {
			return nil
		}

		// Half a line could hold half a secret, which nothing would recognise.
		if len(line.Text) > draught {
			line.Text = "(a line that is too long was left out)"
		}

		lines = append(lines, line.Text)
		size += len(line.Text) + 1

		for size > draught {
			size -= len(lines[0]) + 1
			lines = lines[1:]
		}

		return nil
	})

	// The engine ends the stream wherever its log ends when the machine lost power.
	if errors.Is(err, io.ErrUnexpectedEOF) {
		err = nil
	}

	return strings.Join(lines, "\n"), err
}

func formatInstant(at time.Time) string {
	return fmt.Sprintf("%d.%09d", at.Unix(), at.Nanosecond())
}
