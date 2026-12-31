package patch

import (
	"bytes"
	"encoding/json"
	"slices"
)

// maxPasses bounds how often AmendPatch corrects what an earlier pass left over. One correction suffices for a parent
// that disappeared together with its only operation.
const maxPasses = 4

// maxItems bounds the lists whose items are compared one by one. Longer ones change as whole values.
const maxItems = 1000

// identities are the fields that can identify an item of a list, best first.
var identities = []string{"id", "name", "key"}

// AmendPatch changes a patch so that it records an edit of the document, and nothing else.
//
// Inherited is the document that the patch applies to. The edit turned before into after. Before is normally what the
// patch leads to, and may differ from that where something above the patch decides. The result has an operation for a
// key that the edit touched only if the key now differs from the inherited document. Every operation for another key
// stays as it is, even one that repeats the inherited value. The result may be empty.
//
// CodeConflict means that something above the patch decides a touched key. CodeDocument and CodeValue mean that no
// operations can express the edit.
func AmendPatch(format Format, inherited []byte, existing Patch, before []byte, after []byte) (Patch, error) {
	base, err := parseDocument(format, inherited)

	if err != nil {
		return Patch{}, err
	}

	former, err := parseDocument(format, before)

	if err != nil {
		return Patch{}, err
	}

	latter, err := parseDocument(format, after)

	if err != nil {
		return Patch{}, err
	}

	amender, err := newAmender(base.tree(), existing)

	if err != nil {
		return Patch{}, err
	}

	present, err := amender.evaluate()

	if err != nil {
		return Patch{}, err
	}

	merger := merger{}
	wanted := merger.combine(former.tree(), present, latter.tree(), nil)

	if len(merger.conflicts) > 0 {
		return Patch{}, newError(CodeConflict, merger.conflicts[0].Path, "another layer decides this value")
	}

	for range maxPasses {
		if equalNodes(present, wanted) {
			break
		}

		if err := amender.amendValue(nil, present, wanted); err != nil {
			return Patch{}, err
		}

		present, err = amender.evaluate()

		if err != nil {
			return Patch{}, err
		}
	}

	amended := amender.patch()

	if len(amended.Operations) > MaxOperations {
		return Patch{}, newError(CodeSize, nil, "the patch has more than 10,000 operations")
	}

	result, err := ApplyPatch(format, inherited, amended)

	if err != nil {
		return Patch{}, err
	}

	written, err := parseDocument(format, result)

	if err != nil {
		return Patch{}, err
	}

	if !equalNodes(written.tree(), wanted) {
		return Patch{}, newError(CodeDocument, nil, "no operations can express the change")
	}

	return amended, nil
}

// SelectDecided returns before with only those parts of the edit that the patch already has an operation for. They
// belong in that patch, because a change beneath it would have no effect.
func SelectDecided(format Format, existing Patch, before []byte, after []byte) ([]byte, error) {
	source, err := parseDocument(format, before)

	if err != nil {
		return nil, err
	}

	target, err := parseDocument(format, after)

	if err != nil {
		return nil, err
	}

	amender, err := newAmender(source.tree(), existing)

	if err != nil {
		return nil, err
	}

	return renderDocument(format, before, source, amender.selectDecided(nil, source.tree(), target.tree()))
}

func (amender *amender) selectDecided(path []spot, before *node, after *node) *node {
	if equalNodes(before, after) {
		return before
	}

	beneath := false

	for _, revision := range amender.revisions {
		switch revision.relate(path) {
		case relationExact, relationCovering:
			return after
		case relationBeneath:
			beneath = true
		}
	}

	if !beneath {
		return before
	}

	if !canMerge(before) || !canMerge(after) {
		return after
	}

	selected := newMapping()

	selected.origin = before
	selected.source = before.source

	for _, name := range unionNames(before, after) {
		former := before.lookup(name)
		value := amender.selectDecided(extendSpots(path, keySpot(name)), former, after.lookup(name))

		if value != nil {
			selected.assign(name, value)
		}
	}

	return selected
}

// spot is one step towards a value, with the items that it selects in the versions of a list.
type spot struct {
	segment Segment

	step step

	items []*node
}

func keySpot(name string) spot {
	return spot{segment: Segment{Key: name}, step: step{key: name}}
}

// itemSpot selects an item by its identifying field.
func itemSpot(field string, items ...*node) spot {
	match := newMapping()
	value := items[0].lookup(field)

	match.assign(field, value)

	segment := Segment{Match: map[string]json.RawMessage{field: readRaw(value)}}

	return spot{segment: segment, step: step{match: match}, items: items}
}

func extendSpots(path []spot, next spot) []spot {
	return append(path[:len(path):len(path)], next)
}

func listSegments(path []spot) []Segment {
	segments := make([]Segment, len(path))

	for index, spot := range path {
		segments[index] = spot.segment
	}

	return segments
}

// describeSpots names a path without the values of its identifying fields.
func describeSpots(path []spot) []string {
	parts := make([]string, len(path))

	for index, spot := range path {
		if spot.step.match == nil {
			parts[index] = keyPart(spot.step.key)
		} else {
			parts[index] = "[" + keyPart(spot.step.match.fields[0].name) + "]"
		}
	}

	return parts
}

// relation is where an operation stands in respect of a path.
type relation uint8

const (
	relationNone relation = iota

	relationExact

	// relationCovering means that the operation decides a parent of the path.
	relationCovering

	// relationBeneath means that it decides a part of the value at the path.
	relationBeneath
)

// revision is an operation with its compiled form.
type revision struct {
	operation Operation

	command command
}

func (revision revision) relate(path []spot) relation {
	steps := revision.command.steps

	for index := range min(len(steps), len(path)) {
		if !sameStep(steps[index], path[index]) {
			return relationNone
		}
	}

	if len(steps) > len(path) {
		return relationBeneath
	}

	if len(steps) == len(path) {
		return relationExact
	}

	// An append decides only the item that it adds.
	if revision.command.action == ActionAppend {
		next := path[len(steps)].step

		if next.match == nil || !matchesFields(revision.command.value, next.match) {
			return relationNone
		}
	}

	return relationCovering
}

func sameStep(step step, spot spot) bool {
	if step.match == nil || spot.step.match == nil {
		return step.match == nil && spot.step.match == nil && step.key == spot.step.key
	}

	return slices.ContainsFunc(spot.items, func(item *node) bool { return matchesFields(item, step.match) })
}

type amender struct {
	inherited *node

	revisions []revision
}

func newAmender(inherited *node, existing Patch) (*amender, error) {
	commands, err := compilePatch(existing)

	if err != nil {
		return nil, err
	}

	revisions := make([]revision, len(commands))

	for index, command := range commands {
		revisions[index] = revision{operation: existing.Operations[index], command: command}
	}

	return &amender{inherited: inherited, revisions: revisions}, nil
}

func (amender *amender) patch() Patch {
	patch := Patch{Operations: make([]Operation, len(amender.revisions))}

	for index, revision := range amender.revisions {
		patch.Operations[index] = revision.operation
	}

	return patch
}

// evaluate returns the document that the operations lead to now.
func (amender *amender) evaluate() (*node, error) {
	return evaluateRevisions(amender.inherited, amender.revisions)
}

func evaluateRevisions(inherited *node, revisions []revision) (*node, error) {
	root := inherited.clone()

	for _, revision := range revisions {
		command := revision.command

		// The tree takes over the value, and later operations may change it there.
		if command.value != nil {
			command.value = command.value.clone()
		}

		changed, err := applyCommand(root, command)

		if err != nil {
			return nil, err
		}

		root = changed
	}

	return root, nil
}

func (amender *amender) readValue(path []spot) (*node, error) {
	root, err := amender.evaluate()

	if err != nil {
		return nil, err
	}

	return descend(root, path), nil
}

// descend returns nil when nothing exists at the path.
func descend(value *node, path []spot) *node {
	for _, spot := range path {
		if value == nil {
			return nil
		}

		if spot.step.match == nil {
			value = value.lookup(spot.step.key)

			continue
		}

		position := findItem(value, spot)

		if position < 0 {
			return nil
		}

		value = value.items[position]
	}

	return value
}

func findItem(list *node, spot spot) int {
	return slices.IndexFunc(list.items, func(item *node) bool { return matchesFields(item, spot.step.match) })
}

// amendValue records that the value at a path changed. A nil node is an absent value.
func (amender *amender) amendValue(path []spot, before *node, after *node) error {
	if equalNodes(before, after) {
		return nil
	}

	if canMerge(before) && canMerge(after) {
		for _, name := range unionNames(before, after) {
			err := amender.amendValue(extendSpots(path, keySpot(name)), before.lookup(name), after.lookup(name))

			if err != nil {
				return err
			}
		}

		return nil
	}

	if !isPlainList(before) || !isPlainList(after) {
		return amender.replaceValue(path, after, false)
	}

	former := slices.Clone(amender.revisions)

	// Changing single items may fail for several reasons, which all mean that the whole list has to be replaced.
	if amender.amendItems(path, before, after) {
		if result, err := amender.readValue(path); err == nil && equalNodes(result, after) {
			return nil
		}
	}

	amender.revisions = former

	return amender.replaceValue(path, after, true)
}

// replaceValue makes one operation decide the path, or none if the value is inherited. Unless the value is wanted as a
// whole, only what differs from the inherited mapping or list is recorded.
func (amender *amender) replaceValue(path []spot, wanted *node, whole bool) error {
	position := len(amender.revisions)
	covered, dropped := false, false
	kept := make([]revision, 0, len(amender.revisions))

	var replaced *revision

	for _, revision := range amender.revisions {
		switch revision.relate(path) {
		case relationExact:
			if revision.command.action != ActionAppend {
				position = len(kept)
				replaced = new(revision)
			}

			dropped = true
		case relationBeneath:
			dropped = true
		case relationCovering:
			covered = true
			kept = append(kept, revision)
		default:
			kept = append(kept, revision)
		}
	}

	amender.revisions = kept

	if dropped {
		present, err := amender.readValue(path)

		if err != nil {
			return err
		}

		if equalNodes(present, wanted) {
			return nil
		}

		if !whole && (canMerge(present) && canMerge(wanted) || isPlainList(present) && isPlainList(wanted)) {
			return amender.amendValue(path, present, wanted)
		}
	}

	if covered {
		// The operation of the parent comes in between, so the replaced one would not decide in its old position.
		position = len(amender.revisions)
		replaced = nil

		if done, err := amender.updateParent(path, wanted); done || err != nil {
			return err
		}
	}

	added, err := newRevision(path, wanted)

	if err != nil {
		return err
	}

	// What the author of the replaced operation expected to inherit is still expected.
	if replaced != nil {
		added.operation.Expect, added.operation.Absent = replaced.operation.Expect, replaced.operation.Absent
		added.command.expect, added.command.absent = replaced.command.expect, replaced.command.absent
	}

	amender.revisions = slices.Insert(amender.revisions, min(position, len(amender.revisions)), added)

	return nil
}

func newRevision(path []spot, value *node) (revision, error) {
	operation := Operation{Action: ActionRemove, Path: listSegments(path)}

	if value != nil {
		encoded, err := encodeValue(value, describeSpots(path))

		if err != nil {
			return revision{}, err
		}

		operation.Action = ActionSet
		operation.Value = json.RawMessage(encoded)
	}

	compiled, err := compileOperation(operation, describeSpots(path))

	return revision{operation: operation, command: compiled}, err
}

// updateParent writes a value into the operation that decides a parent of its path, and drops an operation that then
// repeats what is inherited. It returns false when no such operation can lead to the value.
func (amender *amender) updateParent(path []spot, wanted *node) (bool, error) {
	for index := len(amender.revisions) - 1; index >= 0; index-- {
		current := amender.revisions[index]

		if current.command.value == nil || current.relate(path) != relationCovering {
			continue
		}

		others := slices.Delete(slices.Clone(amender.revisions), index, index+1)
		place, rest := path[:len(current.command.steps)], path[len(current.command.steps):]

		// The value of an append is the item itself.
		if current.command.action == ActionAppend {
			place, rest = path[:len(place)+1], rest[1:]
		}

		if len(rest) == 0 && wanted == nil {
			amender.revisions = others
			present, err := amender.readValue(path)

			return present == nil, err
		}

		value := current.command.value.clone()

		if len(rest) == 0 {
			value = wanted
		} else if !storeWithin(value, rest, wanted) {
			continue
		}

		encoded, err := encodeValue(value, describeSpots(path))

		if err != nil {
			return false, err
		}

		current.operation.Value = json.RawMessage(encoded)
		current.command.value = value

		updated := slices.Clone(amender.revisions)
		updated[index] = current

		if err := checkValue(amender.inherited, updated, path, wanted); err != nil {
			continue
		}

		amender.revisions = updated

		// The operation is redundant if the document stays the same without it.
		if checkValue(amender.inherited, others, place, value) == nil {
			amender.revisions = others
		}

		return true, nil
	}

	return false, nil
}

// checkValue returns an error unless the operations lead to the value at a path.
func checkValue(inherited *node, revisions []revision, path []spot, wanted *node) error {
	root, err := evaluateRevisions(inherited, revisions)

	if err != nil {
		return err
	}

	if !equalNodes(descend(root, path), wanted) {
		return newError(CodeDocument, describeSpots(path), "another operation decides this value")
	}

	return nil
}

// storeWithin changes one value beneath a node and returns false if its parent does not exist.
func storeWithin(value *node, path []spot, wanted *node) bool {
	parent := descend(value, path[:len(path)-1])
	last := path[len(path)-1]

	if parent == nil {
		return false
	}

	if last.step.match != nil {
		position := findItem(parent, last)

		if position < 0 {
			return false
		}

		if wanted == nil {
			parent.items = slices.Delete(parent.items, position, position+1)
		} else {
			parent.items[position] = wanted
		}

		return true
	}

	if parent.kind != kindMapping {
		return false
	}

	if wanted == nil {
		parent.discard(last.step.key)
	} else {
		parent.assign(last.step.key, wanted)
	}

	return true
}

// amendItems records changes of single items, and returns false when the lists differ in another way. The caller has to
// check the result and to restore the operations if it is not the wanted one.
func (amender *amender) amendItems(path []spot, before *node, after *node) bool {
	field := chooseIdentity(before, after)

	if field == "" {
		return amender.amendMembers(path, before, after)
	}

	previous := -1
	extended := false

	for _, item := range after.items {
		position := findItem(before, itemSpot(field, item))

		// A new item can only be added at the end, and the others cannot change places.
		if position >= 0 && (extended || position < previous) {
			return false
		}

		if position < 0 {
			extended = true
		} else {
			previous = position
		}
	}

	for _, item := range before.items {
		spot := itemSpot(field, item)
		position := findItem(after, spot)

		if position < 0 {
			if amender.amendValue(extendSpots(path, spot), item, nil) != nil {
				return false
			}

			continue
		}

		spot.items = append(spot.items, after.items[position])

		if amender.amendValue(extendSpots(path, spot), item, after.items[position]) != nil {
			return false
		}
	}

	for _, item := range after.items {
		if findItem(before, itemSpot(field, item)) < 0 && !amender.addItem(path, item, new(itemSpot(field, item))) {
			return false
		}
	}

	return true
}

// amendMembers handles lists whose items have no identity. New ones can be added at the end, and those that an operation
// added can be left out again.
func (amender *amender) amendMembers(path []spot, before *node, after *node) bool {
	next := 0

	for _, item := range before.items {
		if next < len(after.items) && equalNodes(item, after.items[next]) {
			next++

			continue
		}

		index := slices.IndexFunc(amender.revisions, func(revision revision) bool {
			return revision.command.action == ActionAppend && revision.relate(path) == relationExact &&
				equalNodes(revision.command.value, item)
		})

		if index < 0 {
			return false
		}

		amender.revisions = slices.Delete(slices.Clone(amender.revisions), index, index+1)
	}

	for _, item := range after.items[next:] {
		if !amender.addItem(path, item, nil) {
			return false
		}
	}

	return true
}

// addItem adds an item to the end of a list. An item with an identity may be inherited and only have been removed.
func (amender *amender) addItem(path []spot, item *node, identity *spot) bool {
	if identity != nil {
		place := extendSpots(path, *identity)

		amender.revisions = slices.DeleteFunc(slices.Clone(amender.revisions), func(revision revision) bool {
			relation := revision.relate(place)

			return relation == relationExact || relation == relationBeneath
		})

		if present, err := amender.readValue(place); err != nil {
			return false
		} else if present != nil {
			identity.items = append(identity.items, present)

			return amender.amendValue(extendSpots(path, *identity), present, item) == nil
		}
	}

	// An operation that sets the whole list also holds its new item.
	for index := len(amender.revisions) - 1; index >= 0; index-- {
		current := amender.revisions[index]
		relation := current.relate(path)

		if current.command.action != ActionSet || relation != relationExact && relation != relationCovering {
			continue
		}

		value := current.command.value.clone()
		list := descend(value, path[len(current.command.steps):])

		if !isPlainList(list) {
			break
		}

		list.items = append(list.items, item)
		encoded, err := encodeValue(value, describeSpots(path))

		if err != nil {
			return false
		}

		current.operation.Value = json.RawMessage(encoded)
		current.command.value = value

		amender.revisions = slices.Clone(amender.revisions)
		amender.revisions[index] = current

		return true
	}

	added, err := newRevision(path, item)

	if err != nil {
		return false
	}

	added.operation.Action = ActionAppend
	added.command.action = ActionAppend

	amender.revisions = append(amender.revisions, added)

	return true
}

// chooseIdentity returns the field that identifies the items of every list, or nothing.
func chooseIdentity(lists ...*node) string {
	for _, field := range identities {
		if !slices.ContainsFunc(lists, func(list *node) bool { return !identifies(list, field) }) {
			return field
		}
	}

	return ""
}

func identifies(list *node, field string) bool {
	if len(list.items) > maxItems {
		return false
	}

	seen := make(map[string]bool, len(list.items))

	for _, item := range list.items {
		if !canMerge(item) {
			return false
		}

		value := item.lookup(field)

		if value == nil || value.kind != kindString && value.kind != kindNumber || value.bound || value.mark != "" {
			return false
		}

		name := string(rune('0'+value.kind)) + value.text

		if seen[name] {
			return false
		}

		seen[name] = true
	}

	return true
}

func isPlainList(value *node) bool {
	return value != nil && value.kind == kindList && !value.bound && value.mark == ""
}

// unionNames lists the keys of two mappings, of which either may be absent, in the order of the first one.
func unionNames(first *node, second *node) []string {
	names := make([]string, 0, len(first.index)+len(second.index))

	for _, field := range first.present() {
		names = append(names, field.name)
	}

	for _, field := range second.present() {
		if first.lookup(field.name) == nil {
			names = append(names, field.name)
		}
	}

	return names
}

// EqualDocuments compares two documents by meaning.
func EqualDocuments(format Format, left []byte, right []byte) (bool, error) {
	if bytes.Equal(left, right) {
		return true, nil
	}

	first, err := parseDocument(format, left)

	if err != nil {
		return false, err
	}

	second, err := parseDocument(format, right)

	if err != nil {
		return false, err
	}

	return equalNodes(first.tree(), second.tree()), nil
}
