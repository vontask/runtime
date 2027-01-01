package explorer

import (
	"encoding/json"
	"maps"
	"slices"

	"github.com/getkin/kin-openapi/openapi3"
)

const depthCeiling = 8

// fit describes something as deep as the limit in bytes allows.
func fit(limit int, describe func(depth int) map[string]any) map[string]any {
	for depth := depthCeiling; ; depth-- {
		described := describe(depth)
		content, err := json.Marshal(described)

		if depth == 1 || (err == nil && len(content) <= limit) {
			return described
		}
	}
}

// outline expands references to a depth and then names what it leaves out.
func outline(reference *openapi3.SchemaRef, depth int) map[string]any {
	if reference == nil || reference.Value == nil {
		return map[string]any{}
	}

	schema := reference.Value
	found := map[string]any{}

	set := func(key string, value any, present bool) {
		if present {
			found[key] = value
		}
	}

	set("type", kind(schema), kind(schema) != "")
	set("format", schema.Format, schema.Format != "")
	set("description", schema.Description, schema.Description != "")
	set("enum", schema.Enum, len(schema.Enum) > 0)
	set("default", schema.Default, schema.Default != nil)
	set("nullable", true, schema.Nullable)
	set("pattern", schema.Pattern, schema.Pattern != "")
	set("minimum", schema.Min, schema.Min != nil)
	set("maximum", schema.Max, schema.Max != nil)
	set("minLength", schema.MinLength, schema.MinLength > 0)
	set("maxLength", schema.MaxLength, schema.MaxLength != nil)
	set("minItems", schema.MinItems, schema.MinItems > 0)
	set("maxItems", schema.MaxItems, schema.MaxItems != nil)
	set("uniqueItems", true, schema.UniqueItems)
	set("minProperties", schema.MinProps, schema.MinProps > 0)
	set("maxProperties", schema.MaxProps, schema.MaxProps != nil)
	set("secret", true, schema.Extensions[secretMark] == true)
	set("reservedForPeople", schema.Extensions[valuesMark], schema.Extensions[valuesMark] != nil)

	extra := schema.AdditionalProperties.Schema
	variants := map[string]openapi3.SchemaRefs{"allOf": schema.AllOf, "oneOf": schema.OneOf, "anyOf": schema.AnyOf}
	nested := len(schema.Properties) > 0 || schema.Items != nil || extra != nil

	for _, parts := range variants {
		nested = nested || len(parts) > 0
	}

	if !nested {
		return found
	}

	if depth <= 0 {
		found["omitted"] = "Too deep to show here."

		if name := named(reference); name != "" {
			found["omitted"] = "Describe the schema " + name + " to see it."
		}

		return found
	}

	if len(schema.Properties) > 0 {
		properties := make(map[string]any, len(schema.Properties))

		for name, property := range schema.Properties {
			properties[name] = outline(property, depth-1)
		}

		found["properties"] = properties
	}

	set("required", schema.Required, len(schema.Required) > 0)

	if schema.Items != nil {
		found["items"] = outline(schema.Items, depth-1)
	}

	if extra != nil {
		found["additionalProperties"] = outline(extra, depth-1)
	}

	for keyword, parts := range variants {
		if len(parts) == 0 {
			continue
		}

		listed := make([]any, len(parts))

		for index, part := range parts {
			listed[index] = outline(part, depth-1)
		}

		found[keyword] = listed
	}

	return found
}

func kind(schema *openapi3.Schema) string {
	if types := schema.Type.Slice(); len(types) > 0 {
		return types[0]
	}

	return ""
}

// members returns the properties that a value may have, including those of every combined schema. Open is true when it
// may have others too.
func members(schema *openapi3.Schema) (map[string]*openapi3.SchemaRef, bool) {
	found := maps.Clone(schema.Properties)

	if found == nil {
		found = openapi3.Schemas{}
	}

	extra := schema.AdditionalProperties
	open := extra.Schema != nil || (extra.Has != nil && *extra.Has)
	combined := slices.Concat(schema.AllOf, schema.OneOf, schema.AnyOf)

	for _, part := range combined {
		inner, loose := members(part.Value)

		open = open || loose

		for name, property := range inner {
			if _, known := found[name]; !known {
				found[name] = property
			}
		}
	}

	return found, open || len(found) == 0
}

func branches(schema *openapi3.Schema) []*openapi3.SchemaRef {
	found := slices.Concat(schema.AllOf, schema.OneOf, schema.AnyOf)

	if schema.Items != nil {
		found = append(found, schema.Items)
	}

	if extra := schema.AdditionalProperties.Schema; extra != nil {
		found = append(found, extra)
	}

	return found
}

// discloses reports whether a value of the schema can hold a secret anywhere.
func discloses(reference *openapi3.SchemaRef, seen map[*openapi3.Schema]bool) bool {
	if reference == nil || reference.Value == nil || seen[reference.Value] {
		return false
	}

	schema := reference.Value

	seen[schema] = true

	if schema.Extensions[secretMark] == true {
		return true
	}

	nested := append(branches(schema), slices.Collect(maps.Values(schema.Properties))...)

	return slices.ContainsFunc(nested, func(part *openapi3.SchemaRef) bool { return discloses(part, seen) })
}

// demands reports whether no value of the schema can do without a secret.
func demands(reference *openapi3.SchemaRef, seen map[*openapi3.Schema]bool) bool {
	if reference == nil || reference.Value == nil || seen[reference.Value] {
		return false
	}

	schema := reference.Value

	seen[schema] = true

	if schema.Extensions[secretMark] == true {
		return true
	}

	for _, name := range schema.Required {
		if demands(schema.Properties[name], seen) {
			return true
		}
	}

	return slices.ContainsFunc(schema.AllOf, func(part *openapi3.SchemaRef) bool { return demands(part, seen) })
}
