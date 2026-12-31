package patch

// RevertValues undoes the parts of an edit whose new text is selected, and leaves the rest of the edit in place. It
// returns the keys that it undid. A key that the edit added is left out again.
func RevertValues(
	format Format,
	before []byte,
	after []byte,
	selected func(text string) bool,
) ([]byte, []Conflict, error) {
	origin, err := parseDocument(format, before)

	if err != nil {
		return nil, nil, err
	}

	edited, err := parseDocument(format, after)

	if err != nil {
		return nil, nil, err
	}

	reverter := reverter{selected: selected}
	result := reverter.revertValue(origin.tree(), edited.tree(), nil)

	if len(reverter.reverted) == 0 {
		return after, nil, nil
	}

	content, err := renderDocument(format, after, edited, result)

	return content, reverter.reverted, err
}

type reverter struct {
	selected func(text string) bool

	reverted []Conflict
}

// revertValue returns nil for a value that must be absent.
func (reverter *reverter) revertValue(before *node, after *node, path []string) *node {
	if after == nil || equalNodes(before, after) || !reverter.selects(after) {
		return after
	}

	if canMerge(after) && (before == nil || canMerge(before)) {
		return reverter.revertFields(before, after, path)
	}

	if isPlainList(before) && isPlainList(after) {
		if field := chooseIdentity(before, after); field != "" {
			return reverter.revertItems(before, after, path, field)
		}
	}

	reverter.reverted = append(reverter.reverted, Conflict{Path: append([]string{}, path...)})

	return before
}

func (reverter *reverter) revertFields(before *node, after *node, path []string) *node {
	if before == nil {
		before = newMapping()
	}

	result := newMapping()

	result.origin = after
	result.source = after.source

	for _, field := range after.present() {
		former, place := before.lookup(field.name), extendPath(path, field.name)

		// A name cannot be undone apart from its value.
		if former == nil && reverter.selected(field.name) {
			reverter.reverted = append(reverter.reverted, Conflict{Path: place})

			continue
		}

		if value := reverter.revertValue(former, field.value, place); value != nil {
			result.assign(field.name, value)
		}
	}

	return result
}

func (reverter *reverter) revertItems(before *node, after *node, path []string, field string) *node {
	result := &node{kind: kindList, origin: after, source: after.source}
	nested := extendPath(path, "["+field+"]")

	for _, item := range after.items {
		former := descend(before, []spot{itemSpot(field, item)})

		if value := reverter.revertValue(former, item, nested); value != nil {
			result.items = append(result.items, value)
		}
	}

	return result
}

func (reverter *reverter) selects(value *node) bool {
	if value.kind == kindString && reverter.selected(value.text) {
		return true
	}

	for _, item := range value.items {
		if reverter.selects(item) {
			return true
		}
	}

	for _, field := range value.present() {
		if reverter.selected(field.name) || reverter.selects(field.value) {
			return true
		}
	}

	return false
}
