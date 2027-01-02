package recoveries

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"

	"filippo.io/age"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/settings"
	"github.com/vontask/runtime/internal/control/storage"
	"github.com/vontask/runtime/internal/recovery"
)

// Restoration puts a backup into an empty database and empty asset storage. It needs no running control plane. Repeating
// it after an interruption continues with what is missing.
type Restoration struct {
	Pool *pgxpool.Pool

	Source recovery.Source

	Manifest recovery.Manifest

	Identities []age.Identity

	Assets settings.Assets

	Storage settings.Storage

	// Force replaces an existing database and existing assets.
	Force bool

	// Report receives one line for each completed step.
	Report func(text string)
}

// shelf is the storage of one profile that receives assets.
type shelf struct {
	backend asset.Backend

	// segment starts every key, or is empty for a profile that the asset settings define.
	segment string
}

// Open decrypts the configuration and the list of assets, which also proves that the recovery key is the right one.
func (restoration Restoration) Open(ctx context.Context) (recovery.Contents, error) {
	object, err := restoration.Manifest.Find(recovery.KindContents)

	if err != nil {
		return recovery.Contents{}, err
	}

	if err := recovery.Check(ctx, restoration.Source, object); err != nil {
		return recovery.Contents{}, fmt.Errorf("read the contents of the backup: %w", err)
	}

	body, err := restoration.Source.Open(ctx, object.Key, 0)

	if err != nil {
		return recovery.Contents{}, err
	}

	defer body.Close()

	return recovery.OpenContents(body, restoration.Identities)
}

// Examine decrypts a backup completely and compares every asset with its original digest. Nothing is kept.
func Examine(
	ctx context.Context,
	source recovery.Source,
	manifest recovery.Manifest,
	identities []age.Identity,
) error {
	contents, err := Restoration{Source: source, Manifest: manifest, Identities: identities}.Open(ctx)

	if err != nil {
		return err
	}

	copied, err := manifest.Find(recovery.KindDatabase)

	if err != nil {
		return err
	}

	body, err := source.Open(ctx, copied.Key, 0)

	if err != nil {
		return err
	}

	defer body.Close()

	content, err := recovery.Unseal(body, identities)

	if err != nil {
		return err
	}

	if err := recovery.Inspect(content); err != nil {
		return err
	}

	return spread(ctx, contents.Assets, func(ctx context.Context, item recovery.Asset) error {
		body, err := source.Open(ctx, item.Object, 0)

		if err != nil {
			return fmt.Errorf("read asset %s: %w", item.Key, err)
		}

		defer body.Close()

		content, err := recovery.Decrypt(body, identities)

		if err != nil {
			return fmt.Errorf("read asset %s: %w", item.Key, err)
		}

		meter := recovery.NewMeter(content)

		if _, err := io.Copy(io.Discard, meter); err != nil {
			return fmt.Errorf("read asset %s: %w", item.Key, err)
		}

		if meter.Size() != item.Size || meter.Digest() != item.Digest {
			return fmt.Errorf("read asset %s: %w", item.Key, recovery.ErrDamaged)
		}

		return nil
	})
}

// Restore refuses a database or storage that is in use, unless Force is set. Until it succeeds, no server starts on the
// database.
func (restoration Restoration) Restore(ctx context.Context) error {
	if err := database.CheckVersions(restoration.Manifest.Migrations); err != nil {
		return err
	}

	copied, err := restoration.Manifest.Find(recovery.KindDatabase)

	if err != nil {
		return err
	}

	contents, err := restoration.Open(ctx)

	if err != nil {
		return err
	}

	if err := recovery.Check(ctx, restoration.Source, copied); err != nil {
		return fmt.Errorf("read the copy of the database: %w", err)
	}

	restoration.Report("The copy of the database and the configuration are intact, and the recovery key opens them.")

	shelves, err := restoration.prepare(ctx, contents)

	if err != nil {
		return err
	}

	// The mark comes first, so that a repetition recognises its own assets.
	if err := database.BeginRestoration(ctx, restoration.Pool, restoration.Manifest.ID); err != nil {
		return err
	}

	if err := restoration.fillShelves(ctx, shelves, contents.Assets); err != nil {
		return err
	}

	restoration.Report(fmt.Sprintf("%d assets are restored and match their digests.", len(contents.Assets)))

	if err := database.Build(ctx, restoration.Pool, restoration.Manifest.Migrations); err != nil {
		return err
	}

	err = database.Transact(ctx, restoration.Pool, func(tx pgx.Tx) error {
		return restoration.load(ctx, tx, copied, slices.Collect(maps.Keys(shelves)))
	})

	if err != nil {
		return err
	}

	restoration.Report("The database is restored, and its foreign keys have been checked.")

	return nil
}

// prepare opens the storage of every asset and refuses a target that holds anything else.
func (restoration Restoration) prepare(ctx context.Context, contents recovery.Contents) (map[string]shelf, error) {
	shelves := map[string]shelf{}

	for _, item := range contents.Assets {
		if !filepath.IsLocal(filepath.FromSlash(item.Key)) {
			return nil, errors.New("the backup names an asset outside its storage")
		}

		if _, known := shelves[item.Profile]; known {
			continue
		}

		opened, err := restoration.openShelf(item.Profile)

		if err != nil {
			return nil, err
		}

		shelves[item.Profile] = opened
	}

	begun, err := database.FindRestoration(ctx, restoration.Pool)

	if err != nil {
		return nil, err
	}

	if restoration.Force || (begun != nil && *begun == restoration.Manifest.ID) {
		return shelves, restoration.disown(ctx, shelves)
	}

	if begun != nil {
		return nil, errors.New("the restoration of another backup was interrupted here. Repeat that one, or use --force")
	}

	vacant, err := database.Vacant(ctx, restoration.Pool)

	if err != nil {
		return nil, err
	}

	if !vacant {
		return nil, errors.New("the database is not empty. Restore into a new one, or use --force to delete what it holds")
	}

	for _, name := range slices.Sorted(maps.Keys(shelves)) {
		if err := shelves[name].vacant(ctx); err != nil {
			return nil, fmt.Errorf("storage profile %s: %w", name, err)
		}
	}

	return shelves, nil
}

func (restoration Restoration) openShelf(name string) (shelf, error) {
	configured, segment := restoration.Storage.Profiles[name], string(asset.PurposeAssets)

	if name == settings.ProfileAssets && (restoration.Assets.Directory != "" || restoration.Assets.Remote != nil) {
		configured, segment = settings.Profile{Directory: restoration.Assets.Directory}, ""

		if remote := restoration.Assets.Remote; remote != nil {
			configured.Remotes = map[asset.Purpose]asset.Access{asset.PurposeAssets: *remote}
		}
	}

	if configured.Directory != "" {
		local, err := asset.NewLocal(configured.Directory)

		return shelf{backend: local, segment: segment}, err
	}

	access, permitted := configured.Remotes[asset.PurposeAssets]

	if !permitted {
		return shelf{}, fmt.Errorf(
			"the backup has assets in the storage profile %s, which these settings do not define. Set "+
				"RUNTIME_ASSET_DIRECTORY, RUNTIME_ASSET_S3_BUCKET, or RUNTIME_STORAGE_FILE", name,
		)
	}

	return shelf{backend: asset.NewRemote(access), segment: segment}, nil
}

func (shelf shelf) vacant(ctx context.Context) error {
	return shelf.backend.Walk(ctx, shelf.segment, func(keys []string) error {
		if len(keys) == 0 {
			return nil
		}

		return errors.New("the storage is not empty. Restore into a new one, or use --force to replace its assets")
	})
}

// disown removes the marks of the installation that used the storage before. The restored one writes its own.
func (restoration Restoration) disown(ctx context.Context, shelves map[string]shelf) error {
	for _, shelf := range shelves {
		if err := shelf.backend.Discard(ctx, storage.Marker(shelf.segment)); err != nil {
			return fmt.Errorf("release the storage: %w", err)
		}
	}

	return nil
}

func (restoration Restoration) fillShelves(ctx context.Context, shelves map[string]shelf, items []recovery.Asset) error {
	return spread(ctx, items, func(ctx context.Context, item recovery.Asset) error {
		err := restoration.fillShelf(ctx, shelves[item.Profile].backend, item)

		if err != nil {
			return fmt.Errorf("restore asset %s: %w", item.Key, err)
		}

		return nil
	})
}

func (restoration Restoration) fillShelf(ctx context.Context, backend asset.Backend, item recovery.Asset) error {
	present := recovery.Check(ctx, backend, recovery.Object{Key: item.Key, Size: item.Size, Digest: item.Digest})

	if present == nil {
		return nil
	}

	if !errors.Is(present, asset.ErrMissing) && !errors.Is(present, recovery.ErrDamaged) {
		return present
	}

	// A directory keeps an object that exists, even one with other content.
	if err := backend.Discard(ctx, item.Key); err != nil {
		return err
	}

	body, err := restoration.Source.Open(ctx, item.Object, 0)

	if err != nil {
		return err
	}

	defer body.Close()

	content, err := recovery.Decrypt(body, restoration.Identities)

	if err != nil {
		return err
	}

	stored, err := recovery.Vault{Backend: backend}.Store(ctx, item.Key, item.Size, content)

	if err != nil {
		return err
	}

	if stored.Size != item.Size || stored.Digest != item.Digest {
		return errors.Join(recovery.ErrDamaged, backend.Discard(ctx, item.Key))
	}

	return nil
}

// load fills the tables and adapts what belonged to the original database server or to a process that no longer exists.
func (restoration Restoration) load(ctx context.Context, tx pgx.Tx, copied recovery.Object, profiles []string) error {
	body, err := restoration.Source.Open(ctx, copied.Key, 0)

	if err != nil {
		return err
	}

	defer body.Close()

	content, err := recovery.Unseal(body, restoration.Identities)

	if err != nil {
		return err
	}

	if err := recovery.Load(ctx, tx, content); err != nil {
		return err
	}

	if err := adapt(ctx, tx, restoration.Manifest.ID, profiles); err != nil {
		return err
	}

	if err := database.EndRestoration(ctx, tx); err != nil {
		return err
	}

	return record(access.Attach(ctx, access.System), tx, audit.Record{
		Action: "recovery.restored", Resource: restoration.Manifest.ID,
		Details: map[string]any{"createdAt": restoration.Manifest.CreatedAt, "version": restoration.Manifest.Version},
	})
}

func adapt(ctx context.Context, tx pgx.Tx, backup uuid.UUID, profiles []string) error {
	// Sessions are revoked, because whoever could read the backup could otherwise use them.
	if _, err := tx.Exec(ctx, "DELETE FROM sessions"); err != nil {
		return fmt.Errorf("end sessions: %w", err)
	}

	// The storage may be in another place now. The server records it again when it first uses it.
	if _, err := tx.Exec(ctx, "DELETE FROM storage_profiles WHERE name = ANY ($1)", profiles); err != nil {
		return fmt.Errorf("release storage profiles: %w", err)
	}

	statements := []string{
		// Transaction IDs start again on a new database server, and events are ordered by them.
		"DELETE FROM events",
		"UPDATE event_horizon SET transaction = pg_current_xact_id()",
		"UPDATE webhooks SET transaction = pg_current_xact_id(), event_id = 0, lease_id = NULL, leased_until = NULL",
		"UPDATE extension_event_cursors SET event_transaction = pg_current_xact_id(), event_id = 0",
		"DELETE FROM extension_event_deliveries",

		// A restored copy that is only a rehearsal must not change the backups of the original.
		`UPDATE recovery_settings SET revision = revision + 1, mode = 'disabled', enabled_at = NULL, next_run_at = NULL,
			overdue_since = NULL, restored_at = clock_timestamp()`,
		"DELETE FROM recovery_objects",
	}

	for _, statement := range statements {
		if _, err := tx.Exec(ctx, statement); err != nil {
			return fmt.Errorf("adapt the restored database: %w", err)
		}
	}

	// The copy was made while its own run was unfinished.
	const settle = `
		UPDATE recovery_runs SET state = CASE WHEN backup_id = $1 THEN 'succeeded' ELSE 'failed' END,
			code = CASE WHEN backup_id = $1 THEN NULL ELSE 'backup_interrupted' END, message = NULL,
			lease_id = NULL, leased_until = NULL, finished_at = clock_timestamp()
		WHERE finished_at IS NULL`

	if _, err := tx.Exec(ctx, settle, backup); err != nil {
		return fmt.Errorf("adapt the restored database: %w", err)
	}

	return nil
}

// OpenSource opens what holds backups: a directory, a tar file, or a bucket. It changes nothing there. The caller calls
// the returned function when it needs the source no longer.
func OpenSource(name string, remote *asset.Access) (recovery.Source, func() error, error) {
	release := func() error { return nil }

	if name == settings.DestinationRemote {
		if remote == nil {
			return nil, nil, errors.New("set RUNTIME_RECOVERY_S3_BUCKET and its credentials to read backups from a bucket")
		}

		return asset.NewRemote(*remote), release, nil
	}

	local, missing := asset.OpenLocal(name)

	if missing == nil {
		return local, release, nil
	}

	archive, err := recovery.OpenArchive(name)

	if err != nil {
		return nil, nil, fmt.Errorf(
			"%s is neither a directory of backups nor a complete archive: %w", name, errors.Join(missing, err),
		)
	}

	return archive, archive.Close, nil
}
