package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/client"
)

type previewInput struct {
	Draft     string `json:"draft" jsonschema:"draft ID"`
	Workspace string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	Cursor    string `json:"cursor,omitempty" jsonschema:"cursor of the affected applications"`
	Limit     int    `json:"limit,omitempty" jsonschema:"affected applications per page, default 25"`

	Application string `json:"application,omitempty" jsonschema:"when given with environment, add this application's diff"`
	Environment string `json:"environment,omitempty" jsonschema:"environment of that diff"`
}

type createInput struct {
	Title     string `json:"title" jsonschema:"what the change is for"`
	Workspace string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
}

type revertInput struct {
	Revision  int64  `json:"revision" jsonschema:"revision number"`
	Mode      string `json:"mode" jsonschema:"restore the content at the revision, or undo what this one revision wrote"`
	Title     string `json:"title,omitempty" jsonschema:"what the change is for"`
	Workspace string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`

	Scope       string `json:"scope,omitempty" jsonschema:"only entries held at this application, group, or workspace or beneath it"`
	Environment string `json:"environment,omitempty" jsonschema:"only entries limited to this environment"`
}

type editInput struct {
	Draft     string `json:"draft" jsonschema:"draft ID"`
	Action    string `json:"action" jsonschema:"set, delete a published entry, extract or remove a drafted change, or discard"`
	Workspace string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	Scope     string `json:"scope,omitempty" jsonschema:"application, group, or workspace path or ID, . for the whole workspace (set, delete)"`
	Path      string `json:"path,omitempty" jsonschema:"file or asset path, or variable name (set, delete)"`
	Kind      string `json:"kind,omitempty" jsonschema:"kind of entry, default file (set, delete)"`
	Change    string `json:"changeId,omitempty" jsonschema:"drafted change (extract, remove)"`

	Environment string   `json:"environment,omitempty" jsonschema:"limit the change to one environment"`
	Content     *string  `json:"content,omitempty" jsonschema:"text of a file"`
	Value       *string  `json:"value,omitempty" jsonschema:"public literal of a variable, never a secret"`
	Secret      string   `json:"secret,omitempty" jsonschema:"name or ID of the secret a variable refers to"`
	Version     int      `json:"secretVersion,omitempty" jsonschema:"secret version, default latest at release"`
	Asset       string   `json:"asset,omitempty" jsonschema:"name or ID of the uploaded asset that an asset entry places"`
	Pinned      int      `json:"assetVersion,omitempty" jsonschema:"asset version, default the newest now"`
	Document    any      `json:"document,omitempty" jsonschema:"override or workload document"`
	Executable  bool     `json:"executable,omitempty" jsonschema:"mark the file or asset executable"`
	Template    bool     `json:"template,omitempty" jsonschema:"substitute ${name} variables"`
	Mandatory   bool     `json:"mandatory,omitempty" jsonschema:"forbid more specific applications and groups from overriding"`
	Include     []string `json:"include,omitempty" jsonschema:"apply only beneath these applications and groups"`
	Exclude     []string `json:"exclude,omitempty" jsonschema:"skip these applications and groups"`
	Extract     []string `json:"extract,omitempty" jsonschema:"finding IDs to store as secrets, or all (set, extract)"`
}

type publishInput struct {
	Draft     string `json:"draft" jsonschema:"draft ID"`
	Message   string `json:"message,omitempty" jsonschema:"revision message, default the draft title"`
	Workspace string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
}

func (link *bridge) drafting() {
	register(link, "preview_draft",
		"Show a draft's changes and the applications it affects, along with any violations, conflicts, and whether "+
			"it can be published or needs approval. Optionally include one application's diff.",
		reads, nil, bounded(link, link.preview))

	register(link, "create_draft", "Start a draft of configuration changes. Nothing changes until it is published.",
		adds, nil, bounded(link, link.create))

	register(link, "revert_revision",
		"Start a draft that returns to an earlier revision or undoes one. The result lists what was left out and why. "+
			"Nothing changes until the draft is published.",
		adds, choices[revertInput](map[string][]string{"mode": {"restore", "undo"}}), bounded(link, link.revert))

	register(link, "edit_draft",
		"Add, replace, or remove a change in an open draft, or discard the draft. Content that seems to hold "+
			"credentials is refused with the findings. Name them in extract to store the values as secrets. Only a "+
			"person can allow a credential to stay readable.",
		replaces, choices[editInput](map[string][]string{
			"action": {"set", "delete", "extract", "remove", "discard"},
			"kind":   {"file", "patch", "exclusion", "variable", "workload", "asset"},
		}), bounded(link, link.edit))

	register(link, "publish_draft",
		"Publish a draft as the next revision. A policy may require a change request instead.",
		replaces, nil, bounded(link, link.publish))
}

func (link *bridge) preview(ctx context.Context, input previewInput) (report, error) {
	result := report{Record: map[string]any{}, Related: map[string]any{}, Notice: notice}

	space, draft, err := link.target(ctx, input.Workspace, "draft", input.Draft)

	if err != nil {
		return result, err
	}

	result.Record, err = record(link.api.GetDraft(ctx, space, draft))

	if err != nil {
		return result, err
	}

	result.Related["changes"], err = record(link.api.ListChanges(ctx, space, draft, &client.ListChangesParams{}))

	if err != nil {
		return result, err
	}

	size := pageSize(input.Limit)

	params := &client.PreviewDraftParams{Limit: &size}

	if input.Cursor != "" {
		params.Cursor = &input.Cursor
	}

	result.Related["preview"], err = record(link.api.PreviewDraft(ctx, space, draft, params))

	if err != nil {
		return result, err
	}

	result.Related["readiness"], err = record(link.api.GetDraftReadiness(ctx, space, draft))

	if err != nil || input.Application == "" {
		return result, err
	}

	scope, stage, err := link.pair(ctx, space, input.Application, input.Environment)

	if err != nil {
		return result, err
	}

	result.Related["diff"], err = record(link.api.DiffDraft(ctx, space, draft, &client.DiffDraftParams{
		ApplicationID: scope, EnvironmentID: stage,
	}))

	return result, err
}

func (link *bridge) create(ctx context.Context, input createInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	space, err := link.workspace(ctx, input.Workspace)

	if err != nil {
		return result, err
	}

	result.Record, err = record(link.api.CreateDraft(ctx, space, client.DraftCreate{Title: input.Title}))

	return result, err
}

func (link *bridge) revert(ctx context.Context, input revertInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	space, err := link.workspace(ctx, input.Workspace)

	if err != nil {
		return result, err
	}

	body := client.RevertRequest{Mode: client.RevertMode(input.Mode)}

	if input.Title != "" {
		body.Title = &input.Title
	}

	if input.Scope != "" {
		found, err := link.scope(ctx, space, input.Scope)

		if err != nil {
			return result, err
		}

		body.ScopeID = &found
	}

	if input.Environment != "" {
		found, err := link.environment(ctx, space, input.Environment)

		if err != nil {
			return result, err
		}

		body.EnvironmentID = &found
	}

	result.Record, err = record(link.api.RevertRevision(ctx, space, input.Revision, body))

	return result, err
}

func (link *bridge) edit(ctx context.Context, input editInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	space, draft, err := link.target(ctx, input.Workspace, "draft", input.Draft)

	if err != nil {
		return result, err
	}

	switch input.Action {
	case "discard":
		_, err = receive(link.api.DiscardDraft(ctx, space, draft))

		result.Record["discarded"] = draft.String()

		return result, err
	case "remove":
		change, err := identifier("change", input.Change)

		if err != nil {
			return result, err
		}

		_, err = receive(link.api.RemoveChange(ctx, space, draft, change))

		result.Record["removed"] = change.String()

		return result, err
	case "extract":
		change, err := identifier("change", input.Change)

		if err != nil {
			return result, err
		}

		decisions := extraction(input.Extract)

		if decisions == nil {
			return result, invalid("Name the findings to extract, or all.")
		}

		result.Record, err = record(link.api.DecideChangeCredentials(ctx, space, draft, change, *decisions))

		return result, err
	}

	body, err := link.change(ctx, space, input)

	if err != nil {
		return result, err
	}

	encoded, err := json.Marshal(body)

	if err != nil {
		return result, fmt.Errorf("encode the change: %w", err)
	}

	content := bytes.NewReader(encoded)

	result.Record, err = record(link.api.PutChangeWithBody(ctx, space, draft, "application/json", content))

	return result, err
}

// extraction turns finding IDs into decisions. A credential is never allowed here, because that takes a person.
func extraction(findings []string) *client.CredentialDecisions {
	if len(findings) == 0 {
		return nil
	}

	action := client.CredentialExtract

	if slices.Contains(findings, "all") {
		return &client.CredentialDecisions{All: &action}
	}

	chosen := make([]client.CredentialDecision, len(findings))

	for index, id := range findings {
		chosen[index] = client.CredentialDecision{ID: id, Action: action}
	}

	return &client.CredentialDecisions{Findings: &chosen}
}

// change builds the request body that sets or deletes one entry.
func (link *bridge) change(ctx context.Context, space uuid.UUID, input editInput) (map[string]any, error) {
	kind := input.Kind

	if kind == "" {
		kind = "file"
	}

	path := input.Path

	if kind == "workload" {
		path = kind
	}

	scope, err := link.scope(ctx, space, input.Scope)

	if err != nil {
		return nil, err
	}

	body := map[string]any{"scopeId": scope, "kind": kind, "path": path}

	if input.Environment != "" {
		body["environmentId"], err = link.environment(ctx, space, input.Environment)

		if err != nil {
			return nil, err
		}
	}

	if input.Action == "delete" {
		body["delete"] = true

		return body, nil
	}

	body["mandatory"] = input.Mandatory

	if decisions := extraction(input.Extract); decisions != nil {
		body["credentials"] = decisions
	}

	for field, references := range map[string][]string{"include": input.Include, "exclude": input.Exclude} {
		if len(references) == 0 {
			continue
		}

		selected := make([]uuid.UUID, len(references))

		for index, reference := range references {
			if selected[index], err = link.scope(ctx, space, reference); err != nil {
				return nil, err
			}
		}

		body[field] = selected
	}

	switch kind {
	case "file":
		if input.Content == nil {
			return nil, invalid("A file needs content.")
		}

		body["file"] = map[string]any{
			"text": *input.Content, "executable": input.Executable, "template": input.Template,
		}
	case "patch", "workload":
		if input.Document == nil {
			return nil, invalid("A " + kind + " needs a document.")
		}

		body[kind] = input.Document

		if kind == "patch" && input.Template {
			body["template"] = true
		}
	case "variable":
		body["variable"], err = link.variable(ctx, space, input)
	case "asset":
		body["asset"], err = link.asset(ctx, space, input)
	}

	return body, err
}

func (link *bridge) variable(ctx context.Context, space uuid.UUID, input editInput) (map[string]any, error) {
	if (input.Value == nil) == (input.Secret == "") {
		return nil, invalid("A variable takes exactly one of value or secret.")
	}

	if input.Value != nil {
		return map[string]any{"literal": *input.Value}, nil
	}

	found, err := link.vault(ctx, space, input.Secret)

	if err != nil {
		return nil, err
	}

	reference := map[string]any{"id": found}

	if input.Version > 0 {
		reference["version"] = input.Version
	}

	return map[string]any{"secret": reference}, nil
}

// vault resolves a secret by ID or name.
func (link *bridge) vault(ctx context.Context, space uuid.UUID, reference string) (uuid.UUID, error) {
	if parsed, err := uuid.Parse(reference); err == nil {
		return parsed, nil
	}

	items, err := drain[client.Secret](func(limit *int, cursor *string) (*http.Response, error) {
		return link.api.ListSecrets(ctx, space, &client.ListSecretsParams{Limit: limit, Cursor: cursor})
	})

	if err != nil {
		return uuid.Nil, err
	}

	found, err := pick("secret", reference, items, func(item client.Secret) string { return item.Name })

	return found.ID, err
}

// asset refers to content that was uploaded before. The bytes of an asset never pass through this server.
func (link *bridge) asset(ctx context.Context, space uuid.UUID, input editInput) (map[string]any, error) {
	if input.Asset == "" {
		return nil, invalid("An asset entry needs the name or ID of an uploaded asset.")
	}

	found, err := uuid.Parse(input.Asset)

	if err != nil {
		items, err := drain[client.Asset](func(limit *int, cursor *string) (*http.Response, error) {
			return link.api.ListAssets(ctx, space, &client.ListAssetsParams{Limit: limit, Cursor: cursor})
		})

		if err != nil {
			return nil, err
		}

		match, err := pick("asset", input.Asset, items, func(item client.Asset) string { return item.Name })

		if err != nil {
			return nil, err
		}

		found = match.ID
	}

	reference := map[string]any{"id": found, "executable": input.Executable}

	if input.Pinned > 0 {
		reference["version"] = input.Pinned
	}

	return reference, nil
}

func (link *bridge) publish(ctx context.Context, input publishInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	space, draft, err := link.target(ctx, input.Workspace, "draft", input.Draft)

	if err != nil {
		return result, err
	}

	var body client.DraftPublish

	if input.Message != "" {
		body.Message = &input.Message
	}

	result.Record, err = record(link.api.PublishDraft(ctx, space, draft, body))

	return result, err
}
