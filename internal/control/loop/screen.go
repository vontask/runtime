package loop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/patch"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/sensitive"
)

// screen looks for credentials that an agent did not recognise, for example because it is older or its rules are.
type screen struct {
	detector *sensitive.Detector

	path string

	// known is the released source. What it already holds in plain text gains nothing from being withheld.
	known []byte

	findings []protocol.Finding
}

// screenChange puts references in the place of credentials before a change is stored. If one cannot be separated from
// the rest, nothing of the content is kept.
func (handler *Handler) screenChange(
	ctx context.Context,
	tx pgx.Tx,
	report report,
	file release.File,
	row *change,
) error {
	if row.Form != generated.LoopFormPatch && row.Form != generated.LoopFormContent {
		return nil
	}

	known, err := configuration.ReadBlob(ctx, tx, row.Workspace, file.Digest)

	var refused *fault.Error

	if err != nil && !errors.As(err, &refused) {
		return err
	}

	screen := screen{detector: report.detector, path: row.Path, known: known}
	separable := false

	if row.Form == generated.LoopFormPatch {
		row.Patch, separable = screen.maskPatch(row.Patch)
	} else {
		row.Content, separable = screen.maskContent(row.Content)
	}

	row.Findings = append(row.Findings, screen.findings...)

	if !separable {
		row.withhold("credential")
	}

	return nil
}

func (screen *screen) maskContent(content []byte) ([]byte, bool) {
	report := screen.detector.Inspect(screen.path, content)

	if report.Whole {
		for _, finding := range report.Findings {
			screen.findings = append(screen.findings, finding.Finding)
		}

		return nil, false
	}

	masked := make([]byte, 0, len(content))
	cursor := 0

	for _, finding := range report.Findings {
		if finding.Start < cursor || finding.End > len(content) {
			return nil, false
		}

		if bytes.Contains(screen.known, content[finding.Start:finding.End]) {
			continue
		}

		masked = append(masked, content[cursor:finding.Start]...)
		masked = append(masked, "${"+finding.Reference+"}"...)
		cursor = finding.End

		screen.findings = append(screen.findings, finding.Finding)
	}

	if cursor == 0 {
		return content, true
	}

	masked = append(masked, content[cursor:]...)

	// A reference in the place of a number can break the document, which could then not be used in part.
	if format, err := patch.DetectFormat(screen.path); err == nil {
		if _, err := patch.ListScalars(format, masked); err != nil {
			return nil, false
		}
	}

	return masked, true
}

func (screen *screen) maskPatch(encoded []byte) ([]byte, bool) {
	parsed, err := patch.ParsePatch(encoded)

	if err != nil {
		return nil, false
	}

	for index := range parsed.Operations {
		operation := &parsed.Operations[index]
		key := []string{}

		for _, segment := range operation.Path {
			name, separable := screen.nameSegment(segment, key)

			if !separable {
				return nil, false
			}

			key = append(key, name)
		}

		if len(operation.Value) == 0 {
			continue
		}

		value, separable := screen.maskValue(operation.Value, key)

		if !separable {
			return nil, false
		}

		operation.Value = value
	}

	return encode(parsed), true
}

// nameSegment returns the key that a segment stands for. An item of a list appears as the value that identifies it,
// which must not be a credential either.
func (screen *screen) nameSegment(segment patch.Segment, parent []string) (string, bool) {
	name := segment.Key

	for field, encoded := range segment.Match {
		place := append(slices.Clone(parent), field)

		for _, finding := range screen.detector.Value(screen.path, place, encoded) {
			if !screen.publishes(encoded) {
				screen.findings = append(screen.findings, finding.Finding)

				return "", false
			}
		}

		if json.Unmarshal(encoded, &name) != nil {
			name = string(encoded)
		}
	}

	return name, true
}

func (screen *screen) maskValue(encoded []byte, key []string) ([]byte, bool) {
	var value any

	decoder := json.NewDecoder(bytes.NewReader(encoded))

	decoder.UseNumber()

	if err := decoder.Decode(&value); err != nil {
		return nil, false
	}

	masked := false

	for _, finding := range screen.detector.Value(screen.path, key, value) {
		// The name of a key can be a credential itself.
		if len(finding.Key) < len(key) {
			screen.findings = append(screen.findings, finding.Finding)

			return nil, false
		}

		place := finding.Key[len(key):]

		if screen.publishes(encode(selectValue(value, place))) {
			continue
		}

		masked = true
		value = replaceValue(value, place, "${"+finding.Reference+"}")
		screen.findings = append(screen.findings, finding.Finding)
	}

	if !masked {
		return encoded, true
	}

	return encode(value), true
}

// publishes reports whether the released source holds a scalar in plain text already.
func (screen *screen) publishes(encoded []byte) bool {
	var content string

	if json.Unmarshal(encoded, &content) != nil {
		content = string(encoded)
	}

	return content != "" && bytes.Contains(screen.known, []byte(content))
}

func selectValue(value any, place []string) any {
	for _, name := range place {
		switch holder := value.(type) {
		case map[string]any:
			value = holder[name]
		case []any:
			index, err := strconv.Atoi(name)

			if err != nil || index < 0 || index >= len(holder) {
				return nil
			}

			value = holder[index]
		default:
			return nil
		}
	}

	return value
}

// replaceValue puts text at a place that selectValue can find, and returns the changed value.
func replaceValue(value any, place []string, content string) any {
	if len(place) == 0 {
		return content
	}

	switch holder := value.(type) {
	case map[string]any:
		holder[place[0]] = replaceValue(holder[place[0]], place[1:], content)
	case []any:
		if index, err := strconv.Atoi(place[0]); err == nil && index >= 0 && index < len(holder) {
			holder[index] = replaceValue(holder[index], place[1:], content)
		}
	}

	return value
}
