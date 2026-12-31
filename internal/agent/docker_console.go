package agent

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/vontask/runtime/internal/agent/files"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	// earliest is how much output that was never recorded is read from the engine, which may have kept years of it.
	earliest = "5000"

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

	if after.IsZero() {
		options.Tail = earliest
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

	return separateLog(output, tell)
}

// separateLog splits the engine's stream, in which every message has a header with its origin and length.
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

		if err != nil {
			continue
		}

		line := protocol.Line{At: at.UTC(), Stream: "stdout", Text: strings.TrimSuffix(text, "\n")}

		if header[0] == standardError {
			line.Stream = "stderr"
		}

		if err := tell(line); err != nil {
			return err
		}
	}
}
