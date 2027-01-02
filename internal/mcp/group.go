package mcp

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/client"
)

type groupInput struct {
	Group     string `json:"group" jsonschema:"group path or ID. With view groups also an application, with view instances also the root."`
	View      string `json:"view,omitempty" jsonschema:"contents counts what is in it and shows its rule (default), members lists one level, instances lists all at any depth, reason explains one instance, groups lists the groups that include it, waiting lists members that wait for access"`
	Workspace string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	Instance  string `json:"instance,omitempty" jsonschema:"instance ID, for view reason"`
	Relation  string `json:"relation,omitempty" jsonschema:"home for what lives there, included for what is only included, for views members and instances"`
	Query     string `json:"query,omitempty" jsonschema:"text in the name, for views members and instances"`
	Limit     int    `json:"limit,omitempty" jsonschema:"page size, default 25"`
	Cursor    string `json:"cursor,omitempty" jsonschema:"nextCursor of the previous page"`
}

// revision is a change to what a group includes. The settings of its members never change with it.
type revision struct {
	Group     string `json:"group" jsonschema:"group path or ID"`
	Workspace string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`

	Scopes       []string `json:"includeScopes,omitempty" jsonschema:"groups and applications to include, by path or ID"`
	Environments []string `json:"environments,omitempty" jsonschema:"include the applications only in these environments"`
	Instances    []string `json:"includeInstances,omitempty" jsonschema:"instance IDs to include"`

	Places  []string `json:"removeScopes,omitempty" jsonschema:"included groups and applications to remove"`
	Members []string `json:"removeInstances,omitempty" jsonschema:"included instance IDs to remove"`

	Rule    *criteria `json:"rule,omitempty" jsonschema:"a complete new rule, which includes every instance that meets all of it"`
	Cleared bool      `json:"clearRule,omitempty" jsonschema:"remove the rule"`

	Applications []string `json:"approveApplications,omitempty" jsonschema:"new applications to cover in access that would let them wait. Extends access, so only when the user asked"`
	Approved     []string `json:"approveInstances,omitempty" jsonschema:"new instance IDs to cover in access that would let them wait. Extends access, so only when the user asked"`
}

type criteria struct {
	Applications []string          `json:"applications,omitempty" jsonschema:"one of these applications, by path or ID"`
	Environments []string          `json:"environments,omitempty" jsonschema:"one of these environments"`
	Providers    []string          `json:"providers,omitempty" jsonschema:"instances that run with one of these"`
	Labels       map[string]string `json:"labels,omitempty" jsonschema:"all of these labels"`
}

type changeInput struct {
	revision

	Version int `json:"version" jsonschema:"version of the group that the preview named, so that nothing unseen changes"`
}

func (link *bridge) grouping() {
	register(link, "inspect_group",
		"Show what a group contains. What lives in a group takes its settings from there. What it only includes keeps "+
			"its own settings and is managed together with the rest.",
		reads, choices[groupInput](map[string][]string{
			"view":     {"contents", "members", "instances", "reason", "groups", "waiting"},
			"relation": {"home", "included"},
		}), bounded(link, link.contents))

	register(link, "preview_group",
		"Show which instances a change to a group would add or remove, in it and in every group that contains it, and "+
			"whose access would change. Nothing is changed.",
		reads, nil, bounded(link, link.forecast))

	register(link, "change_group",
		"Include or remove groups, applications, and instances, or replace the rule of a group. Preview the same change "+
			"first. To move what lives in a group, use the command line or the dashboard.",
		replaces, nil, bounded(link, link.regroup))
}

func (link *bridge) contents(ctx context.Context, input groupInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	space, group, err := link.position(ctx, input.Workspace, input.Group)

	if err != nil {
		return result, err
	}

	if input.View == "" || input.View == "contents" {
		result.Record, err = record(link.api.GetGroupContents(ctx, space, group))

		return result, err
	}

	if input.View == "reason" {
		instance, err := identifier("instance", input.Instance)

		if err != nil {
			return result, err
		}

		result.Record, err = record(link.api.ExplainGroupInstance(ctx, space, group, instance))

		return result, err
	}

	var relation *client.GroupRelation
	var search *string

	if input.Relation != "" {
		relation = new(client.GroupRelation(input.Relation))
	}

	if input.Query != "" {
		search = &input.Query
	}

	page, err := gather(func(limit *int, cursor *string) (*http.Response, error) {
		switch input.View {
		case "members":
			return link.api.ListGroupMembers(ctx, space, group, &client.ListGroupMembersParams{
				Limit: limit, Cursor: cursor, Relation: relation, Search: search,
			})
		case "instances":
			return link.api.ListGroupInstances(ctx, space, group, &client.ListGroupInstancesParams{
				Limit: limit, Cursor: cursor, Relation: relation, Search: search,
			})
		case "groups":
			return link.api.ListIncludingGroups(ctx, space, group, &client.ListIncludingGroupsParams{
				Limit: limit, Cursor: cursor,
			})
		default:
			return link.api.ListInstanceAccessRequests(ctx, space, &client.ListInstanceAccessRequestsParams{
				Limit: limit, Cursor: cursor, GroupID: &group,
			})
		}
	}, input.Limit, input.Cursor, nil)

	result.Record["items"] = page.Items

	if page.Cursor != "" {
		result.Record["nextCursor"] = page.Cursor
	}

	return result, err
}

func (link *bridge) forecast(ctx context.Context, input revision) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	space, group, err := link.position(ctx, input.Workspace, input.Group)

	if err != nil {
		return result, err
	}

	current, err := fetch[client.GroupContents](link.api.GetGroupContents(ctx, space, group))

	if err != nil {
		return result, err
	}

	body, err := link.compose(ctx, space, input)

	if err != nil {
		return result, err
	}

	body.Version = current.Version

	result.Record, err = record(link.api.PreviewGroupContents(ctx, space, group, body))

	if err == nil {
		result.Related = map[string]any{"version": current.Version}
		result.Next = "Show the user what would change, then call change_group with the same change and this version."
	}

	return result, err
}

func (link *bridge) regroup(ctx context.Context, input changeInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	space, group, err := link.position(ctx, input.Workspace, input.Group)

	if err != nil {
		return result, err
	}

	body, err := link.compose(ctx, space, input.revision)

	if err != nil {
		return result, err
	}

	body.Version = input.Version

	result.Record, err = record(link.api.UpdateGroupContents(ctx, space, group, body))

	return result, err
}

// position resolves a workspace and one scope in it.
func (link *bridge) position(ctx context.Context, workspace, reference string) (uuid.UUID, uuid.UUID, error) {
	space, err := link.workspace(ctx, workspace)

	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}

	found, err := link.scope(ctx, space, reference)

	return space, found, err
}

// compose turns references into the body that the preview and the change share.
func (link *bridge) compose(ctx context.Context, space uuid.UUID, input revision) (client.GroupUpdate, error) {
	var body client.GroupUpdate

	place := func(reference string) (uuid.UUID, error) { return link.scope(ctx, space, reference) }
	stage := func(reference string) (uuid.UUID, error) { return link.environment(ctx, space, reference) }
	member := func(reference string) (uuid.UUID, error) { return identifier("instance", reference) }

	var scopes, stages *[]uuid.UUID
	var approved client.MemberChoice

	type list struct {
		references []string

		resolve func(string) (uuid.UUID, error)

		target **[]uuid.UUID
	}

	lists := []list{
		{input.Scopes, place, &scopes},
		{input.Environments, stage, &stages},
		{input.Instances, member, &body.IncludeInstanceIds},
		{input.Places, place, &body.RemoveScopeIds},
		{input.Members, member, &body.RemoveInstanceIds},
		{input.Applications, place, &approved.ApplicationIds},
		{input.Approved, member, &approved.InstanceIds},
	}

	if input.Rule != nil {
		body.Rule = &client.GroupRule{}

		lists = append(lists,
			list{input.Rule.Applications, place, &body.Rule.ApplicationIds},
			list{input.Rule.Environments, stage, &body.Rule.EnvironmentIds},
		)

		if len(input.Rule.Providers) > 0 {
			body.Rule.Providers = &input.Rule.Providers
		}

		if len(input.Rule.Labels) > 0 {
			body.Rule.Labels = new(client.Labels(input.Rule.Labels))
		}
	}

	for _, list := range lists {
		found, err := translate(list.references, list.resolve)

		if err != nil {
			return body, err
		}

		*list.target = found
	}

	if stages != nil && scopes == nil {
		return body, invalid("environments limits the applications in includeScopes, which is empty.")
	}

	if scopes != nil {
		added := make([]client.ScopeInclusion, len(*scopes))

		for index, scope := range *scopes {
			added[index] = client.ScopeInclusion{ScopeID: scope, EnvironmentIds: stages}
		}

		body.IncludeScopes = &added
	}

	if input.Cleared {
		body.ClearRule = &input.Cleared
	}

	if approved.ApplicationIds != nil || approved.InstanceIds != nil {
		body.Approved = &approved
	}

	return body, nil
}

func translate(references []string, resolve func(string) (uuid.UUID, error)) (*[]uuid.UUID, error) {
	if len(references) == 0 {
		return nil, nil
	}

	items := make([]uuid.UUID, len(references))

	for index, reference := range references {
		found, err := resolve(reference)

		if err != nil {
			return nil, err
		}

		items[index] = found
	}

	return &items, nil
}
