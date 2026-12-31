package command

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"go.yaml.in/yaml/v3"
	"golang.org/x/term"
)

const (
	formatTable = "table"
	formatJSON  = "json"
	formatYAML  = "yaml"
	formatName  = "name"
)

var formats = []string{formatTable, formatJSON, formatYAML, formatName}

// view describes how one resource appears in the table and name formats.
type view[T any] struct {
	titles []string
	row    func(T) []string
	name   func(T) string
}

// structured writes a JSON document in the json or yaml format and reports whether either was selected.
func (cli *console) structured(content []byte) (bool, error) {
	switch cli.flags.format {
	case formatJSON:
		var buffer bytes.Buffer

		if err := json.Indent(&buffer, content, "", "  "); err != nil {
			return true, fmt.Errorf("format the response: %w", err)
		}

		_, err := fmt.Fprintln(cli.streams.Output, strings.TrimRight(buffer.String(), "\n"))

		return true, err
	case formatYAML:
		var node yaml.Node

		if err := yaml.Unmarshal(content, &node); err != nil {
			return true, fmt.Errorf("format the response: %w", err)
		}

		restyle(&node)

		encoder := yaml.NewEncoder(cli.streams.Output)

		encoder.SetIndent(2)

		if err := encoder.Encode(&node); err != nil {
			return true, fmt.Errorf("write the response: %w", err)
		}

		return true, encoder.Close()
	default:
		return false, nil
	}
}

// restyle drops the flow and quoting styles carried over from JSON. The encoder requotes where the type requires it.
func restyle(node *yaml.Node) {
	node.Style = 0

	for _, child := range node.Content {
		restyle(child)
	}
}

func (cli *console) table(output io.Writer, titles []string, rows [][]string) error {
	var buffer bytes.Buffer

	writer := tabwriter.NewWriter(&buffer, 0, 4, 2, ' ', 0)

	fmt.Fprintln(writer, strings.Join(titles, "\t"))

	for _, row := range rows {
		cells := make([]string, len(row))

		for index, cell := range row {
			cells[index] = printable(cell)
		}

		fmt.Fprintln(writer, strings.Join(cells, "\t"))
	}

	if err := writer.Flush(); err != nil {
		return err
	}

	text := buffer.String()

	if cli.coloured(output) {
		header, rest, _ := strings.Cut(text, "\n")

		text = "\x1b[1m" + header + "\x1b[0m\n" + rest
	}

	_, err := io.WriteString(output, text)

	return err
}

func (cli *console) coloured(output io.Writer) bool {
	file, ok := output.(*os.File)

	if !ok || cli.streams.Environment("NO_COLOR") != "" || cli.streams.Environment("TERM") == "dumb" {
		return false
	}

	return term.IsTerminal(int(file.Fd()))
}

func show[T any](cli *console, shape view[T], item record[T]) error {
	if done, err := cli.structured(item.raw); done {
		return err
	}

	if cli.flags.format == formatName {
		_, err := fmt.Fprintln(cli.streams.Output, printable(shape.name(item.value)))

		return err
	}

	values := shape.row(item.value)

	rows := make([][]string, len(values))

	for index, value := range values {
		rows[index] = []string{shape.titles[index], value}
	}

	return cli.table(cli.streams.Output, []string{"FIELD", "VALUE"}, rows)
}

func present[T any](cli *console, shape view[T], result listing[T]) error {
	envelope := struct {
		Items  []json.RawMessage `json:"items"`
		Cursor string            `json:"nextCursor,omitempty"`
	}{Items: make([]json.RawMessage, len(result.items)), Cursor: result.cursor}

	for index, item := range result.items {
		envelope.Items[index] = item.raw
	}

	content, err := encode(envelope)

	if err != nil {
		return err
	}

	if done, err := cli.structured(content); done {
		return err
	}

	if cli.flags.format == formatName {
		for _, item := range result.items {
			fmt.Fprintln(cli.streams.Output, printable(shape.name(item.value)))
		}

		return nil
	}

	rows := make([][]string, len(result.items))

	for index, item := range result.items {
		rows[index] = shape.row(item.value)
	}

	if result.cursor != "" {
		cli.note("More results exist; raise --limit to see them.")
	}

	return cli.table(cli.streams.Output, shape.titles, rows)
}

func encode(input any) (json.RawMessage, error) {
	content, err := json.Marshal(input)

	if err != nil {
		return nil, fmt.Errorf("encode the result: %w", err)
	}

	return content, nil
}

func (cli *console) note(format string, values ...any) {
	fmt.Fprintln(cli.streams.Errors, cli.redact(printable(fmt.Sprintf(format, values...))))
}

// printable stops server-supplied text from driving the terminal or breaking table rows.
func printable(text string) string {
	return strings.Map(func(symbol rune) rune {
		if unicode.IsControl(symbol) {
			return ' '
		}

		return symbol
	}, text)
}

func optional[T any](pointer *T) string {
	if pointer == nil {
		return ""
	}

	return fmt.Sprint(*pointer)
}

func moment(value time.Time) string {
	return value.UTC().Format(time.RFC3339)
}

func elapsed(value *time.Time) string {
	if value == nil {
		return ""
	}

	return moment(*value)
}

func number[T int | int64](value T) string {
	return strconv.FormatInt(int64(value), 10)
}
