package patch

import (
	"bytes"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// form is how a value is written, which decides where related lines may go.
type form uint8

const (
	// formInline covers scalars, inline arrays, and inline tables.
	formInline form = iota

	// formHeader is a table with its own [header] line, an array table element, or the root.
	formHeader

	// formImplicit is a table that exists only because a header names something beneath it.
	formImplicit

	// formDotted is a table defined by dotted keys in another table's section.
	formDotted

	// formTables is a list written as [[header]] sections.
	formTables
)

type layout struct {
	form form

	// path is the absolute key path of a table or array table.
	path []string

	// prefix is a dotted table's key relative to the section that holds it.
	prefix []string

	// first and last bound the lines of a key and value statement.
	first, last int

	// head and tail bound a section from its header line to the end of its last statement. A dotted table has only tail.
	head, tail int

	// start and end bound an inline value.
	start, end int

	// entry is where an inline table's key or an array's item begins, and comma follows the item's comma or is zero.
	entry, comma int

	// mixed is set on inline tables with dotted keys, which are rewritten as a whole.
	mixed bool
}

type tomlDocument struct {
	source []byte

	root *node

	// header is where the first header line begins, or -1.
	header int
}

type tomlReader struct {
	source []byte

	offset int

	document *tomlDocument
}

func parseTOML(source []byte) (document, error) {
	root := newMapping()

	root.source = &layout{form: formHeader}

	parsed := &tomlDocument{source: source, root: root, header: -1}
	reader := tomlReader{source: source, document: parsed}

	if err := reader.scan(); err != nil {
		return nil, err
	}

	return parsed, nil
}

func (value *node) layout() *layout {
	return value.source.(*layout)
}

func (reader *tomlReader) fail(reason string) error {
	return malformedError(reader.source, reader.offset, reason)
}

func (reader *tomlReader) peek() byte {
	if reader.offset < len(reader.source) {
		return reader.source[reader.offset]
	}

	return 0
}

func (reader *tomlReader) skip() {
	for reader.peek() == ' ' || reader.peek() == '\t' {
		reader.offset++
	}
}

// finish passes trailing white space, a comment, and the line break.
func (reader *tomlReader) finish() bool {
	reader.skip()

	if reader.peek() == '#' {
		for reader.offset < len(reader.source) && reader.peek() != '\n' {
			reader.offset++
		}
	}

	if reader.offset == len(reader.source) {
		return true
	}

	if reader.peek() == '\r' {
		reader.offset++
	}

	if reader.peek() != '\n' {
		return false
	}

	reader.offset++

	return true
}

func (reader *tomlReader) scan() error {
	table := reader.document.root
	checked := 0

	for reader.offset < len(reader.source) {
		start := reader.offset

		if reader.finish() {
			continue
		}

		reader.offset = start

		reader.skip()

		var err error

		if reader.peek() == '[' {
			if reader.document.header < 0 {
				reader.document.header = start
			}

			table, err = reader.header(start)
		} else {
			err = reader.statement(table, start)
		}

		if err == nil {
			err = reader.verify(checked)
		}

		if err != nil {
			return err
		}

		checked = reader.offset
	}

	return reader.verify(checked)
}

// verify asks the library whether the text since start is valid. The reader itself detects conflicts between
// statements but only locates values. Checking statements separately avoids the library's search for duplicate keys,
// whose cost grows with the square of the document.
func (reader *tomlReader) verify(start int) error {
	var values map[string]any

	err := toml.Unmarshal(reader.source[start:reader.offset], &values)

	if err == nil {
		return nil
	}

	var decoding *toml.DecodeError

	line := 1

	if errors.As(err, &decoding) {
		line, _ = decoding.Position()
	}

	line += bytes.Count(reader.source[:start], []byte("\n"))

	return &Error{Code: CodeDocument, Line: line, Reason: "the text is not valid TOML", Malformed: true}
}

func (reader *tomlReader) header(start int) (*node, error) {
	reader.offset++

	list := reader.peek() == '['

	if list {
		reader.offset++
	}

	names, err := reader.names()

	if err != nil {
		return nil, err
	}

	closer := "]"

	if list {
		closer = "]]"
	}

	if !bytes.HasPrefix(reader.source[reader.offset:], []byte(closer)) {
		return nil, reader.fail("a table header is not closed")
	}

	reader.offset += len(closer)

	if !reader.finish() {
		return nil, reader.fail("a table header has text after it")
	}

	holder := reader.document.root

	for index, name := range names[:len(names)-1] {
		child := holder.lookup(name)

		if child == nil {
			child = newMapping()
			child.source = &layout{form: formImplicit, path: names[:index+1]}

			holder.assign(name, child)
		}

		if child.layout().form == formTables {
			child = child.items[len(child.items)-1]
		}

		if child.kind != kindMapping || child.layout().form == formInline {
			return nil, reader.fail("a table header names a value that is not a table")
		}

		holder = child
	}

	name := names[len(names)-1]
	section := &layout{form: formHeader, path: names, head: start, tail: reader.offset}
	existing := holder.lookup(name)

	if list {
		if existing == nil {
			existing = &node{kind: kindList, source: &layout{form: formTables, path: names}}

			holder.assign(name, existing)
		}

		if existing.layout().form != formTables {
			return nil, reader.fail("an array table is already defined")
		}

		item := newMapping()

		item.source = section
		existing.items = append(existing.items, item)

		return item, nil
	}

	if existing == nil {
		existing = newMapping()

		holder.assign(name, existing)
	} else if existing.layout().form != formImplicit {
		return nil, reader.fail("a table is defined twice")
	}

	existing.source = section

	return existing, nil
}

func (reader *tomlReader) statement(table *node, start int) error {
	names, err := reader.names()

	if err != nil {
		return err
	}

	if reader.peek() != '=' {
		return reader.fail("a key has no value")
	}

	reader.offset++

	reader.skip()

	value, err := reader.value(2)

	if err != nil {
		return err
	}

	if !reader.finish() {
		return reader.fail("a value has text after it")
	}

	position := value.layout()

	position.first = start
	position.last = reader.offset
	table.layout().tail = reader.offset

	holder := table

	for index, name := range names[:len(names)-1] {
		child := holder.lookup(name)

		if child == nil {
			child = newMapping()
			child.source = &layout{form: formDotted, prefix: names[:index+1]}

			holder.assign(name, child)
		}

		if child.layout().form != formDotted {
			return reader.fail("a dotted key extends a value that is not a dotted table")
		}

		child.layout().tail = reader.offset
		holder = child
	}

	name := names[len(names)-1]

	if holder.lookup(name) != nil {
		return reader.fail("a key is defined twice")
	}

	holder.assign(name, value)

	return nil
}

func (reader *tomlReader) names() ([]string, error) {
	var names []string

	for {
		reader.skip()

		start := reader.offset

		switch reader.peek() {
		case '"', '\'':
			name, err := reader.text()

			if err != nil {
				return nil, err
			}

			names = append(names, name)
		default:
			for reader.offset < len(reader.source) && isBare(string(reader.source[reader.offset:reader.offset+1])) {
				reader.offset++
			}

			if reader.offset == start {
				return nil, reader.fail("a key is missing or invalid")
			}

			names = append(names, string(reader.source[start:reader.offset]))
		}

		if len(names) >= MaxDepth {
			return nil, newError(CodeSize, nil, "the document nests more than 100 levels")
		}

		reader.skip()

		if reader.peek() != '.' {
			return names, nil
		}

		reader.offset++
	}
}

func (reader *tomlReader) value(depth int) (*node, error) {
	if depth > MaxDepth {
		return nil, newError(CodeSize, nil, "the document nests more than 100 levels")
	}

	start := reader.offset

	var value *node
	var err error

	switch reader.peek() {
	case '"', '\'':
		var text string

		text, err = reader.text()
		value = newString(text)
	case '[':
		value, err = reader.list(depth)
	case '{':
		value, err = reader.table(depth)
	default:
		value, err = reader.scalar()
	}

	if err != nil {
		return nil, err
	}

	position, ok := value.source.(*layout)

	if !ok {
		position = &layout{}
		value.source = position
	}

	position.start = start
	position.end = reader.offset

	return value, nil
}

var tomlDate = regexp.MustCompile(`^(\d{4}-\d\d-\d\d|\d\d:\d\d)`)

func (reader *tomlReader) scalar() (*node, error) {
	start := reader.offset

	for reader.offset < len(reader.source) && !strings.ContainsRune(",]}#\r\n", rune(reader.peek())) {
		reader.offset++
	}

	text := strings.TrimRight(string(reader.source[start:reader.offset]), " \t")

	reader.offset = start + len(text)

	switch unsigned := strings.TrimLeft(text, "+-"); {
	case text == "true", text == "false":
		return &node{kind: kindBool, text: text}, nil
	case tomlDate.MatchString(text):
		return &node{kind: kindString, text: text, mark: "date"}, nil
	case unsigned == "inf", unsigned == "nan":
		return &node{kind: kindNumber, text: strings.TrimPrefix(text, "+"), mark: "special"}, nil
	case unsigned != "" && unsigned[0] >= '0' && unsigned[0] <= '9':
		integer := !strings.ContainsAny(text, ".eE") || strings.HasPrefix(unsigned, "0x")
		literal := decimalLiteral(text, integer)

		if _, err := strconv.ParseFloat(literal, 64); err == nil {
			return newNumber(literal), nil
		}
	}

	return nil, reader.fail("a value is missing or invalid")
}

// gap passes white space, comments, and line breaks inside an inline container.
func (reader *tomlReader) gap() {
	for {
		start := reader.offset

		if !reader.finish() || reader.offset == start {
			return
		}
	}
}

func (reader *tomlReader) list(depth int) (*node, error) {
	list := &node{kind: kindList, source: &layout{}}

	reader.offset++

	for {
		reader.gap()

		if reader.peek() == ']' {
			reader.offset++

			return list, nil
		}

		item, err := reader.value(depth + 1)

		if err != nil {
			return nil, err
		}

		item.layout().entry = item.layout().start
		list.items = append(list.items, item)

		reader.gap()

		if reader.peek() == ',' {
			reader.offset++

			item.layout().comma = reader.offset
		} else if reader.peek() != ']' {
			return nil, reader.fail("a list is not closed")
		}
	}
}

func (reader *tomlReader) table(depth int) (*node, error) {
	table := newMapping()

	table.source = &layout{}

	reader.offset++

	for {
		reader.gap()

		if reader.peek() == '}' {
			reader.offset++

			return table, nil
		}

		if err := reader.entry(table, depth); err != nil {
			return nil, err
		}

		reader.gap()

		if reader.peek() == ',' {
			reader.offset++
		} else if reader.peek() != '}' {
			return nil, reader.fail("an inline table is not closed")
		}
	}
}

func (reader *tomlReader) entry(table *node, depth int) error {
	start := reader.offset
	names, err := reader.names()

	if err != nil {
		return err
	}

	if reader.peek() != '=' {
		return reader.fail("a key has no value")
	}

	reader.offset++

	reader.gap()

	value, err := reader.value(depth + len(names))

	if err != nil {
		return err
	}

	value.layout().entry = start

	holder := table

	for _, name := range names[:len(names)-1] {
		child := holder.lookup(name)

		if child == nil {
			child = newMapping()
			child.source = &layout{mixed: true}

			holder.assign(name, child)
		}

		if child.kind != kindMapping || !child.layout().mixed {
			return reader.fail("a dotted key extends a value that is not a dotted table")
		}

		holder = child
		table.layout().mixed = true
	}

	name := names[len(names)-1]

	if holder.lookup(name) != nil {
		return reader.fail("a key is defined twice")
	}

	holder.assign(name, value)

	return nil
}

// text reads any of the four string forms. An unclosed or malformed string is an error here rather than a guess.
func (reader *tomlReader) text() (string, error) {
	quote := string(reader.source[reader.offset : reader.offset+1])
	literal := quote == "'"
	rest := string(reader.source[reader.offset:min(reader.offset+3, len(reader.source))])
	multiline := rest == strings.Repeat(quote, 3)

	if multiline {
		reader.offset += 3

		if reader.peek() == '\r' {
			reader.offset++
		}

		if reader.peek() == '\n' {
			reader.offset++
		}
	} else {
		reader.offset++
	}

	var builder strings.Builder

	for reader.offset < len(reader.source) {
		letter := reader.peek()

		switch {
		case letter == quote[0]:
			count := 1

			for reader.offset+count < len(reader.source) && reader.source[reader.offset+count] == letter && count < 5 {
				count++
			}

			if !multiline {
				reader.offset++

				return builder.String(), nil
			}

			reader.offset += count

			if count >= 3 {
				builder.WriteString(strings.Repeat(quote, count-3))

				return builder.String(), nil
			}

			builder.WriteString(strings.Repeat(quote, count))
		case letter == '\n' && !multiline:
			return "", reader.fail("a string is not closed")
		case letter == '\\' && !literal:
			if err := reader.escape(&builder); err != nil {
				return "", err
			}
		default:
			builder.WriteByte(letter)

			reader.offset++
		}
	}

	return "", reader.fail("a string is not closed")
}

func (reader *tomlReader) escape(builder *strings.Builder) error {
	reader.offset++

	letter := reader.peek()

	if letter == ' ' || letter == '\t' || letter == '\r' || letter == '\n' {
		for reader.offset < len(reader.source) && strings.ContainsRune(" \t\r\n", rune(reader.peek())) {
			reader.offset++
		}

		return nil
	}

	reader.offset++

	digits := 0

	switch letter {
	case 'b':
		builder.WriteByte('\b')
	case 't':
		builder.WriteByte('\t')
	case 'n':
		builder.WriteByte('\n')
	case 'f':
		builder.WriteByte('\f')
	case 'r':
		builder.WriteByte('\r')
	case 'e':
		builder.WriteByte(0x1b)
	case '"', '\\':
		builder.WriteByte(letter)
	case 'x':
		digits = 2
	case 'u':
		digits = 4
	case 'U':
		digits = 8
	default:
		return reader.fail("a string has an unknown escape")
	}

	if digits == 0 {
		return nil
	}

	if reader.offset+digits > len(reader.source) {
		return reader.fail("a string is not closed")
	}

	point, err := strconv.ParseUint(string(reader.source[reader.offset:reader.offset+digits]), 16, 31)

	if err != nil {
		return reader.fail("a string has an invalid escape")
	}

	builder.WriteRune(rune(point))

	reader.offset += digits

	return nil
}
