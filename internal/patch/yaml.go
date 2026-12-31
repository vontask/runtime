package patch

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v3"
)

type yamlDocument struct {
	source []byte

	// file is nil when the document holds only comments or nothing. Such a document reads as an empty mapping.
	file *yaml.Node

	root *node
}

var yamlLine = regexp.MustCompile(`line (\d+)`)

func parseYAML(source []byte) (document, error) {
	if hasDirective(source) {
		return nil, newError(CodeDocument, nil, "YAML directives are not supported")
	}

	decoder := yaml.NewDecoder(bytes.NewReader(source))

	var file yaml.Node

	err := decoder.Decode(&file)

	if errors.Is(err, io.EOF) {
		return &yamlDocument{source: source, root: newMapping()}, nil
	}

	if err != nil {
		return nil, yamlError(err)
	}

	var extra yaml.Node

	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err != nil {
			return nil, yamlError(err)
		}

		return nil, newError(CodeDocument, nil, "the file holds several YAML documents")
	}

	if file.Kind != yaml.DocumentNode || len(file.Content) != 1 {
		return &yamlDocument{source: source, root: newMapping()}, nil
	}

	reader := yamlReader{anchors: map[string]bool{}}
	root, err := reader.read(file.Content[0], 1)

	if err != nil {
		return nil, err
	}

	return &yamlDocument{source: source, file: &file, root: root}, nil
}

func hasDirective(source []byte) bool {
	for line := range bytes.Lines(source) {
		trimmed := bytes.TrimSpace(line)

		if len(trimmed) == 0 || trimmed[0] == '#' {
			continue
		}

		return line[0] == '%'
	}

	return false
}

// yamlError drops the parser's text, which can quote the document.
func yamlError(err error) error {
	failure := &Error{Code: CodeDocument, Reason: "the text is not valid YAML", Malformed: true}
	found := yamlLine.FindStringSubmatch(err.Error())

	if found != nil {
		failure.Line, _ = strconv.Atoi(found[1])
	}

	return failure
}

type yamlReader struct {
	anchors map[string]bool
}

func (reader *yamlReader) read(source *yaml.Node, depth int) (*node, error) {
	if depth > MaxDepth {
		return nil, newError(CodeSize, nil, "the document nests more than 100 levels")
	}

	// Two anchors with one name make the meaning of an alias depend on key order.
	if source.Anchor != "" {
		if reader.anchors[source.Anchor] {
			return nil, sourceError(source, "an anchor is defined twice")
		}

		reader.anchors[source.Anchor] = true
	}

	var value *node
	var err error

	switch source.Kind {
	case yaml.MappingNode:
		value, err = reader.mapping(source, depth)
	case yaml.SequenceNode:
		value, err = reader.sequence(source, depth)
	case yaml.ScalarNode:
		value, err = reader.scalar(source)
	case yaml.AliasNode:
		value = &node{mark: "*" + source.Value, bound: true}
	default:
		err = sourceError(source, "the document has an unknown structure")
	}

	if err != nil {
		return nil, err
	}

	if source.Anchor != "" {
		value.bound = true
		value.mark = "&" + source.Anchor + value.mark
	}

	value.source = source

	return value, nil
}

func sourceError(source *yaml.Node, reason string) error {
	return &Error{Code: CodeDocument, Line: source.Line, Reason: reason}
}

func (reader *yamlReader) mapping(source *yaml.Node, depth int) (*node, error) {
	mapping := newMapping()

	mapping.mark = customTag(source, "!!map")

	for index := 0; index < len(source.Content); index += 2 {
		key := source.Content[index]

		if key.Kind != yaml.ScalarNode || customKey(key) {
			return nil, sourceError(key, "a mapping key is not a plain value")
		}

		if key.Anchor != "" || key.ShortTag() == "!!merge" {
			mapping.bound = true
		}

		if mapping.lookup(key.Value) != nil {
			return nil, sourceError(key, "a key is defined twice")
		}

		value, err := reader.read(source.Content[index+1], depth+1)

		if err != nil {
			return nil, err
		}

		mapping.assign(key.Value, value)
	}

	return mapping, nil
}

func (reader *yamlReader) sequence(source *yaml.Node, depth int) (*node, error) {
	list := &node{kind: kindList, mark: customTag(source, "!!seq")}

	for _, content := range source.Content {
		item, err := reader.read(content, depth+1)

		if err != nil {
			return nil, err
		}

		list.items = append(list.items, item)
	}

	return list, nil
}

func (reader *yamlReader) scalar(source *yaml.Node) (*node, error) {
	text := source.Value

	switch tag := source.ShortTag(); tag {
	case "!!null":
		return &node{kind: kindNull}, nil
	case "!!str", "!!timestamp":
		// YAML 1.2 has no dates, and most applications read an unquoted date as text.
		return newString(text), nil
	case "!!bool":
		lower := strings.ToLower(text)

		if lower != "true" && lower != "false" {
			return nil, sourceError(source, "a tagged value does not match its type")
		}

		return &node{kind: kindBool, text: lower}, nil
	case "!!int", "!!float":
		return numberYAML(source)
	default:
		value := newString(text)

		value.mark = tag

		return value, nil
	}
}

func numberYAML(source *yaml.Node) (*node, error) {
	lower := strings.TrimPrefix(strings.ToLower(source.Value), "+")

	switch lower {
	case ".inf", "-.inf", ".nan":
		return &node{kind: kindNumber, text: lower, mark: "special"}, nil
	}

	var number any

	// An explicit tag may sit on text that the type cannot hold.
	if source.Decode(&number) != nil {
		return nil, sourceError(source, "a tagged value does not match its type")
	}

	float, ok := number.(float64)

	if !ok {
		return newNumber(fmt.Sprint(number)), nil
	}

	// The written digits can be more precise than the decoded number.
	if literal := decimalLiteral(lower, false); jsontext.Value(literal).IsValid() {
		return newNumber(literal), nil
	}

	return newNumber(strconv.FormatFloat(float, 'g', -1, 64)), nil
}

func customTag(source *yaml.Node, standard string) string {
	if tag := source.ShortTag(); tag != standard {
		return tag
	}

	return ""
}

func customKey(key *yaml.Node) bool {
	switch key.ShortTag() {
	case "!!str", "!!int", "!!float", "!!bool", "!!null", "!!timestamp", "!!merge":
		return false
	}

	return true
}

func (document *yamlDocument) tree() *node {
	return document.root
}

func (document *yamlDocument) rewrite(target *node) ([]byte, error) {
	indent, compact := document.measure()
	file := document.file
	known := collectLines(file)

	if file == nil {
		file = &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{createYAML(target)}}
	} else {
		root, err := syncYAML(file.Content[0], document.root, target)

		if err != nil {
			return nil, err
		}

		file.Content[0] = root
	}

	nameNulls(file, false)

	content, written, err := encodeYAML(file, indent, compact)

	// The library cannot reproduce every unquoted scalar, such as a block with odd trailing lines or a lone question
	// mark in a flow list. Quoting them keeps their values at the cost of their style.
	if err != nil || !equalNodes(written.root, target) {
		quoteFragile(file)

		content, written, err = encodeYAML(file, indent, compact)
	}

	if err != nil {
		return nil, err
	}

	if err := document.protect(known, collectLines(file), collectLines(written.file)); err != nil {
		return nil, err
	}

	content = document.prefix(content)

	if bytes.Contains(document.source, []byte("\r\n")) {
		content = bytes.ReplaceAll(content, []byte("\n"), []byte("\r\n"))
	}

	return content, nil
}

// encodeYAML also returns the output parsed again.
func encodeYAML(file *yaml.Node, indent int, compact bool) ([]byte, *yamlDocument, error) {
	var output bytes.Buffer

	encoder := yaml.NewEncoder(&output)

	encoder.SetIndent(indent)

	if compact {
		encoder.CompactSeqIndent()
	}

	if encoder.Encode(file) != nil || encoder.Close() != nil {
		return nil, nil, newError(CodeDocument, nil, "the changed document cannot be written as YAML")
	}

	written, err := parseYAML(output.Bytes())

	if err != nil {
		return nil, nil, newError(CodeDocument, nil, "the changed document cannot be written as YAML")
	}

	return output.Bytes(), written.(*yamlDocument), nil
}

func quoteFragile(source *yaml.Node) {
	if source.Kind == yaml.ScalarNode {
		block := source.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0
		plain := source.Style == 0 && source.ShortTag() == "!!str"

		if block && !fitsBlock(source.Value) || plain && strings.ContainsAny(source.Value, "?:#,[]{}&*!|>'\"%@`\n") {
			source.Style = source.Style&^(yaml.LiteralStyle|yaml.FoldedStyle) | yaml.DoubleQuotedStyle
		}
	}

	for index, content := range source.Content {
		if source.Kind == yaml.MappingNode && index%2 == 0 && strings.Contains(content.Value, "\n") {
			content.Style = yaml.DoubleQuotedStyle
		}

		quoteFragile(content)
	}
}

// nameNulls spells out empty nulls in flow containers. The encoder would write them as empty strings.
func nameNulls(source *yaml.Node, flow bool) {
	if flow && source.Kind == yaml.ScalarNode && source.Value == "" && source.ShortTag() == "!!null" {
		source.Value = "null"
	}

	for index, content := range source.Content {
		// A key is identified by its text, which must stay empty.
		if source.Kind != yaml.MappingNode || index%2 == 1 {
			nameNulls(content, flow || source.Style&yaml.FlowStyle != 0)
		}
	}
}

// protect refuses a change when the YAML library would drop a comment, as it does around some empty list items.
// Comments inside removed values are in known but not in kept, and may go.
func (document *yamlDocument) protect(known, kept, written map[string]bool) error {
	if document.file == nil {
		return nil
	}

	for line := range bytes.Lines(document.source) {
		if text := string(bytes.TrimSpace(line)); strings.HasPrefix(text, "#") && !known[text] {
			kept[text] = true
		}
	}

	for text := range kept {
		if strings.HasPrefix(text, "#") && !written[text] {
			return newError(CodeDocument, nil, "the change would lose a comment")
		}
	}

	return nil
}

// collectLines returns the trimmed lines of every comment and scalar.
func collectLines(source *yaml.Node) map[string]bool {
	lines := map[string]bool{}

	var visit func(source *yaml.Node)

	visit = func(source *yaml.Node) {
		for _, text := range []string{source.HeadComment, source.LineComment, source.FootComment, source.Value} {
			for line := range strings.Lines(text) {
				lines[strings.TrimSpace(line)] = true
			}
		}

		for _, content := range source.Content {
			visit(content)
		}
	}

	if source != nil {
		visit(source)
	}

	return lines
}

// prefix restores what the encoder leaves out: a leading document marker, or the comments of an empty file.
func (document *yamlDocument) prefix(content []byte) []byte {
	if document.file == nil {
		prefix := bytes.ReplaceAll(document.source, []byte("\r\n"), []byte("\n"))

		if len(prefix) > 0 && prefix[len(prefix)-1] != '\n' {
			prefix = append(prefix, '\n')
		}

		return append(prefix, content...)
	}

	if bytes.HasPrefix(document.source, []byte("---")) {
		return append([]byte("---\n"), content...)
	}

	return content
}

// measure reads the indentation from the first nested block. The encoder accepts widths from two to nine.
func (document *yamlDocument) measure() (int, bool) {
	indent := 0
	compact := false
	settled := false

	if document.file == nil {
		return 2, false
	}

	var visit func(source *yaml.Node, column int)

	visit = func(source *yaml.Node, column int) {
		if source.Style&yaml.FlowStyle != 0 || indent != 0 && settled {
			return
		}

		// A tag or anchor on the key's line hides where the block itself begins.
		if column > 0 && len(source.Content) > 0 && source.Style&yaml.TaggedStyle == 0 && source.Anchor == "" {
			offset := source.Column - column

			if source.Kind == yaml.SequenceNode && !settled {
				settled = true
				compact = offset == 0
			}

			if offset > 0 && indent == 0 {
				indent = offset
			}
		}

		if source.Kind == yaml.SequenceNode {
			for _, item := range source.Content {
				visit(item, 0)
			}

			return
		}

		for index := 0; index+1 < len(source.Content); index += 2 {
			visit(source.Content[index+1], source.Content[index].Column)
		}
	}

	visit(document.file.Content[0], 0)

	if indent < 2 || indent > 9 {
		indent = 2
	}

	return indent, compact
}

// syncYAML changes the parsed YAML in place, so that comments and styles stay with every value that remains.
func syncYAML(output *yaml.Node, source *node, target *node) (*yaml.Node, error) {
	if source == target || equalNodes(source, target) {
		return output, nil
	}

	if source.kind == target.kind && source.mark == target.mark {
		switch source.kind {
		case kindMapping:
			return output, syncMapping(output, source, target)
		case kindList:
			return output, syncSequence(output, source, target)
		}
	}

	created := createYAML(target)

	if source.kind == kindString && target.kind == kindString && created.Style&yaml.LiteralStyle == 0 {
		created.Style |= output.Style & (yaml.SingleQuotedStyle | yaml.DoubleQuotedStyle)
	}

	if created.Style&yaml.DoubleQuotedStyle != 0 {
		created.Style &^= yaml.SingleQuotedStyle
	}

	created.HeadComment = joinComments(output.HeadComment, created.HeadComment)
	created.FootComment = joinComments(output.FootComment, created.FootComment)

	if created.LineComment == "" {
		created.LineComment = output.LineComment
	}

	return created, nil
}

func syncMapping(output *yaml.Node, source *node, target *node) error {
	content := make([]*yaml.Node, 0, 2*len(target.index))
	carried := ""

	for index, field := range source.fields {
		key := output.Content[2*index]
		value := target.lookup(field.name)

		if value == nil {
			carried = joinComments(carried, key.HeadComment)
			carried = joinComments(carried, key.FootComment)

			continue
		}

		updated, err := syncYAML(output.Content[2*index+1], field.value, value)

		if err != nil {
			return err
		}

		if len(updated.Content) > 0 && updated.Style&yaml.FlowStyle == 0 && updated.LineComment != "" {
			key.HeadComment = joinComments(key.HeadComment, updated.LineComment)
			updated.LineComment = ""
		}

		key.HeadComment = joinComments(carried, key.HeadComment)
		content = append(content, key, updated)
		carried = ""
	}

	for _, field := range target.present() {
		if source.lookup(field.name) != nil {
			continue
		}

		key := createKey(field.name, output)

		key.HeadComment = carried
		content = append(content, key, createYAML(field.value))
		carried = ""
	}

	if carried != "" {
		if len(content) > 0 {
			last := content[len(content)-2]

			last.FootComment = joinComments(last.FootComment, carried)
		} else {
			output.HeadComment = joinComments(output.HeadComment, carried)
		}
	}

	resetStyle(output)

	output.Content = content

	return nil
}

func syncSequence(output *yaml.Node, source *node, target *node) error {
	order := alignItems(source, target)
	content := make([]*yaml.Node, 0, len(target.items))
	carried := ""
	next := 0

	for index, item := range target.items {
		position := order[index]

		if position < 0 {
			content = append(content, createYAML(item))

			continue
		}

		for ; next < position; next++ {
			carried = joinComments(carried, output.Content[next].HeadComment)
			carried = joinComments(carried, output.Content[next].FootComment)
		}

		updated, err := syncYAML(output.Content[position], source.items[position], item)

		if err != nil {
			return err
		}

		updated.HeadComment = joinComments(carried, updated.HeadComment)
		content = append(content, updated)
		carried = ""
		next = position + 1
	}

	for ; next < len(output.Content); next++ {
		carried = joinComments(carried, output.Content[next].HeadComment)
		carried = joinComments(carried, output.Content[next].FootComment)
	}

	if carried != "" {
		if len(content) > 0 {
			last := content[len(content)-1]

			last.FootComment = joinComments(last.FootComment, carried)
		} else {
			output.HeadComment = joinComments(output.HeadComment, carried)
		}
	}

	resetStyle(output)

	output.Content = content

	return nil
}

// resetStyle lets a container written as {} or [] grow in block style.
func resetStyle(output *yaml.Node) {
	if len(output.Content) == 0 {
		output.Style &^= yaml.FlowStyle
	}
}

func joinComments(first string, second string) string {
	if first == "" || second == "" {
		return first + second
	}

	return first + "\n" + second
}

// createYAML reuses the parsed form of a value that came from another document, including its comments.
func createYAML(value *node) *yaml.Node {
	if source, ok := value.source.(*yaml.Node); ok && value.origin == nil {
		return source
	}

	switch value.kind {
	case kindBool:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: value.text}
	case kindNumber:
		return createNumber(value)
	case kindString:
		return createText(value)
	case kindList:
		list := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}

		for _, item := range value.items {
			list.Content = append(list.Content, createYAML(item))
		}

		return list
	case kindMapping:
		mapping := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}

		for _, field := range value.present() {
			mapping.Content = append(mapping.Content, createText(newString(field.name)), createYAML(field.value))
		}

		return mapping
	}

	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}
}

// createNumber writes exponents as YAML 1.1 requires. Its parsers read 1e5 as text.
func createNumber(value *node) *yaml.Node {
	mantissa, exponent, scientific := strings.Cut(strings.ToLower(value.literal), "e")

	if !scientific {
		created := &yaml.Node{Kind: yaml.ScalarNode, Value: mantissa}

		// The library reads integers beyond 64 bits as floats, and a tag that disagrees would be written out.
		created.Tag = created.ShortTag()

		return created
	}

	if !strings.Contains(mantissa, ".") {
		mantissa += ".0"
	}

	if exponent[0] != '-' && exponent[0] != '+' {
		exponent = "+" + exponent
	}

	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!float", Value: mantissa + "e" + exponent}
}

func createText(value *node) *yaml.Node {
	created := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value.text}

	if fitsBlock(value.text) {
		created.Style = yaml.LiteralStyle

		return created
	}

	if needsQuotes(value.text) {
		created.Style = yaml.DoubleQuotedStyle
	}

	return created
}

// fitsBlock is false for text whose line breaks or edges a literal block could alter.
func fitsBlock(text string) bool {
	if !strings.Contains(text, "\n") || strings.TrimSpace(text) == "" || strings.ContainsAny(text[:1], " \t\n") {
		return false
	}

	for line := range strings.Lines(text) {
		content := strings.TrimSuffix(line, "\n")

		if hasControl(content) || content != strings.TrimRight(content, " \t") {
			return false
		}
	}

	return true
}

func hasControl(text string) bool {
	return strings.ContainsFunc(text, func(letter rune) bool {
		return unicode.IsControl(letter) || letter == 0x2028 || letter == 0x2029 || letter == 0xfeff
	})
}

// needsQuotes also covers words and times that YAML 1.1 parsers read as booleans and numbers.
func needsQuotes(text string) bool {
	switch strings.ToLower(text) {
	case "", "y", "n", "yes", "no", "on", "off", "=", "<<":
		return true
	}

	return hasControl(text) || strings.TrimSpace(text) != text || isSexagesimal(text)
}

var sexagesimal = regexp.MustCompile(`^[-+]?[0-9][0-9_]*(?::[0-5]?[0-9])+(?:\.[0-9_]*)?$`)

func isSexagesimal(text string) bool {
	return sexagesimal.MatchString(text)
}

// createKey writes a key such as 7 unquoted when every existing key of the mapping has the same type.
func createKey(name string, holder *yaml.Node) *yaml.Node {
	key := createText(newString(name))
	plain := yaml.Node{Kind: yaml.ScalarNode, Value: name}
	tag := plain.ShortTag()

	if name == "" || tag == "!!str" || len(holder.Content) == 0 {
		return key
	}

	for index := 0; index < len(holder.Content); index += 2 {
		if holder.Content[index].ShortTag() != tag {
			return key
		}
	}

	return &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: name}
}
