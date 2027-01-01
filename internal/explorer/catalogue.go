// Package explorer searches, describes, and prepares calls of the public API's operations from the embedded contract. It
// decides from the contract alone what a generic client, such as an assistant, has to leave alone.
package explorer

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/vontask/runtime/api"
)

// Fault is a refusal that happened before anything was sent.
type Fault struct {
	Code string

	Message string

	Next string
}

func (fault *Fault) Error() string {
	return fault.Code + ": " + fault.Message
}

// Catalogue holds the operations of one contract, ordered by path.
type Catalogue struct {
	document *openapi3.T

	operations []*Operation
}

// Load reads the embedded contract once, because parsing it takes noticeable time.
var Load = sync.OnceValues(func() (*Catalogue, error) { return Parse(api.Document) })

// Parse reads a contract.
func Parse(content []byte) (*Catalogue, error) {
	document, err := openapi3.NewLoader().LoadFromData(content)

	if err != nil {
		return nil, fmt.Errorf("load the contract: %w", err)
	}

	catalogue := &Catalogue{document: document}
	routes := document.Paths.Map()

	for _, route := range slices.Sorted(maps.Keys(routes)) {
		item := routes[route]
		methods := item.Operations()

		for _, method := range slices.Sorted(maps.Keys(methods)) {
			catalogue.operations = append(catalogue.operations, assemble(method, route, item, methods[method]))
		}
	}

	return catalogue, nil
}

// All returns every operation.
func (catalogue *Catalogue) All() []*Operation {
	return slices.Clone(catalogue.operations)
}

// Find returns the operation with this identifier.
func (catalogue *Catalogue) Find(name string) (*Operation, error) {
	for _, operation := range catalogue.operations {
		if operation.Name == name {
			return operation, nil
		}
	}

	return nil, &Fault{
		Code:    "not_found",
		Message: fmt.Sprintf("The API has no operation %q.", name),
		Next:    "Search the operations and use an operationId exactly as it is listed.",
	}
}

// Search returns the operations with all words, best matches first. If none has all of them, it returns those with any.
// Without words it returns every operation of the tag.
func (catalogue *Catalogue) Search(query, tag string) []*Operation {
	type match struct {
		operation *Operation
		score     int
	}

	var complete, partial []match

	words := strings.Fields(strings.ToLower(query))

	for _, operation := range catalogue.operations {
		if tag != "" && !slices.Contains(operation.Tags, tag) {
			continue
		}

		found, score := operation.rank(words)

		switch {
		case found == len(words):
			complete = append(complete, match{operation, score})
		case found > 0:
			partial = append(partial, match{operation, score})
		}
	}

	if len(complete) == 0 {
		complete = partial
	}

	slices.SortStableFunc(complete, func(left, right match) int { return cmp.Compare(right.score, left.score) })

	operations := make([]*Operation, len(complete))

	for index, entry := range complete {
		operations[index] = entry.operation
	}

	return operations
}

// Component describes one named schema of the contract.
func (catalogue *Catalogue) Component(name string, limit int) (map[string]any, error) {
	schema := catalogue.document.Components.Schemas[name]

	if schema == nil {
		return nil, &Fault{
			Code:    "not_found",
			Message: fmt.Sprintf("The API has no schema %q.", name),
			Next:    "Use the name that a description gives for an omitted schema.",
		}
	}

	return fit(limit, func(depth int) map[string]any {
		return map[string]any{"name": name, "schema": outline(schema, depth)}
	}), nil
}

// separate splits an identifier at its capitals, so that "release hold" finds releaseHold.
func separate(name string) string {
	var words strings.Builder

	for _, symbol := range name {
		if unicode.IsUpper(symbol) {
			words.WriteByte(' ')
		}

		words.WriteRune(unicode.ToLower(symbol))
	}

	return words.String()
}
