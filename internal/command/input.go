package command

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
	"golang.org/x/term"

	"github.com/vontask/runtime/internal/client"
)

const contentLimit = 1 << 20

// lineReader shares one buffer so that several prompts can read successive lines from a pipe.
type lineReader struct {
	source   io.Reader
	buffered *bufio.Reader
}

func (reader *lineReader) stream() *bufio.Reader {
	if reader.buffered == nil {
		reader.buffered = bufio.NewReader(reader.source)
	}

	return reader.buffered
}

func (cli *console) terminal() (int, bool) {
	file, ok := cli.streams.Input.(*os.File)

	if !ok {
		return 0, false
	}

	descriptor := int(file.Fd())

	return descriptor, term.IsTerminal(descriptor)
}

// prompt reads one line, hiding what is typed when hidden is set and the input is a terminal.
func (cli *console) prompt(ctx context.Context, label string, hidden bool) (string, error) {
	descriptor, interactive := cli.terminal()

	if interactive {
		fmt.Fprint(cli.streams.Errors, label+": ")
	}

	var state *term.State

	if interactive && hidden {
		saved, err := term.GetState(descriptor)

		if err != nil {
			return "", fmt.Errorf("read the terminal state: %w", err)
		}

		state = saved
	}

	type answer struct {
		text string
		err  error
	}

	answers := make(chan answer, 1)

	// A terminal read cannot be cancelled, so an interrupt abandons it and the process exits.
	go func() {
		if state != nil {
			content, err := term.ReadPassword(descriptor)

			answers <- answer{string(content), err}

			return
		}

		text, err := cli.reader.stream().ReadString('\n')

		if err == io.EOF {
			err = nil
		}

		answers <- answer{text, err}
	}()

	select {
	case <-ctx.Done():
		if state != nil {
			_ = term.Restore(descriptor, state)
		}

		return "", ctx.Err()
	case reply := <-answers:
		if state != nil {
			fmt.Fprintln(cli.streams.Errors)
		}

		if reply.err != nil {
			return "", usage("Could not read the " + label + ".")
		}

		return strings.TrimRight(reply.text, "\r\n"), nil
	}
}

func (cli *console) secret(ctx context.Context, label string) (string, error) {
	value, err := cli.prompt(ctx, label, true)

	if err != nil {
		return "", err
	}

	if value == "" {
		return "", usage(label + " is required on standard input.")
	}

	cli.sensitive = append(cli.sensitive, value)

	return value, nil
}

// payload reads a secret value from a file exactly, or from standard input without its final line break.
func (cli *console) payload(ctx context.Context, path string) (string, error) {
	var content []byte
	var err error

	_, interactive := cli.terminal()

	switch {
	case path != "" && path != "-":
		content, err = os.ReadFile(path)
	case interactive:
		return cli.secret(ctx, "Secret value")
	default:
		content, err = io.ReadAll(io.LimitReader(cli.reader.stream(), contentLimit))

		text := strings.TrimSuffix(string(content), "\n")

		content = []byte(strings.TrimSuffix(text, "\r"))
	}

	if err != nil {
		return "", usage("Could not read the secret value: " + err.Error())
	}

	if len(content) == 0 || !utf8.Valid(content) {
		return "", usage("The secret value must be non-empty UTF-8 text.")
	}

	cli.sensitive = append(cli.sensitive, string(content))

	return string(content), nil
}

func (cli *console) source(path string) ([]byte, error) {
	var reader io.Reader

	switch path {
	case "":
		return nil, usage("Name the input with -f, using - for standard input.")
	case "-":
		reader = cli.reader.stream()
	default:
		file, err := os.Open(path)

		if err != nil {
			return nil, usage(err.Error())
		}

		defer file.Close()

		reader = file
	}

	content, err := io.ReadAll(io.LimitReader(reader, contentLimit+1))

	if err != nil {
		return nil, usage("Could not read the input: " + err.Error())
	}

	if len(content) > contentLimit {
		return nil, usage("The input is larger than 1 MiB.")
	}

	return content, nil
}

func fileInput(content []byte, executable, template bool) *client.FileInput {
	input := &client.FileInput{Executable: &executable, Template: &template}

	if utf8.Valid(content) {
		text := string(content)

		input.Text = &text
	} else {
		encoded := base64.StdEncoding.EncodeToString(content)

		input.Base64 = &encoded
	}

	return input
}

// document converts a JSON or YAML object to JSON.
func document(content []byte) (json.RawMessage, error) {
	var value map[string]any

	if err := yaml.Unmarshal(content, &value); err != nil || value == nil {
		return nil, usage("The input must be a JSON or YAML object.")
	}

	encoded, err := json.Marshal(value)

	if err != nil {
		return nil, usage("The input cannot be represented as JSON.")
	}

	return encoded, nil
}
