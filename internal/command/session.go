package command

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

const (
	// eventLimit bounds one event of the console stream.
	eventLimit = 16 << 20

	reopenLimit = 5
)

// controls matches the terminal sequences that applications write to colour their output.
var controls = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])`)

func (cli *console) consoles() *cobra.Command {
	var app, env string

	parent := group("console", "Read an instance's console and send commands to it.",
		cli.consoleFollow(&app, &env), cli.consoleHistory(&app, &env), cli.consoleSend(&app, &env),
	)

	parent.PersistentFlags().StringVar(&app, "app", "", "look the instance's name up in this application")
	parent.PersistentFlags().StringVar(&env, "env", "", "look the instance's name up in this environment")

	return parent
}

func (cli *console) consoleFollow(app, env *string) *cobra.Command {
	var tail int
	var since string

	cmd := leaf("follow <instance>", "Print output as it is written, until interrupted.", 1,
		func(ctx context.Context, arguments []string) error {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			found, err := cli.instance(ctx, space, arguments[0], *app, *env)

			if err != nil {
				return err
			}

			position, failures := since, 0

			for {
				params := &client.StreamConsoleParams{Tail: &tail}

				if position != "" {
					params.LastEventID = &position
				}

				reached, err := cli.followOutput(api.StreamConsole(ctx, space, found, params))

				if ctx.Err() != nil {
					return ctx.Err()
				}

				if reached != "" {
					position, failures = reached, 0
				}

				failures++

				if !isInterruption(err) || failures > reopenLimit {
					return err
				}

				cli.note("The connection was lost. Reconnecting.")

				if err := pause(ctx, cli.streams.Interval<<(failures-1)); err != nil {
					return err
				}
			}
		})

	cmd.Annotations = map[string]string{annotationStream: "true"}

	cmd.Flags().IntVar(&tail, "tail", 200, "recent lines to begin with, at most 1000")
	cmd.Flags().StringVar(&since, "since", "", "continue from this position")

	return cmd
}

// followOutput prints one stream and returns the position reached. The error is never nil, because output has no end.
func (cli *console) followOutput(response *http.Response, err error) (string, error) {
	if err != nil {
		return "", err
	}

	if response.StatusCode != http.StatusOK {
		return "", discard(response, nil)
	}

	defer response.Body.Close()

	scanner := bufio.NewScanner(response.Body)

	scanner.Buffer(nil, eventLimit)

	var kind, data, id, reached string

	for scanner.Scan() {
		name, value, _ := strings.Cut(scanner.Text(), ":")

		value = strings.TrimPrefix(value, " ")

		switch name {
		case "event":
			kind = value
		case "data":
			data = value
		case "id":
			id = value
		case "":
			if scanner.Text() != "" {
				// A comment only keeps the connection open.
				continue
			}

			if kind == "end" {
				return reached, endedStream([]byte(data))
			}

			if kind == "output" {
				if err := cli.printOutput([]byte(data)); err != nil {
					return reached, err
				}

				reached = id
			}

			kind, data = "", ""
		}
	}

	if err := scanner.Err(); errors.Is(err, bufio.ErrTooLong) {
		return reached, fmt.Errorf("read the console: %w", err)
	}

	return reached, &failure{Code: "session_lost", Message: "The console stream was cut off.", exit: exitUnavailable}
}

func endedStream(data []byte) error {
	var reason client.SessionEnd

	if err := json.Unmarshal(data, &reason); err != nil {
		return fmt.Errorf("decode the end of the stream: %w", err)
	}

	exits := map[string]int{
		"unauthenticated": exitUnauthenticated, "forbidden": exitForbidden, "not_found": exitMissing,
		"session_ended": exitConflict, "instance_unplaced": exitConflict, "not_deployed": exitConflict,
	}

	exit, known := exits[reason.Code]

	if !known {
		exit = exitUnavailable
	}

	return &failure{Code: reason.Code, Message: reason.Message, exit: exit}
}

// isInterruption reports whether opening the console again may succeed with the same permissions.
func isInterruption(err error) bool {
	var fault *failure

	if !errors.As(err, &fault) {
		return true
	}

	return slices.Contains([]string{
		"agent_unreachable", "channel_elsewhere", "server_stopping", "session_lost", "session_unverified",
	}, fault.Code)
}

// printOutput writes the lines of one event. JSON output is one object per event.
func (cli *console) printOutput(data []byte) error {
	switch cli.flags.format {
	case formatJSON:
		_, err := fmt.Fprintln(cli.streams.Output, string(data))

		return err
	case formatYAML:
		fmt.Fprintln(cli.streams.Output, "---")

		_, err := cli.structured(data)

		return err
	}

	var output client.ConsoleOutput

	if err := json.Unmarshal(data, &output); err != nil {
		return fmt.Errorf("decode the output: %w", err)
	}

	return cli.printLines(output)
}

func (cli *console) printLines(output client.ConsoleOutput) error {
	if output.Lost {
		cli.note("Earlier output is missing. It was deleted before it could be read.")
	}

	for _, line := range output.Lines {
		text := printable(controls.ReplaceAllString(line.Text, ""))

		if line.Dropped > 0 {
			text = fmt.Sprintf("[%d lines were counted but not recorded]", line.Dropped)
		}

		if cli.flags.format == formatName {
			text = number(line.Position)
		}

		if _, err := fmt.Fprintln(cli.streams.Output, text); err != nil {
			return err
		}
	}

	return nil
}

func (cli *console) consoleHistory(app, env *string) *cobra.Command {
	var search string
	var before int64
	var limit int

	var cmd *cobra.Command

	cmd = leaf("history <instance>", "Print or search recent output.", 1,
		func(ctx context.Context, arguments []string) error {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			found, err := cli.instance(ctx, space, arguments[0], *app, *env)

			if err != nil {
				return err
			}

			output, err := fetch[client.ConsoleOutput](api.ReadConsole(ctx, space, found, &client.ReadConsoleParams{
				Search: changed(cmd, "search", &search), Before: changed(cmd, "before", &before), Limit: &limit,
			}))

			if err != nil {
				return err
			}

			if done, err := cli.structured(output.raw); done {
				return err
			}

			if lines := output.value.Lines; output.value.Earlier && len(lines) > 0 {
				cli.note("Earlier output exists; read it with --before %d.", lines[0].Position)
			}

			return cli.printLines(output.value)
		})

	cmd.Flags().StringVar(&search, "search", "", "only lines that contain this text, regardless of letter case")
	cmd.Flags().Int64Var(&before, "before", 0, "only lines before this position")
	cmd.Flags().IntVar(&limit, "limit", 200, "most lines to return, at most 1000")

	return cmd
}

func (cli *console) consoleSend(app, env *string) *cobra.Command {
	cmd := leaf("send <instance> <command>", "Send one line to an instance's console.", 2,
		func(ctx context.Context, arguments []string) error {
			line := arguments[1]

			if line == "-" {
				content, err := cli.source("-")

				if err != nil {
					return err
				}

				line = strings.TrimRight(string(content), "\r\n")
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			found, err := cli.instance(ctx, space, arguments[0], *app, *env)

			if err != nil {
				return err
			}

			return discard(api.SendConsoleCommand(ctx, space, found, client.ConsoleCommand{Command: line}))
		})

	cmd.Long = "Send one line to an instance's console. Use - to read the command from standard input, which keeps it " +
		"out of the\nshell's history. The audit log records that you sent a command, but not its text."

	cmd.Example = "  runtime console send lobby-1 \"say Restarting soon\""

	return cmd
}

// contentLength declares an upload's size, which the generated client cannot tell from a file.
func contentLength(size int64) client.RequestEditorFn {
	return func(_ context.Context, request *http.Request) error {
		request.ContentLength = size

		if size == 0 {
			request.Body = http.NoBody
		}

		return nil
	}
}

func copyWhole(target io.Writer, source io.Reader) error {
	if _, err := io.Copy(target, source); err != nil {
		return fmt.Errorf("download the file: %w", err)
	}

	return nil
}
