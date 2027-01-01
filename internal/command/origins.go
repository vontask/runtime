package command

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

// ownedMark starts the reference of an import profile that belongs to a workspace. An ID follows it in the API.
const ownedMark = "workspace:"

var importSources = view[client.ImportSource]{
	titles: []string{"NAME", "ORIGIN", "REFERENCE"},
	row: func(item client.ImportSource) []string {
		return []string{item.Name, string(item.Origin), item.Reference}
	},
	name: func(item client.ImportSource) string { return item.Reference },
}

var importProfiles = view[client.ImportProfile]{
	titles: []string{"NAME", "ID", "ENDPOINT", "REGION", "BUCKET", "PREFIX", "PATH STYLE", "PASSED", "TESTED", "UPDATED"},
	row: func(item client.ImportProfile) []string {
		return []string{
			item.Name, item.ID.String(), optional(item.Endpoint), item.Region, item.Bucket, item.Prefix,
			strconv.FormatBool(item.PathStyle), optional(item.Passed), elapsed(item.TestedAt), moment(item.UpdatedAt),
		}
	},
	name: func(item client.ImportProfile) string { return item.ID.String() },
}

var importSteps = view[client.StorageStep]{
	titles: []string{"TEST", "OUTCOME", "CODE", "MESSAGE"},
	row: func(item client.StorageStep) []string {
		return []string{item.Name, string(item.Outcome), optional(item.Code), optional(item.Message)}
	},
	name: func(item client.StorageStep) string { return item.Name },
}

// importSource turns the name of an import profile, as in workspace:dvc, into the reference that the API expects.
func (cli *console) importSource(
	ctx context.Context,
	api *client.Client,
	space uuid.UUID,
	given string,
) (string, error) {
	name, owned := strings.CutPrefix(given, ownedMark)

	if !owned || uuid.Validate(name) == nil {
		return given, nil
	}

	found, err := fetch[client.ImportSourceList](api.ListImportSources(ctx, space))

	if err != nil {
		return "", err
	}

	for _, item := range found.value.Items {
		if item.Origin == client.ImportSourceWorkspace && item.Name == name {
			return item.Reference, nil
		}
	}

	return "", usage("This workspace has no import profile of that name. Use runtime import-profile sources.")
}

// importProfile finds a profile by ID or name.
func (cli *console) importProfile(
	ctx context.Context,
	reference string,
) (*client.Client, uuid.UUID, uuid.UUID, error) {
	api, space, err := cli.scoped(ctx)

	if err != nil {
		return nil, uuid.Nil, uuid.Nil, err
	}

	found, err := fetch[client.ImportProfileList](api.ListImportProfiles(ctx, space))

	if err != nil {
		return nil, uuid.Nil, uuid.Nil, err
	}

	for _, item := range found.value.Items {
		if item.ID.String() == reference || item.Name == reference {
			return api, space, item.ID, nil
		}
	}

	return nil, uuid.Nil, uuid.Nil, usage("No import profile has that ID or name. Use runtime import-profile list.")
}

func (cli *console) importProfiles() *cobra.Command {
	sources := listed(cli, "sources", "List what imports in the workspace can read.", 0, importSources,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return func(*int, *string) (*http.Response, error) {
				return api.ListImportSources(ctx, space)
			}, nil
		})

	list := listed(cli, "list", "List the import profiles of the workspace without their credentials.", 0, importProfiles,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return func(*int, *string) (*http.Response, error) {
				return api.ListImportProfiles(ctx, space)
			}, nil
		})

	get := shown(cli, "get <profile>", "Show an import profile without its credentials.", 1, importProfiles,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, id, err := cli.importProfile(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.GetImportProfile(ctx, space, id)
		})

	remove := removal("delete <profile>", "Delete an import profile that nothing needs any more.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, id, err := cli.importProfile(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.DeleteImportProfile(ctx, space, id)
		})

	return group("import-profile", "Manage the storage of other systems that the workspace imports from.",
		sources, list, get, cli.createProfile(), cli.updateProfile(), cli.testProfile(), remove)
}

// whereabouts holds the flags that say where a profile reads, and with what.
type whereabouts struct {
	name string

	endpoint string

	region string

	bucket string

	prefix string

	path bool

	identifier string

	file string
}

func (chosen *whereabouts) declare(cmd *cobra.Command) {
	flags := cmd.Flags()

	flags.StringVar(&chosen.endpoint, "endpoint", "", "http or https address of the storage, or empty for Amazon S3")
	flags.StringVar(&chosen.region, "region", "", "region of the bucket (default us-east-1)")
	flags.StringVar(&chosen.bucket, "bucket", "", "name of the bucket")
	flags.StringVar(&chosen.prefix, "prefix", "", "read only below this prefix")
	flags.BoolVar(&chosen.path, "path-style", false, "put the bucket in the path, as most self-hosted servers need")
	flags.StringVar(&chosen.identifier, "access-key-id", "", "access key ID")
}

func (cli *console) createProfile() *cobra.Command {
	var chosen whereabouts

	cmd := new(cobra.Command)

	*cmd = *shown(
		cli, "create <name>", "Add an import profile. The secret access key is read from a file or standard input.", 1,
		importProfiles, func(ctx context.Context, arguments []string) (*http.Response, error) {
			if chosen.bucket == "" || chosen.identifier == "" {
				return nil, usage("--bucket and --access-key-id are required.")
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			secret, err := cli.payload(ctx, chosen.file)

			if err != nil {
				return nil, err
			}

			return api.CreateImportProfile(ctx, space, client.ImportProfileCreate{
				Name: arguments[0], Endpoint: changed(cmd, "endpoint", &chosen.endpoint),
				Region: changed(cmd, "region", &chosen.region), Bucket: chosen.bucket,
				Prefix: changed(cmd, "prefix", &chosen.prefix), PathStyle: changed(cmd, "path-style", &chosen.path),
				AccessKeyID: &chosen.identifier, SecretAccessKey: &secret,
			})
		},
	)

	chosen.declare(cmd)

	cmd.Flags().StringVar(
		&chosen.file, "secret-key-file", "-", "file with the secret access key, or - for standard input",
	)

	return cmd
}

func (cli *console) updateProfile() *cobra.Command {
	var chosen whereabouts

	cmd := new(cobra.Command)

	*cmd = *shown(
		cli, "update <profile>", "Change an import profile. Anything but the name needs both credentials again.", 1,
		importProfiles, func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, id, err := cli.importProfile(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			body := client.ImportProfileUpdate{
				Name: changed(cmd, "name", &chosen.name), Endpoint: changed(cmd, "endpoint", &chosen.endpoint),
				Region: changed(cmd, "region", &chosen.region), Bucket: changed(cmd, "bucket", &chosen.bucket),
				Prefix: changed(cmd, "prefix", &chosen.prefix), PathStyle: changed(cmd, "path-style", &chosen.path),
				AccessKeyID: changed(cmd, "access-key-id", &chosen.identifier),
			}

			if cmd.Flags().Changed("secret-key-file") {
				secret, err := cli.payload(ctx, chosen.file)

				if err != nil {
					return nil, err
				}

				body.SecretAccessKey = &secret
			}

			return api.UpdateImportProfile(ctx, space, id, body)
		},
	)

	chosen.declare(cmd)

	cmd.Flags().StringVar(&chosen.name, "name", "", "new name")
	cmd.Flags().StringVar(&chosen.file, "secret-key-file", "", "file with the secret access key, or - for standard input")

	return cmd
}

func (cli *console) testProfile() *cobra.Command {
	cmd := leaf("test <profile>", "Test whether an import profile can list and read its storage.", 1,
		func(ctx context.Context, arguments []string) error {
			api, space, id, err := cli.importProfile(ctx, arguments[0])

			if err != nil {
				return err
			}

			result, err := fetch[client.ImportProfileTest](api.TestImportProfile(ctx, space, id))

			if err != nil {
				return err
			}

			if err := cli.showTest(result); err != nil {
				return err
			}

			if !result.value.Passed {
				return &failure{Code: "storage_failed", Message: "The import profile failed its test.", exit: exitFailed}
			}

			return nil
		})

	cmd.Annotations = map[string]string{annotationWatch: "true"}

	return cmd
}

func (cli *console) showTest(result record[client.ImportProfileTest]) error {
	if done, err := cli.structured(result.raw); done {
		return err
	}

	rows := make([][]string, len(result.value.Steps))

	for index, step := range result.value.Steps {
		rows[index] = importSteps.row(step)
	}

	return cli.table(cli.streams.Output, importSteps.titles, rows)
}
