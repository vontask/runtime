package patch

import (
	"bytes"
	"slices"
)

// Conflict names a path that both sides changed differently. The values stay with the caller.
type Conflict struct {
	// Path holds mapping keys. It is empty when the whole document conflicts.
	Path []string `json:"path"`
}

// MergeDocuments combines two edits of base. With any conflict it returns the conflicts and no content. The merged
// values do not depend on which side is left, but comments and formatting come from left when both sides changed.
func MergeDocuments(format Format, base []byte, left []byte, right []byte) ([]byte, []Conflict, error) {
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

	merger := merger{}
	merged := merger.combine(origin.tree(), first.tree(), second.tree(), nil)

	if len(merger.conflicts) > 0 {
		slices.SortFunc(merger.conflicts, func(left Conflict, right Conflict) int {
			return slices.Compare(left.Path, right.Path)
		})

		return nil, merger.conflicts, nil
	}

	if equalNodes(merged, second.tree()) && !equalNodes(merged, first.tree()) {
		return right, nil, nil
	}

	content, err := renderDocument(format, left, first, merged)

	return content, nil, err
}

type merger struct {
	conflicts []Conflict
}

// combine returns nil for an absent value. The result is meaningless once a conflict has been recorded.
func (merger *merger) combine(base *node, left *node, right *node, path []string) *node {
	if equalNodes(left, right) || equalNodes(right, base) {
		return left
	}

	if equalNodes(left, base) {
		return right
	}

	if !canMerge(left) || !canMerge(right) || base != nil && !canMerge(base) {
		merger.conflicts = append(merger.conflicts, Conflict{Path: append([]string{}, path...)})

		return nil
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

func canMerge(value *node) bool {
	return value != nil && value.kind == kindMapping && !value.bound && value.mark == ""
}
