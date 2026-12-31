package egg

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/vontask/runtime/internal/patch"
)

// nesting bounds how deeply a document may nest. No real Egg comes close.
const nesting = 32

var errNesting = fmt.Errorf("%w: it nests too deeply", ErrInvalid)

// object is a mapping that keeps its order, because the first image and the first startup command are the defaults.
type object struct {
	names []string

	fields map[string]any
}

func (object *object) add(name string, value any) error {
	if _, exists := object.fields[name]; exists {
		return fmt.Errorf("%w: %q appears twice", ErrInvalid, name)
	}

	object.names = append(object.names, name)
	object.fields[name] = value

	return nil
}

// find follows names through nested objects. It returns nil when one of them is missing.
func (object *object) find(names ...string) any {
	var value any = object

	for _, name := range names {
		value = asObject(value).fields[name]
	}

	return value
}

func newObject() *object {
	return &object{fields: map[string]any{}}
}

// asObject returns an empty object for anything else. PHP writes an empty object as an empty list.
func asObject(value any) *object {
	if found, ok := value.(*object); ok {
		return found
	}

	return newObject()
}

func asList(value any) []any {
	list, _ := value.([]any)

	return list
}

// asText returns the text of a scalar as PHP would store it.
func asText(value any) string {
	switch current := value.(type) {
	case string:
		return current
	case json.Number:
		return current.String()
	case bool:
		if current {
			return "true"
		}

		return "false"
	}

	return ""
}

// readDocument accepts JSON, and YAML without aliases, whose expansion could exhaust memory.
func readDocument(content []byte) (*object, error) {
	content = patch.TrimMark(content)

	if bytes.HasPrefix(bytes.TrimSpace(content), []byte("{")) {
		value, err := readJSON(content)

		return asObject(value), err
	}

	var root yaml.Node

	decoder := yaml.NewDecoder(bytes.NewReader(content))

	if err := decoder.Decode(&root); err != nil {
		return nil, fmt.Errorf("%w: it is neither JSON nor YAML", ErrInvalid)
	}

	if root.Kind != yaml.DocumentNode || len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%w: it is not an object", ErrInvalid)
	}

	value, err := convertNode(root.Content[0], 0)

	return asObject(value), err
}

func readJSON(content []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(content))

	decoder.UseNumber()

	value, err := readValue(decoder, 0)

	if err != nil && !errors.Is(err, ErrInvalid) {
		return nil, fmt.Errorf("%w: it is not valid JSON", ErrInvalid)
	}

	if err != nil {
		return nil, err
	}

	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: something follows the JSON document", ErrInvalid)
	}

	return value, nil
}

func readValue(decoder *json.Decoder, depth int) (any, error) {
	if depth > nesting {
		return nil, errNesting
	}

	token, err := decoder.Token()

	if err != nil {
		return nil, err
	}

	switch token {
	case json.Delim('{'):
		found := newObject()

		for decoder.More() {
			name, err := decoder.Token()

			if err != nil {
				return nil, err
			}

			value, err := readValue(decoder, depth+1)

			if err != nil {
				return nil, err
			}

			if err := found.add(name.(string), value); err != nil {
				return nil, err
			}
		}

		_, err = decoder.Token()

		return found, err
	case json.Delim('['):
		list := []any{}

		for decoder.More() {
			value, err := readValue(decoder, depth+1)

			if err != nil {
				return nil, err
			}

			list = append(list, value)
		}

		_, err = decoder.Token()

		return list, err
	}

	return token, nil
}

func convertNode(node *yaml.Node, depth int) (any, error) {
	if depth > nesting {
		return nil, errNesting
	}

	switch node.Kind {
	case yaml.MappingNode:
		found := newObject()

		for index := 0; index+1 < len(node.Content); index += 2 {
			value, err := convertNode(node.Content[index+1], depth+1)

			if err != nil {
				return nil, err
			}

			if err := found.add(node.Content[index].Value, value); err != nil {
				return nil, err
			}
		}

		return found, nil
	case yaml.SequenceNode:
		list := make([]any, 0, len(node.Content))

		for _, item := range node.Content {
			value, err := convertNode(item, depth+1)

			if err != nil {
				return nil, err
			}

			list = append(list, value)
		}

		return list, nil
	case yaml.ScalarNode:
		switch node.ShortTag() {
		case "!!null":
			return nil, nil
		case "!!bool":
			return strings.EqualFold(node.Value, "true"), nil
		case "!!int", "!!float":
			return json.Number(node.Value), nil
		}

		return node.Value, nil
	}

	return nil, fmt.Errorf("%w: YAML aliases are not accepted", ErrInvalid)
}
