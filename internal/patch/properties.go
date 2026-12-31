package patch

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

type propertyDocument struct {
	source []byte

	root *node

	// last is the most recent entry, whose separator style new entries copy.
	last *propertyLine
}

// propertyLine locates one logical line, including any continuation lines and the final line break.
type propertyLine struct {
	start, end int

	// name ends the key, and value and tail bound the raw value.
	name, value, tail int
}

func parseProperties(source []byte) (document, error) {
	parsed := &propertyDocument{source: source, root: newMapping()}

	for offset := 0; offset < len(source); {
		start := offset

		offset = skipBlank(source, offset)

		if offset == len(source) {
			break
		}

		if isBreak(source[offset]) {
			offset = skipBreak(source, offset)

			continue
		}

		comment := source[offset] == '#' || source[offset] == '!'
		tail := findTail(source, offset, comment)
		line := &propertyLine{start: start, tail: tail, end: skipBreak(source, tail)}
		first := offset

		if line.end == line.tail {
			line.end = len(source)
		}

		offset = line.end

		if comment {
			continue
		}

		line.split(source, first)

		name, err := unescapeProperty(source, first, line.name)

		if err != nil {
			return nil, err
		}

		value, err := unescapeProperty(source, line.value, tail)

		if err != nil {
			return nil, err
		}

		if parsed.root.lookup(name) != nil {
			return nil, lineError(source, first, "a key is defined twice")
		}

		entry := newString(value)

		entry.source = line
		parsed.last = line
		parsed.root.assign(name, entry)
	}

	return parsed, nil
}

func isBlank(letter byte) bool {
	return letter == ' ' || letter == '\t' || letter == '\f'
}

func isBreak(letter byte) bool {
	return letter == '\n' || letter == '\r'
}

func skipBlank(source []byte, offset int) int {
	for offset < len(source) && isBlank(source[offset]) {
		offset++
	}

	return offset
}

// skipBreak passes one line break, counting a carriage return and line feed as one.
func skipBreak(source []byte, offset int) int {
	if offset >= len(source) || !isBreak(source[offset]) {
		return offset
	}

	if source[offset] == '\r' && offset+1 < len(source) && source[offset+1] == '\n' {
		return offset + 2
	}

	return offset + 1
}

// findTail returns the end of a logical line. It stops before a backslash that ends the file, which means nothing.
func findTail(source []byte, offset int, comment bool) int {
	for offset < len(source) && !isBreak(source[offset]) {
		if comment || source[offset] != '\\' {
			offset++

			continue
		}

		if offset+1 == len(source) {
			break
		}

		if isBreak(source[offset+1]) {
			offset = skipBlank(source, skipBreak(source, offset+1))
		} else {
			offset += 2
		}
	}

	return offset
}

// split finds the first unescaped separator: white space, an equals sign, or a colon.
func (line *propertyLine) split(source []byte, offset int) {
	for offset < line.tail && !isBlank(source[offset]) && source[offset] != '=' && source[offset] != ':' {
		if source[offset] != '\\' || offset+1 >= line.tail {
			offset++

			continue
		}

		if isBreak(source[offset+1]) {
			offset = skipBlank(source, skipBreak(source, offset+1))
		} else {
			offset += 2
		}
	}

	line.name = min(offset, line.tail)
	offset = skipSpace(source, line.name, line.tail)

	if offset < line.tail && (source[offset] == '=' || source[offset] == ':') {
		offset = skipSpace(source, offset+1, line.tail)
	}

	line.value = offset
}

// skipSpace also passes continuations, which are only layout between a separator and its value.
func skipSpace(source []byte, offset int, tail int) int {
	for offset < tail {
		if isBlank(source[offset]) {
			offset++
		} else if source[offset] == '\\' && offset+1 < tail && isBreak(source[offset+1]) {
			offset = skipBlank(source, skipBreak(source, offset+1))
		} else {
			break
		}
	}

	return min(offset, tail)
}

func unescapeProperty(source []byte, offset int, tail int) (string, error) {
	start := offset

	var units []uint16
	var builder strings.Builder

	flush := func() bool {
		decoded := utf16.Decode(units)
		valid := !slices.Contains(decoded, '�') || slices.Contains(units, 0xfffd)

		builder.WriteString(string(decoded))

		units = units[:0]

		return valid
	}

	for offset < tail {
		letter := source[offset]

		if letter == '\\' && offset+1 < tail && source[offset+1] == 'u' {
			if offset+6 > tail {
				return "", malformedError(source, start, "a Unicode escape is incomplete")
			}

			unit, err := strconv.ParseUint(string(source[offset+2:offset+6]), 16, 16)

			if err != nil {
				return "", malformedError(source, start, "a Unicode escape is invalid")
			}

			units = append(units, uint16(unit))
			offset += 6

			continue
		}

		if !flush() {
			return "", malformedError(source, start, "a Unicode escape is half of a surrogate pair")
		}

		if letter != '\\' {
			builder.WriteByte(letter)

			offset++

			continue
		}

		offset++

		if offset == tail {
			break
		}

		if isBreak(source[offset]) {
			offset = skipBlank(source, skipBreak(source, offset))

			continue
		}

		switch source[offset] {
		case 't':
			builder.WriteByte('\t')
		case 'n':
			builder.WriteByte('\n')
		case 'r':
			builder.WriteByte('\r')
		case 'f':
			builder.WriteByte('\f')
		default:
			builder.WriteByte(source[offset])
		}

		offset++
	}

	if !flush() {
		return "", malformedError(source, start, "a Unicode escape is half of a surrogate pair")
	}

	return builder.String(), nil
}

func (document *propertyDocument) tree() *node {
	return document.root
}

func (document *propertyDocument) rewrite(target *node) ([]byte, error) {
	source := document.source
	ascii := !slices.ContainsFunc(source, func(letter byte) bool { return letter >= 0x80 })

	var output strings.Builder

	cursor := 0

	for _, field := range document.root.fields {
		value := target.lookup(field.name)

		if value != nil && value.text == field.value.text {
			continue
		}

		line := field.value.source.(*propertyLine)

		if value == nil {
			output.Write(source[cursor:line.start])

			cursor = line.end

			continue
		}

		output.Write(source[cursor:line.value])

		if line.value == line.name {
			output.WriteByte('=')
		}

		output.WriteString(escapeProperty(value.text, false, ascii))

		cursor = line.tail

		if line.end == len(source) && source[line.end-1] == '\\' {
			cursor = line.end
		}
	}

	output.Write(source[cursor:])

	separator := "="

	if last := document.last; last != nil && last.value > last.name {
		separator = string(source[last.name:last.value])

		if strings.ContainsAny(separator, "\\\r\n") {
			separator = "="
		}
	}

	ending := detectEnding(source)

	for _, field := range target.present() {
		if document.root.lookup(field.name) != nil {
			continue
		}

		output.WriteString(closeLine(output.String(), ending))
		output.WriteString(escapeProperty(field.name, true, ascii))

		if field.name == "" {
			output.WriteString("=")
		} else {
			output.WriteString(separator)
		}

		output.WriteString(escapeProperty(field.value.text, false, ascii))
		output.WriteString(ending)
	}

	return []byte(output.String()), nil
}

func detectEnding(source []byte) string {
	if strings.Contains(string(source), "\r\n") {
		return "\r\n"
	}

	return "\n"
}

// closeLine returns the line breaks needed before a new entry. A trailing backslash would otherwise absorb it.
func closeLine(text string, ending string) string {
	if text == "" {
		return ""
	}

	body := strings.TrimSuffix(strings.TrimSuffix(text, "\n"), "\r")
	breaks := ""

	if body == text {
		breaks = ending
	}

	if (len(body)-len(strings.TrimRight(body, "\\")))%2 == 1 {
		breaks += ending

		// A line feed after a lone carriage return completes that line break instead of adding one.
		if ending == "\n" && strings.HasSuffix(text, "\r") {
			breaks += ending
		}
	}

	return breaks
}

// escapeProperty writes other scripts as Unicode escapes in an ASCII file, because Java may read it as Latin-1.
func escapeProperty(text string, name bool, ascii bool) string {
	var builder strings.Builder

	leading := true

	for _, letter := range text {
		switch {
		case letter == '\\':
			builder.WriteString(`\\`)
		case letter == '\n':
			builder.WriteString(`\n`)
		case letter == '\r':
			builder.WriteString(`\r`)
		case letter == '\t':
			builder.WriteString(`\t`)
		case letter == '\f':
			builder.WriteString(`\f`)
		case letter == ' ' && (name || leading):
			builder.WriteString(`\ `)
		case (name || leading) && strings.ContainsRune("=:#!", letter):
			builder.WriteByte('\\')
			builder.WriteRune(letter)
		case letter < ' ' || letter >= 0x7f && ascii:
			for _, unit := range utf16.Encode([]rune{letter}) {
				fmt.Fprintf(&builder, `\u%04x`, unit)
			}
		default:
			builder.WriteRune(letter)
		}

		leading = leading && letter == ' '
	}

	return builder.String()
}
