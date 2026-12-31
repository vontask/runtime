package capture

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/vontask/runtime/internal/patch"
	"github.com/vontask/runtime/internal/protocol"
)

// compareValues compares a structured file key by key. When the change cannot be a patch of the template, for example
// because the template is only valid once its values are in place, the file is compared line by line instead.
func (current *comparison) compareValues(
	format patch.Format,
	live []byte,
	rules []protocol.Volatile,
) (Result, error) {
	live = patch.TrimMark(live)
	before, err := patch.ReadDocument(format, current.source.Rendered)

	if err != nil {
		current.result.Unmatched = rules

		return current.compareLines(live)
	}

	after, err := patch.ReadDocument(format, live)

	if err != nil {
		return current.withhold(Malformed), nil //nolint:nilerr // The reason stands in for the error.
	}

	for _, rule := range rules {
		former := before.Omit(rule.Key)
		latter := after.Omit(rule.Key)

		if !former && !latter {
			current.result.Unmatched = append(current.result.Unmatched, rule)
		}
	}

	changes, err := before.Derive(after)

	if err != nil {
		return current.compareLines(live)
	}

	if len(changes.Operations) == 0 {
		return Result{Unmatched: current.result.Unmatched}, nil
	}

	// A template that cannot be read leaves the values themselves as evidence, and the lines afterwards.
	template, err := patch.ReadDocument(format, current.source.Template)

	if err != nil {
		template = nil
	}

	var kept []patch.Operation

	for _, operation := range changes.Operations {
		key := nameKeys(operation.Path)
		reason := current.judge(before, template, key, operation)

		if reason == "" {
			kept = append(kept, operation)

			continue
		}

		current.result.Withheld = append(current.result.Withheld, protocol.Withholding{
			Reason: reason,
			Key:    current.detector.trim(key),
		})
	}

	if len(kept) == 0 {
		current.result.Form = protocol.FormWithheld

		return current.result, nil
	}

	target, err := apply(format, current.source.Rendered, kept)

	if err != nil {
		return current.compareLines(live)
	}

	if template != nil {
		encoded, err := current.encode(format, template, target, kept)

		if err == nil && len(encoded) > patch.MaxSize {
			return current.withhold(TooLarge), nil
		}

		if err == nil && encoded != nil {
			current.result.Form = protocol.FormPatch
			current.result.Patch = encoded

			return current.result, nil
		}
	}

	return current.compareLines(target)
}

// judge returns why an operation must stay on the machine, or nothing.
func (current *comparison) judge(
	before *patch.Document,
	template *patch.Document,
	key []string,
	operation patch.Operation,
) string {
	if !operation.Absent {
		former, _ := before.Find(key)

		if current.detector.inDocument(former) || slices.ContainsFunc(key, current.detector.inValue) {
			return SecretChanged
		}

		if template != nil && current.holdsSecret(template, key) {
			return SecretChanged
		}
	}

	if slices.ContainsFunc(key, current.detector.inValue) || current.detector.inEncoded(operation.Value) {
		return SecretPresent
	}

	return ""
}

// holdsSecret reports whether a secret reference stands at or beneath a key of the template. If the key itself came from
// a value, the nearest mapping that the template does have answers for it.
func (current *comparison) holdsSecret(template *patch.Document, key []string) bool {
	holder, _ := template.Find(key)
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

// encode writes operations in terms of the template. It returns nothing unless rendering the patched template gives
// exactly the values of target.
func (current *comparison) encode(
	format patch.Format,
	template *patch.Document,
	target []byte,
	operations []patch.Operation,
) (json.RawMessage, error) {
	restored := make([]patch.Operation, 0, len(operations))

	for _, operation := range operations {
		names := nameKeys(operation.Path)

		operation.Path = make([]patch.Segment, 0, len(names))

		for index, name := range names {
			names[index] = string(current.source.escape([]byte(name)))
			operation.Path = append(operation.Path, patch.Segment{Key: names[index]})
		}

		// In JSON text, a reference can only be part of a string, and none of its letters is ever escaped there.
		if operation.Value != nil {
			operation.Value = current.source.escape(operation.Value)
		}

		operation.Expect = nil

		if former, reached := template.Find(names); !operation.Absent && reached == len(names) {
			operation.Expect = former.Encode()
		}

		// Text of the template that merely equals a secret is not worth the expectation.
		if current.detector.inEncoded(operation.Expect) {
			operation.Expect = nil
		}

		restored = append(restored, operation)
	}

	content, err := apply(format, current.source.Template, restored)

	if err != nil {
		return nil, err
	}

	content, err = current.source.render(content)

	if err != nil {
		return nil, err
	}

	result, err := patch.ReadDocument(format, content)

	if err != nil {
		return nil, err
	}

	wanted, err := patch.ReadDocument(format, target)

	if err != nil || !result.Equals(wanted) {
		return nil, err
	}

	return json.Marshal(patch.Patch{Operations: restored})
}

// apply ignores what the operations expect, because omitted keys are missing from it.
func apply(format patch.Format, content []byte, operations []patch.Operation) ([]byte, error) {
	plain := slices.Clone(operations)

	for index := range plain {
		plain[index].Expect = nil
	}

	return patch.ApplyPatch(format, content, patch.Patch{Operations: plain})
}

func nameKeys(path []patch.Segment) []string {
	names := make([]string, 0, len(path))

	for _, segment := range path {
		names = append(names, segment.Key)
	}

	return names
}
