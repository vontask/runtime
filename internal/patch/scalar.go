package patch

import (
	"bytes"
	"strconv"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

// Scalar is a value of a document that holds no other values.
type Scalar struct {
	// Path names mapping keys, and positions in lists as decimal numbers.
	Path []string

	Text string

	// Quoted is true when the source marks the value as text.
	Quoted bool

	// Plain is true for numbers, booleans, and null.
	Plain bool

	// Start and End bound the source of the value without its quotes, so that other text can take its place. Both are
	// -1 when the source has no such range, for example because the value spans lines in a way that depends on layout.
	Start, End int
}

// span bounds the source of a JSON token, with any separators before it.
type span struct {
	start, end int
}

// ListScalars returns the values of a document in source order of their containers. YAML aliases are left out, because
// the anchor already gives their value.
func ListScalars(format Format, content []byte) ([]Scalar, error) {
	parsed, err := parseDocument(format, content)

	if err != nil {
		return nil, err
	}

	lister := scalarLister{source: TrimMark(content), mark: len(content) - len(TrimMark(content))}

	if format == FormatYAML {
		lister.lines = splitLines(lister.source)
	}

	lister.visit(parsed.tree(), nil)

	return lister.found, nil
}

type scalarLister struct {
	source []byte

	// mark is the length of the byte order mark before the source.
	mark int

	// lines holds where each line begins, as the YAML library counts them.
	lines []int

	found []Scalar
}

func (lister *scalarLister) visit(value *node, path []string) {
	switch value.kind {
	case kindMapping:
		for _, field := range value.present() {
			lister.visit(field.value, extendPath(path, field.name))
		}

		return
	case kindList:
		for index, item := range value.items {
			lister.visit(item, extendPath(path, strconv.Itoa(index)))
		}

		return
	}

	if strings.HasPrefix(value.mark, "*") {
		return
	}

	start, end := lister.locate(value)
	scalar := Scalar{Path: path, Text: value.text, Plain: value.kind != kindString, Start: -1, End: -1}

	if start >= 0 && end >= start {
		scalar.Start, scalar.End = lister.mark+start, lister.mark+end
		scalar.Quoted = start > 0 && (lister.source[start-1] == '"' || lister.source[start-1] == '\'')
	}

	lister.found = append(lister.found, scalar)
}

// locate returns a negative start when the value has no range of its own.
func (lister *scalarLister) locate(value *node) (int, int) {
	switch position := value.source.(type) {
	case span:
		return lister.locateToken(position)
	case *layout:
		return lister.locateInline(position)
	case *propertyLine:
		return position.value, position.tail
	case *yaml.Node:
		return lister.locateNode(position)
	default:
		return -1, -1
	}
}

func (lister *scalarLister) locateToken(position span) (int, int) {
	start := position.start

	for start < position.end && strings.IndexByte(" \t\r\n:,", lister.source[start]) >= 0 {
		start++
	}

	if start < position.end && lister.source[start] == '"' {
		return start + 1, position.end - 1
	}

	return start, position.end
}

func (lister *scalarLister) locateInline(position *layout) (int, int) {
	start, end := position.start, position.end
	text := lister.source[start:end]

	if len(text) == 0 || (text[0] != '"' && text[0] != '\'') {
		return start, end
	}

	if quotes := bytes.Repeat(text[:1], 3); len(text) >= 6 && bytes.HasPrefix(text, quotes) {
		// The first line break after the quotes is not part of the text.
		return skipBreak(lister.source, start+3), end - 3
	}

	return start + 1, end - 1
}

func (lister *scalarLister) locateNode(source *yaml.Node) (int, int) {
	start := lister.find(source.Line, source.Column)

	// A tag and an anchor may stand before the value.
	for start >= 0 && start < len(lister.source) && (lister.source[start] == '!' || lister.source[start] == '&') {
		length := bytes.IndexAny(lister.source[start:], " \t\r\n")

		if length < 0 {
			return -1, -1
		}

		start = skipBlank(lister.source, start+length)
	}

	if start < 0 || start >= len(lister.source) {
		return -1, -1
	}

	switch {
	case source.Style&yaml.DoubleQuotedStyle != 0:
		return lister.closeQuote(start, '"')
	case source.Style&yaml.SingleQuotedStyle != 0:
		return lister.closeQuote(start, '\'')
	case source.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0:
		return lister.closeBlock(start, source)
	case source.Value != "" && bytes.HasPrefix(lister.source[start:], []byte(source.Value)):
		return start, start + len(source.Value)
	default:
		return -1, -1
	}
}

// find turns a line and a column, which counts characters, into an offset.
func (lister *scalarLister) find(line int, column int) int {
	if line < 1 || line > len(lister.lines) {
		return -1
	}

	offset := lister.lines[line-1]

	for range column - 1 {
		if offset >= len(lister.source) {
			return -1
		}

		_, size := utf8.DecodeRune(lister.source[offset:])
		offset += size
	}

	return offset
}

func (lister *scalarLister) closeQuote(start int, quote byte) (int, int) {
	if lister.source[start] != quote {
		return -1, -1
	}

	for offset := start + 1; offset < len(lister.source); offset++ {
		letter := lister.source[offset]
		doubled := offset+1 < len(lister.source) && lister.source[offset+1] == quote

		switch {
		case letter == '\\' && quote == '"', letter == quote && quote == '\'' && doubled:
			offset++
		case letter == quote:
			return start + 1, offset
		}
	}

	return -1, -1
}

// closeBlock bounds a block from its first character to its last. The indentation between them belongs to the source,
// so the same text can be put back.
func (lister *scalarLister) closeBlock(start int, source *yaml.Node) (int, int) {
	if letter := lister.source[start]; letter != '|' && letter != '>' {
		return -1, -1
	}

	first, last, indent := -1, -1, 0

	var lines []string

	for offset := lister.passLine(start); offset < len(lister.source); offset = lister.passLine(offset) {
		line := bytes.TrimRight(lister.source[offset:lister.passLine(offset)], "\r\n")
		depth := len(line) - len(bytes.TrimLeft(line, " "))

		if depth == len(line) {
			lines = append(lines, "")

			continue
		}

		if first < 0 {
			first, indent = offset+depth, depth
		}

		// Without any indentation, the end of the block cannot be told from the next key.
		if depth < indent || indent == 0 {
			break
		}

		last = offset + len(line)
		lines = append(lines, string(line[indent:]))
	}

	written := strings.Trim(strings.Join(lines, "\n"), "\n")

	if first < 0 || last < 0 {
		return -1, -1
	}

	if source.Style&yaml.LiteralStyle != 0 && written != strings.Trim(source.Value, "\n") {
		return -1, -1
	}

	return first, last
}

func (lister *scalarLister) passLine(offset int) int {
	length := bytes.IndexByte(lister.source[offset:], '\n')

	if length < 0 {
		return len(lister.source)
	}

	return offset + length + 1
}

// splitLines knows the line breaks of YAML 1.1, which include some that editors do not show.
func splitLines(source []byte) []int {
	lines := []int{0}

	for offset := 0; offset < len(source); {
		letter, size := utf8.DecodeRune(source[offset:])

		offset += size

		if letter == '\r' && offset < len(source) && source[offset] == '\n' {
			offset++
		}

		if letter == '\n' || letter == '\r' || letter == 0x85 || letter == 0x2028 || letter == 0x2029 {
			lines = append(lines, offset)
		}
	}

	return lines
}
