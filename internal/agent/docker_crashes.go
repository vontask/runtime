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
)

// Watch follows the engine's events. They come in order, so a container's start and its use of too much memory are known
// before its exit.
func (docker *Docker) Watch(ctx context.Context, tell func(exit Exit)) error {
	scope, cancel := context.WithCancel(ctx)

	defer cancel()

	filters := client.Filters{}.Add("type", string(events.ContainerEventType)).Add("label", labelInstance)
	stream := docker.engine.Events(scope, client.EventsListOptions{Filters: filters})
	started := make(map[string]time.Time)
	exhausted := make(map[string]bool)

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
			case events.ActionOOM:
				exhausted[id] = true
			case events.ActionDestroy:
				delete(started, id)
				delete(exhausted, id)
			case events.ActionDie:
				if !docker.foreign(message.Actor.Attributes) {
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

	return &Exit{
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
