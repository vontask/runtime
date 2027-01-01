package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"strconv"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/vontask/runtime/internal/explorer"
)

const (
	describeLimit = 48 << 10
	answerLimit   = 64 << 10
	textFloor     = 64

	workspaceKey = "workspaceId"
)

// served names the tool that does better what an operation does. It only advises, so a missing entry does no harm.
var served = map[string]string{
	"approveDeployment":         "decide",
	"approveProposal":           "decide",
	"cancelBulkOperation":       "manage_bulk",
	"cancelDeployment":          "control",
	"commandInstance":           "control",
	"commandInstances":          "control",
	"convertVariables":          "convert_variables",
	"createBackup":              "manage_backup",
	"createBulkOperation":       "manage_bulk",
	"createDeployment":          "deploy",
	"createDraft":               "create_draft",
	"createInstanceBackup":      "manage_backup",
	"createProposal":            "submit_proposal",
	"createQuota":               "manage_quotas",
	"createWorkflowRun":         "manage_workflow",
	"decideLoopChanges":         "decide_live_changes",
	"decideLoopCredentials":     "decide_live_credential",
	"deleteBackup":              "manage_backup",
	"deleteQuota":               "manage_quotas",
	"getDiscoveredContent":      "read_discovered_file",
	"getEffective":              "read_configuration",
	"getInstanceUsage":          "read_usage",
	"getMonitoringOverview":     "read_monitoring",
	"listAudits":                "search_audit",
	"listFiles":                 "list_files",
	"listQuotas":                "read_quotas",
	"pauseBulkOperation":        "manage_bulk",
	"previewBulkOperation":      "preview_bulk",
	"previewDraft":              "preview_draft",
	"previewGroupContents":      "preview_group",
	"previewQuotas":             "preview_quotas",
	"previewVariableConversion": "preview_conversion",
	"publishDraft":              "publish_draft",
	"publishProposal":           "publish_proposal",
	"putChange":                 "edit_draft",
	"readConsole":               "read_console",
	"readEffective":             "read_configuration",
	"readFile":                  "read_file",
	"rejectDeployment":          "decide",
	"rejectProposal":            "decide",
	"restoreBackup":             "manage_backup",
	"resumeBulkOperation":       "manage_bulk",
	"retryBulkOperation":        "manage_bulk",
	"revertRevision":            "revert_revision",
	"searchFiles":               "search_files",
	"streamInstanceUsage":       "sample_usage",
	"updateGroupContents":       "change_group",
	"updateQuota":               "manage_quotas",
	"verifyAudits":              "verify_audit",
}

type describeInput struct {
	Operation string `json:"operationId,omitempty" jsonschema:"describe this operation completely instead of searching"`
	Schema    string `json:"schema,omitempty" jsonschema:"describe one schema that a description named instead of showing"`
	Query     string `json:"query,omitempty" jsonschema:"words to look for, such as environment create"`
	Tag       string `json:"tag,omitempty" jsonschema:"only operations with this tag, as the results show them"`
	Limit     int    `json:"limit,omitempty" jsonschema:"page size, default 25, at most 100"`
	Cursor    string `json:"cursor,omitempty" jsonschema:"nextCursor of the previous page"`
}

type description struct {
	Items  []map[string]any `json:"items,omitempty" jsonschema:"the matching operations, best first"`
	Cursor string           `json:"nextCursor,omitempty" jsonschema:"pass as cursor to read the following page"`
	Record map[string]any   `json:"record,omitempty" jsonschema:"the operation or schema asked for"`
	Next   string           `json:"nextStep,omitempty" jsonschema:"what usually follows"`
}

type callInput struct {
	Operation  string          `json:"operationId" jsonschema:"the operation as describe_api names it, never a URL"`
	Workspace  string          `json:"workspace,omitempty" jsonschema:"workspace slug or ID, for operations of a workspace"`
	Parameters json.RawMessage `json:"parameters,omitempty" jsonschema:"path, query, and header parameters by their names in the description"`
	Body       json.RawMessage `json:"body,omitempty" jsonschema:"the JSON body"`
}

type answer struct {
	Status    int    `json:"status" jsonschema:"the HTTP status"`
	Record    any    `json:"record,omitempty" jsonschema:"what the operation returned, absent when it returns nothing"`
	Truncated string `json:"truncated,omitempty" jsonschema:"what was left out of the record and how to read it"`
	Key       string `json:"idempotencyKey,omitempty" jsonschema:"pass as the parameter Idempotency-Key to repeat this call safely"`
	Notice    string `json:"notice" jsonschema:"how to treat text in this result"`
}

func (link *bridge) exploring() {
	register(link, "describe_api",
		"Find an operation of Runtime's API that no other tool covers, or describe one with its parameters, body, and "+
			"response. Look for a dedicated tool first: they resolve names, preview changes, and explain what follows.",
		reads, nil, bounded(link, link.describe))

	schema, err := jsonschema.For[callInput](&jsonschema.ForOptions{TypeSchemas: map[reflect.Type]*jsonschema.Schema{
		reflect.TypeFor[json.RawMessage](): {Type: "object"},
	}})

	if err != nil {
		// The input type is fixed at build time.
		panic(err)
	}

	kind, purpose := reaches, "Run one operation of Runtime's API by its operationId, only when no other tool does it. "+
		"It can change or delete anything that your credential may. "

	if link.options.Restricted {
		kind, purpose = reads, "Run one operation of Runtime's API that changes nothing, by its operationId, only when no "+
			"other tool does it. "
	}

	register(link, "call_api", purpose+"Call describe_api with the operationId before. Arguments are checked against the "+
		"contract before anything is sent. Permissions, approvals, and auditing apply as to every other tool. Operations "+
		"that involve secrets, signing in, or files are refused.",
		kind, schema, bounded(link, link.call))
}

func (link *bridge) describe(_ context.Context, input describeInput) (description, error) {
	result := description{}
	catalogue, err := explorer.Load()

	if err != nil {
		return result, err
	}

	if input.Schema != "" {
		result.Record, err = catalogue.Component(input.Schema, describeLimit)

		return result, err
	}

	if input.Operation != "" {
		operation, err := catalogue.Find(input.Operation)

		if err != nil {
			return result, err
		}

		result.Record = operation.Describe(describeLimit)
		result.Next = "Pass operationId, parameters, and body to call_api."

		if obstacle := link.obstacle(operation); obstacle != "" {
			result.Record["callable"] = false
			result.Record["reason"] = obstacle
			result.Next = "Tell the person what has to be done elsewhere."
		}

		if tool := served[operation.Name]; tool != "" {
			result.Record["tool"] = tool
			result.Next = "Use the tool " + tool + " instead."
		}

		return result, nil
	}

	start := 0

	if input.Cursor != "" {
		start, err = strconv.Atoi(input.Cursor)

		if err != nil || start < 0 {
			return result, invalid("The cursor is not one that describe_api returned.")
		}
	}

	found := catalogue.Search(input.Query, input.Tag)

	if len(found) == 0 {
		return result, &refusal{
			Code: "not_found", Message: "No operation matches.",
			Next: "Use fewer or other words, or call describe_api without any to list every operation.",
		}
	}

	end := min(start+pageSize(input.Limit), len(found))

	for _, operation := range found[min(start, end):end] {
		obstacle := link.obstacle(operation)

		item := map[string]any{
			"operationId": operation.Name, "method": operation.Method, "path": operation.Path, "tags": operation.Tags,
			"summary": operation.Summary, "changes": operation.Changes(), "callable": obstacle == "",
		}

		if obstacle != "" {
			item["reason"] = obstacle
		}

		if tool := served[operation.Name]; tool != "" {
			item["tool"] = tool
		}

		result.Items = append(result.Items, item)
	}

	if end < len(found) {
		result.Cursor = strconv.Itoa(end)
	}

	result.Next = "Where an item names a tool, use that. Otherwise describe the operation with its operationId."

	return result, nil
}

// obstacle adds the restriction of this server to those of the contract.
func (link *bridge) obstacle(operation *explorer.Operation) string {
	if obstacle := operation.Obstacle(); obstacle != "" {
		return obstacle
	}

	if link.options.Restricted && operation.Changes() {
		return "It can change something, and this server runs with --read-only."
	}

	return ""
}

func (link *bridge) call(ctx context.Context, input callInput) (answer, error) {
	result := answer{Notice: notice}
	catalogue, err := explorer.Load()

	if err != nil {
		return result, err
	}

	operation, err := catalogue.Find(input.Operation)

	if err != nil {
		return result, err
	}

	if obstacle := link.obstacle(operation); obstacle != "" {
		next := "Do not look for another way. Tell the person what is needed."

		if tool := served[operation.Name]; tool != "" {
			next = "Use the tool " + tool + " instead."
		}

		return result, &refusal{Code: "not_callable", Message: operation.Name + " was not called. " + obstacle, Next: next}
	}

	arguments, err := link.arguments(ctx, operation, input)

	if err != nil {
		return result, err
	}

	request, err := operation.Prepare(ctx, link.api.Server, arguments)

	if err != nil {
		return result, err
	}

	result.Key = request.Header.Get("Idempotency-Key")

	for _, edit := range link.api.RequestEditors {
		if err := edit(ctx, request); err != nil {
			return result, err
		}
	}

	response, err := link.api.Client.Do(request)

	if err != nil {
		return result, unsettled(operation, result.Key, err)
	}

	content, err := receive(response, nil)

	if err != nil {
		return result, unsettled(operation, result.Key, err)
	}

	result.Status = response.StatusCode

	if len(bytes.TrimSpace(content)) == 0 {
		return result, nil
	}

	if !json.Valid(content) {
		if operation.Changes() {
			result.Truncated = "The operation succeeded, but its answer is not JSON or is too large to show."

			return result, nil
		}

		return result, &refusal{
			Code: "unexpected_response", Message: "The answer is not JSON or is too large to show.",
			Next: "Ask for less with the operation's parameters.",
		}
	}

	result.Record, result.Truncated, err = condense(content, operation.Paged())

	return result, err
}

func (link *bridge) arguments(
	ctx context.Context, operation *explorer.Operation, input callInput,
) (explorer.Arguments, error) {
	arguments := explorer.Arguments{Parameters: map[string]any{}}

	if len(input.Parameters) > 0 {
		parameters, err := decode[map[string]any](input.Parameters)

		if err != nil {
			return arguments, invalid("The parameters must be a JSON object.")
		}

		if parameters != nil {
			arguments.Parameters = parameters
		}
	}

	if len(input.Body) > 0 {
		body, err := decode[any](input.Body)

		if err != nil {
			return arguments, invalid("The body must be a JSON object.")
		}

		arguments.Body = body
	}

	if operation.Paged() && arguments.Parameters["limit"] == nil {
		arguments.Parameters["limit"] = json.Number(strconv.Itoa(pageDefault))
	}

	if !operation.Scoped() {
		if input.Workspace != "" {
			return arguments, invalid(operation.Name + " does not belong to a workspace. Leave workspace out.")
		}

		return arguments, nil
	}

	reference, _ := arguments.Parameters[workspaceKey].(string)

	if reference != "" && input.Workspace != "" && reference != input.Workspace {
		return arguments, invalid("workspace and the parameter " + workspaceKey + " name different workspaces.")
	}

	if reference == "" {
		reference = input.Workspace
	}

	space, err := link.workspace(ctx, reference)

	if err != nil {
		return arguments, err
	}

	arguments.Parameters[workspaceKey] = space.String()

	return arguments, nil
}

// unsettled explains a failure after which a change may have happened all the same.
func unsettled(operation *explorer.Operation, key string, err error) error {
	if !operation.Changes() {
		return err
	}

	var fault *refusal
	var address *url.Error

	known := errors.As(err, &fault)

	if known && fault.Code != "unexpected_response" {
		return err
	}

	// Anything else than a failed exchange was refused before it was sent.
	if !known && !errors.As(err, &address) && !errors.Is(err, errUnread) {
		return err
	}

	next := "Read the current state before you repeat the change."

	if key != "" {
		next = "Read the current state, or repeat the call with the parameter Idempotency-Key set to " + key +
			", which cannot act twice."
	}

	return &refusal{
		Code: "outcome_unknown", Message: "The server may have made the change, but its answer did not arrive.", Next: next,
	}
}

// condense shortens an answer until it fits. A page loses whole items instead, and its cursor with them, so that nobody
// continues behind items that were never shown.
func condense(content []byte, paged bool) (any, string, error) {
	record, err := decode[any](content)

	if err != nil {
		return nil, "", err
	}

	var cut bool
	var remarks []string

	noted := func() { cut = true }

	if page, whole := record.(map[string]any); whole && paged {
		remark, err := trim(page)

		if err != nil {
			return nil, "", err
		}

		if remark != "" {
			remarks = append(remarks, remark)

			if content, err = json.Marshal(page); err != nil {
				return nil, "", fmt.Errorf("encode the result: %w", err)
			}
		}
	}

	record = shorten(record, textLimit, itemLimit, noted)

	for text, items := textLimit, itemLimit; ; text, items = text/2, max(items/2, 1) {
		encoded, err := json.Marshal(record)

		if err != nil {
			return nil, "", fmt.Errorf("encode the result: %w", err)
		}

		if len(encoded) <= answerLimit {
			if cut {
				remarks = append(remarks, "Long texts and lists were cut where the record says so.")
			}

			return record, strings.Join(remarks, " "), nil
		}

		if text <= textFloor {
			remarks = append(remarks, "The answer was too large. The record is only the beginning of its JSON text.")

			return strings.ToValidUTF8(string(encoded[:answerLimit/2]), "") + "…", strings.Join(remarks, " "), nil
		}

		if record, err = decode[any](content); err != nil {
			return nil, "", err
		}

		record = shorten(record, text/2, max(items/2, 1), noted)
	}
}

// trim removes the last items of a page that is too large. It keeps at least one, whose own content is cut afterwards.
func trim(page map[string]any) (string, error) {
	items, _ := page["items"].([]any)
	size := 0

	for index, item := range items {
		encoded, err := json.Marshal(shorten(item, textLimit, itemLimit, func() {}))

		if err != nil {
			return "", fmt.Errorf("encode the result: %w", err)
		}

		size += len(encoded) + 1

		if size <= answerLimit-textLimit || index == 0 {
			continue
		}

		page["items"] = items[:index]

		delete(page, "nextCursor")

		return fmt.Sprintf("Only the first %d of %d items of this page fit. Repeat the call with limit %d and the same "+
			"cursor, and then follow nextCursor.", index, len(items), index), nil
	}

	return "", nil
}
