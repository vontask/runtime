package extension

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/tdewolff/parse/v2"
	"github.com/tdewolff/parse/v2/css"
)

// CSSProblem is one stylesheet problem with its one-based source line.
type CSSProblem struct {
	Line    int    `json:"line"`
	Message string `json:"message"`
}

// MaxCSSProblems is the largest number of stylesheet problems returned for one source.
const MaxCSSProblems = 1_000

type cssFrame struct {
	opener     byte
	line       int
	urlStrings bool
}

// ValidateCSS tokenises CSS with the CSS Syntax tokeniser, refuses unsafe constructs, and rewrites package URLs.
// The prefix is prepended verbatim to package-relative paths, so it should end with a slash.
func ValidateCSS(source []byte, files []string, prefix string) ([]byte, []CSSProblem) {
	fileSet := make(map[string]bool, len(files))

	for _, path := range files {
		fileSet[path] = true
	}

	lines := newlineStarts(source)
	lineAt := func(offset int) int {
		return sort.Search(len(lines), func(index int) bool { return lines[index] > offset })
	}

	var problems []CSSProblem

	addProblem := func(line int, message string) {
		if len(problems) < MaxCSSProblems {
			problems = append(problems, CSSProblem{Line: line, Message: message})
		}
	}

	input := parse.NewInput(bytes.NewReader(source))
	lexer := css.NewLexer(input)
	var output bytes.Buffer
	var stack []cssFrame
	offset := 0

	for {
		tokenType, raw := lexer.Next()

		if tokenType == css.ErrorToken {
			if errors.Is(lexer.Err(), io.EOF) {
				break
			}

			addProblem(lineAt(offset), "could not tokenise stylesheet: "+lexer.Err().Error())

			break
		}

		if len(raw) == 0 {
			addProblem(lineAt(offset), "tokeniser made no progress")

			break
		}

		tokenLine := lineAt(offset)
		nextOffset := offset + len(raw)

		switch tokenType {
		case css.CommentToken:
			if !bytes.HasSuffix(raw, []byte("*/")) {
				addProblem(tokenLine, "unterminated comment")
			}

			output.Write(raw)
		case css.StringToken:
			rewritten, replacement, ok := handleString(raw, tokenLine, stack, fileSet, prefix, addProblem)

			if ok && replacement {
				output.WriteString(rewritten)
			} else {
				output.Write(raw)
			}
		case css.BadStringToken:
			addProblem(tokenLine, "unterminated or malformed string")
			output.Write(raw)
		case css.URLToken:
			rewritten, replacement, ok := handleURLToken(raw, tokenLine, fileSet, prefix, addProblem)

			if ok && replacement {
				output.WriteString(rewritten)
			} else {
				output.Write(raw)
			}
		case css.BadURLToken:
			addProblem(tokenLine, "malformed url()")
			output.Write(raw)
		case css.AtKeywordToken:
			name, ok := decodeCSSIdentifier(raw[1:])

			if !ok {
				addProblem(tokenLine, "invalid escape in at-keyword")
			} else if strings.EqualFold(name, "import") {
				addProblem(tokenLine, "@import is not allowed")
			}

			output.Write(raw)
		case css.FunctionToken:
			rawName := raw[:len(raw)-1]
			name, ok := decodeCSSIdentifier(rawName)
			lower := strings.ToLower(name)

			if !ok {
				addProblem(tokenLine, "invalid escape in function name")
			} else if lower == "url" {
				addProblem(tokenLine, "url() with an escaped name is not supported")
			} else if (lower == "var" || lower == "env") && withinURLStrings(stack) {
				addProblem(tokenLine, lower+"() is not allowed inside a URL-string function")
			}

			stack = append(stack, cssFrame{
				opener: '(',
				line:   tokenLine,
				urlStrings: lower == "image-set" || lower == "-webkit-image-set" ||
					lower == "src" || lower == "image",
			})
			output.Write(raw)
		case css.LeftParenthesisToken:
			stack = append(stack, cssFrame{opener: '(', line: tokenLine})
			output.Write(raw)
		case css.LeftBracketToken:
			stack = append(stack, cssFrame{opener: '[', line: tokenLine})
			output.Write(raw)
		case css.LeftBraceToken:
			stack = append(stack, cssFrame{opener: '{', line: tokenLine})
			output.Write(raw)
		case css.RightParenthesisToken:
			stack = closeFrame(stack, '(', tokenLine, addProblem)
			output.Write(raw)
		case css.RightBracketToken:
			stack = closeFrame(stack, '[', tokenLine, addProblem)
			output.Write(raw)
		case css.RightBraceToken:
			stack = closeFrame(stack, '{', tokenLine, addProblem)
			output.Write(raw)
		case css.DelimToken:
			if bytes.Equal(raw, []byte("\\")) {
				addProblem(tokenLine, "invalid escape")
			}

			output.Write(raw)
		default:
			output.Write(raw)
		}

		offset = nextOffset
	}

	if offset != len(source) {
		addProblem(lineAt(offset), "stylesheet could not be tokenised completely")
	}

	for _, frame := range stack {
		addProblem(frame.line, "unclosed "+string(frame.opener))
	}

	return output.Bytes(), problems
}

func newlineStarts(source []byte) []int {
	starts := []int{0}

	for index := 0; index < len(source); index++ {
		switch source[index] {
		case '\r':
			if index+1 < len(source) && source[index+1] == '\n' {
				index++
			}

			starts = append(starts, index+1)
		case '\n', '\f':
			starts = append(starts, index+1)
		}
	}

	return starts
}

func closeFrame(stack []cssFrame, opener byte, line int, addProblem func(int, string)) []cssFrame {
	if len(stack) == 0 {
		addProblem(line, "unexpected "+string(openerClosing(opener)))

		return stack
	}

	top := stack[len(stack)-1]

	if top.opener != opener {
		addProblem(line, "unexpected "+string(openerClosing(opener))+", expected "+string(openerClosing(top.opener)))

		return stack
	}

	return stack[:len(stack)-1]
}

func withinURLStrings(stack []cssFrame) bool {
	for index := len(stack) - 1; index >= 0; index-- {
		if stack[index].urlStrings {
			return true
		}
	}

	return false
}

func openerClosing(opener byte) byte {
	switch opener {
	case '(':
		return ')'
	case '[':
		return ']'
	case '{':
		return '}'
	default:
		return opener
	}
}

func handleString(
	raw []byte,
	line int,
	stack []cssFrame,
	files map[string]bool,
	prefix string,
	addProblem func(int, string),
) (string, bool, bool) {
	if len(raw) < 2 || (raw[0] != '"' && raw[0] != '\'') || raw[len(raw)-1] != raw[0] {
		addProblem(line, "unterminated string")

		return "", false, false
	}

	content, ok := decodeCSSString(raw[1 : len(raw)-1])

	if !ok {
		addProblem(line, "invalid escape in string")

		return "", false, false
	}

	if len(stack) == 0 || !stack[len(stack)-1].urlStrings {
		return "", false, true
	}

	rewritten, keep, reason := rewriteReference(content, files, prefix)

	if reason != "" {
		addProblem(line, reason)

		return "", false, false
	}

	if keep {
		return "", false, true
	}

	return quoteCSSString(rewritten), true, true
}

func handleURLToken(
	raw []byte,
	line int,
	files map[string]bool,
	prefix string,
	addProblem func(int, string),
) (string, bool, bool) {
	if !bytes.HasSuffix(raw, []byte(")")) {
		addProblem(line, "unterminated url()")

		return "", false, false
	}

	open := bytes.IndexByte(raw, '(')

	if open < 0 {
		addProblem(line, "malformed url()")

		return "", false, false
	}

	prefixBytes := raw[:open]
	name, ok := decodeCSSIdentifier(prefixBytes)

	if !ok || !strings.EqualFold(name, "url") {
		addProblem(line, "malformed url()")

		return "", false, false
	}

	inner := bytes.TrimSpace(raw[open+1 : len(raw)-1])
	if len(inner) == 0 {
		addProblem(line, "url() is empty")

		return "", false, false
	}

	var value string

	if inner[0] == '"' || inner[0] == '\'' {
		if len(inner) < 2 || inner[len(inner)-1] != inner[0] {
			addProblem(line, "unterminated string in url()")

			return "", false, false
		}

		decoded, ok := decodeCSSString(inner[1 : len(inner)-1])

		if !ok {
			addProblem(line, "invalid escape in url()")

			return "", false, false
		}

		value = decoded
	} else {
		decoded, ok := decodeCSSUnquotedURL(inner)

		if !ok {
			addProblem(line, "invalid escape in url()")

			return "", false, false
		}

		value = decoded
	}

	rewritten, keep, reason := rewriteReference(value, files, prefix)

	if reason != "" {
		addProblem(line, reason)

		return "", false, false
	}

	if keep {
		return "", false, true
	}

	return "url(" + quoteCSSString(rewritten) + ")", true, true
}

func decodeCSSIdentifier(raw []byte) (string, bool) {
	return decodeCSSBytes(raw, false)
}

func decodeCSSString(raw []byte) (string, bool) {
	return decodeCSSBytes(raw, true)
}

func decodeCSSUnquotedURL(raw []byte) (string, bool) {
	return decodeCSSBytes(raw, false)
}

func decodeCSSBytes(raw []byte, stringMode bool) (string, bool) {
	var builder strings.Builder

	for index := 0; index < len(raw); {
		if raw[index] != '\\' {
			builder.WriteByte(raw[index])
			index++

			continue
		}

		index++

		if index >= len(raw) {
			return "", false
		}

		if raw[index] == '\r' || raw[index] == '\n' || raw[index] == '\f' {
			if !stringMode {
				return "", false
			}

			if raw[index] == '\r' && index+1 < len(raw) && raw[index+1] == '\n' {
				index++
			}

			index++

			continue
		}

		start := index

		for index < len(raw) && index-start < 6 && isHexDigit(raw[index]) {
			index++
		}

		if index > start {
			value, err := strconv.ParseUint(string(raw[start:index]), 16, 32)

			if err != nil || value == 0 || value > 0x10FFFF || (value >= 0xD800 && value <= 0xDFFF) {
				builder.WriteRune('\uFFFD')
			} else {
				builder.WriteRune(rune(value))
			}

			if index < len(raw) && isCSSWhitespace(raw[index]) {
				if raw[index] == '\r' && index+1 < len(raw) && raw[index+1] == '\n' {
					index++
				}

				index++
			}

			continue
		}

		if raw[index] >= 0x80 {
			runeValue, size := decodeRune(raw[index:])
			builder.WriteRune(runeValue)
			index += size

			continue
		}

		builder.WriteByte(raw[index])
		index++
	}

	return builder.String(), true
}

func isHexDigit(value byte) bool {
	return (value >= '0' && value <= '9') || (value >= 'a' && value <= 'f') || (value >= 'A' && value <= 'F')
}

func isCSSWhitespace(value byte) bool {
	return value == ' ' || value == '\t' || value == '\n' || value == '\r' || value == '\f'
}

func decodeRune(data []byte) (rune, int) {
	if len(data) == 0 {
		return '\uFFFD', 0
	}

	value := rune(data[0])

	if value < 0x80 {
		return value, 1
	}

	// Copy up to one complete UTF-8 sequence; invalid bytes become the replacement character.
	for size := 2; size <= 4 && size <= len(data); size++ {
		runes := []rune(string(data[:size]))

		if len(runes) == 1 && runes[0] != '\uFFFD' {
			return runes[0], size
		}
	}

	return '\uFFFD', 1
}

func rewriteReference(value string, files map[string]bool, prefix string) (rewritten string, keep bool, reason string) {
	trimmed := strings.TrimSpace(value)

	if trimmed == "" {
		return "", false, "URL is empty"
	}

	lower := strings.ToLower(trimmed)

	if strings.HasPrefix(trimmed, "#") {
		return "", true, ""
	}

	if strings.HasPrefix(lower, "data:") {
		if reason := validateDataURL(trimmed); reason != "" {
			return "", false, reason
		}

		return "", true, ""
	}

	if strings.HasPrefix(trimmed, "//") {
		return "", false, "remote URL is not allowed"
	}

	if index := strings.IndexAny(trimmed, ":/?#"); index >= 0 && trimmed[index] == ':' {
		scheme := trimmed[:index]

		return "", false, "URL scheme " + strconv.Quote(scheme) + " is not allowed"
	}

	pathPart, suffix := splitURLSuffix(trimmed)
	decoded, err := url.PathUnescape(pathPart)

	if err != nil {
		return "", false, "URL path has an invalid percent escape"
	}

	if strings.ContainsAny(decoded, "\\:") {
		return "", false, "URL path contains a forbidden character"
	}

	segments := strings.Split(decoded, "/")
	clean := make([]string, 0, len(segments))

	for _, segment := range segments {
		if segment == "." && len(clean) == 0 {
			continue
		}

		if segment == "" {
			return "", false, "URL path has an empty segment"
		}

		if segment == ".." {
			return "", false, "URL path must not traverse outside the package"
		}

		clean = append(clean, segment)
	}

	cleanPath := strings.Join(clean, "/")

	if err := ValidatePackagePath(cleanPath); err != nil {
		return "", false, "URL path is not a safe package path: " + err.Error()
	}

	if !files[cleanPath] {
		return "", false, "URL refers to " + strconv.Quote(cleanPath) + ", which is not a file of the package"
	}

	return prefix + cleanPath + suffix, false, ""
}

func splitURLSuffix(value string) (string, string) {
	index := strings.IndexAny(value, "?#")

	if index < 0 {
		return value, ""
	}

	return value[:index], value[index:]
}

func validateDataURL(value string) string {
	comma := strings.IndexByte(value, ',')

	if comma < 0 {
		return "data URL has no data"
	}

	header := value[len("data:"):comma]
	mediaType := header

	if semicolon := strings.IndexByte(header, ';'); semicolon >= 0 {
		mediaType = header[:semicolon]
	}

	mediaType = strings.ToLower(strings.TrimSpace(mediaType))

	if mediaType == "" {
		return "data URL must name an image or font media type"
	}

	allowed := strings.HasPrefix(mediaType, "image/") || strings.HasPrefix(mediaType, "font/")

	switch mediaType {
	case "application/font-woff", "application/x-font-woff", "application/x-font-ttf",
		"application/x-font-opentype", "application/vnd.ms-fontobject", "application/font-sfnt":
		allowed = true
	}

	if !allowed {
		return "data URL media type " + strconv.Quote(mediaType) + " is not an image or font"
	}

	payload := value[comma+1:]

	if payload == "" {
		return "data URL has no data"
	}

	if strings.HasSuffix(strings.ToLower(header), ";base64") {
		if strings.ContainsAny(payload, " \t\r\n") {
			return "base64 data URL contains whitespace"
		}

		if _, err := base64.StdEncoding.DecodeString(payload); err != nil {
			return "base64 data URL is malformed"
		}
	}

	return ""
}

func quoteCSSString(value string) string {
	var builder strings.Builder

	builder.WriteByte('"')

	for _, symbol := range value {
		switch {
		case symbol == '"' || symbol == '\\':
			builder.WriteByte('\\')
			builder.WriteRune(symbol)
		case symbol == '\n' || symbol == '\r' || symbol == '\f':
			builder.WriteString(`\a `)
		case symbol < 0x20 || symbol == 0x7F:
			builder.WriteByte('\\')
			builder.WriteString(strconv.FormatInt(int64(symbol), 16))
			builder.WriteByte(' ')
		default:
			builder.WriteRune(symbol)
		}
	}

	builder.WriteByte('"')

	return builder.String()
}
