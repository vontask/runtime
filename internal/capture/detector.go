package capture

import (
	"bytes"
	"encoding/json/jsontext"
	"html"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/vontask/runtime/internal/patch"
)

// partLimit is the length from which a single line of a longer secret is treated as a secret too, so that a part of a
// private key is not sent.
const partLimit = 8

// detector finds secret values in text. Short secrets are not ignored, although they make it refuse much that is
// harmless: nobody can tell whether a match is a coincidence, and a refused change stays on the machine unharmed. Only
// an empty secret is ignored, because its value says nothing.
type detector struct {
	secrets []string

	// folded holds the secrets with all white space reduced to single spaces, which finds one that a format has
	// indented, wrapped, or given other line endings.
	folded []string

	numbers []float64
}

func newDetector(secrets [][]byte) detector {
	var found detector

	for _, secret := range secrets {
		text := string(secret)

		if text == "" {
			continue
		}

		found.secrets = append(found.secrets, text)

		if number, valid := readNumber(text); valid {
			found.numbers = append(found.numbers, number)
		}

		if folded := foldText(text); folded != "" && folded != text {
			found.folded = append(found.folded, folded)
		}

		lines := strings.FieldsFunc(text, func(letter rune) bool { return letter == '\n' || letter == '\r' })

		if len(lines) < 2 {
			continue
		}

		for _, line := range lines {
			if line = strings.TrimSpace(line); len(line) >= partLimit {
				found.secrets = append(found.secrets, line)
			}
		}
	}

	// A secret of several words can be wrapped wherever it has a space.
	for _, secret := range found.secrets {
		if strings.Contains(secret, " ") {
			found.folded = append(found.folded, foldText(secret))
		}
	}

	found.folded = slices.DeleteFunc(found.folded, func(text string) bool { return text == "" })

	return found
}

// inText searches the text itself and what it means in the usual notations: backslash escapes, doubled quotes, and
// character references.
func (detector detector) inText(text string) bool {
	if detector.matches(text) {
		return true
	}

	if strings.Contains(text, "&") && detector.matches(html.UnescapeString(text)) {
		return true
	}

	for _, quote := range []string{"'", `"`} {
		if strings.Contains(text, quote+quote) && detector.matches(strings.ReplaceAll(text, quote+quote, quote)) {
			return true
		}
	}

	// A second round covers a document that is itself quoted in another.
	for range 2 {
		if !strings.Contains(text, `\`) {
			return false
		}

		text = unescapeText(text)

		if detector.matches(text) {
			return true
		}
	}

	return false
}

// inValue examines one decoded value, which may also be another spelling of the same number or truth value.
func (detector detector) inValue(text string) bool {
	if detector.inText(text) {
		return true
	}

	if slices.ContainsFunc(detector.secrets, func(secret string) bool { return strings.EqualFold(secret, text) }) {
		return true
	}

	number, valid := readNumber(text)

	return valid && slices.Contains(detector.numbers, number)
}

func (detector detector) inDocument(document *patch.Document) bool {
	found := false

	document.Visit(func(text string) {
		found = found || detector.inValue(text)
	})

	return found
}

// inEncoded examines every name and value of a JSON text.
func (detector detector) inEncoded(content []byte) bool {
	decoder := jsontext.NewDecoder(bytes.NewReader(content))

	for {
		token, err := decoder.ReadToken()

		if err != nil {
			return false
		}

		switch token.Kind() {
		case '{', '}', '[', ']':
			continue
		}

		if detector.inValue(token.String()) {
			return true
		}
	}
}

// trim cuts a key before the first name that contains a secret.
func (detector detector) trim(key []string) []string {
	if index := slices.IndexFunc(key, detector.inValue); index >= 0 {
		return key[:index]
	}

	return key
}

func (detector detector) matches(text string) bool {
	contained := func(secret string) bool { return strings.Contains(text, secret) }

	if slices.ContainsFunc(detector.secrets, contained) {
		return true
	}

	if len(detector.folded) == 0 {
		return false
	}

	text = foldText(text)

	return slices.ContainsFunc(detector.folded, contained)
}

func foldText(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

func readNumber(text string) (float64, bool) {
	number, err := strconv.ParseFloat(text, 64)

	if err != nil {
		var whole int64

		whole, err = strconv.ParseInt(text, 0, 64)
		number = float64(whole)
	}

	return number, err == nil && !math.IsNaN(number) && !math.IsInf(number, 0)
}

// unescapeText decodes the backslash escapes that JSON, YAML, TOML, and properties files have between them.
func unescapeText(text string) string {
	var output strings.Builder

	for offset := 0; offset < len(text); {
		if text[offset] != '\\' || offset+1 == len(text) {
			output.WriteByte(text[offset])

			offset++

			continue
		}

		letter := text[offset+1]
		offset += 2

		switch letter {
		case 'n':
			output.WriteByte('\n')
		case 'r':
			output.WriteByte('\r')
		case 't':
			output.WriteByte('\t')
		case 'f':
			output.WriteByte('\f')
		case 'b':
			output.WriteByte('\b')
		case 'x', 'u', 'U':
			offset += decodeUnit(&output, text[offset:], letter)
		case '\r', '\n':
			// The line continues after its indentation.
			offset += len(text[offset:]) - len(strings.TrimLeft(text[offset:], " \t\n\f"))
		default:
			output.WriteByte(letter)
		}
	}

	return output.String()
}

// decodeUnit writes one numbered character and returns the length of its digits, including those of a second half.
func decodeUnit(output *strings.Builder, text string, letter byte) int {
	width := map[byte]int{'x': 2, 'u': 4, 'U': 8}[letter]
	first, valid := readUnit(text, width)

	if !valid {
		output.WriteByte(letter)

		return 0
	}

	if utf16.IsSurrogate(first) && strings.HasPrefix(text[width:], `\u`) {
		second, _ := readUnit(text[width+2:], width)

		if whole := utf16.DecodeRune(first, second); whole != '�' {
			output.WriteRune(whole)

			return width + 2 + width
		}
	}

	output.WriteRune(first)

	return width
}

func readUnit(text string, width int) (rune, bool) {
	if len(text) < width {
		return 0, false
	}

	unit, err := strconv.ParseUint(text[:width], 16, 31)

	return rune(unit), err == nil
}
