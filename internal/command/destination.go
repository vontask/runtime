package command

import (
	"context"
	"net/http"
	"path"
	"strconv"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var destinations = view[client.Destination]{
	titles: []string{"ID", "NAME", "KIND", "FORMAT", "URL", "BUCKET", "STATE", "PENDING", "DELIVERED THROUGH", "FAILING", "PROBLEM", "STATUS"},
	row: func(item client.Destination) []string {
		return []string{
			item.ID.String(), item.Name, string(item.Kind), string(item.Format), optional(item.URL), bucketOf(item),
			string(item.State),
			number(item.PendingRecords), optional(item.DeliveredThrough), elapsed(item.FailingSince), optional(item.Code),
			optional(item.Status),
		}
	},
	name: func(item client.Destination) string { return item.ID.String() },
}

func bucketOf(item client.Destination) string {
	if item.Storage == nil {
		return ""
	}

	return path.Join(item.Storage.Bucket, optional(item.Storage.Prefix))
}

// destinationSend is a request about one destination of a workspace, or of the installation without one.
type destinationSend func(ctx context.Context, api *client.Client, space, found uuid.UUID) (*http.Response, error)

func (cli *console) auditDestinations() *cobra.Command {
	var installation bool

	list := listed(cli, "list", "List where audit records are delivered.", 0, destinations,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.ledgerSpace(ctx, installation)

			if err != nil {
				return nil, err
			}

			return func(*int, *string) (*http.Response, error) {
				if installation {
					return api.ListInstallationDestinations(ctx)
				}

				return api.ListDestinations(ctx, space)
			}, nil
		})

	// chosen resolves the ID argument of the commands that act on one destination.
	chosen := func(send destinationSend) request {
		return func(ctx context.Context, arguments []string) (*http.Response, error) {
			found, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.ledgerSpace(ctx, installation)

			if err != nil {
				return nil, err
			}

			return send(ctx, api, space, found)
		}
	}

	get := shown(cli, "get <destination-id>", "Show a destination and the state of its delivery.", 1, destinations,
		chosen(func(ctx context.Context, api *client.Client, space, found uuid.UUID) (*http.Response, error) {
			if installation {
				return api.GetInstallationDestination(ctx, found)
			}

			return api.GetDestination(ctx, space, found)
		}))

	remove := removal("delete <destination-id>", "Stop delivering to a destination and forget it.", 1,
		chosen(func(ctx context.Context, api *client.Client, space, found uuid.UUID) (*http.Response, error) {
			if installation {
				return api.DeleteInstallationDestination(ctx, found)
			}

			return api.DeleteDestination(ctx, space, found)
		}))

	create := cli.destinationCreate(&installation)
	update := cli.destinationUpdate(&installation, chosen)

	for _, cmd := range []*cobra.Command{list, get, create, update, remove} {
		bindInstallation(cmd, &installation)
	}

	return group("destination", "Manage where audit records are delivered.", list, get, create, update, remove)
}

func (cli *console) destinationCreate(installation *bool) *cobra.Command {
	var address, secret, format, prefix, mode string
	var storage client.DestinationStorage
	var disabled, styled bool
	var days int

	var cmd *cobra.Command

	cmd = shown(cli, "create <name>", "Deliver sealed audit records to an HTTPS endpoint or an S3 bucket.", 1, destinations,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			if address == "" {
				return nil, usage("--url is required.")
			}

			body := client.DestinationCreate{Name: arguments[0], URL: address}

			if disabled {
				body.Enabled = new(false)
			}

			if format != "" {
				body.Format = new(client.DestinationFormat(format))
			}

			if storage.Bucket != "" {
				if storage.Region == "" || storage.AccessKeyID == "" {
					return nil, usage("A bucket needs --region and --access-key-id.")
				}

				described := storage
				described.Prefix = changed(cmd, "prefix", &prefix)
				described.PathStyle = changed(cmd, "path-style", &styled)
				described.LockDays = changed(cmd, "lock-days", &days)

				if mode != "" {
					described.LockMode = new(client.DestinationStorageLockMode(mode))
				}

				body.Kind = new(client.DestinationCreateKindS3)
				body.Storage = &described
			}

			if secret != "" {
				credential, err := cli.payload(ctx, secret)

				if err != nil {
					return nil, err
				}

				body.Credential = &credential
			}

			api, space, err := cli.ledgerSpace(ctx, *installation)

			if err != nil {
				return nil, err
			}

			if *installation {
				return api.CreateInstallationDestination(ctx, body)
			}

			return api.CreateDestination(ctx, space, body)
		})

	cmd.Flags().StringVar(&address, "url", "", "HTTPS address of the endpoint, or of the storage that holds the bucket")
	cmd.Flags().StringVar(&format, "format", "", "ndjson, splunk_hec, or ecs")
	cmd.Flags().StringVar(&storage.Bucket, "bucket", "", "write compressed objects to this S3 bucket")
	cmd.Flags().StringVar(&storage.Region, "region", "", "region of the bucket")
	cmd.Flags().StringVar(&storage.AccessKeyID, "access-key-id", "", "access key of the bucket")
	cmd.Flags().StringVar(&prefix, "prefix", "", "path in the bucket below which objects are written")
	cmd.Flags().BoolVar(&styled, "path-style", false, "address the bucket in the path")
	cmd.Flags().IntVar(&days, "lock-days", 0, "ask object lock to keep every object this many days")
	cmd.Flags().StringVar(&mode, "lock-mode", "", "governance or compliance")
	cmd.Flags().BoolVar(&disabled, "disabled", false, "store it without delivering yet")
	bindCredential(cmd, &secret)

	cmd.Example = "  runtime audit destination create siem --url https://logs.example.com/runtime --credential-file - < token.txt\n" +
		"  runtime audit destination create archive --url https://s3.eu-west-1.amazonaws.com --bucket audit-archive \\\n" +
		"    --region eu-west-1 --access-key-id AKIAEXAMPLE --credential-file - < secret.txt"

	return cmd
}

func bindCredential(cmd *cobra.Command, target *string) {
	cmd.Flags().StringVar(target, "credential-file", "", "file holding a token or secret access key, - for standard input")
}

func (cli *console) destinationUpdate(
	installation *bool,
	chosen func(send destinationSend) request,
) *cobra.Command {
	var name, path, key string
	var enabled, bare bool

	var cmd *cobra.Command

	cmd = shown(cli, "update <destination-id>", "Rename, enable, or disable a destination, or replace its credential.",
		1, destinations,
		chosen(func(ctx context.Context, api *client.Client, space, found uuid.UUID) (*http.Response, error) {
			body := client.DestinationUpdate{
				Name: changed(cmd, "name", &name), Enabled: changed(cmd, "enabled", &enabled),
				AccessKeyID: changed(cmd, "access-key-id", &key),
			}

			switch {
			case bare && path != "":
				return nil, usage("Give either --credential-file or --no-credential.")
			case bare:
				body.Credential = new("")
			case path != "":
				credential, err := cli.payload(ctx, path)

				if err != nil {
					return nil, err
				}

				body.Credential = &credential
			}

			if body.Name == nil && body.Enabled == nil && body.Credential == nil && body.AccessKeyID == nil {
				return nil, usage("Give at least one property to change.")
			}

			if *installation {
				return api.UpdateInstallationDestination(ctx, found, body)
			}

			return api.UpdateDestination(ctx, space, found, body)
		}))

	cmd.Flags().StringVar(&name, "name", "", "new name")
	cmd.Flags().BoolVar(&enabled, "enabled", false, "whether it receives records, as --enabled or --enabled=false")
	cmd.Flags().BoolVar(&bare, "no-credential", false, "send requests without a credential")
	cmd.Flags().StringVar(&key, "access-key-id", "", "new access key of a bucket, with its secret in --credential-file")
	bindCredential(cmd, &path)

	return cmd
}

func (cli *console) auditRestart() *cobra.Command {
	var installation bool
	var reason, code string
	var sequence int64

	cmd := removal("restart", "Accept a reviewed break and continue the audit log in a new segment.", 0,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			if reason == "" || code == "" || sequence < 0 {
				return nil, usage("--reason, --code, and --sequence are required. Take the last two from audit verify.")
			}

			body := client.AuditRestart{Reason: reason, Code: code, Sequence: sequence}
			api, space, err := cli.ledgerSpace(ctx, installation)

			if err != nil {
				return nil, err
			}

			if installation {
				return api.RestartInstallationAudits(ctx, body)
			}

			return api.RestartAudits(ctx, space, body)
		})

	// A restart reads the whole log once more.
	cmd.Annotations = map[string]string{annotationWatch: "true"}

	bindInstallation(cmd, &installation)
	cmd.Flags().StringVar(&reason, "reason", "", "why the damage is accepted, kept in every later export")
	cmd.Flags().StringVar(&code, "code", "", "code of the problem you reviewed")
	cmd.Flags().Int64Var(&sequence, "sequence", -1, "sequence of the problem you reviewed")

	return cmd
}

var masters = view[client.MasterKey]{
	titles: []string{
		"KEY ID", "STATE", "HELD", "SERVERS", "ACTIVATED", "RETIRED", "SECRET VERSIONS", "CREDENTIALS", "SIGN-IN SECRETS",
		"AUDIT CHAINS",
	},
	row: func(item client.MasterKey) []string {
		return []string{
			item.KeyID, string(item.State), strconv.FormatBool(item.Held), number(item.Replicas),
			elapsed(item.ActivatedAt), elapsed(item.RetiredAt), number(item.Usage.SecretVersions),
			number(item.Usage.Credentials), number(item.Usage.SignInSecrets), number(item.Usage.AuditChains),
		}
	},
	name: func(item client.MasterKey) string { return item.KeyID },
}

func (cli *console) masterKeys() *cobra.Command {
	var reason string
	var abandon bool

	list := listed(cli, "list", "List master keys and what still depends on each.", 0, masters,
		func(ctx context.Context, _ []string) (pager, error) {
			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return func(*int, *string) (*http.Response, error) {
				return api.ListMasterKeys(ctx)
			}, nil
		})

	activate := listed(cli, "activate <key-id>", "Encrypt and sign with another master key.", 1, masters,
		func(ctx context.Context, arguments []string) (pager, error) {
			if reason == "" {
				return nil, usage("--reason is required.")
			}

			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			body := client.MasterKeyActivation{Reason: reason}

			if abandon {
				body.Abandon = &abandon
			}

			return func(*int, *string) (*http.Response, error) {
				return api.ActivateMasterKey(ctx, arguments[0], body)
			}, nil
		})

	activate.Flags().StringVar(&reason, "reason", "", "why the key changes")
	activate.Flags().BoolVar(&abandon, "abandon", false, "give up the previous key because nobody has it any more")

	return group("master-key", "Change the key that protects the installation's stored data.", list, activate)
}
