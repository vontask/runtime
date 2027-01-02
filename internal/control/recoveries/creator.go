package recoveries

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"sync"
	"time"

	"filippo.io/age"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/secrets"
	"github.com/vontask/runtime/internal/control/storage"
	"github.com/vontask/runtime/internal/recovery"
)

// carriers is how many assets travel at once. Each holds one part in memory.
const carriers = 4

// Creator makes complete backups. The server and the command line use the same one.
type Creator struct {
	Pool *pgxpool.Pool

	Vault *secrets.Vault

	// Shelf reads the live assets.
	Shelf *storage.Shelf

	// Recipients are the public keys that can read the backup.
	Recipients []string

	// Capture returns the configuration of the server, without the assets.
	Capture func() (recovery.Contents, error)

	Version string
}

// order is one backup that a Creator is asked for.
type order struct {
	id uuid.UUID

	target recovery.Target

	// source reads the target back. It is nil for a stream, which cannot be checked from here.
	source recovery.Source

	// known holds the assets that the target already has, by their names.
	known map[string]recovery.Object

	// remember stores that an asset has arrived, so that a later attempt does not send it again.
	remember func(context.Context, recovery.Object) error
}

// Tally describes a finished backup.
type Tally struct {
	Manifest recovery.Manifest

	// Sent counts the bytes that had to be transferred.
	Sent int64

	// Assets counts different contents. Several assets can share one.
	Assets int

	Uploads int

	Repairs int
}

func (tally *Tally) include(object recovery.Object) {
	tally.Manifest.Objects = append(tally.Manifest.Objects, object)
	tally.Sent += object.Size
}

// create copies the database, the configuration, and every asset that the copy refers to. The caller must hold a run
// with a lease since before the call, because that keeps the assets from being deleted.
func (creator Creator) create(ctx context.Context, order order) (Tally, error) {
	recipients, err := recovery.ParseRecipients(creator.Recipients)

	if err != nil {
		return Tally{}, err
	}

	signer, err := openSigner(ctx, creator.Pool, creator.Vault)

	if err != nil {
		return Tally{}, err
	}

	contents, err := creator.Capture()

	if err != nil {
		return Tally{}, fault.Unavailable(
			"configuration_unreadable", "A file that the settings of the server name could not be read.", err,
		)
	}

	tally := Tally{Manifest: recovery.Manifest{
		Format: recovery.Format, ID: order.id, CreatedAt: time.Now().UTC(), Version: creator.Version,
		Recipients: creator.Recipients,
	}}

	if err := creator.copyDatabase(ctx, order, recipients, &tally, &contents); err != nil {
		return Tally{}, err
	}

	if err := creator.copyAssets(ctx, order, recipients, signer, &tally, &contents); err != nil {
		return Tally{}, err
	}

	sealed, err := recovery.SealContents(contents, recipients)

	if err != nil {
		return Tally{}, err
	}

	key := recovery.ContentsKey(tally.Manifest.Installation, order.id)
	stored, err := deliver(ctx, order, key, recovery.KindContents, int64(len(sealed)), bytes.NewReader(sealed))

	if err != nil {
		return Tally{}, err
	}

	tally.include(stored)

	if err := conclude(ctx, order, signer, tally.Manifest); err != nil {
		return Tally{}, err
	}

	return tally, nil
}

// copyDatabase sends a copy of the database and lists the assets that it refers to. One transaction sees both, so they
// always agree.
func (creator Creator) copyDatabase(
	ctx context.Context,
	order order,
	recipients []age.Recipient,
	tally *Tally,
	contents *recovery.Contents,
) error {
	const list = "SELECT profile, key, size, digest FROM asset_objects WHERE discarded_at IS NULL ORDER BY id"

	const measure = "SELECT id, pg_database_size(current_database()) FROM installation"

	tx, err := creator.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})

	if err != nil {
		return fmt.Errorf("read the database: %w", err)
	}

	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	var size int64

	if err := tx.QueryRow(ctx, measure).Scan(&tally.Manifest.Installation, &size); err != nil {
		return fmt.Errorf("read the installation: %w", err)
	}

	tally.Manifest.Migrations, err = database.Applied(ctx, tx)

	if err != nil {
		return err
	}

	rows, err := tx.Query(ctx, list)

	if err != nil {
		return fmt.Errorf("list assets: %w", err)
	}

	contents.Assets, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (recovery.Asset, error) {
		var item recovery.Asset

		err := row.Scan(&item.Profile, &item.Key, &item.Size, &item.Digest)

		return item, err
	})

	if err != nil {
		return fmt.Errorf("list assets: %w", err)
	}

	finished := make(chan struct{})

	sealed := recovery.Seal(recipients, func(target io.Writer) error {
		defer close(finished)

		return recovery.Dump(ctx, tx, target)
	})

	key := recovery.DatabaseKey(tally.Manifest.Installation, order.id)
	stored, err := deliver(ctx, order, key, recovery.KindDatabase, size, sealed)

	// A destination that fails leaves the copy unfinished. The transaction must not end before it has stopped.
	sealed.Close()

	<-finished

	if err != nil {
		return err
	}

	tally.include(stored)

	return nil
}

// copyAssets sends every content that the destination does not have, several at once.
func (creator Creator) copyAssets(
	ctx context.Context,
	order order,
	recipients []age.Recipient,
	signer *recovery.Signer,
	tally *Tally,
	contents *recovery.Contents,
) error {
	pieces := make(map[string]recovery.Asset, len(contents.Assets))

	for _, item := range contents.Assets {
		pieces[signer.Name(item.Digest, creator.Recipients)] = item
	}

	objects := make(map[string]recovery.Object, len(pieces))

	var mutex sync.Mutex

	err := spread(ctx, slices.Collect(maps.Keys(pieces)), func(ctx context.Context, name string) error {
		object, fresh, err := creator.carry(ctx, order, recipients, tally.Manifest.Installation, name, pieces[name])

		if err != nil {
			return err
		}

		mutex.Lock()

		defer mutex.Unlock()

		objects[name] = object

		if !fresh {
			return nil
		}

		tally.Uploads++
		tally.Sent += object.Size

		if _, known := order.known[name]; known {
			tally.Repairs++
		}

		return nil
	})

	if err != nil {
		return err
	}

	for _, name := range slices.Sorted(maps.Keys(objects)) {
		tally.Manifest.Objects = append(tally.Manifest.Objects, objects[name])
	}

	for index, item := range contents.Assets {
		contents.Assets[index].Object = objects[signer.Name(item.Digest, creator.Recipients)].Key
	}

	tally.Assets = len(pieces)

	return nil
}

// spread works on several items at once and returns the first error after all work has ended.
func spread[Item any](ctx context.Context, items []Item, work func(context.Context, Item) error) error {
	ctx, cancel := context.WithCancelCause(ctx)

	defer cancel(nil)

	queue := make(chan Item)

	var group sync.WaitGroup

	for range min(carriers, len(items)) {
		group.Go(func() {
			for item := range queue {
				if err := work(ctx, item); err != nil {
					cancel(err)

					return
				}
			}
		})
	}

	for _, item := range items {
		select {
		case queue <- item:
		case <-ctx.Done():
		}
	}

	close(queue)

	group.Wait()

	return context.Cause(ctx)
}

// carry reuses an object that is still intact at the destination, and otherwise sends the content. It reports whether
// it sent anything.
func (creator Creator) carry(
	ctx context.Context,
	order order,
	recipients []age.Recipient,
	installation uuid.UUID,
	name string,
	item recovery.Asset,
) (recovery.Object, bool, error) {
	if known, found := order.known[name]; found && order.source != nil {
		err := recovery.Check(ctx, order.source, known)

		if err == nil {
			return known, false, nil
		}

		if !errors.Is(err, recovery.ErrDamaged) && !errors.Is(err, asset.ErrMissing) {
			return recovery.Object{}, false, unavailable(err)
		}
	}

	key, err := recovery.AssetKey(installation, name)

	if err != nil {
		return recovery.Object{}, false, err
	}

	place, err := creator.Shelf.Find(ctx, item.Profile)

	if err != nil {
		return recovery.Object{}, false, err
	}

	body, err := place.Open(ctx, item.Key, 0)

	if err != nil {
		return recovery.Object{}, false, unreadable(err)
	}

	defer body.Close()

	meter := recovery.NewMeter(&live{source: body})
	encrypted, err := recovery.Encrypt(meter, recipients)

	if err != nil {
		return recovery.Object{}, false, err
	}

	object, err := deliver(ctx, order, key, recovery.KindAsset, item.Size, encrypted)

	if err != nil {
		return recovery.Object{}, false, err
	}

	// No manifest will refer to the object, so a later retention removes it.
	if meter.Size() != item.Size || meter.Digest() != item.Digest {
		return recovery.Object{}, false, fault.Unavailable(
			"asset_damaged", "A stored asset no longer matches its recorded digest, so the backup would not be complete. "+
				"The log of the server names it.", fmt.Errorf("asset %s in profile %s is damaged", item.Key, item.Profile),
		)
	}

	if order.remember == nil {
		return object, true, nil
	}

	return object, true, order.remember(ctx, object)
}

// live distinguishes a failure of the live storage from one of the destination.
type live struct {
	source io.Reader
}

func (live *live) Read(buffer []byte) (int, error) {
	count, err := live.source.Read(buffer)

	if err != nil && !errors.Is(err, io.EOF) {
		err = unreadable(err)
	}

	return count, err
}

func unreadable(err error) error {
	return fault.Unavailable(
		"asset_unreadable", "An asset that the database refers to could not be read from the storage of the server.", err,
	)
}

// unavailable keeps an error that already says what is wrong.
func unavailable(err error) error {
	var known *fault.Error

	if err == nil || errors.As(err, &known) {
		return err
	}

	if errors.Is(err, recovery.ErrLarge) {
		return fault.Unavailable("backup_too_large", "The copy of the database is too large for one object.", err)
	}

	return fault.Unavailable("destination_unavailable", "The destination could not complete a request.", err)
}

// deliver stores an object and reads it back before anything relies on it.
func deliver(
	ctx context.Context,
	order order,
	key string,
	kind recovery.Kind,
	estimate int64,
	source io.Reader,
) (recovery.Object, error) {
	watched := &origin{source: source}
	object, err := order.target.Store(ctx, key, estimate, watched)

	// What produced the content failed, and the destination only passed that on.
	if watched.failure != nil {
		return recovery.Object{}, watched.failure
	}

	if err != nil {
		return recovery.Object{}, unavailable(err)
	}

	object.Kind = kind

	if order.source == nil {
		return object, nil
	}

	err = recovery.Check(ctx, order.source, object)

	if errors.Is(err, recovery.ErrDamaged) || errors.Is(err, asset.ErrMissing) {
		return recovery.Object{}, unverified(err)
	}

	return object, unavailable(err)
}

func unverified(err error) error {
	return fault.Unavailable("verification_failed", "The destination did not return what was stored there.", err)
}

// origin remembers whether reading the content failed.
type origin struct {
	source io.Reader

	failure error
}

func (origin *origin) Read(buffer []byte) (int, error) {
	count, err := origin.source.Read(buffer)

	if err != nil && !errors.Is(err, io.EOF) {
		origin.failure = err
	}

	return count, err
}

// conclude stores the manifest last, because only that makes the backup exist.
func conclude(ctx context.Context, order order, signer *recovery.Signer, manifest recovery.Manifest) error {
	content, err := signer.Sign(manifest)

	if err != nil {
		return err
	}

	// The lease may have been lost while the last object was checked.
	if err := context.Cause(ctx); err != nil {
		return err
	}

	key := recovery.ManifestKey(manifest.Installation, manifest.ID)

	if err := order.target.Save(ctx, key, content); err != nil {
		return unavailable(err)
	}

	if order.source == nil {
		return nil
	}

	stored, err := recovery.Read(ctx, order.source, key)

	if err != nil {
		return unavailable(err)
	}

	if _, err := recovery.Parse(key, stored, signer.Public()); err != nil {
		return unverified(err)
	}

	return nil
}
