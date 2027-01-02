package command

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var quotaResources = []string{
	"instances", "backups", "backup_bytes", "applications", "environments", "groups", "templates",
	"assets", "asset_bytes", "datastores", "workflows",
}

const quotaApproval = "Where an administration policy asks for approval, this fails with approval_required. " +
	"Open a change request with runtime proposal request -f - --reason <reason>, and publish the change request once it is " +
	"approved. The request looks like this:"

var quotas = view[client.Quota]{
	titles: []string{"ID", "SCOPE", "PRINCIPAL", "RESOURCE", "LIMIT", "UNIT", "AUTHOR", "UPDATED"},
	row: func(item client.Quota) []string {
		principal := ""

		if item.PrincipalKind != nil && item.PrincipalID != nil {
			name := item.PrincipalID.String()

			if item.PrincipalName != nil && *item.PrincipalName != "" {
				name = *item.PrincipalName
			}

			principal = string(*item.PrincipalKind) + " " + name
		}

		return []string{
			item.ID.String(), item.ScopePath, principal, string(item.Resource), strconv.FormatInt(item.Limit, 10),
			string(item.Unit), item.Author.Name, moment(item.UpdatedAt),
		}
	},
	name: func(item client.Quota) string { return item.ID.String() },
}

func (cli *console) quotas() *cobra.Command {
	var listScope, listKind, listID, listResource string

	list := listed(cli, "list", "List delegated quotas, newest first.", 0, quotas,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			params := client.ListQuotasParams{}

			if listScope != "" {
				found, err := cli.scope(ctx, space, listScope)

				if err != nil {
					return nil, err
				}

				params.ScopeID = &found
			}

			if listKind != "" || listID != "" {
				if listKind == "" || listID == "" {
					return nil, usage("Give both --principal-kind and --principal-id, or neither.")
				}

				kind := client.QuotaPrincipalKind(listKind)

				if kind != client.QuotaPrincipalKindUser && kind != client.QuotaPrincipalKindToken {
					return nil, usage("--principal-kind must be user or token.")
				}

				found, err := identifier(listID)

				if err != nil {
					return nil, err
				}

				params.PrincipalKind = &kind
				params.PrincipalID = &found
			}

			if listResource != "" {
				if !slices.Contains(quotaResources, listResource) {
					return nil, usage("--resource must be one of " + joinQuotaResources() + ".")
				}

				resource := client.QuotaResource(listResource)
				params.Resource = &resource
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				page := params
				page.Limit, page.Cursor = limit, cursor

				return api.ListQuotas(ctx, space, &page)
			}, nil
		})

	list.Flags().StringVar(&listScope, "scope", "", "only quotas at this application, group, or workspace")
	list.Flags().StringVar(&listKind, "principal-kind", "", "only quotas for this principal kind: user or token")
	list.Flags().StringVar(&listID, "principal-id", "", "only quotas for this user or token ID")
	list.Flags().StringVar(&listResource, "resource", "", "only quotas for this resource")

	var setScope, setKind, setID, setResource string
	var setLimit int64

	set := leaf("set", "Create a quota at a scope for everyone or one principal.", 0,
		func(ctx context.Context, _ []string) error {
			if setScope == "" || setResource == "" {
				return usage("--scope and --resource are required.")
			}

			if !slices.Contains(quotaResources, setResource) {
				return usage("--resource must be one of " + joinQuotaResources() + ".")
			}

			if setLimit < 0 {
				return usage("--limit must not be negative.")
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			scope, err := cli.scope(ctx, space, setScope)

			if err != nil {
				return err
			}

			body := client.QuotaCreate{
				ScopeID: scope, Resource: client.QuotaResource(setResource), Limit: setLimit,
			}

			if (setKind == "") != (setID == "") {
				return usage("Give both --principal-kind and --principal-id, or neither.")
			}

			if setKind != "" {
				kind := client.QuotaPrincipalKind(setKind)

				if kind != client.QuotaPrincipalKindUser && kind != client.QuotaPrincipalKindToken {
					return usage("--principal-kind must be user or token.")
				}

				found, err := identifier(setID)

				if err != nil {
					return err
				}

				body.PrincipalKind = &kind
				body.PrincipalID = &found
			}

			item, err := fetch[client.Quota](api.CreateQuota(ctx, space, body))

			if err != nil {
				return err
			}

			return show(cli, quotas, item)
		})

	set.Flags().StringVar(&setScope, "scope", "", "application or group to hold the quota, or \".\" for the whole workspace")
	set.Flags().StringVar(&setResource, "resource", "", "resource to limit: "+joinQuotaResources())
	set.Flags().Int64Var(&setLimit, "limit", 0, "limit, in the resource's unit")
	set.Flags().StringVar(&setKind, "principal-kind", "", "limit only this principal kind: user or token")
	set.Flags().StringVar(&setID, "principal-id", "", "limit only this user or token ID")

	var updateLimit int64

	update := leaf("update <quota-id>", "Change a quota's limit.", 1, func(ctx context.Context, arguments []string) error {
		found, err := identifier(arguments[0])

		if err != nil {
			return err
		}

		if updateLimit < 0 {
			return usage("--limit must not be negative.")
		}

		api, space, err := cli.scoped(ctx)

		if err != nil {
			return err
		}

		item, err := fetch[client.Quota](api.UpdateQuota(ctx, space, found, client.QuotaUpdate{Limit: updateLimit}))

		if err != nil {
			return err
		}

		return show(cli, quotas, item)
	})

	update.Flags().Int64Var(&updateLimit, "limit", 0, "new limit, in the resource's unit")

	remove := removal("delete <quota-id>", "Remove a quota.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			found, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.DeleteQuota(ctx, space, found)
		})

	var previewScope, previewKind, previewID string

	preview := leaf("preview", "Show effective limits, current use, and each limit's source.", 0,
		func(ctx context.Context, _ []string) error {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			params := client.PreviewQuotasParams{}

			if previewScope != "" {
				found, err := cli.scope(ctx, space, previewScope)

				if err != nil {
					return err
				}

				params.ScopeID = &found
			}

			if (previewKind == "") != (previewID == "") {
				return usage("Give both --principal-kind and --principal-id, or neither.")
			}

			if previewKind != "" {
				kind := client.QuotaPrincipalKind(previewKind)

				if kind != client.QuotaPrincipalKindUser && kind != client.QuotaPrincipalKindToken {
					return usage("--principal-kind must be user or token.")
				}

				found, err := identifier(previewID)

				if err != nil {
					return err
				}

				params.PrincipalKind = &kind
				params.PrincipalID = &found
			}

			item, err := fetch[client.QuotaPreview](api.PreviewQuotas(ctx, space, &params))

			if err != nil {
				return err
			}

			if done, err := cli.structured(item.raw); done {
				return err
			}

			if cli.flags.format == formatName {
				_, err := fmt.Fprintln(cli.streams.Output, printable(item.value.ScopePath))

				return err
			}

			titles := []string{"RESOURCE", "UNIT", "SCOPE", "PRINCIPAL", "LIMIT", "USED", "REMAINING"}
			var rows [][]string

			for _, usage := range item.value.Resources {
				for _, limit := range usage.Limits {
					principal := ""

					if limit.PrincipalKind != nil && limit.PrincipalID != nil {
						name := limit.PrincipalID.String()

						if limit.PrincipalName != nil && *limit.PrincipalName != "" {
							name = *limit.PrincipalName
						}

						principal = string(*limit.PrincipalKind) + " " + name
					}

					rows = append(rows, []string{
						string(usage.Resource), string(usage.Unit), limit.ScopePath, principal,
						strconv.FormatInt(limit.Limit, 10), strconv.FormatInt(limit.Used, 10),
						strconv.FormatInt(limit.Remaining, 10),
					})
				}
			}

			if len(rows) == 0 {
				cli.note("No quotas apply at this application, group, or workspace.")
			}

			return cli.table(cli.streams.Output, titles, rows)
		})

	preview.Flags().StringVar(&previewScope, "scope", "", "application, group, or workspace to preview (default the whole workspace)")
	preview.Flags().StringVar(&previewKind, "principal-kind", "", "preview this principal kind: user or token")
	preview.Flags().StringVar(&previewID, "principal-id", "", "preview this user or token ID")

	// Quotas have no approval flags of their own. Like other administrative changes, they are proposed as requests.
	set.Long = set.Short + "\n\n" + quotaApproval + "\n\n" +
		"  {action: quota.create, quota: {scopeId: <scope-id>, resource: groups, limit: 5}}"
	update.Long = update.Short + "\n\n" + quotaApproval + "\n\n" +
		"  {action: quota.update, resourceId: <quota-id>, quotaUpdate: {limit: 5}}"
	remove.Long = remove.Short + "\n\n" + quotaApproval + "\n\n  {action: quota.delete, resourceId: <quota-id>}"

	return group("quota", "Inspect and manage delegated quotas.", list, set, update, remove, preview)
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
