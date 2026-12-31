package resolve

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

const (
	// Prefix is reserved for names that the agent supplies while staging.
	Prefix = "runtime."

	// Limit bounds substituted content in bytes, because short references can repeat one long value many times.
	Limit = 64 << 20
)

const (
	// InstanceID is the reserved name of the instance's UUID.
	InstanceID = "runtime.instance.id"

	// InstanceName is the reserved name of the instance's readable label.
	InstanceName = "runtime.instance.name"

	// InstanceOrdinal is the reserved name of the instance's position among its target's replicas.
	InstanceOrdinal = "runtime.instance.ordinal"

	// AgentID is the reserved name of the UUID of the agent that runs the instance.
	AgentID = "runtime.agent.id"

	// AgentName is the reserved name of that agent's readable name.
	AgentName = "runtime.agent.name"

	// MachineAddress is the reserved name of the address where other machines reach the instance's host ports.
	MachineAddress = "runtime.machine.address"

	// MemoryLimit is the reserved name of the most memory the application may use, in whole mebibytes. It has no value
	// when the workload sets neither a limit nor a reservation.
	MemoryLimit = "runtime.memory.limit"

	// PortPrefix precedes the name of a workload port. The value is its port on the machine.
	PortPrefix = "runtime.port."
)

var (
	// ErrUndefined reports a reference without a value.
	ErrUndefined = errors.New("undefined variables")

	// ErrLimit reports substituted content larger than Limit.
	ErrLimit = errors.New("substituted content is too large")
)

// Reference is one ${name} in a template. Start and End bound the whole expression.
type Reference struct {
	Name string

	Start, End int
}

// Template is text that may contain references. Path identifies it in errors.
type Template struct {
	Path string

	Content []byte
}

// Undefined names a variable without a definition and every place that refers to it.
type Undefined struct {
	Name string

	Paths []string
}

// ReservedVariableNames returns every name the agent supplies for any workload, in sorted order. It also supplies one
// below PortPrefix for each port the workload declares, and MemoryLimit when the workload limits memory.
func ReservedVariableNames() []string {
	return []string{AgentID, AgentName, InstanceID, InstanceName, InstanceOrdinal, MachineAddress}
}

// ValidVariableName reports whether a name can be referenced: segments of lowercase letters, digits, and hyphens,
// joined by dots.
func ValidVariableName(name string) bool {
	return name != "" && matchVariableName([]byte(name)) == len(name)
}

// matchVariableName returns the length of the valid name that the text begins with, or zero.
func matchVariableName(text []byte) int {
	length := 0

	for index, letter := range text {
		if letter >= 'a' && letter <= 'z' || letter >= '0' && letter <= '9' || letter == '-' {
			length = index + 1

			continue
		}

		// A dot joins two segments, so it needs a name character directly before it and another after it.
		if letter != '.' || index == 0 || length != index {
			break
		}
	}

	return length
}

// Scan returns the references in order. Escaped references and text such as ${HOME} are not references.
func Scan(content []byte) []Reference {
	var references []Reference

	scanTemplateText(content, func(reference Reference) {
		if reference.Name != "" {
			references = append(references, reference)
		}
	})

	return references
}

// Locate returns everything in a template that Substitute replaces, in order. A reference without a name is an escape,
// which becomes ${.
func Locate(content []byte) []Reference {
	var places []Reference

	scanTemplateText(content, func(reference Reference) {
		places = append(places, reference)
	})

	return places
}

// Escape changes literal text so that Substitute gives back exactly that text. Text that Substitute leaves alone, such
// as ${HOME}, stays as it is.
func Escape(content []byte) []byte {
	places := Locate(content)

	if len(places) == 0 {
		return content
	}

	output := make([]byte, 0, len(content)+len(places))
	cursor := 0

	for _, place := range places {
		output = append(output, content[cursor:place.Start]...)
		output = append(output, '$')
		cursor = place.Start
	}

	return append(output, content[cursor:]...)
}

// scanTemplateText visits every reference and every escape. An escape has no name.
func scanTemplateText(content []byte, visit func(Reference)) {
	for offset := 0; offset < len(content); {
		found := bytes.IndexByte(content[offset:], '$')

		if found < 0 {
			return
		}

		offset += found

		rest := content[offset:]

		if bytes.HasPrefix(rest, []byte("$${")) {
			visit(Reference{Start: offset, End: offset + 3})

			offset += 3

			continue
		}

		if !bytes.HasPrefix(rest, []byte("${")) {
			offset++

			continue
		}

		length := matchVariableName(rest[2:])
		end := 2 + length

		if length == 0 || end == len(rest) || rest[end] != '}' {
			offset += 2

			continue
		}

		visit(Reference{Name: string(rest[2:end]), Start: offset, End: offset + end + 1})

		offset += end + 1
	}
}

// Escape returns a template that Substitute turns into exactly this content, whatever the content holds. It returns the
// content itself when nothing in it needs escaping.
func Escape(content []byte) []byte {
	var output []byte

	cursor := 0

	scanTemplateText(content, func(reference Reference) {
		output = append(output, content[cursor:reference.Start]...)
		output = append(output, '$')
		cursor = reference.Start
	})

	if output == nil {
		return content
	}

	return append(output, content[cursor:]...)
}

// Substitute replaces every reference with its exact value and $${ with ${. Values are not expanded again. It fails
// with ErrUndefined, naming every missing variable, and its errors never contain a value.
func Substitute(content []byte, values map[string]string) ([]byte, error) {
	missing := map[string]bool{}
	size := len(content)
	found := false

	scanTemplateText(content, func(reference Reference) {
		value, ok := values[reference.Name]

		found = true

		if reference.Name == "" {
			value = "${"
		} else if !ok {
			missing[reference.Name] = true
		}

		size += len(value) - (reference.End - reference.Start)
	})

	if len(missing) > 0 {
		return nil, fmt.Errorf("%w: %s", ErrUndefined, strings.Join(slices.Sorted(maps.Keys(missing)), ", "))
	}

	if size > Limit {
		return nil, ErrLimit
	}

	if !found {
		return content, nil
	}

	output := make([]byte, 0, size)
	cursor := 0

	scanTemplateText(content, func(reference Reference) {
		output = append(output, content[cursor:reference.Start]...)
		cursor = reference.End

		if reference.Name == "" {
			output = append(output, "${"...)
		} else {
			output = append(output, values[reference.Name]...)
		}
	})

	return append(output, content[cursor:]...), nil
}

// FindUndefinedVariables checks template files and workload environment values, which appear in the returned paths as
// workload:environment.KEY. Names that the agent supplies count as defined. Names and paths are sorted.
func FindUndefinedVariables(templates []Template, environment map[string]string, defined map[string]bool) []Undefined {
	return selectUndefinedNames(collectReferencePaths(templates, environment), defined)
}

func collectReferencePaths(templates []Template, environment map[string]string) map[string][]string {
	places := map[string][]string{}

	record := func(path string, content []byte) {
		for _, reference := range Scan(content) {
			paths := places[reference.Name]

			if len(paths) == 0 || paths[len(paths)-1] != path {
				places[reference.Name] = append(paths, path)
			}
		}
	}

	for _, template := range templates {
		record(template.Path, template.Content)
	}

	for key, value := range environment {
		record("workload:environment."+key, []byte(value))
	}

	return places
}

func selectUndefinedNames(places map[string][]string, defined map[string]bool) []Undefined {
	var missing []Undefined

	reserved := ReservedVariableNames()

	for _, name := range slices.Sorted(maps.Keys(places)) {
		if defined[name] || slices.Contains(reserved, name) {
			continue
		}

		paths := slices.Sorted(slices.Values(places[name]))

		missing = append(missing, Undefined{Name: name, Paths: slices.Compact(paths)})
	}

	return missing
}
