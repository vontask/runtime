package mcp

import (
	"context"
	"errors"
	"net/http"

	"github.com/oapi-codegen/runtime/types"

	"github.com/vontask/runtime/internal/client"
)

var quotaResources = []string{
	"instances", "backups", "backup_bytes", "applications", "environments", "groups", "templates",
	"assets", "asset_bytes", "datastores", "workflows",
}

type quotaListInput struct {
	Workspace     string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	Scope         string `json:"scope,omitempty" jsonschema:"only quotas at this application, group, or workspace path or ID"`
	PrincipalKind string `json:"principalKind,omitempty" jsonschema:"only quotas for this principal kind: user or token"`
	PrincipalID   string `json:"principalId,omitempty" jsonschema:"only quotas for this user or token ID"`
	Resource      string `json:"resource,omitempty" jsonschema:"only quotas for this resource"`
	Limit         int    `json:"limit,omitempty" jsonschema:"page size, default 25, at most 100"`
	Cursor        string `json:"cursor,omitempty" jsonschema:"nextCursor of the previous page"`
}

type quotaPreviewInput struct {
	Workspace     string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	Scope         string `json:"scope,omitempty" jsonschema:"application, group, or workspace path or ID; absent means the workspace root"`
	PrincipalKind string `json:"principalKind,omitempty" jsonschema:"limit as this principal kind: user or token"`
	PrincipalID   string `json:"principalId,omitempty" jsonschema:"limit as this user or token ID"`
}

type quotaManageInput struct {
	Action        string `json:"action" jsonschema:"set, update, or delete"`
	Workspace     string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	Quota         string `json:"quota,omitempty" jsonschema:"quota ID for update or delete"`
	Scope         string `json:"scope,omitempty" jsonschema:"application, group, or workspace path or ID that holds the quota, for set"`
	PrincipalKind string `json:"principalKind,omitempty" jsonschema:"limit only this principal kind: user or token"`
	PrincipalID   string `json:"principalId,omitempty" jsonschema:"limit only this user or token ID"`
	Resource      string `json:"resource,omitempty" jsonschema:"resource to limit, for set"`
	Limit         *int64 `json:"limit,omitempty" jsonschema:"non-negative limit in the resource's unit"`
}

func (link *bridge) quotas() {
	register(link, "read_quotas",
		"List delegated quotas, newest first, optionally filtered by application, group, or workspace, principal, or resource. Only quotas "+
			"where your credential holds policy.manage are shown.",
		reads, choices[quotaListInput](map[string][]string{
			"principalKind": {"user", "token"},
			"resource":      quotaResources,
		}), bounded(link, link.listQuotas))

	register(link, "preview_quotas",
		"Show the resulting delegated limits, current use, and remaining room for an application, group, or workspace and principal, defaulting "+
			"to the whole workspace and the caller. Limits where you lack policy.manage are omitted and still "+
			"enforce.",
		reads, choices[quotaPreviewInput](map[string][]string{
			"principalKind": {"user", "token"},
		}), bounded(link, link.previewQuotas))

	register(link, "manage_quotas",
		"Create a quota at an application, group, or workspace for everyone or one principal, change its limit, or remove it. The server "+
			"requires policy.manage at the quota's application, group, or workspace and records each change in the audit log. Only manage "+
			"quotas when the user asked you to. An administration policy can require approval for every one of "+
			"these changes, which is then made through a change request.",
		replaces, choices[quotaManageInput](map[string][]string{
			"action":        {"set", "update", "delete"},
			"principalKind": {"user", "token"},
			"resource":      quotaResources,
		}), bounded(link, func(ctx context.Context, input quotaManageInput) (report, error) {
			result, err := link.manageQuotas(ctx, input)

			return result, explainQuota(err)
		}))
}

// explainQuota says how an approval of a quota change is obtained, which the general advice does not cover.
func explainQuota(err error) error {
	var refused *refusal

	if errors.As(err, &refused) && refused.Code == "approval_required" {
		refused.Next = "An administration policy requires approval. Do not retry directly. Ask the person to open " +
			"a change request in the dashboard or with runtime proposal request, using the action quota.create, " +
			"quota.update, or quota.delete. Reviewers then approve it with decide, and publish_proposal applies it."
	}

	return err
}

func quotaPrincipal(kindValue, idValue string) (*client.QuotaPrincipalKind, *types.UUID, error) {
	if (kindValue == "") != (idValue == "") {
		return nil, nil, invalid("Give both principalKind and principalId, or neither.")
	}

	if kindValue == "" {
		return nil, nil, nil
	}

	kind := client.QuotaPrincipalKind(kindValue)

	if !kind.Valid() {
		return nil, nil, invalid("The principalKind must be user or token.")
	}

	found, err := identifier("principal", idValue)

	if err != nil {
		return nil, nil, err
	}

	value := types.UUID(found)

	return &kind, &value, nil
}

func quotaResource(value string) (client.QuotaResource, error) {
	resource := client.QuotaResource(value)

	if !resource.Valid() {
		return "", invalid("The resource must be one of " + joinQuotaResources() + ".")
	}

	return resource, nil
}

func joinQuotaResources() string {
	result := ""

	for index, resource := range quotaResources {
		if index > 0 {
			result += ", "
		}

		result += resource
	}

	return result
}

func quotaLimit(value *int64) (int64, error) {
	if value == nil {
		return 0, invalid("A limit is required and must be a non-negative integer.")
	}

	if *value < 0 {
		return 0, invalid("The limit must not be negative.")
	}

	return *value, nil
}

func (link *bridge) listQuotas(ctx context.Context, input quotaListInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	kind, principal, err := quotaPrincipal(input.PrincipalKind, input.PrincipalID)

	if err != nil {
		return result, err
	}

	params := &client.ListQuotasParams{PrincipalKind: kind, PrincipalID: principal}

	if input.Resource != "" {
		resource, err := quotaResource(input.Resource)

		if err != nil {
			return result, err
		}

		params.Resource = &resource
	}

	space, err := link.workspace(ctx, input.Workspace)

	if err != nil {
		return result, err
	}

	if input.Scope != "" {
		found, err := link.scope(ctx, space, input.Scope)

		if err != nil {
			return result, err
		}

		params.ScopeID = &found
	}

	items, err := gather(func(limit *int, cursor *string) (*http.Response, error) {
		page := *params
		page.Limit, page.Cursor = limit, cursor

		return link.api.ListQuotas(ctx, space, &page)
	}, input.Limit, input.Cursor, nil)

	if err != nil {
		return result, err
	}

	result.Record["items"] = items.Items

	if items.Cursor != "" {
		result.Record["nextCursor"] = items.Cursor
		result.Next = "Call read_quotas with the same filters and cursor set to nextCursor for the next page."
	}

	return result, nil
}

func (link *bridge) previewQuotas(ctx context.Context, input quotaPreviewInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	kind, principal, err := quotaPrincipal(input.PrincipalKind, input.PrincipalID)

	if err != nil {
		return result, err
	}

	space, err := link.workspace(ctx, input.Workspace)

	if err != nil {
		return result, err
	}

	params := &client.PreviewQuotasParams{
		PrincipalKind: kind,
		PrincipalID:   principal,
	}

	if input.Scope != "" {
		found, err := link.scope(ctx, space, input.Scope)

		if err != nil {
			return result, err
		}

		params.ScopeID = &found
	}

	result.Record, err = record(link.api.PreviewQuotas(ctx, space, params))

	return result, err
}

func (link *bridge) manageQuotas(ctx context.Context, input quotaManageInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	switch input.Action {
	case "set":
		if input.Scope == "" {
			return result, invalid("Setting a quota needs an application, group, or workspace.")
		}

		resource, err := quotaResource(input.Resource)

		if err != nil {
			return result, err
		}

		limit, err := quotaLimit(input.Limit)

		if err != nil {
			return result, err
		}

		kind, principal, err := quotaPrincipal(input.PrincipalKind, input.PrincipalID)

		if err != nil {
			return result, err
		}

		space, err := link.workspace(ctx, input.Workspace)

		if err != nil {
			return result, err
		}

		scope, err := link.scope(ctx, space, input.Scope)

		if err != nil {
			return result, err
		}

		body := client.QuotaCreate{
			ScopeID: scope, Resource: resource, Limit: limit, PrincipalKind: kind, PrincipalID: principal,
		}

		result.Record, err = record(link.api.CreateQuota(ctx, space, body))

		if err == nil {
			result.Next = "Use read_quotas or preview_quotas to see the effective limits and remaining room."
		}

		return result, err
	case "update":
		id, err := identifier("quota", input.Quota)

		if err != nil {
			return result, err
		}

		limit, err := quotaLimit(input.Limit)

		if err != nil {
			return result, err
		}

		space, err := link.workspace(ctx, input.Workspace)

		if err != nil {
			return result, err
		}

		result.Record, err = record(link.api.UpdateQuota(ctx, space, id, client.QuotaUpdate{Limit: limit}))

		if err == nil {
			result.Next = "Use preview_quotas to see the changed limit and remaining room."
		}

		return result, err
	case "delete":
		id, err := identifier("quota", input.Quota)

		if err != nil {
			return result, err
		}

		space, err := link.workspace(ctx, input.Workspace)

		if err != nil {
			return result, err
		}

		if _, err := receive(link.api.DeleteQuota(ctx, space, id)); err != nil {
			return result, err
		}

		result.Record = map[string]any{"deleted": true, "id": id.String()}

		return result, nil
	default:
		return result, invalid("The quota action is one of set, update, or delete.")
	}
}
