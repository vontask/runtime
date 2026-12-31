// Package capture works out what a live file changed compared with the content that Runtime rendered. It gives the
// change back in terms of the template, and withholds whatever could reveal a secret.
package capture

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/vontask/runtime/internal/patch"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
)

// Limit bounds a live file whose content may be sent, in bytes.
const Limit = 256 << 10

// Reasons for withholding a change, as protocol.Withholding defines them.
const (
	SecretChanged = "secret_changed"

	SecretPresent = "secret_present"

	Binary = "binary"

	TooLarge = "too_large"

	Asset = "asset"

	Malformed = "malformed"

	// Unsupported means that the format has semantic patches, but none can express the change.
	Unsupported = "unsupported_document"
)

// ErrSource reports positions that do not lead from the template to the rendered content.
var ErrSource = errors.New("the recorded positions do not match the file")

// Span is a reference in a template and the place of its value in the rendered content. Name is empty for an escape.
type Span struct {
	Name string `json:"name,omitempty"`

	TemplateStart int `json:"templateStart"`

	TemplateEnd int `json:"templateEnd"`

	Start int `json:"start"`

	End int `json:"end"`

	Secret bool `json:"secret,omitempty"`
}

// Source is the baseline of one file.
type Source struct {
	Path string

	// Template equals Rendered when the file is not a template.
	Template []byte

	Rendered []byte

	// Spans are ordered by position.
	Spans []Span

	// Secrets holds every secret value of the release, whether the file uses it or not.
	Secrets [][]byte

	// Expanded is true for a template, even for one without any reference.
	Expanded bool

	// Withheld is why the baseline cannot be compared, for example because it is an asset. It is usually empty, and the
	// contents above are missing otherwise.
	Withheld string
}

// Result is a change in terms of the source. Content and patches of a template are escaped, so that applying them to it
// and substituting the same values gives the live content. A file that is not a template keeps its text as it is,
// because no patch turns a file into a template.
type Result struct {
	// Form is empty when nothing changed.
	Form protocol.ChangeForm

	Patch json.RawMessage

	Content []byte

	// Template is true when the source is a template.
	Template bool

	Withheld []protocol.Withholding

	// Unmatched lists the rules for this path that match nothing in the baseline or in the live file.
	Unmatched []protocol.Volatile
}

// comparison holds what is needed to judge one file.
type comparison struct {
	source Source

	detector detector

	// whole asks for the content of a structured file instead of a patch.
	whole bool

	result Result
}

// Compare describes how a live file differs from its source. Rules whose pattern does not match the path are ignored.
// An error means that the source itself is unusable, and never contains file content.
//
// In a format with semantic patches, the result is a patch and never the content, so that other keys keep inheriting.
func Compare(source Source, live []byte, volatile []protocol.Volatile) (Result, error) {
	return inspect(source, live, volatile, false)
}

// Transcribe does the same, but gives the content of a structured file as well.
func Transcribe(source Source, live []byte, volatile []protocol.Volatile) (Result, error) {
	return inspect(source, live, volatile, true)
}

func inspect(source Source, live []byte, volatile []protocol.Volatile, whole bool) (Result, error) {
	source.Expanded = source.Expanded || len(source.Spans) > 0

	current := &comparison{source: source, detector: newDetector(source.Secrets), whole: whole}
	current.result.Template = source.Expanded

	if source.Withheld != "" {
		return current.withhold(source.Withheld), nil
	}

	if err := source.Check(); err != nil {
		return Result{}, err
	}

	var rules []protocol.Volatile

	for _, rule := range volatile {
		if release.MatchPath(rule.Pattern, source.Path) {
			rules = append(rules, rule)
		}
	}

	same := bytes.Equal(source.Rendered, live)

	if same && len(rules) == 0 {
		return Result{}, nil
	}

	if !same && len(live) > Limit {
		return current.withhold(TooLarge), nil
	}

	if !same && (!utf8.Valid(live) || bytes.IndexByte(live, 0) >= 0) {
		return current.withhold(Binary), nil
	}

	format, err := patch.DetectFormat(source.Path)

	if err == nil {
		return current.compareValues(format, live, rules)
	}

	current.result.Unmatched = rules

	return current.compareLines(live)
}

// Locate returns the position of every reference and escape in a template, and of its value once it is rendered. It
// contains no value.
func Locate(template []byte, values map[string]string, secrets map[string]bool) []Span {
	places := resolve.Locate(template)
	spans := make([]Span, 0, len(places))
	shift := 0

	for _, place := range places {
		value := "${"

		if place.Name != "" {
			value = values[place.Name]
		}

		start := place.Start + shift
		end := start + len(value)
		shift = end - place.End

		spans = append(spans, Span{
			Name:          place.Name,
			TemplateStart: place.Start,
			TemplateEnd:   place.End,
			Start:         start,
			End:           end,
			Secret:        secrets[place.Name],
		})
	}

	return spans
}

// Check reports whether the positions explain every difference between the template and the rendered content.
func (source Source) Check() error {
	if !source.Expanded {
		if len(source.Spans) > 0 || !bytes.Equal(source.Template, source.Rendered) {
			return fmt.Errorf("%w: a file without substitutions differs from its source", ErrSource)
		}

		return nil
	}

	places := resolve.Locate(source.Template)

	if len(places) != len(source.Spans) {
		return ErrSource
	}

	before, after := 0, 0

	for index, place := range places {
		span := source.Spans[index]

		if span.Name != place.Name || span.TemplateStart != place.Start || span.TemplateEnd != place.End {
			return ErrSource
		}

		if span.Start < after || span.End < span.Start || span.End > len(source.Rendered) ||
			!bytes.Equal(source.Template[before:place.Start], source.Rendered[after:span.Start]) {
			return ErrSource
		}

		if place.Name == "" && string(source.Rendered[span.Start:span.End]) != "${" {
			return ErrSource
		}

		before, after = place.End, span.End
	}

	if !bytes.Equal(source.Template[before:], source.Rendered[after:]) {
		return ErrSource
	}

	return nil
}

// render substitutes the values that the baseline was rendered with.
func (source Source) render(content []byte) ([]byte, error) {
	if !source.Expanded {
		return content, nil
	}

	values := make(map[string]string)

	for _, span := range source.Spans {
		if span.Name != "" {
			values[span.Name] = string(source.Rendered[span.Start:span.End])
		}
	}

	return resolve.Substitute(content, values)
}

// escape protects literal text that becomes part of the source.
func (source Source) escape(text []byte) []byte {
	if !source.Expanded {
		return text
	}

	return resolve.Escape(text)
}

// withhold replaces the content of the result with a reason that concerns the whole file.
func (current *comparison) withhold(reason string) Result {
	result := current.result
	result.Form = protocol.FormWithheld
	result.Patch = nil
	result.Content = nil
	result.Withheld = append(result.Withheld, protocol.Withholding{Reason: reason})

	return result
}
