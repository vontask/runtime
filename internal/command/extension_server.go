package command

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
	"github.com/vontask/runtime/internal/extension"
)

var extensionPackageView = view[client.ExtensionPackage]{
	titles: []string{"ID", "KIND", "VERSIONS", "CREATED"},
	row: func(item client.ExtensionPackage) []string {
		versions := make([]string, len(item.Versions))

		for index, version := range item.Versions {
			label := version.Version

			if string(version.State) == "removed" {
				label += " (removed)"
			}

			versions[index] = label
		}

		return []string{item.ID, string(item.Kind), strings.Join(versions, ", "), moment(item.CreatedAt)}
	},
	name: func(item client.ExtensionPackage) string { return item.ID },
}

var extensionThemeView = view[client.ExtensionTheme]{
	titles: []string{"VERSION ID", "PACKAGE", "VERSION", "NAME", "ACTIVE", "CUSTOM", "DIGEST"},
	row: func(item client.ExtensionTheme) []string {
		return []string{
			item.VersionID.String(), item.PackageID, item.Version, item.Name, fmt.Sprint(item.Active),
			fmt.Sprint(item.Custom), item.Digest,
		}
	},
	name: func(item client.ExtensionTheme) string { return item.VersionID.String() },
}

var extensionKeyView = view[client.ExtensionPublisherKey]{
	titles: []string{"ID", "PUBLISHER", "FINGERPRINT", "LABEL", "REVOKED", "CREATED"},
	row: func(item client.ExtensionPublisherKey) []string {
		return []string{
			item.ID.String(), item.Publisher, item.Fingerprint, item.Label, fmt.Sprint(item.Revoked),
			moment(item.CreatedAt),
		}
	},
	name: func(item client.ExtensionPublisherKey) string { return item.ID.String() },
}

var extensionStateView = view[client.ExtensionState]{
	titles: []string{"ENABLED", "EFFECTIVE", "SIGNATURES REQUIRED", "REVISION", "ENVIRONMENT DISABLED", "ACTIVE THEME"},
	row: func(item client.ExtensionState) []string {
		active := ""
		if item.ActiveThemeVersionID != nil {
			active = item.ActiveThemeVersionID.String()
		}

		return []string{
			fmt.Sprint(item.Enabled), fmt.Sprint(item.EffectiveEnabled), fmt.Sprint(item.SignaturesRequired),
			number(item.Revision), fmt.Sprint(item.EnvironmentDisabled), active,
		}
	},
	name: func(item client.ExtensionState) string { return number(item.Revision) },
}

func presentExtensionVersion(cli *console, item client.ExtensionPackageVersion) error {
	return presentExtension(cli, item,
		[]string{"VERSION ID", "PACKAGE", "VERSION", "KIND", "DIGEST", "STATE", "BYTES", "FILES"},
		[][]string{{
			item.VersionID.String(), item.PackageID, item.Version, string(item.Kind), item.Digest,
			string(item.State), number(item.SizeBytes), number(item.FileCount),
		}},
		item.VersionID.String(),
	)
}

func (cli *console) extensionInstall() *cobra.Command {
	var confirmUnsigned bool
	var expectedDigest string

	cmd := leaf("install <archive>", "Inspect and install a .vrpkg package on the server.", 1,
		func(ctx context.Context, arguments []string) error {
			content, err := readExtensionFile(arguments[0], extension.MaxArchiveBytes)

			if err != nil {
				return err
			}

			api, err := cli.connect()

			if err != nil {
				return err
			}

			confirm := confirmUnsigned
			inspection, err := fetch[client.ExtensionInspection](api.InspectExtensionPackageWithBody(
				ctx, &client.InspectExtensionPackageParams{ConfirmUnsigned: &confirm}, "application/octet-stream",
				bytes.NewReader(content),
			))

			if err != nil {
				return err
			}

			if expectedDigest != "" && inspection.value.Digest != expectedDigest {
				return &failure{
					Code: "digest_mismatch", Message: "The archive does not have the expected digest.",
					exit: exitConflict,
				}
			}

			if !inspection.value.Installable {
				blocker := inspection.value.Blockers[0]

				return &failure{
					Code:    "package_blocked",
					Message: "The package cannot be installed: " + blocker.Message,
					Details: map[string]any{"blockers": inspection.value.Blockers},
					exit:    exitConflict,
				}
			}

			installed, err := fetch[client.ExtensionPackageVersion](api.InstallExtensionPackageWithBody(
				ctx,
				&client.InstallExtensionPackageParams{Digest: inspection.value.Digest, ConfirmUnsigned: &confirm},
				"application/octet-stream", bytes.NewReader(content),
			))

			if err != nil {
				return err
			}

			return presentExtensionVersion(cli, installed.value)
		})

	cmd.Flags().BoolVar(&confirmUnsigned, "confirm-unsigned", false, "confirm installing an unsigned or untrusted package")
	cmd.Flags().StringVar(&expectedDigest, "digest", "", "refuse the archive unless inspection reports this digest")

	return cmd
}

func (cli *console) extensionList() *cobra.Command {
	return listed(cli, "list", "List packages installed on the server.", 0, extensionPackageView,
		func(ctx context.Context, _ []string) (pager, error) {
			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListExtensionPackages(ctx, &client.ListExtensionPackagesParams{
					Limit: (*client.Limit)(limit), Cursor: (*client.Cursor)(cursor),
				})
			}, nil
		})
}

func (cli *console) extensionShow() *cobra.Command {
	return shown(cli, "show <package-id>", "Show one installed package and its versions.", 1, extensionPackageView,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return api.GetExtensionPackage(ctx, client.ExtensionPackageID(arguments[0]))
		})
}

func (cli *console) extensionRemove() *cobra.Command {
	var deleteStorage bool

	cmd := leaf("remove <package-id> <version>", "Remove an installed package version.", 2,
		func(ctx context.Context, arguments []string) error {
			api, err := cli.connect()

			if err != nil {
				return err
			}

			return discard(api.RemoveExtensionPackageVersion(
				ctx, client.ExtensionPackageID(arguments[0]), arguments[1],
				&client.RemoveExtensionPackageVersionParams{DeleteStorage: &deleteStorage},
			))
		})

	cmd.Flags().BoolVar(&deleteStorage, "delete-storage", false, "also delete storage that no remaining activation uses")

	return cmd
}

func (cli *console) extensionPublisherKeys() *cobra.Command {
	list := listed(cli, "list", "List trusted publisher keys.", 0, extensionKeyView,
		func(ctx context.Context, _ []string) (pager, error) {
			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListExtensionPublisherKeys(ctx, &client.ListExtensionPublisherKeysParams{
					Limit: (*client.Limit)(limit), Cursor: (*client.Cursor)(cursor),
				})
			}, nil
		})

	var keyFile string
	var label string

	add := leaf("add <publisher>", "Trust an Ed25519 public key for a publisher.", 1,
		func(ctx context.Context, arguments []string) error {
			if keyFile == "" {
				return usage("--public-key-file is required.")
			}

			content, err := readExtensionFile(keyFile, extensionKeyLimit)

			if err != nil {
				return err
			}

			api, err := cli.connect()

			if err != nil {
				return err
			}

			body := client.ExtensionPublisherKeyCreate{Publisher: arguments[0], PublicKey: string(content)}

			if label != "" {
				body.Label = &label
			}

			key, err := fetch[client.ExtensionPublisherKey](api.AddExtensionPublisherKey(ctx, body))

			if err != nil {
				return err
			}

			return show(cli, extensionKeyView, key)
		})

	add.Flags().StringVar(&keyFile, "public-key-file", "", "file holding the PKIX PEM or base64 public key")
	add.Flags().StringVar(&label, "label", "", "a label for the key")

	remove := removal("remove <key-id>", "Revoke a trusted publisher key.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			found, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return api.RemoveExtensionPublisherKey(ctx, found)
		})

	return group("publisher-keys", "Manage trusted publisher keys.", list, add, remove)
}

func (cli *console) extensionThemes() *cobra.Command {
	list := listed(cli, "list", "List installed theme versions.", 0, extensionThemeView,
		func(ctx context.Context, _ []string) (pager, error) {
			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListExtensionThemes(ctx, &client.ListExtensionThemesParams{
					Limit: (*client.Limit)(limit), Cursor: (*client.Cursor)(cursor),
				})
			}, nil
		})

	var activateRevision int64

	activate := shown(cli, "activate <version-id>", "Activate a theme version for the installation.", 1,
		extensionThemeView,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			found, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			revision := activateRevision

			if revision < 0 {
				state, err := fetch[client.ExtensionState](api.GetExtensionState(ctx))

				if err != nil {
					return nil, err
				}

				revision = state.value.Revision
			}

			return api.ActivateExtensionTheme(ctx, found, client.ExtensionThemeActivate{Revision: revision})
		})

	activate.Flags().Int64Var(&activateRevision, "revision", -1, "the settings revision read earlier (default the current one)")

	var deactivateRevision int64

	deactivate := shown(cli, "deactivate", "Deactivate the active theme.", 0, extensionStateView,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			revision := deactivateRevision

			if revision < 0 {
				state, err := fetch[client.ExtensionState](api.GetExtensionState(ctx))

				if err != nil {
					return nil, err
				}

				revision = state.value.Revision
			}

			return api.DeactivateExtensionTheme(ctx, &client.DeactivateExtensionThemeParams{Revision: revision})
		})

	deactivate.Flags().Int64Var(&deactivateRevision, "revision", -1, "the settings revision read earlier (default the current one)")

	var exportPath string

	export := leaf("export <version-id>", "Export an installed theme version as a .vrpkg archive.", 1,
		func(ctx context.Context, arguments []string) error {
			found, err := identifier(arguments[0])

			if err != nil {
				return err
			}

			api, err := cli.connect()

			if err != nil {
				return err
			}

			response, err := api.ExportExtensionTheme(ctx, found)

			if err != nil {
				return err
			}

			content, err := receive(response, err)

			if err != nil {
				return err
			}

			target := exportPath

			if target == "" {
				target = found.String() + ".vrpkg"

				if _, parameters, err := mime.ParseMediaType(response.Header.Get("Content-Disposition")); err == nil {
					if filename := parameters["filename"]; filename != "" {
						target = filename
					}
				}
			}

			if target == "-" {
				_, err := cli.streams.Output.Write(content)

				return err
			}

			return saveWhole(target, func(writer io.Writer) error {
				_, err := writer.Write(content)

				return err
			})
		})

	export.Flags().StringVarP(&exportPath, "file", "f", "", "file to create, - for standard output")

	var tokensFile string

	custom := shown(cli, "custom <css-file>", "Create a new version of local/custom-theme.", 1, extensionThemeView,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			css, err := readExtensionFile(arguments[0], 1_000_000)

			if err != nil {
				return nil, err
			}

			text := string(css)
			body := client.ExtensionCustomTheme{CSS: &text}

			if tokensFile != "" {
				encoded, err := os.ReadFile(tokensFile)

				if err != nil {
					return nil, usage("Could not read " + tokensFile + ": " + err.Error())
				}

				var tokens struct {
					Light *map[string]string `json:"light"`
					Dark  *map[string]string `json:"dark"`
				}

				if err := json.Unmarshal(encoded, &tokens); err != nil {
					return nil, usage("The tokens file is not valid JSON with light and dark token maps.")
				}

				body.Light, body.Dark = tokens.Light, tokens.Dark
			}

			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return api.CreateCustomTheme(ctx, body)
		})

	custom.Flags().StringVar(&tokensFile, "tokens", "", "JSON file with light and dark token maps")

	return group("themes", "List, activate, deactivate, export, and customise themes.",
		list, activate, deactivate, export, custom)
}

func (cli *console) extensionState() (*cobra.Command, *cobra.Command, *cobra.Command) {
	status := shown(cli, "status", "Show whether plugins and themes are enabled and which theme is active.", 0,
		extensionStateView,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return api.GetExtensionState(ctx)
		})

	change := func(use, short string, enabled bool) *cobra.Command {
		return shown(cli, use, short, 0, extensionStateView,
			func(ctx context.Context, _ []string) (*http.Response, error) {
				api, err := cli.connect()

				if err != nil {
					return nil, err
				}

				state, err := fetch[client.ExtensionState](api.GetExtensionState(ctx))

				if err != nil {
					return nil, err
				}

				value := enabled

				return api.SetExtensionState(ctx, client.ExtensionStatePut{
					Revision: state.value.Revision, Enabled: &value,
				})
			})
	}

	return status,
		change("enable", "Enable plugins and themes for the installation.", true),
		change("disable", "Disable plugins and themes for the installation.", false)
}
