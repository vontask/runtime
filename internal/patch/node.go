package patch

import (
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
)

type kind uint8

const (
	kindNull kind = iota

	kindBool

	kindNumber

	kindString

	kindList

	kindMapping
)

// node is the format-independent value that operations and comparisons work on.
type node struct {
	kind kind

	// text holds a string's content, a boolean's name, or a number's canonical form, so equal numbers share a text.
	text string

	// literal is a number in JSON syntax with the precision and style of its source.
	literal string

	// mark names a type that JSON cannot express, such as a TOML date. Nodes with different marks are never equal.
	mark string

	// bound is set on YAML anchors and aliases, and on mappings that use a merge key.
	bound bool

	// hollow is set on a mapping that became empty because its keys were omitted from a comparison.
	hollow bool

	items []*node

	fields []*field

	index map[string]*field

	// origin links a cloned node to its parsed source, so that list items stay identifiable while others change.
	origin *node

	// source belongs to the format that parsed the node.
	source any
}

// field has a nil value once removed. Keeping it in place makes removal constant time.
type field struct {
	name string

	value *node
}

func newMapping() *node {
	return &node{kind: kindMapping, index: map[string]*field{}}
}

func newString(text string) *node {
	return &node{kind: kindString, text: text}
}

func newNumber(literal string) *node {
	return &node{kind: kindNumber, text: canonicalNumber(literal), literal: literal}
}

func (value *node) lookup(name string) *node {
	field, ok := value.index[name]

	if !ok {
		return nil
	}

	return field.value
}

func (value *node) assign(name string, child *node) {
	existing, ok := value.index[name]

	if ok && existing.value != nil {
		existing.value = child

		return
	}

	added := &field{name: name, value: child}

	value.index[name] = added
	value.fields = append(value.fields, added)
}

func (value *node) discard(name string) {
	existing, ok := value.index[name]

	if !ok {
		return
	}

	existing.value = nil

	delete(value.index, name)
}

func (value *node) present() []*field {
	fields := make([]*field, 0, len(value.index))

	for _, field := range value.fields {
		if field.value != nil {
			fields = append(fields, field)
		}
	}

	return fields
}

func (value *node) clone() *node {
	copied := *value

	copied.origin = value
	copied.items = make([]*node, len(value.items))

	for index, item := range value.items {
		copied.items[index] = item.clone()
	}

	if value.kind != kindMapping {
		return &copied
	}

	copied.fields = make([]*field, 0, len(value.index))
	copied.index = make(map[string]*field, len(value.index))

	for _, child := range value.fields {
		if child.value != nil {
			copied.assign(child.name, child.value.clone())
		}
	}

	return &copied
}

func (value *node) depth() int {
	deepest := 0

	for _, item := range value.items {
		deepest = max(deepest, item.depth())
	}

	for _, field := range value.fields {
		if field.value != nil {
			deepest = max(deepest, field.value.depth())
		}
	}

	return deepest + 1
}

func (value *node) binds() bool {
	if value == nil {
		return false
	}

	if value.bound || slices.ContainsFunc(value.items, (*node).binds) {
		return true
	}

	return slices.ContainsFunc(value.fields, func(field *field) bool {
		return field.value.binds()
	})
}

// equalNodes ignores mapping order and formatting. Two nil nodes are equal.
func equalNodes(left *node, right *node) bool {
	if left == nil || right == nil {
		return left == right
	}

	if left.kind != right.kind || left.text != right.text || left.mark != right.mark || left.bound != right.bound {
		return false
	}

	if len(left.index) != len(right.index) || !slices.EqualFunc(left.items, right.items, equalNodes) {
		return false
	}

	for name, field := range left.index {
		other, ok := right.index[name]

		if !ok || !equalNodes(field.value, other.value) {
			return false
		}
	}

	return true
}

// alignItems returns the source index that each target item replaces, or -1 for a new item. Indexes only increase.
func alignItems(source *node, target *node) []int {
	order := slices.Repeat([]int{-1}, len(target.items))
	positions := make(map[*node]int, len(source.items))

	for index, item := range source.items {
		positions[item] = index
	}

	traced := false
	previous := -1

	for index, item := range target.items {
		position, ok := positions[item.origin]

		if !ok {
			position, ok = positions[item]
		}

		if ok && position > previous {
			order[index] = position
			previous = position
			traced = true
		}
	}

	if traced {
		return order
	}

	start := 0
	limit := min(len(source.items), len(target.items))

	for start < limit && equalNodes(source.items[start], target.items[start]) {
		order[start] = start
		start++
	}

	shift := len(source.items) - len(target.items)
	end := len(target.items)

	for end > start && end+shift > start && equalNodes(source.items[end+shift-1], target.items[end-1]) {
		end--
		order[end] = end + shift
	}

	// One changed item in an otherwise equal list is an edit of that item.
	if end-start == 1 && shift == 0 {
		order[start] = start
	}

	return order
}

// canonicalNumber writes a decimal literal as its significant digits and an exponent. It never expands the exponent,
// so a short literal cannot demand a large amount of memory.
func canonicalNumber(literal string) string {
	unsigned, negative := strings.CutPrefix(literal, "-")
	mantissa, suffix, scientific := strings.Cut(strings.ToLower(unsigned), "e")
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := strings.TrimLeft(whole+fraction, "0")

	if digits == "" {
		return "0"
	}

	var exponent int64

	if scientific {
		parsed, err := strconv.ParseInt(suffix, 10, 64)

		if err != nil || parsed > math.MaxInt64/2 || parsed < math.MinInt64/2 {
			return literal
		}

		exponent = parsed
	}

	trimmed := strings.TrimRight(digits, "0")

	exponent += int64(len(digits) - len(trimmed) - len(fraction))

	sign := ""

	if negative {
		sign = "-"
	}

	return sign + trimmed + "e" + strconv.FormatInt(exponent, 10)
}

// decimalLiteral converts YAML and TOML number spellings to JSON syntax. The caller has already established that the
// text is a finite number.
func decimalLiteral(text string, integer bool) string {
	plain := strings.TrimPrefix(strings.ReplaceAll(text, "_", ""), "+")

	if integer {
		unsigned := strings.TrimPrefix(plain, "-")

		if len(unsigned) > 1 && unsigned[0] == '0' {
			if number, ok := new(big.Int).SetString(plain, 0); ok {
				return number.String()
			}
		}

		return plain
	}

	unsigned, negative := strings.CutPrefix(plain, "-")
	mantissa, exponent, scientific := strings.Cut(strings.ToLower(unsigned), "e")
	whole, fraction, fractional := strings.Cut(mantissa, ".")

	literal := strings.TrimLeft(whole, "0")

	if literal == "" {
		literal = "0"
	}

	if negative {
		literal = "-" + literal
	}

	if fraction != "" {
		literal += "." + fraction
	} else if fractional && !scientific {
		literal += ".0"
	}

	if scientific {
		literal += "e" + exponent
	}

	return literal
}

// checkValues reports the first value that the format has no way to write.
func checkValues(format Format, value *node, path []string) error {
	if value.mark == "" && !format.accepts(value, len(path)) {
		return newError(CodeValue, path, "the format cannot hold this type of value")
	}

	for _, item := range value.items {
		if err := checkValues(format, item, extendPath(path, listPart)); err != nil {
			return err
		}
	}

	for _, field := range value.present() {
		if err := checkValues(format, field.value, extendPath(path, keyPart(field.name))); err != nil {
			return err
		}
	}

	return nil
}

func (format Format) accepts(value *node, depth int) bool {
	switch format {
	case FormatProperties:
		return depth == 0 && value.kind == kindMapping || depth == 1 && value.kind == kindString
	case FormatTOML:
		if depth == 0 {
			return value.kind == kindMapping
		}

		return value.kind != kindNull && (value.kind != kindNumber || fitsTOML(value.literal))
	case FormatYAML:
		return value.kind != kindNumber || isFinite(value.literal)
	}

	return true
}

func fitsTOML(literal string) bool {
	if strings.ContainsAny(literal, ".eE") {
		return isFinite(literal)
	}

	_, err := strconv.ParseInt(literal, 10, 64)

	return err == nil
}

func isFinite(literal string) bool {
	_, err := strconv.ParseFloat(literal, 64)

	return err == nil
}
