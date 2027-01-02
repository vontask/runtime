package command

import (
	"context"
	"strings"

	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

// keySeparator stands between the fields of a key, in listings and in flags.
const keySeparator = " > "

var liveCredentials = view[client.LoopCredential]{
	titles: []string{
		"KEY", "REASON", "CONFIDENCE", "DECISIONS", "NAME", "SECRET", "OTHER USES", "CONFIRMATION", "LATEST", "MESSAGE",
	},
	row: func(item client.LoopCredential) []string {
		decisions := make([]string, len(item.Decisions))

		for index, decision := range item.Decisions {
			decisions[index] = string(decision)
		}

		uses := item.HiddenUses
		secret, latest := "", ""

		if item.Uses != nil {
			uses += len(*item.Uses)
		}

		if item.Secret != nil {
			secret = optional(item.Secret.Name)

			if secret == "" {
				secret = "behind " + item.Secret.Variable
			}
		}

		if item.Latest != nil {
			latest = string(item.Latest.Decision) + " " + string(item.Latest.State)

			if item.Latest.Code != nil {
				latest += ", " + *item.Latest.Code
			}
		}

		return []string{
			strings.Join(item.Key, keySeparator), item.Reason, optional(item.Confidence), strings.Join(decisions, ", "),
			optional(item.Name), secret, number(uses), optional(item.Confirmation), latest, optional(item.Message),
		}
	},
	name: func(item client.LoopCredential) string { return strings.Join(item.Key, keySeparator) },
}

func (cli *console) changeCredentials() *cobra.Command {
	return leaf("credentials <change-id>", "List the credentials of a live change that stayed on the machine.", 1,
		func(ctx context.Context, arguments []string) error {
			api, space, found, err := cli.located(ctx, arguments[0])

			if err != nil {
				return err
			}

			result, err := fetch[client.LoopCredentialList](api.ListLoopCredentials(ctx, space, found))

			if err != nil {
				return err
			}

			rows := make([][]string, len(result.value.Items))

			// A decision names the content that it is about, so every row starts with both.
			for index, item := range result.value.Items {
				rows[index] = append([]string{found.String() + "@" + result.value.Digest}, liveCredentials.row(item)...)
			}

			return cli.outcomes(result.raw, append([]string{"CHANGE@DIGEST"}, liveCredentials.titles...), rows, 0)
		})
}

func (cli *console) decideCredentials() *cobra.Command {
	var key, decision, action, reason, name, secret, scope, env, confirmation string
	var cmd *cobra.Command

	const short = "Decide about one credential of a live change, on one or more instances."

	cmd = leaf("credential <change-id>@<digest>...", short, 1, func(ctx context.Context, arguments []string) error {
		if decision == "" || reason == "" {
			return usage("--decision and --reason are required.")
		}

		if (decision == string(client.CredentialMap)) != (secret != "") {
			return usage("--secret belongs to --decision map, which needs it.")
		}

		if env != "" && scope == "" {
			return usage("--env needs --scope.")
		}

		common := client.LoopCredentialItem{
			Decision: client.LoopCredentialChoice(decision), Key: []string{}, Name: changed(cmd, "name", &name),
			Confirmation: changed(cmd, "confirmation", &confirmation),
		}

		if key != "" {
			common.Key = strings.Split(key, keySeparator)
		}

		body := client.LoopCredentialDecision{Action: client.LoopCredentialAction(action), Reason: reason}

		for _, argument := range arguments {
			reference, digest, _ := strings.Cut(argument, "@")
			found, err := identifier(reference)

			if err != nil {
				return err
			}

			if digest == "" {
				return usage("Name each change with its digest, as `loop credentials` lists it.")
			}

			item := common

			item.ChangeID = found
			item.Digest = digest

			body.Items = append(body.Items, item)
		}

		api, space, err := cli.scoped(ctx)

		if err != nil {
			return err
		}

		if secret != "" {
			found, err := cli.vault(ctx, space, secret, nil)

			if err != nil {
				return err
			}

			for index := range body.Items {
				body.Items[index].SecretID = &found
			}
		}

		if scope != "" {
			holder, stage, err := cli.filters(ctx, space, scope, env)

			if err != nil {
				return err
			}

			for index := range body.Items {
				body.Items[index].Place = &client.LoopPlace{ScopeID: *holder, EnvironmentID: stage}
			}
		}

		result, err := fetch[client.LoopCredentialResult](api.DecideLoopCredentials(ctx, space, body))

		if err != nil {
			return err
		}

		return cli.reportCredentials(result)
	})

	cmd.Args = acceptMore(1)

	flags := cmd.Flags()

	flags.StringVar(&key, "key", "", "the key as listed, such as \"database > password\", or nothing for the whole file")
	flags.StringVar(&decision, "decision", "",
		"adopt stores the live value as a new secret, map refers to an existing one, rotate replaces the value of the "+
			"secret in use, except declares that it is no credential")
	flags.StringVar(&action, "action", string(client.CredentialPublish), "publish or propose")
	flags.StringVar(&reason, "reason", "", "why, for the audit log")
	flags.StringVar(&name, "name", "", "name of the secret to adopt, or of the variable to map")
	flags.StringVar(&secret, "secret", "", "secret name or ID to map, which replaces the live value with the next deployment")
	flags.StringVar(&scope, "scope", "", "application, or a group or workspace above it, for a new secret or an exception")
	flags.StringVar(&env, "env", "", "only this environment of --scope")
	flags.StringVar(&confirmation, "confirmation", "", "confirmation from the listing, for a secret that is used elsewhere")

	return cmd
}

func (cli *console) reportCredentials(result record[client.LoopCredentialResult]) error {
	rows := make([][]string, len(result.value.Items))
	refused := 0

	for index, item := range result.value.Items {
		rows[index] = []string{
			item.ChangeID.String(), strings.Join(item.Key, keySeparator), answer(item.Accepted), optional(item.State),
			optional(item.Code), optional(item.Revision), optional(item.ProposalID), optional(item.PolicyID),
			optional(item.Message),
		}

		if !item.Accepted {
			refused++
		}
	}

	titles := []string{
		"CHANGE ID", "KEY", "ACCEPTED", "STATE", "CODE", "REVISION", "PROPOSAL ID", "POLICY ID", "MESSAGE",
	}

	return cli.outcomes(result.raw, titles, rows, refused)
}
