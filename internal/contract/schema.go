package contract

import (
	"cmp"
	"fmt"
	"path"
	"reflect"
	"slices"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
)

// visit is a pair of components that was compared already. Components can refer to themselves.
type visit struct {
	before string

	after string

	sent bool
}

// schema compares what clients send with one rule and what they receive with the opposite one: a request may only
// become more permissive, and a response may only promise more.
func (comparison *comparison) schema(place string, before, after *openapi3.SchemaRef, sent bool) {
	if before == nil && after == nil {
		return
	}

	if before == nil || after == nil {
		if (before == nil) == sent {
			comparison.note(place, "schema changed")
		}

		return
	}

	if before.Ref != "" {
		current := visit{before: before.Ref, after: after.Ref, sent: sent}

		if _, found := comparison.visited[current]; found {
			return
		}

		comparison.visited[current] = struct{}{}

		place = "schema " + path.Base(before.Ref) + " in responses"

		if sent {
			place = "schema " + path.Base(before.Ref) + " in requests"
		}
	}

	old, now := before.Value, after.Value

	comparison.kind(place, old, now, sent)

	comparison.choices(place, old, now, sent)

	if sent {
		comparison.limits(place, old, now)
	}

	comparison.properties(place, old, now, sent)

	comparison.extras(place, old.AdditionalProperties, now.AdditionalProperties, sent)

	if old.Items != nil || now.Items != nil {
		comparison.schema(place+" item", old.Items, now.Items, sent)
	}

	comparison.parts(place, "allOf", old.AllOf, now.AllOf, sent)

	comparison.parts(place, "oneOf", old.OneOf, now.OneOf, sent)

	comparison.parts(place, "anyOf", old.AnyOf, now.AnyOf, sent)
}

func (comparison *comparison) kind(place string, before, after *openapi3.Schema, sent bool) {
	old, now := title(before), title(after)

	if old != now {
		// Every integer is a number, so a request may widen and a response may narrow.
		widened := old == openapi3.TypeInteger && now == openapi3.TypeNumber
		narrowed := old == openapi3.TypeNumber && now == openapi3.TypeInteger

		if (!sent || (!widened && now != "any")) && (sent || !narrowed) {
			comparison.note(place, "type changed from %s to %s", old, now)
		}
	}

	if before.Format != after.Format && (!sent || after.Format != "") {
		comparison.note(place, "format changed from %s to %s", named(before.Format), named(after.Format))
	}

	if sent && before.Nullable && !after.Nullable {
		comparison.note(place, "null is no longer accepted")
	}

	if !sent && after.Nullable && !before.Nullable {
		comparison.note(place, "null became possible")
	}

	if sent && !reflect.DeepEqual(before.Default, after.Default) {
		comparison.note(place, "default changed from %v to %v", before.Default, after.Default)
	}
}

// choices ignores a new value in a response, because clients must accept values that they do not know.
func (comparison *comparison) choices(place string, before, after *openapi3.Schema, sent bool) {
	if !sent {
		return
	}

	if len(before.Enum) == 0 && len(after.Enum) > 0 {
		comparison.note(place, "values became limited")

		return
	}

	if len(after.Enum) == 0 {
		return
	}

	for _, value := range before.Enum {
		if !slices.Contains(after.Enum, value) {
			comparison.note(place, "value %v removed", value)
		}
	}
}

func (comparison *comparison) limits(place string, before, after *openapi3.Schema) {
	raised := func(name string, old, now uint64) {
		if now > old {
			comparison.note(place, "%s raised from %d to %d", name, old, now)
		}
	}

	raised("minLength", before.MinLength, after.MinLength)
	raised("minItems", before.MinItems, after.MinItems)
	raised("minProperties", before.MinProps, after.MinProps)

	lowered(comparison, place, "maxLength", before.MaxLength, after.MaxLength)

	lowered(comparison, place, "maxItems", before.MaxItems, after.MaxItems)

	lowered(comparison, place, "maxProperties", before.MaxProps, after.MaxProps)

	lowered(comparison, place, "maximum", before.Max, after.Max)

	if after.Min != nil && (before.Min == nil || *after.Min > *before.Min) {
		comparison.note(place, "minimum raised to %v", *after.Min)
	}

	if after.Pattern != "" && after.Pattern != before.Pattern {
		comparison.note(place, "pattern changed to %s", after.Pattern)
	}

	if after.UniqueItems && !before.UniqueItems {
		comparison.note(place, "repeated items are no longer accepted")
	}

	if after.MultipleOf != nil && !reflect.DeepEqual(before.MultipleOf, after.MultipleOf) {
		comparison.note(place, "multipleOf changed to %v", *after.MultipleOf)
	}

	least, most := before.ExclusiveMin, before.ExclusiveMax

	if !reflect.DeepEqual(least, after.ExclusiveMin) || !reflect.DeepEqual(most, after.ExclusiveMax) {
		comparison.note(place, "exclusive limits changed")
	}
}

func (comparison *comparison) properties(place string, before, after *openapi3.Schema, sent bool) {
	for name, old := range before.Properties {
		now, found := after.Properties[name]

		if !found {
			comparison.note(place, "property %s removed", name)

			continue
		}

		if !sent && slices.Contains(before.Required, name) && !slices.Contains(after.Required, name) {
			comparison.note(place, "property %s became optional", name)
		}

		separator := " property "

		if strings.Contains(place, separator) {
			separator = "."
		}

		comparison.schema(place+separator+name, old, now, sent)
	}

	if !sent {
		return
	}

	for _, name := range after.Required {
		if slices.Contains(before.Required, name) {
			continue
		}

		if _, found := before.Properties[name]; found {
			comparison.note(place, "property %s became required", name)
		} else {
			comparison.note(place, "required property %s added", name)
		}
	}
}

// extras compares the values of maps. A schema without the keyword accepts anything.
func (comparison *comparison) extras(place string, before, after openapi3.AdditionalProperties, sent bool) {
	open := func(extra openapi3.AdditionalProperties) bool { return extra.Has == nil || *extra.Has }

	if sent && open(before) && !open(after) {
		comparison.note(place, "other properties are no longer accepted")
	}

	if before.Schema != nil || after.Schema != nil {
		comparison.schema(place+" value", before.Schema, after.Schema, sent)
	}
}

func (comparison *comparison) parts(place, keyword string, before, after openapi3.SchemaRefs, sent bool) {
	if len(before) != len(after) {
		comparison.note(place, "%s changed", keyword)

		return
	}

	for index, old := range before {
		comparison.schema(fmt.Sprintf("%s %s %d", place, keyword, index+1), old, after[index], sent)
	}
}

func lowered[Number uint64 | float64](
	comparison *comparison,
	place string,
	keyword string,
	before *Number,
	after *Number,
) {
	if after != nil && (before == nil || *after < *before) {
		comparison.note(place, "%s lowered to %v", keyword, *after)
	}
}

func title(schema *openapi3.Schema) string {
	return cmp.Or(strings.Join(schema.Type.Slice(), " or "), "any")
}

func named(format string) string {
	return cmp.Or(format, "none")
}
