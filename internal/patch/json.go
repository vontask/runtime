package patch

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"io"
	"strings"
)

type jsonDocument struct {
	source []byte

	root *node
}

func parseJSON(source []byte) (document, error) {
	root, err := decodeJSON(source)

	if err != nil {
		return nil, err
	}

	return &jsonDocument{source: source, root: root}, nil
}

func (document *jsonDocument) tree() *node {
	return document.root
}

func (document *jsonDocument) rewrite(target *node) ([]byte, error) {
	indent, multiline := detectIndent(document.source)
	body := bytes.TrimRight(document.source, " \t\r\n")
	writer := jsonWriter{indent: indent, multiline: multiline}

	writer.write(target, 0)

	content := writer.output.Bytes()

	if bytes.Contains(document.source, []byte("\r\n")) {
		content = bytes.ReplaceAll(content, []byte("\n"), []byte("\r\n"))
	}

	return append(content, document.source[len(body):]...), nil
}

// detectIndent finds the first indented line. A JSON string cannot contain a raw line break, so every one is layout.
func detectIndent(source []byte) (string, bool) {
	body := bytes.TrimSpace(source)

	if !bytes.ContainsRune(body, '\n') {
		return "", false
	}

	for line := range bytes.Lines(body) {
		trimmed := bytes.TrimLeft(line, " \t")

		if len(trimmed) < len(line) && len(bytes.TrimSpace(trimmed)) > 0 {
			return string(line[:len(line)-len(trimmed)]), true
		}
	}

	return "", true
}

func decodeJSON(source []byte) (*node, error) {
	decoder := jsontext.NewDecoder(bytes.NewReader(source))
	root, err := readJSON(decoder, 1)

	if err == nil {
		_, err = decoder.ReadToken()

		if errors.Is(err, io.EOF) {
			return root, nil
		}
	}

	var failure *Error

	if errors.As(err, &failure) {
		return nil, failure
	}

	if errors.Is(err, jsontext.ErrDuplicateName) {
		return nil, lineError(source, int(decoder.InputOffset()), "a key is defined twice")
	}

	return nil, malformedError(source, int(decoder.InputOffset()), "the text is not a single valid JSON value")
}

func readJSON(decoder *jsontext.Decoder, depth int) (*node, error) {
	if depth > MaxDepth {
		return nil, newError(CodeSize, nil, "the document nests more than 100 levels")
	}

	start := int(decoder.InputOffset())
	token, err := decoder.ReadToken()

	if err != nil {
		return nil, err
	}

	if value := readToken(token); value != nil {
		value.source = span{start: start, end: int(decoder.InputOffset())}

		return value, nil
	}

	if token.Kind() == '[' {
		list := &node{kind: kindList}

		for decoder.PeekKind() != ']' {
			item, err := readJSON(decoder, depth+1)

			if err != nil {
				return nil, err
			}

			list.items = append(list.items, item)
		}

		_, err = decoder.ReadToken()

		return list, err
	}

	mapping := newMapping()

	for decoder.PeekKind() != '}' {
		token, err := decoder.ReadToken()

		if err != nil {
			return nil, err
		}

		name := token.String()
		value, err := readJSON(decoder, depth+1)

		if err != nil {
			return nil, err
		}

		mapping.assign(name, value)
	}

	_, err = decoder.ReadToken()

	return mapping, err
}

// readToken returns nil for a token that opens a container.
func readToken(token jsontext.Token) *node {
	switch token.Kind() {
	case 'n':
		return &node{kind: kindNull}
	case 't', 'f':
		return &node{kind: kindBool, text: token.String()}
	case '0':
		return newNumber(token.String())
	case '"':
		return newString(token.String())
	default:
		return nil
	}
}

type jsonWriter struct {
	output bytes.Buffer

	indent string

	multiline bool
}

func (writer *jsonWriter) write(value *node, depth int) {
	switch value.kind {
	case kindNull:
		writer.output.WriteString("null")
	case kindBool:
		writer.output.WriteString(value.text)
	case kindNumber:
		writer.output.WriteString(value.literal)
	case kindString:
		writer.output.Write(quoteText(value.text))
	case kindList:
		writer.output.WriteByte('[')

		for index, item := range value.items {
			writer.separate(index, depth+1)
			writer.write(item, depth+1)
		}

		writer.close(len(value.items), depth, ']')
	case kindMapping:
		writer.output.WriteByte('{')

		for index, field := range value.present() {
			writer.separate(index, depth+1)
			writer.output.Write(quoteText(field.name))
			writer.output.WriteByte(':')

			if writer.multiline {
				writer.output.WriteByte(' ')
			}

			writer.write(field.value, depth+1)
		}

		writer.close(len(value.index), depth, '}')
	}
}

func (writer *jsonWriter) separate(index int, depth int) {
	if index > 0 {
		writer.output.WriteByte(',')
	}

	writer.wrap(depth)
}

func (writer *jsonWriter) close(count int, depth int, closer byte) {
	if count > 0 {
		writer.wrap(depth)
	}

	writer.output.WriteByte(closer)
}

func (writer *jsonWriter) wrap(depth int) {
	if writer.multiline {
		writer.output.WriteByte('\n')
		writer.output.WriteString(strings.Repeat(writer.indent, depth))
	}
}

// quoteText assumes valid UTF-8, which every parser guarantees.
func quoteText(text string) []byte {
	quoted, _ := jsontext.AppendQuote(nil, text)

	return quoted
}

// encodeValue returns compact JSON, or an error when the value has a type JSON cannot express.
func encodeValue(value *node, path []string) (jsontext.Value, error) {
	if value.binds() {
		return nil, bindingError(path)
	}

	if value.marked() {
		return nil, newError(CodeDocument, path, "an override cannot express this type of value")
	}

	var writer jsonWriter

	writer.write(value, 0)

	return writer.output.Bytes(), nil
}

func (value *node) marked() bool {
	if value.mark != "" {
		return true
	}

	for _, item := range value.items {
		if item.marked() {
			return true
		}
	}

	for _, field := range value.present() {
		if field.value.marked() {
			return true
		}
	}

	return false
}
