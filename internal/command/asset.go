package command

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

const (
	// uploadFailures is how many requests in a row may fail without the server receiving anything new.
	uploadFailures = 8

	progressInterval = 5 * time.Second
)

var assets = view[client.Asset]{
	titles: []string{"NAME", "ID", "SCOPE ID", "VERSION", "SIZE", "VERIFICATION", "LABEL"},
	row: func(item client.Asset) []string {
		return []string{
			item.Name, item.ID.String(), item.ScopeID.String(), number(item.Latest.Version), number(item.Latest.Size),
			examined(item.Latest), optional(item.Latest.Label),
		}
	},
	name: func(item client.Asset) string { return item.ID.String() },
}

var assetVersions = view[client.AssetVersion]{
	titles: []string{
		"VERSION", "ASSET ID", "LABEL", "DIGEST", "SIZE", "VERIFICATION", "CREDENTIALS", "AVAILABLE", "AUTHOR",
		"SOURCE INSTANCE", "CREATED",
	},
	row: func(item client.AssetVersion) []string {
		return []string{
			number(item.Version), item.AssetID.String(), optional(item.Label), item.Digest, number(item.Size),
			examined(item), optional(item.Examination), fmt.Sprint(item.Available), item.Author.Name,
			optional(item.SourceInstanceID), moment(item.CreatedAt),
		}
	},
	name: func(item client.AssetVersion) string { return number(item.Version) },
}

// examined says how far the server has come with the digest of a version.
func examined(version client.AssetVersion) string {
	state := optional(version.Verification)

	switch {
	case version.Failure != nil:
		return state + ": " + *version.Failure
	case version.Verified != nil:
		return fmt.Sprintf("%s: %d of %d", state, *version.Verified, version.Size)
	default:
		return state
	}
}

var uploads = view[client.Upload]{
	titles: []string{"ID", "NAME", "SCOPE ID", "RECEIVED", "SIZE", "EXPIRES"},
	row: func(item client.Upload) []string {
		return []string{
			item.ID.String(), item.Name, item.ScopeID.String(), number(item.Received), number(item.Size),
			moment(item.ExpiresAt),
		}
	},
	name: func(item client.Upload) string { return item.ID.String() },
}

var contentRetentions = view[client.ContentRetention]{
	titles: []string{"RELEASE COUNT", "RELEASE DAYS", "REVISION COUNT", "REVISION DAYS", "GRACE DAYS"},
	row: func(item client.ContentRetention) []string {
		return []string{
			first(optional(item.ReleaseCount), "all"), optional(item.ReleaseDays),
			first(optional(item.RevisionCount), "all"), optional(item.RevisionDays), number(item.GraceDays),
		}
	},
	name: func(item client.ContentRetention) string { return number(item.GraceDays) },
}

var retentionPreviews = view[client.RetentionPreview]{
	titles: []string{"EXPIRING RELEASES", "UNREACHABLE VERSIONS", "DUE NOW", "BYTES"},
	row: func(item client.RetentionPreview) []string {
		return []string{
			number(item.Releases), number(item.Versions), number(item.DueVersions), number(item.Size),
		}
	},
	name: func(item client.RetentionPreview) string { return number(item.Versions) },
}

// stock resolves an asset by ID or name, optionally among those of one scope.
func (cli *console) stock(ctx context.Context, space uuid.UUID, reference string, scope *uuid.UUID) (uuid.UUID, error) {
	return lookup("asset", reference, func(limit *int, cursor *string) (*http.Response, error) {
		params := &client.ListAssetsParams{Limit: limit, Cursor: cursor, ScopeID: scope}

		return cli.api.ListAssets(ctx, space, params)
	},
		func(item client.Asset) uuid.UUID { return item.ID },
		func(item client.Asset) string { return item.Name })
}

func (cli *console) assets() *cobra.Command {
	var scope string
	var archived bool

	holder := func(ctx context.Context, space uuid.UUID) (*uuid.UUID, error) {
		found, _, err := cli.filters(ctx, space, scope, "")

		return found, err
	}

	// named resolves the asset argument shared by the commands that act on one asset.
	named := func(ctx context.Context, reference string) (*client.Client, uuid.UUID, uuid.UUID, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, uuid.Nil, uuid.Nil, err
		}

		within, err := holder(ctx, space)

		if err != nil {
			return nil, uuid.Nil, uuid.Nil, err
		}

		found, err := cli.stock(ctx, space, reference, within)

		return api, space, found, err
	}

	list := listed(cli, "list", "List assets.", 0, assets, func(ctx context.Context, _ []string) (pager, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, err
		}

		within, err := holder(ctx, space)

		if err != nil {
			return nil, err
		}

		return func(limit *int, cursor *string) (*http.Response, error) {
			params := &client.ListAssetsParams{Limit: limit, Cursor: cursor, ScopeID: within, Archived: &archived}

			return api.ListAssets(ctx, space, params)
		}, nil
	})

	list.Flags().BoolVar(&archived, "archived", false, "include archived assets")

	get := shown(cli, "get <asset>", "Show an asset.", 1, assets,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := named(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.GetAsset(ctx, space, found)
		})

	history := listed(cli, "versions <asset>", "List an asset's versions, newest first.", 1, assetVersions,
		func(ctx context.Context, arguments []string) (pager, error) {
			api, space, found, err := named(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListAssetVersions(ctx, space, found, &client.ListAssetVersionsParams{Limit: limit, Cursor: cursor})
			}, nil
		})

	archive := removal("archive <asset>", "Archive an asset. Whatever uses it keeps working.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := named(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.ArchiveAsset(ctx, space, found)
		})

	download := cli.assetDownload(named)
	upload := cli.assetUpload(&scope)
	findings, allow := cli.assetFindings(named), cli.assetAllow(named)

	for _, cmd := range []*cobra.Command{list, get, history, archive, download, upload, findings, allow} {
		cmd.Flags().StringVar(&scope, "scope", "", "application, group, or workspace that holds the asset")
	}

	return group(
		"asset", "Manage plugins, archives, and other large files.", list, get, history, upload, download, archive,
		findings, allow, cli.assetImport(),
	)
}

func (cli *console) assetDownload(
	named func(context.Context, string) (*client.Client, uuid.UUID, uuid.UUID, error),
) *cobra.Command {
	var version int
	var path string

	cmd := leaf("download <asset>", "Download one version and verify its digest.", 1,
		func(ctx context.Context, arguments []string) error {
			api, space, found, err := named(ctx, arguments[0])

			if err != nil {
				return err
			}

			item, err := fetch[client.Asset](api.GetAsset(ctx, space, found))

			if err != nil {
				return err
			}

			chosen := item.value.Latest

			if version != 0 && version != chosen.Version {
				other, err := findVersion(ctx, api, space, found, version)

				if err != nil {
					return err
				}

				chosen = other.value
			}

			body, err := cli.openAsset(ctx, api, space, chosen)

			if err != nil {
				return err
			}

			defer body.Close()

			if path == "-" {
				return verifyCopy(cli.streams.Output, body, chosen.Digest)
			}

			return saveAsset(first(path, filepath.Base(item.value.Name)), body, chosen.Digest)
		})

	cmd.Annotations = map[string]string{annotationStream: "true"}

	cmd.Flags().IntVar(&version, "version", 0, "version number (default latest)")
	cmd.Flags().StringVarP(&path, "file", "f", "", "file to create, - for standard output (default the asset's name)")

	return cmd
}

func findVersion(
	ctx context.Context, api *client.Client, space, asset uuid.UUID, version int,
) (record[client.AssetVersion], error) {
	listed, err := all[client.AssetVersion](func(limit *int, cursor *string) (*http.Response, error) {
		return api.ListAssetVersions(ctx, space, asset, &client.ListAssetVersionsParams{Limit: limit, Cursor: cursor})
	})

	if err != nil {
		return record[client.AssetVersion]{}, err
	}

	for _, item := range listed {
		if item.value.Version == version {
			return item, nil
		}
	}

	return record[client.AssetVersion]{}, &failure{
		Code: "not_found", Message: fmt.Sprintf("The asset has no version %d.", version), exit: exitMissing,
	}
}

// openAsset follows the one redirect that the contract describes, without the credential.
func (cli *console) openAsset(
	ctx context.Context, api *client.Client, space uuid.UUID, version client.AssetVersion,
) (io.ReadCloser, error) {
	response, err := api.ReadAsset(ctx, space, version.AssetID, version.Version)

	if err != nil {
		return nil, err
	}

	if response.StatusCode == http.StatusOK {
		return response.Body, nil
	}

	if response.StatusCode != http.StatusTemporaryRedirect {
		return nil, discard(response, nil)
	}

	_ = response.Body.Close()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, response.Header.Get("Location"), nil)

	if err != nil {
		return nil, errors.New("the server supplied an invalid storage address")
	}

	direct := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	stored, err := direct.Do(request)

	if err != nil {
		var fault *url.Error

		// The address grants access to the asset, so it must not reach the terminal or a log.
		if errors.As(err, &fault) {
			err = fault.Err
		}

		return nil, fmt.Errorf("reach asset storage: %w", err)
	}

	if stored.StatusCode != http.StatusOK {
		_ = stored.Body.Close()

		return nil, &failure{
			Code: "asset_storage_unavailable", Message: "Asset storage answered " + stored.Status + ".",
			exit: exitUnavailable,
		}
	}

	return stored.Body, nil
}

func verifyCopy(target io.Writer, source io.Reader, digest string) error {
	hash := sha256.New()

	if _, err := io.Copy(io.MultiWriter(target, hash), source); err != nil {
		return fmt.Errorf("download the asset: %w", err)
	}

	if hex.EncodeToString(hash.Sum(nil)) != digest {
		return errors.New("the downloaded content does not match the asset's digest")
	}

	return nil
}

// saveAsset leaves nothing under the requested name unless the whole file was verified.
func saveAsset(path string, source io.Reader, digest string) error {
	return saveWhole(path, func(target io.Writer) error {
		return verifyCopy(target, source, digest)
	})
}

// saveWhole creates the file only when write succeeds, and never replaces one.
func saveWhole(path string, write func(io.Writer) error) error {
	if err := vacant(path); err != nil {
		return err
	}

	file, err := os.CreateTemp(filepath.Dir(path), ".download-*")

	if err != nil {
		return usage(err.Error())
	}

	defer os.Remove(file.Name())

	if err := errors.Join(write(file), file.Close()); err != nil {
		return err
	}

	return os.Rename(file.Name(), path)
}

func (cli *console) assetUpload(scope *string) *cobra.Command {
	var name, label string
	var detached bool

	cmd := leaf("upload <file>", "Upload a file as the next version of an asset.", 1,
		func(ctx context.Context, arguments []string) error {
			if *scope == "" {
				return usage("--scope is required.")
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			file, err := os.Open(arguments[0])

			if err != nil {
				return usage(err.Error())
			}

			defer file.Close()

			body := client.UploadCreate{Name: first(name, filepath.Base(arguments[0]))}

			if label != "" {
				body.Label = &label
			}

			if body.ScopeID, err = cli.scope(ctx, space, *scope); err != nil {
				return err
			}

			hash := sha256.New()

			if body.Size, err = io.Copy(hash, file); err != nil {
				return usage("Could not read the input: " + err.Error())
			}

			body.Digest = hex.EncodeToString(hash.Sum(nil))

			started, err := fetch[client.Upload](api.CreateUpload(ctx, space, body))

			if err != nil {
				return err
			}

			if started.value.Received > 0 {
				cli.note("Resuming upload %s after %d bytes.", started.value.ID, started.value.Received)
			}

			version, err := cli.publishUpload(ctx, space, started.value, file)

			if err != nil {
				return err
			}

			if state := version.value.Verification; !detached && state != nil && *state == client.AssetVerificationDeclared {
				version, err = cli.awaitVerification(ctx, space, started.value.ID, version.value)
			}

			if err == nil && !detached {
				version, err = cli.awaitExamination(ctx, space, version)
			}

			if err != nil {
				return err
			}

			if err := show(cli, assetVersions, version); err != nil {
				return err
			}

			if state := version.value.Verification; state != nil && *state == client.AssetVerificationFailed {
				return unusable(version.value)
			}

			if state := version.value.Examination; state != nil && *state == client.AssetExaminationHeld {
				return cli.withhold(version.value)
			}

			return nil
		})

	cmd.Annotations = map[string]string{annotationStream: "true"}

	cmd.Example = "  runtime asset upload build/Plugin.jar --scope bukkit --label 1.4.2"

	cmd.Flags().StringVar(&name, "name", "", "asset name (default the file's name)")
	cmd.Flags().StringVar(&label, "label", "", "text for people, such as a version number")
	cmd.Flags().BoolVar(&detached, "no-wait", false, "leave while the server still verifies and examines the content")

	return cmd
}

// publishUpload sends whatever is missing and completes the upload. Storage may have lost a part that it accepted.
func (cli *console) publishUpload(
	ctx context.Context,
	space uuid.UUID,
	upload client.Upload,
	source io.ReaderAt,
) (record[client.AssetVersion], error) {
	for attempt := 1; ; attempt++ {
		if err := cli.sendContent(ctx, space, upload, source); err != nil {
			return record[client.AssetVersion]{}, err
		}

		version, err := cli.finishUpload(ctx, space, upload.ID)

		if err == nil || !lacksParts(err) || attempt == uploadFailures {
			return version, err
		}

		current, err := fetch[client.Upload](cli.api.GetUpload(ctx, space, upload.ID))

		if err != nil {
			return record[client.AssetVersion]{}, err
		}

		upload = current.value
	}
}

func lacksParts(err error) bool {
	var fault *failure

	return errors.As(err, &fault) && fault.Code == "upload_offset"
}

// sendParts continues from wherever the server says it is, so lost responses and other clients cannot confuse it.
func (cli *console) sendParts(ctx context.Context, space uuid.UUID, upload client.Upload, source io.ReaderAt) error {
	content := make([]byte, min(upload.PartSize, upload.Size))
	reported := time.Now()
	failures := 0

	for upload.Received < upload.Size {
		part := content[:min(upload.PartSize, upload.Size-upload.Received)]

		if _, err := source.ReadAt(part, upload.Received); err != nil && !errors.Is(err, io.EOF) {
			return usage("Could not read the input: " + err.Error())
		}

		params := &client.WriteUploadParams{Offset: upload.Received}

		next, err := fetch[client.Upload](cli.api.WriteUploadWithBody(
			ctx, space, upload.ID, params, "application/octet-stream", bytes.NewReader(part),
		))

		if err != nil {
			failures++

			if !isRepairable(err) || failures == uploadFailures {
				return err
			}

			if err := pause(ctx, cli.streams.Interval); err != nil {
				return err
			}

			next, err = fetch[client.Upload](cli.api.GetUpload(ctx, space, upload.ID))

			if err != nil {
				return err
			}
		}

		if next.value.Received > upload.Received {
			failures = 0
		}

		upload = next.value

		if time.Since(reported) >= progressInterval {
			reported = time.Now()

			cli.note("Uploaded %d of %d MiB.", upload.Received>>20, upload.Size>>20)
		}
	}

	return nil
}

// finishUpload repeats the request when its outcome is unknown, because completing twice returns the same version.
func (cli *console) finishUpload(
	ctx context.Context, space, upload uuid.UUID,
) (record[client.AssetVersion], error) {
	for attempt := 1; ; attempt++ {
		version, err := fetch[client.AssetVersion](cli.api.CompleteUpload(ctx, space, upload))

		if err == nil || !isRepairable(err) || lacksParts(err) {
			return version, err
		}

		var fault *failure

		// An earlier request may still be waiting for storage to finish a large object.
		busy := errors.As(err, &fault) && fault.Code == "upload_busy"

		if !busy && attempt >= uploadFailures {
			return version, err
		}

		if err := pause(ctx, cli.streams.Interval<<min(attempt-1, 4)); err != nil {
			return version, err
		}
	}
}

// isRepairable reports whether reading the upload's progress and continuing may succeed.
func isRepairable(err error) bool {
	var fault *failure

	if !errors.As(err, &fault) {
		return !errors.Is(err, context.Canceled)
	}

	switch fault.Code {
	case "upload_offset", "upload_busy", "transfer_busy", "transfer_incomplete":
		return true
	default:
		return fault.status == http.StatusRequestTimeout || fault.status == http.StatusTooManyRequests ||
			fault.status >= http.StatusInternalServerError
	}
}

func (cli *console) uploads() *cobra.Command {
	list := listed(cli, "list", "List your unfinished uploads.", 0, uploads,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListUploads(ctx, space, &client.ListUploadsParams{Limit: limit, Cursor: cursor})
			}, nil
		})

	get := shown(cli, "get <upload-id>", "Show an unfinished upload.", 1, uploads,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			found, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.GetUpload(ctx, space, found)
		})

	abandon := removal("cancel <upload-id>", "Cancel an unfinished upload.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			found, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.CancelUpload(ctx, space, found)
		})

	return group("upload", "Inspect unfinished asset uploads.", list, get, abandon)
}

func (cli *console) retention() *cobra.Command {
	var releases, releaseDays, revisions, revisionDays, grace int

	get := shown(cli, "get", "Show which releases and revisions keep their assets.", 0, contentRetentions,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.GetContentRetention(ctx, space)
		})

	// merged returns the present rule with the limits that the command line sets.
	merged := func(
		ctx context.Context,
		changed func(flag string) bool,
	) (*client.Client, uuid.UUID, client.ContentRetention, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, uuid.Nil, client.ContentRetention{}, err
		}

		current, err := fetch[client.ContentRetention](api.GetContentRetention(ctx, space))

		if err != nil {
			return nil, uuid.Nil, client.ContentRetention{}, err
		}

		rule := current.value

		for _, limit := range []struct {
			flag  string
			value *int
			field **int
		}{
			{"release-count", &releases, &rule.ReleaseCount}, {"release-days", &releaseDays, &rule.ReleaseDays},
			{"revision-count", &revisions, &rule.RevisionCount}, {"revision-days", &revisionDays, &rule.RevisionDays},
		} {
			if changed(limit.flag) {
				*limit.field = limit.value
			}

			if *limit.field != nil && **limit.field == 0 {
				*limit.field = nil
			}
		}

		if changed("grace-days") {
			rule.GraceDays = grace
		}

		return api, space, rule, nil
	}

	var preview, set *cobra.Command

	preview = shown(cli, "preview", "Show what a rule would remove. Takes the flags of set.", 0, retentionPreviews,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			api, space, rule, err := merged(ctx, preview.Flags().Changed)

			if err != nil {
				return nil, err
			}

			return api.PreviewContentRetention(ctx, space, &client.PreviewContentRetentionParams{
				ReleaseCount: rule.ReleaseCount, ReleaseDays: rule.ReleaseDays,
				RevisionCount: rule.RevisionCount, RevisionDays: rule.RevisionDays, GraceDays: rule.GraceDays,
			})
		})

	set = shown(cli, "set", "Change the rule. Zero removes a limit.", 0, contentRetentions,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			api, space, rule, err := merged(ctx, set.Flags().Changed)

			if err != nil {
				return nil, err
			}

			return api.SetContentRetention(ctx, space, rule)
		})

	for _, command := range []*cobra.Command{preview, set} {
		flags := command.Flags()

		flags.IntVar(&releases, "release-count", 0, "newest releases to keep for each application and environment")
		flags.IntVar(&releaseDays, "release-days", 0, "keep releases younger than this")
		flags.IntVar(&revisions, "revision-count", 0, "newest revisions to keep")
		flags.IntVar(&revisionDays, "revision-days", 0, "keep revisions younger than this")
		flags.IntVar(&grace, "grace-days", 0, "how long an unused asset is kept")

		command.Example = "  runtime retention " + command.Name() + " --release-count 50 --release-days 90"
	}

	return group("retention", "Limit how long old releases and revisions keep their assets.", get, preview, set)
}
