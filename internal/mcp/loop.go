package mcp

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/client"
)

type driftInput struct {
	View      string   `json:"view" jsonschema:"changes, credentials of one change, targets, or events"`
	Change    string   `json:"change,omitempty" jsonschema:"change ID: the change with its content, its credentials, or its events"`
	States    []string `json:"states,omitempty" jsonschema:"only changes in these states, such as held, conflict, or proposed"`
	Path      string   `json:"path,omitempty" jsonschema:"only changes whose path has this text"`
	Workspace string   `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	Open      bool     `json:"open,omitempty" jsonschema:"only changes that nobody and nothing has decided yet"`
	Limit     int      `json:"limit,omitempty" jsonschema:"page size, default 25, at most 100"`
	Cursor    string   `json:"cursor,omitempty" jsonschema:"nextCursor of the previous page"`

	Scope       string `json:"scope,omitempty" jsonschema:"application, group, or workspace path or ID to filter by; an application for events"`
	Environment string `json:"environment,omitempty" jsonschema:"environment slug or ID to filter by"`
}

type settleInput struct {
	Changes   []string `json:"changes" jsonschema:"IDs of live changes you have read"`
	Action    string   `json:"action" jsonschema:"what to do with them"`
	Reason    string   `json:"reason" jsonschema:"why, for the audit log"`
	Workspace string   `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
}

type keepInput struct {
	Change      string   `json:"change" jsonschema:"ID of a live change"`
	Digest      string   `json:"digest" jsonschema:"digest from the view credentials, so that newer content is refused"`
	Key         []string `json:"key" jsonschema:"key exactly as listed, empty for a whole file"`
	Decision    string   `json:"decision" jsonschema:"adopt stores the live value as a secret, map uses an existing one"`
	Action      string   `json:"action" jsonschema:"publish at once, or propose for review"`
	Reason      string   `json:"reason" jsonschema:"why, for the audit log"`
	Secret      string   `json:"secret,omitempty" jsonschema:"for map: secret name or ID"`
	Name        string   `json:"name,omitempty" jsonschema:"name of the new secret, or of the variable to map"`
	Scope       string   `json:"scope,omitempty" jsonschema:"for adopt: the application or a group or workspace above it that holds the secret"`
	Environment string   `json:"environment,omitempty" jsonschema:"for adopt with a scope: only this environment"`
	Workspace   string   `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
}

func (link *bridge) drift() {
	register(link, "read_live_changes",
		"List live edits of managed files and what Runtime did with them, the state of live changes for each application, or its "+
			"history. With a change ID, the view changes shows its override, conflicts, and content, and the view "+
			"credentials shows what can be decided about credentials that stayed on the machine. Their values are never shown.",
		reads, choices[driftInput](map[string][]string{"view": {"changes", "credentials", "targets", "events"}}),
		bounded(link, link.readChanges))

	register(link, "decide_live_changes",
		"Publish, propose, restore, keep, or retry live changes, as the owner of your token. Publishing changes "+
			"configuration and restoring discards the live edit. Only decide when the user asked you to.",
		replaces, choices[settleInput](map[string][]string{
			"action": {"publish", "propose", "restore", "keep", "retry"},
		}), bounded(link, link.decideChanges))

	register(link, "decide_live_credential",
		"Replace one credential in a live change with a reference to a secret, as the owner of your token. Adopt "+
			"stores the live value as a new secret. Map refers to an existing secret, whose value replaces the live "+
			"one with the next deployment if they differ. No value is shown or taken. Only decide when the user asked "+
			"you to, and say what happens to the live value first.",
		replaces, choices[keepInput](map[string][]string{
			"decision": {string(client.CredentialAdopt), string(client.CredentialMap)},
			"action":   {string(client.CredentialPublish), string(client.CredentialPropose)},
		}), bounded(link, link.decideCredential))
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

	if input.View == "credentials" {
		if change == nil {
			return result, invalid("The view credentials needs a change ID.")
		}

		result.Record, err = record(link.api.ListLoopCredentials(ctx, space, *change))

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

func (link *bridge) decideCredential(ctx context.Context, input keepInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	// The schema allows nothing else. Exceptions and rotations of a secret in use belong to a person.
	if input.Decision != string(client.CredentialAdopt) && input.Decision != string(client.CredentialMap) {
		return result, invalid("Only adopt and map can be decided here.")
	}

	space, err := link.workspace(ctx, input.Workspace)

	if err != nil {
		return result, err
	}

	found, err := identifier("change", input.Change)

	if err != nil {
		return result, err
	}

	item := client.LoopCredentialItem{
		ChangeID: found, Digest: input.Digest, Key: append([]string{}, input.Key...),
		Decision: client.LoopCredentialChoice(input.Decision),
	}

	if input.Name != "" {
		item.Name = &input.Name
	}

	if input.Secret != "" {
		secret, err := link.vault(ctx, space, input.Secret)

		if err != nil {
			return result, err
		}

		item.SecretID = &secret
	}

	if input.Scope != "" {
		scope, err := link.scope(ctx, space, input.Scope)

		if err != nil {
			return result, err
		}

		item.Place = &client.LoopPlace{ScopeID: scope}
	}

	if input.Environment != "" {
		if item.Place == nil {
			return result, invalid("An environment needs an application, group, or workspace.")
		}

		stage, err := link.environment(ctx, space, input.Environment)

		if err != nil {
			return result, err
		}

		item.Place.EnvironmentID = &stage
	}

	result.Record, err = record(link.api.DecideLoopCredentials(ctx, space, client.LoopCredentialDecision{
		Action: client.LoopCredentialAction(input.Action), Reason: input.Reason,
		Items: []client.LoopCredentialItem{item},
	}))

	result.Next = "A decision that is waiting continues by itself once the agent has answered. Read the view " +
		"credentials of the change for its result. A refused one has a code and a message."

	return result, err
}
