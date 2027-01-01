package command

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/build"
	"github.com/vontask/runtime/internal/client"
)

var principals = view[client.Principal]{
	titles: []string{"ID", "KIND", "NAME", "WORKSPACES"},
	row: func(item client.Principal) []string {
		names := make([]string, len(item.Workspaces))

		for index, access := range item.Workspaces {
			names[index] = access.Slug
		}

		return []string{item.ID.String(), string(item.Kind), item.Name, strings.Join(names, ", ")}
	},
	name: func(item client.Principal) string { return item.ID.String() },
}

var sessions = view[client.Session]{
	titles: []string{"EMAIL", "NAME", "EXPIRES"},
	row: func(item client.Session) []string {
		return []string{item.User.Email, item.User.Name, moment(item.ExpiresAt)}
	},
	name: func(item client.Session) string { return item.User.ID.String() },
}

var setups = view[client.Setup]{
	titles: []string{"REQUIRED"},
	row:    func(item client.Setup) []string { return []string{fmt.Sprint(item.Required)} },
	name:   func(item client.Setup) string { return fmt.Sprint(item.Required) },
}

func (cli *console) contract() *cobra.Command {
	var path string

	cmd := leaf("contract", "Print the server's OpenAPI document.", 0, func(ctx context.Context, _ []string) error {
		api, err := cli.connect()

		if err != nil {
			return err
		}

		return cli.saveStream(path, func() (*http.Response, error) { return api.GetContract(ctx) })
	})

	cmd.Annotations = map[string]string{annotationStream: "true"}

	cmd.Flags().StringVar(&path, "file", "", "new file to write (default standard output)")

	return cmd
}

func (cli *console) version() *cobra.Command {
	var local bool

	cmd := leaf("version", "Show the client and server versions.", 0, func(ctx context.Context, _ []string) error {
		result := struct {
			Client client.Build  `json:"client"`
			Server *client.Build `json:"server,omitempty"`
		}{Client: client.Build{Version: build.Version()}}

		if commit := build.Commit(); commit != "" {
			result.Client.Commit = &commit
		}

		if !local {
			api, err := cli.connect()

			if err == nil {
				var remote record[client.Build]

				remote, err = fetch[client.Build](api.GetBuild(ctx))

				if err == nil {
					result.Server = &remote.value
				}
			}

			if err != nil {
				cli.note("Server version unavailable: %v", err)
			}
		}

		content, err := encode(result)

		if err != nil {
			return err
		}

		if done, err := cli.structured(content); done {
			return err
		}

		fmt.Fprintln(cli.streams.Output, "client "+result.Client.Version)

		if result.Server != nil {
			fmt.Fprintln(cli.streams.Output, "server "+printable(result.Server.Version))
		}

		return nil
	})

	cmd.Flags().BoolVar(&local, "client", false, "show only the client version")

	return cmd
}

func (cli *console) setup() *cobra.Command {
	var email, name, path string

	cmd := leaf("setup", "Create the first administrator.", 0, func(ctx context.Context, _ []string) error {
		if email == "" || name == "" {
			return usage("--email and --name are required. The setup token and password are read from standard input.")
		}

		api, err := cli.connect()

		if err != nil {
			return err
		}

		token := cli.streams.Environment("RUNTIME_SETUP_TOKEN")

		if path != "" {
			content, err := cli.source(path)

			if err != nil {
				return err
			}

			token = strings.TrimSpace(string(content))
		}

		if token == "" {
			if token, err = cli.secret(ctx, "Setup token"); err != nil {
				return err
			}
		}

		cli.sensitive = append(cli.sensitive, token)

		password, err := cli.secret(ctx, "Password")

		if err != nil {
			return err
		}

		return cli.signIn(api.CompleteSetup(ctx, client.SetupComplete{
			Token:    token,
			Email:    email,
			Name:     name,
			Password: password,
		}))
	})

	cmd.Flags().StringVar(&email, "email", "", "administrator's email address")
	cmd.Flags().StringVar(&name, "name", "", "administrator's display name")
	cmd.Flags().StringVar(&path, "setup-token-file", "", "file holding the setup token")

	cmd.Example = "  runtime setup --setup-token-file token.txt --email ada@example.com --name Ada < password.txt"

	status := func(ctx context.Context, _ []string) error {
		api, err := cli.connect()

		if err != nil {
			return err
		}

		state, err := fetch[client.Setup](api.GetSetup(ctx))

		if err != nil {
			return err
		}

		return show(cli, setups, state)
	}

	cmd.AddCommand(leaf("status", "Report whether setup is still needed.", 0, status))

	return cmd
}

// signIn stores the session cookie from a successful response in the selected context.
func (cli *console) signIn(response *http.Response, err error) error {
	var token string

	if err == nil {
		cookies := response.Cookies()

		index := slices.IndexFunc(cookies, func(item *http.Cookie) bool { return item.Name == cookieName })

		if index >= 0 {
			token = cookies[index].Value
		}
	}

	session, err := fetch[client.Session](response, err)

	if err != nil {
		return err
	}

	if token == "" {
		return errors.New("the server did not return a session cookie")
	}

	if err := cli.remember(credential{Kind: kindSession, Value: token}); err != nil {
		return err
	}

	return show(cli, sessions, session)
}

// remember saves a credential with the server it belongs to.
func (cli *console) remember(secret credential) error {
	chosen, err := cli.destination()

	if err != nil {
		return err
	}

	store, err := cli.registry()

	if err != nil {
		return err
	}

	name, stored, err := store.selected(cli)

	if err != nil {
		return err
	}

	if name == "" {
		name = defaultProfile
	}

	if stored.Server != chosen.profile.Server {
		stored = profile{Server: chosen.profile.Server}
	}

	stored.Credential = secret
	stored.Insecure = chosen.profile.Insecure

	if cli.flags.workspace != "" {
		stored.Workspace = cli.flags.workspace
	}

	store.Profiles[name] = stored
	store.Current = name

	if err := store.save(); err != nil {
		return err
	}

	cli.note("Saved the credential in context %q.", name)

	return nil
}

func (cli *console) login() *cobra.Command {
	var email string
	var token bool

	run := func(ctx context.Context, _ []string) error {
		if token {
			return cli.adopt(ctx)
		}

		api, err := cli.connect()

		if err != nil {
			return err
		}

		if email == "" {
			if email, err = cli.prompt(ctx, "Email", false); err != nil {
				return err
			}
		}

		password, err := cli.secret(ctx, "Password")

		if err != nil {
			return err
		}

		response, err := api.CreateSession(ctx, client.SessionCreate{Email: email, Password: password})

		if err == nil && response.StatusCode == http.StatusAccepted {
			response, err = cli.complete(ctx, api, response)
		}

		return cli.signIn(response, err)
	}

	cmd := leaf("login", "Sign in and store the credential in the current context.", 0, run)

	cmd.Flags().StringVar(&email, "email", "", "email address")
	cmd.Flags().BoolVar(&token, "with-token", false, "store an API token read from standard input")

	cmd.Example = "  runtime login --server https://runtime.example.com --with-token < token.txt"

	return cmd
}

// adopt verifies an API token before storing it.
func (cli *console) adopt(ctx context.Context) error {
	value, err := cli.secret(ctx, "API token")

	if err != nil {
		return err
	}

	chosen, err := cli.destination()

	if err != nil {
		return err
	}

	secret := credential{Kind: kindToken, Value: value}

	api, err := cli.dial(chosen.profile.Server, secret, chosen.profile.Insecure)

	if err != nil {
		return err
	}

	caller, err := fetch[client.Principal](api.GetPrincipal(ctx))

	if err != nil {
		return err
	}

	if err := cli.remember(secret); err != nil {
		return err
	}

	return show(cli, principals, caller)
}

func (cli *console) logout() *cobra.Command {
	run := func(ctx context.Context, _ []string) error {
		store, err := cli.registry()

		if err != nil {
			return err
		}

		name, stored, err := store.selected(cli)

		if err != nil {
			return err
		}

		if stored.Credential.Value == "" {
			cli.note("No credential is stored.")

			return nil
		}

		cli.sensitive = append(cli.sensitive, stored.Credential.Value)

		if stored.Credential.Kind == kindSession {
			api, err := cli.dial(stored.Server, stored.Credential, stored.Insecure)

			if err != nil {
				return err
			}

			err = discard(api.DeleteSession(ctx))

			var fault *failure

			expired := errors.As(err, &fault) && fault.status == http.StatusUnauthorized

			if err != nil && !expired {
				return err
			}
		}

		stored.Credential = credential{}
		store.Profiles[name] = stored

		if err := store.save(); err != nil {
			return err
		}

		cli.note("Signed out of context %q.", name)

		return nil
	}

	return leaf("logout", "End the session and forget the stored credential.", 0, run)
}

func (cli *console) me() *cobra.Command {
	return leaf("me", "Show the caller and their access.", 0, func(ctx context.Context, _ []string) error {
		api, err := cli.connect()

		if err != nil {
			return err
		}

		caller, err := fetch[client.Principal](api.GetPrincipal(ctx))

		if err != nil {
			return err
		}

		return show(cli, principals, caller)
	})
}

func (cli *console) password() *cobra.Command {
	run := func(ctx context.Context, _ []string) error {
		api, err := cli.connect()

		if err != nil {
			return err
		}

		current, err := cli.secret(ctx, "Current password")

		if err != nil {
			return err
		}

		replacement, err := cli.secret(ctx, "New password")

		if err != nil {
			return err
		}

		change := client.PasswordChange{CurrentPassword: current, NewPassword: replacement}

		return discard(api.ChangePassword(ctx, change))
	}

	return leaf("password", "Change your password. The current password is read first, then the new one.", 0, run)
}
