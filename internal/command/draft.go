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

var drafts = view[client.Draft]{
	titles: []string{"ID", "TITLE", "STATE", "BASE", "CHANGES", "AUTHOR"},
	row: func(item client.Draft) []string {
		return []string{
			item.ID.String(), item.Title, string(item.State), number(item.BaseRevision), number(item.ChangeCount),
			item.Author.Name,
		}
	},
	name: func(item client.Draft) string { return item.ID.String() },
}

var changes = view[client.Change]{
	titles: []string{"ID", "KIND", "PATH", "SCOPE ID", "ENVIRONMENT ID", "DELETE", "BECOMES"},
	row: func(item client.Change) []string {
		return []string{
			item.ID.String(), string(item.Kind), item.Path, item.ScopeID.String(), optional(item.EnvironmentID),
			fmt.Sprint(item.Delete), optional(item.Conversion),
		}
	},
	name: func(item client.Change) string { return item.ID.String() },
}

var revisions = view[client.Revision]{
	titles: []string{"NUMBER", "MESSAGE", "AUTHOR", "CHANGES", "CREATED"},
	row: func(item client.Revision) []string {
		return []string{
			number(item.Number), item.Message, item.Author.Name, number(item.ChangeCount), moment(item.CreatedAt),
		}
	},
	name: func(item client.Revision) string { return number(item.Number) },
}

var reverts = view[client.RevertResult]{
	titles: []string{"DRAFT ID", "TITLE", "CHANGES", "LEFT OUT", "MORE NOT VISIBLE"},
	row: func(item client.RevertResult) []string {
		return []string{
			item.Draft.ID.String(), item.Draft.Title, number(item.Draft.ChangeCount), number(len(item.Skipped)),
			answer(item.Incomplete),
		}
	},
	name: func(item client.RevertResult) string { return item.Draft.ID.String() },
}

// edit holds the flags that describe one drafted change.
type edit struct {
	env       string
	mandatory bool
	include   []string
	exclude   []string

	file       string
	executable bool
	template   bool

	value   string
	secret  string
	version int
	literal bool

	asset  string
	number int

	ruling ruling
}

func (input *edit) bind(cmd *cobra.Command, kinds ...client.EntryKind) {
	flags := cmd.Flags()

	flags.StringVar(&input.env, "env", "", "apply to one environment only")
	flags.BoolVar(&input.mandatory, "mandatory", false, "forbid more specific applications and groups from overriding")
	flags.StringSliceVar(&input.include, "include", nil, "apply only beneath these applications and groups")
	flags.StringSliceVar(&input.exclude, "exclude", nil, "skip these applications and groups")

	for _, kind := range kinds {
		switch kind {
		case client.EntryKindFile:
			flags.BoolVar(&input.executable, "executable", false, "mark the file executable")
			flags.BoolVar(&input.template, "template", false, "substitute ${name} variables")
		case client.EntryKindPatch:
			flags.BoolVar(&input.template, "template", false,
				"substitute ${name} variables in the values (default as the override it replaces)")
		case client.EntryKindVariable:
			flags.StringVar(&input.value, "value", "", "public literal value, never a secret")
			flags.StringVar(&input.secret, "secret", "", "secret name or ID to reference")
			flags.IntVar(&input.version, "secret-version", 0, "secret version (default latest at release)")
		case client.EntryKindAsset:
			flags.StringVar(&input.asset, "asset", "", "asset name or ID to reference")
			flags.IntVar(&input.number, "asset-version", 0, "asset version (default the newest now)")
		}
	}
}

// change builds the request for one entry from the flags and input of a command.
func (cli *console) change(
	ctx context.Context, space uuid.UUID, scope string, kind client.EntryKind, path string, input *edit,
) (client.ChangePut, error) {
	body := client.ChangePut{Kind: kind, Path: path, Mandatory: &input.mandatory}

	decisions, err := input.ruling.decisions()

	if err != nil {
		return body, err
	}

	body.Credentials = decisions

	found, err := cli.scope(ctx, space, scope)

	if err != nil {
		return body, err
	}

	body.ScopeID = found

	if input.env != "" {
		stage, err := cli.environment(ctx, space, input.env)

		if err != nil {
			return body, err
		}

		body.EnvironmentID = &stage
	}

	if len(input.include) > 0 && len(input.exclude) > 0 {
		return body, usage("--include and --exclude cannot be combined")
	}

	for _, selection := range []struct {
		references []string
		field      **[]uuid.UUID
	}{{input.include, &body.Include}, {input.exclude, &body.Exclude}} {
		if len(selection.references) == 0 {
			continue
		}

		selected := make([]uuid.UUID, len(selection.references))

		for index, reference := range selection.references {
			if selected[index], err = cli.scope(ctx, space, reference); err != nil {
				return body, err
			}
		}

		*selection.field = &selected
	}

	return body, cli.fill(ctx, space, &body, input)
}

func (cli *console) fill(ctx context.Context, space uuid.UUID, body *client.ChangePut, input *edit) error {
	switch body.Kind {
	case client.EntryKindFile:
		content, err := cli.source(input.file)

		if err != nil {
			return err
		}

		body.File = fileInput(content, input.executable, input.template)
	case client.EntryKindPatch, client.EntryKindWorkload:
		content, err := cli.source(input.file)

		if err != nil {
			return err
		}

		encoded, err := document(content)

		if err != nil {
			return err
		}

		if body.Kind == client.EntryKindPatch {
			body.Patch = &encoded

			if input.template {
				body.Template = &input.template
			}
		} else {
			body.Workload = &encoded
		}
	case client.EntryKindVariable:
		return cli.define(ctx, space, body, input)
	case client.EntryKindAsset:
		return cli.refer(ctx, space, body, input)
	case client.EntryKindExclusion:
	default:
		return usage("--kind must be file, asset, patch, exclusion, variable, or workload")
	}

	return nil
}

func (cli *console) refer(ctx context.Context, space uuid.UUID, body *client.ChangePut, input *edit) error {
	if input.asset == "" {
		return usage("Name the asset with --asset.")
	}

	found, err := cli.stock(ctx, space, input.asset, nil)

	if err != nil {
		return err
	}

	body.Asset = &client.AssetReference{ID: found, Executable: &input.executable}

	if input.number > 0 {
		body.Asset.Version = &input.number
	}

	return nil
}

func (cli *console) define(ctx context.Context, space uuid.UUID, body *client.ChangePut, input *edit) error {
	given := 0

	for _, present := range []bool{input.literal, input.secret != "", input.file != ""} {
		if present {
			given++
		}
	}

	if given != 1 {
		return usage("A variable takes exactly one of --value, --secret, or -f.")
	}

	if input.secret != "" {
		found, err := cli.vault(ctx, space, input.secret, nil)

		if err != nil {
			return err
		}

		reference := &client.SecretReference{ID: found}

		if input.version > 0 {
			reference.Version = &input.version
		}

		body.Variable = &client.VariableSource{Secret: reference}

		return nil
	}

	value := input.value

	if input.file != "" {
		content, err := cli.source(input.file)

		if err != nil {
			return err
		}

		value = strings.TrimSuffix(strings.TrimSuffix(string(content), "\n"), "\r")
	}

	body.Variable = &client.VariableSource{Literal: &value}

	return nil
}

func (cli *console) draft(ctx context.Context, space uuid.UUID, reference string) (uuid.UUID, error) {
	return lookup("open draft", reference, func(limit *int, cursor *string) (*http.Response, error) {
		state := client.Open

		return cli.api.ListDrafts(ctx, space, &client.ListDraftsParams{Limit: limit, Cursor: cursor, State: &state})
	},
		func(item client.Draft) uuid.UUID { return item.ID },
		func(item client.Draft) string { return item.Title })
}

// selection resolves the workspace and draft that most draft commands start from.
func (cli *console) selection(ctx context.Context, reference string) (*client.Client, uuid.UUID, uuid.UUID, error) {
	api, space, err := cli.scoped(ctx)

	if err != nil {
		return nil, uuid.Nil, uuid.Nil, err
	}

	found, err := cli.draft(ctx, space, reference)

	return api, space, found, err
}

type preview struct {
	items      []json.RawMessage
	violations []client.Violation
	conflicts  []client.Conflict

	// pending has the assets whose verification publication still has to wait for.
	pending []client.AssetReference

	raw json.RawMessage
}

// review reads every page of a preview. Violations and conflicts repeat on each page, so one copy is kept.
func (cli *console) review(open pager) (preview, error) {
	var result preview
	var cursor *string
	var violations, conflicts, pending json.RawMessage

	for {
		size := pageSize

		page, err := fetch[struct {
			Items      []json.RawMessage `json:"items"`
			Violations json.RawMessage   `json:"violations"`
			Conflicts  json.RawMessage   `json:"conflicts"`
			Pending    json.RawMessage   `json:"pendingAssets"`
			Cursor     string            `json:"nextCursor"`
		}](open(&size, cursor))

		if err != nil {
			return result, err
		}

		result.items = append(result.items, page.value.Items...)

		violations, conflicts, pending = page.value.Violations, page.value.Conflicts, page.value.Pending

		following := page.value.Cursor

		if following == "" || (cursor != nil && *cursor == following) {
			break
		}

		cursor = &following
	}

	if err := json.Unmarshal(violations, &result.violations); err != nil {
		return result, fmt.Errorf("decode the preview: %w", err)
	}

	if err := json.Unmarshal(conflicts, &result.conflicts); err != nil {
		return result, fmt.Errorf("decode the preview: %w", err)
	}

	document := map[string]any{
		"items":      append([]json.RawMessage{}, result.items...),
		"violations": violations,
		"conflicts":  conflicts,
	}

	if len(pending) > 0 {
		if err := json.Unmarshal(pending, &result.pending); err != nil {
			return result, fmt.Errorf("decode the preview: %w", err)
		}

		document["pendingAssets"] = pending
	}

	content, err := encode(document)

	result.raw = content

	return result, err
}

// previewDraft opens the preview of a draft for review.
func (cli *console) previewDraft(ctx context.Context, space, draft uuid.UUID) pager {
	return func(limit *int, cursor *string) (*http.Response, error) {
		return cli.api.PreviewDraft(ctx, space, draft, &client.PreviewDraftParams{Limit: limit, Cursor: cursor})
	}
}

// blocked reports why a previewed draft cannot be published.
func (result preview) blocked() bool {
	for _, violation := range result.violations {
		if violation.Introduced {
			return true
		}
	}

	return len(result.conflicts) > 0
}

// summarise writes the human form of a preview.
func (cli *console) summarise(result preview, progress bool) error {
	output := cli.streams.Output

	if progress {
		output = cli.streams.Errors
	}

	rows := make([][]string, len(result.items))

	for index, raw := range result.items {
		item, err := decode[client.PreviewItem](raw)

		if err != nil {
			return err
		}

		value := item.value

		rows[index] = []string{
			value.ApplicationPath, value.EnvironmentID.String(), number(value.AddedFiles), number(value.ChangedFiles),
			number(value.RemovedFiles), number(value.ChangedVariables), fmt.Sprint(value.WorkloadChanged),
		}
	}

	titles := []string{"APPLICATION", "ENVIRONMENT ID", "ADDED", "CHANGED", "REMOVED", "VARIABLES", "WORKLOAD"}

	if err := cli.table(output, titles, rows); err != nil {
		return err
	}

	for _, violation := range result.violations {
		kind := "Existing violation"

		if violation.Introduced {
			kind = "Introduced violation"
		}

		line := fmt.Sprintf("%s: %s: %s %s", kind, violation.Code, optional(violation.Path), violation.Message)

		fmt.Fprintln(output, cli.redact(printable(line)))
	}

	for _, conflict := range result.conflicts {
		line := fmt.Sprintf("Conflict: %s changed in revision %d", conflict.Path, conflict.Revision)

		if conflict.EntryID == nil {
			line = fmt.Sprintf(
				"Conflict: %s has another effect since an application or group moved in revision %d", conflict.Path, conflict.Revision,
			)
		}

		fmt.Fprintln(output, printable(line))
	}

	for _, asset := range result.pending {
		line := fmt.Sprintf("Still being verified: %s v%s", optional(asset.Name), optional(asset.Version))

		fmt.Fprintln(output, printable(line))
	}

	return nil
}

func (cli *console) drafts() *cobra.Command {
	var state, message, app, env, kind string

	open := func(ctx context.Context, _ []string) (pager, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, err
		}

		return func(limit *int, cursor *string) (*http.Response, error) {
			params := &client.ListDraftsParams{Limit: limit, Cursor: cursor}

			if state != "" {
				chosen := client.DraftState(state)

				params.State = &chosen
			}

			return api.ListDrafts(ctx, space, params)
		}, nil
	}

	list := listed(cli, "list", "List drafts, newest first.", 0, drafts, open)

	list.Flags().StringVar(&state, "state", "", "open, submitted, published, or discarded")

	get := shown(cli, "get <draft>", "Show a draft.", 1, drafts,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := cli.selection(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.GetDraft(ctx, space, found)
		})

	create := shown(cli, "create <title>", "Start a draft.", 1, drafts,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.CreateDraft(ctx, space, client.DraftCreate{Title: arguments[0]})
		})

	abandon := removal("discard <draft>", "Discard an open draft.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := cli.selection(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.DiscardDraft(ctx, space, found)
		})

	entries := listed(cli, "changes <draft>", "List a draft's changes.", 1, changes,
		func(ctx context.Context, arguments []string) (pager, error) {
			api, space, found, err := cli.selection(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListChanges(ctx, space, found, &client.ListChangesParams{Limit: limit, Cursor: cursor})
			}, nil
		})

	content := leaf("content <draft> <change-id>", "Write the bytes of a drafted file.", 2,
		func(ctx context.Context, arguments []string) error {
			change, err := identifier(arguments[1])

			if err != nil {
				return err
			}

			api, space, found, err := cli.selection(ctx, arguments[0])

			if err != nil {
				return err
			}

			return cli.copy(api.ReadChange(ctx, space, found, change))
		})

	remove := removal("remove <draft> <change-id>", "Remove a change from a draft.", 2,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			change, err := identifier(arguments[1])

			if err != nil {
				return nil, err
			}

			api, space, found, err := cli.selection(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.RemoveChange(ctx, space, found, change)
		})

	var input edit

	deletion := shown(cli, "delete <draft> <scope> <path>", "Draft the deletion of a published entry.", 3, changes,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := cli.selection(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			flag := true

			body := client.ChangePut{Kind: client.EntryKind(kind), Path: arguments[2], Delete: &flag}

			if body.ScopeID, err = cli.scope(ctx, space, arguments[1]); err != nil {
				return nil, err
			}

			if input.env != "" {
				stage, err := cli.environment(ctx, space, input.env)

				if err != nil {
					return nil, err
				}

				body.EnvironmentID = &stage
			}

			return api.PutChange(ctx, space, found, body)
		})

	deletion.Flags().StringVar(&kind, "kind", string(client.EntryKindFile), "kind of the entry to delete")
	deletion.Flags().StringVar(&input.env, "env", "", "environment of the entry")

	inspect := leaf("preview <draft>", "Show the applications a draft affects.", 1,
		func(ctx context.Context, arguments []string) error {
			_, space, found, err := cli.selection(ctx, arguments[0])

			if err != nil {
				return err
			}

			result, err := cli.review(cli.previewDraft(ctx, space, found))

			if err != nil {
				return err
			}

			if done, err := cli.structured(result.raw); done {
				return err
			}

			return cli.summarise(result, false)
		})

	stand := leaf("readiness <draft>", "Show whether a draft can be published or needs approval first.", 1,
		func(ctx context.Context, arguments []string) error {
			api, space, found, err := cli.selection(ctx, arguments[0])

			if err != nil {
				return err
			}

			item, err := fetch[client.ApprovalReadiness](api.GetDraftReadiness(ctx, space, found))

			if err != nil {
				return err
			}

			cli.outstanding(item.value)

			return show(cli, readinesses, item)
		})

	compare := leaf("diff <draft>", "Compare an application's configuration with and without a draft.", 1,
		func(ctx context.Context, arguments []string) error {
			if app == "" {
				return usage("--app and --env are required.")
			}

			api, space, found, err := cli.selection(ctx, arguments[0])

			if err != nil {
				return err
			}

			scope, stage, err := cli.pair(ctx, space, app, env)

			if err != nil {
				return err
			}

			params := &client.DiffDraftParams{ApplicationID: scope, EnvironmentID: stage}

			result, err := fetch[client.Diff](api.DiffDraft(ctx, space, found, params))

			if err != nil {
				return err
			}

			return cli.difference(result)
		})

	compare.Flags().StringVar(&app, "app", "", "application path or ID")
	compare.Flags().StringVar(&env, "env", "", "environment")

	publish := shown(cli, "publish <draft>", "Publish a draft as the next revision.", 1, revisions,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := cli.selection(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			var body client.DraftPublish

			if message != "" {
				body.Message = &message
			}

			return api.PublishDraft(ctx, space, found, body)
		})

	publish.Flags().StringVarP(&message, "message", "m", "", "revision message (default the draft title)")

	return group("draft", "Edit and publish configuration drafts.",
		list, get, create, abandon, entries, cli.assignments(), cli.draftCredentials(), content, deletion, remove, inspect, stand, compare, publish)
}

// difference prints a diff as statuses and paths, or the whole document in a structured format.
func (cli *console) difference(result record[client.Diff]) error {
	if done, err := cli.structured(result.raw); done {
		return err
	}

	var rows [][]string

	for _, file := range result.value.Files {
		rows = append(rows, []string{string(file.Status), "file", file.Path})
	}

	for _, variable := range result.value.Variables {
		status := string(variable.Status)

		if variable.Conversion != nil {
			status = "becomes " + string(*variable.Conversion)
		}

		rows = append(rows, []string{status, "variable", variable.Name})
	}

	if result.value.WorkloadChanged {
		rows = append(rows, []string{"changed", "workload", "workload"})
	}

	for _, violation := range result.value.Violations {
		rows = append(rows, []string{"violation", violation.Code, violation.Message})
	}

	return cli.table(cli.streams.Output, []string{"STATUS", "KIND", "PATH"}, rows)
}

func (cli *console) assignments() *cobra.Command {
	build := func(kind client.EntryKind, use, short string, count int) *cobra.Command {
		var input edit

		var cmd *cobra.Command

		cmd = submitted(cli, use, short, count, changes,
			func(item client.Change) *client.CredentialReport { return item.Credentials },
			func(ctx context.Context, arguments []string) (*http.Response, error) {
				api, space, found, err := cli.selection(ctx, arguments[0])

				if err != nil {
					return nil, err
				}

				path := string(client.EntryKindWorkload)

				if count == 3 {
					path = arguments[2]
				}

				input.literal = cmd.Flags().Changed("value")

				body, err := cli.change(ctx, space, arguments[1], kind, path, &input)

				if err != nil {
					return nil, err
				}

				return api.PutChange(ctx, space, found, body)
			})

		input.bind(cmd, kind)

		if kind != client.EntryKindExclusion && kind != client.EntryKindAsset {
			input.ruling.bind(cmd)
		}

		if kind == client.EntryKindAsset {
			cmd.Flags().BoolVar(&input.executable, "executable", false, "mark the file executable")
		}

		if kind != client.EntryKindExclusion && kind != client.EntryKindAsset {
			cmd.Flags().StringVarP(&input.file, "file", "f", "", "input file, - for standard input")
		}

		return cmd
	}

	file := build(client.EntryKindFile, "file <draft> <scope> <path>", "Set a file.", 3)

	file.Example = "  runtime draft set file \"Raise limits\" bukkit/practice config.yml -f config.yml"

	patch := build(client.EntryKindPatch, "patch <draft> <scope> <path>", "Override an inherited document.", 3)

	patch.Example = "  echo '{\"operations\":[{\"op\":\"set\",\"path\":[\"max\"],\"value\":50}]}' |\n" +
		"    runtime draft set patch \"Raise limits\" bukkit/practice config.yml -f -"

	asset := build(client.EntryKindAsset, "asset <draft> <scope> <path>", "Place an uploaded asset at a path.", 3)

	asset.Example = "  runtime draft set asset \"Update plugin\" bukkit plugins/Plugin.jar --asset Plugin.jar"

	return group("set", "Add or replace a change in a draft.", file, asset, patch,
		build(client.EntryKindExclusion, "exclusion <draft> <scope> <path>", "Remove an inherited file.", 3),
		build(client.EntryKindVariable, "variable <draft> <scope> <name>", "Define a variable.", 3),
		build(client.EntryKindWorkload, "workload <draft> <scope>", "Set how an application runs.", 2))
}

func (cli *console) apply() *cobra.Command {
	var input edit
	var kind, message string
	var rehearsal bool

	var cmd *cobra.Command

	cmd = leaf("apply <scope> <path>", "Preview and publish one change in a single step.", 2,
		func(ctx context.Context, arguments []string) error {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			input.literal = cmd.Flags().Changed("value")

			body, err := cli.change(ctx, space, arguments[0], client.EntryKind(kind), arguments[1], &input)

			if err != nil {
				return err
			}

			title := first(message, "Apply "+arguments[1])

			draft, err := fetch[client.Draft](api.CreateDraft(ctx, space, client.DraftCreate{Title: title}))

			if err != nil {
				return err
			}

			published := false

			defer func() {
				if published {
					return
				}

				// The command's context may already be cancelled, and the draft should not be left behind.
				cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), headerTimeout)

				defer cancel()

				if err := discard(api.DiscardDraft(cleanup, space, draft.value.ID)); err != nil {
					cli.note("Draft %s is still open: %v", draft.value.ID, err)
				}
			}()

			change, err := fetch[client.Change](api.PutChange(ctx, space, draft.value.ID, body))

			if err != nil {
				return err
			}

			if !rehearsal {
				cli.disclose(change.value.Credentials)
			}

			result, err := cli.review(cli.previewDraft(ctx, space, draft.value.ID))

			if err != nil {
				return err
			}

			if rehearsal {
				if done, err := cli.structured(result.raw); done {
					return err
				}

				return cli.summarise(result, false)
			}

			if err := cli.summarise(result, true); err != nil {
				return err
			}

			if result.blocked() {
				return &failure{Code: "conflict", Message: "The change cannot be published.", exit: exitConflict}
			}

			request := client.DraftPublish{Message: &title}

			revision, err := fetch[client.Revision](api.PublishDraft(ctx, space, draft.value.ID, request))

			if err != nil {
				return err
			}

			published = true

			return show(cli, revisions, revision)
		})

	input.bind(cmd, client.EntryKindFile, client.EntryKindVariable, client.EntryKindAsset)
	input.ruling.bind(cmd)

	cmd.Flags().StringVarP(&input.file, "file", "f", "", "input file, - for standard input")
	cmd.Flags().StringVar(&kind, "kind", string(client.EntryKindFile),
		"file, asset, patch, exclusion, variable, or workload")
	cmd.Flags().StringVarP(&message, "message", "m", "", "revision message")
	cmd.Flags().BoolVar(&rehearsal, "dry-run", false, "preview and discard without publishing")

	cmd.Example = "  runtime apply bukkit/practice/lobby server.properties -f server.properties -m \"Open 50 slots\""

	return cmd
}
