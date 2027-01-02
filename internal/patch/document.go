// Package patch applies, derives, and reconciles semantic changes to structured configuration files.
package patch

import (
	"bytes"
	"path"
	"strings"
	"unicode/utf8"
)

const (
	// MaxSize bounds every document and encoded patch, in bytes.
	MaxSize = 1 << 20

	// MaxDepth bounds how deeply mappings and lists may nest.
	MaxDepth = 100

	// MaxOperations bounds the operations in one patch.
	MaxOperations = 10_000
)

// Format is a structured text format.
type Format string

const (
	FormatYAML Format = "yaml"

	FormatJSON Format = "json"

	FormatTOML Format = "toml"

	FormatProperties Format = "properties"
)

// document is a parsed source file. Rewriting takes a clone of the tree with changes made to it, and keeps the source
// text of everything the change did not touch as far as the format allows.
type document interface {
	tree() *node

	rewrite(target *node) ([]byte, error)
}

// DetectFormat chooses a format from the file extension.
func DetectFormat(name string) (Format, error) {
	switch strings.ToLower(path.Ext(name)) {
	case ".yaml", ".yml":
		return FormatYAML, nil
	case ".json":
		return FormatJSON, nil
	case ".toml":
		return FormatTOML, nil
	case ".properties":
		return FormatProperties, nil
	}

	return "", &Error{Code: CodeFormat, Reason: "only YAML, JSON, TOML, and properties files can be overridden"}
}

// TrimMark removes a leading UTF-8 byte order mark. Call it only for structured text, never for binary content.
func TrimMark(content []byte) []byte {
	return bytes.TrimPrefix(content, []byte("\ufeff"))
}

func parseDocument(format Format, content []byte) (document, error) {
	if len(content) > MaxSize {
		return nil, newError(CodeSize, nil, "the document exceeds 1 MiB")
	}

	text := TrimMark(content)

	if !utf8.Valid(text) {
		return nil, newError(CodeDocument, nil, "the document is not valid UTF-8")
	}

	switch format {
	case FormatYAML:
		return parseYAML(text)
	case FormatJSON:
		return parseJSON(text)
	case FormatTOML:
		return parseTOML(text)
	case FormatProperties:
		return parseProperties(text)
	}

	return nil, newError(CodeFormat, nil, "unknown document format")
}

// renderDocument returns the original bytes when the target equals the parsed source. Otherwise it parses its own
// output again, so a formatting defect becomes an error instead of a silently different configuration.
func renderDocument(format Format, original []byte, source document, target *node) ([]byte, error) {
	if equalNodes(source.tree(), target) {
		return original, nil
	}

	if err := checkValues(format, target, nil); err != nil {
		return nil, err
	}

	if err := checkBindings(source.tree(), target, nil); err != nil {
		return nil, err
	}

	content, err := source.rewrite(target)

	if err != nil {
		return nil, err
	}

	if len(content) > MaxSize {
		return nil, newError(CodeSize, nil, "the changed document exceeds 1 MiB")
	}

	written, err := parseDocument(format, content)

	if err != nil || !equalNodes(written.tree(), target) {
		return nil, newError(CodeDocument, nil, "the change cannot be written without altering other values")
	}

	return content, nil
}

// checkBindings rejects a change that would alter, copy, or remove a YAML anchor, alias, or merge key.
func checkBindings(source *node, target *node, path []string) error {
	if source == target || source != nil && target != nil && equalNodes(source, target) {
		return nil
	}

	if source != nil && target != nil && !source.bound && !target.bound && source.kind == target.kind {
		switch source.kind {
		case kindMapping:
			return checkFields(source, target, path)
		case kindList:
			return checkItems(source, target, path)
		}
	}

	if source.binds() || target.binds() {
		return bindingError(path)
	}

	return nil
}

func bindingError(path []string) error {
	return newError(CodeDocument, path, "the change crosses a YAML anchor, alias, or merge key")
}

func checkFields(source *node, target *node, path []string) error {
	for _, field := range source.fields {
		nested := extendPath(path, keyPart(field.name))

		if err := checkBindings(field.value, target.lookup(field.name), nested); err != nil {
			return err
		}
	}

	for _, field := range target.present() {
		if source.lookup(field.name) != nil || !field.value.binds() {
			continue
		}

		return bindingError(extendPath(path, keyPart(field.name)))
	}

	return nil
}

func checkItems(source *node, target *node, path []string) error {
	order := alignItems(source, target)
	kept := make([]bool, len(source.items))
	nested := extendPath(path, listPart)

	for index, item := range target.items {
		var origin *node

		if order[index] >= 0 {
			origin = source.items[order[index]]
			kept[order[index]] = true
		}

		if err := checkBindings(origin, item, nested); err != nil {
			return err
		}
	}

	for index, item := range source.items {
		if !kept[index] && item.binds() {
			return bindingError(nested)
		}
	}

	return nil
}
