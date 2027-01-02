package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"filippo.io/age"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/build"
	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/keyring"
	"github.com/vontask/runtime/internal/control/recoveries"
	"github.com/vontask/runtime/internal/control/secrets"
	"github.com/vontask/runtime/internal/control/settings"
	"github.com/vontask/runtime/internal/control/storage"
	"github.com/vontask/runtime/internal/recovery"
)

const recoveryUsage = `usage: runtime-server recovery <command>

Backups of the Runtime server itself. Only create and report use the database of a running installation. The others need
nothing but the backup, and restore an empty database as well.

  keygen  [--output <file>]
          Create a recovery key. The public part is printed for RUNTIME_RECOVERY_RECIPIENTS.
  create  --to <directory | ->  [--keep <count>]
          Write a backup for other tools, into a directory or as a tar file to standard output.
  report  --outcome <succeeded | failed>  [--reference <text>] [--message <text>]
          Record how a backup by other tools ended, so that Runtime can warn when one is overdue.
  list    --from <directory | archive | s3>
  verify  --from <source> [--backup <id>] [--identity-file <file | ->]
          Check every object of a backup. With the recovery key, decrypt everything as well.
  extract --from <source> [--backup <id>] --identity-file <file | -> --output <directory>
          Write the settings, the master key, and the files that the original server used.
  restore --from <source> [--backup <id>] --identity-file <file | -> [--force]
          Restore into the database of RUNTIME_DATABASE_URL and the asset storage of the other settings.

A source is a directory of backups, a tar file, or s3 for the bucket of the RUNTIME_RECOVERY_S3 settings. Without
--backup, the newest one is used. Add --signer <key> to accept only backups of a known installation. A recovery key is
read from a file or, with -, from standard input, and never from an argument.`

//nolint:staticcheck // The help consists of whole sentences.
var errUsage = errors.New(recoveryUsage)

// selection names a backup and what opens it. Every command that reads one shares these flags.
type selection struct {
	from string

	backup string

	signer string

	identity string
}

func (selection *selection) declare(flags *flag.FlagSet) {
	flags.StringVar(&selection.from, "from", "", "directory, tar file, or s3")
	flags.StringVar(&selection.backup, "backup", "latest", "ID of the backup")
	flags.StringVar(&selection.signer, "signer", "", "public key that must have signed the backup")
	flags.StringVar(&selection.identity, "identity-file", "", "file with the private recovery key, or - for standard input")
}

// recoverCommand runs a command for the backups of the Runtime server.
func recoverCommand(ctx context.Context, arguments []string) error {
	// Arguments are visible to every user of the machine and stay in the history of the shell.
	for _, argument := range arguments {
		if strings.Contains(strings.ToUpper(argument), "AGE-SECRET-KEY-") {
			return errors.New("never pass a recovery key as an argument. Use --identity-file with a file, or with - for " +
				"standard input, and replace this key if others can read the history of your shell")
		}
	}

	commands := map[string]func(context.Context, []string) error{
		"keygen": createKey, "create": createBackup, "report": reportBackup, "list": listBackups,
		"verify": verifyBackup, "extract": extractBackup, "restore": restoreBackup,
	}

	if len(arguments) == 0 || commands[arguments[0]] == nil {
		return errUsage
	}

	return commands[arguments[0]](ctx, arguments[1:])
}

func parse(flags *flag.FlagSet, arguments []string) error {
	flags.SetOutput(io.Discard)

	if err := flags.Parse(arguments); err != nil {
		return fmt.Errorf("%w\n\n%s", err, recoveryUsage)
	}

	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument\n\n%s", recoveryUsage)
	}

	return nil
}

// say writes to standard error, because standard output may be the backup itself.
func say(format string, values ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", values...)
}

func createKey(_ context.Context, arguments []string) error {
	flags := flag.NewFlagSet("keygen", flag.ContinueOnError)
	output := flags.String("output", "", "file for the private key")

	if err := parse(flags, arguments); err != nil {
		return err
	}

	private, public, err := recovery.Generate()

	if err != nil {
		return err
	}

	content := "# Recovery key of Vontask Runtime. Without it, no backup can be restored.\n# public key: " + public +
		"\n" + private + "\n"

	if *output == "" {
		fmt.Print(content)
	} else {
		file, err := os.OpenFile(*output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)

		if err != nil {
			return fmt.Errorf("create the key file: %w", err)
		}

		if _, err := file.WriteString(content); err != nil {
			return errors.Join(err, file.Close())
		}

		if err := errors.Join(file.Sync(), file.Close()); err != nil {
			return err
		}

		fmt.Println(public)
	}

	say("Keep the private key away from this server, in at least two places. Nobody can restore a backup without it.\n"+
		"Set the public key as RUNTIME_RECOVERY_RECIPIENTS: %s", public)

	return nil
}

// createBackup makes the same backup as the server. It needs the settings of the server and its database.
func createBackup(ctx context.Context, arguments []string) error {
	flags := flag.NewFlagSet("create", flag.ContinueOnError)
	target := flags.String("to", "", "directory, or - for standard output")
	keep := flags.Int("keep", 0, "backups to keep in the directory")

	if err := parse(flags, arguments); err != nil {
		return err
	}

	if *target == "" || *keep < 0 || (*target == "-" && *keep > 0) {
		return errUsage
	}

	configured, err := settings.Load(os.Getenv)

	if err != nil {
		return err
	}

	if len(configured.Recovery.Recipients) == 0 {
		return errors.New("RUNTIME_RECOVERY_RECIPIENTS is required, because nobody could read a backup without one")
	}

	if *target != "-" {
		if err := configured.Separate(*target); err != nil {
			return err
		}
	}

	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	pool, err := database.Open(ctx, configured.Database)

	if err != nil {
		return err
	}

	defer pool.Close()

	if err := database.CheckSchema(ctx, pool); err != nil {
		return err
	}

	creator, err := newCreator(pool, configured, logger)

	if err != nil {
		return err
	}

	tally, err := recoveries.Accompany(ctx, pool, func(ctx context.Context, backup uuid.UUID) (recoveries.Tally, error) {
		if *target == "-" {
			return creator.Stream(ctx, backup, os.Stdout)
		}

		if info, err := os.Stat(*target); err != nil || !info.IsDir() {
			return recoveries.Tally{}, errors.New("the directory for the backup does not exist")
		}

		backend, err := asset.NewLocal(*target)

		if err != nil {
			return recoveries.Tally{}, err
		}

		return creator.Fill(ctx, backup, recovery.Vault{Backend: backend}, "", *keep)
	})

	if err != nil {
		return err
	}

	say("Backup %s is complete: %s, of which %s were written. Assets: %d, of which %d were new.",
		tally.Manifest.ID, measured(tally.Manifest.Size()), measured(tally.Sent), tally.Assets, tally.Uploads)

	if *target == "-" {
		say("A stream cannot be read back from here. Check the stored file with runtime-server recovery verify.")
	}

	return nil
}

func newCreator(
	pool *pgxpool.Pool,
	configured settings.Settings,
	logger *slog.Logger,
) (recoveries.Creator, error) {
	ring, err := keyring.New(pool, configured.Masters, logger)

	if err != nil {
		return recoveries.Creator{}, err
	}

	depot, err := storage.New(pool, storage.Options{Assets: configured.Assets, Storage: configured.Storage}, logger)

	if err != nil {
		return recoveries.Creator{}, err
	}

	return recoveries.Creator{
		Pool: pool, Vault: secrets.NewVault(ring), Shelf: depot.Shelf(asset.PurposeAssets),
		Recipients: configured.Recovery.Recipients, Version: build.Version(),
		Capture: func() (recovery.Contents, error) { return configured.Capture(os.Environ()) },
	}, nil
}

// reportBackup writes to the database itself, because scripts on the server have no account of an administrator.
func reportBackup(ctx context.Context, arguments []string) error {
	flags := flag.NewFlagSet("report", flag.ContinueOnError)
	outcome := flags.String("outcome", "", "succeeded or failed")
	reference := flags.String("reference", "", "what the tool calls the backup")
	message := flags.String("message", "", "why it failed")

	if err := parse(flags, arguments); err != nil {
		return err
	}

	body := generated.RecoveryReport{Outcome: generated.RecoveryReportOutcome(*outcome)}

	if !body.Outcome.Valid() || len(*reference) > 200 || len(*message) > 500 {
		return errUsage
	}

	if *reference != "" {
		body.Reference = reference
	}

	if *message != "" {
		body.Message = message
	}

	pool, err := openDatabase(ctx)

	if err != nil {
		return err
	}

	defer pool.Close()

	if err := database.CheckSchema(ctx, pool); err != nil {
		return err
	}

	_, err = recoveries.Report(access.Attach(ctx, access.System), pool, body)

	return err
}

func openDatabase(ctx context.Context) (*pgxpool.Pool, error) {
	address := os.Getenv("RUNTIME_DATABASE_URL")

	if address == "" {
		return nil, errors.New("RUNTIME_DATABASE_URL is required")
	}

	return database.Open(ctx, address)
}

// open finds the source of a selection. The caller calls the returned function at the end.
func (selection selection) open() (recovery.Source, func() error, error) {
	if selection.from == "" {
		return nil, nil, errUsage
	}

	configured, problems := settings.LoadRecovery(os.Getenv)

	// Only the access to the bucket matters here.
	if selection.from == settings.DestinationRemote && len(problems) > 0 {
		return nil, nil, errors.Join(problems...)
	}

	return recoveries.OpenSource(selection.from, configured.Remote)
}

// choose finds the manifest and says who signed it.
func (selection selection) choose(ctx context.Context, source recovery.Source) (recovery.Manifest, error) {
	listing, err := recovery.List(ctx, source, "", selection.signer)

	if err != nil {
		return recovery.Manifest{}, err
	}

	if listing.Refused > 0 {
		say("Warning: %d backups have a manifest that is damaged, from a newer version, or not signed by the given key.",
			listing.Refused)
	}

	signers, installations := map[string]bool{}, map[uuid.UUID]bool{}

	for _, manifest := range listing.Manifests {
		signers[manifest.Signer], installations[manifest.Installation] = true, true
	}

	index := slices.IndexFunc(listing.Manifests, func(manifest recovery.Manifest) bool {
		return selection.backup == "latest" || manifest.ID.String() == selection.backup
	})

	if index < 0 {
		return recovery.Manifest{}, errors.New("the source holds no such backup that can be read")
	}

	if selection.backup == "latest" && (len(signers) > 1 || len(installations) > 1) {
		return recovery.Manifest{}, errors.New(
			"the source holds backups of several installations. Choose one with --backup or --signer",
		)
	}

	chosen := listing.Manifests[index]

	say("Backup %s of %s, made by Runtime %s.", chosen.ID, chosen.CreatedAt.Format(time.RFC3339), chosen.Version)

	if selection.signer == "" {
		say("It was signed by %s.\nCompare this key with the one that you noted, or pass that one with --signer. Without "+
			"this check, somebody who can write to the destination could have replaced the backup.", chosen.Signer)
	}

	return chosen, nil
}

func (selection selection) unlock() ([]age.Identity, error) {
	if selection.identity == "-" {
		return recovery.ParseIdentities(io.LimitReader(os.Stdin, 1<<20))
	}

	content, err := os.ReadFile(selection.identity)

	if err != nil {
		return nil, fmt.Errorf("read the recovery key: %w", err)
	}

	return recovery.ParseIdentities(bytes.NewReader(content))
}

func listBackups(ctx context.Context, arguments []string) error {
	var chosen selection

	flags := flag.NewFlagSet("list", flag.ContinueOnError)

	chosen.declare(flags)

	if err := parse(flags, arguments); err != nil {
		return err
	}

	source, release, err := chosen.open()

	if err != nil {
		return err
	}

	defer func() { _ = release() }()

	listing, err := recovery.List(ctx, source, "", chosen.signer)

	if err != nil {
		return err
	}

	table := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)

	fmt.Fprintln(table, "BACKUP\tCREATED\tVERSION\tSIZE\tINSTALLATION\tSIGNER")

	for _, manifest := range listing.Manifests {
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\n", manifest.ID, manifest.CreatedAt.Format(time.RFC3339),
			manifest.Version, measured(manifest.Size()), manifest.Installation, manifest.Signer)
	}

	if err := table.Flush(); err != nil {
		return err
	}

	if listing.Refused > 0 {
		return fmt.Errorf("%d manifests are damaged, from a newer version, or not signed by the given key", listing.Refused)
	}

	return nil
}

// verifyBackup reads everything. Without the recovery key it still proves that no byte has changed.
func verifyBackup(ctx context.Context, arguments []string) error {
	var chosen selection

	flags := flag.NewFlagSet("verify", flag.ContinueOnError)

	chosen.declare(flags)

	if err := parse(flags, arguments); err != nil {
		return err
	}

	source, release, err := chosen.open()

	if err != nil {
		return err
	}

	defer func() { _ = release() }()

	manifest, err := chosen.choose(ctx, source)

	if err != nil {
		return err
	}

	damaged := 0

	for _, object := range manifest.Objects {
		err := recovery.Check(ctx, source, object)

		if errors.Is(err, asset.ErrMissing) || errors.Is(err, recovery.ErrDamaged) {
			say("%s: %v", object.Key, err)

			damaged++

			continue
		}

		if err != nil {
			return err
		}
	}

	if damaged > 0 {
		return fmt.Errorf("%d of %d objects are missing or damaged, so this backup cannot be restored completely",
			damaged, len(manifest.Objects))
	}

	say("All %d objects are present and match their checksums.", len(manifest.Objects))

	if chosen.identity == "" {
		say("Their content was not examined, because that needs the recovery key.")

		return nil
	}

	identities, err := chosen.unlock()

	if err != nil {
		return err
	}

	if err := recoveries.Examine(ctx, source, manifest, identities); err != nil {
		return err
	}

	say("The recovery key opens the backup. The copy of the database is complete, and every asset matches its original digest.")

	if err := database.CheckVersions(manifest.Migrations); err != nil {
		return errors.New("this version of Runtime is older than the backup. Use the version that made it, or a newer one")
	}

	return nil
}

// extractBackup writes what a new server needs before anything can be restored into it.
func extractBackup(ctx context.Context, arguments []string) error {
	var chosen selection

	flags := flag.NewFlagSet("extract", flag.ContinueOnError)
	output := flags.String("output", "", "new directory for the files")

	chosen.declare(flags)

	if err := parse(flags, arguments); err != nil {
		return err
	}

	if *output == "" || chosen.identity == "" {
		return errUsage
	}

	contents, err := readContents(ctx, chosen)

	if err != nil {
		return err
	}

	if found, err := os.ReadDir(*output); err == nil && len(found) > 0 {
		return errors.New("the output directory is not empty")
	}

	var variables strings.Builder

	for _, name := range slices.Sorted(maps.Keys(contents.Variables)) {
		value := strings.ReplaceAll(contents.Variables[name], "'", `'\''`)

		fmt.Fprintf(&variables, "%s='%s'\n", name, value)
	}

	files := map[string][]byte{
		"master.key": []byte(strings.Join(contents.Masters, "\n") + "\n"), "environment": []byte(variables.String()),
	}

	for _, file := range contents.Files {
		name := strings.TrimLeft(strings.ReplaceAll(strings.ReplaceAll(file.Path, "\\", "/"), ":", ""), "/")
		name = filepath.Join("files", filepath.FromSlash(name))

		if !filepath.IsLocal(name) {
			return errors.New("the backup names a file outside the output directory")
		}

		files[name] = file.Content
	}

	for _, name := range slices.Sorted(maps.Keys(files)) {
		target := filepath.Join(*output, name)

		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return fmt.Errorf("create the output directory: %w", err)
		}

		if err := os.WriteFile(target, files[name], 0o600); err != nil {
			return fmt.Errorf("write a file of the configuration: %w", err)
		}
	}

	say("Wrote master.key, environment, and %d files of the original server. They contain secrets, so delete what you "+
		"do not need once the new server runs.", len(contents.Files))

	return nil
}

func readContents(ctx context.Context, chosen selection) (recovery.Contents, error) {
	source, release, err := chosen.open()

	if err != nil {
		return recovery.Contents{}, err
	}

	defer func() { _ = release() }()

	identities, err := chosen.unlock()

	if err != nil {
		return recovery.Contents{}, err
	}

	manifest, err := chosen.choose(ctx, source)

	if err != nil {
		return recovery.Contents{}, err
	}

	return recoveries.Restoration{Source: source, Manifest: manifest, Identities: identities}.Open(ctx)
}

func restoreBackup(ctx context.Context, arguments []string) error {
	var chosen selection

	flags := flag.NewFlagSet("restore", flag.ContinueOnError)
	force := flags.Bool("force", false, "delete what the database holds")

	chosen.declare(flags)

	if err := parse(flags, arguments); err != nil {
		return err
	}

	if chosen.identity == "" {
		return errUsage
	}

	assets, profiles, err := settings.LoadStorage(os.Getenv)

	if err != nil {
		return err
	}

	identities, err := chosen.unlock()

	if err != nil {
		return err
	}

	source, release, err := chosen.open()

	if err != nil {
		return err
	}

	defer func() { _ = release() }()

	manifest, err := chosen.choose(ctx, source)

	if err != nil {
		return err
	}

	pool, err := openDatabase(ctx)

	if err != nil {
		return err
	}

	defer pool.Close()

	restoration := recoveries.Restoration{
		Pool: pool, Source: source, Manifest: manifest, Identities: identities, Assets: assets, Storage: profiles,
		Force: *force, Report: func(text string) { say("%s", text) },
	}

	if err := restoration.Restore(ctx); err != nil {
		return fmt.Errorf("the restoration did not finish and can be repeated: %w", err)
	}

	advise(ctx, restoration)

	return nil
}

// advise says what the command cannot do by itself.
func advise(ctx context.Context, restoration recoveries.Restoration) {
	say(`
Runtime is restored to %s. Before you start the server:

- Make sure that the original server is stopped for good. Two servers must never control the same agents.
- Give the new server the master key of the original. The extract command writes it.

After the start:

- Everybody has to sign in again, because every session has ended. Passwords and second factors still work.
- Agents reconnect by themselves if the address of the server is the same. Enrol those again that were added after the
  backup, and revoke those again that were revoked since.
- API tokens, grants, and passwords are those of the backup. Withdraw again what was withdrawn since.
- Runtime does not know what was deployed after the backup. Deploy those applications again.
- Scheduled backups of Runtime are switched off. Switch them on once this server replaces the original.`,
		restoration.Manifest.CreatedAt.Format(time.RFC3339))

	contents, err := restoration.Open(ctx)

	if err != nil || os.Getenv("RUNTIME_MASTER_KEY_FILE") == "" {
		return
	}

	held, err := asset.ReadSecret(os.Getenv("RUNTIME_MASTER_KEY_FILE"))

	for _, master := range contents.Masters {
		if err != nil || !slices.Contains(strings.Fields(held), master) {
			say("\nWarning: RUNTIME_MASTER_KEY_FILE lacks a master key of the original server, so stored secrets may be unreadable.")

			return
		}
	}
}

// measured describes a size in the largest unit that leaves at least one.
func measured(size int64) string {
	value, units := float64(size), []string{"B", "KiB", "MiB", "GiB", "TiB"}

	for value >= 1024 && len(units) > 1 {
		value, units = value/1024, units[1:]
	}

	return fmt.Sprintf("%.4g %s", value, units[0])
}
