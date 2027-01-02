package command

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/client"
)

// match returns the only item whose key equals reference, trying each key in turn.
func match[T any](noun, reference string, items []record[T], id func(T) uuid.UUID, keys ...func(T) string) (T, error) {
	var none T

	for _, key := range keys {
		var found []T

		for _, item := range items {
			if key(item.value) == reference {
				found = append(found, item.value)
			}
		}

		if len(found) == 1 {
			return found[0], nil
		}

		if len(found) > 1 {
			candidates := make([]string, len(found))

			for index, item := range found {
				candidates[index] = id(item).String()
			}

			list := strings.Join(candidates, ", ")

			return none, &failure{
				Code:    "ambiguous_reference",
				Message: fmt.Sprintf("%q matches several %ss. Use one of these IDs: %s.", reference, noun, list),
				exit:    exitUsage,
			}
		}
	}

	message := fmt.Sprintf("No %s matches %q.", noun, reference)

	return none, &failure{Code: "not_found", Message: message, exit: exitMissing}
}

// lookup returns reference unchanged when it is an ID, and otherwise searches the listing.
func lookup[T any](
	noun, reference string, next pager, id func(T) uuid.UUID, keys ...func(T) string,
) (uuid.UUID, error) {
	if parsed, err := uuid.Parse(reference); err == nil {
		return parsed, nil
	}

	items, err := all[T](next)

	if err != nil {
		return uuid.Nil, err
	}

	found, err := match(noun, reference, items, id, keys...)

	if err != nil {
		return uuid.Nil, err
	}

	return id(found), nil
}

func (cli *console) scoped(ctx context.Context) (*client.Client, uuid.UUID, error) {
	api, err := cli.connect()

	if err != nil {
		return nil, uuid.Nil, err
	}

	chosen, err := cli.destination()

	if err != nil {
		return nil, uuid.Nil, err
	}

	reference := first(cli.flags.workspace, cli.streams.Environment("RUNTIME_WORKSPACE"), chosen.profile.Workspace)

	if parsed, err := uuid.Parse(reference); err == nil {
		return api, parsed, nil
	}

	items, err := all[client.Workspace](func(limit *int, cursor *string) (*http.Response, error) {
		return api.ListWorkspaces(ctx, &client.ListWorkspacesParams{Limit: limit, Cursor: cursor})
	})

	if err != nil {
		return nil, uuid.Nil, err
	}

	if reference == "" {
		if len(items) != 1 {
			return nil, uuid.Nil, usage("Choose a workspace with --workspace or RUNTIME_WORKSPACE.")
		}

		return api, items[0].value.ID, nil
	}

	found, err := match("workspace", reference, items,
		func(item client.Workspace) uuid.UUID { return item.ID },
		func(item client.Workspace) string { return item.Slug })

	return api, found.ID, err
}

// branches lists the tree with archived scopes, which commands can still name. Deleted ones may share a path with others.
func (cli *console) branches(ctx context.Context, space uuid.UUID, deleted bool) ([]record[client.Scope], error) {
	if cli.tree != nil && !deleted {
		return cli.tree, nil
	}

	items, err := all[client.Scope](func(limit *int, cursor *string) (*http.Response, error) {
		return cli.api.ListScopes(ctx, space, &client.ListScopesParams{
			Limit: limit, Cursor: cursor, Archived: new(true), Deleted: &deleted,
		})
	})

	if !deleted {
		cli.tree = items
	}

	return items, err
}

// scope resolves an ID, a path from the root, "." for the root, or an unambiguous slug.
func (cli *console) scope(ctx context.Context, space uuid.UUID, reference string) (uuid.UUID, error) {
	if parsed, err := uuid.Parse(reference); err == nil {
		return parsed, nil
	}

	if reference == "" {
		return uuid.Nil, usage("A path or ID of an application, group, or workspace is required.")
	}

	items, err := cli.branches(ctx, space, false)

	if err != nil {
		return uuid.Nil, err
	}

	identify := func(item client.Scope) uuid.UUID { return item.ID }

	route := func(item client.Scope) string { return item.Path }

	if reference == "." || reference == "/" {
		found, err := match("scope", "", items, identify, route)

		return found.ID, err
	}

	trimmed := strings.Trim(reference, "/")

	keys := []func(client.Scope) string{route}

	// A bare slug is accepted only when no scope has it as a complete path.
	exact := slices.ContainsFunc(items, func(item record[client.Scope]) bool { return item.value.Path == trimmed })

	if !exact && !strings.Contains(trimmed, "/") {
		keys = append(keys, func(item client.Scope) string {
			// An archived scope needs its path, so that it never makes the slug of another one ambiguous.
			if item.ArchivedAt != nil {
				return ""
			}

			return item.Slug
		})
	}

	found, err := match("scope", trimmed, items, identify, keys...)

	return found.ID, err
}

func (cli *console) environment(ctx context.Context, space uuid.UUID, reference string) (uuid.UUID, error) {
	if reference == "" {
		return uuid.Nil, usage("--env is required.")
	}

	return lookup("environment", reference, func(limit *int, cursor *string) (*http.Response, error) {
		return cli.api.ListEnvironments(ctx, space, &client.ListEnvironmentsParams{Limit: limit, Cursor: cursor})
	},
		func(item client.Environment) uuid.UUID { return item.ID },
		func(item client.Environment) string { return item.Slug },
		func(item client.Environment) string { return item.Name })
}

// filters resolves the optional application and environment references a listing accepts.
func (cli *console) filters(ctx context.Context, space uuid.UUID, app, env string) (*uuid.UUID, *uuid.UUID, error) {
	var scope, stage *uuid.UUID

	if app != "" {
		found, err := cli.scope(ctx, space, app)

		if err != nil {
			return nil, nil, err
		}

		scope = &found
	}

	if env != "" {
		found, err := cli.environment(ctx, space, env)

		if err != nil {
			return nil, nil, err
		}

		stage = &found
	}

	return scope, stage, nil
}

// pair resolves an application and environment that a command requires together.
func (cli *console) pair(ctx context.Context, space uuid.UUID, app, env string) (uuid.UUID, uuid.UUID, error) {
	scope, err := cli.scope(ctx, space, app)

	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}

	stage, err := cli.environment(ctx, space, env)

	return scope, stage, err
}
