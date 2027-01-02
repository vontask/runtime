package command

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var conversions = view[client.ConvertedVariable]{
	titles: []string{"ENTRY ID", "NAME", "SCOPE ID", "ENVIRONMENT ID", "SECRET", "IN REVISIONS", "IN DRAFTS", "IN RELEASES"},
	row: func(item client.ConvertedVariable) []string {
		cells := []string{
			item.EntryID.String(), item.Name, item.ScopeID.String(), optional(item.EnvironmentID), "", "", "", "",
		}

		if item.Secret != nil {
			cells[4] = first(optional(item.Secret.Name), item.Secret.ID.String())
		}

		if past := item.History; past != nil {
			cells[5], cells[6], cells[7] = number(past.RevisionCount), number(past.DraftCount), number(past.ReleaseCount)
		}

		return cells
	},
	name: func(item client.ConvertedVariable) string { return item.EntryID.String() },
}

// converted describes a source, naming what publication will make of it.
func converted(value client.VariableSource, target *client.ConversionTarget) string {
	if target == nil {
		return source(value)
	}

	if *target == client.ConversionSecret {
		return "a new secret"
	}

	return "plaintext of " + source(value)
}

// turn holds the flags of one conversion.
type turn struct {
	scope   string
	env     string
	secret  string
	draft   string
	message string

	preview   bool
	confirmed bool
}

func (cli *console) variables() *cobra.Command {
	protect := cli.adjustment("protect", "Turn plaintext variables into secrets.", client.ConversionSecret)

	protect.Long = protect.Short + `

Applications keep receiving the same values. Revisions, drafts, and releases that already contain a value keep it, so
rotate any credential that was stored as plaintext.`

	protect.Example = "  runtime variable protect database-password api-key --scope bukkit"

	expose := cli.adjustment("expose", "Turn variables that refer to secrets into plaintext.", client.ConversionPlaintext)

	expose.Long = expose.Short + `

Everyone who can read the configuration can then read the values, and the revision keeps them permanently. The command
shows what would be exposed and asks for confirmation. Without a terminal it needs --yes. Approval policies still apply.`

	expose.Example = `  runtime variable expose motd --scope bukkit --env production
  runtime variable expose --secret database-password --preview`

	return group("variable", "Convert configuration variables between plaintext and secrets.", protect, expose)
}

func (cli *console) adjustment(verb, short string, target client.ConversionTarget) *cobra.Command {
	var input turn

	cmd := leaf(verb+" <variable>...", short, 0, func(ctx context.Context, arguments []string) error {
		if len(arguments) == 0 && input.secret == "" {
			return usage("Name at least one variable by its name or entry ID.")
		}

		return cli.convert(ctx, arguments, target, &input)
	})

	// Every number of variables is accepted. The command itself refuses none.
	cmd.Args = nil

	flags := cmd.Flags()

	flags.StringVar(&input.scope, "scope", "", "application, group, or workspace that holds the variables, needed when they are given by name")
	flags.StringVar(&input.env, "env", "", "choose the definitions for this environment")
	flags.StringVar(&input.draft, "draft", "", "add the conversions to this open draft instead of publishing them")
	flags.StringVarP(&input.message, "message", "m", "", "revision message")
	flags.BoolVar(&input.preview, "preview", false, "show the effect without changing anything")

	if target == client.ConversionPlaintext {
		flags.StringVar(&input.secret, "secret", "", "convert every variable that refers to this secret")
		flags.BoolVar(&input.confirmed, "yes", false, "expose the values without asking")
	}

	return cmd
}

func (cli *console) convert(
	ctx context.Context, references []string, target client.ConversionTarget, input *turn,
) error {
	api, space, err := cli.scoped(ctx)

	if err != nil {
		return err
	}

	chosen, err := cli.definitions(ctx, space, references, input)

	if err != nil {
		return err
	}

	body := client.ConversionCreate{To: target, EntryIds: chosen}

	if input.draft != "" {
		found, err := cli.draft(ctx, space, input.draft)

		if err != nil {
			return err
		}

		body.DraftID = &found
	}

	if input.message != "" {
		body.Message = &input.message
	}

	plan, err := fetch[client.ConversionPreview](api.PreviewVariableConversion(ctx, space, client.ConversionPreviewCreate{
		To: target, EntryIds: chosen, DraftID: body.DraftID,
	}))

	if err != nil {
		return err
	}

	if input.preview {
		if done, err := cli.structured(plan.raw); done {
			return err
		}
	}

	if err := cli.foresee(ctx, space, plan.value); err != nil || input.preview {
		return err
	}

	if target == client.ConversionPlaintext && !input.confirmed {
		if err := cli.consent(ctx); err != nil {
			return err
		}
	}

	body.Confirmation = plan.value.Confirmation

	result, err := fetch[client.Conversion](api.ConvertVariables(ctx, space, body))

	if err != nil {
		return err
	}

	return cli.conclude(result)
}

// definitions resolves names and entry IDs to the published entries that they mean.
func (cli *console) definitions(
	ctx context.Context, space uuid.UUID, references []string, input *turn,
) ([]uuid.UUID, error) {
	var names []string
	var chosen []uuid.UUID

	add := func(found uuid.UUID) {
		if !slices.Contains(chosen, found) {
			chosen = append(chosen, found)
		}
	}

	for _, reference := range references {
		if parsed, err := uuid.Parse(reference); err == nil {
			add(parsed)
		} else {
			names = append(names, reference)
		}
	}

	if input.secret != "" {
		found, err := cli.vault(ctx, space, input.secret, nil)

		if err != nil {
			return nil, err
		}

		items, err := all[client.Entry](func(limit *int, cursor *string) (*http.Response, error) {
			return cli.api.ListSecretVariables(ctx, space, found,
				&client.ListSecretVariablesParams{Limit: limit, Cursor: cursor})
		})

		if err != nil {
			return nil, err
		}

		if len(items) == 0 {
			return nil, &failure{
				Code: "not_found", Message: "No published variable that you can read refers to this secret.",
				exit: exitMissing,
			}
		}

		for _, item := range items {
			add(item.value.ID)
		}
	}

	if len(names) == 0 {
		return chosen, nil
	}

	if input.scope == "" {
		return nil, usage("--scope is required for variables that are given by name.")
	}

	scope, stage, err := cli.filters(ctx, space, input.scope, input.env)

	if err != nil {
		return nil, err
	}

	items, err := all[client.Entry](func(limit *int, cursor *string) (*http.Response, error) {
		return cli.api.ListEntries(ctx, space, *scope, &client.ListEntriesParams{
			Limit: limit, Cursor: cursor, EnvironmentID: stage, Kind: new(client.EntryKindVariable),
		})
	})

	if err != nil {
		return nil, err
	}

	held := make(map[string]uuid.UUID, len(items))

	for _, item := range items {
		// Without an environment, a name means the definition for every environment.
		if entry := item.value; !entry.Deleted && (entry.EnvironmentID == nil) == (stage == nil) {
			held[entry.Path] = entry.ID
		}
	}

	for _, name := range names {
		found, ok := held[name]

		if !ok {
			return nil, &failure{
				Code: "not_found", exit: exitMissing,
				Message: fmt.Sprintf("The chosen application, group, or workspace defines no variable named %q for "+
					"%s.", name,
					first(input.env, "every environment")),
			}
		}

		add(found)
	}

	return chosen, nil
}

// foresee writes what a conversion would do to standard error, and fails if something blocks it.
func (cli *console) foresee(ctx context.Context, space uuid.UUID, plan client.ConversionPreview) error {
	routes := map[uuid.UUID]string{}

	scopes, err := cli.branches(ctx, space, false)

	if err != nil {
		return err
	}

	for _, item := range scopes {
		routes[item.value.ID] = first(item.value.Path, ".")
	}

	blocked := []map[string]string{}
	rows := make([][]string, len(plan.Items))

	for index, item := range plan.Items {
		secret := ""

		if item.Secret != nil {
			secret = first(optional(item.Secret.Name), item.Secret.ID.String())
		}

		rows[index] = []string{
			item.Name, first(routes[item.ScopeID], item.ScopeID.String()), optional(item.EnvironmentID), secret,
			affected(item),
		}
	}

	titles := []string{"VARIABLE", "SCOPE", "ENVIRONMENT ID", "SECRET", "USED BY"}

	if err := cli.table(cli.streams.Errors, titles, rows); err != nil {
		return err
	}

	for _, item := range plan.Items {
		for _, blocker := range item.Blockers {
			blocked = append(blocked, map[string]string{
				"entryId": item.EntryID.String(), "name": item.Name, "code": blocker.Code, "message": blocker.Message,
			})

			cli.note("%s: %s", item.Name, blocker.Message)
		}
	}

	for _, violation := range plan.Violations {
		if violation.Introduced {
			blocked = append(blocked, map[string]string{"code": violation.Code, "message": violation.Message})

			cli.note("%s: %s", first(optional(violation.Path), violation.Code), violation.Message)
		}
	}

	if len(blocked) != 0 {
		return &failure{
			Code: "conversion_blocked", Message: "Nothing was changed, because some variables cannot be converted.",
			Details: map[string]any{"entries": blocked}, exit: exitConflict,
		}
	}

	if plan.To == client.ConversionPlaintext {
		cli.note("These values lose their protection. Everyone who can read the configuration can read them, and the " +
			"revision keeps them permanently. A later conversion back does not remove them from it.")
	}

	return nil
}

// affected names the applications in which a definition has effect, up to a readable number.
func affected(item client.ConversionItem) string {
	const shown = 5

	var names []string

	for _, application := range item.Applications {
		if !slices.Contains(names, application.ApplicationPath) {
			names = append(names, application.ApplicationPath)
		}
	}

	if len(names) <= shown {
		return first(strings.Join(names, ", "), "no application")
	}

	return fmt.Sprintf("%s, and more (%d uses)", strings.Join(names[:shown], ", "), item.ApplicationCount)
}

func (cli *console) consent(ctx context.Context) error {
	if _, interactive := cli.terminal(); !interactive {
		return usage("Repeat the command with --yes to expose these values.")
	}

	answer, err := cli.prompt(ctx, "Type expose to continue", false)

	if err != nil {
		return err
	}

	if strings.TrimSpace(answer) != "expose" {
		return usage("Nothing was changed.")
	}

	return nil
}

func (cli *console) conclude(result record[client.Conversion]) error {
	switch item := result.value; {
	case item.Revision != nil:
		cli.note("Published revision %d. Releases that already exist are unchanged.", item.Revision.Number)
	case item.DraftID != nil:
		cli.note("Added to draft %s. Nothing changes until it is published.", item.DraftID)
	}

	kept := 0

	for _, item := range result.value.Items {
		if past := item.History; past != nil && past.RevisionCount+past.DraftCount+past.ReleaseCount != 0 {
			kept++
		}
	}

	if kept != 0 {
		cli.note("The plaintext of %d variables remains in the revisions, drafts, and releases counted below, which "+
			"cannot be changed. Rotate these credentials.", kept)
	}

	if done, err := cli.structured(result.raw); done {
		return err
	}

	rows := listing[client.ConvertedVariable]{}

	for _, item := range result.value.Items {
		rows.items = append(rows.items, record[client.ConvertedVariable]{value: item})
	}

	return present(cli, conversions, rows)
}
