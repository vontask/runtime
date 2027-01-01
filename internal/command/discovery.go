package command

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var discoveries = view[client.DiscoveredFile]{
	titles: []string{
		"ID", "INSTANCE", "PATH", "SIZE", "STATE", "ADOPTION", "WITHHELD", "CONTENT", "SAME ON", "MODIFIED", "LAST FOUND",
		"DRAFT ID",
	},
	row: func(item client.DiscoveredFile) []string {
		adoption := ""

		if item.Adoption != nil {
			adoption = string(item.Adoption.State)

			if item.Adoption.Code != nil {
				adoption += ": " + *item.Adoption.Code
			}
		}

		return []string{
			item.ID.String(), item.InstanceName, item.Path, number(item.Size), string(item.State), adoption,
			optional(item.Withheld),
			answer(item.Content), number(item.Instances), moment(item.ModifiedAt), moment(item.LatestAt),
			optional(item.DraftID),
		}
	},
	name: func(item client.DiscoveredFile) string { return item.ID.String() },
}

var inventories = view[client.DiscoveryInventory]{
	titles: []string{
		"INSTANCE", "INSTANCE ID", "SEARCHED", "COMPLETE", "LIMIT", "FILES", "LARGEST FOLDERS", "REQUESTED",
	},
	row: func(item client.DiscoveryInventory) []string {
		var largest []string

		for _, folder := range item.Folders[:min(len(item.Folders), 3)] {
			name := folder.Path

			if name == "" {
				name = "."
			}

			largest = append(largest, fmt.Sprintf("%s (%d files, %d bytes)", name, folder.Files, folder.Bytes))
		}

		return []string{
			item.InstanceName, item.InstanceID.String(), elapsed(item.At), answer(item.Complete), optional(item.Limit),
			number(item.Files), strings.Join(largest, ", "), elapsed(item.RequestedAt),
		}
	},
	name: func(item client.DiscoveryInventory) string { return item.InstanceID.String() },
}

// sieve collects the flags that choose what discovery lists.
type sieve struct {
	scope    string
	group    string
	env      string
	instance string
}

func bindSieve(cmd *cobra.Command, input *sieve) {
	flags := cmd.Flags()

	flags.StringVar(&input.scope, "scope", "", "only instances of this application, or beneath this group")
	flags.StringVar(&input.group, "group", "", "only instances that this group contains or includes")
	flags.StringVar(&input.env, "env", "", "only instances in this environment")
	flags.StringVar(&input.instance, "instance", "", "only this instance")
}

// sifted resolves the flags. Its parameters are those of an inventory listing.
func (cli *console) sifted(
	ctx context.Context,
	space uuid.UUID,
	input sieve,
) (client.ListInventoriesParams, error) {
	var params client.ListInventoriesParams

	scope, stage, err := cli.filters(ctx, space, input.scope, input.env)

	if err != nil {
		return params, err
	}

	params.ScopeID, params.EnvironmentID = scope, stage

	if input.group != "" {
		found, err := cli.scope(ctx, space, input.group)

		if err != nil {
			return params, err
		}

		params.GroupID = &found
	}

	if input.instance != "" {
		found, err := cli.instance(ctx, space, input.instance, "", "")

		if err != nil {
			return params, err
		}

		params.InstanceID = &found
	}

	return params, nil
}

func (cli *console) discovery() *cobra.Command {
	return group("discovery", "Find files on machines that no release owns, and import them.",
		cli.discoveredList(), cli.discoveredShow(), cli.inventoryList(), cli.searchRequest(), cli.fileImport(),
		cli.fileDismissal())
}

func (cli *console) discoveredList() *cobra.Command {
	var input sieve
	var path string
	var states, adoptions []string

	cmd := listed(cli, "files", "List discovered files, newest first.", 0, discoveries,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			chosen, err := cli.sifted(ctx, space, input)

			if err != nil {
				return nil, err
			}

			params := &client.ListDiscoveredFilesParams{
				ScopeID: chosen.ScopeID, GroupID: chosen.GroupID, EnvironmentID: chosen.EnvironmentID,
				InstanceID: chosen.InstanceID,
			}

			if path != "" {
				params.Path = &path
			}

			if len(states) > 0 {
				kept := make([]client.DiscoveredState, len(states))

				for index, state := range states {
					kept[index] = client.DiscoveredState(state)
				}

				params.State = &kept
			}

			if len(adoptions) > 0 {
				kept := make([]client.DiscoveredAdoptionState, len(adoptions))

				for index, adoption := range adoptions {
					kept[index] = client.DiscoveredAdoptionState(adoption)
				}

				params.Adoption = &kept
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params.Limit, params.Cursor = limit, cursor

				return api.ListDiscoveredFiles(ctx, space, params)
			}, nil
		})

	bindSieve(cmd, &input)

	cmd.Flags().StringVar(&path, "path", "", "only paths that contain this text")
	cmd.Flags().StringSliceVar(&states, "state", nil, "candidate, imported, dismissed, managed, or gone, repeatable")
	cmd.Flags().StringSliceVar(
		&adoptions, "adoption", nil,
		"only files that policy asks to adopt: waiting, held, proposed, published, or rejected, repeatable",
	)

	return cmd
}

func (cli *console) discoveredShow() *cobra.Command {
	return leaf("show <file-id>", "Print the collected text of a discovered file. The access is audited.", 1,
		func(ctx context.Context, arguments []string) error {
			api, space, found, err := cli.located(ctx, arguments[0])

			if err != nil {
				return err
			}

			item, err := fetch[client.DiscoveredContent](api.GetDiscoveredContent(ctx, space, found))

			if err != nil {
				return err
			}

			if done, err := cli.structured(item.raw); done {
				return err
			}

			if count := len(item.value.Findings); count > 0 {
				cli.note("%d credentials stayed on the machine. References stand in their place.", count)
			}

			_, err = cli.streams.Output.Write([]byte(item.value.Content))

			return err
		})
}

func (cli *console) inventoryList() *cobra.Command {
	var input sieve

	cmd := listed(cli, "inventories", "List the latest search of each instance.", 0, inventories,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			params, err := cli.sifted(ctx, space, input)

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params.Limit, params.Cursor = limit, cursor

				return api.ListInventories(ctx, space, &params)
			}, nil
		})

	bindSieve(cmd, &input)

	return cmd
}

func (cli *console) searchRequest() *cobra.Command {
	cmd := leaf("search <instance>...", "Ask for a new search of these instances.", 1,
		func(ctx context.Context, arguments []string) error {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			chosen, err := cli.selected(ctx, space, arguments)

			if err != nil {
				return err
			}

			body := client.SearchRequest{InstanceIds: *chosen}
			result, err := fetch[client.SearchResult](api.RequestSearch(ctx, space, body))

			if err != nil {
				return err
			}

			rows := make([][]string, len(result.value.Items))
			refused := 0

			for index, item := range result.value.Items {
				rows[index] = judged(item.InstanceID, item.Accepted, item.Code, item.Message)

				if !item.Accepted {
					refused++
				}
			}

			return cli.decided(result.raw, "INSTANCE ID", rows, refused)
		})

	cmd.Args = acceptMore(1)

	return cmd
}

func judged(id uuid.UUID, accepted bool, code, message *string) []string {
	return []string{id.String(), answer(accepted), optional(code), optional(message)}
}

// decided prints one row for each item, and fails if any was refused.
func (cli *console) decided(raw json.RawMessage, noun string, rows [][]string, refused int, further ...string) error {
	done, err := cli.structured(raw)

	switch {
	case err != nil:
		return err
	case done:
	case cli.flags.format == formatName:
		for _, row := range rows {
			fmt.Fprintln(cli.streams.Output, row[0])
		}
	default:
		titles := append([]string{noun, "ACCEPTED", "CODE", "MESSAGE"}, further...)

		if err := cli.table(cli.streams.Output, titles, rows); err != nil {
			return err
		}
	}

	if refused == 0 {
		return nil
	}

	message := fmt.Sprintf("%d of %d were refused.", refused, len(rows))

	return &failure{Code: "partly_refused", Message: message, exit: exitFailed}
}

// identifiers reads the IDs that a command takes as its arguments.
func identifiers(references []string) ([]uuid.UUID, error) {
	found, err := gathered(references, identifier)

	if err != nil {
		return nil, err
	}

	return *found, nil
}

func outcomeRows(items []client.FileOutcome) ([][]string, int) {
	rows := make([][]string, len(items))
	refused := 0

	for index, item := range items {
		rows[index] = append(
			judged(item.FileID, item.Accepted, item.Code, item.Message), optional(item.OtherApplications),
		)

		if !item.Accepted {
			refused++
		}
	}

	return rows, refused
}

func (cli *console) fileImport() *cobra.Command {
	var draft, title, scope, env string
	var template bool

	const reach = "OTHER APPLICATIONS"

	cmd := leaf("import <file-id>...", "Put discovered files into a draft.", 1,
		func(ctx context.Context, arguments []string) error {
			files, err := identifiers(arguments)

			if err != nil {
				return err
			}

			body := client.FileImport{FileIds: files, Template: template}

			if draft != "" {
				found, err := identifier(draft)

				if err != nil {
					return err
				}

				body.DraftID = &found
			}

			if title != "" {
				body.Title = &title
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			if body.ScopeID, body.EnvironmentID, err = cli.filters(ctx, space, scope, env); err != nil {
				return err
			}

			result, err := fetch[client.FileImportResult](api.ImportFiles(ctx, space, body))

			var fault *failure

			if errors.As(err, &fault) && fault.Code == "nothing_imported" && cli.flags.format == formatTable {
				return errors.Join(cli.explained(fault), err)
			}

			if err != nil {
				return err
			}

			if result.value.DraftID != nil {
				cli.note("Draft: %s", *result.value.DraftID)
			}

			rows, refused := outcomeRows(result.value.Items)

			return cli.decided(result.raw, "FILE ID", rows, refused, reach)
		})

	flags := cmd.Flags()

	flags.StringVar(&draft, "draft", "", "ID of an open draft of yours (default a new one)")
	flags.StringVar(&title, "title", "", "title of the new draft")
	flags.StringVar(&scope, "scope", "", "put the files at this group, or / for the workspace (default their application)")
	flags.StringVar(&env, "env", "", "only for this environment (default every one)")
	flags.BoolVar(&template, "template", false, "keep ${name} as a reference instead of escaping it")

	cmd.Args = acceptMore(1)

	return cmd
}

// explained prints why each file was refused when none could be imported.
func (cli *console) explained(fault *failure) error {
	content, err := encode(fault.Details["items"])

	if err != nil {
		return err
	}

	var items []client.FileOutcome

	if err := json.Unmarshal(content, &items); err != nil {
		return err
	}

	rows := make([][]string, len(items))

	for index, item := range items {
		rows[index] = judged(item.FileID, item.Accepted, item.Code, item.Message)
	}

	return cli.table(cli.streams.Errors, []string{"FILE ID", "ACCEPTED", "CODE", "MESSAGE"}, rows)
}

func (cli *console) fileDismissal() *cobra.Command {
	var reason string
	var restore bool

	cmd := leaf("dismiss <file-id>...", "Hide discovered files, or bring them back with --restore.", 1,
		func(ctx context.Context, arguments []string) error {
			files, err := identifiers(arguments)

			if err != nil {
				return err
			}

			if reason == "" {
				return usage("--reason is required")
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			body := client.FileDismissal{FileIds: files, Dismissed: !restore, Reason: reason}
			result, err := fetch[client.FileDismissalResult](api.DismissFiles(ctx, space, body))

			if err != nil {
				return err
			}

			rows := make([][]string, len(result.value.Items))
			refused := 0

			for index, item := range result.value.Items {
				rows[index] = judged(item.FileID, item.Accepted, item.Code, item.Message)

				if !item.Accepted {
					refused++
				}
			}

			return cli.decided(result.raw, "FILE ID", rows, refused)
		})

	cmd.Flags().StringVar(&reason, "reason", "", "why, for the audit log")
	cmd.Flags().BoolVar(&restore, "restore", false, "return the files to the candidates")

	cmd.Args = acceptMore(1)

	return cmd
}
