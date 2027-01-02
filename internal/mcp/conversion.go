package mcp

import (
	"context"
	"fmt"
	"net/http"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/client"
)

// conversionInput chooses the variables of a conversion. Both tools take it, so that a preview can be repeated exactly.
type conversionInput struct {
	To          string   `json:"to" jsonschema:"secret protects plaintext, plaintext exposes the values of secrets"`
	Variables   []string `json:"variables,omitempty" jsonschema:"variable names at the application, group, or workspace, or entry IDs"`
	Secret      string   `json:"secret,omitempty" jsonschema:"every variable that refers to this secret name or ID"`
	Scope       string   `json:"scope,omitempty" jsonschema:"path or ID of the application, group, or workspace that defines the named variables"`
	Environment string   `json:"environment,omitempty" jsonschema:"take the named definitions for this environment"`
	Draft       string   `json:"draft,omitempty" jsonschema:"add to this open draft instead of publishing"`
	Workspace   string   `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
}

type convertInput struct {
	conversionInput

	Confirmation string `json:"confirmation,omitempty" jsonschema:"from preview_conversion, needed to expose values"`
	Message      string `json:"message,omitempty" jsonschema:"revision message"`
}

func (link *bridge) converting() {
	targets := map[string][]string{"to": {string(client.ConversionSecret), string(client.ConversionPlaintext)}}

	register(link, "preview_conversion",
		"Show what turning variables into secrets, or secrets into plaintext variables, would affect and what blocks "+
			"it. Values are never shown. For plaintext it returns the confirmation that convert_variables needs. Show "+
			"the variables and applications to the person first, and convert only after they agree.",
		reads, choices[conversionInput](targets), bounded(link, link.foresee))

	register(link, "convert_variables",
		"Turn variables into secrets, or secrets into plaintext variables, and publish the result or add it to a "+
			"draft. Plaintext can be read by everyone who reads the configuration and stays in its history "+
			"permanently, so it needs a confirmation from preview_conversion and the agreement of the person.",
		replaces, choices[convertInput](targets), bounded(link, link.convert))
}

func (link *bridge) foresee(ctx context.Context, input conversionInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	space, body, err := link.selection(ctx, input)

	if err != nil {
		return result, err
	}

	result.Record, err = record(link.api.PreviewVariableConversion(ctx, space, body))

	if err != nil {
		return result, err
	}

	switch {
	case input.To == string(client.ConversionSecret):
		result.Next = "Call convert_variables with the same arguments unless something blocks the conversion. No " +
			"confirmation is needed."
	case result.Record["confirmation"] != nil:
		result.Next = "Show the person which variables become readable and which applications use them. Only after " +
			"they agree, call convert_variables with the same arguments and this confirmation within ten minutes."
	default:
		result.Next = "Nothing can be converted until the blockers and introduced violations are resolved."
	}

	return result, nil
}

func (link *bridge) convert(ctx context.Context, input convertInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	space, chosen, err := link.selection(ctx, input.conversionInput)

	if err != nil {
		return result, err
	}

	body := client.ConversionCreate{To: chosen.To, EntryIds: chosen.EntryIds, DraftID: chosen.DraftID}

	if input.Confirmation != "" {
		body.Confirmation = &input.Confirmation
	}

	if input.Message != "" {
		body.Message = &input.Message
	}

	result.Record, err = record(link.api.ConvertVariables(ctx, space, body))

	if err == nil && chosen.To == client.ConversionSecret {
		result.Next = "Each history counts the revisions, drafts, and releases that still contain the plaintext. If " +
			"any do, recommend rotating that credential."
	}

	return result, err
}

// selection resolves the workspace and the entries that a conversion names.
func (link *bridge) selection(
	ctx context.Context, input conversionInput,
) (uuid.UUID, client.ConversionPreviewCreate, error) {
	body := client.ConversionPreviewCreate{To: client.ConversionTarget(input.To)}

	space, err := link.workspace(ctx, input.Workspace)

	if err != nil {
		return space, body, err
	}

	if input.Draft != "" {
		draft, err := identifier("draft", input.Draft)

		if err != nil {
			return space, body, err
		}

		body.DraftID = &draft
	}

	body.EntryIds, err = link.definitions(ctx, space, input)

	if err == nil && len(body.EntryIds) == 0 {
		err = invalid("Name at least one variable, or a secret that published variables refer to.")
	}

	return space, body, err
}

func (link *bridge) definitions(ctx context.Context, space uuid.UUID, input conversionInput) ([]uuid.UUID, error) {
	var names []string
	var chosen []uuid.UUID

	seen := map[uuid.UUID]bool{}

	add := func(found uuid.UUID) {
		if !seen[found] {
			seen[found] = true

			chosen = append(chosen, found)
		}
	}

	for _, reference := range input.Variables {
		if parsed, err := uuid.Parse(reference); err == nil {
			add(parsed)
		} else {
			names = append(names, reference)
		}
	}

	if input.Secret != "" {
		secret, err := link.vault(ctx, space, input.Secret)

		if err != nil {
			return nil, err
		}

		items, err := drain[client.Entry](func(limit *int, cursor *string) (*http.Response, error) {
			params := &client.ListSecretVariablesParams{Limit: limit, Cursor: cursor}

			return link.api.ListSecretVariables(ctx, space, secret, params)
		})

		if err != nil {
			return nil, err
		}

		for _, item := range items {
			add(item.ID)
		}
	}

	if len(names) == 0 {
		return chosen, nil
	}

	scope, err := link.scope(ctx, space, input.Scope)

	if err != nil {
		return nil, err
	}

	var stage *uuid.UUID

	if input.Environment != "" {
		found, err := link.environment(ctx, space, input.Environment)

		if err != nil {
			return nil, err
		}

		stage = &found
	}

	items, err := drain[client.Entry](func(limit *int, cursor *string) (*http.Response, error) {
		return link.api.ListEntries(ctx, space, scope, &client.ListEntriesParams{
			Limit: limit, Cursor: cursor, EnvironmentID: stage, Kind: new(client.EntryKindVariable),
		})
	})

	if err != nil {
		return nil, err
	}

	held := make(map[string]uuid.UUID, len(items))

	for _, item := range items {
		// Without an environment, a name means the definition for every environment.
		if !item.Deleted && (item.EnvironmentID == nil) == (stage == nil) {
			held[item.Path] = item.ID
		}
	}

	for _, name := range names {
		found, ok := held[name]

		if !ok {
			return nil, &refusal{
				Code: "not_found", Message: fmt.Sprintf("That application, group, or workspace defines no variable "+
					"named %q.", name),
				Next: "Use read_configuration to see which application, group, or workspace and which environment define the variable.",
			}
		}

		add(found)
	}

	return chosen, nil
}
