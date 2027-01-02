package recovery

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/asset"
)

// patience is how long an object without a manifest is left alone. Something may still be writing it.
const patience = 24 * time.Hour

// Listing holds the backups of a source, newest first.
type Listing struct {
	Manifests []Manifest

	// Refused counts manifests that are damaged, or that the trusted key did not sign.
	Refused int
}

// List reads every manifest below a prefix. An empty prefix covers every installation.
func List(ctx context.Context, source Source, prefix string, trusted string) (Listing, error) {
	var listing Listing
	var keys []string

	err := source.Walk(ctx, prefix, func(found []string) error {
		for _, key := range found {
			if manifestPattern.MatchString(key) {
				keys = append(keys, key)
			}
		}

		return nil
	})

	if err != nil {
		return Listing{}, err
	}

	for _, key := range keys {
		content, err := Read(ctx, source, key)

		if errors.Is(err, asset.ErrMissing) {
			continue
		}

		if err != nil {
			return Listing{}, err
		}

		manifest, err := Parse(key, content, trusted)

		if err != nil {
			listing.Refused++

			continue
		}

		listing.Manifests = append(listing.Manifests, manifest)
	}

	slices.SortFunc(listing.Manifests, func(first Manifest, second Manifest) int {
		return second.CreatedAt.Compare(first.CreatedAt)
	})

	return listing, nil
}

// Known returns the assets that authentic backups hold, by their names.
func (listing Listing) Known() map[string]Object {
	known := map[string]Object{}

	for _, manifest := range listing.Manifests {
		for _, object := range manifest.Objects {
			if name := NameOf(object.Key); object.Kind == KindAsset && known[name].Key == "" {
				known[name] = object
			}
		}
	}

	return known
}

// Pruning is the result of a retention.
type Pruning struct {
	Backups int

	Objects int

	// Withheld says that a manifest could not be read, so nothing was deleted that its backup could need.
	Withheld bool
}

// Prune keeps the newest backups and removes what none of them needs. It deletes a manifest before its objects, so an
// interruption never leaves a backup that looks complete and is not. What it then leaves behind, a later call removes.
func (vault Vault) Prune(ctx context.Context, installation uuid.UUID, trusted string, keep int) (Pruning, error) {
	prefix := installation.String()
	listing, err := List(ctx, vault, path.Join(prefix, "backups"), trusted)

	if err != nil {
		return Pruning{}, err
	}

	result := Pruning{Withheld: listing.Refused > 0}
	needed, released := map[string]bool{}, map[string]bool{}

	for index, manifest := range listing.Manifests {
		for _, object := range manifest.Objects {
			if index < max(keep, 1) {
				needed[object.Key] = true
			} else {
				released[object.Key] = true
			}
		}

		if index < max(keep, 1) {
			needed[ManifestKey(installation, manifest.ID)] = true

			continue
		}

		if err := vault.Discard(ctx, ManifestKey(installation, manifest.ID)); err != nil {
			return result, fmt.Errorf("remove an old backup: %w", err)
		}

		result.Backups++
	}

	var unwanted []string

	before := time.Now().Add(-patience)

	err = vault.Walk(ctx, prefix, func(keys []string) error {
		for _, key := range keys {
			shared := !strings.HasPrefix(key, path.Join(prefix, "backups")+"/")

			// Only keys that this program created are considered, and never a manifest that it cannot read.
			if needed[key] || manifestPattern.MatchString(key) {
				continue
			}

			// Anything that a readable manifest does not name could belong to the one that cannot be read.
			if result.Withheld && (shared || !released[key]) {
				continue
			}

			if at, valid := creation(key); released[key] || (valid && at.Before(before)) {
				unwanted = append(unwanted, key)
			}
		}

		return nil
	})

	if err != nil {
		return result, err
	}

	for _, key := range unwanted {
		if err := vault.Discard(ctx, key); err != nil {
			return result, fmt.Errorf("remove an unused object: %w", err)
		}

		result.Objects++
	}

	_, err = vault.Sweep(ctx, prefix, before, func(context.Context, string) (bool, error) {
		return false, nil
	})

	return result, err
}

// creation returns when a key was made, from the ID that every key of this program contains.
func creation(key string) (time.Time, bool) {
	first, rest, _ := strings.Cut(path.Base(key), ".")
	text := first

	if path.Base(path.Dir(key)) != "backups" {
		text = rest
	}

	id, err := uuid.Parse(text)

	if err != nil || id.Version() != 7 {
		return time.Time{}, false
	}

	return time.Unix(id.Time().UnixTime()), true
}
