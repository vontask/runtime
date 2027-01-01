package command

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

// codeCredentials is the refusal that lists the findings somebody has to decide about.
const codeCredentials = "credentials_detected"

var credentialFindings = view[client.CredentialFinding]{
	titles: []string{"ID", "PATH", "KEY", "LINE", "KIND", "CONFIDENCE", "CAN EXTRACT"},
	row: func(item client.CredentialFinding) []string {
		var key string

		if item.Key != nil {
			key = strings.Join(*item.Key, " > ")
		}

		extractable := fmt.Sprint(item.Extractable)

		if item.Whole {
			extractable = "as the whole file"
		}

		return []string{
			item.ID, item.Path, key, optional(item.Line), item.Kind, string(item.Confidence), extractable,
		}
	},
	name: func(item client.CredentialFinding) string { return item.ID },
}

// ruling holds the flags that decide about credentials in what a command sends.
type ruling struct {
	common string

	single []string
}

func (input *ruling) bind(cmd *cobra.Command) {
	flags := cmd.Flags()

	flags.StringVar(&input.common, "credentials", "",
		"what to do with every credential found: extract stores it as a secret, allow keeps it readable")
	flags.StringArrayVar(&input.single, "credential", nil,
		"decision about one finding as id=extract or id=allow, repeatable")
}

// decisions returns nil when no flag was given.
func (input *ruling) decisions() (*client.CredentialDecisions, error) {
	if input.common == "" && len(input.single) == 0 {
		return nil, nil
	}

	var body client.CredentialDecisions

	if input.common != "" {
		action := client.CredentialAction(input.common)

		if !action.Valid() {
			return nil, usage("--credentials takes extract or allow.")
		}

		body.All = &action
	}

	findings := make([]client.CredentialDecision, len(input.single))

	for index, decision := range input.single {
		id, action, _ := strings.Cut(decision, "=")

		findings[index] = client.CredentialDecision{ID: id, Action: client.CredentialAction(action)}

		if id == "" || !findings[index].Action.Valid() {
			return nil, usage("--credential takes id=extract or id=allow.")
		}
	}

	if len(findings) > 0 {
		body.Findings = &findings
	}

	return &body, nil
}

// submitted is shown for a request whose content the server examines. What it found goes to standard error.
func submitted[T any](
	cli *console, use, short string, count int, shape view[T], report func(T) *client.CredentialReport, send request,
) *cobra.Command {
	return leaf(use, short, count, func(ctx context.Context, arguments []string) error {
		item, err := fetch[T](send(ctx, arguments))

		if err != nil {
			return err
		}

		if err := show(cli, shape, item); err != nil {
			return err
		}

		cli.disclose(report(item.value))

		return nil
	})
}

// disclose says what became of credentials without repeating any value.
func (cli *console) disclose(report *client.CredentialReport) {
	if report == nil {
		return
	}

	for _, extraction := range report.Extracted {
		cli.note("Stored a credential as secret %s, %s.", extraction.Name, extraction.SecretID)
	}

	for _, finding := range report.Warnings {
		cli.note("Possible %s credential in %s. It stays readable.", finding.Kind, locate(finding))
	}
}

func locate(finding client.CredentialFinding) string {
	place := finding.Path

	if finding.Key != nil {
		place += " at " + strings.Join(*finding.Key, " > ")
	}

	if finding.Line != nil {
		place += fmt.Sprintf(" on line %d", *finding.Line)
	}

	return place
}

// tabulate writes findings for people.
func (cli *console) tabulate(output io.Writer, findings []client.CredentialFinding) error {
	rows := make([][]string, len(findings))

	for index, finding := range findings {
		rows[index] = credentialFindings.row(finding)
	}

	return cli.table(output, credentialFindings.titles, rows)
}

// undecided returns the findings that a refusal lists.
func (fault *failure) undecided() []client.CredentialFinding {
	var findings []client.CredentialFinding

	if fault.Code != codeCredentials {
		return nil
	}

	content, err := json.Marshal(fault.Details["findings"])

	if err != nil || json.Unmarshal(content, &findings) != nil {
		return nil
	}

	return findings
}

func (cli *console) draftCredentials() *cobra.Command {
	var input ruling

	cmd := submitted(
		cli, "credentials <draft> <change-id>", "Decide about credentials in a drafted change.", 2, changes,
		func(item client.Change) *client.CredentialReport { return item.Credentials },
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			change, err := identifier(arguments[1])

			if err != nil {
				return nil, err
			}

			chosen, err := input.decisions()

			if err != nil {
				return nil, err
			}

			if chosen == nil {
				chosen = &client.CredentialDecisions{}
			}

			api, space, found, err := cli.selection(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.DecideChangeCredentials(ctx, space, found, change, *chosen)
		},
	)

	cmd.Long = "Decide about credentials in a drafted change. Without a decision, the command lists what was found."
	cmd.Example = "  runtime draft credentials \"Raise limits\" " +
		"01988a5e-7c1d-7f7e-9d0a-0d0f3a6b1c22 --credentials extract"

	input.bind(cmd)

	return cmd
}

type assetLookup func(context.Context, string) (*client.Client, uuid.UUID, uuid.UUID, error)

func (cli *console) assetFindings(named assetLookup) *cobra.Command {
	return leaf("findings <asset> <version>", "List credentials found in a version.", 2,
		func(ctx context.Context, arguments []string) error {
			number, err := ordinal(arguments[1])

			if err != nil {
				return err
			}

			api, space, found, err := named(ctx, arguments[0])

			if err != nil {
				return err
			}

			version, err := findVersion(ctx, api, space, found, number)

			if err != nil {
				return err
			}

			if version.value.Partial != nil && *version.value.Partial {
				cli.note("Part of the content could not be examined.")
			}

			result := listing[client.CredentialFinding]{}

			if version.value.Findings != nil {
				for _, finding := range *version.value.Findings {
					content, err := encode(finding)

					if err != nil {
						return err
					}

					result.items = append(result.items, record[client.CredentialFinding]{value: finding, raw: content})
				}
			}

			return present(cli, credentialFindings, result)
		})
}

func (cli *console) assetAllow(named assetLookup) *cobra.Command {
	var every bool
	var selected []string

	cmd := shown(cli, "allow <asset> <version>", "Allow credentials found in a version.", 2, assetVersions,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			number, err := ordinal(arguments[1])

			if err != nil {
				return nil, err
			}

			if every == (len(selected) > 0) {
				return nil, usage("Use either --all or --finding.")
			}

			var body client.CredentialDecisions

			action := client.CredentialAllow

			if every {
				body.All = &action
			} else {
				findings := make([]client.CredentialDecision, len(selected))

				for index, id := range selected {
					findings[index] = client.CredentialDecision{ID: id, Action: action}
				}

				body.Findings = &findings
			}

			api, space, found, err := named(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.AllowAssetCredentials(ctx, space, found, number, body)
		})

	cmd.Long = "Allow credentials found in a version, so that it can be published. " +
		"Everyone who may read the asset can\n" +
		"read them. To keep them secret instead, remove them from the file and upload it again."

	cmd.Flags().BoolVar(&every, "all", false, "allow every finding")
	cmd.Flags().StringArrayVar(&selected, "finding", nil, "ID of a finding to allow, repeatable")

	return cmd
}

// awaitExamination follows the server while it looks for credentials in a version.
func (cli *console) awaitExamination(
	ctx context.Context, space uuid.UUID, version record[client.AssetVersion],
) (record[client.AssetVersion], error) {
	current := version

	if !unexamined(version.value) {
		return version, nil
	}

	cli.note("The server is examining version %d for credentials.", version.value.Version)

	err := cli.poll(ctx, func() error {
		found, err := findVersion(ctx, cli.api, space, version.value.AssetID, version.value.Version)

		if err != nil {
			return err
		}

		current = found

		if unexamined(found.value) {
			return errUnfinished
		}

		return nil
	})

	return current, err
}

func unexamined(version client.AssetVersion) bool {
	failed := version.Verification != nil && *version.Verification == client.AssetVerificationFailed

	return !failed && version.Examination != nil && *version.Examination == client.AssetExaminationPending
}

// withhold explains why a version cannot be published yet.
func (cli *console) withhold(version client.AssetVersion) error {
	message := fmt.Sprintf(
		"Version %d seems to hold credentials and cannot be published until somebody allows them.", version.Version,
	)

	fault := &failure{Code: codeCredentials, Message: message, exit: exitFailed}

	if version.Findings != nil {
		fault.Details = map[string]any{"findings": *version.Findings}
	}

	return fault
}
