// Package contract compares two versions of the public API contract and names the changes that break clients.
package contract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"go.yaml.in/yaml/v3"
)

// namers are the keywords whose keys are names that the contract chose, and so are never keywords themselves.
var namers = []string{
	"callbacks", "content", "headers", "parameters", "paths", "properties", "requestBodies", "responses", "schemas",
	"securitySchemes",
}

// remarks are the keywords that inform people and change nothing for a client.
var remarks = []string{"description", "example", "examples", "externalDocs", "summary", "tags"}

// Load reads a contract, or a baseline that Compact made from one.
func Load(content []byte) (*openapi3.T, error) {
	document, err := openapi3.NewLoader().LoadFromData(content)

	if err != nil {
		return nil, fmt.Errorf("load the contract: %w", err)
	}

	return document, nil
}

// Compact returns the parts of a contract that clients depend on, as JSON with one line for each path and component.
// Equal contracts have equal baselines, so a change of wording leaves the file alone.
func Compact(content []byte) ([]byte, error) {
	var document map[string]any

	if err := yaml.Unmarshal(content, &document); err != nil {
		return nil, fmt.Errorf("decode the contract: %w", err)
	}

	strip(document, false)

	var buffer bytes.Buffer

	if err := write(&buffer, document, ""); err != nil {
		return nil, fmt.Errorf("encode the baseline: %w", err)
	}

	buffer.WriteByte('\n')

	return buffer.Bytes(), nil
}

// strip removes remarks and extensions. The keys of an object that is named are not keywords.
func strip(value any, named bool) {
	switch node := value.(type) {
	case []any:
		for _, item := range node {
			strip(item, false)
		}
	case map[string]any:
		if !named {
			maps.DeleteFunc(node, func(key string, _ any) bool {
				return slices.Contains(remarks, key) || strings.HasPrefix(key, "x-")
			})
		}

		for key, item := range node {
			strip(item, !named && slices.Contains(namers, key))
		}
	}
}

// write puts the members of the document, its paths, its components, and each kind of component on lines of their own.
func write(buffer *bytes.Buffer, value any, path string) error {
	object, nested := value.(map[string]any)
	depth := strings.Count(path, "/")

	if !nested || depth > 2 || (depth > 0 && path != "/paths" && !strings.HasPrefix(path, "/components")) {
		encoder := json.NewEncoder(buffer)

		encoder.SetEscapeHTML(false)

		if err := encoder.Encode(value); err != nil {
			return err
		}

		// The encoder ends every value with a line break.
		buffer.Truncate(buffer.Len() - 1)

		return nil
	}

	buffer.WriteByte('{')

	for index, key := range slices.Sorted(maps.Keys(object)) {
		if index > 0 {
			buffer.WriteByte(',')
		}

		fmt.Fprintf(buffer, "\n%q:", key)

		// A path of the API contains slashes of its own, which would count as levels.
		if err := write(buffer, object[key], path+"/"+strings.ReplaceAll(key, "/", "~1")); err != nil {
			return err
		}
	}

	buffer.WriteString("\n}")

	return nil
}
