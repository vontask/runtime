package explorer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/google/uuid"
)

const problemCeiling = 10

// Arguments are the values of one call.
type Arguments struct {
	// Parameters holds path, query, and header parameters by the names in the contract.
	Parameters map[string]any

	// Body is JSON, decoded with numbers kept as json.Number. Nil means that there is none.
	Body any
}

type singleKey struct{}

// Single reports whether a request may be sent only once, because repeating a change could do it twice or hide that it
// succeeded.
func Single(ctx context.Context) bool {
	single, _ := ctx.Value(singleKey{}).(bool)

	return single
}

// Prepare checks the arguments against the contract and builds the request. An idempotency key that the operation
// accepts and the caller left out is generated. The request's header has it.
func (operation *Operation) Prepare(ctx context.Context, server string, arguments Arguments) (*http.Request, error) {
	if operation.obstacle != "" {
		return nil, &Fault{
			Code:    "not_callable",
			Message: operation.Name + " cannot be called here. " + operation.obstacle,
			Next:    "Do not look for another way. Tell the person what is needed.",
		}
	}

	checks := &inspection{}

	for _, name := range slices.Sorted(maps.Keys(arguments.Parameters)) {
		if operation.parameter(name) == nil {
			checks.note("The parameter %q does not exist. %s", name, operation.choices())
		}
	}

	route, query, header := operation.Path, url.Values{}, http.Header{}

	for _, parameter := range operation.parameters {
		values := checks.parameter(parameter, arguments.Parameters[parameter.Name])

		if len(values) == 0 {
			continue
		}

		switch parameter.In {
		case openapi3.ParameterInPath:
			route = strings.ReplaceAll(route, "{"+parameter.Name+"}", url.PathEscape(values[0]))
		case openapi3.ParameterInQuery:
			query[parameter.Name] = values
		default:
			header.Set(parameter.Name, values[0])
		}
	}

	content := operation.enclose(checks, arguments.Body)

	if err := checks.verdict(operation.Name); err != nil {
		return nil, err
	}

	base, err := url.Parse(server)

	if err != nil {
		return nil, fmt.Errorf("parse the server address: %w", err)
	}

	address, err := base.Parse("." + route)

	if err != nil {
		return nil, fmt.Errorf("build the address: %w", err)
	}

	address.RawQuery = query.Encode()

	if operation.Changes() {
		ctx = context.WithValue(ctx, singleKey{}, true)
	}

	request, err := http.NewRequestWithContext(ctx, operation.Method, address.String(), http.NoBody)

	if content != nil {
		request, err = http.NewRequestWithContext(ctx, operation.Method, address.String(), bytes.NewReader(content))
	}

	if err != nil {
		return nil, fmt.Errorf("build the request: %w", err)
	}

	request.Header = header

	request.Header.Set("Accept", jsonContent)

	if content != nil {
		request.Header.Set("Content-Type", jsonContent)
	}

	if operation.parameter(keyHeader) != nil && request.Header.Get(keyHeader) == "" {
		request.Header.Set(keyHeader, uuid.NewString())
	}

	return request, nil
}

func (operation *Operation) choices() string {
	if len(operation.parameters) == 0 {
		return "The operation takes none."
	}

	names := make([]string, len(operation.parameters))

	for index, parameter := range operation.parameters {
		names[index] = parameter.Name
	}

	return "The operation takes " + strings.Join(names, ", ") + "."
}

func (operation *Operation) enclose(checks *inspection, value any) []byte {
	body := operation.body()

	if body == nil {
		if value != nil {
			checks.note("The operation takes no body.")
		}

		return nil
	}

	if value == nil {
		if body.Required {
			checks.note("A body is required.")
		}

		return nil
	}

	schema := body.Content[jsonContent].Schema

	checks.walk("body", schema, value)
	checks.visit("body", schema.Value, value)

	content, err := json.Marshal(value)

	if err != nil {
		checks.note("The body cannot be encoded as JSON.")
	}

	return content
}

// inspection collects what is wrong with the arguments, so that a caller can correct all of it at once. It never repeats
// a value.
type inspection struct {
	problems []string
}

func (checks *inspection) note(format string, values ...any) {
	text := fmt.Sprintf(format, values...)

	if !slices.Contains(checks.problems, text) {
		checks.problems = append(checks.problems, text)
	}
}

func (checks *inspection) verdict(name string) error {
	if len(checks.problems) == 0 {
		return nil
	}

	listed := checks.problems
	omitted := len(listed) - problemCeiling

	if omitted > 0 {
		listed = append(listed[:problemCeiling:problemCeiling], fmt.Sprintf("%d more problems.", omitted))
	}

	return &Fault{
		Code:    "usage",
		Message: strings.Join(listed, " "),
		Next:    "Nothing was sent. Describe the operation " + name + " and correct the arguments.",
	}
}

// parameter returns the encoded values of a parameter, or none when it is absent.
func (checks *inspection) parameter(parameter *openapi3.Parameter, value any) []string {
	place, schema := "The parameter "+parameter.Name, parameter.Schema.Value

	if value == nil {
		if parameter.Required {
			checks.note("%s is required.", place)
		}

		return nil
	}

	if parameter.Extensions[secretMark] == true {
		checks.note("%s is refused here, because it can make a secret appear in the result.", place)

		return nil
	}

	items, element := []any{value}, schema

	if kind(schema) == openapi3.TypeArray {
		element = schema.Items.Value

		if listed, many := value.([]any); many {
			items = listed
		}
	}

	texts, converted := make([]string, 0, len(items)), make([]any, 0, len(items))

	for _, item := range items {
		text, exact, valid := convert(kind(element), item)

		if !valid {
			checks.note("%s must be of the type %s.", place, kind(element))

			return nil
		}

		if strings.ContainsFunc(text, func(symbol rune) bool { return symbol < ' ' || symbol == 0x7f }) {
			checks.note("%s contains a control character.", place)

			return nil
		}

		checks.format(place, element, text)

		texts, converted = append(texts, text), append(converted, exact)
	}

	if kind(schema) == openapi3.TypeArray {
		checks.visit(place, schema, converted)
	} else {
		checks.visit(place, schema, converted[0])
	}

	// A server resolves these segments before it looks for the operation, so they would reach another one.
	if parameter.In == openapi3.ParameterInPath && (texts[0] == "" || texts[0] == "." || texts[0] == "..") {
		checks.note("%s must name something.", place)
	}

	return texts
}

// convert accepts a number or boolean that was written as text, because parameters are text in the end.
func convert(wanted string, value any) (string, any, bool) {
	var text string

	switch typed := value.(type) {
	case string:
		text = typed
	case json.Number:
		text = typed.String()
	case bool:
		text = strconv.FormatBool(typed)
	case float64:
		text = strconv.FormatFloat(typed, 'f', -1, 64)
	default:
		return "", nil, false
	}

	switch wanted {
	case openapi3.TypeInteger:
		_, err := strconv.ParseInt(text, 10, 64)

		return text, json.Number(text), err == nil
	case openapi3.TypeNumber:
		_, err := strconv.ParseFloat(text, 64)

		return text, json.Number(text), err == nil
	case openapi3.TypeBoolean:
		return text, text == "true", text == "true" || text == "false"
	default:
		return text, text, true
	}
}

// walk finds what ordinary validation leaves to the server: unknown properties, secrets, and choices of a person.
func (checks *inspection) walk(place string, reference *openapi3.SchemaRef, value any) {
	if reference == nil || reference.Value == nil {
		return
	}

	schema := reference.Value

	if schema.Extensions[secretMark] == true {
		checks.note("%s takes a secret, which only a person enters, in the dashboard or with the command line.", place)

		return
	}

	switch typed := value.(type) {
	case string:
		checks.format(place, schema, typed)

		if reserved, _ := schema.Extensions[valuesMark].([]any); slices.Contains(reserved, any(typed)) {
			checks.note("%s may be %q only when a person chooses it, in the dashboard or with the command line.",
				place, typed)
		}

		for _, part := range schema.AllOf {
			checks.walk(place, part, value)
		}
	case []any:
		for index, item := range typed {
			checks.walk(fmt.Sprintf("%s[%d]", place, index), schema.Items, item)
		}
	case map[string]any:
		known, open := members(schema)

		for _, name := range slices.Sorted(maps.Keys(typed)) {
			property, found := known[name]

			if !found {
				property = schema.AdditionalProperties.Schema
			}

			if !found && !open {
				checks.note("%s has no property %q. It takes %s.",
					place, name, strings.Join(slices.Sorted(maps.Keys(known)), ", "))

				continue
			}

			checks.walk(place+"."+name, property, typed[name])
		}
	}
}

// format checks the two formats whose mistakes the server could explain only after a round trip.
func (checks *inspection) format(place string, schema *openapi3.Schema, text string) {
	var err error

	switch schema.Format {
	case "uuid":
		_, err = uuid.Parse(text)
	case "date-time":
		_, err = time.Parse(time.RFC3339, text)
	}

	if err != nil {
		checks.note("%s must have the format %s.", place, schema.Format)
	}
}

func (checks *inspection) visit(place string, schema *openapi3.Schema, value any) {
	err := schema.VisitJSON(value, openapi3.MultiErrors())

	if err == nil {
		return
	}

	var several openapi3.MultiError

	if !errors.As(err, &several) {
		several = openapi3.MultiError{err}
	}

	for _, entry := range several {
		var problem *openapi3.SchemaError

		if !errors.As(entry, &problem) {
			checks.note("%s does not match the contract.", place)

			continue
		}

		// The error's own text repeats the value. The reason names only the rule.
		checks.note("%s: %s.", strings.Join(append([]string{place}, problem.JSONPointer()...), "."), problem.Reason)
	}
}
