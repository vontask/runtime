package patch

// DerivePatch returns the operations that turn before into after. Each one records the value it replaces, except where
// JSON cannot express that value. Lists change as whole values, and key order and formatting are ignored.
func DerivePatch(format Format, before []byte, after []byte) (Patch, error) {
	source, err := parseDocument(format, before)

	if err != nil {
		return Patch{}, err
	}

	target, err := parseDocument(format, after)

	if err != nil {
		return Patch{}, err
	}

	patch, err := deriveNodes(source.tree(), target.tree())

	if err != nil {
		return Patch{}, err
	}

	result, err := ApplyPatch(format, before, patch)

	if err != nil {
		return Patch{}, err
	}

	written, err := parseDocument(format, result)

	if err != nil {
		return Patch{}, err
	}

	if !equalNodes(written.tree(), target.tree()) {
		return Patch{}, newError(CodeDocument, nil, "no patch can express the difference")
	}

	return patch, nil
}

func deriveNodes(source *node, target *node) (Patch, error) {
	patch := Patch{Operations: []Operation{}}

	if err := deriveValue(&patch, source, target, nil, nil); err != nil {
		return Patch{}, err
	}

	if len(patch.Operations) > MaxOperations {
		return Patch{}, newError(CodeSize, nil, "the documents differ in more than 10,000 places")
	}

	return patch, nil
}

func deriveValue(patch *Patch, source *node, target *node, segments []Segment, path []string) error {
	if equalNodes(source, target) {
		return nil
	}

	if source.kind == kindMapping && target.kind == kindMapping {
		return deriveFields(patch, source, target, segments, path)
	}

	return deriveChange(patch, source, target, segments, path)
}

func deriveFields(patch *Patch, source *node, target *node, segments []Segment, path []string) error {
	if source.bound || target.bound {
		return bindingError(path)
	}

	for _, field := range source.present() {
		inner := append(segments[:len(segments):len(segments)], Segment{Key: field.name})
		nested := extendPath(path, keyPart(field.name))
		value := target.lookup(field.name)

		if value == nil && field.value.hollow {
			continue
		}

		var err error

		if value == nil {
			err = deriveChange(patch, field.value, nil, inner, nested)
		} else {
			err = deriveValue(patch, field.value, value, inner, nested)
		}

		if err != nil {
			return err
		}
	}

	for _, field := range target.present() {
		if source.lookup(field.name) != nil || field.value.hollow {
			continue
		}

		inner := append(segments[:len(segments):len(segments)], Segment{Key: field.name})

		if err := deriveChange(patch, nil, field.value, inner, extendPath(path, keyPart(field.name))); err != nil {
			return err
		}
	}

	return nil
}

func deriveChange(patch *Patch, source *node, target *node, segments []Segment, path []string) error {
	if source.binds() {
		return bindingError(path)
	}

	operation := Operation{Action: ActionRemove, Path: segments, Absent: source == nil}

	if operation.Path == nil {
		operation.Path = []Segment{}
	}

	if source != nil && !source.marked() {
		operation.Expect = readRaw(source)
	}

	if target != nil {
		value, err := encodeValue(target, path)

		if err != nil {
			return err
		}

		operation.Action = ActionSet
		operation.Value = []byte(value)
	}

	patch.Operations = append(patch.Operations, operation)

	return nil
}
