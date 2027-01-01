package agent

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/vontask/runtime/internal/agent/files"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	// earliest is how much output that was never recorded is kept from the engine, which may hold years of it.
	earliest = 5000

	// letter bounds one message of the engine's log.
	letter = 1 << 20
)

// engineLog bounds the log that the engine keeps for a container. Its own default has no limit, and an application that
// writes too much would fill the machine's disk. A follower that is behind when the engine begins a new file misses the
// lines between, which nothing reports, so the files are large.
var engineLog = container.LogConfig{Type: "local", Config: map[string]string{"max-size": "100m", "max-file": "2"}}

// Send writes one line to the standard input of the running container.
func (docker *Docker) Send(ctx context.Context, instance string, line string) error {
	items, err := docker.mine(ctx, instance)

	if err != nil {
		return err
	}

	if len(items) == 0 {
		return errors.New("the instance has no container")
	}

	id := items[0].ID
	result, err := docker.engine.ContainerInspect(ctx, id, client.ContainerInspectOptions{})

	if err != nil {
		return fmt.Errorf("inspect container: %w", err)
	}

	if result.Container.Config == nil || !result.Container.Config.OpenStdin {
		return &files.Refusal{
			Code: codeUnsupported, Message: "The container has no console input yet. Restart the instance to add it.",
		}
	}

	return docker.write(ctx, id, line)
}

func (docker *Docker) write(ctx context.Context, id, line string) error {
	attached, err := docker.engine.ContainerAttach(ctx, id, client.ContainerAttachOptions{Stream: true, Stdin: true})

	if err != nil {
		return fmt.Errorf("attach to container: %w", err)
	}

	defer attached.Close()

	if deadline, limited := ctx.Deadline(); limited {
		_ = attached.Conn.SetWriteDeadline(deadline)
	}

	if _, err := io.WriteString(attached.Conn, line+"\n"); err != nil {
		return fmt.Errorf("write to container: %w", err)
	}

	return nil
}

// Follow reads the container's log, which the engine keeps until the container is replaced.
func (docker *Docker) Follow(
	ctx context.Context,
	instance string,
	after time.Time,
	tell func(line protocol.Line) error,
) error {
	items, err := docker.mine(ctx, instance)

	if err != nil || len(items) == 0 {
		return err
	}

	options := client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true, Timestamps: true, Follow: true}

	surplus := 0

	if after.IsZero() {
		count, err := docker.tally(ctx, items[0].ID)

		if err != nil {
			return err
		}

		surplus = count - earliest
	} else {
		options.Since = fmt.Sprintf("%d.%09d", after.Unix(), after.Nanosecond())
	}

	scope, cancel := context.WithCancel(ctx)

	defer cancel()

	output, err := docker.engine.ContainerLogs(scope, items[0].ID, options)

	if err != nil {
		return fmt.Errorf("read container log: %w", err)
	}

	defer output.Close()

	return separateLog(output, func(line protocol.Line) error {
		if surplus > 0 {
			surplus--

			line.Dropped = 1
		}

		return tell(line)
	})
}

// tally counts what the engine has kept so far. Asking it for the newest lines alone would not tell how many it omits.
func (docker *Docker) tally(ctx context.Context, id string) (int, error) {
	options := client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true, Timestamps: true}
	output, err := docker.engine.ContainerLogs(ctx, id, options)

	if err != nil {
		return 0, fmt.Errorf("read container log: %w", err)
	}

	defer output.Close()

	count := 0

	err = separateLog(output, func(protocol.Line) error {
		count++

		return nil
	})

	return count, err
}

// separateLog splits the engine's stream, in which every message has a header with its origin and length. A message
// whose time cannot be read has no place among the others, so it is passed on as a dropped line without time or text.
func separateLog(output io.Reader, tell func(line protocol.Line) error) error {
	const standardError = 2

	reader := bufio.NewReaderSize(output, 32<<10)

	var header [8]byte

	for {
		_, err := io.ReadFull(reader, header[:])

		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			return fmt.Errorf("read container log: %w", err)
		}

		size := binary.BigEndian.Uint32(header[4:])

		if header[0] > standardError || size > letter {
			return errors.New("the engine returned a log that cannot be read")
		}

		content := make([]byte, size)

		if _, err := io.ReadFull(reader, content); err != nil {
			return fmt.Errorf("read container log: %w", err)
		}

		stamp, text, _ := strings.Cut(string(content), " ")
		at, err := time.Parse(time.RFC3339Nano, stamp)

		line := protocol.Line{At: at.UTC(), Stream: "stdout", Text: strings.TrimSuffix(text, "\n")}

		if err != nil {
			line = protocol.Line{Stream: "stdout", Dropped: 1}
		}

		if header[0] == standardError {
			line.Stream = "stderr"
		}

		if err := tell(line); err != nil {
			return err
		}
	}
}

// escapes matches the codes with which consoles colour their output, which would otherwise come between a line and its
// pattern.
var escapes = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

// hearing remembers how far the output of each application was compared with its readiness pattern.
type hearing struct {
	mutex sync.Mutex

	known map[string]heard
}

type heard struct {
	process string

	pattern string

	// until is the time of the last line that was compared.
	until time.Time

	matched bool
}

func (hearing *hearing) recall(instance, process, pattern string) heard {
	hearing.mutex.Lock()

	defer hearing.mutex.Unlock()

	if known := hearing.known[instance]; known.process == process && known.pattern == pattern {
		return known
	}

	return heard{process: process, pattern: pattern}
}

func (hearing *hearing) keep(instance string, known heard) {
	hearing.mutex.Lock()

	defer hearing.mutex.Unlock()

	if hearing.known == nil {
		hearing.known = make(map[string]heard)
	}

	hearing.known[instance] = known
}

func (hearing *hearing) forget(instance string) {
	hearing.mutex.Lock()

	defer hearing.mutex.Unlock()

	delete(hearing.known, instance)
}

// hear succeeds once the current process has written a line that matches the readiness pattern. Every attempt reads
// only what was written since the one before.
func (docker *Docker) hear(ctx context.Context, spec Spec, observation Observation) error {
	if !observation.running() || observation.Started == nil {
		return errors.New("the container is not running")
	}

	expression, err := regexp.Compile(spec.Workload.Readiness.Pattern)

	if err != nil {
		return fmt.Errorf("%w: readiness needs a valid pattern", ErrWorkload)
	}

	known := docker.hearing.recall(spec.Instance, observation.Process, spec.Workload.Readiness.Pattern)

	if known.matched {
		return nil
	}

	since := *observation.Started

	if !known.until.IsZero() {
		since = known.until
	}

	id, _, _ := strings.Cut(observation.Process, "@")

	output, err := docker.engine.ContainerLogs(ctx, id, client.ContainerLogsOptions{
		ShowStdout: true, ShowStderr: true, Timestamps: true, Since: formatInstant(since),
	})

	if err != nil {
		return fmt.Errorf("read container log: %w", err)
	}

	defer output.Close()

	err = separateLog(output, func(line protocol.Line) error {
		if line.Dropped > 0 {
			return nil
		}

		known.until = line.At

		if expression.MatchString(strings.TrimRight(escapes.ReplaceAllString(line.Text, ""), "\r")) {
			known.matched = true

			return io.EOF
		}

		return nil
	})

	docker.hearing.keep(spec.Instance, known)

	if known.matched {
		return nil
	}

	if err != nil {
		return err
	}

	return errors.New("the application has not written the expected line yet")
}
