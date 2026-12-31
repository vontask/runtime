package contract

import (
	"fmt"
	"net/http"
	"slices"

	"github.com/getkin/kin-openapi/openapi3"
)

// bounded is the extension that states what limits the length of a list without pages.
const bounded = "x-bounded"

const media = "application/json"

// Review returns what the contract leaves undocumented: a failure without the structured error, or a list that has
// neither pages nor a stated bound.
func Review(document *openapi3.T) []string {
	var problems []string

	for place, found := range routes(document) {
		answers := found.operation.Responses.Map()
		fallback := answers["default"]

		if fallback == nil || fallback.Ref != "#/components/responses/Error" {
			problems = append(problems, place+": the default response is not the structured error")
		}

		for status, answer := range answers {
			if status[0] >= '4' && status[0] <= '9' && answer.Ref != "#/components/responses/Error" {
				problems = append(problems, fmt.Sprintf("%s: response %s is not the structured error", place, status))
			}
		}

		if len(lists(found)) == 0 || paged(found) {
			continue
		}

		for _, schema := range lists(found) {
			if reason, _ := schema.Extensions[bounded].(string); reason == "" {
				problems = append(problems, place+": the list has no pages and does not state what bounds it")
			}
		}
	}

	slices.Sort(problems)

	return slices.Compact(problems)
}

// lists returns the schemas of successful answers that are lists or have one as a property.
func lists(route route) []*openapi3.Schema {
	var result []*openapi3.Schema

	for status, answer := range route.operation.Responses.Map() {
		content := answer.Value.Content[media]

		if status[0] != '2' || content == nil {
			continue
		}

		schema := content.Schema.Value
		listed := schema.Type.Is(openapi3.TypeArray)

		for _, property := range schema.Properties {
			listed = listed || property.Value.Type.Is(openapi3.TypeArray)
		}

		if listed {
			result = append(result, schema)
		}
	}

	return result
}

// paged reports whether the operation takes the size and cursor of a page and returns the next cursor. An operation
// that takes a body has them there.
func paged(route route) bool {
	accepts := func(name string) bool {
		if route.inputs[openapi3.ParameterInQuery+" "+name] != nil {
			return true
		}

		body := route.operation.RequestBody

		if body == nil || body.Value.Content[media] == nil {
			return false
		}

		return body.Value.Content[media].Schema.Value.Properties[name] != nil
	}

	answer := route.operation.Responses.Value("200")

	// A request that changes something may do as much of it at once as the server chooses.
	sized := accepts("limit") || route.method != http.MethodGet

	if !sized || !accepts("cursor") || answer == nil || answer.Value.Content[media] == nil {
		return false
	}

	return answer.Value.Content[media].Schema.Value.Properties["nextCursor"] != nil
}
