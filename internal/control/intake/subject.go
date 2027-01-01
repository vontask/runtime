// Package intake examines configuration that people enter for credentials, and carries out what they decide about it.
// Whatever it reports names places and never repeats a value.
package intake

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/vontask/runtime/internal/patch"
	"github.com/vontask/runtime/internal/resolve"
	"github.com/vontask/runtime/internal/sensitive"
)

// Kind says how the content of a subject is read.
type Kind string

const (
	KindFile Kind = "file"

	KindPatch Kind = "patch"

	KindVariable Kind = "variable"

	KindWorkload Kind = "workload"
)

const (
	// secretLimit is the longest value, in characters, that a secret can hold.
	secretLimit = 64 << 10

	environmentField = "environment"
)

// Subject is one piece of content. The path of a variable is its name.
type Subject struct {
	Kind Kind

	Path string

	Content []byte

	// Template is true for a file or patch in which references are replaced.
	Template bool
}

// Place is a finding with everything that a decision about it needs.
type Place struct {
	sensitive.Finding

	// ID identifies the place within its subject and says nothing about the value.
	ID string

	// Path is the file, or the kind of an entry that is none.
	Path string

	Extractable bool

	// Whole is true when extraction turns all of the content into one secret.
	Whole bool

	// value is what a secret would hold. It is compared with an allowed value and must never be reported.
	value string

	// operation is the position in a patch that holds the value. The range of the finding lies in its JSON.
	operation int
}

// Pressing reports whether the finding needs a decision.
func (place Place) Pressing() bool {
	return place.Confidence != sensitive.Possible
}

// Secret returns the value that a secret would hold. Never report it.
func (place Place) Secret() string {
	return place.value
}

// identity is equal for the same value at the same key.
func (place Place) identity() string {
	return strings.Join(place.Key, "\x00") + "\x01" + place.value
}

// Examine returns every place that seems to hold a credential, in order.
func (subject Subject) Examine(detector *sensitive.Detector) []Place {
	var places []Place

	switch subject.Kind {
	case KindFile:
		places = subject.examineFile(detector)
	case KindPatch:
		places = subject.examinePatch(detector)
	case KindVariable:
		places = subject.examineVariable(detector)
	case KindWorkload:
		places = subject.examineWorkload(detector)
	}

	counts := map[string]int{}

	for index := range places {
		place := &places[index]
		spot := strings.Join([]string{
			place.Path, strings.Join(place.Key, "\x01"), strconv.Itoa(place.Line),
		}, "\x00")

		counts[spot]++

		place.ID = identify(place.Path, place.Key, place.Line, counts[spot])
	}

	return places
}

// identify names a place. Count tells apart what shares a key and a line.
func identify(path string, key []string, line int, count int) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{
		path, strings.Join(key, "\x01"), strconv.Itoa(line), strconv.Itoa(count),
	}, "\x00")))

	return hex.EncodeToString(sum[:8])
}

// IdentifyVariable returns the ID of the only place that a literal variable can have.
func IdentifyVariable(name string) string {
	return identify(string(KindVariable), strings.Split(name, "."), 0, 1)
}

func (subject Subject) examineFile(detector *sensitive.Detector) []Place {
	content := subject.Content

	if subject.Template && refersOnly(string(content)) {
		return nil
	}

	refers := subject.Template && len(resolve.Locate(content)) > 0
	report := detector.Inspect(subject.Path, content)

	// References may already stand for everything that the name of the file promises.
	if refers && report.Whole && report.Findings[0].Kind == sensitive.KindFile {
		report = detector.Read(subject.Path, content)
	}

	places := make([]Place, len(report.Findings))

	for index, finding := range report.Findings {
		place := Place{Finding: finding, Path: subject.Path}

		if finding.Start >= 0 && finding.Reference != "" {
			place.value = string(content[finding.Start:finding.End])
			place.Extractable = storable(place.value) && (!subject.Template || constant(place.value))
		} else {
			place.value = string(content)
			place.Whole = true
			place.Extractable = storable(place.value) && !refers

			// A rule may have chosen a name.
			if place.Reference == "" {
				place.Reference = sensitive.VariableName(subject.Path, nil)
			}
		}

		places[index] = place
	}

	return places
}

func (subject Subject) examinePatch(detector *sensitive.Detector) []Place {
	var places []Place

	parsed, err := patch.ParsePatch(subject.Content)

	// Whoever stores a patch has already refused one that cannot be read.
	if err != nil {
		return nil
	}

	// Extraction makes a template of the patch. Whether such text in it is a reference already depends on the file that
	// it is applied to, so only somebody who says that the patch is a template can tell.
	ambiguous := !subject.Template && !constant(string(subject.Content))

	for index, operation := range parsed.Operations {
		key := make([]string, len(operation.Path))

		for position, segment := range operation.Path {
			key[position] = segment.Key

			// The fields that select an item could themselves be sensitive, and names are made of the key.
			if segment.Match != nil {
				key[position] = "item"
			}
		}

		found := subject.examineDocument(detector, key, operation.Value)

		// An expectation that accompanies a finding shares its fate. Any other can only be allowed.
		if len(found) == 0 {
			found = subject.examineDocument(detector, key, operation.Expect)

			for position := range found {
				found[position].Extractable = false
			}
		}

		for _, place := range found {
			place.operation = index
			place.Extractable = place.Extractable && !ambiguous && survives(subject.Path, place.value)
			places = append(places, place)
		}
	}

	return places
}

// examineDocument judges a JSON value beneath a key. The ranges of its findings lie in that value.
func (subject Subject) examineDocument(detector *sensitive.Detector, key []string, value json.RawMessage) []Place {
	if len(value) == 0 {
		return nil
	}

	// What does not parse is judged as a whole and has no ranges.
	scalars, _ := patch.ListScalars(patch.FormatJSON, value)

	var places []Place

	for _, finding := range detector.Value(subject.Path, key, value) {
		place := Place{Finding: finding, Path: subject.Path, value: string(value)}
		inner := finding.Key[len(key):]

		position := slices.IndexFunc(scalars, func(scalar patch.Scalar) bool {
			return slices.Equal(scalar.Path, inner)
		})

		if position >= 0 {
			scalar := scalars[position]

			if refersOnly(scalar.Text) {
				continue
			}

			place.value = scalar.Text
			place.Start, place.End = scalar.Start, scalar.End
			place.Extractable = !scalar.Plain && scalar.Start >= 0 && storable(scalar.Text) && constant(scalar.Text)
		}

		places = append(places, place)
	}

	return places
}

func (subject Subject) examineVariable(detector *sensitive.Detector) []Place {
	var places []Place

	literal := string(subject.Content)
	named := string(KindVariable)

	for _, finding := range detector.Value(named, strings.Split(subject.Path, "."), literal) {
		// The variable keeps its name and refers to the secret.
		finding.Reference = subject.Path
		places = append(places, Place{
			Finding: finding, Path: named, value: literal, Extractable: storable(literal), Whole: true,
		})
	}

	return places
}

// examineWorkload covers every property, but only the environment of an application can refer to variables.
func (subject Subject) examineWorkload(detector *sensitive.Detector) []Place {
	document := Subject{Kind: KindWorkload, Path: string(KindWorkload)}
	places := document.examineDocument(detector, nil, subject.Content)

	for index := range places {
		place := &places[index]
		place.Extractable = place.Extractable && len(place.Key) == 2 && place.Key[0] == environmentField
	}

	return places
}

// Replace puts references in place of the values. Names holds the variable for each place by its ID. The content of a
// file or patch is a template afterwards.
func (subject Subject) Replace(places []Place, names map[string]string) ([]byte, error) {
	if index := slices.IndexFunc(places, func(place Place) bool { return place.Whole }); index >= 0 {
		return refer(names[places[index].ID]), nil
	}

	if subject.Kind != KindPatch {
		return subject.splice(subject.Content, places, names), nil
	}

	parsed, err := patch.ParsePatch(subject.Content)

	if err != nil {
		return nil, fmt.Errorf("read patch: %w", err)
	}

	for index := range parsed.Operations {
		operation := &parsed.Operations[index]

		held := slices.DeleteFunc(slices.Clone(places), func(place Place) bool {
			return place.operation != index
		})

		if len(held) == 0 {
			continue
		}

		// The expected value would repeat a credential, usually the one that is being replaced.
		operation.Value = subject.splice(operation.Value, held, names)
		operation.Expect = nil
	}

	encoded, err := json.Marshal(parsed)

	if err != nil {
		return nil, fmt.Errorf("encode patch: %w", err)
	}

	return encoded, nil
}

func (subject Subject) splice(content []byte, places []Place, names map[string]string) []byte {
	keep := func(text []byte) []byte {
		if subject.Kind == KindFile && !subject.Template {
			return resolve.Escape(text)
		}

		return text
	}

	ordered := slices.Clone(places)

	slices.SortFunc(ordered, func(first Place, second Place) int { return first.Start - second.Start })

	output := make([]byte, 0, len(content))
	cursor := 0

	for _, place := range ordered {
		output = append(output, keep(content[cursor:place.Start])...)
		output = append(output, refer(names[place.ID])...)
		cursor = place.End
	}

	return append(output, keep(content[cursor:])...)
}

func refer(name string) []byte {
	return []byte("${" + name + "}")
}

// storable reports whether a secret can hold the value.
func storable(value string) bool {
	return value != "" && utf8.ValidString(value) && !strings.ContainsRune(value, 0) &&
		utf8.RuneCountInString(value) <= secretLimit
}

// constant is false for text in which something is replaced. The value of a secret is used exactly as it is.
func constant(text string) bool {
	return len(resolve.Locate([]byte(text))) == 0
}

// refersOnly reports whether nothing but references is left to protect.
func refersOnly(text string) bool {
	content := []byte(text)
	remainder := make([]byte, 0, len(content))
	cursor := 0

	for _, reference := range resolve.Scan(content) {
		remainder = append(remainder, content[cursor:reference.Start]...)
		cursor = reference.End
	}

	return cursor > 0 && len(bytes.TrimSpace(append(remainder, content[cursor:]...))) == 0
}

// survives reports whether a file of this format still reads the same value when it replaces a reference in text that
// a patch has written. The format quotes the reference, and knows nothing of the value.
func survives(name string, value string) bool {
	const probe = "probe"

	samples := map[patch.Format]string{
		patch.FormatYAML:       probe + ": text\n",
		patch.FormatJSON:       `{"` + probe + `": "text"}`,
		patch.FormatTOML:       probe + " = \"text\"\n",
		patch.FormatProperties: probe + "=text\n",
	}

	if strings.ContainsFunc(value, func(letter rune) bool {
		return unicode.IsControl(letter) || strings.ContainsRune("\"'\\", letter)
	}) {
		return false
	}

	format, err := patch.DetectFormat(name)

	if err != nil {
		return false
	}

	written, err := patch.ApplyPatch(format, []byte(samples[format]), patch.Patch{Operations: []patch.Operation{{
		Action: patch.ActionSet,
		Path:   []patch.Segment{{Key: probe}},
		Value:  json.RawMessage(`"` + string(refer(probe)) + `"`),
	}}})

	if err != nil {
		return false
	}

	rendered, err := resolve.Substitute(written, map[string]string{probe: value})

	if err != nil {
		return false
	}

	scalars, err := patch.ListScalars(format, rendered)

	return err == nil && len(scalars) == 1 && scalars[0].Text == value && !scalars[0].Plain
}
