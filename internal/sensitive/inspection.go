package sensitive

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/vontask/runtime/internal/patch"
)

// repeated is the length from which the same text elsewhere in a file is the same credential and not a coincidence.
const repeated = 8

// inspection collects the findings of one file.
type inspection struct {
	detector *Detector

	path string

	content []byte

	scalars []patch.Scalar

	findings []Finding
}

func (inspection *inspection) examine() {
	if !utf8.Valid(inspection.content) {
		// Nothing can be separated from text in an unknown encoding.
		if evidence := proveFormat(string(inspection.content)); evidence.confidence != "" {
			inspection.add(nil, nil, evidence, -1, -1)
		}

		return
	}

	name := inspection.path

	if endsWith(strings.ToLower(name), exampleEndings) {
		name = strings.TrimSuffix(name, path.Ext(name))
	}

	remainder := string(inspection.content)
	format, err := patch.DetectFormat(name)

	if err == nil {
		inspection.scalars, err = patch.ListScalars(format, inspection.content)
	}

	// What a parser refuses, an application may still read, so it is examined as ordinary text.
	if err == nil {
		inspection.judge(inspection.scalars)

		remainder = inspection.blank()
	}

	inspection.scan(remainder, err == nil)
	inspection.follow()
}

// blank hides the values that were judged, which leaves the comments and the keys.
func (inspection *inspection) blank() string {
	remainder := slices.Clone(inspection.content)

	for _, scalar := range inspection.scalars {
		for index := max(scalar.Start, 0); index < scalar.End; index++ {
			if remainder[index] != '\n' && remainder[index] != '\r' {
				remainder[index] = '*'
			}
		}
	}

	return string(remainder)
}

// judge examines the values of a structured document.
func (inspection *inspection) judge(scalars []patch.Scalar) {
	siblings := map[string]string{}

	// A list of variables gives the name of each one beside its value.
	for _, scalar := range scalars {
		last := len(scalar.Path) - 1

		if last >= 0 && slices.Contains([]string{"name", "key"}, strings.ToLower(scalar.Path[last])) {
			siblings[strings.Join(scalar.Path[:last], "\x00")] = scalar.Text
		}
	}

	for _, scalar := range scalars {
		inspection.judgeScalar(scalar, siblings)
	}
}

func (inspection *inspection) judgeScalar(scalar patch.Scalar, siblings map[string]string) {
	mapped := inspection.detector.maps(inspection.path, scalar.Path)
	text := strings.TrimSpace(scalar.Text)

	// A rule holds for every value but one that is no value at all.
	if text == "" || (!mapped && isPlaceholder(text)) || (mapped && reference.MatchString(text)) {
		return
	}

	names := surround(inspection.path, scalar.Path)

	if last := len(scalar.Path) - 1; last >= 0 && strings.EqualFold(scalar.Path[last], "value") {
		if name := siblings[strings.Join(scalar.Path[:last], "\x00")]; name != "" {
			names[len(names)-1] = name
		}
	}

	evidence := inspection.prove(names, scalar)

	inspection.add(scalar.Path, nil, evidence, scalar.Start, scalar.End)
}

func (inspection *inspection) prove(names []string, scalar patch.Scalar) proof {
	evidence := proveNamed(names, scalar.Text, scalar.Plain)

	if scalar.Plain {
		return evidence
	}

	// Messages describe passwords to people, and rarely hold any.
	if evidence.confidence == Likely && phrases.MatchString(inspection.path) &&
		!strings.ContainsAny(scalar.Text, "0123456789") {
		evidence.confidence = Possible

		if strings.ContainsAny(scalar.Text, " \t") {
			evidence = proof{}
		}
	}

	evidence = stronger(evidence, proveFormat(scalar.Text))

	if name, value, found := strings.Cut(scalar.Text, "="); found && isName(name) && !strings.HasPrefix(value, " ") {
		evidence = stronger(evidence, proveNamed([]string{name}, strings.Trim(value, `"'`), false))
	}

	if strings.Contains(scalar.Text, "\n") {
		evidence = stronger(evidence, inspection.proveNested(scalar.Text))
	}

	return stronger(evidence, proveRandom(names, scalar.Text))
}

// proveNested examines a file within a value.
func (inspection *inspection) proveNested(text string) proof {
	nested := newScanner("", text)
	evidence := proof{}

	nested.scan(func(place place) { evidence = stronger(evidence, place.proof) })

	return evidence
}

// add applies the rules and keeps what remains. A negative range means that the value cannot be separated.
func (inspection *inspection) add(key []string, label []string, evidence proof, start int, end int) {
	finding, protected := inspection.detector.decide(inspection.path, append(slices.Clone(key), label...), evidence)

	if !protected {
		return
	}

	finding.Key = slices.Clone(key)
	finding.label = label
	finding.Start, finding.End = start, end

	if start >= 0 {
		finding.Line = 1 + bytes.Count(inspection.content[:start], []byte("\n"))
	}

	// A name can be a credential itself, for example in a list of the tokens that are allowed.
	for _, name := range append(slices.Clone(key), label...) {
		if proveFormat(name).confidence != "" {
			finding.Key, finding.label = nil, nil
			finding.Reference = ""
			finding.Start, finding.End = -1, -1
		}
	}

	inspection.findings = append(inspection.findings, finding)
}

// scan examines text without structure, or what a structured document holds besides its values.
func (inspection *inspection) scan(text string, structured bool) {
	scanner := newScanner(inspection.path, text)

	scanner.structured = structured
	scanner.mapped = func(name string) bool { return inspection.detector.maps(inspection.path, []string{name}) }

	scanner.scan(func(place place) {
		count := len(inspection.findings)

		inspection.add(nil, place.label, place.proof, place.start, place.end)

		// The line still helps somebody to find a value whose end is unclear.
		if !place.clear && len(inspection.findings) > count {
			inspection.findings[count].Start, inspection.findings[count].End = -1, -1
		}
	})
}

// follow finds copies of the credentials elsewhere in the file, for example in a comment or beneath another name.
func (inspection *inspection) follow() {
	covered := make([]bool, len(inspection.content))
	cover := func(finding Finding) {
		for index := max(finding.Start, 0); index < finding.End; index++ {
			covered[index] = true
		}
	}

	for _, finding := range inspection.findings {
		cover(finding)
	}

	sought := map[string]bool{}

	for _, finding := range slices.Clone(inspection.findings) {
		if finding.Start < 0 || finding.Confidence == Possible || finding.End-finding.Start < repeated {
			continue
		}

		value := string(inspection.content[finding.Start:finding.End])

		if sought[value] || !looksIssued(value) {
			continue
		}

		sought[value] = true

		for offset := 0; ; offset += len(value) {
			found := bytes.Index(inspection.content[offset:], []byte(value))

			if found < 0 {
				break
			}

			offset += found

			if !covered[offset] || !covered[offset+len(value)-1] {
				copied := inspection.copy(finding, offset, offset+len(value))

				cover(copied)

				inspection.findings = append(inspection.findings, copied)
			}
		}
	}
}

// copy returns the finding for the same value at another place.
func (inspection *inspection) copy(finding Finding, start int, end int) Finding {
	copied := Finding{Finding: finding.Finding, Start: start, End: end, label: finding.label}

	if copied.label == nil && len(finding.Key) > 0 {
		copied.label = finding.Key[len(finding.Key)-1:]
	}

	copied.Key = nil
	copied.Reference = ""
	copied.Line = 1 + bytes.Count(inspection.content[:start], []byte("\n"))

	// A format with keys has one finding for each, which covers the whole value.
	for _, scalar := range inspection.scalars {
		if scalar.Start <= start && end <= scalar.End {
			copied.Key, copied.label = slices.Clone(scalar.Path), nil
			copied.Start, copied.End = scalar.Start, scalar.End
		}
	}

	return copied
}

// report joins findings that overlap and gives each one its reference.
func (inspection *inspection) report() Report {
	slices.SortStableFunc(inspection.findings, order)

	report := Report{}

	for _, finding := range inspection.findings {
		// A dollar sign before a reference would escape it.
		for finding.Start > 0 && inspection.content[finding.Start-1] == '$' {
			finding.Start--
		}

		last := len(report.Findings) - 1

		if last >= 0 && finding.Start >= 0 && finding.Start < report.Findings[last].End {
			join(&report.Findings[last], finding)

			continue
		}

		if finding.Start < 0 && inspection.content != nil {
			report.Whole = true
		}

		report.Findings = append(report.Findings, finding)
	}

	inspection.refer(report.Findings)

	return report
}

func join(finding *Finding, other Finding) {
	first := proof{kind: finding.Kind, confidence: finding.Confidence}
	joined := stronger(first, proof{kind: other.Kind, confidence: other.Confidence})

	finding.End = max(finding.End, other.End)
	finding.Kind, finding.Confidence = joined.kind, joined.confidence

	if finding.Reference == "" {
		finding.Reference = other.Reference
	}

	if finding.Key == nil {
		finding.Key = other.Key
	}

	if finding.label == nil {
		finding.label = other.label
	}
}

// refer names the variables. Two places never share one, because their values may differ or start to.
func (inspection *inspection) refer(findings []Finding) {
	used := map[string]int{}

	for index := range findings {
		finding := &findings[index]

		if finding.Start < 0 && inspection.content != nil {
			finding.Reference = ""

			continue
		}

		key := append(slices.Clone(finding.Key), finding.label...)

		if len(key) == 0 {
			key = []string{"credential"}
		}

		if finding.Reference == "" {
			finding.Reference = VariableName(inspection.path, key)
		}

		name := finding.Reference
		used[name]++

		if used[name] > 1 {
			finding.Reference = name + "-" + digest(inspection.path, key, used[name])
		}
	}
}

// flatten turns the value of a patch into scalars without places.
func flatten(value any, key []string) []patch.Scalar {
	scalar := patch.Scalar{Path: key, Start: -1, End: -1}

	switch value := value.(type) {
	case nil:
		return nil
	case json.RawMessage:
		var decoded any

		decoder := json.NewDecoder(bytes.NewReader(value))

		decoder.UseNumber()

		// Text that is not JSON is judged as it is.
		if decoder.Decode(&decoded) != nil {
			decoded = string(value)
		}

		return flatten(decoded, key)
	case map[string]any:
		var found []patch.Scalar

		for _, name := range slices.Sorted(maps.Keys(value)) {
			found = append(found, flatten(value[name], append(slices.Clone(key), name))...)
		}

		return found
	case []any:
		var found []patch.Scalar

		for index, item := range value {
			found = append(found, flatten(item, append(slices.Clone(key), strconv.Itoa(index)))...)
		}

		return found
	case string:
		scalar.Text = value
	default:
		scalar.Text = fmt.Sprint(value)
		scalar.Plain = true
	}

	return []patch.Scalar{scalar}
}
