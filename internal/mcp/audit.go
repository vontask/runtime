package mcp

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/client"
)

type searchInput struct {
	Workspace string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	Action    string `json:"action,omitempty" jsonschema:"such as grant.created"`
	Outcome   string `json:"outcome,omitempty" jsonschema:"succeeded, denied, or failed"`
	Principal string `json:"principal,omitempty" jsonschema:"ID of who acted"`
	Resource  string `json:"resource,omitempty" jsonschema:"ID of what was acted on"`
	Scope     string `json:"scope,omitempty" jsonschema:"application, group, or workspace path or ID"`
	Group     string `json:"group,omitempty" jsonschema:"group path or ID, for everything that concerns it or a member"`
	Instance  string `json:"instance,omitempty" jsonschema:"instance ID, for it and its operations"`
	From      string `json:"from,omitempty" jsonschema:"earliest time, RFC 3339"`
	Until     string `json:"to,omitempty" jsonschema:"latest time, RFC 3339"`
	Cursor    string `json:"cursor,omitempty" jsonschema:"nextCursor of the previous page"`
	Limit     int    `json:"limit,omitempty" jsonschema:"page size, default 25"`
}

type verifyInput struct {
	Workspace string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
}

func (link *bridge) auditing() {
	register(link, "search_audit", "Search a workspace's audit history, newest first.",
		reads, nil, bounded(link, link.search))

	register(link, "verify_audit", "Check that a workspace's audit history has not been altered.",
		reads, nil, bounded(link, link.verify))
}

func (link *bridge) search(ctx context.Context, input searchInput) (listing, error) {
	empty := listing{Items: []map[string]any{}}

	space, err := link.workspace(ctx, input.Workspace)

	if err != nil {
		return empty, err
	}

	var filter client.ListAuditsParams

	if input.Action != "" {
		filter.Action = &input.Action
	}

	if input.Outcome != "" {
		outcome := client.AuditOutcomeFilter(input.Outcome)

		filter.Outcome = &outcome
	}

	for _, selection := range []struct {
		reference string
		field     **uuid.UUID
	}{{input.Principal, &filter.PrincipalID}, {input.Resource, &filter.ResourceID}, {input.Instance, &filter.InstanceID}} {
		if selection.reference == "" {
			continue
		}

		found, err := identifier("principal, resource, or instance", selection.reference)

		if err != nil {
			return empty, err
		}

		*selection.field = &found
	}

	if input.Scope != "" {
		found, err := link.scope(ctx, space, input.Scope)

		if err != nil {
			return empty, err
		}

		filter.ScopeID = &found
	}

	if input.Group != "" {
		found, err := link.scope(ctx, space, input.Group)

		if err != nil {
			return empty, err
		}

		filter.GroupID = &found
	}

	for _, selection := range []struct {
		text  string
		field **time.Time
	}{{input.From, &filter.From}, {input.Until, &filter.To}} {
		if selection.text == "" {
			continue
		}

		moment, err := time.Parse(time.RFC3339, selection.text)

		if err != nil {
			return empty, invalid("Times must be RFC 3339, such as 2026-01-31T00:00:00Z.")
		}

		*selection.field = &moment
	}

	return gather(func(limit *int, cursor *string) (*http.Response, error) {
		params := filter

		params.Limit, params.Cursor = limit, cursor

		return link.api.ListAudits(ctx, space, &params)
	}, input.Limit, input.Cursor, nil)
}

func (link *bridge) verify(ctx context.Context, input verifyInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	space, err := link.workspace(ctx, input.Workspace)

	if err != nil {
		return result, err
	}

	result.Record, err = record(link.api.VerifyAudits(ctx, space, &client.VerifyAuditsParams{}))

	return result, err
}
