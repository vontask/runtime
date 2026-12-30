package patch

import (
	"bytes"
	"cmp"
	"regexp"
	"slices"
	"strings"
)

// edit replaces a source range. An edit with an empty range inserts.
type edit struct {
	start, end int

	text string

	// lines marks whole statements, which must begin on a new line, and section also separates them by a blank line.
	lines, section bool
}

type tomlEditor struct {
	document *tomlDocument

	edits []edit

	ending string
}

func (document *tomlDocument) tree() *node {
	return document.root
}

func (document *tomlDocument) rewrite(target *node) ([]byte, error) {
	editor := tomlEditor{document: document, ending: detectEnding(document.source)}

	editor.syncTable(document.root, target)

	return editor.applyEdits(), nil
}

func (editor *tomlEditor) applyEdits() []byte {
	source := editor.document.source

	slices.SortStableFunc(editor.edits, func(left edit, right edit) int {
		return cmp.Compare(left.start, right.start)
	})

	var output bytes.Buffer

	cursor := 0

	for _, edit := range editor.edits {
		if edit.start > cursor {
			output.Write(source[cursor:edit.start])

			cursor = edit.start
		}

		if edit.lines && output.Len() > 0 {
			if !bytes.HasSuffix(output.Bytes(), []byte("\n")) {
				output.WriteString(editor.ending)
			}

			if edit.section && !bytes.HasSuffix(output.Bytes(), []byte("\n"+editor.ending)) {
				output.WriteString(editor.ending)
			}
		}

		output.WriteString(edit.text)

		cursor = max(cursor, edit.end)

		if edit.section && cursor < len(source) && !bytes.HasPrefix(source[cursor:], []byte(editor.ending)) {
			output.WriteString(editor.ending)
		}
	}

	output.Write(source[cursor:])

	return output.Bytes()
}

// syncTable records children before the table's own insertions, because insertions at one offset keep their order and a
// child's statements must precede any new section.
func (editor *tomlEditor) syncTable(source *node, target *node) {
	var added []*field

	kept := 0

	for _, child := range source.fields {
		value := target.lookup(child.name)

		if value == nil {
			editor.removeValue(child.value)

			continue
		}

		if equalNodes(child.value, value) || editor.syncChild(child.value, value) {
			kept++

			continue
		}

		editor.removeValue(child.value)

		added = append(added, &field{name: child.name, value: value})
	}

	for _, field := range target.present() {
		if source.lookup(field.name) == nil {
			added = append(added, field)
		}
	}

	if len(added) > 0 || kept == 0 && len(source.fields) > 0 {
		editor.insertFields(source, added)
	}
}

// syncChild returns false when the child cannot keep its written form.
func (editor *tomlEditor) syncChild(source *node, target *node) bool {
	position := source.layout()

	switch position.form {
	case formInline:
		editor.edits = append(editor.edits, edit{
			start: position.start,
			end:   position.end,
			text:  editor.updateInline(source, target),
		})

		return true
	case formTables:
		return editor.syncTables(source, target)
	}

	if target.kind != kindMapping {
		return false
	}

	editor.syncTable(source, target)

	return true
}

func (editor *tomlEditor) syncTables(source *node, target *node) bool {
	if !isTabular(target) {
		return false
	}

	order := alignItems(source, target)
	kept := make([]bool, len(source.items))
	fresh := len(order)

	for index, position := range order {
		if position < 0 {
			fresh = min(fresh, index)

			continue
		}

		if index > fresh {
			return false
		}

		kept[position] = true
	}

	for index, item := range source.items {
		if !kept[index] {
			editor.removeValue(item)
		}
	}

	for index, item := range target.items[:fresh] {
		editor.syncTable(source.items[order[index]], item)
	}

	path := source.layout().path

	for _, item := range target.items[fresh:] {
		editor.insertSection(findEnd(source), editor.renderSection("[["+joinKeys(path)+"]]", path, item))
	}

	return true
}

func isTabular(value *node) bool {
	return value.kind == kindList && len(value.items) > 0 && !slices.ContainsFunc(value.items, func(item *node) bool {
		return item.kind != kindMapping
	})
}

// removeValue deletes the statements and sections that define a value. Comments between sections stay.
func (editor *tomlEditor) removeValue(source *node) {
	position := source.layout()

	switch position.form {
	case formInline:
		editor.edits = append(editor.edits, edit{start: position.first, end: position.last})

		return
	case formHeader:
		editor.edits = append(editor.edits, edit{start: position.head, end: position.tail})
	}

	for _, item := range source.items {
		editor.removeValue(item)
	}

	for _, field := range source.fields {
		editor.removeValue(field.value)
	}
}

// findEnd returns the end of the last statement that belongs to a table or anything beneath it.
func findEnd(source *node) int {
	position := source.layout()

	if position.form == formInline {
		return position.last
	}

	end := position.tail

	for _, item := range source.items {
		end = max(end, findEnd(item))
	}

	for _, field := range source.fields {
		end = max(end, findEnd(field.value))
	}

	return end
}

// insertFields adds fields to a table. Without any, it writes out an empty table that nothing else defines.
func (editor *tomlEditor) insertFields(source *node, added []*field) {
	position := source.layout()

	if position.form == formDotted {
		editor.insertDotted(position, added)

		return
	}

	var lines strings.Builder
	var tables []*field

	for _, field := range added {
		if field.value.kind == kindMapping || isTabular(field.value) && wasTabular(source, field) {
			tables = append(tables, field)

			continue
		}

		lines.WriteString(joinKeys([]string{field.name}) + " = " + renderInline(field.value) + editor.ending)
	}

	end := findEnd(source)

	if source == editor.document.root {
		end = len(editor.document.source)
	}

	if position.form == formImplicit && (lines.Len() > 0 || len(tables) == 0) {
		editor.insertSection(end, "["+joinKeys(position.path)+"]"+editor.ending+lines.String())
	} else if lines.Len() > 0 {
		editor.insertLines(source, lines.String())
	}

	for _, field := range tables {
		path := append(position.path[:len(position.path):len(position.path)], field.name)

		if field.value.kind == kindMapping {
			editor.insertSection(end, editor.renderSection("["+joinKeys(path)+"]", path, field.value))

			continue
		}

		for _, item := range field.value.items {
			editor.insertSection(end, editor.renderSection("[["+joinKeys(path)+"]]", path, item))
		}
	}
}

// wasTabular keeps array tables in the form their author chose.
func wasTabular(source *node, added *field) bool {
	if existing := source.lookup(added.name); existing != nil && existing.layout().form == formTables {
		return true
	}

	position, ok := added.value.source.(*layout)

	return ok && position.form == formTables
}

func (editor *tomlEditor) insertDotted(position *layout, added []*field) {
	var lines strings.Builder

	for _, field := range added {
		path := append(position.prefix[:len(position.prefix):len(position.prefix)], field.name)

		lines.WriteString(joinKeys(path) + " = " + renderInline(field.value) + editor.ending)
	}

	if len(added) == 0 {
		lines.WriteString(joinKeys(position.prefix) + " = {}" + editor.ending)
	}

	editor.edits = append(editor.edits, edit{
		start: position.tail,
		end:   position.tail,
		text:  lines.String(),
		lines: true,
	})
}

func (editor *tomlEditor) insertLines(source *node, text string) {
	document := editor.document
	offset := source.layout().tail

	if source != document.root || offset > 0 {
		editor.edits = append(editor.edits, edit{start: offset, end: offset, text: text, lines: true})

		return
	}

	// A root key must come before every header, and before the comment that introduces the first one.
	offset = len(document.source)

	if document.header >= 0 {
		offset = document.header
	}

	for document.header >= 0 && offset > 0 {
		previous := bytes.LastIndexByte(document.source[:offset-1], '\n') + 1

		if !bytes.HasPrefix(bytes.TrimLeft(document.source[previous:offset], " \t"), []byte("#")) {
			break
		}

		offset = previous
	}

	editor.edits = append(editor.edits, edit{start: offset, end: offset, text: text, lines: true, section: true})
}

func (editor *tomlEditor) insertSection(offset int, text string) {
	editor.edits = append(editor.edits, edit{start: offset, end: offset, text: text, lines: true, section: true})
}

// renderSection writes plain values under the header and nested mappings as sections of their own.
func (editor *tomlEditor) renderSection(header string, path []string, value *node) string {
	var lines strings.Builder
	var sections []string

	for _, field := range value.present() {
		if field.value.kind != kindMapping {
			lines.WriteString(joinKeys([]string{field.name}) + " = " + renderInline(field.value) + editor.ending)

			continue
		}

		nested := append(path[:len(path):len(path)], field.name)

		sections = append(sections, editor.renderSection("["+joinKeys(nested)+"]", nested, field.value))
	}

	if lines.Len() > 0 || len(sections) == 0 || strings.HasPrefix(header, "[[") {
		sections = append([]string{header + editor.ending + lines.String()}, sections...)
	}

	return strings.Join(sections, editor.ending)
}

func joinKeys(names []string) string {
	quoted := make([]string, len(names))

	for index, name := range names {
		quoted[index] = name

		if !isBare(name) {
			quoted[index] = quoteString(name)
		}
	}

	return strings.Join(quoted, ".")
}

// quoteString relies on JSON escapes being valid in TOML. Only the delete character needs an escape that JSON omits.
func quoteString(text string) string {
	return strings.ReplaceAll(string(quoteText(text)), "\x7f", `\u007F`)
}

func renderInline(value *node) string {
	if value.mark != "" {
		return value.text
	}

	switch value.kind {
	case kindString:
		return quoteString(value.text)
	case kindNumber:
		return value.literal
	case kindList:
		items := make([]string, len(value.items))

		for index, item := range value.items {
			items[index] = renderInline(item)
		}

		return "[" + strings.Join(items, ", ") + "]"
	case kindMapping:
		var entries []string

		for _, field := range value.present() {
			entries = append(entries, joinKeys([]string{field.name})+" = "+renderInline(field.value))
		}

		return joinTable(entries)
	}

	return value.text
}

func joinTable(entries []string) string {
	if len(entries) == 0 {
		return "{}"
	}

	return "{ " + strings.Join(entries, ", ") + " }"
}

// updateInline keeps the source text of every part of an inline value that did not change.
func (editor *tomlEditor) updateInline(source *node, target *node) string {
	position := source.layout()

	if equalNodes(source, target) {
		return string(editor.document.source[position.start:position.end])
	}

	if source.kind != target.kind || position.mixed {
		return renderInline(target)
	}

	switch source.kind {
	case kindMapping:
		return editor.updateTable(source, target)
	case kindList:
		return editor.updateList(source, target)
	}

	return renderInline(target)
}

func (editor *tomlEditor) updateTable(source *node, target *node) string {
	var entries []string

	for _, field := range source.fields {
		value := target.lookup(field.name)

		if value == nil {
			continue
		}

		position := field.value.layout()
		key := string(editor.document.source[position.entry:position.start])

		entries = append(entries, key+editor.updateInline(field.value, value))
	}

	for _, field := range target.present() {
		if source.lookup(field.name) == nil {
			entries = append(entries, joinKeys([]string{field.name})+" = "+renderInline(field.value))
		}
	}

	return joinTable(entries)
}

func (editor *tomlEditor) updateList(source *node, target *node) string {
	position := source.layout()
	text := editor.document.source[position.start:position.end]
	order := alignItems(source, target)

	if len(source.items) == 0 && !bytes.ContainsRune(text, '#') {
		return renderInline(target)
	}

	if bytes.ContainsRune(text, '\n') {
		return editor.updateLines(source, target, order)
	}

	items := make([]string, len(target.items))

	for index, item := range target.items {
		if order[index] < 0 {
			items[index] = renderInline(item)
		} else {
			items[index] = editor.updateInline(source.items[order[index]], item)
		}
	}

	padding := ""

	if text[1] == ' ' && len(items) > 0 {
		padding = " "
	}

	return "[" + padding + strings.Join(items, ", ") + padding + "]"
}

var trailingLine = regexp.MustCompile(`^[ \t]*(#[^\n]*)?\r?\n`)

// updateLines edits a list that spans lines. Each item owns the text from the previous item's comma and trailing
// comment to its own, so a comment on a line survives unless its item is removed.
func (editor *tomlEditor) updateLines(source *node, target *node, order []int) string {
	text := editor.document.source
	position := source.layout()
	bounds := make([]int, len(source.items)+1)

	bounds[0] = position.start + 1
	bounds[0] += len(trailingLine.Find(text[bounds[0]:position.end]))

	for index, item := range source.items {
		end := max(item.layout().end, item.layout().comma)

		bounds[index+1] = end + len(trailingLine.Find(text[end:position.end]))
	}

	indent := editor.detectIndent(source)

	var output strings.Builder

	output.Write(text[position.start:bounds[0]])

	next := 0

	for index, item := range target.items {
		last := index == len(target.items)-1

		if order[index] < 0 {
			editor.appendItem(&output, indent, renderInline(item), last)

			continue
		}

		for ; next < order[index]; next++ {
			output.WriteString(keepComments(text[bounds[next]:source.items[next].layout().entry]))
		}

		origin := source.items[next]
		location := origin.layout()

		output.Write(text[bounds[next]:location.entry])
		output.WriteString(editor.updateInline(origin, item))

		if location.comma == 0 && !last {
			output.WriteByte(',')
		}

		output.Write(text[location.end:bounds[next+1]])

		next++
	}

	for ; next < len(source.items); next++ {
		output.WriteString(keepComments(text[bounds[next]:source.items[next].layout().entry]))
	}

	output.Write(text[bounds[len(source.items)]:position.end])

	return output.String()
}

func (editor *tomlEditor) appendItem(output *strings.Builder, indent string, text string, last bool) {
	if strings.HasSuffix(output.String(), "\n") {
		output.WriteString(indent + text + "," + editor.ending)

		return
	}

	if strings.HasSuffix(output.String(), ",") {
		output.WriteByte(' ')
	}

	output.WriteString(text)

	if !last {
		output.WriteString(", ")
	}
}

// keepComments returns the whole comment lines that lead a removed item.
func keepComments(lead []byte) string {
	if !bytes.ContainsRune(lead, '#') {
		return ""
	}

	return string(lead[:bytes.LastIndexByte(lead, '\n')+1])
}

func (editor *tomlEditor) detectIndent(source *node) string {
	for _, item := range source.items {
		entry := item.layout().entry
		line := editor.document.source[:entry]

		line = line[bytes.LastIndexByte(line, '\n')+1:]

		if len(bytes.TrimLeft(line, " \t")) == 0 {
			return string(line)
		}
	}

	return "    "
}
