package patch

import (
	"encoding/json"
	"slices"
)

// identities are the fields that can identify an item of a list, in order of preference.
var identities = []string{"id", "name", "key"}

// deriveItems returns operations for single items, or nothing when only the whole list can be replaced exactly. Paths
// start at the list.
func deriveItems(source *node, target *node) []Operation {
	if source.binds() || target.binds() || source.mark != target.mark {
		return nil
	}

	for _, name := range identities {
		if !identifies(source, name) || !identifies(target, name) {
			continue
		}

		if operations := deriveMembers(source, target, name); reproduces(source, target, operations) {
			return operations
		}
	}

	count := len(source.items)

	if count >= len(target.items) || !slices.EqualFunc(source.items, target.items[:count], equalNodes) {
		return nil
	}

	if operations := deriveAdditions(target.items[count:]); reproduces(source, target, operations) {
		return operations
	}

	return nil
}

// identifies reports whether every item has a field with a single value of its own.
func identifies(list *node, name string) bool {
	known := make(map[string]bool, len(list.items))

	for _, item := range list.items {
		value := item.lookup(name)

		if value == nil || value.mark != "" {
			return false
		}

		switch value.kind {
		case kindNull, kindList, kindMapping:
			return false
		}

		identity := identify(value)

		if known[identity] {
			return false
		}

		known[identity] = true
	}

	return true
}

// identify tells the number 1 from the text "1".
func identify(value *node) string {
	return string(rune('0'+value.kind)) + value.text
}

// deriveMembers changes and removes items by their identity and appends new ones. The caller checks the order.
func deriveMembers(source *node, target *node, name string) []Operation {
	known := make(map[string]bool, len(source.items))
	wanted := make(map[string]*node, len(target.items))

	for _, item := range target.items {
		wanted[identify(item.lookup(name))] = item
	}

	members := derivation{narrow: true}

	for _, item := range source.items {
		value := item.lookup(name)
		identity := identify(value)
		segments := []Segment{{Match: map[string]json.RawMessage{name: readRaw(value)}}}

		known[identity] = true

		var err error

		if latter := wanted[identity]; latter == nil {
			err = deriveChange(&members, item, nil, segments, nil)
		} else {
			err = deriveValue(&members, item, latter, segments, nil)
		}

		if err != nil {
			return nil
		}
	}

	added := slices.DeleteFunc(slices.Clone(target.items), func(item *node) bool {
		return known[identify(item.lookup(name))]
	})

	additions := deriveAdditions(added)

	if len(additions) < len(added) {
		return nil
	}

	return append(members.Operations, additions...)
}

func deriveAdditions(items []*node) []Operation {
	operations := make([]Operation, 0, len(items))

	for _, item := range items {
		value, err := encodeValue(item, nil)

		if err != nil {
			return nil
		}

		operations = append(operations, Operation{Action: ActionAppend, Path: []Segment{}, Value: []byte(value)})
	}

	return operations
}

// reproduces applies the operations to a copy. A repeated value is not appended, for example, and a moved item stays.
func reproduces(source *node, target *node, operations []Operation) bool {
	if len(operations) == 0 {
		return false
	}

	commands, err := compilePatch(Patch{Operations: operations})

	if err != nil {
		return false
	}

	result := source.clone()

	for _, command := range commands {
		result, err = applyCommand(result, command)

		if err != nil {
			return false
		}
	}

	return equalNodes(result, target)
}
