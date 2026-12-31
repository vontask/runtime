package patch

import "encoding/json"

// Wildcard selects every field at its level when a key is omitted.
const Wildcard = "*"

// Document is a parsed file, or one value of it, whose content can be compared without regard to formatting.
type Document struct {
	root *node
}

// ReadDocument fails for a file that ApplyPatch would refuse.
func ReadDocument(format Format, content []byte) (*Document, error) {
	parsed, err := parseDocument(format, content)

	if err != nil {
		return nil, err
	}

	return &Document{root: parsed.tree()}, nil
}

// Omit removes whatever a key selects and reports whether that was anything. A mapping that is empty afterwards counts
// as equal to one that is absent. Keys cannot select an item of a list.
func (document *Document) Omit(key []string) bool {
	return len(key) > 0 && omitField(document.root, key)
}

// Derive returns the operations that turn the document into target. It fails for a difference that no patch can
// express.
func (document *Document) Derive(target *Document) (Patch, error) {
	return deriveNodes(document.root, target.root)
}

// Equals ignores formatting and the order of keys.
func (document *Document) Equals(other *Document) bool {
	return equalNodes(document.root, other.root)
}

// Find follows keys as far as they exist and returns the value there with the number of keys followed.
func (document *Document) Find(path []string) (*Document, int) {
	current := document.root

	for index, name := range path {
		next := current.lookup(name)

		if next == nil {
			return &Document{root: current}, index
		}

		current = next
	}

	return &Document{root: current}, len(path)
}

// Encode returns the value as JSON, or nil when JSON cannot express it.
func (document *Document) Encode() json.RawMessage {
	value, err := encodeValue(document.root, nil)

	if err != nil {
		return nil
	}

	return json.RawMessage(value)
}

// Visit calls the function with the text of every key and every single value.
func (document *Document) Visit(visit func(text string)) {
	visitNode(document.root, visit)
}

func omitField(holder *node, key []string) bool {
	found := false

	for _, field := range holder.present() {
		if key[0] != Wildcard && key[0] != field.name {
			continue
		}

		if len(key) > 1 {
			found = omitField(field.value, key[1:]) || found

			continue
		}

		holder.discard(field.name)

		found = true
	}

	// An outer mapping that holds nothing else is as empty as this one.
	if found && !hasContent(holder) {
		holder.hollow = true
	}

	return found
}

func hasContent(holder *node) bool {
	for _, field := range holder.present() {
		if !field.value.hollow {
			return true
		}
	}

	return false
}

func visitNode(value *node, visit func(text string)) {
	switch value.kind {
	case kindList:
		for _, item := range value.items {
			visitNode(item, visit)
		}
	case kindMapping:
		for _, field := range value.present() {
			visit(field.name)
			visitNode(field.value, visit)
		}
	case kindNumber:
		if value.literal != "" {
			visit(value.literal)
		} else {
			visit(value.text)
		}
	case kindNull:
		visit("null")
	default:
		visit(value.text)
	}
}
