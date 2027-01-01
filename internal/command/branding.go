package command

import (
	"bytes"
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var brandings = view[client.Branding]{
	titles: []string{
		"REVISION", "APPLICATION NAME", "SHORT NAME", "ACCENT LIGHT", "ACCENT DARK", "SUPPORT URL",
		"SUPPORT LABEL", "SIGN-IN MESSAGE", "IMAGES",
	},
	row: func(item client.Branding) []string {
		return []string{
			number(item.Revision), optional(item.ApplicationName), optional(item.ShortName), optional(item.AccentLight),
			optional(item.AccentDark), optional(item.SupportURL), optional(item.SupportLabel),
			optional(item.SignInMessage), describeBrandingImages(item),
		}
	},
	name: func(item client.Branding) string { return number(item.Revision) },
}

func describeBrandingImages(item client.Branding) string {
	images := []struct {
		kind  string
		image *client.BrandingImage
	}{
		{"logoLight", item.LogoLight},
		{"logoDark", item.LogoDark},
		{"mark", item.Mark},
		{"favicon", item.Favicon},
	}

	described := make([]string, 0, len(images))

	for _, entry := range images {
		if entry.image != nil {
			described = append(described, entry.kind+":"+entry.image.Digest[:12])
		}
	}

	return strings.Join(described, ", ")
}

var brandingKinds = []string{"logoLight", "logoDark", "mark", "favicon"}

func (cli *console) branding() *cobra.Command {
	get := shown(cli, "get", "Show the installation's branding.", 0, brandings,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return api.GetBranding(ctx)
		})

	return group("branding", "Manage the identity that the installation shows to everyone.", get,
		cli.setBranding(), cli.uploadBrandingImage(), cli.removeBrandingImage(), cli.resetBranding(), cli.imageBranding())
}

func (cli *console) setBranding() *cobra.Command {
	var applicationName, shortName, accentLight, accentDark, supportURL, supportLabel, signInMessage string
	var cmd *cobra.Command

	cmd = leaf("set", "Change the branding fields that are named and keep the others.", 0,
		func(ctx context.Context, _ []string) error {
			api, err := cli.connect()

			if err != nil {
				return err
			}

			current, err := fetch[client.Branding](api.GetBranding(ctx))

			if err != nil {
				return err
			}

			known := current.value

			body := client.BrandingPut{
				Revision: known.Revision, ApplicationName: known.ApplicationName, ShortName: known.ShortName,
				AccentLight: known.AccentLight, AccentDark: known.AccentDark, SupportURL: known.SupportURL,
				SupportLabel: known.SupportLabel, SignInMessage: known.SignInMessage,
			}

			fields := map[string]**string{
				"application-name": &body.ApplicationName, "short-name": &body.ShortName,
				"accent-light": &body.AccentLight, "accent-dark": &body.AccentDark, "support-url": &body.SupportURL,
				"support-label": &body.SupportLabel, "sign-in-message": &body.SignInMessage,
			}
			values := map[string]string{
				"application-name": applicationName, "short-name": shortName, "accent-light": accentLight,
				"accent-dark": accentDark, "support-url": supportURL, "support-label": supportLabel,
				"sign-in-message": signInMessage,
			}

			for name, target := range fields {
				if !cmd.Flags().Changed(name) {
					continue
				}

				value := values[name]

				if value == "" {
					*target = nil

					continue
				}

				*target = &value
			}

			changed, err := fetch[client.Branding](api.SetBranding(ctx, body))

			if err != nil {
				return err
			}

			return show(cli, brandings, changed)
		})

	flags := cmd.Flags()

	flags.StringVar(&applicationName, "application-name", "", "name shown in the shell, sign-in, and setup pages")
	flags.StringVar(&shortName, "short-name", "", "short name for tight spaces")
	flags.StringVar(&accentLight, "accent-light", "", "accent colour for the light theme, such as #007fff")
	flags.StringVar(&accentDark, "accent-dark", "", "accent colour for the dark theme, such as #007fff")
	flags.StringVar(&supportURL, "support-url", "", "HTTP or HTTPS address for support")
	flags.StringVar(&supportLabel, "support-label", "", "text of the support link")
	flags.StringVar(&signInMessage, "sign-in-message", "", "plain text shown on the sign-in page")

	cmd.Example = "  runtime branding set --application-name \"Acme Cloud\" --accent-light '#0055cc'\n" +
		"  runtime branding set --support-url https://support.example.com --support-label \"Contact support\""

	return cmd
}

func (cli *console) uploadBrandingImage() *cobra.Command {
	return leaf("upload <kind> <file>", "Upload or replace a branding image.", 2,
		func(ctx context.Context, arguments []string) error {
			kind := arguments[0]

			if !slices.Contains(brandingKinds, kind) {
				return usage("The kind must be logoLight, logoDark, mark, or favicon.")
			}

			content, err := cli.source(arguments[1])

			if err != nil {
				return err
			}

			api, err := cli.connect()

			if err != nil {
				return err
			}

			updated, err := fetch[client.Branding](api.UploadBrandingImageWithBody(
				ctx, client.BrandingImageKind(kind), "application/octet-stream", bytes.NewReader(content),
			))

			if err != nil {
				return err
			}

			return show(cli, brandings, updated)
		})
}

func (cli *console) removeBrandingImage() *cobra.Command {
	return leaf("remove <kind>", "Remove a branding image and return to the product default.", 1,
		func(ctx context.Context, arguments []string) error {
			kind := arguments[0]

			if !slices.Contains(brandingKinds, kind) {
				return usage("The kind must be logoLight, logoDark, mark, or favicon.")
			}

			api, err := cli.connect()

			if err != nil {
				return err
			}

			updated, err := fetch[client.Branding](api.RemoveBrandingImage(ctx, client.BrandingImageKind(kind)))

			if err != nil {
				return err
			}

			return show(cli, brandings, updated)
		})
}

func (cli *console) resetBranding() *cobra.Command {
	return shown(cli, "reset", "Restore the product's default identity and remove every branding image.", 0, brandings,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return api.ResetBranding(ctx)
		})
}

func (cli *console) imageBranding() *cobra.Command {
	var path string

	cmd := leaf("download <digest>", "Download a branding image by its digest.", 1,
		func(ctx context.Context, arguments []string) error {
			api, err := cli.connect()

			if err != nil {
				return err
			}

			return cli.saveStream(path, func() (*http.Response, error) {
				return api.GetBrandingImage(ctx, arguments[0])
			})
		})

	cmd.Flags().StringVar(&path, "file", "", "new file to write (default standard output)")

	return cmd
}
