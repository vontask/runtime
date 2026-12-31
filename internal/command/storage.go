package command

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var depots = view[client.StorageProfile]{
	titles: []string{"NAME", "STATE", "LOCATION", "PURPOSES", "OBJECTS", "TEST"},
	row: func(item client.StorageProfile) []string {
		location := item.Location

		if location == nil {
			location = item.Recorded
		}

		return []string{
			item.Name, string(item.State), address(location), listUses(item.Uses), countObjects(item.Uses),
			judgeUses(item.Uses),
		}
	},
	name: func(item client.StorageProfile) string { return item.Name },
}

var trials = view[client.StorageCheck]{
	titles: []string{"PROFILE", "PURPOSE", "TEST", "RESULT", "MESSAGE"},
	name:   func(item client.StorageCheck) string { return item.Profile + "/" + string(item.Purpose) },
}

// address shows where a profile is, in one word.
func address(location *client.StorageLocation) string {
	if location == nil {
		return ""
	}

	if location.Directory != nil {
		return *location.Directory
	}

	return strings.Trim(optional(location.Endpoint)+"/"+optional(location.Bucket)+"/"+optional(location.Prefix), "/")
}

// listUses marks the purposes whose new objects go elsewhere.
func listUses(uses []client.StorageUse) string {
	names := make([]string, len(uses))

	for index, use := range uses {
		names[index] = string(use.Purpose)

		if !use.Assigned {
			names[index] += " (existing only)"
		}
	}

	return strings.Join(names, ", ")
}

func countObjects(uses []client.StorageUse) string {
	var total int64

	for _, use := range uses {
		if use.Objects != nil {
			total += *use.Objects
		}
	}

	return number(total)
}

func judgeUses(uses []client.StorageUse) string {
	verdict := ""

	for _, use := range uses {
		if use.Passed == nil {
			continue
		}

		if !*use.Passed {
			return "failed"
		}

		verdict = "passed"
	}

	return verdict
}

func (cli *console) storage() *cobra.Command {
	list := listed(cli, "list", "List storage profiles, where they are, and what they hold.", 0, depots,
		func(ctx context.Context, _ []string) (pager, error) {
			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return func(*int, *string) (*http.Response, error) {
				return api.ListStorageProfiles(ctx)
			}, nil
		})

	accept := removal("accept <profile>", "Accept a profile's new location after comparing every recorded object.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return api.AcceptStorageProfile(ctx, arguments[0])
		})

	accept.Annotations = map[string]string{annotationWatch: "true"}

	return group("storage", "Manage the storage of large files.", list, cli.checkStorage(), accept)
}

func (cli *console) checkStorage() *cobra.Command {
	const summary = "Test what the storage profiles can do, and print the CORS rule for direct uploads."

	check := leaf("check [profile]", summary, 0, func(ctx context.Context, arguments []string) error {
		var body client.StorageCheckRequest

		if len(arguments) == 1 {
			body.Profile = &arguments[0]
		}

		api, err := cli.connect()

		if err != nil {
			return err
		}

		result, err := collect[client.StorageCheck](0, func(*int, *string) (*http.Response, error) {
			return api.CheckStorage(ctx, body)
		})

		if err != nil {
			return err
		}

		if err := cli.listSteps(result); err != nil {
			return err
		}

		for _, item := range result.items {
			for _, step := range item.value.Steps {
				if step.Outcome == client.StorageStepOutcomeFailed {
					return &failure{Code: "storage_failed", Message: "A storage test failed.", exit: exitFailed}
				}
			}
		}

		return nil
	})

	check.Annotations = map[string]string{annotationWatch: "true"}

	check.Args = func(cmd *cobra.Command, arguments []string) error {
		if len(arguments) > 1 {
			return usage("usage: " + cmd.UseLine())
		}

		return nil
	}

	return check
}

// listSteps prints a row for every test, and what no row can show below the table.
func (cli *console) listSteps(result listing[client.StorageCheck]) error {
	if cli.flags.format != formatTable {
		return present(cli, trials, result)
	}

	var rows [][]string

	for _, item := range result.items {
		for _, step := range item.value.Steps {
			rows = append(rows, []string{
				item.value.Profile, string(item.value.Purpose), step.Name, string(step.Outcome), optional(step.Message),
			})
		}
	}

	if err := cli.table(cli.streams.Output, trials.titles, rows); err != nil {
		return err
	}

	for _, item := range result.items {
		if err := cli.printRule(item.value); err != nil {
			return err
		}
	}

	return nil
}

func (cli *console) printRule(item client.StorageCheck) error {
	if item.UnknownObjects != nil && *item.UnknownObjects > 0 {
		cli.note(
			"%s holds %d objects for %s that the database does not know. Nothing deletes them.", item.Profile,
			*item.UnknownObjects, item.Purpose,
		)
	}

	if item.CorsRule == nil {
		return nil
	}

	rule := item.CorsRule

	// These are the names that S3 and most other stores use for the rule.
	content, err := json.MarshalIndent(map[string]any{
		"CORSRules": []map[string]any{{
			"AllowedOrigins": rule.AllowedOrigins, "AllowedMethods": rule.AllowedMethods,
			"AllowedHeaders": rule.AllowedHeaders, "MaxAgeSeconds": rule.MaxAgeSeconds,
		}},
	}, "", "  ")

	if err != nil {
		return fmt.Errorf("format the CORS rule: %w", err)
	}

	_, err = fmt.Fprintf(
		cli.streams.Output, "\nThe bucket of %s needs this CORS rule for direct uploads of %s:\n%s\n",
		printable(item.Profile), item.Purpose, content,
	)

	return err
}
