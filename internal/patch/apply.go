package patch

// ApplyPatch returns the changed document. A patch without effect returns base itself. Any failure returns no content.
func ApplyPatch(format Format, base []byte, patch Patch) ([]byte, error) {
	source, err := parseDocument(format, base)

	if err != nil {
		return nil, err
	}

	commands, err := compilePatch(patch)

	if err != nil {
		return nil, err
	}

	target := source.tree().clone()

	for _, command := range commands {
		target, err = applyCommand(target, command)

		if err != nil {
			return nil, err
		}
	}

	return renderDocument(format, base, source, target)
}

// place is a position in the tree. Its value is nil when nothing exists there.
type place struct {
	value *node

	// holder is the deepest existing container on the path, and reached counts the steps leading to it.
	holder *node

	reached int

	// position is the item's index when holder is a list.
	position int
}

func applyCommand(root *node, command command) (*node, error) {
	found, err := findPlace(root, command)

	if err != nil {
		return nil, err
	}

	if command.absent && found.value != nil {
		return nil, newError(CodeConflict, command.path, "a value already exists")
	}

	if command.expect != nil {
		if found.value.binds() {
			return nil, bindingError(command.path)
		}

		if !equalNodes(found.value, command.expect) {
			return nil, newError(CodeConflict, command.path, "the inherited value has changed")
		}
	}

	value := command.value

	switch command.action {
	case ActionRemove:
		if found.value != nil {
			return root, removeValue(found, command)
		}

		return root, nil
	case ActionAppend:
		if found.value != nil {
			return root, appendValue(found.value, command)
		}

		value = &node{kind: kindList, items: []*node{command.value}}
	}

	return storeValue(root, found, command, value)
}

func findPlace(root *node, command command) (place, error) {
	found := place{value: root}

	for index, step := range command.steps {
		path := command.path[:index+1]

		if found.value == nil {
			if step.match != nil {
				return found, newError(CodeConflict, path, "the list to match does not exist")
			}

			continue
		}

		holder := found.value

		if holder.bound {
			return found, bindingError(command.path[:index])
		}

		if step.match != nil {
			position, err := matchItem(holder, step.match, path)

			if err != nil {
				return found, err
			}

			found = place{value: holder.items[position], holder: holder, reached: index, position: position}

			continue
		}

		if holder.kind != kindMapping {
			return found, newError(CodeConflict, path, "the parent is not a mapping")
		}

		found = place{value: holder.lookup(step.key), holder: holder, reached: index}
	}

	return found, nil
}

func matchItem(list *node, match *node, path []string) (int, error) {
	if list.kind != kindList {
		return 0, newError(CodeConflict, path, "the value to match in is not a list")
	}

	position := -1

	for index, item := range list.items {
		if item.binds() {
			return 0, bindingError(path)
		}

		if !matchesFields(item, match) {
			continue
		}

		if position >= 0 {
			return 0, newError(CodeConflict, path, "the match selects several items")
		}

		position = index
	}

	if position < 0 {
		return 0, newError(CodeConflict, path, "the match selects no item")
	}

	return position, nil
}

func matchesFields(item *node, match *node) bool {
	for _, field := range match.fields {
		value := item.lookup(field.name)

		if value == nil || !equalNodes(value, field.value) {
			return false
		}
	}

	return item.kind == kindMapping
}

func removeValue(found place, command command) error {
	if found.value.binds() {
		return bindingError(command.path)
	}

	if found.holder.kind == kindMapping {
		found.holder.discard(command.steps[found.reached].key)

		return nil
	}

	found.holder.items = append(found.holder.items[:found.position], found.holder.items[found.position+1:]...)

	return nil
}

func appendValue(list *node, command command) error {
	if list.kind != kindList {
		return newError(CodeConflict, command.path, "the value to append to is not a list")
	}

	if list.binds() {
		return bindingError(command.path)
	}

	for _, item := range list.items {
		if equalNodes(item, command.value) {
			return nil
		}
	}

	if len(command.path)+1+command.value.depth() > MaxDepth {
		return newError(CodeSize, command.path, "the value nests too deeply")
	}

	list.items = append(list.items, command.value)

	return nil
}

func storeValue(root *node, found place, command command, value *node) (*node, error) {
	if found.value.binds() {
		return nil, bindingError(command.path)
	}

	if len(command.path)+value.depth() > MaxDepth {
		return nil, newError(CodeSize, command.path, "the value nests too deeply")
	}

	if found.holder == nil {
		return value, nil
	}

	if found.holder.kind == kindList {
		value.origin = found.value.origin
		found.holder.items[found.position] = value

		return root, nil
	}

	for index := len(command.steps) - 1; index > found.reached; index-- {
		parent := newMapping()

		parent.assign(command.steps[index].key, value)

		value = parent
	}

	found.holder.assign(command.steps[found.reached].key, value)

	return root, nil
}
