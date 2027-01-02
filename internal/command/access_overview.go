package command

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var accessFindingsView = view[client.AccessFinding]{
	titles: []string{"SUBJECT", "KIND", "TARGET", "TARGET KIND", "PERMISSIONS", "REASONS"},
	row: func(item client.AccessFinding) []string {
		target := item.Target.Name

		if item.Target.Path != nil && *item.Target.Path != "" {
			target = *item.Target.Path
		}

		permissions := make([]string, len(item.Permissions))
		for index, permission := range item.Permissions {
			permissions[index] = string(permission)
		}

		reasons := make([]string, len(item.Reasons))
		for index, reason := range item.Reasons {
			role := string(reason.Role)

			if reason.RoleName != nil {
				role = *reason.RoleName
			}

			reasons[index] = fmt.Sprintf(
				"%s %s %s/%s", role, reason.Origin, reason.State, reason.Effect,
			)
		}

		return []string{
			item.Subject.Name, string(item.Subject.Kind), target, string(item.Target.Kind),
			strings.Join(permissions, " "), strings.Join(reasons, "; "),
		}
	},
	name: func(item client.AccessFinding) string {
		return item.Subject.ID.String() + " " + string(item.Target.Kind) + " " + item.Target.ID.String()
	},
}

var accessSummaryView = view[client.AccessSummary]{
	titles: []string{"PEOPLE WITHOUT ACCESS", "UNUSED ROLES", "FUTURE MEMBER GRANTS", "WAITING REQUESTS", "INCOMPLETE"},
	row: func(item client.AccessSummary) []string {
		names := make([]string, len(item.UnusedRoles))
		for index, role := range item.UnusedRoles {
			names[index] = role.Name
		}

		return []string{
			fmt.Sprint(item.PeopleWithoutAccess), strings.Join(names, ", "),
			fmt.Sprint(item.FutureMemberGrants), fmt.Sprint(item.WaitingRequests), answer(item.Incomplete),
		}
	},
	name: func(item client.AccessSummary) string { return fmt.Sprint(item.PeopleWithoutAccess) },
}

var accessBulkPreviewView = view[client.AccessBulkPreview]{
	titles: []string{"DIGEST", "CHANGES", "APPROVAL REQUIRED", "PEOPLE"},
	row: func(item client.AccessBulkPreview) []string {
		return []string{
			item.Digest,
			fmt.Sprintf("add %d, update %d, remove %d", item.Changes.Add, item.Changes.Update, item.Changes.Remove),
			answer(item.ApprovalsRequired),
			describeBulkPeople(item.People),
		}
	},
	name: func(item client.AccessBulkPreview) string { return item.Digest },
}

var accessBulkResultView = view[client.AccessBulkResult]{
	titles: []string{"DIGEST", "CHANGES", "CREATED", "UPDATED", "REMOVED", "PEOPLE"},
	row: func(item client.AccessBulkResult) []string {
		return []string{
			item.Digest,
			fmt.Sprintf("add %d, update %d, remove %d", item.Changes.Add, item.Changes.Update, item.Changes.Remove),
			fmt.Sprint(len(item.CreatedGrantIds)), fmt.Sprint(len(item.UpdatedGrantIds)),
			fmt.Sprint(len(item.RemovedGrantIds)), describeBulkPeople(item.People),
		}
	},
	name: func(item client.AccessBulkResult) string { return item.Digest },
}

func describeBulkPeople(people []client.AccessBulkPerson) string {
	parts := make([]string, 0, len(people))

	for _, person := range people {
		changes := []string{}

		for _, gain := range person.Gains {
			changes = append(changes, "+"+gain.Target.Name+": "+permissionsText(gain.Permissions))
		}

		for _, lose := range person.Loses {
			changes = append(changes, "-"+lose.Target.Name+": "+permissionsText(lose.Permissions))
		}

		parts = append(parts, person.Subject.Name+" ("+strings.Join(changes, "; ")+")")
	}

	return strings.Join(parts, " | ")
}

func permissionsText(permissions []client.Permission) string {
	values := make([]string, len(permissions))
	for index, permission := range permissions {
		values[index] = string(permission)
	}

	return strings.Join(values, " ")
}

type accessOptions struct {
	subject    string
	token      string
	role       string
	permission string
	scope      string
	group      string
	instance   string
	origin     string
	env        string
}

func (options *accessOptions) bind(cmd *cobra.Command, allowSubject bool) {
	if allowSubject {
		cmd.Flags().StringVar(&options.subject, "subject", "", "person email or user ID")
		cmd.Flags().StringVar(&options.token, "api-token", "", "API token name or ID")
	}

	cmd.Flags().StringVar(&options.role, "role", "", "built-in role or custom role name or ID")
	cmd.Flags().StringVar(&options.permission, "permission", "", "effective permission the finding must include")
	cmd.Flags().StringVar(&options.scope, "scope", "", "only this application, group, or workspace and everything beneath it")
	cmd.Flags().StringVar(&options.group, "group", "", "only access in applications, groups, and instances that this group contains")
	cmd.Flags().StringVar(&options.instance, "instance", "", "only findings about this instance")
	cmd.Flags().StringVar(&options.origin, "origin", "", "direct or mapped")
	cmd.Flags().StringVar(&options.env, "env", "", "only access that applies in this environment")
}

func (cli *console) resolveAccessOptions(
	ctx context.Context,
	space uuid.UUID,
	options accessOptions,
) (
	*client.GetAccessOverviewParams,
	error,
) {
	params := &client.GetAccessOverviewParams{}

	if options.role != "" {
		params.Role = &options.role
	}

	if options.permission != "" {
		permission := client.Permission(options.permission)
		params.Permission = &permission
	}

	if options.origin != "" {
		origin := client.AccessOrigin(options.origin)

		if !origin.Valid() {
			return nil, usage("--origin must be direct or mapped.")
		}

		params.Origin = &origin
	}

	if options.subject != "" && options.token != "" {
		return nil, usage("Choose either --subject or --api-token.")
	}

	if options.subject != "" {
		found, err := cli.member(ctx, space, options.subject)

		if err != nil {
			return nil, err
		}

		params.SubjectID = &found
	}

	if options.token != "" {
		found, err := cli.token(ctx, space, options.token)

		if err != nil {
			return nil, err
		}

		params.SubjectID = &found
	}

	if options.scope != "" {
		found, err := cli.scope(ctx, space, options.scope)

		if err != nil {
			return nil, err
		}

		params.ScopeID = &found
	}

	if options.group != "" {
		found, err := cli.scope(ctx, space, options.group)

		if err != nil {
			return nil, err
		}

		params.GroupID = &found
	}

	if options.instance != "" {
		found, err := cli.instance(ctx, space, options.instance, "", "")

		if err != nil {
			return nil, err
		}

		params.InstanceID = &found
	}

	if options.env != "" {
		found, err := cli.environment(ctx, space, options.env)

		if err != nil {
			return nil, err
		}

		params.EnvironmentID = &found
	}

	return params, nil
}

func (cli *console) resolveSelfOptions(
	ctx context.Context,
	space uuid.UUID,
	options accessOptions,
) (*client.GetSelfAccessParams, error) {
	params := &client.GetSelfAccessParams{}

	if options.role != "" {
		params.Role = &options.role
	}

	if options.permission != "" {
		permission := client.Permission(options.permission)
		params.Permission = &permission
	}

	if options.origin != "" {
		origin := client.AccessOrigin(options.origin)

		if !origin.Valid() {
			return nil, usage("--origin must be direct or mapped.")
		}

		params.Origin = &origin
	}

	if options.scope != "" {
		found, err := cli.scope(ctx, space, options.scope)

		if err != nil {
			return nil, err
		}

		params.ScopeID = &found
	}

	if options.group != "" {
		found, err := cli.scope(ctx, space, options.group)

		if err != nil {
			return nil, err
		}

		params.GroupID = &found
	}

	if options.instance != "" {
		found, err := cli.instance(ctx, space, options.instance, "", "")

		if err != nil {
			return nil, err
		}

		params.InstanceID = &found
	}

	if options.env != "" {
		found, err := cli.environment(ctx, space, options.env)

		if err != nil {
			return nil, err
		}

		params.EnvironmentID = &found
	}

	return params, nil
}

func (cli *console) access() *cobra.Command {
	var options accessOptions

	overview := listed(cli, "overview", "Show who can reach what, with effective permissions and reasons.", 0,
		accessFindingsView, func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			params, err := cli.resolveAccessOptions(ctx, space, options)

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				pageParams := *params
				pageParams.Limit = limit
				pageParams.Cursor = cursor

				return api.GetAccessOverview(ctx, space, &pageParams)
			}, nil
		})

	options.bind(overview, true)

	var selfOptions accessOptions

	self := listed(cli, "self", "Show your own access and its reasons.", 0,
		accessFindingsView, func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			selfParams, err := cli.resolveSelfOptions(ctx, space, selfOptions)

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				pageParams := *selfParams
				pageParams.Limit = limit
				pageParams.Cursor = cursor

				return api.GetSelfAccess(ctx, space, &pageParams)
			}, nil
		})

	selfOptions.bind(self, false)

	summary := shown(cli, "summary", "Summarise missing, unused, growing, and waiting access.", 0, accessSummaryView,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.GetAccessSummary(ctx, space)
		})

	var exportFormat string

	export := leaf("export", "Export access findings as CSV or JSON.", 0, func(ctx context.Context, _ []string) error {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return err
		}

		params, err := cli.resolveAccessOptions(ctx, space, options)

		if err != nil {
			return err
		}

		format := client.ExportAccessParamsFormat(exportFormat)

		if !format.Valid() {
			return usage("--format must be csv or json.")
		}

		content, err := receive(api.ExportAccess(ctx, space, &client.ExportAccessParams{
			Format: &format, SubjectID: params.SubjectID, Role: params.Role, Permission: params.Permission,
			ScopeID: params.ScopeID, GroupID: params.GroupID, InstanceID: params.InstanceID,
			EnvironmentID: params.EnvironmentID, Origin: params.Origin,
		}))

		if err != nil {
			return err
		}

		fmt.Fprintln(cli.streams.Output, strings.TrimRight(string(content), "\n"))

		return nil
	})

	export.Flags().StringVar(&exportFormat, "format", "json", "csv or json")
	options.bind(export, true)

	previewBulk := shown(cli, "preview <file>", "Preview adding, changing, and removing many access entries at once.", 1,
		accessBulkPreviewView, func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			content, err := cli.source(arguments[0])

			if err != nil {
				return nil, err
			}

			encoded, err := document(content)

			if err != nil {
				return nil, err
			}

			var body client.AccessBulkRequest

			if err := json.Unmarshal(encoded, &body); err != nil {
				return nil, usage("The input does not match the bulk access request.")
			}

			return api.PreviewAccessBulk(ctx, space, body)
		})

	var key string

	applyBulk := shown(cli, "apply <file>", "Apply a previewed bulk access change atomically.", 1,
		accessBulkResultView, func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			content, err := cli.source(arguments[0])

			if err != nil {
				return nil, err
			}

			encoded, err := document(content)

			if err != nil {
				return nil, err
			}

			var body client.AccessBulkApply

			if err := json.Unmarshal(encoded, &body); err != nil {
				return nil, usage("The input does not match the bulk access apply request.")
			}

			var params *client.ApplyAccessBulkParams

			if key != "" {
				params = &client.ApplyAccessBulkParams{IdempotencyKey: &key}
			}

			return api.ApplyAccessBulk(ctx, space, params, body)
		})

	applyBulk.Flags().StringVar(&key, "idempotency-key", "", "repeat safely across invocations")

	bulk := group("bulk", "Change many access entries at once.", previewBulk, applyBulk)

	return group("access", "Inspect access and change it in bulk.", overview, self, summary, export, bulk)
}
