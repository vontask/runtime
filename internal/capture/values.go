package capture

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/vontask/runtime/internal/patch"
	"github.com/vontask/runtime/internal/protocol"
)

// compareValues compares a structured file key by key.
func (current *comparison) compareValues(
	format patch.Format,
	live []byte,
	rules []protocol.Volatile,
) (Result, error) {
	live = patch.TrimMark(live)
	before, err := patch.ReadDocument(format, current.source.Rendered)

	if err != nil {
		current.result.Unmatched = rules

		return current.refuse(live)
	}

	after, err := patch.ReadDocument(format, live)

	var failure *patch.Error

	if errors.As(err, &failure) {
		if failure.Malformed {
			return current.withhold(Malformed), nil
		}

		return current.refuse(live)
	}

	if err != nil {
		return Result{}, err
	}

	omitted := false

	for _, rule := range rules {
		former := before.Omit(rule.Key)
		latter := after.Omit(rule.Key)

		omitted = omitted || former || latter

		if !former && !latter {
			current.result.Unmatched = append(current.result.Unmatched, rule)
		}
	}

	changes, err := before.Derive(after)

	if err != nil {
		return current.refuse(live)
	}

	if len(changes.Operations) == 0 {
		return Result{Unmatched: current.result.Unmatched}, nil
	}

	// The template may be valid only once its values are in place.
	template, err := patch.ReadDocument(format, current.source.Template)

	if err != nil {
		template = nil
	}

	var kept, restored []patch.Operation

	for _, operation := range changes.Operations {
		place := current.follow(before, template, operation.Path)
		reason := current.judge(place, operation)

		if reason == "" {
			kept = append(kept, operation)
			restored = append(restored, current.restate(place, operation))

			continue
		}

		current.result.Withheld = append(current.result.Withheld, protocol.Withholding{
			Reason: reason,
			Key:    current.detector.trim(place.key),
		})
	}

	if len(kept) == 0 {
		current.result.Form = protocol.FormWithheld

		return current.result, nil
	}

	// The live file has the formatting and comments, but only the baseline can stand in for what must stay behind.
	if current.whole && !omitted && len(current.result.Withheld) == 0 {
		return current.compareLines(live)
	}

	target, err := apply(format, current.source.Rendered, kept)

	if err != nil {
		return current.refuse(live)
	}

	if current.whole {
		return current.compareLines(target)
	}

	encoded, exact := current.encode(format, target, restored)

	if !exact {
		return current.withhold(Unsupported), nil
	}

	if len(encoded) > patch.MaxSize {
		return current.withhold(TooLarge), nil
	}

	current.result.Form = protocol.FormPatch
	current.result.Patch = encoded

	return current.result, nil
}

// refuse answers for a change that no patch can express.
func (current *comparison) refuse(live []byte) (Result, error) {
	if current.whole || bytes.Equal(live, current.source.Rendered) {
		return current.compareLines(live)
	}

	return current.withhold(Unsupported), nil
}

// place is the target of an operation in the baseline and in its template.
type place struct {
	// former is nil when the baseline has nothing there.
	former *patch.Document

	// holder is the deepest value of the template on the way, or nil when the template cannot be read. If reached is
	// true, it stands at the target itself.
	holder *patch.Document

	reached bool

	// path selects the same place in the template.
	path []patch.Segment

	// key names the place for people.
	key []string
}

// follow walks both documents at once. An item of a list is found by its position in the template, because its identity
// may be a reference there.
func (current *comparison) follow(before, template *patch.Document, path []patch.Segment) place {
	found := place{former: before, holder: template, reached: template != nil, path: []patch.Segment{}}

	for _, segment := range path {
		position := 0

		if found.former != nil {
			found.former, position = found.former.Step(segment)
		}

		if segment.Match == nil {
			found.key = append(found.key, segment.Key)

			segment.Key = string(current.source.escape([]byte(segment.Key)))
		} else {
			for _, value := range segment.Match {
				found.key = append(found.key, readIdentity(value))
			}

			segment.Match = current.restore(found, segment.Match, position)
		}

		found.path = append(found.path, segment)

		if !found.reached {
			continue
		}

		if next, _ := found.holder.Step(segment); next == nil {
			found.reached = false
		} else {
			found.holder = next
		}
	}

	return found
}

// restore returns the identity that an item has in the template.
func (current *comparison) restore(
	list place,
	match map[string]json.RawMessage,
	position int,
) map[string]json.RawMessage {
	restored := maps.Clone(match)

	var item *patch.Document

	if list.reached {
		item = list.holder.Item(position)
	}

	for name, value := range match {
		restored[name] = current.source.escape(value)

		if item == nil {
			continue
		}

		if field, _ := item.Step(patch.Segment{Key: name}); field != nil {
			restored[name] = field.Encode()
		}
	}

	return restored
}

// readIdentity returns the text of a string, and any other value as JSON.
func readIdentity(value json.RawMessage) string {
	var text string

	if json.Unmarshal(value, &text) != nil {
		return string(value)
	}

	return text
}

// judge returns why an operation must stay on the machine, or nothing.
func (current *comparison) judge(place place, operation patch.Operation) string {
	exposed := slices.ContainsFunc(place.key, current.detector.inValue)

	// An appended item replaces nothing, so it does not matter what the list holds already.
	if place.former != nil && operation.Action != patch.ActionAppend {
		if exposed || current.detector.inDocument(place.former) || current.holdsSecret(place.holder) {
			return SecretChanged
		}
	}

	if exposed || current.detector.inEncoded(operation.Value) {
		return SecretPresent
	}

	return ""
}

// holdsSecret reports whether a secret reference stands in a value of the template. If a key came from a value itself,
// the nearest mapping that the template does have answers for it.
func (current *comparison) holdsSecret(holder *patch.Document) bool {
	if holder == nil {
		return false
	}

	found := false

	holder.Visit(func(text string) {
		if found || !strings.Contains(text, "${") {
			return
		}

		found = slices.ContainsFunc(current.source.Spans, func(span Span) bool {
			return span.Secret && strings.Contains(text, "${"+span.Name+"}")
		})
	})

	return found
}

// restate writes an operation in terms of the template.
func (current *comparison) restate(place place, operation patch.Operation) patch.Operation {
	operation.Path = place.path
	operation.Expect = nil

	// In JSON text, a reference can only be part of a string, and none of its letters is ever escaped there.
	if operation.Value != nil {
		operation.Value = current.source.escape(operation.Value)
	}

	if !place.reached || operation.Absent || operation.Action == patch.ActionAppend {
		return operation
	}

	// Text of the template that merely equals a secret is not worth the expectation.
	if former := place.holder.Encode(); !current.detector.inEncoded(former) {
		operation.Expect = former
	}

	return operation
}

// encode reports whether rendering the patched template gives exactly the values of target.
func (current *comparison) encode(
	format patch.Format,
	target []byte,
	operations []patch.Operation,
) (json.RawMessage, bool) {
	changes := patch.Patch{Operations: operations}
	content, err := patch.ApplyPatch(format, current.source.Template, changes)

	if err != nil {
		return nil, false
	}

	content, err = current.source.render(content)

	if err != nil {
		return nil, false
	}

	result, err := patch.ReadDocument(format, content)

	if err != nil {
		return nil, false
	}

	wanted, err := patch.ReadDocument(format, target)

	if err != nil || !result.Equals(wanted) {
		return nil, false
	}

	encoded, err := json.Marshal(changes)

	return encoded, err == nil
}

// apply ignores what the operations expect, because omitted keys are missing from it.
func apply(format patch.Format, content []byte, operations []patch.Operation) ([]byte, error) {
	plain := slices.Clone(operations)

	for index := range plain {
		plain[index].Expect = nil
	}

	return patch.ApplyPatch(format, content, patch.Patch{Operations: plain})
}
