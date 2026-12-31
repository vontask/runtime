package contract

import (
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
)

// placeholder matches a path parameter, whose name is not part of the address.
var placeholder = regexp.MustCompile(`\{[^{}]*}`)

// route is an operation together with what its path and document add to it.
type route struct {
	method string

	operation *openapi3.Operation

	// inputs holds every parameter by where it is sent and its name. Path parameters are known by their position.
	inputs map[string]*openapi3.Parameter

	// proofs holds the ways to authenticate. It is empty when anyone may call the operation.
	proofs []string
}

// Compare names every change that can break a client that works with the earlier contract. The names are stable and
// sorted. A component that several operations share is named once for requests and once for responses.
func Compare(before, after *openapi3.T) []string {
	comparison := comparison{changes: map[string]struct{}{}, visited: map[visit]struct{}{}}

	comparison.document(before, after)

	return slices.Sorted(maps.Keys(comparison.changes))
}

type comparison struct {
	changes map[string]struct{}

	visited map[visit]struct{}
}

func (comparison *comparison) note(place, format string, values ...any) {
	comparison.changes[place+": "+fmt.Sprintf(format, values...)] = struct{}{}
}

func (comparison *comparison) document(before, after *openapi3.T) {
	if old, now := address(before), address(after); old != now {
		comparison.note("servers", "address changed from %s to %s", old, now)
	}

	existing, current := routes(before), routes(after)

	for place, old := range existing {
		now, found := current[place]

		if !found {
			comparison.note(place, "operation removed")

			continue
		}

		comparison.operation(place, old, now)
	}
}

func (comparison *comparison) operation(place string, before, after route) {
	old, now := before.operation, after.operation

	if old.OperationID != now.OperationID {
		comparison.note(place, "operation ID changed from %s to %s", old.OperationID, now.OperationID)
	}

	comparison.proofs(place, before.proofs, after.proofs)

	comparison.inputs(place, before.inputs, after.inputs)

	comparison.body(place, old.RequestBody, now.RequestBody)

	comparison.answers(place, old.Responses, now.Responses)

	if !paged(before) && paged(after) {
		comparison.note(place, "list became paginated")
	}
}

func (comparison *comparison) proofs(place string, before, after []string) {
	if len(after) == 0 {
		return
	}

	if len(before) == 0 {
		comparison.note(place, "authentication became required")

		return
	}

	for _, proof := range before {
		if !slices.Contains(after, proof) {
			comparison.note(place, "authentication by %s removed", proof)
		}
	}
}

func (comparison *comparison) inputs(place string, before, after map[string]*openapi3.Parameter) {
	for name, old := range before {
		now, found := after[name]

		if !found {
			comparison.note(place, "%s parameter removed", name)

			continue
		}

		if now.Required && !old.Required {
			comparison.note(place, "%s parameter became required", name)
		}

		comparison.schema(place+" "+name+" parameter", old.Schema, now.Schema, true)
	}

	for name, now := range after {
		if _, found := before[name]; !found && now.Required {
			comparison.note(place, "required %s parameter added", name)
		}
	}
}

func (comparison *comparison) body(place string, before, after *openapi3.RequestBodyRef) {
	switch {
	case before == nil && after == nil:
		return
	case before == nil:
		if after.Value.Required {
			comparison.note(place, "required request body added")
		}

		return
	case after == nil:
		comparison.note(place, "request body removed")

		return
	}

	if after.Value.Required && !before.Value.Required {
		comparison.note(place, "request body became required")
	}

	comparison.content(place+" request", before.Value.Content, after.Value.Content, true)
}

func (comparison *comparison) answers(place string, before, after *openapi3.Responses) {
	existing, current := before.Map(), after.Map()

	for status, old := range existing {
		now, found := current[status]

		if !found {
			comparison.note(place, "response %s removed", status)

			continue
		}

		title := place + " response " + status

		for name := range old.Value.Headers {
			if _, found := now.Value.Headers[name]; !found {
				comparison.note(title, "header %s removed", name)
			}
		}

		comparison.content(title, old.Value.Content, now.Value.Content, false)
	}

	// Any failure is covered by the structured default. A new success is something no client expects.
	for status := range current {
		if _, found := existing[status]; !found && (status[0] == '2' || status[0] == '3') {
			comparison.note(place, "response %s added", status)
		}
	}
}

func (comparison *comparison) content(place string, before, after openapi3.Content, sent bool) {
	for kind, old := range before {
		now, found := after[kind]

		if !found {
			comparison.note(place, "content type %s removed", kind)

			continue
		}

		comparison.schema(place, old.Schema, now.Schema, sent)
	}
}

func address(document *openapi3.T) string {
	addresses := make([]string, len(document.Servers))

	for index, server := range document.Servers {
		addresses[index] = server.URL
	}

	return strings.Join(addresses, ", ")
}

func routes(document *openapi3.T) map[string]route {
	result := map[string]route{}

	for path, item := range document.Paths.Map() {
		for method, operation := range item.Operations() {
			result[method+" "+placeholder.ReplaceAllString(path, "{}")] = route{
				method:    method,
				operation: operation,
				inputs:    inputs(path, item.Parameters, operation.Parameters),
				proofs:    proofs(document, operation),
			}
		}
	}

	return result
}

// inputs lets a parameter of the operation replace the one that its path declares with the same name.
func inputs(path string, lists ...openapi3.Parameters) map[string]*openapi3.Parameter {
	result := map[string]*openapi3.Parameter{}
	positions := placeholder.FindAllString(path, -1)

	for _, list := range lists {
		for _, parameter := range list {
			value := parameter.Value
			name := value.In + " " + value.Name

			switch value.In {
			case openapi3.ParameterInPath:
				name = fmt.Sprintf("path %d", slices.Index(positions, "{"+value.Name+"}")+1)
			case openapi3.ParameterInHeader:
				name = value.In + " " + http.CanonicalHeaderKey(value.Name)
			}

			result[name] = value
		}
	}

	return result
}

func proofs(document *openapi3.T, operation *openapi3.Operation) []string {
	requirements := document.Security

	if operation.Security != nil {
		requirements = *operation.Security
	}

	result := make([]string, len(requirements))

	for index, requirement := range requirements {
		result[index] = strings.Join(slices.Sorted(maps.Keys(requirement)), " and ")

		// An empty alternative admits everyone.
		if result[index] == "" {
			return nil
		}
	}

	return result
}
