package command

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

const (
	shortCommit = 12

	// shownProblems is how many files are named when an import could not finish.
	shownProblems = 20

	importPointers = 10_000
)

var assetImports = view[client.AssetImport]{
	titles: []string{
		"ID", "STATE", "REASON", "PROFILE", "COMMIT", "DRY RUN", "FILES", "PUBLISHED", "BLOCKED", "RECEIVED", "SIZE",
	},
	row: func(item client.AssetImport) []string {
		return []string{
			item.ID.String(), string(item.State), first(optional(item.Code), optional(item.Reason)), item.Profile,
			item.Commit[:min(shortCommit, len(item.Commit))], fmt.Sprint(item.DryRun), number(item.Files),
			number(item.Published), number(item.Blocked), number(item.Received), number(item.Size),
		}
	},
	name: func(item client.AssetImport) string { return item.ID.String() },
}

var importEntries = view[client.AssetImportEntry]{
	titles: []string{"PATH", "NAME", "SCOPE ID", "STATE", "CODE", "SIZE", "STORED", "CONVERTED", "ASSET ID", "VERSION"},
	row: func(item client.AssetImportEntry) []string {
		return []string{
			item.Path, item.Name, item.ScopeID.String(), string(item.State), optional(item.Code), optional(item.Size),
			fmt.Sprint(item.Stored), fmt.Sprint(item.Converted), optional(item.AssetID), optional(item.Version),
		}
	},
	name: func(item client.AssetImportEntry) string { return item.Path },
}

// routing is what the flags of an import say about the pointers.
type routing struct {
	scope string

	places []string

	names []string

	paths []string
}

func (cli *console) assetImport() *cobra.Command {
	var chosen routing
	var profile, commit, remote, label string
	var trial, wait bool

	cmd := leaf("import <repository>", "Import the files that DVC tracks in a Git repository.", 1,
		func(ctx context.Context, arguments []string) error {
			if profile == "" {
				return usage("--profile is required.")
			}

			found, err := readCheckout(ctx, arguments[0], commit, remote)

			if err != nil {
				return err
			}

			if found.locks > 0 {
				cli.note("Outputs of pipelines, which %d dvc.lock files record, are not imported.", found.locks)
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			pointers, err := cli.address(ctx, space, found.outputs, chosen)

			if err != nil {
				return err
			}

			source, err := cli.importSource(ctx, api, space, profile)

			if err != nil {
				return err
			}

			started, err := fetch[client.AssetImport](api.CreateAssetImport(ctx, space, client.AssetImportCreate{
				Profile: source, Commit: found.commit, Label: new(first(label, found.commit[:shortCommit])),
				DryRun: &trial, Pointers: pointers,
			}))

			if err != nil || !wait {
				if err == nil {
					err = show(cli, assetImports, started)
				}

				return err
			}

			return cli.attend(ctx, space, started.value.ID)
		})

	cmd.Annotations = map[string]string{annotationStream: "true"}

	cmd.Example = "  runtime asset import . --profile dvc --scope bukkit --map servers/lobby=bukkit/lobby --dry-run"

	flags := cmd.Flags()

	flags.StringVar(&profile, "profile", "", "import source for the DVC remote, such as dvc or workspace:dvc")
	flags.StringVar(&commit, "commit", "HEAD", "commit, branch, or tag to read")
	flags.StringVar(&remote, "remote", "", "DVC remote that the profile stands for (default the repository's)")
	flags.StringVar(&chosen.scope, "scope", "", "application, group, or workspace that receives the assets")
	flags.StringArrayVar(&chosen.places, "map", nil, "path=application, group, or workspace for the files below a path, may be repeated")
	flags.StringArrayVar(&chosen.names, "name", nil, "path=name for one asset or directory, may be repeated")
	flags.StringArrayVar(&chosen.paths, "path", nil, "import only what is below this path, may be repeated")
	flags.StringVar(&label, "label", "", "label of the versions (default the short commit)")
	flags.BoolVar(&trial, "dry-run", false, "report what would be imported and publish nothing")
	flags.BoolVar(&wait, "wait", false, "wait until the import has ended")

	return cmd
}

// address gives each output its scope and name.
func (cli *console) address(
	ctx context.Context, space uuid.UUID, outputs []tracked, chosen routing,
) ([]client.DvcPointer, error) {
	places, err := split("map", chosen.places)

	if err != nil {
		return nil, err
	}

	names, err := split("name", chosen.names)

	if err != nil {
		return nil, err
	}

	scopes := map[string]uuid.UUID{}
	used := map[string]bool{}

	var pointers []client.DvcPointer

	for _, output := range outputs {
		if !within(output.path, chosen.paths) {
			continue
		}

		reference, longest := chosen.scope, -1

		for prefix, scope := range places {
			if len(prefix) > longest && within(output.path, []string{prefix}) {
				reference, longest = scope, len(prefix)
			}
		}

		if reference == "" {
			return nil, usage("No application, group, or workspace receives " + output.path + ". Use --scope, --map, or --path.")
		}

		scope, known := scopes[reference]

		if !known {
			if scope, err = cli.scope(ctx, space, reference); err != nil {
				return nil, err
			}

			scopes[reference] = scope
		}

		pointer := client.DvcPointer{ScopeID: scope, Path: output.path, Size: output.size}

		if output.digest != "" {
			pointer.Md5 = &output.digest
			pointer.Legacy = &output.legacy
		}

		if output.problem != "" {
			pointer.Problem = &output.problem
		}

		if name, named := names[output.path]; named {
			pointer.Name = &name
			used[output.path] = true
		}

		pointers = append(pointers, pointer)
	}

	for name := range names {
		if !used[name] {
			return nil, usage("--name refers to " + name + ", which is not among the imported files.")
		}
	}

	if len(pointers) == 0 {
		return nil, usage("The commit has no DVC pointers there.")
	}

	if len(pointers) > importPointers {
		return nil, usage(fmt.Sprintf("An import has at most %d pointers. Use --path to divide it.", importPointers))
	}

	return pointers, nil
}

func split(flag string, pairs []string) (map[string]string, error) {
	found := make(map[string]string, len(pairs))

	for _, pair := range pairs {
		// A path may contain an equals sign, but a scope or a name cannot.
		index := strings.LastIndex(pair, "=")

		if index <= 0 || index == len(pair)-1 {
			return nil, usage("--" + flag + " takes a path, an equals sign, and a value.")
		}

		found[strings.Trim(pair[:index], "/")] = pair[index+1:]
	}

	return found, nil
}

func within(name string, prefixes []string) bool {
	for _, prefix := range prefixes {
		prefix = strings.Trim(strings.TrimPrefix(prefix, "./"), "/")

		if prefix == "" || prefix == "." || name == prefix || strings.HasPrefix(name, prefix+"/") {
			return true
		}
	}

	return len(prefixes) == 0
}

// attend waits for an import, prints it, and fails unless every file was imported.
func (cli *console) attend(ctx context.Context, space, id uuid.UUID) error {
	var last record[client.AssetImport]
	var reported string

	err := cli.poll(ctx, func() error {
		current, err := fetch[client.AssetImport](cli.api.GetAssetImport(ctx, space, id))

		if err != nil {
			return err
		}

		last = current
		value := current.value

		line := fmt.Sprintf("Import %s: %d of %d files published, %d blocked, %d of %d MiB.",
			value.State, value.Published, value.Files, value.Blocked, value.Received>>20, value.Size>>20)

		if value.Reason != nil {
			line += " Waiting: " + *value.Reason + "."
		}

		if line != reported {
			cli.note("%s", line)

			reported = line
		}

		if value.FinishedAt == nil {
			return errUnfinished
		}

		return nil
	})

	if err != nil {
		return err
	}

	if last.value.Blocked > 0 {
		if err := cli.blame(ctx, space, last.value); err != nil {
			return err
		}
	}

	if err := show(cli, assetImports, last); err != nil {
		return err
	}

	if last.value.State == client.ImportSucceeded {
		return nil
	}

	message := fmt.Sprintf("Import %s %s. %s", id, last.value.State, optional(last.value.Code))

	return &failure{Code: "import_" + string(last.value.State), Message: strings.TrimSpace(message), exit: exitFailed}
}

// blame names the files that could not be imported.
func (cli *console) blame(ctx context.Context, space uuid.UUID, item client.AssetImport) error {
	state := client.EntryBlocked

	fetch := func(limit *int, cursor *string) (*http.Response, error) {
		params := &client.ListAssetImportEntriesParams{State: &state, Limit: limit, Cursor: cursor}

		return cli.api.ListAssetImportEntries(ctx, space, item.ID, params)
	}

	found, err := collect[client.AssetImportEntry](shownProblems, fetch)

	if err != nil {
		return err
	}

	for _, entry := range found.items {
		cli.note("%s: %s", entry.value.Path, optional(entry.value.Code))
	}

	if item.Blocked > len(found.items) {
		cli.note("See all with: runtime import entries %s --state blocked", item.ID)
	}

	return nil
}

func (cli *console) imports() *cobra.Command {
	var state string

	list := listed(cli, "list", "List imports of files that DVC tracks, newest first.", 0, assetImports,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListAssetImports(ctx, space, &client.ListAssetImportsParams{Limit: limit, Cursor: cursor})
			}, nil
		})

	get := shown(cli, "get <import>", "Show an import.", 1, assetImports,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := cli.located(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.GetAssetImport(ctx, space, found)
		})

	entries := listed(cli, "entries <import>", "List what became of each file.", 1, importEntries,
		func(ctx context.Context, arguments []string) (pager, error) {
			api, space, found, err := cli.located(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			var only *client.AssetImportEntryState

			if state != "" {
				only = new(client.AssetImportEntryState(state))
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params := &client.ListAssetImportEntriesParams{State: only, Limit: limit, Cursor: cursor}

				return api.ListAssetImportEntries(ctx, space, found, params)
			}, nil
		})

	entries.Flags().StringVar(&state, "state", "", "only files in this state, such as blocked")

	abandon := removal("cancel <import>", "Cancel an import. What it has published remains.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := cli.located(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.CancelAssetImport(ctx, space, found)
		})

	return group("import", "Follow and control imports of files that DVC tracks.", list, get, entries, abandon)
}
