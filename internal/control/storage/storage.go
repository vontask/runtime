// Package storage gives each purpose its own view of the configured storage profiles. Only this package holds the
// credentials.
package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/settings"
)

const (
	kindLocal = "local"

	kindRemote = "s3"
)

// purposes lists what may use storage, in the order in which it is shown.
var purposes = []asset.Purpose{
	asset.PurposeAssets, asset.PurposeTransfers, asset.PurposeBackups, asset.PurposeImports,
}

// Holding finds the objects that the database records for a purpose. Both are SELECT statements whose only parameter is
// the profile's name.
type Holding struct {
	// Live returns the key and size of every object that must exist.
	Live string

	// Known returns every key that may exist, including those of unfinished uploads and pending deletions.
	Known string
}

// Options are the settings that define the profiles.
type Options struct {
	Assets settings.Assets

	Storage settings.Storage

	// Origin is the public address of the dashboard, which a bucket has to allow for direct uploads.
	Origin string

	// Holdings belong to the domains that store something. A purpose without one cannot be checked for lost objects.
	Holdings map[asset.Purpose]Holding
}

// Depot owns every profile. Give a domain the Shelf of its purpose, never the Depot.
type Depot struct {
	pool *pgxpool.Pool

	logger *slog.Logger

	origin string

	holdings map[asset.Purpose]Holding

	profiles map[string]*profile

	assigned map[asset.Purpose]string

	// replica names the objects of this process's self-tests, so that repeating one replaces what it left behind.
	replica uuid.UUID
}

type profile struct {
	name string

	location Location

	// direct says that the operator allows direct uploads.
	direct bool

	// workspaces lists who may use the profile for imports. Nil means every workspace.
	workspaces []uuid.UUID

	places map[asset.Purpose]*place
}

// New prepares the profiles. It creates local directories and sends nothing.
func New(pool *pgxpool.Pool, options Options, logger *slog.Logger) (*Depot, error) {
	depot := &Depot{
		pool: pool, logger: logger, origin: options.Origin, holdings: options.Holdings,
		profiles: map[string]*profile{}, assigned: maps.Clone(options.Storage.Purposes), replica: uuid.New(),
	}

	if depot.assigned == nil {
		depot.assigned = map[asset.Purpose]string{}
	}

	for name, configured := range options.Storage.Profiles {
		if err := depot.define(name, configured, false); err != nil {
			return nil, err
		}
	}

	legacy := settings.Profile{Directory: options.Assets.Directory}

	if remote := options.Assets.Remote; remote != nil {
		legacy = settings.Profile{Remotes: map[asset.Purpose]asset.Access{asset.PurposeAssets: *remote}}
	}

	if legacy.Directory == "" && legacy.Remotes == nil {
		return depot, nil
	}

	depot.assigned[asset.PurposeAssets] = settings.ProfileAssets

	return depot, depot.define(settings.ProfileAssets, legacy, true)
}

// define adds a profile. A plain one comes from the settings for assets alone and has keys without a purpose.
func (depot *Depot) define(name string, configured settings.Profile, plain bool) error {
	defined := &profile{
		name: name, direct: configured.Direct, workspaces: configured.Workspaces, places: map[asset.Purpose]*place{},
	}

	stock := func(purpose asset.Purpose, backend asset.Backend) {
		defined.places[purpose] = &place{
			depot: depot, profile: defined, purpose: purpose, backend: backend, plain: plain,
		}
	}

	for purpose, access := range configured.Remotes {
		defined.location = Location{
			Kind: kindRemote, Endpoint: strings.TrimRight(access.Endpoint, "/"), Bucket: access.Bucket,
			Prefix: access.Prefix,
		}

		stock(purpose, asset.NewRemote(access))
	}

	if configured.Directory != "" {
		directory, err := filepath.Abs(configured.Directory)

		if err != nil {
			return fmt.Errorf("locate storage profile %s: %w", name, err)
		}

		store, err := asset.NewLocal(directory)

		if err != nil {
			return fmt.Errorf("open storage profile %s: %w", name, err)
		}

		defined.location = Location{Kind: kindLocal, Directory: directory}

		for _, purpose := range purposes {
			if purpose == asset.PurposeAssets || (!plain && purpose != asset.PurposeImports) {
				stock(purpose, store)
			}
		}
	}

	depot.profiles[name] = defined

	return nil
}

// Shelf returns the only access to storage that the code of a purpose gets.
func (depot *Depot) Shelf(purpose asset.Purpose) *Shelf {
	return &Shelf{depot: depot, purpose: purpose}
}

// active returns the places that this configuration uses. A directory needs no credentials, so its places count only
// when a purpose is assigned to it.
func (depot *Depot) active(names ...string) []*place {
	var found []*place

	for _, name := range names {
		defined := depot.profiles[name]

		for _, purpose := range purposes {
			place := defined.places[purpose]

			if place != nil && (defined.location.Kind == kindRemote || depot.assigned[purpose] == name) {
				found = append(found, place)
			}
		}
	}

	return found
}

// Origins returns where browsers send parts themselves, which the policy of the dashboard has to allow.
func (depot *Depot) Origins() []string {
	var origins []string

	for _, place := range depot.active(depot.names()...) {
		if !place.profile.direct || place.purpose == asset.PurposeImports {
			continue
		}

		origin := place.backend.Origin()

		if origin != "" && !slices.Contains(origins, origin) {
			origins = append(origins, origin)
		}
	}

	return origins
}

func (depot *Depot) names() []string {
	return slices.Sorted(maps.Keys(depot.profiles))
}

// Shelf is the storage of one purpose. It never returns credentials and reaches no other purpose's objects.
type Shelf struct {
	depot *Depot

	purpose asset.Purpose
}

// Assigned reports whether the operator chose a profile for new objects.
func (shelf *Shelf) Assigned() bool {
	return shelf.depot.assigned[shelf.purpose] != ""
}

// Assign returns the place for a new object. Record its Profile and the object's key together, because the assignment
// can change.
func (shelf *Shelf) Assign(ctx context.Context) (Place, error) {
	return shelf.Find(ctx, shelf.depot.assigned[shelf.purpose])
}

// Find returns the place of an existing object, or of an import, by the name of its profile.
func (shelf *Shelf) Find(ctx context.Context, profile string) (Place, error) {
	defined := shelf.depot.profiles[profile]

	if defined == nil || defined.places[shelf.purpose] == nil {
		return Place{}, shelf.missing(profile)
	}

	return defined.places[shelf.purpose].open(ctx)
}

func (shelf *Shelf) missing(profile string) error {
	code, message := "storage_missing", "This installation has no storage configured for "+string(shelf.purpose)+"."

	if shelf.purpose == asset.PurposeAssets {
		code, message = "asset_storage_missing", "This installation has no asset storage configured."
	}

	if profile != "" {
		message = "The storage profile " + profile + " is not configured for " + string(shelf.purpose) + "."
	}

	return fault.New(http.StatusServiceUnavailable, code, message)
}

// Unavailable reports a failure of storage. It keeps an error that already says what is wrong.
func Unavailable(code string, message string, err error) error {
	var known *fault.Error

	if errors.As(err, &known) {
		return err
	}

	return fault.Unavailable(code, message, err)
}
