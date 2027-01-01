package explorer

import (
	"net/http"
	"path"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
)

const (
	secretMark   = "x-secret"
	manualMark   = "x-manual"
	valuesMark   = "x-manual-values"
	readingMark  = "x-read-only"
	auditMark    = "x-audit"
	rateMark     = "x-rate-limit"
	jsonContent  = "application/json"
	workspaceKey = "workspaceId"
	keyHeader    = "Idempotency-Key"
)

// Operation is one operation of the API.
type Operation struct {
	// Name is the operationId.
	Name string

	Method string

	Path string

	Tags []string

	Summary string

	source *openapi3.Operation

	parameters []*openapi3.Parameter

	obstacle string
}

func assemble(method, route string, item *openapi3.PathItem, source *openapi3.Operation) *Operation {
	operation := &Operation{
		Name: source.OperationID, Method: method, Path: route, Tags: source.Tags, Summary: source.Summary, source: source,
	}

	for _, parameters := range []openapi3.Parameters{item.Parameters, source.Parameters} {
		for _, parameter := range parameters {
			operation.parameters = append(operation.parameters, parameter.Value)
		}
	}

	operation.obstacle = operation.examine()

	return operation
}

// Obstacle says why a generic client may not call the operation. It is empty when it may.
func (operation *Operation) Obstacle() string {
	return operation.obstacle
}

// Changes reports whether a successful call may change something.
func (operation *Operation) Changes() bool {
	return operation.Method != http.MethodGet && operation.source.Extensions[readingMark] != true
}

// Scoped reports whether the operation belongs to a workspace.
func (operation *Operation) Scoped() bool {
	return operation.parameter(workspaceKey) != nil
}

// Paged reports whether the operation returns pages whose size the caller chooses.
func (operation *Operation) Paged() bool {
	return operation.parameter("limit") != nil && operation.parameter("cursor") != nil
}

func (operation *Operation) parameter(name string) *openapi3.Parameter {
	for _, parameter := range operation.parameters {
		if parameter.Name == name {
			return parameter
		}
	}

	return nil
}

func (operation *Operation) examine() string {
	switch operation.source.Extensions[manualMark] {
	case nil:
	case "sign-in":
		return "It concerns how somebody signs in, which only that person or an administrator changes, in the dashboard " +
			"or with the command line."
	case "transfer":
		return "It is part of moving a file, which takes the content itself. Use the command line or the dashboard."
	default:
		return "It needs the judgement of a person, in the dashboard or with the command line."
	}

	if operation.source.Extensions[secretMark] == true {
		return "It can reveal or issue a secret. Only a person does that, in the dashboard or with the command line."
	}

	if body := operation.body(); body != nil {
		media := body.Content[jsonContent]

		if media == nil {
			return "It takes the content of a file instead of JSON. Use the command line or the dashboard."
		}

		if demands(media.Schema, map[*openapi3.Schema]bool{}) {
			return "It needs a secret value in the request. Only a person enters one, in the dashboard or with the " +
				"command line."
		}
	}

	for _, response := range operation.successes() {
		media := response.Content[jsonContent]

		if media == nil && len(response.Content) > 0 {
			return "It answers with a stream or a file instead of JSON. Use the command line or the dashboard."
		}

		if media != nil && discloses(media.Schema, map[*openapi3.Schema]bool{}) {
			return "Its response holds a secret. Only a person reads it, in the dashboard or with the command line."
		}
	}

	return ""
}

func (operation *Operation) body() *openapi3.RequestBody {
	if operation.source.RequestBody == nil {
		return nil
	}

	return operation.source.RequestBody.Value
}

func (operation *Operation) successes() map[string]*openapi3.Response {
	found := map[string]*openapi3.Response{}

	for status, response := range operation.source.Responses.Map() {
		if strings.HasPrefix(status, "2") {
			found[status] = response.Value
		}
	}

	return found
}

// rank counts the words that the operation has, and weighs them by where they are.
func (operation *Operation) rank(words []string) (int, int) {
	title := strings.ToLower(operation.Name) + separate(operation.Name)
	heading := strings.ToLower(strings.Join(append([]string{operation.Path, operation.Summary}, operation.Tags...), " "))
	remark := strings.ToLower(operation.source.Description)

	found, score := 0, 0

	for _, word := range words {
		weight := 0

		if strings.Contains(title, word) {
			weight += 4
		}

		if strings.Contains(heading, word) {
			weight += 2
		}

		if strings.Contains(remark, word) {
			weight++
		}

		if weight > 0 {
			found++
		}

		score += weight
	}

	return found, score
}

// Describe returns everything a caller needs to know about the operation. Schemas are expanded as deep as the limit in
// bytes allows, and a deeper one is named instead.
func (operation *Operation) Describe(limit int) map[string]any {
	return fit(limit, operation.sketch)
}

func (operation *Operation) sketch(depth int) map[string]any {
	source := operation.source

	described := map[string]any{
		"operationId": operation.Name, "method": operation.Method, "path": operation.Path, "tags": operation.Tags,
		"summary": operation.Summary, "changes": operation.Changes(), "callable": operation.obstacle == "",
	}

	if operation.obstacle != "" {
		described["reason"] = operation.obstacle
	}

	if source.Description != "" {
		described["description"] = source.Description
	}

	if action, audited := source.Extensions[auditMark].(string); audited {
		described["auditAction"] = action
	}

	if source.Extensions[rateMark] != nil {
		described["rateLimited"] = true
	}

	parameters := make([]map[string]any, len(operation.parameters))

	for index, parameter := range operation.parameters {
		entry := map[string]any{
			"name": parameter.Name, "in": parameter.In, "required": parameter.Required,
			"schema": outline(parameter.Schema, depth),
		}

		if parameter.Description != "" {
			entry["description"] = parameter.Description
		}

		if parameter.Extensions[secretMark] == true {
			entry["refused"] = true
		}

		parameters[index] = entry
	}

	described["parameters"] = parameters

	if body := operation.body(); body != nil {
		described["body"] = map[string]any{"required": body.Required, "content": contents(body.Content, depth)}
	}

	responses := map[string]any{}

	for status, response := range operation.successes() {
		entry := map[string]any{"content": contents(response.Content, depth)}

		if response.Description != nil {
			entry["description"] = *response.Description
		}

		responses[status] = entry
	}

	described["responses"] = responses

	return described
}

func contents(content openapi3.Content, depth int) map[string]any {
	found := make(map[string]any, len(content))

	for kind, media := range content {
		found[kind] = outline(media.Schema, depth)
	}

	return found
}

func named(schema *openapi3.SchemaRef) string {
	if schema.Ref == "" {
		return ""
	}

	return path.Base(schema.Ref)
}
