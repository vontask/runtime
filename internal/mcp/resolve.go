package mcp

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/client"
)

// pick returns the only item that any of the keys equals reference, trying each key in turn.
func pick[Item any](noun, reference string, items []Item, keys ...func(Item) string) (Item, error) {
	var none Item

	for _, key := range keys {
		var found []Item

		for _, item := range items {
			if key(item) == reference {
				found = append(found, item)
			}
		}

		if len(found) == 1 {
			return found[0], nil
		}

		if len(found) > 1 {
			return none, invalid(fmt.Sprintf("%q matches several %ss. Use an ID from find.", reference, noun))
		}
	}

	return none, &refusal{
		Code: "not_found", Message: fmt.Sprintf("No %s matches %q.", noun, reference), Next: guidance["not_found"],
	}
}

func identifier(noun, reference string) (uuid.UUID, error) {
	parsed, err := uuid.Parse(reference)

	if err != nil {
		return uuid.Nil, invalid("The " + noun + " must be given by its ID.")
	}

	return parsed, nil
}

func (link *bridge) workspace(ctx context.Context, reference string) (uuid.UUID, error) {
	if reference == "" {
		reference = link.options.Workspace
	}

	if parsed, err := uuid.Parse(reference); err == nil {
		return parsed, nil
	}

	items, err := drain[client.Workspace](func(limit *int, cursor *string) (*http.Response, error) {
		return link.api.ListWorkspaces(ctx, &client.ListWorkspacesParams{Limit: limit, Cursor: cursor})
	})

	if err != nil {
		return uuid.Nil, err
	}

	if reference == "" {
		if len(items) != 1 {
			return uuid.Nil, invalid("Name the workspace; use find with kind workspace to list them.")
		}

		return items[0].ID, nil
	}

	found, err := pick("workspace", reference, items, func(item client.Workspace) string { return item.Slug })

	return found.ID, err
}

// scope resolves an ID, a path from the root, "." for the root, or an unambiguous slug.
func (link *bridge) scope(ctx context.Context, space uuid.UUID, reference string) (uuid.UUID, error) {
	if parsed, err := uuid.Parse(reference); err == nil {
		return parsed, nil
	}

	if reference == "" {
		return uuid.Nil, invalid("A path or ID of an application, group, or workspace is required.")
	}

	items, err := drain[client.Scope](func(limit *int, cursor *string) (*http.Response, error) {
		return link.api.ListScopes(ctx, space, &client.ListScopesParams{Limit: limit, Cursor: cursor})
	})

	if err != nil {
		return uuid.Nil, err
	}

	trimmed := strings.Trim(reference, "/")

	if reference == "." {
		trimmed = ""
	}

	route := func(item client.Scope) string { return item.Path }

	keys := []func(client.Scope) string{route}

	// A bare slug counts only when no scope has it as a complete path.
	exact := slices.ContainsFunc(items, func(item client.Scope) bool { return item.Path == trimmed })

	if !exact && trimmed != "" && !strings.Contains(trimmed, "/") {
		keys = append(keys, func(item client.Scope) string { return item.Slug })
	}

	found, err := pick("scope", trimmed, items, keys...)

	return found.ID, err
}

func (link *bridge) environment(ctx context.Context, space uuid.UUID, reference string) (uuid.UUID, error) {
	if parsed, err := uuid.Parse(reference); err == nil {
		return parsed, nil
	}

	if reference == "" {
		return uuid.Nil, invalid("An environment is required.")
	}

	items, err := drain[client.Environment](func(limit *int, cursor *string) (*http.Response, error) {
		return link.api.ListEnvironments(ctx, space, &client.ListEnvironmentsParams{Limit: limit, Cursor: cursor})
	})

	if err != nil {
		return uuid.Nil, err
	}

	found, err := pick("environment", reference, items,
		func(item client.Environment) string { return item.Slug },
		func(item client.Environment) string { return item.Name })

	return found.ID, err
}

// pair resolves a workspace's application and environment together.
func (link *bridge) pair(ctx context.Context, space uuid.UUID, app, env string) (uuid.UUID, uuid.UUID, error) {
	scope, err := link.scope(ctx, space, app)

	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}

	stage, err := link.environment(ctx, space, env)

	return scope, stage, err
}

// target resolves the workspace and the ID that most tools about one resource take.
func (link *bridge) target(ctx context.Context, workspace, noun, reference string) (uuid.UUID, uuid.UUID, error) {
	found, err := identifier(noun, reference)

	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}

	space, err := link.workspace(ctx, workspace)

	return space, found, err
}
