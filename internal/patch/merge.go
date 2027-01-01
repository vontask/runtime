package patch

import (
	"bytes"
	"slices"
	"strings"
)

// Conflict names a path that both sides changed differently. The values stay with the caller.
type Conflict struct {
	// Path holds mapping keys, and [id] or the like for an item of a list. It is empty when the whole document
	// conflicts.
	Path []string `json:"path"`
}

// String returns the path in the form that errors use.
func (conflict Conflict) String() string {
	parts := make([]string, len(conflict.Path))

	for index, part := range conflict.Path {
		parts[index] = part

		if !strings.HasPrefix(part, "[") {
			parts[index] = keyPart(part)
		}
	}

	return joinPath(parts)
}

// Side chooses which of two edits stays in place where they conflict.
type Side uint8

const (
	sideNone Side = iota

	SideLeft

	SideRight
)

// SettleDocuments combines two edits of base like MergeDocuments, except that one side wins every conflict. It also
// returns the conflicts, so that the caller can tell what the other side lost.
func SettleDocuments(
	format Format,
	base []byte,
	left []byte,
	right []byte,
	winner Side,
) ([]byte, []Conflict, error) {
	return mergeDocuments(format, base, left, right, winner)
}

// MergeDocuments combines two edits of base. With any conflict it returns the conflicts and no content. The merged
// values do not depend on which side is left, but comments and formatting come from left when both sides changed.
func MergeDocuments(format Format, base []byte, left []byte, right []byte) ([]byte, []Conflict, error) {
	return mergeDocuments(format, base, left, right, sideNone)
}

func mergeDocuments(
	format Format,
	base []byte,
	left []byte,
	right []byte,
	winner Side,
) ([]byte, []Conflict, error) {
	origin, err := parseDocument(format, base)

	if err != nil {
		return nil, nil, err
	}

	first, err := parseDocument(format, left)

	if err != nil {
		return nil, nil, err
	}

	second, err := parseDocument(format, right)

	if err != nil {
		return nil, nil, err
	}

	if bytes.Equal(base, left) {
		return right, nil, nil
	}

	if bytes.Equal(base, right) || bytes.Equal(left, right) {
		return left, nil, nil
	}

	merger := merger{winner: winner}
	merged := merger.combine(origin.tree(), first.tree(), second.tree(), nil)

	slices.SortFunc(merger.conflicts, func(left Conflict, right Conflict) int {
		return slices.Compare(left.Path, right.Path)
	})

	if len(merger.conflicts) > 0 && winner == sideNone {
		return nil, merger.conflicts, nil
	}

	if equalNodes(merged, second.tree()) && !equalNodes(merged, first.tree()) {
		return right, merger.conflicts, nil
	}

	content, err := renderDocument(format, left, first, merged)

	return content, merger.conflicts, err
}

type merger struct {
	winner Side

	conflicts []Conflict
}

// combine returns nil for an absent value. Without a winner, the result is meaningless once a conflict was recorded.
func (merger *merger) combine(base *node, left *node, right *node, path []string) *node {
	if equalNodes(left, right) || equalNodes(right, base) {
		return left
	}

	if equalNodes(left, base) {
		return right
	}

	if isPlainList(base) && isPlainList(left) && isPlainList(right) {
		if merged, ok := merger.combineItems(base, left, right, path); ok {
			return merged
		}
	}

	if !canMerge(left) || !canMerge(right) || base != nil && !canMerge(base) {
		return merger.conflict(left, right, path)
	}

	if base == nil {
		base = newMapping()
	}

	merged := newMapping()

	merged.origin = left
	merged.source = left.source

	for _, field := range left.present() {
		value := merger.combine(
			base.lookup(field.name),
			field.value,
			right.lookup(field.name),
			extendPath(path, field.name),
		)

		if value != nil {
			merged.assign(field.name, value)
		}
	}

	for _, field := range right.present() {
		if left.lookup(field.name) != nil {
			continue
		}

		value := merger.combine(base.lookup(field.name), nil, field.value, extendPath(path, field.name))

		if value != nil {
			merged.assign(field.name, value)
		}
	}

	return merged
}

func (merger *merger) conflict(left *node, right *node, path []string) *node {
	merger.conflicts = append(merger.conflicts, Conflict{Path: append([]string{}, path...)})

	if merger.winner == SideRight {
		return right
	}

	return left
}

// combineItems merges lists whose items have an identity. It returns false if both sides added items, or if any of the
// lists has them in another order, because the order of the result would then be a guess.
func (merger *merger) combineItems(base *node, left *node, right *node, path []string) (*node, bool) {
	field := chooseIdentity(base, left, right)

	if field == "" {
		return nil, false
	}

	order, other := left, right

	if addsItems(base, right, field) {
		if addsItems(base, left, field) {
			return nil, false
		}

		order, other = right, left
	}

	if !sameOrder(base, left, field) || !sameOrder(base, right, field) || !sameOrder(order, other, field) {
		return nil, false
	}

	names := slices.Clone(order.items)

	// An item that only one side still has was removed by the other one, which conflicts if it was changed as well.
	for _, item := range other.items {
		if findItem(order, itemSpot(field, item)) < 0 {
			names = append(names, item)
		}
	}

	merged := &node{kind: kindList, origin: left, source: left.source}
	nested := extendPath(path, "["+field+"]")

	for _, item := range names {
		spot := []spot{itemSpot(field, item)}
		value := merger.combine(descend(base, spot), descend(left, spot), descend(right, spot), nested)

		if value != nil {
			merged.items = append(merged.items, value)
		}
	}

	return merged, true
}

func addsItems(base *node, side *node, field string) bool {
	return slices.ContainsFunc(side.items, func(item *node) bool { return findItem(base, itemSpot(field, item)) < 0 })
}

// sameOrder compares the order of the items that both lists have.
func sameOrder(first *node, second *node, field string) bool {
	previous := -1

	for _, item := range second.items {
		position := findItem(first, itemSpot(field, item))

		if position < 0 {
			continue
		}

		if position < previous {
			return false
		}

		previous = position
	}

	return true
}

func canMerge(value *node) bool {
	return value != nil && value.kind == kindMapping && !value.bound && value.mark == ""
}
