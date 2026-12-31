package mcp

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/client"
)

type driftInput struct {
	View      string   `json:"view" jsonschema:"changes, targets, or events"`
	Change    string   `json:"change,omitempty" jsonschema:"change ID: the change with its content, or its events"`
	States    []string `json:"states,omitempty" jsonschema:"only changes in these states, such as held, conflict, or proposed"`
	Path      string   `json:"path,omitempty" jsonschema:"only changes whose path has this text"`
	Workspace string   `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	Open      bool     `json:"open,omitempty" jsonschema:"only changes that nobody and nothing has decided yet"`
	Limit     int      `json:"limit,omitempty" jsonschema:"page size, default 25, at most 100"`
	Cursor    string   `json:"cursor,omitempty" jsonschema:"nextCursor of the previous page"`

	Scope       string `json:"scope,omitempty" jsonschema:"scope path or ID to filter by, an application for events"`
	Environment string `json:"environment,omitempty" jsonschema:"environment slug or ID to filter by"`
}

type settleInput struct {
	Changes   []string `json:"changes" jsonschema:"IDs of live changes you have read"`
	Action    string   `json:"action" jsonschema:"what to do with them"`
	Reason    string   `json:"reason" jsonschema:"why, for the audit log"`
	Workspace string   `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
}

func (link *bridge) drift() {
	register(link, "read_live_changes",
		"List live edits of managed files and what Loop did with them, the state of Loop for each application, or its "+
			"history. With a change ID and the view changes, show its patch, conflicts, and content.",
		reads, choices[driftInput](map[string][]string{"view": {"changes", "targets", "events"}}),
		bounded(link, link.readChanges))

	register(link, "decide_live_changes",
		"Publish, propose, restore, keep, or retry live changes, as the owner of your token. Publishing changes "+
			"configuration and restoring discards the live edit. Only decide when the user asked you to.",
		replaces, choices[settleInput](map[string][]string{
			"action": {"publish", "propose", "restore", "keep", "retry"},
		}), bounded(link, link.decideChanges))
}

func (link *bridge) readChanges(ctx context.Context, input driftInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	space, err := link.workspace(ctx, input.Workspace)

	if err != nil {
		return result, err
	}

	var scope, stage, change *uuid.UUID

	if input.Scope != "" {
		found, err := link.scope(ctx, space, input.Scope)

		if err != nil {
			return result, err
		}

		scope = &found
	}

	if input.Environment != "" {
		found, err := link.environment(ctx, space, input.Environment)

		if err != nil {
			return result, err
		}

		stage = &found
	}

	if input.Change != "" {
		found, err := identifier("change", input.Change)

		if err != nil {
			return result, err
		}

		change = &found
	}

	if input.View == "changes" && change != nil {
		result.Record, err = record(link.api.GetLoopChange(ctx, space, *change))

		return result, err
	}

	items, err := gather(func(limit *int, cursor *string) (*http.Response, error) {
		switch input.View {
		case "targets":
			return link.api.ListLoopTargets(ctx, space, &client.ListLoopTargetsParams{
				Limit: limit, Cursor: cursor, ScopeID: scope, EnvironmentID: stage,
			})
		case "events":
			return link.api.ListLoopEvents(ctx, space, &client.ListLoopEventsParams{
				Limit: limit, Cursor: cursor, ApplicationID: scope, EnvironmentID: stage, ChangeID: change,
			})
		}

		params := &client.ListLoopChangesParams{Limit: limit, Cursor: cursor, ScopeID: scope, EnvironmentID: stage}

		if input.Path != "" {
			params.Path = &input.Path
		}

		if input.Open {
			params.Open = &input.Open
		}

		if len(input.States) > 0 {
			states := make([]client.LoopState, len(input.States))

			for index, state := range input.States {
				states[index] = client.LoopState(state)
			}

			params.State = &states
		}

		return link.api.ListLoopChanges(ctx, space, params)
	}, input.Limit, input.Cursor, nil)

	result.Record["items"] = items.Items

	if items.Cursor != "" {
		result.Record["nextCursor"] = items.Cursor
	}

	return result, err
}

func (link *bridge) decideChanges(ctx context.Context, input settleInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	space, err := link.workspace(ctx, input.Workspace)

	if err != nil {
		return result, err
	}

	body := client.LoopDecision{Action: client.LoopDecisionAction(input.Action), Reason: input.Reason}

	for _, reference := range input.Changes {
		found, err := identifier("change", reference)

		if err != nil {
			return result, err
		}

		body.ChangeIds = append(body.ChangeIds, found)
	}

	result.Record, err = record(link.api.DecideLoopChanges(ctx, space, body))
	result.Next = "Each item says whether it was accepted. A refused one has a code and a message."

	return result, err
}
