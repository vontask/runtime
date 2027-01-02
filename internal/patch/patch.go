package patch

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Action is what an operation does at its path.
type Action string

const (
	ActionSet Action = "set"

	ActionRemove Action = "remove"

	ActionAppend Action = "append"
)

// Patch is an ordered list of operations. Its JSON form is an object with one key named operations.
type Patch struct {
	Operations []Operation `json:"operations"`
}

// Operation changes one path. An empty path selects the whole document, which cannot be removed.
type Operation struct {
	Action Action `json:"op"`

	Path []Segment `json:"path"`

	// Value is required for set and append.
	Value json.RawMessage `json:"value,omitempty"`

	// Expect is the value the operation was authored against. JSON null expects a null value, not an absent one.
	Expect json.RawMessage `json:"expect,omitempty"`

	// Absent requires that no value exists. It cannot accompany Expect.
	Absent bool `json:"expectAbsent,omitempty"`
}

// Segment selects a mapping key, or a list item when Match is not nil.
type Segment struct {
	Key string

	Match map[string]json.RawMessage
}

func (segment Segment) MarshalJSON() ([]byte, error) {
	if segment.Match == nil {
		return json.Marshal(segment.Key)
	}

	return json.Marshal(map[string]any{"match": segment.Match})
}

func (segment *Segment) UnmarshalJSON(content []byte) error {
	value, err := decodeJSON(content)

	if err != nil {
		return patchError(nil, "a path segment is not valid JSON")
	}

	decoded, err := readSegment(value, nil)

	if err != nil {
		return err
	}

	*segment = decoded

	return nil
}

func (patch *Patch) UnmarshalJSON(content []byte) error {
	decoded, err := ParsePatch(content)

	if err != nil {
		return err
	}

	*patch = decoded

	return nil
}

// ParsePatch rejects unknown fields, duplicate keys, and operations that could never apply.
func ParsePatch(content []byte) (Patch, error) {
	if len(content) > MaxSize {
		return Patch{}, newError(CodeSize, nil, "the override exceeds 1 MiB")
	}

	root, err := decodeJSON(content)

	var failure *Error

	if errors.As(err, &failure) && failure.Code == CodeDocument {
		return Patch{}, &Error{Code: CodePatch, Line: failure.Line, Reason: failure.Reason}
	}

	if err != nil {
		return Patch{}, err
	}

	if root.kind != kindMapping {
		return Patch{}, patchError(nil, "an override must be an object")
	}

	if err := checkNames(root, nil, "operations"); err != nil {
		return Patch{}, err
	}

	operations := root.lookup("operations")

	if operations == nil || operations.kind != kindList {
		return Patch{}, patchError(nil, "an override needs a list of operations")
	}

	patch := Patch{Operations: make([]Operation, 0, len(operations.items))}

	for index, item := range operations.items {
		operation, err := readOperation(item, []string{fmt.Sprintf("operations[%d]", index)})

		if err != nil {
			return Patch{}, err
		}

		patch.Operations = append(patch.Operations, operation)
	}

	if _, err := compilePatch(patch); err != nil {
		return Patch{}, err
	}

	return patch, nil
}

func patchError(path []string, reason string) error {
	return newError(CodePatch, path, reason)
}

func checkNames(value *node, path []string, allowed ...string) error {
	for _, field := range value.present() {
		if !slices.Contains(allowed, field.name) {
			return patchError(extendPath(path, keyPart(field.name)), "unknown field")
		}
	}

	return nil
}

func readOperation(value *node, path []string) (Operation, error) {
	if value.kind != kindMapping {
		return Operation{}, patchError(path, "an operation must be an object")
	}

	if err := checkNames(value, path, "op", "path", "value", "expect", "expectAbsent"); err != nil {
		return Operation{}, err
	}

	action := value.lookup("op")
	segments := value.lookup("path")

	if action == nil || action.kind != kindString {
		return Operation{}, patchError(path, "op must be a string")
	}

	if segments == nil || segments.kind != kindList {
		return Operation{}, patchError(path, "path must be a list")
	}

	operation := Operation{Action: Action(action.text), Path: make([]Segment, 0, len(segments.items))}

	for _, item := range segments.items {
		segment, err := readSegment(item, path)

		if err != nil {
			return Operation{}, err
		}

		operation.Path = append(operation.Path, segment)
	}

	operation.Value = readRaw(value.lookup("value"))
	operation.Expect = readRaw(value.lookup("expect"))

	if absent := value.lookup("expectAbsent"); absent != nil {
		if absent.kind != kindBool {
			return Operation{}, patchError(path, "expectAbsent must be true or false")
		}

		operation.Absent = absent.text == "true"
	}

	return operation, nil
}

func readRaw(value *node) json.RawMessage {
	if value == nil {
		return nil
	}

	var writer jsonWriter

	writer.write(value, 0)

	return writer.output.Bytes()
}

func readSegment(value *node, path []string) (Segment, error) {
	if value.kind == kindString {
		return Segment{Key: value.text}, nil
	}

	if value.kind != kindMapping {
		return Segment{}, patchError(path, "a path segment must be a key or a match; list positions are not supported")
	}

	if err := checkNames(value, path, "match"); err != nil {
		return Segment{}, err
	}

	match := value.lookup("match")

	if match == nil || match.kind != kindMapping || len(match.index) == 0 {
		return Segment{}, patchError(path, "match must name at least one field")
	}

	segment := Segment{Match: make(map[string]json.RawMessage, len(match.index))}

	for _, field := range match.present() {
		segment.Match[field.name] = readRaw(field.value)
	}

	return segment, nil
}

// command is a validated operation with its JSON values parsed.
type command struct {
	action Action

	steps []step

	// path holds the readable form of each step for errors.
	path []string

	value *node

	expect *node

	absent bool
}

type step struct {
	key string

	match *node
}

func compilePatch(patch Patch) ([]command, error) {
	if len(patch.Operations) > MaxOperations {
		return nil, newError(CodeSize, nil, "the override has more than 10,000 operations")
	}

	commands := make([]command, 0, len(patch.Operations))

	for index, operation := range patch.Operations {
		compiled, err := compileOperation(operation, []string{fmt.Sprintf("operations[%d]", index)})

		if err != nil {
			return nil, err
		}

		commands = append(commands, compiled)
	}

	return commands, nil
}

func compileOperation(operation Operation, place []string) (command, error) {
	compiled := command{action: operation.Action, absent: operation.Absent}

	switch operation.Action {
	case ActionSet, ActionAppend:
		if operation.Value == nil {
			return compiled, patchError(place, "the operation needs a value")
		}
	case ActionRemove:
		if operation.Value != nil {
			return compiled, patchError(place, "remove takes no value")
		}

		if len(operation.Path) == 0 {
			return compiled, patchError(place, "the whole document cannot be removed")
		}
	default:
		return compiled, patchError(place, "op must be set, remove, or append")
	}

	if operation.Absent && operation.Expect != nil {
		return compiled, patchError(place, "expect and expectAbsent cannot be combined")
	}

	if len(operation.Path) >= MaxDepth {
		return compiled, newError(CodeSize, place, "the path has too many segments")
	}

	for _, segment := range operation.Path {
		step, part, err := compileSegment(segment, place)

		if err != nil {
			return compiled, err
		}

		compiled.steps = append(compiled.steps, step)
		compiled.path = append(compiled.path, part)
	}

	var err error

	compiled.value, err = compileValue(operation.Value, place)

	if err != nil {
		return compiled, err
	}

	compiled.expect, err = compileValue(operation.Expect, place)

	return compiled, err
}

func compileSegment(segment Segment, place []string) (step, string, error) {
	if segment.Match == nil {
		return step{key: segment.Key}, keyPart(segment.Key), nil
	}

	if len(segment.Match) == 0 {
		return step{}, "", patchError(place, "match must name at least one field")
	}

	names := slices.Sorted(maps.Keys(segment.Match))
	match := newMapping()

	for index, name := range names {
		value, err := compileValue(segment.Match[name], place)

		if err != nil {
			return step{}, "", err
		}

		if value == nil {
			return step{}, "", patchError(place, "a matched field needs a value")
		}

		match.assign(name, value)

		names[index] = keyPart(name)
	}

	return step{match: match}, "[" + strings.Join(names, ",") + "]", nil
}

func compileValue(raw json.RawMessage, place []string) (*node, error) {
	if raw == nil {
		return nil, nil
	}

	if len(raw) > MaxSize {
		return nil, newError(CodeSize, place, "the value exceeds 1 MiB")
	}

	value, err := decodeJSON(raw)

	if err != nil {
		return nil, patchError(place, "a value is not valid JSON")
	}

	return value, nil
}
