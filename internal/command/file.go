package command

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var fileEntries = view[client.FileEntry]{
	titles: []string{
		"NAME", "KIND", "SIZE", "MODE", "MODIFIED", "MANAGED", "DRIFTED", "RENDERED", "PROTECTED", "PREVIEW",
	},
	row: func(item client.FileEntry) []string {
		return []string{
			item.Name, string(item.Kind), number(item.Size), fmt.Sprintf("%03o", item.Mode), moment(item.ModifiedAt),
			fmt.Sprint(item.Managed), fmt.Sprint(item.Drifted), fmt.Sprint(item.Rendered),
			fmt.Sprint(item.Protected != nil && *item.Protected), optional(item.Preview),
		}
	},
	name: func(item client.FileEntry) string { return item.Name },
}

var fileChanges = view[client.FileChange]{
	titles: []string{"SESSION ID", "CHANGED", "SKIPPED", "DIGEST"},
	row: func(item client.FileChange) []string {
		return []string{item.SessionID.String(), number(item.Changed), number(item.Skipped), optional(item.Digest)}
	},
	name: func(item client.FileChange) string { return item.SessionID.String() },
}

// located resolves the instance that a file command names first.
type located func(ctx context.Context, reference string) (*client.Client, uuid.UUID, uuid.UUID, error)

func (cli *console) files() *cobra.Command {
	var app, env, volume string

	find := func(ctx context.Context, reference string) (*client.Client, uuid.UUID, uuid.UUID, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, uuid.Nil, uuid.Nil, err
		}

		found, err := cli.instance(ctx, space, reference, app, env)

		return api, space, found, err
	}

	parent := group("file", "Work with the files in an instance's live directory or volumes.",
		cli.fileList(find, &volume), cli.fileRead(find, &volume), cli.fileWrite(find, &volume),
		cli.fileDownload(find, &volume), cli.fileUpload(find, &volume), cli.fileFolder(find, &volume),
		cli.fileMove(find, &volume), cli.fileDelete(find, &volume), cli.fileCompress(find, &volume),
		cli.fileExtract(find, &volume), cli.fileCopy(find, &volume), cli.fileFetch(find, &volume),
		cli.fileMode(find, &volume), cli.fileSearch(find, &volume),
	)

	parent.Long = "Work with the files in an instance's live directory.\n\n" +
		"Files that the active release owns are marked as managed. Changing one takes --managed and the config.write\n" +
		"permission, counts as drift, and lasts until the next deployment replaces it."

	parent.PersistentFlags().StringVar(&app, "app", "", "look the instance's name up in this application")
	parent.PersistentFlags().StringVar(&env, "env", "", "look the instance's name up in this environment")
	parent.PersistentFlags().StringVar(&volume, "volume", "", "work in this volume (default the live directory)")

	return parent
}

func (cli *console) fileList(find located, volume *string) *cobra.Command {
	var folder string

	cmd := leaf("list <instance>", "List a folder.", 1, func(ctx context.Context, arguments []string) error {
		api, space, found, err := find(ctx, arguments[0])

		if err != nil {
			return err
		}

		params := &client.ListFilesParams{Volume: volume, Path: &folder}

		result, err := fetch[client.FileListing](api.ListFiles(ctx, space, found, params))

		if err != nil {
			return err
		}

		if done, err := cli.structured(result.raw); done {
			return err
		}

		if result.value.Truncated {
			cli.note("The folder has more entries than can be listed at once.")
		}

		entries := make([]record[client.FileEntry], len(result.value.Entries))

		for index, entry := range result.value.Entries {
			entries[index].value = entry
		}

		return present(cli, fileEntries, listing[client.FileEntry]{items: entries})
	})

	cmd.Flags().StringVar(&folder, "path", "", "folder to list (default the live directory)")

	return cmd
}

func (cli *console) fileRead(find located, volume *string) *cobra.Command {
	return leaf("read <instance> <path>", "Print a text file of at most 1 MiB.", 2,
		func(ctx context.Context, arguments []string) error {
			api, space, found, err := find(ctx, arguments[0])

			if err != nil {
				return err
			}

			params := &client.ReadFileParams{Volume: volume, Path: arguments[1]}

			result, err := fetch[client.FileText](api.ReadFile(ctx, space, found, params))

			if err != nil {
				return err
			}

			if done, err := cli.structured(result.raw); done {
				return err
			}

			if cli.flags.format == formatName {
				_, err := fmt.Fprintln(cli.streams.Output, result.value.Digest)

				return err
			}

			_, err = io.WriteString(cli.streams.Output, result.value.Content)

			return err
		})
}

func (cli *console) fileWrite(find located, volume *string) *cobra.Command {
	var input, expected string
	var replace, managed bool

	var cmd *cobra.Command

	cmd = shown(cli, "write <instance> <path>", "Create or replace a text file of at most 1 MiB.", 2, fileChanges,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			content, err := cli.source(input)

			if err != nil {
				return nil, err
			}

			api, space, found, err := find(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.WriteFile(ctx, space, found, &client.WriteFileParams{Volume: volume}, client.FileWrite{
				Path: arguments[1], Content: string(content), Expected: changed(cmd, "expected", &expected),
				Replace: &replace, Managed: &managed,
			})
		})

	cmd.Flags().StringVarP(&input, "file", "f", "", "file with the content, - for standard input")
	cmd.Flags().StringVar(&expected, "expected", "", "replace the file only if it still has this digest")
	cmd.Flags().BoolVar(&replace, "replace", false, "replace a file whatever it holds")

	allowManaged(cmd, &managed)

	return cmd
}

func (cli *console) fileDownload(find located, volume *string) *cobra.Command {
	var target string
	var archive, snapshot bool

	cmd := leaf("download <instance> <path>", "Download a file, or a folder as an archive.", 2,
		func(ctx context.Context, arguments []string) error {
			api, space, found, err := find(ctx, arguments[0])

			if err != nil {
				return err
			}

			origin := origin{
				Space: space, Instance: found, Volume: *volume, Path: arguments[1], Archive: archive, Snapshot: snapshot,
			}

			begin := func() (record[client.Transfer], error) {
				params := &client.BeginFileTransferParams{Volume: volume}

				return fetch[client.Transfer](api.BeginFileTransfer(ctx, space, found, params, client.FileTransferCreate{
					Direction: client.FileTransferCreateDirectionDownload, Path: arguments[1], Archive: &archive,
					Snapshot: &snapshot,
				}))
			}

			if target == "-" {
				err = cli.printFile(ctx, origin, begin)
			} else {
				err = cli.saveFile(ctx, first(target, origin.name()), origin, begin)
			}

			if archive || snapshot || !unsupported(err) {
				return err
			}

			return cli.downloadWhole(ctx, origin, target)
		})

	cmd.Annotations = map[string]string{annotationStream: "true"}

	cmd.Long = "Download a file, or a folder as an archive.\n\n" +
		"What arrives is kept beside the new file, so running an interrupted command again continues it."

	cmd.Example = "  runtime file download lobby-1 world --archive -f world.tar.gz\n" +
		"  runtime file download lobby-1 logs/latest.log --snapshot"

	cmd.Flags().StringVarP(&target, "file", "f", "", "file to create, - for standard output (default the file's name)")
	cmd.Flags().BoolVar(&archive, "archive", false, "download a folder as a .tar.gz archive")
	cmd.Flags().BoolVar(&snapshot, "snapshot", false, "copy the file on its machine first, because it keeps changing")

	return cmd
}

// unsupported reports whether the instance's agent is from before transfers.
func unsupported(err error) bool {
	var fault *failure

	return errors.As(err, &fault) && fault.Code == codeUnsupported
}

// downloadWhole uses the request from before transfers, which has to start again after an interruption.
func (cli *console) downloadWhole(ctx context.Context, origin origin, target string) error {
	params := &client.DownloadFileParams{Volume: &origin.Volume, Path: origin.Path}

	response, err := cli.api.DownloadFile(ctx, origin.Space, origin.Instance, params)

	if err != nil {
		return err
	}

	if response.StatusCode != http.StatusOK {
		return discard(response, nil)
	}

	defer response.Body.Close()

	if target == "-" {
		return copyWhole(cli.streams.Output, response.Body)
	}

	return saveWhole(first(target, origin.name()), func(file io.Writer) error {
		return copyWhole(file, response.Body)
	})
}

func (cli *console) fileUpload(find located, volume *string) *cobra.Command {
	var expected string
	var replace, managed bool

	var cmd *cobra.Command

	cmd = leaf("upload <instance> <file> <path>", "Upload a local file.", 3,
		func(ctx context.Context, arguments []string) error {
			api, space, found, err := find(ctx, arguments[0])

			if err != nil {
				return err
			}

			file, err := os.Open(arguments[1])

			if err != nil {
				return usage(err.Error())
			}

			defer file.Close()

			hash := sha256.New()
			size, err := io.Copy(hash, file)

			if err != nil {
				return usage("Could not read the input: " + err.Error())
			}

			digest := hex.EncodeToString(hash.Sum(nil))
			params := &client.BeginFileTransferParams{Volume: volume}

			begun, err := fetch[client.Transfer](api.BeginFileTransfer(ctx, space, found, params, client.FileTransferCreate{
				Direction: client.FileTransferCreateDirectionUpload, Path: arguments[2], Size: &size, Digest: &digest,
				Expected: changed(cmd, "expected", &expected), Replace: &replace, Managed: &managed,
			}))

			if err == nil {
				exchange := cli.exchange(space, begun)

				if err := exchange.upload(ctx, file); err != nil {
					exchange.continues(err)

					return err
				}

				return show(cli, transfers, exchange.transfer)
			}

			if !unsupported(err) || expected != "" {
				return err
			}

			if _, err := file.Seek(0, io.SeekStart); err != nil {
				return usage("Could not read the input: " + err.Error())
			}

			whole := &client.UploadFileParams{
				Volume: volume, Path: arguments[2], Digest: &digest, Replace: &replace, Managed: &managed,
			}

			placed, err := fetch[client.FileChange](api.UploadFileWithBody(
				ctx, space, found, whole, "application/octet-stream", file, contentLength(size),
			))

			if err != nil {
				return err
			}

			return show(cli, fileChanges, placed)
		})

	cmd.Annotations = map[string]string{annotationStream: "true"}

	cmd.Long = "Upload a local file.\n\n" +
		"The file appears once all of it has arrived. Running an interrupted command again continues it."

	cmd.Example = "  runtime file upload lobby-1 world.zip backups/world.zip"

	cmd.Flags().StringVar(&expected, "expected", "", "replace the file only if it still has this digest")
	cmd.Flags().BoolVar(&replace, "replace", false, "replace a file at the path")

	allowManaged(cmd, &managed)

	return cmd
}

func (cli *console) fileFolder(find located, volume *string) *cobra.Command {
	return shown(cli, "mkdir <instance> <path>", "Create a folder in an existing one.", 2, fileChanges,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := find(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			params := &client.CreateFolderParams{Volume: volume}

			return api.CreateFolder(ctx, space, found, params, client.FolderCreate{Path: arguments[1]})
		})
}

func (cli *console) fileMove(find located, volume *string) *cobra.Command {
	var replace, managed bool

	cmd := shown(cli, "move <instance> <path> <target>", "Move or rename a file or folder.", 3, fileChanges,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := find(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.MoveFile(ctx, space, found, &client.MoveFileParams{Volume: volume}, client.FileMove{
				Path: arguments[1], Target: arguments[2], Replace: &replace, Managed: &managed,
			})
		})

	cmd.Flags().BoolVar(&replace, "replace", false, "replace a file at the target")

	allowManaged(cmd, &managed)

	return cmd
}

func (cli *console) fileDelete(find located, volume *string) *cobra.Command {
	var managed bool

	cmd := shown(cli, "delete <instance> <path>...", "Delete files and folders with everything in them.", 2, fileChanges,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := find(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			params := &client.DeleteFilesParams{Volume: volume}

			return api.DeleteFiles(ctx, space, found, params, client.FileDelete{
				Paths: arguments[1:], Managed: &managed,
			})
		})

	cmd.Args = acceptMore(2)

	cmd.Annotations = map[string]string{annotationWatch: "true"}

	allowManaged(cmd, &managed)

	return cmd
}

func (cli *console) fileCompress(find located, volume *string) *cobra.Command {
	var replace bool

	cmd := shown(cli, "compress <instance> <archive> <path>...", "Pack files and folders into a new archive.", 3,
		fileChanges, func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := find(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.CompressFiles(ctx, space, found, &client.CompressFilesParams{Volume: volume}, client.FileCompress{
				Target: arguments[1], Paths: arguments[2:], Replace: &replace,
			})
		})

	cmd.Args = acceptMore(3)

	cmd.Annotations = map[string]string{annotationWatch: "true"}

	cmd.Example = "  runtime file compress lobby-1 backups/world.tar.gz world"

	cmd.Flags().BoolVar(&replace, "replace", false, "replace a file at the target")

	return cmd
}

func (cli *console) fileExtract(find located, volume *string) *cobra.Command {
	var target string
	var replace, managed bool

	cmd := shown(cli, "extract <instance> <archive>", "Unpack a .zip, .tar.gz, or .tgz archive.", 2, fileChanges,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := find(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.ExtractFile(ctx, space, found, &client.ExtractFileParams{Volume: volume}, client.FileExtract{
				Path: arguments[1], Target: &target, Replace: &replace, Managed: &managed,
			})
		})

	cmd.Annotations = map[string]string{annotationWatch: "true"}

	cmd.Flags().StringVar(&target, "target", "", "folder to unpack into (default the live directory)")
	cmd.Flags().BoolVar(&replace, "replace", false, "replace files that already exist")

	allowManaged(cmd, &managed)

	return cmd
}

func (cli *console) fileCopy(find located, volume *string) *cobra.Command {
	var replace, managed bool

	cmd := shown(cli, "copy <instance> <path> <target>", "Copy a file or folder within the live directory or a volume.",
		3, fileChanges, func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := find(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.CopyFile(ctx, space, found, &client.CopyFileParams{Volume: volume}, client.FileCopy{
				Path: arguments[1], Target: arguments[2], Replace: &replace, Managed: &managed,
			})
		})

	cmd.Flags().BoolVar(&replace, "replace", false, "replace a file at the target")
	allowManaged(cmd, &managed)

	return cmd
}

func (cli *console) fileFetch(find located, volume *string) *cobra.Command {
	var replace, managed bool
	var digest string

	var cmd *cobra.Command

	cmd = shown(cli, "fetch <instance> <url> <path>", "Download a public HTTP or HTTPS address into a file or folder.",
		3, fileChanges, func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := find(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.FetchFile(ctx, space, found, &client.FetchFileParams{Volume: volume}, client.FileFetch{
				URL: arguments[1], Path: arguments[2], Digest: changed(cmd, "digest", &digest),
				Replace: &replace, Managed: &managed,
			})
		})

	cmd.Example = "  runtime file fetch lobby-1 https://example.com/server.jar plugins/server.jar"
	cmd.Flags().BoolVar(&replace, "replace", false, "replace a file at the destination")
	cmd.Flags().StringVar(&digest, "digest", "", "the SHA-256 digest that the content must have")
	allowManaged(cmd, &managed)

	return cmd
}

func (cli *console) fileMode(find located, volume *string) *cobra.Command {
	var managed bool

	cmd := shown(cli, "mode <instance> <path> <mode>", "Change the permission bits of a file or folder.", 3,
		fileChanges, func(ctx context.Context, arguments []string) (*http.Response, error) {
			parsed, err := strconv.ParseUint(arguments[2], 8, 16)

			if err != nil || parsed > 0o777 {
				return nil, usage("The mode must be between 000 and 777, written in octal.")
			}

			api, space, found, err := find(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.ChangeFileMode(ctx, space, found, &client.ChangeFileModeParams{Volume: volume},
				client.FileMode{Path: arguments[1], Mode: int(parsed), Managed: &managed})
		})

	cmd.Example = "  runtime file mode lobby-1 server.properties 644"
	allowManaged(cmd, &managed)

	return cmd
}

func (cli *console) fileSearch(find located, volume *string) *cobra.Command {
	var folder, name, content, kind, after, before string
	var minSize, maxSize int64
	var managed, rendered, drifted bool
	var nameRegex, contentRegex, caseSensitive bool
	var entries, fileBytes, totalBytes, fileMatches, seconds int64
	var limit int

	var cmd *cobra.Command

	cmd = leaf("search <instance>", "Search files and folders below a folder.", 1,
		func(ctx context.Context, arguments []string) error {
			api, space, found, err := find(ctx, arguments[0])

			if err != nil {
				return err
			}

			params := &client.SearchFilesParams{
				Volume: volume, Path: changed(cmd, "path", &folder), Name: changed(cmd, "name", &name),
				Content: changed(cmd, "content", &content), NameRegex: changed(cmd, "name-regex", &nameRegex),
				ContentRegex:  changed(cmd, "content-regex", &contentRegex),
				CaseSensitive: changed(cmd, "case-sensitive", &caseSensitive), Entries: changed(cmd, "entries", &entries),
				FileBytes: changed(cmd, "file-bytes", &fileBytes), TotalBytes: changed(cmd, "total-bytes", &totalBytes),
				FileMatches: changed(cmd, "file-matches", &fileMatches), Seconds: changed(cmd, "seconds", &seconds),
			}

			if cmd.Flags().Changed("kind") {
				value := client.SearchFilesParamsKind(kind)
				params.Kind = &value
			}

			if cmd.Flags().Changed("min-size") {
				params.MinSize = &minSize
			}

			if cmd.Flags().Changed("max-size") {
				params.MaxSize = &maxSize
			}

			for flag, value := range map[string]*string{
				"modified-after": &after, "modified-before": &before,
			} {
				if !cmd.Flags().Changed(flag) {
					continue
				}

				moment, err := time.Parse(time.RFC3339, *value)

				if err != nil {
					return usage("--" + flag + " must be an RFC 3339 time.")
				}

				if flag == "modified-after" {
					params.ModifiedAfter = &moment
				} else {
					params.ModifiedBefore = &moment
				}
			}

			if cmd.Flags().Changed("managed") {
				params.Managed = &managed
			}

			if cmd.Flags().Changed("rendered") {
				params.Rendered = &rendered
			}

			if cmd.Flags().Changed("drifted") {
				params.Drifted = &drifted
			}

			if cmd.Flags().Changed("limit") {
				params.Limit = &limit
			}

			result, err := fetch[client.FileSearchResult](api.SearchFiles(ctx, space, found, params))

			if err != nil {
				return err
			}

			if done, err := cli.structured(result.raw); done {
				return err
			}

			if cli.flags.format == formatName {
				for _, match := range result.value.Matches {
					if _, err := fmt.Fprintln(cli.streams.Output, match.Path); err != nil {
						return err
					}
				}

				cli.explainSearch(result.value)

				return nil
			}

			for _, match := range result.value.Matches {
				entry := match.Entry
				_, err := fmt.Fprintf(cli.streams.Output, "%s\t%s\t%s\t%03o\t%s\n", match.Path, entry.Kind,
					number(entry.Size), entry.Mode, moment(entry.ModifiedAt))

				if err != nil {
					return err
				}

				if match.Lines == nil {
					continue
				}

				for _, line := range *match.Lines {
					if _, err := fmt.Fprintf(cli.streams.Output, "  %d: %s\n", line.Number, line.Text); err != nil {
						return err
					}
				}

				if match.MoreLines != nil && *match.MoreLines {
					if _, err := fmt.Fprintln(cli.streams.Output, "  Further lines match."); err != nil {
						return err
					}
				}
			}

			cli.explainSearch(result.value)

			return nil
		})

	cmd.Flags().StringVar(&folder, "path", "", "folder to search (default the root of the place)")
	cmd.Flags().StringVar(&name, "name", "", "only entries whose name contains this text")
	cmd.Flags().StringVar(&content, "content", "", "only files with a line that contains this text")
	cmd.Flags().StringVar(&kind, "kind", "", "only files or only folders")
	cmd.Flags().Int64Var(&minSize, "min-size", 0, "only entries of at least this many bytes")
	cmd.Flags().Int64Var(&maxSize, "max-size", 0, "only entries of at most this many bytes")
	cmd.Flags().StringVar(&after, "modified-after", "", "only entries modified at or after this RFC 3339 time")
	cmd.Flags().StringVar(&before, "modified-before", "", "only entries modified at or before this RFC 3339 time")
	cmd.Flags().BoolVar(&managed, "managed", false, "only entries that the active release owns, or does not with =false")
	cmd.Flags().BoolVar(&rendered, "rendered", false, "only entries that may hold secrets, or may not with =false")
	cmd.Flags().BoolVar(&drifted, "drifted", false, "only entries that have drifted, or have not with =false")
	cmd.Flags().BoolVar(&nameRegex, "name-regex", false, "read --name as a regular expression")
	cmd.Flags().BoolVar(&contentRegex, "content-regex", false, "read --content as a regular expression for one line")
	cmd.Flags().BoolVar(&caseSensitive, "case-sensitive", false, "tell capital from small letters")
	cmd.Flags().IntVar(&limit, "limit", 0, "most matches to return (default usually 50)")
	cmd.Flags().Int64Var(&entries, "entries", 0, "most files and folders to examine (default usually 5000)")
	cmd.Flags().Int64Var(&fileBytes, "file-bytes", 0, "most bytes to read of each file (default usually 1 MiB)")
	cmd.Flags().Int64Var(&totalBytes, "total-bytes", 0, "most bytes to read altogether (default usually 32 MiB)")
	cmd.Flags().Int64Var(&fileMatches, "file-matches", 0, "most lines to return for each file (default usually 3)")
	cmd.Flags().Int64Var(&seconds, "seconds", 0, "longest time to search (default usually 10)")

	return cmd
}

// explainSearch says how much of the folder was searched, so that an incomplete result never looks complete.
func (cli *console) explainSearch(result client.FileSearchResult) {
	examined := fmt.Sprintf("Examined %s entries", number(int64(result.Scanned)))

	if result.ScannedBytes != nil {
		examined += fmt.Sprintf(" and read %s bytes", number(*result.ScannedBytes))
	}

	cli.note("%s.", examined)

	if result.Skips != nil && result.Skipped > 0 {
		var parts []string

		for _, reason := range []struct {
			text string

			count int
		}{
			{"protected", result.Skips.Protected}, {"may contain secrets", result.Skips.Secret}, {"link", result.Skips.Link},
			{"special file", result.Skips.Special}, {"unreadable", result.Skips.Unreadable},
		} {
			if reason.count > 0 {
				parts = append(parts, fmt.Sprintf("%d %s", reason.count, reason.text))
			}
		}

		cli.note("Skipped %d: %s.", result.Skipped, strings.Join(parts, ", "))
	} else if result.Skipped > 0 {
		cli.note("Skipped %d.", result.Skipped)
	}

	limits := result.Limits

	texts := map[client.FileSearchLimit]string{
		client.FileSearchLimitEntries:    fmt.Sprintf("it examined %d entries (--entries)", limits.Entries),
		client.FileSearchLimitFileBytes:  fmt.Sprintf("it read only the first %d bytes of some files (--file-bytes)", limits.FileBytes),
		client.FileSearchLimitTotalBytes: fmt.Sprintf("it read %d bytes altogether (--total-bytes)", limits.TotalBytes),
		client.FileSearchLimitResults:    fmt.Sprintf("it found more than %d matches (--limit)", limits.Results),
		client.FileSearchLimitSeconds:    fmt.Sprintf("it ran for %d seconds (--seconds)", limits.Seconds),
		client.FileSearchLimitResponse:   "its matches did not fit into one answer",
	}

	for _, limit := range result.LimitedBy {
		text, known := texts[limit]

		if !known {
			text = "it reached a limit that the agent did not name"
		}

		cli.note("The search is incomplete, because %s.", text)
	}
}

func allowManaged(cmd *cobra.Command, managed *bool) {
	cmd.Flags().BoolVar(managed, "managed", false, "allow a change to files that the active release owns")
}

// acceptMore rejects too few arguments in the same way as accept.
func acceptMore(count int) cobra.PositionalArgs {
	return func(cmd *cobra.Command, arguments []string) error {
		if len(arguments) < count {
			return usage("usage: " + cmd.UseLine())
		}

		return nil
	}
}
