package storage

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
)

const (
	locationColumns = "kind, directory, endpoint, bucket, prefix"

	// batchSize bounds the recorded objects held in memory at once.
	batchSize = 1000

	// measureCount bounds the requests that one acceptance sends at once.
	measureCount = 16
)

// Location is where a profile keeps its objects. Two servers that disagree about it would not find each other's.
type Location struct {
	Kind string

	Directory string

	Endpoint string

	Bucket string

	Prefix string
}

func (location *Location) fields() []any {
	return []any{&location.Kind, &location.Directory, &location.Endpoint, &location.Bucket, &location.Prefix}
}

// outline describes the location for the audit log.
func (location *Location) outline() map[string]any {
	described := map[string]any{"kind": location.Kind}

	for name, value := range map[string]string{
		"directory": location.Directory, "endpoint": location.Endpoint, "bucket": location.Bucket,
		"prefix": location.Prefix,
	} {
		if value != "" {
			described[name] = value
		}
	}

	return described
}

// findLocation returns nil for a profile that has not been used yet.
func findLocation(ctx context.Context, source database.Source, name string, lock string) (*Location, error) {
	var found Location

	statement := "SELECT " + locationColumns + " FROM storage_profiles WHERE name = $1" + lock
	err := source.QueryRow(ctx, statement, name).Scan(found.fields()...)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read storage profile: %w", err)
	}

	return &found, nil
}

// admit checks the location before every use, because another server may have accepted a new one meanwhile.
func (place *place) admit(ctx context.Context) error {
	const record = `
		INSERT INTO storage_profiles (name, kind, directory, endpoint, bucket, prefix)
		VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT DO NOTHING`

	defined := place.profile
	location := defined.location
	found, err := findLocation(ctx, place.depot.pool, defined.name, "")

	if err != nil {
		return err
	}

	if found != nil && *found != location {
		return moved(defined.name)
	}

	place.mutex.Lock()

	claimed := place.claimed

	place.mutex.Unlock()

	if found != nil && claimed {
		return nil
	}

	// The location is recorded only after the store has answered, so a mistake in new settings can simply be corrected.
	if err := place.claim(ctx, true); err != nil {
		return Unavailable("storage_unavailable", "The storage could not complete the request. Try again.", err)
	}

	_, err = place.depot.pool.Exec(
		ctx, record, defined.name, location.Kind, location.Directory, location.Endpoint, location.Bucket,
		location.Prefix,
	)

	if err != nil {
		return fmt.Errorf("record storage profile: %w", err)
	}

	found, err = findLocation(ctx, place.depot.pool, defined.name, "")

	if err != nil {
		return err
	}

	// Another server may have been first with other settings.
	if found == nil || *found != location {
		return moved(defined.name)
	}

	place.mutex.Lock()

	place.claimed = true

	place.mutex.Unlock()

	return nil
}

func moved(name string) error {
	return fault.New(
		http.StatusServiceUnavailable, "storage_moved",
		"The storage profile "+name+" has a new location, which an administrator has to accept first.",
	)
}

// Moved returns the names of profiles whose location differs from the recorded one.
func (depot *Depot) Moved(ctx context.Context) ([]string, error) {
	recorded, err := depot.locations(ctx)

	if err != nil {
		return nil, err
	}

	var names []string

	for _, name := range depot.names() {
		if found, known := recorded[name]; known && found != depot.profiles[name].location {
			names = append(names, name)
		}
	}

	return names, nil
}

func (depot *Depot) locations(ctx context.Context) (map[string]Location, error) {
	rows, err := depot.pool.Query(ctx, "SELECT name, "+locationColumns+" FROM storage_profiles")

	if err != nil {
		return nil, fmt.Errorf("read storage profiles: %w", err)
	}

	var name string
	var location Location

	found := map[string]Location{}

	_, err = pgx.ForEachRow(rows, append([]any{&name}, location.fields()...), func() error {
		found[name] = location

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("read storage profiles: %w", err)
	}

	return found, nil
}

// Accept records a profile's new location after finding every recorded object there with the right size.
func (depot *Depot) Accept(ctx context.Context, name string) error {
	defined := depot.profiles[name]

	if defined == nil {
		return fault.Missing("storage profile")
	}

	previous, err := findLocation(ctx, depot.pool, name, "")

	if err != nil {
		return err
	}

	if previous == nil || *previous == defined.location {
		return fault.Conflict(
			"storage_unmoved",
			"The settings of the server that answered do not move this profile. Send the request to one that has the new settings.",
		)
	}

	for _, place := range depot.active(name) {
		if err := place.claim(ctx, false); err != nil {
			return Unavailable("storage_unavailable", "The new location cannot be used. Check the profile.", err)
		}
	}

	count, err := depot.compare(ctx, defined)

	if err != nil {
		return err
	}

	return database.Transact(ctx, depot.pool, func(tx pgx.Tx) error {
		return depot.relocate(ctx, tx, defined, *previous, count)
	})
}

func (depot *Depot) relocate(
	ctx context.Context,
	tx pgx.Tx,
	defined *profile,
	previous Location,
	count int64,
) error {
	const statement = `
		UPDATE storage_profiles SET kind = $2, directory = $3, endpoint = $4, bucket = $5, prefix = $6,
			recorded_at = now() WHERE name = $1`

	location := defined.location
	found, err := findLocation(ctx, tx, defined.name, " FOR UPDATE")

	if err != nil {
		return err
	}

	if found == nil || *found != previous {
		return fault.Conflict("storage_changed", "Somebody else accepted another location meanwhile.")
	}

	_, err = tx.Exec(
		ctx, statement, defined.name, location.Kind, location.Directory, location.Endpoint, location.Bucket,
		location.Prefix,
	)

	if err != nil {
		return fmt.Errorf("move storage profile: %w", err)
	}

	return audit.Write(ctx, tx, audit.Record{
		Action: "storage.accepted",
		Kind:   "storage",
		Details: map[string]any{
			"profile": defined.name, "from": previous.outline(), "to": location.outline(), "objects": count,
		},
	})
}

// compare looks for every recorded object of a profile and returns how many there are.
func (depot *Depot) compare(ctx context.Context, defined *profile) (int64, error) {
	const from = " AS held WHERE key > $2 ORDER BY key LIMIT $3"

	type entry struct {
		Key string

		Size int64
	}

	var total int64
	var missing, different atomic.Int64

	for _, purpose := range purposes {
		holding, held := depot.holdings[purpose]

		if !held {
			continue
		}

		place := defined.places[purpose]
		position := ""

		for {
			rows, err := depot.pool.Query(
				ctx, "SELECT key, size FROM ("+holding.Live+")"+from, defined.name, position, batchSize,
			)

			if err != nil {
				return 0, fmt.Errorf("list recorded objects: %w", err)
			}

			entries, err := pgx.CollectRows(rows, pgx.RowToStructByPos[entry])

			if err != nil {
				return 0, fmt.Errorf("list recorded objects: %w", err)
			}

			if len(entries) == 0 {
				break
			}

			if place == nil {
				return 0, fault.Conflict(
					"storage_incomplete", "The profile holds objects of a purpose for which it has no credentials now.",
				).Detailed(map[string]any{"purpose": string(purpose)})
			}

			total += int64(len(entries))
			position = entries[len(entries)-1].Key

			err = distribute(entries, func(entry entry) error {
				size, err := place.backend.Measure(ctx, entry.Key)

				switch {
				case errors.Is(err, asset.ErrMissing):
					missing.Add(1)
				case err != nil:
					return err
				case size != entry.Size:
					different.Add(1)
				}

				return nil
			})

			if err != nil {
				return 0, Unavailable("storage_unavailable", "The new location could not be compared. Try again.", err)
			}
		}
	}

	if missing.Load()+different.Load() > 0 {
		return 0, fault.Conflict(
			"storage_incomplete", "The new location does not hold every recorded object, so nothing was changed.",
		).Detailed(map[string]any{
			"objects": total, "missing": missing.Load(), "different": different.Load(),
		})
	}

	return total, nil
}

// distribute works on several items at once and returns the first error after every worker has ended.
func distribute[Item any](items []Item, work func(Item) error) error {
	var next atomic.Int64
	var once sync.Once
	var group sync.WaitGroup
	var failure error

	for range min(measureCount, len(items)) {
		group.Go(func() {
			for {
				index := next.Add(1) - 1

				if index >= int64(len(items)) {
					return
				}

				if err := work(items[index]); err != nil {
					once.Do(func() {
						failure = err
					})

					// The other workers find nothing left to do.
					next.Store(int64(len(items)))

					return
				}
			}
		})
	}

	group.Wait()

	return failure
}
