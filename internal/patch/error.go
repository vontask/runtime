package patch

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
)

// Code is a stable reason that callers may store and compare.
type Code string

const (
	// CodeConflict means the document no longer matches what an operation was authored against.
	CodeConflict Code = "patch_conflict"

	// CodeDocument means the document cannot be patched safely and needs a full file entry.
	CodeDocument Code = "unsupported_document"

	// CodeFormat means the path has no supported structured format.
	CodeFormat Code = "unsupported_format"

	// CodeValue means a value has no representation in the target format.
	CodeValue Code = "unsupported_value"

	// CodePatch means the patch itself is malformed.
	CodePatch Code = "invalid_patch"

	// CodeSize means a document or patch exceeds MaxSize, MaxDepth, or MaxOperations.
	CodeSize Code = "document_too_large"
)

// Error never contains a document value, because values may be secret. Match segments show field names only.
type Error struct {
	Code Code

	// Path is a readable location such as servers[name].port. It is empty for the whole document.
	Path string

	// Line is the one-based source line when known.
	Line int

	Reason string

	// Malformed is true when the text is not valid in its format, and false when only patches do not support it.
	Malformed bool
}

func (failure *Error) Error() string {
	var builder strings.Builder

	builder.WriteString(string(failure.Code))

	if failure.Path != "" {
		builder.WriteString(" at ")
		builder.WriteString(failure.Path)
	}

	if failure.Line > 0 {
		fmt.Fprintf(&builder, " on line %d", failure.Line)
	}

	builder.WriteString(": ")
	builder.WriteString(failure.Reason)

	return builder.String()
}

func newError(code Code, path []string, reason string) error {
	return &Error{Code: code, Path: joinPath(path), Reason: reason}
}

func malformedError(source []byte, offset int, reason string) error {
	failure := locateError(source, offset, reason)
	failure.Malformed = true

	return failure
}

func lineError(source []byte, offset int, reason string) error {
	return locateError(source, offset, reason)
}

func locateError(source []byte, offset int, reason string) *Error {
	line := 1 + bytes.Count(source[:min(max(offset, 0), len(source))], []byte("\n"))

	return &Error{Code: CodeDocument, Line: line, Reason: reason}
}

// joinPath expects parts produced by keyPart, listPart, or Segment.part.
func joinPath(parts []string) string {
	var builder strings.Builder

	for index, part := range parts {
		if index > 0 && !strings.HasPrefix(part, "[") {
			builder.WriteByte('.')
		}

		builder.WriteString(part)
	}

	return builder.String()
}

const listPart = "[]"

func keyPart(name string) string {
	if isBare(name) {
		return name
	}

	return strconv.Quote(name)
}

func isBare(name string) bool {
	if name == "" {
		return false
	}

	for index := range len(name) {
		letter := name[index]

		if letter >= 'a' && letter <= 'z' || letter >= 'A' && letter <= 'Z' || letter >= '0' && letter <= '9' {
			continue
		}

		if letter != '-' && letter != '_' {
			return false
		}
	}

	return true
}

// extendPath copies so that sibling branches never share a backing array.
func extendPath(path []string, part string) []string {
	extended := make([]string, len(path), len(path)+1)

	copy(extended, path)

	return append(extended, part)
}
