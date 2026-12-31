package command

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var contents = view[client.GroupContents]{
	titles: []string{
		"PATH", "ID", "INSTANCES", "WAITING", "HOME APPLICATIONS", "INCLUDED APPLICATIONS", "RULE", "INCOMPLETE",
	},
	row: func(item client.GroupContents) []string {
		return []string{
			first(item.Group.Path, "."), item.Group.ID.String(), number(item.Instances), number(item.Waiting),
			number(item.HomeApplications), number(item.IncludedApplications), criteria(item.Rule),
			answer(item.Incomplete),
		}
	},
	name: func(item client.GroupContents) string { return first(item.Group.Path, ".") },
}

var parts = view[client.GroupMember]{
	titles: []string{"RELATION", "KIND", "NAME", "LIVES IN", "INSTANCES", "WAITING", "ID"},
	row: func(item client.GroupMember) []string {
		home := ""

		if item.Home != nil {
			home = first(item.Home.Path, ".")
		}

		return []string{
			string(item.Relation), string(item.Kind), item.Name, home, number(item.Instances), number(item.Waiting),
			item.ID.String(),
		}
	},
	name: func(item client.GroupMember) string { return item.ID.String() },
}

var residents = view[client.GroupInstance]{
	titles: []string{"RELATION", "NAME", "WAITING", "ID", "APPLICATION ID", "ENVIRONMENT ID"},
	row: func(item client.GroupInstance) []string {
		return []string{
			string(item.Relation), item.Name, answer(item.Waiting), item.InstanceID.String(),
			item.ApplicationID.String(), item.EnvironmentID.String(),
		}
	},
	name: func(item client.GroupInstance) string { return item.InstanceID.String() },
}

var including = view[client.IncludingGroup]{
	titles: []string{"PATH", "ID", "BY RULE", "ENVIRONMENT IDS"},
	row: func(item client.IncludingGroup) []string {
		return []string{
			item.Group.Path, item.Group.ID.String(), answer(item.Matched), joined(item.EnvironmentIds),
		}
	},
	name: func(item client.IncludingGroup) string { return item.Group.Path },
}

var provenance = view[client.GroupProvenance]{
	titles: []string{"SHORTEST PATH", "HELD BY", "INCOMPLETE"},
	row: func(item client.GroupProvenance) []string {
		var route, holders []string

		for _, step := range item.Path {
			route = append(route, first(step.Path, "."))
		}

		for _, reason := range item.Reasons {
			var ways []string

			if reason.Home {
				ways = append(ways, "home")
			}

			if reason.Included {
				ways = append(ways, "included")
			}

			if reason.Matched {
				ways = append(ways, "rule")
			}

			holders = append(holders, first(reason.Scope.Path, ".")+" ("+strings.Join(ways, ", ")+")")
		}

		return []string{strings.Join(route, " > "), strings.Join(holders, ", "), answer(item.Incomplete)}
	},
	name: func(item client.GroupProvenance) string {
		if len(item.Path) == 0 {
			return ""
		}

		return first(item.Path[len(item.Path)-1].Path, ".")
	},
}

var effects = view[client.GroupPreview]{
	titles: []string{"GROUPS", "GRANTS", "OTHER GRANTS", "INCOMPLETE"},
	row: func(item client.GroupPreview) []string {
		var groups, grants []string

		for _, group := range item.Groups {
			groups = append(groups, first(group.Group.Path, ".")+
				" (+"+number(len(group.Joining))+", -"+number(len(group.Leaving))+")")
		}

		for _, grant := range item.Grants {
			grants = append(grants, grant.Subject.Name+" as "+titled(grant.Role, grant.RoleName)+
				" on "+first(grant.Scope.Path, ".")+" ("+number(grant.Whole)+" with the whole role, "+
				number(grant.Approved)+" included, "+number(grant.Waiting)+" waiting, "+
				number(grant.Ending)+" ending)")
		}

		return []string{
			strings.Join(groups, "; "), strings.Join(grants, "; "), number(item.HiddenGrants),
			answer(item.Incomplete),
		}
	},
	name: func(item client.GroupPreview) string { return number(len(item.Groups)) },
}

func answer(value bool) string {
	if value {
		return "yes"
	}

	return "no"
}

func joined(items *[]uuid.UUID) string {
	if items == nil {
		return ""
	}

	names := make([]string, len(*items))

	for index, item := range *items {
		names[index] = item.String()
	}

	return strings.Join(names, ", ")
}

func criteria(rule *client.GroupRule) string {
	if rule == nil {
		return ""
	}

	var names []string

	if text := joined(rule.ApplicationIds); text != "" {
		names = append(names, "application "+text)
	}

	if text := joined(rule.EnvironmentIds); text != "" {
		names = append(names, "environment "+text)
	}

	if rule.Providers != nil {
		names = append(names, "provider "+strings.Join(*rule.Providers, ", "))
	}

	if rule.Labels != nil {
		for _, name := range slices.Sorted(maps.Keys(*rule.Labels)) {
			names = append(names, name+"="+(*rule.Labels)[name])
		}
	}

	return strings.Join(names, "; ")
}

// choice collects references to applications and instances from flags.
type choice struct {
	apps      []string
	instances []string
}

func (cli *console) chosen(ctx context.Context, space uuid.UUID, input choice) (*client.MemberChoice, error) {
	if len(input.apps) == 0 && len(input.instances) == 0 {
		return nil, nil
	}

	var body client.MemberChoice
	var err error

	if body.ApplicationIds, err = cli.places(ctx, space, input.apps); err != nil {
		return nil, err
	}

	body.InstanceIds, err = cli.selected(ctx, space, input.instances)

	return &body, err
}

func (cli *console) places(ctx context.Context, space uuid.UUID, references []string) (*[]uuid.UUID, error) {
	return gathered(references, func(reference string) (uuid.UUID, error) {
		return cli.scope(ctx, space, reference)
	})
}

func (cli *console) stages(ctx context.Context, space uuid.UUID, references []string) (*[]uuid.UUID, error) {
	return gathered(references, func(reference string) (uuid.UUID, error) {
		return cli.environment(ctx, space, reference)
	})
}

func (cli *console) selected(ctx context.Context, space uuid.UUID, references []string) (*[]uuid.UUID, error) {
	named := func(reference string) bool { return uuid.Validate(reference) != nil }

	if !slices.ContainsFunc(references, named) {
		return gathered(references, uuid.Parse)
	}

	// One listing answers every name, however many there are.
	items, err := all[client.Instance](func(limit *int, cursor *string) (*http.Response, error) {
		return cli.api.ListInstances(ctx, space, &client.ListInstancesParams{Limit: limit, Cursor: cursor})
	})

	if err != nil {
		return nil, err
	}

	return gathered(references, func(reference string) (uuid.UUID, error) {
		found, err := match("instance", reference, items,
			func(item client.Instance) uuid.UUID { return item.ID },
			func(item client.Instance) string { return item.Name })

		return found.ID, err
	})
}

func gathered(references []string, resolve func(string) (uuid.UUID, error)) (*[]uuid.UUID, error) {
	if len(references) == 0 {
		return nil, nil
	}

	items := make([]uuid.UUID, 0, len(references))

	for _, reference := range references {
		found, err := resolve(reference)

		if err != nil {
			return nil, err
		}

		if !slices.Contains(items, found) {
			items = append(items, found)
		}
	}

	return &items, nil
}

func relation(home, included bool) (*client.GroupRelation, error) {
	if home && included {
		return nil, usage("--home and --included cannot be combined. Leave both out to see everything.")
	}

	var kind client.GroupRelation

	switch {
	case home:
		kind = client.RelationHome
	case included:
		kind = client.RelationIncluded
	default:
		return nil, nil
	}

	return &kind, nil
}

func (cli *console) groups() *cobra.Command {
	create := cli.scopeCreation(client.ScopeCreateKindGroup)

	create.Short = "Create a group at a path whose parent exists."

	get := shown(cli, "get <group>", "Show how much a group contains, and its rule.", 1, contents,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := cli.placed(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.GetGroupContents(ctx, space, found)
		})

	remove := removal("delete <group>", "Delete a group in which nothing lives and that nothing uses.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := cli.placed(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.DeleteScope(ctx, space, found)
		})

	return group("group", "Manage groups, what lives in them, and what they include.",
		create, get, cli.memberList(), cli.instanceList(), cli.explanation(), cli.inclusion(), cli.exclusion(),
		cli.ruling(), remove)
}

// placed resolves the workspace and one scope in it.
func (cli *console) placed(ctx context.Context, reference string) (*client.Client, uuid.UUID, uuid.UUID, error) {
	api, space, err := cli.scoped(ctx)

	if err != nil {
		return nil, uuid.Nil, uuid.Nil, err
	}

	found, err := cli.scope(ctx, space, reference)

	return api, space, found, err
}

func (cli *console) memberList() *cobra.Command {
	var home, included bool
	var search string
	var cmd *cobra.Command

	cmd = listed(cli, "members <group>", "List one level of a group: what lives there, and what is included.", 1, parts,
		func(ctx context.Context, arguments []string) (pager, error) {
			kind, err := relation(home, included)

			if err != nil {
				return nil, err
			}

			api, space, found, err := cli.placed(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListGroupMembers(ctx, space, found, &client.ListGroupMembersParams{
					Limit: limit, Cursor: cursor, Relation: kind, Search: changed(cmd, "search", &search),
				})
			}, nil
		})

	cmd.Flags().BoolVar(&home, "home", false, "only what lives in the group and uses its settings")
	cmd.Flags().BoolVar(&included, "included", false, "only what is included and keeps the settings of its own home")
	cmd.Flags().StringVar(&search, "search", "", "only members whose name has this")

	return cmd
}

func (cli *console) instanceList() *cobra.Command {
	var home, included bool
	var search string
	var cmd *cobra.Command

	cmd = listed(cli, "instances <group>", "List every instance of a group once, at any depth.", 1, residents,
		func(ctx context.Context, arguments []string) (pager, error) {
			kind, err := relation(home, included)

			if err != nil {
				return nil, err
			}

			api, space, found, err := cli.placed(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListGroupInstances(ctx, space, found, &client.ListGroupInstancesParams{
					Limit: limit, Cursor: cursor, Relation: kind, Search: changed(cmd, "search", &search),
				})
			}, nil
		})

	cmd.Flags().BoolVar(&home, "home", false, "only instances whose application lives in the group")
	cmd.Flags().BoolVar(&included, "included", false, "only instances that are included")
	cmd.Flags().StringVar(&search, "search", "", "only instances whose name has this")

	return cmd
}

func (cli *console) explanation() *cobra.Command {
	return shown(cli, "explain <group> <instance>", "Explain why an instance belongs to a group.", 2, provenance,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := cli.placed(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			target, err := cli.instance(ctx, space, arguments[1], "", "")

			if err != nil {
				return nil, err
			}

			return api.ExplainGroupInstance(ctx, space, found, target)
		})
}
