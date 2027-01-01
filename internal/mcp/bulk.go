package mcp

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/oapi-codegen/runtime/types"

	"github.com/vontask/runtime/internal/client"
)

type bulkPreviewInput struct {
	Workspace   string   `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	ScopeIds    []string `json:"scopeIds,omitempty" jsonschema:"group or application IDs whose instances to include"`
	InstanceIds []string `json:"instanceIds,omitempty" jsonschema:"instance IDs to include"`
	Search      string   `json:"search,omitempty" jsonschema:"keep instances whose name contains this text"`
	Operation   string   `json:"operation,omitempty" jsonschema:"what you intend to start; hold and release show which instances they would skip"`
	Limit       int      `json:"limit,omitempty" jsonschema:"page size, default 25, at most 100"`
	Cursor      string   `json:"cursor,omitempty" jsonschema:"nextCursor of the previous page"`
}

type bulkInput struct {
	Action       string   `json:"action" jsonschema:"start, pause, resume, cancel, or retry"`
	Workspace    string   `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	Bulk         string   `json:"bulk,omitempty" jsonschema:"bulk operation ID"`
	Operation    string   `json:"operation,omitempty" jsonschema:"start, stop, restart, hold, release, or run-hooks for action start"`
	Reason       string   `json:"reason,omitempty" jsonschema:"why, required for hold and optional for release"`
	ExpiresAt    string   `json:"expiresAt,omitempty" jsonschema:"when a hold ends on its own, as RFC 3339, otherwise it lasts until it is released"`
	Select       string   `json:"hooks,omitempty" jsonschema:"run-hooks: pending (default), matched, or named change hooks"`
	Names        []string `json:"hookNames,omitempty" jsonschema:"run-hooks: the change hooks to run, with hooks named"`
	ScopeIds     []string `json:"scopeIds,omitempty" jsonschema:"group or application IDs in the selection"`
	InstanceIds  []string `json:"instanceIds,omitempty" jsonschema:"instance IDs in the selection"`
	Search       string   `json:"search,omitempty" jsonschema:"filter selected instances by name"`
	Digest       string   `json:"digest,omitempty" jsonschema:"digest from preview_bulk for action start"`
	Key          string   `json:"idempotencyKey,omitempty" jsonschema:"repeat the same request safely"`
	BatchSize    *int     `json:"batchSize,omitempty" jsonschema:"instances per batch for action start"`
	Parallel     *int     `json:"parallel,omitempty" jsonschema:"instances worked at once for action start"`
	FailureLimit *int     `json:"failureLimit,omitempty" jsonschema:"failed instances before pausing for action start"`
	RequireAll   *bool    `json:"requireAll,omitempty" jsonschema:"refuse the whole start when any target is refused"`
}

func (link *bridge) bulk() {
	register(link, "preview_bulk",
		"Resolve the instances a bulk operation would act on and get the digest needed to start it. Results show "+
			"each instance and any refused targets. With operation hold or release, each listed instance also says "+
			"whether it would be skipped.",
		reads, choices[bulkPreviewInput](map[string][]string{
			"operation": {"start", "stop", "restart", "hold", "release", "run-hooks"},
		}), bounded(link, link.previewBulk))

	register(link, "manage_bulk",
		"Start, pause, resume, cancel, or retry a bulk operation. The server authorizes each instance and records "+
			"a result for every target. The operation hold stops instances and keeps them stopped until they are "+
			"released, and release lifts only holds on the instances themselves, without starting them. Show the "+
			"person the preview before you start one.",
		replaces, choices[bulkInput](map[string][]string{
			"action":    {"start", "pause", "resume", "cancel", "retry"},
			"operation": {"start", "stop", "restart", "hold", "release", "run-hooks"},
			"hooks":     {"pending", "matched", "named"},
		}), bounded(link, link.bulkAction))
}

func selection(scopeIDs, instanceIDs []string, search string) (client.BulkSelection, error) {
	chosen := client.BulkSelection{}
	scopes, err := identifiers("scope", scopeIDs)

	if err != nil {
		return chosen, err
	}

	instances, err := identifiers("instance", instanceIDs)

	if err != nil {
		return chosen, err
	}

	if len(scopes) > 0 {
		values := make([]types.UUID, len(scopes))

		for index, id := range scopes {
			values[index] = types.UUID(id)
		}

		chosen.ScopeIds = &values
	}

	if len(instances) > 0 {
		values := make([]types.UUID, len(instances))

		for index, id := range instances {
			values[index] = types.UUID(id)
		}

		chosen.InstanceIds = &values
	}

	if search != "" {
		filter := client.BulkFilter{Search: &search}
		chosen.Filter = &filter
	}

	return chosen, nil
}

func identifiers(noun string, references []string) ([]uuid.UUID, error) {
	if len(references) == 0 {
		return nil, nil
	}

	found := make([]uuid.UUID, 0, len(references))

	for _, reference := range references {
		id, err := identifier(noun, reference)

		if err != nil {
			return nil, err
		}

		found = append(found, id)
	}

	return found, nil
}

func (link *bridge) previewBulk(ctx context.Context, input bulkPreviewInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}
	space, err := link.workspace(ctx, input.Workspace)

	if err != nil {
		return result, err
	}

	chosen, err := selection(input.ScopeIds, input.InstanceIds, input.Search)

	if err != nil {
		return result, err
	}

	body := client.BulkPreviewCreate{Selection: chosen}

	if input.Limit > 0 {
		limit := min(input.Limit, pageCeiling)
		body.Limit = &limit
	}

	if input.Cursor != "" {
		body.Cursor = &input.Cursor
	}

	result.Record, err = record(link.api.PreviewBulkOperation(ctx, space, body))

	if err != nil {
		return result, err
	}

	result.Next = "Pass digest and the same selection to manage_bulk action start."

	if verb := client.BulkAction(input.Operation); verb == client.BulkHold || verb == client.BulkRelease {
		err = link.anticipate(ctx, space, verb, result.Record)
	}

	return result, err
}

// anticipate marks the listed targets that a hold or release would skip, because they have a hold of their own or none.
func (link *bridge) anticipate(ctx context.Context, space uuid.UUID, verb client.BulkAction, page map[string]any) error {
	active := true

	holds, err := drain[client.Hold](func(limit *int, cursor *string) (*http.Response, error) {
		return link.api.ListHolds(ctx, space, &client.ListHoldsParams{Active: &active, Limit: limit, Cursor: cursor})
	})

	if err != nil {
		return err
	}

	held := map[string]bool{}

	for _, hold := range holds {
		if hold.InstanceID != nil {
			held[hold.InstanceID.String()] = true
		}
	}

	targets, _ := page["items"].([]any)

	for _, entry := range targets {
		target, _ := entry.(map[string]any)
		name, _ := target["instanceId"].(string)

		if target != nil {
			target["skipped"] = held[name] == (verb == client.BulkHold)
		}
	}

	return nil
}

// extend adds what only some bulk operations take, and refuses it for the others.
func (input bulkInput) extend(body *client.BulkOperationCreate) error {
	holding, releasing := body.Action == client.BulkHold, body.Action == client.BulkRelease

	if holding && strings.TrimSpace(input.Reason) == "" {
		return invalid("The operation hold needs a reason.")
	}

	if input.Reason != "" {
		if !holding && !releasing {
			return invalid("Only the operations hold and release take a reason.")
		}

		body.Reason = &input.Reason
	}

	if input.ExpiresAt != "" {
		if !holding {
			return invalid("Only the operation hold takes expiresAt.")
		}

		moment, err := time.Parse(time.RFC3339, input.ExpiresAt)

		if err != nil {
			return invalid("expiresAt must be an RFC 3339 time, such as 2027-01-31T18:00:00Z.")
		}

		body.ExpiresAt = &moment
	}

	hooks, err := controlInput{Action: input.Operation, Select: input.Select, Names: input.Names}.selection()

	body.Hooks = hooks

	return err
}

func (link *bridge) bulkAction(ctx context.Context, input bulkInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}
	space, err := link.workspace(ctx, input.Workspace)

	if err != nil {
		return result, err
	}

	key := input.Key

	if key == "" {
		key = uuid.NewString()
	}

	if input.Action == "start" {
		chosen, err := selection(input.ScopeIds, input.InstanceIds, input.Search)

		if err != nil {
			return result, err
		}

		if input.Operation == "" || input.Digest == "" {
			return result, invalid("Starting a bulk operation needs operation and the digest from preview_bulk.")
		}

		body := client.BulkOperationCreate{
			Action: client.BulkAction(input.Operation), Selection: chosen, Digest: input.Digest,
			BatchSize: input.BatchSize, Parallel: input.Parallel, FailureLimit: input.FailureLimit,
			RequireAll: input.RequireAll,
		}

		if err := input.extend(&body); err != nil {
			return result, err
		}

		params := &client.CreateBulkOperationParams{IdempotencyKey: &key}

		result.Related = map[string]any{"idempotencyKey": key}
		result.Record, err = record(link.api.CreateBulkOperation(ctx, space, params, body))

		if err == nil {
			result.Next = "Inspect kind bulkOperation for counts and per-instance results."
		}

		return result, err
	}

	id, err := identifier("bulk operation", input.Bulk)

	if err != nil {
		return result, err
	}

	switch input.Action {
	case "pause":
		result.Record, err = record(link.api.PauseBulkOperation(ctx, space, id))
	case "resume":
		result.Record, err = record(link.api.ResumeBulkOperation(ctx, space, id))
	case "cancel":
		result.Record, err = record(link.api.CancelBulkOperation(ctx, space, id))
	case "retry":
		params := &client.RetryBulkOperationParams{IdempotencyKey: &key}

		result.Related = map[string]any{"idempotencyKey": key}
		result.Record, err = record(link.api.RetryBulkOperation(ctx, space, id, params))
	default:
		return result, invalid("The bulk action is one of start, pause, resume, cancel, or retry.")
	}

	if err == nil {
		result.Next = "Inspect kind bulkOperation to see the updated counts and results."
	}

	return result, err
}
