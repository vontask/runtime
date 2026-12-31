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
//
// Unlike DerivePatch, it keeps the rest of a list open to inherited changes: an added item is appended, and an item
// with an identity is changed by itself. It does so only where that gives exactly the target, including the order.
func (document *Document) Derive(target *Document) (Patch, error) {
	return deriveNodes(document.root, target.root, true)
}

// Equals ignores formatting and the order of keys.
func (document *Document) Equals(other *Document) bool {
	return equalNodes(document.root, other.root)
}

// Step returns what a path segment selects, or nil. The number is the position of an item in its list.
func (document *Document) Step(segment Segment) (*Document, int) {
	if segment.Match == nil {
		if value := document.root.lookup(segment.Key); value != nil {
			return &Document{root: value}, 0
		}

		return nil, 0
	}

	selected, _, err := compileSegment(segment, nil)

	if err != nil {
		return nil, 0
	}

	position, err := matchItem(document.root, selected.match, nil)

	if err != nil {
		return nil, 0
	}

	return document.Item(position), position
}

// Item returns one item of a list, or nil.
func (document *Document) Item(position int) *Document {
	if position < 0 || position >= len(document.root.items) {
		return nil
	}

	return &Document{root: document.root.items[position]}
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
