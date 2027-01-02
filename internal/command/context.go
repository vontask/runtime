package command

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

// summary describes a stored context without its credential.
type summary struct {
	Name          string `json:"name"`
	Server        string `json:"server"`
	Workspace     string `json:"workspace,omitempty"`
	Current       bool   `json:"current"`
	Authenticated bool   `json:"authenticated"`
}

var summaries = view[summary]{
	titles: []string{"NAME", "SERVER", "WORKSPACE", "CURRENT", "CREDENTIAL"},
	row: func(item summary) []string {
		return []string{
			item.Name, item.Server, item.Workspace, fmt.Sprint(item.Current), fmt.Sprint(item.Authenticated),
		}
	},
	name: func(item summary) string { return item.Name },
}

func (cli *console) contexts() *cobra.Command {
	var anonymous bool

	add := leaf("add <name>", "Add or replace a context.", 1, func(ctx context.Context, arguments []string) error {
		server, err := normalise(cli.flags.server)

		if err != nil {
			return err
		}

		created := profile{Server: server, Workspace: cli.flags.workspace, Insecure: cli.flags.insecure}

		if cli.flags.public != "" {
			if created.Public, err = normalise(cli.flags.public); err != nil {
				return err
			}
		}

		if !anonymous {
			value, err := cli.prompt(ctx, "API token (leave empty to add none)", true)

			if err != nil {
				return err
			}

			if value = strings.TrimSpace(value); value != "" {
				created.Credential = credential{Kind: kindToken, Value: value}
			}
		}

		store, err := cli.registry()

		if err != nil {
			return err
		}

		store.Profiles[arguments[0]] = created

		if store.Current == "" {
			store.Current = arguments[0]
		}

		return store.save()
	})

	add.Flags().BoolVar(&anonymous, "no-token", false, "do not read or store a token")

	add.Example = "  runtime context add production --server https://runtime.example.com -w studio < token.txt"

	list := leaf("list", "List contexts.", 0, func(context.Context, []string) error {
		store, err := cli.registry()

		if err != nil {
			return err
		}

		var result listing[summary]

		for _, name := range slices.Sorted(maps.Keys(store.Profiles)) {
			item := store.Profiles[name]

			entry := summary{
				Name:          name,
				Server:        item.Server,
				Workspace:     item.Workspace,
				Current:       name == store.Current,
				Authenticated: item.Credential.Value != "",
			}

			encoded, err := encode(entry)

			if err != nil {
				return err
			}

			result.items = append(result.items, record[summary]{value: entry, raw: encoded})
		}

		return present(cli, summaries, result)
	})

	change := func(use, short string, apply func(store *registry, name string)) *cobra.Command {
		return leaf(use, short, 1, func(_ context.Context, arguments []string) error {
			store, err := cli.registry()

			if err != nil {
				return err
			}

			if _, found := store.Profiles[arguments[0]]; !found {
				return usage("There is no context with that name.")
			}

			apply(store, arguments[0])

			return store.save()
		})
	}

	use := change("use <name>", "Select the current context.", func(store *registry, name string) {
		store.Current = name
	})

	remove := change("remove <name>", "Remove a context and its credential.", func(store *registry, name string) {
		delete(store.Profiles, name)

		if store.Current == name {
			store.Current = ""
		}
	})

	return group("context", "Manage stored servers and credentials.", add, list, use, remove)
}
