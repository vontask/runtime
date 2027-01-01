package command

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

const challengeName = "runtime_challenge"

var securities = view[client.AccountSecurity]{
	titles: []string{"PASSWORD", "SECOND FACTORS", "RECOVERY CODES", "PROVIDERS"},
	row: func(item client.AccountSecurity) []string {
		factors := make([]string, len(item.SecondFactors))

		for index, factor := range item.SecondFactors {
			factors[index] = fmt.Sprintf("%s (%s, %s)", factor.Name, factor.Kind, factor.ID)
		}

		providers := make([]string, len(item.Identities))

		for index, identity := range item.Identities {
			providers[index] = fmt.Sprintf("%s (%s)", identity.ProviderName, identity.ID)
		}

		return []string{
			strconv.FormatBool(item.Password), strings.Join(factors, ", "), strconv.Itoa(item.RecoveryCodes),
			strings.Join(providers, ", "),
		}
	},
	name: func(item client.AccountSecurity) string { return strconv.FormatBool(item.Password) },
}

// recoveries prints each code on its own line, so that they can be saved with --output name.
var recoveries = view[client.RecoveryCodes]{
	titles: []string{"RECOVERY CODES"},
	row:    func(item client.RecoveryCodes) []string { return []string{strings.Join(item.Codes, " ")} },
	name:   func(item client.RecoveryCodes) string { return strings.Join(item.Codes, "\n") },
}

var sshKeys = view[client.SSHKey]{
	titles: []string{"ID", "NAME", "ALGORITHM", "FINGERPRINT", "CREATED", "LAST USED", "EXPIRES"},
	row: func(item client.SSHKey) []string {
		lastUsed, expires := "never", "never"
		if item.LastUsedAt != nil {
			lastUsed = moment(*item.LastUsedAt)
		}
		if item.ExpiresAt != nil {
			expires = moment(*item.ExpiresAt)
		}

		return []string{
			item.ID.String(), item.Name, item.Algorithm, item.Fingerprint, moment(item.CreatedAt), lastUsed, expires,
		}
	},
	name: func(item client.SSHKey) string { return item.ID.String() },
}

var users = view[client.UserAccount]{
	titles: []string{"EMAIL", "NAME", "USER ID", "PASSWORD", "SECOND FACTOR", "PROVIDERS"},
	row: func(item client.UserAccount) []string {
		return []string{
			item.User.Email, item.User.Name, item.User.ID.String(), strconv.FormatBool(item.Password),
			strconv.FormatBool(item.SecondFactor), strings.Join(item.Providers, ", "),
		}
	},
	name: func(item client.UserAccount) string { return item.User.ID.String() },
}

var resets = view[client.AccountReset]{
	titles: []string{"RESET CODE", "EXPIRES"},
	row:    func(item client.AccountReset) []string { return []string{item.Code, moment(item.ExpiresAt)} },
	name:   func(item client.AccountReset) string { return item.Code },
}

var providers = view[client.IdentityProvider]{
	titles: []string{"NAME", "ID", "ISSUER", "ENABLED", "PROVISION", "CALLBACK URL"},
	row: func(item client.IdentityProvider) []string {
		return []string{
			item.Name, item.ID.String(), item.Issuer, strconv.FormatBool(item.Enabled),
			strconv.FormatBool(item.Provision), item.CallbackURL,
		}
	},
	name: func(item client.IdentityProvider) string { return item.ID.String() },
}

// complete answers the second factor that a correct password still needs.
func (cli *console) complete(ctx context.Context, api *client.Client, response *http.Response) (*http.Response, error) {
	cookies := response.Cookies()
	index := slices.IndexFunc(cookies, func(item *http.Cookie) bool { return item.Name == challengeName })

	owed, err := fetch[client.SignInChallenge](response, nil)

	if err != nil {
		return nil, err
	}

	if index < 0 {
		return nil, fmt.Errorf("the server did not return a %s cookie", challengeName)
	}

	if !slices.Contains(owed.value.Methods, client.FactorTOTP) && !owed.value.RecoveryCodes {
		return nil, usage("This account signs in with a passkey. Create an API token in the dashboard and use --with-token.")
	}

	code, err := cli.secret(ctx, "Authenticator code or recovery code")

	if err != nil {
		return nil, err
	}

	answer := client.SignInAnswer{RecoveryCode: &code}

	if _, err := strconv.ParseUint(code, 10, 32); err == nil && len(code) == 6 {
		answer = client.SignInAnswer{Code: &code}
	}

	return api.AnswerSignInChallenge(ctx, answer, func(_ context.Context, request *http.Request) error {
		request.AddCookie(&http.Cookie{Name: challengeName, Value: cookies[index].Value})

		return nil
	})
}

func (cli *console) account() *cobra.Command {
	security := shown(cli, "security", "Show how you can sign in.", 0, securities,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return api.GetAccountSecurity(ctx)
		})

	remove := cli.personal("remove-factor <factor-id>", "Remove a second factor.",
		func(ctx context.Context, api *client.Client, found uuid.UUID) (*http.Response, error) {
			return api.DeleteSecondFactor(ctx, found)
		})

	unlink := cli.personal("unlink <identity-id>", "Remove an identity provider's sign-in from your account.",
		func(ctx context.Context, api *client.Client, found uuid.UUID) (*http.Response, error) {
			return api.UnlinkIdentity(ctx, found)
		})

	codes := shown(cli, "recovery-codes", "Replace your recovery codes and print the new ones once.", 0, recoveries,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return api.ReplaceRecoveryCodes(ctx)
		})

	recover := removal("recover", "Set a new password with a reset code from an administrator.", 0,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			code, err := cli.secret(ctx, "Reset code")

			if err != nil {
				return nil, err
			}

			password, err := cli.secret(ctx, "New password")

			if err != nil {
				return nil, err
			}

			return api.CompleteAccountReset(ctx, client.AccountRecovery{Code: code, Password: password})
		})

	keys, addKey, removeKey := cli.sshKeys()

	return group("account", "Manage how you sign in.", security, cli.authenticator(), remove, codes, unlink, recover,
		keys, addKey, removeKey)
}

func (cli *console) sshKeys() (*cobra.Command, *cobra.Command, *cobra.Command) {
	list := leaf("ssh-keys", "List the SSH public keys that can sign in to SFTP.", 0, func(ctx context.Context, _ []string) error {
		api, err := cli.connect()

		if err != nil {
			return err
		}

		item, err := fetch[client.SSHKeyList](api.ListSSHKeys(ctx))

		if err != nil {
			return err
		}

		if done, err := cli.structured(item.raw); done {
			return err
		}

		rows := make([][]string, len(item.value.Items))

		for index, key := range item.value.Items {
			rows[index] = sshKeys.row(key)
		}

		if cli.flags.format == formatName {
			for _, key := range item.value.Items {
				fmt.Fprintln(cli.streams.Output, printable(key.ID.String()))
			}

			return nil
		}

		return cli.table(cli.streams.Output, sshKeys.titles, rows)
	})

	var path, expiresIn string

	add := shown(cli, "add-ssh-key <name>", "Add an SSH public key for SFTP.", 1, sshKeys,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			content, err := cli.source(path)

			if err != nil {
				return nil, err
			}

			body := client.SSHKeyCreate{Name: arguments[0], PublicKey: strings.TrimSpace(string(content))}

			if expiresIn != "" {
				duration, err := time.ParseDuration(expiresIn)

				if err != nil || duration <= 0 {
					return nil, usage("--expires-in must be a positive duration such as 720h.")
				}

				at := time.Now().Add(duration)
				body.ExpiresAt = &at
			}

			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return api.CreateSSHKey(ctx, body)
		})

	add.Flags().StringVarP(&path, "file", "f", "-", "file holding one OpenSSH public key, or - for standard input")
	add.Flags().StringVar(&expiresIn, "expires-in", "", "how long the key works, as a Go duration such as 720h")

	remove := cli.personal("remove-ssh-key <key-id>", "Remove one of your SSH keys.",
		func(ctx context.Context, api *client.Client, found uuid.UUID) (*http.Response, error) {
			return api.DeleteSSHKey(ctx, found)
		})

	return list, add, remove
}

// personal builds a command that removes one thing from the caller's own account.
func (cli *console) personal(
	use, short string,
	send func(ctx context.Context, api *client.Client, found uuid.UUID) (*http.Response, error),
) *cobra.Command {
	return removal(use, short, 1, func(ctx context.Context, arguments []string) (*http.Response, error) {
		found, err := identifier(arguments[0])

		if err != nil {
			return nil, err
		}

		api, err := cli.connect()

		if err != nil {
			return nil, err
		}

		return send(ctx, api, found)
	})
}

func (cli *console) authenticator() *cobra.Command {
	run := func(ctx context.Context, arguments []string) error {
		api, err := cli.connect()

		if err != nil {
			return err
		}

		setup, err := fetch[client.SecondFactorSetup](api.CreateSecondFactor(ctx, client.SecondFactorCreate{
			Kind: client.FactorTOTP, Name: arguments[0],
		}))

		if err != nil {
			return err
		}

		// The key belongs on the terminal only, so it goes through neither note nor the structured output.
		if setup.value.Secret != nil {
			fmt.Fprintf(cli.streams.Errors, "Add this key to your authenticator app: %s\n", printable(*setup.value.Secret))
		}

		code, err := cli.secret(ctx, "Code from the app")

		if err != nil {
			return err
		}

		codes, err := fetch[client.RecoveryCodes](
			api.ConfirmSecondFactor(ctx, setup.value.ID, client.SecondFactorConfirm{Code: &code}),
		)

		if err != nil {
			return err
		}

		if len(codes.value.Codes) == 0 {
			cli.note("The authenticator app was added. Your recovery codes stay the same.")

			return nil
		}

		cli.note("Save these recovery codes. They are shown only once.")

		return show(cli, recoveries, codes)
	}

	return leaf("add-authenticator <name>", "Add an authenticator app as a second factor.", 1, run)
}

func (cli *console) users() *cobra.Command {
	var email string
	var clear bool

	list := listed(cli, "list", "List the accounts of the installation.", 0, users,
		func(ctx context.Context, _ []string) (pager, error) {
			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params := &client.ListUsersParams{Limit: limit, Cursor: cursor}

				if email != "" {
					params.Email = &email
				}

				return api.ListUsers(ctx, params)
			}, nil
		})

	list.Flags().StringVar(&email, "email", "", "only the account with this address")

	reset := shown(cli, "reset <user>", "Issue a one-time code that somebody can use to set a new password.", 1, resets,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			reference := arguments[0]

			found, err := lookup("user", reference, func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListUsers(ctx, &client.ListUsersParams{Limit: limit, Cursor: cursor, Email: &reference})
			},
				func(item client.UserAccount) uuid.UUID { return item.User.ID },
				func(item client.UserAccount) string { return item.User.Email })

			if err != nil {
				return nil, err
			}

			return api.CreateAccountReset(ctx, found, client.AccountResetCreate{ClearSecondFactors: clear})
		})

	reset.Flags().BoolVar(&clear, "clear-second-factors", false, "also remove second factors and recovery codes")

	return group("user", "Manage the accounts of the installation.", list, reset)
}

func (cli *console) provider(ctx context.Context, reference string) (uuid.UUID, error) {
	found, err := uuid.Parse(reference)

	if err == nil {
		return found, nil
	}

	// Everybody may read the names of enabled providers. Only an installation administrator may list the rest.
	methods, err := fetch[client.SignInMethods](cli.api.GetSignInMethods(ctx))

	if err != nil {
		return uuid.Nil, err
	}

	for _, option := range methods.value.Providers {
		if strings.EqualFold(option.Name, reference) {
			return option.ID, nil
		}
	}

	return uuid.Nil, usage("No enabled identity provider has this name. Use its ID.")
}

func (cli *console) providers() *cobra.Command {
	var issuer, id, name, path, claim string
	var scopes []string
	var provision, enabled bool

	// bind adds the settings that create and update share.
	bind := func(cmd *cobra.Command) {
		cmd.Flags().StringVar(&id, "client-id", "", "client ID that the provider assigned")
		cmd.Flags().StringVar(&path, "client-secret-file", "", "file holding the client secret, \"-\" for standard input")
		cmd.Flags().StringVar(&claim, "groups-claim", "", "claim that lists groups (default groups)")
		cmd.Flags().StringSliceVar(&scopes, "scope", nil, "additional scope to request, repeatable")
		cmd.Flags().BoolVar(&provision, "provision", false, "create accounts for new people with a verified address")
	}

	secret := func(ctx context.Context) (*string, error) {
		if path == "" {
			return nil, nil
		}

		value, err := cli.payload(ctx, path)

		return &value, err
	}

	list := listed(cli, "list", "List identity providers.", 0, providers,
		func(ctx context.Context, _ []string) (pager, error) {
			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return func(*int, *string) (*http.Response, error) {
				return api.ListIdentityProviders(ctx)
			}, nil
		})

	var create, update *cobra.Command

	create = shown(cli, "create <name>", "Add an OpenID Connect provider.", 1, providers,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			if issuer == "" || id == "" {
				return nil, usage("--issuer and --client-id are required.")
			}

			value, err := secret(ctx)

			if err != nil {
				return nil, err
			}

			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return api.CreateIdentityProvider(ctx, client.IdentityProviderCreate{
				Name:         arguments[0],
				Issuer:       issuer,
				ClientID:     id,
				ClientSecret: value,
				GroupsClaim:  changed(create, "groups-claim", &claim),
				Scopes:       changed(create, "scope", &scopes),
				Provision:    changed(create, "provision", &provision),
			})
		})

	create.Flags().StringVar(&issuer, "issuer", "", "issuer address exactly as the provider states it")

	update = shown(cli, "update <provider-id>", "Change, disable, or enable an identity provider.", 1, providers,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			found, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			value, err := secret(ctx)

			if err != nil {
				return nil, err
			}

			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return api.UpdateIdentityProvider(ctx, found, client.IdentityProviderUpdate{
				Name:         changed(update, "name", &name),
				ClientID:     changed(update, "client-id", &id),
				ClientSecret: value,
				GroupsClaim:  changed(update, "groups-claim", &claim),
				Scopes:       changed(update, "scope", &scopes),
				Provision:    changed(update, "provision", &provision),
				Enabled:      changed(update, "enabled", &enabled),
			})
		})

	update.Flags().StringVar(&name, "name", "", "new name")
	update.Flags().BoolVar(&enabled, "enabled", true, "whether people can sign in through it")

	bind(create)
	bind(update)

	remove := cli.personal("delete <provider-id>", "Delete an identity provider and the identities linked to it.",
		func(ctx context.Context, api *client.Client, found uuid.UUID) (*http.Response, error) {
			return api.DeleteIdentityProvider(ctx, found)
		})

	return group("identity-provider", "Manage single sign-on.", list, create, update, remove)
}
