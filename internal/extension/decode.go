package extension

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"reflect"
	"strconv"
	"strings"
)

type nodeKind uint8

const (
	nodeObject nodeKind = iota
	nodeArray
	nodeString
	nodeNumber
	nodeBool
	nodeNull
)

type jsonMember struct {
	key   string
	value jsonNode
}

type jsonNode struct {
	kind    nodeKind
	members []jsonMember
	items   []jsonNode
	text    string
	boolean bool
}

const (
	maxJSONDepth = 128
	maxJSONNodes = 100_000
)

type jsonLimits struct {
	depth int
	nodes int
}

// parseJSON reads one JSON value, recording duplicate object keys with their paths.
func parseJSON(data []byte) (jsonNode, []Problem, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))

	decoder.UseNumber()

	limits := &jsonLimits{}
	node, problems, err := readJSONNode(decoder, "", limits, 0)

	if err != nil {
		return jsonNode{}, nil, err
	}

	if _, err := decoder.Token(); err != io.EOF {
		if err == nil {
			return jsonNode{}, nil, fmt.Errorf("unexpected data after the document")
		}

		return jsonNode{}, nil, err
	}

	return node, problems, nil
}

func readJSONNode(decoder *json.Decoder, path string, limits *jsonLimits, depth int) (jsonNode, []Problem, error) {
	if depth > maxJSONDepth {
		return jsonNode{}, nil, fmt.Errorf("document is nested more than %d levels", maxJSONDepth)
	}

	limits.nodes++

	if limits.nodes > maxJSONNodes {
		return jsonNode{}, nil, fmt.Errorf("document has more than %d values", maxJSONNodes)
	}

	token, err := decoder.Token()

	if err != nil {
		return jsonNode{}, nil, err
	}

	switch value := token.(type) {
	case json.Delim:
		switch value {
		case '{':
			return readJSONObject(decoder, path, limits, depth+1)
		case '[':
			return readJSONArray(decoder, path, limits, depth+1)
		default:
			return jsonNode{}, nil, fmt.Errorf("unexpected delimiter %q", value)
		}
	case string:
		return jsonNode{kind: nodeString, text: value}, nil, nil
	case json.Number:
		return jsonNode{kind: nodeNumber, text: value.String()}, nil, nil
	case bool:
		return jsonNode{kind: nodeBool, boolean: value}, nil, nil
	case nil:
		return jsonNode{kind: nodeNull}, nil, nil
	default:
		return jsonNode{}, nil, fmt.Errorf("unexpected token %v", token)
	}
}

func readJSONObject(decoder *json.Decoder, path string, limits *jsonLimits, depth int) (jsonNode, []Problem, error) {
	node := jsonNode{kind: nodeObject}
	seen := map[string]bool{}
	var problems []Problem

	for decoder.More() {
		token, err := decoder.Token()

		if err != nil {
			return jsonNode{}, nil, err
		}

		key, ok := token.(string)

		if !ok {
			return jsonNode{}, nil, fmt.Errorf("object key is not a string")
		}

		propertyPath := pointerJoin(path, key)

		if seen[key] {
			problems = append(problems, Problem{Path: propertyPath, Message: "duplicate property"})
		}

		seen[key] = true

		child, childProblems, err := readJSONNode(decoder, propertyPath, limits, depth)

		if err != nil {
			return jsonNode{}, nil, err
		}

		problems = append(problems, childProblems...)
		node.members = append(node.members, jsonMember{key: key, value: child})
	}

	if _, err := decoder.Token(); err != nil {
		return jsonNode{}, nil, err
	}

	return node, problems, nil
}

func readJSONArray(decoder *json.Decoder, path string, limits *jsonLimits, depth int) (jsonNode, []Problem, error) {
	node := jsonNode{kind: nodeArray}
	var problems []Problem

	for index := 0; decoder.More(); index++ {
		item, childProblems, err := readJSONNode(decoder, pointerJoin(path, strconv.Itoa(index)), limits, depth)

		if err != nil {
			return jsonNode{}, nil, err
		}

		problems = append(problems, childProblems...)
		node.items = append(node.items, item)
	}

	if _, err := decoder.Token(); err != nil {
		return jsonNode{}, nil, err
	}

	return node, problems, nil
}

func pointerJoin(base, token string) string {
	escaped := strings.ReplaceAll(token, "~", "~0")
	escaped = strings.ReplaceAll(escaped, "/", "~1")

	return base + "/" + escaped
}

// decodeNode copies a parsed JSON tree into target, collecting every type and unknown-field problem.
func decodeNode(node jsonNode, target reflect.Value, path string, problems *[]Problem) {
	for target.Kind() == reflect.Pointer {
		if node.kind == nodeNull {
			target.Set(reflect.Zero(target.Type()))

			return
		}

		if target.IsNil() {
			target.Set(reflect.New(target.Type().Elem()))
		}

		target = target.Elem()
	}

	switch target.Kind() {
	case reflect.Struct:
		decodeStruct(node, target, path, problems)
	case reflect.Slice:
		decodeSlice(node, target, path, problems)
	case reflect.Map:
		decodeMap(node, target, path, problems)
	case reflect.String:
		if node.kind != nodeString {
			*problems = append(*problems, typeProblem(path, "string", node.kind))

			return
		}

		target.SetString(node.text)
	case reflect.Bool:
		if node.kind != nodeBool {
			*problems = append(*problems, typeProblem(path, "boolean", node.kind))

			return
		}

		target.SetBool(node.boolean)
	case reflect.Int, reflect.Int64:
		value, ok := integerValue(node)

		if !ok {
			*problems = append(*problems, typeProblem(path, "integer", node.kind))

			return
		}

		if target.OverflowInt(value) {
			*problems = append(*problems, Problem{Path: path, Message: "integer is out of range"})

			return
		}

		target.SetInt(value)
	case reflect.Float64:
		value, ok := floatValue(node)

		if !ok {
			*problems = append(*problems, typeProblem(path, "number", node.kind))

			return
		}

		target.SetFloat(value)
	case reflect.Interface:
		decodeInterface(node, target, path, problems)
	default:
		*problems = append(*problems, Problem{Path: path, Message: "unsupported manifest field"})
	}
}

func decodeStruct(node jsonNode, target reflect.Value, path string, problems *[]Problem) {
	if node.kind != nodeObject {
		*problems = append(*problems, typeProblem(path, "object", node.kind))

		return
	}

	fields := map[string]int{}

	for index := 0; index < target.NumField(); index++ {
		field := target.Type().Field(index)

		if !field.IsExported() {
			continue
		}

		name := field.Name

		if tag := field.Tag.Get("json"); tag != "" {
			parts := strings.Split(tag, ",")

			if parts[0] == "-" {
				continue
			}

			if parts[0] != "" {
				name = parts[0]
			}
		}

		fields[name] = index
	}

	for _, member := range node.members {
		index, known := fields[member.key]
		childPath := pointerJoin(path, member.key)

		if !known {
			*problems = append(*problems, Problem{Path: childPath, Message: "unknown property"})

			continue
		}

		decodeNode(member.value, target.Field(index), childPath, problems)
	}
}

func decodeSlice(node jsonNode, target reflect.Value, path string, problems *[]Problem) {
	if node.kind != nodeArray {
		*problems = append(*problems, typeProblem(path, "array", node.kind))

		return
	}

	slice := reflect.MakeSlice(target.Type(), len(node.items), len(node.items))

	for index, item := range node.items {
		decodeNode(item, slice.Index(index), pointerJoin(path, strconv.Itoa(index)), problems)
	}

	target.Set(slice)
}

func decodeMap(node jsonNode, target reflect.Value, path string, problems *[]Problem) {
	if node.kind != nodeObject {
		*problems = append(*problems, typeProblem(path, "object", node.kind))

		return
	}

	mapping := reflect.MakeMapWithSize(target.Type(), len(node.members))

	for _, member := range node.members {
		value := reflect.New(target.Type().Elem()).Elem()

		decodeNode(member.value, value, pointerJoin(path, member.key), problems)
		mapping.SetMapIndex(reflect.ValueOf(member.key), value)
	}

	target.Set(mapping)
}

func decodeInterface(node jsonNode, target reflect.Value, path string, problems *[]Problem) {
	switch node.kind {
	case nodeString:
		target.Set(reflect.ValueOf(node.text))
	case nodeNumber:
		target.Set(reflect.ValueOf(json.Number(node.text)))
	case nodeBool:
		target.Set(reflect.ValueOf(node.boolean))
	default:
		*problems = append(*problems, typeProblem(path, "string, number, or boolean", node.kind))
	}
}

func integerValue(node jsonNode) (int64, bool) {
	if node.kind != nodeNumber {
		return 0, false
	}

	rational, ok := new(big.Rat).SetString(node.text)

	if !ok || !rational.IsInt() || !rational.Num().IsInt64() {
		return 0, false
	}

	return rational.Num().Int64(), true
}

func floatValue(node jsonNode) (float64, bool) {
	if node.kind != nodeNumber {
		return 0, false
	}

	rational, ok := new(big.Rat).SetString(node.text)

	if !ok {
		return 0, false
	}

	value, _ := rational.Float64()

	return value, true
}

func typeProblem(path, expected string, actual nodeKind) Problem {
	return Problem{Path: path, Message: "expected " + expected + ", found " + kindName(actual)}
}

func kindName(kind nodeKind) string {
	switch kind {
	case nodeObject:
		return "object"
	case nodeArray:
		return "array"
	case nodeString:
		return "string"
	case nodeNumber:
		return "number"
	case nodeBool:
		return "boolean"
	default:
		return "null"
	}
}

// DecodeManifest strictly decodes and validates a manifest. It reports every problem it finds.
func DecodeManifest(data []byte) (*Manifest, error) {
	node, problems, err := parseJSON(data)

	if err != nil {
		return nil, &ValidationError{Problems: []Problem{{Path: "", Message: "invalid JSON: " + err.Error()}}}
	}

	var manifest Manifest

	decodeNode(node, reflect.ValueOf(&manifest).Elem(), "", &problems)

	manifestProblems := manifest.ValidateProblems()

	problems = append(problems, manifestProblems...)

	if len(problems) > 0 {
		return nil, &ValidationError{Problems: problems}
	}

	return &manifest, nil
}
