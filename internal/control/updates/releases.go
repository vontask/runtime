package updates

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/update"
	"github.com/vontask/runtime/internal/update/trust"
)

// verification is what a check learnt about one release.
type verification struct {
	published update.Published
	manifest  *update.Manifest
	signature *trust.Signature
	refusal   *string
}

// CheckUpdates looks for releases at once.
func (handler *Handler) CheckUpdates(w http.ResponseWriter, r *http.Request) {
	administer(w, r, http.StatusOK, func(ctx context.Context) (generated.UpdateOverview, error) {
		if err := handler.survey(ctx, true); err != nil {
			return generated.UpdateOverview{}, err
		}

		handler.stir()

		return handler.overview(ctx)
	})
}

// survey reads the published releases and verifies each one that is not known as genuine yet.
func (handler *Handler) survey(ctx context.Context, requested bool) error {
	const begin = "UPDATE update_checks SET attempted_at = now()"

	const fail = "UPDATE update_checks SET failure_code = $1, failure_message = $2"

	if _, err := handler.pool.Exec(ctx, begin); err != nil {
		return fmt.Errorf("record the check for updates: %w", err)
	}

	found, err := handler.inspect(ctx)

	if err == nil {
		err = handler.change(ctx, func(tx pgx.Tx) error { return handler.keep(ctx, tx, found, requested) })
	}

	if !errors.Is(err, update.ErrUnavailable) {
		return err
	}

	const code, message = "update_source_unavailable", "The releases of Runtime could not be read."

	if _, failure := handler.pool.Exec(ctx, fail, code, message); failure != nil {
		return fmt.Errorf("record the failed check for updates: %w", failure)
	}

	return fault.Unavailable(code, message, err)
}

func (handler *Handler) inspect(ctx context.Context) ([]verification, error) {
	if handler.options.Source == nil {
		return nil, update.ErrUnavailable
	}

	published, err := handler.options.Source.List(ctx)

	if err != nil {
		return nil, err
	}

	known, err := loadReleases(ctx, handler.pool)

	if err != nil {
		return nil, err
	}

	var found []verification

	for _, release := range published {
		item := verification{published: release}

		// Published files never change. A release that was refused is examined again, because the reason may have been
		// an upload that had not finished.
		genuine := slices.ContainsFunc(known, func(stored publication) bool {
			return stored.version == release.Version && stored.manifest != nil
		})

		if !genuine {
			if err := handler.verify(ctx, &item); err != nil {
				return nil, err
			}
		}

		found = append(found, item)
	}

	return found, nil
}

func (handler *Handler) verify(ctx context.Context, item *verification) error {
	version := item.published.Version
	manifest, signature, err := trust.Obtain(ctx, handler.options.Source, handler.options.Verifier, version)

	if err == nil {
		item.manifest, item.signature = &manifest, &signature

		return nil
	}

	// A file that is missing belongs to the release, while a source that does not answer says nothing about it.
	if errors.Is(err, update.ErrUnavailable) && !errors.Is(err, update.ErrMissing) {
		return err
	}

	handler.options.Logger.Warn("A release was refused.", "version", version, "error", err)

	item.refusal = new("The release could not be verified as genuine.")

	if errors.Is(err, update.ErrMissing) {
		item.refusal = new("The release has no signed manifest.")
	}

	return nil
}

func (handler *Handler) keep(ctx context.Context, tx pgx.Tx, found []verification, requested bool) error {
	const store = `
		INSERT INTO update_releases (version, channel, published_at, notes_url, manifest, signature, refusal)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (version) DO UPDATE SET manifest = excluded.manifest, signature = excluded.signature,
			refusal = excluded.refusal, published_at = excluded.published_at, notes_url = excluded.notes_url
		WHERE update_releases.manifest IS NULL`

	const forget = "DELETE FROM update_releases WHERE NOT version = ANY ($1)"

	const finish = `
		UPDATE update_checks SET succeeded_at = now(), failure_code = NULL, failure_message = NULL`

	const announced = "UPDATE update_checks SET announced = $1"

	versions := make([]string, 0, len(found))

	for _, item := range found {
		versions = append(versions, item.published.Version)

		if item.manifest == nil && item.refusal == nil {
			continue
		}

		version, err := update.ParseVersion(item.published.Version)

		if err != nil {
			return err
		}

		_, err = tx.Exec(
			ctx, store, item.published.Version, version.Channel(), item.published.PublishedAt, item.published.NotesURL,
			item.manifest, item.signature, item.refusal,
		)

		if err != nil {
			return fmt.Errorf("store release: %w", err)
		}
	}

	// A release that was withdrawn must not be offered any longer.
	if _, err := tx.Exec(ctx, forget, versions); err != nil {
		return fmt.Errorf("remove withdrawn releases: %w", err)
	}

	if _, err := tx.Exec(ctx, finish); err != nil {
		return fmt.Errorf("record the check for updates: %w", err)
	}

	if requested {
		if err := record(ctx, tx, "update.checked", uuid.Nil, map[string]any{"releases": len(found)}); err != nil {
			return err
		}
	}

	if err := handler.unpin(ctx, tx); err != nil {
		return err
	}

	state, err := handler.load(ctx, tx)

	if err != nil {
		return err
	}

	available := state.available()

	if available == nil || (state.check.announced != nil && *state.check.announced == available.version) {
		return nil
	}

	if _, err := tx.Exec(ctx, announced, available.version); err != nil {
		return fmt.Errorf("record the announced release: %w", err)
	}

	return announce(ctx, tx, "runtime.update_available", uuid.Nil)
}

// ListUpdateReleases returns what the last check found.
func (handler *Handler) ListUpdateReleases(
	w http.ResponseWriter, r *http.Request, params generated.ListUpdateReleasesParams,
) {
	administer(w, r, http.StatusOK, func(ctx context.Context) (generated.UpdateReleasePage, error) {
		limit := httpapi.Limit(params.Limit)
		after, err := httpapi.Position[string](params.Cursor)

		if err != nil {
			return generated.UpdateReleasePage{}, err
		}

		found, err := handler.load(ctx, handler.pool)

		if err != nil {
			return generated.UpdateReleasePage{}, err
		}

		var last *update.Version

		if after != nil {
			parsed, err := update.ParseVersion(*after)

			if err != nil {
				return generated.UpdateReleasePage{}, fault.Invalid("The cursor is not valid.")
			}

			last = &parsed
		}

		var items []generated.UpdateRelease

		for _, release := range found.releases {
			hidden := params.Channel != nil && !update.Channel(*params.Channel).Offers(release.parsed.Channel())

			if !hidden && (last == nil || release.parsed.Compare(*last) < 0) && len(items) <= limit {
				items = append(items, found.describe(release))
			}
		}

		key := func(item generated.UpdateRelease) string { return item.Version }
		items, next, err := httpapi.Paginate(items, limit, key)

		return generated.UpdateReleasePage{Items: items, NextCursor: next}, err
	})
}

// GetUpdateRelease returns one release with what its manifest says.
func (handler *Handler) GetUpdateRelease(w http.ResponseWriter, r *http.Request, version generated.ReleaseVersion) {
	administer(w, r, http.StatusOK, func(ctx context.Context) (generated.UpdateReleaseDetail, error) {
		found, err := handler.load(ctx, handler.pool)

		if err != nil {
			return generated.UpdateReleaseDetail{}, err
		}

		release := found.find(version)

		if release == nil {
			return generated.UpdateReleaseDetail{}, fault.Missing("release")
		}

		detail := generated.UpdateReleaseDetail{
			Release: found.describe(*release), Artifacts: []generated.UpdateArtifact{},
		}

		if release.manifest == nil {
			return detail, nil
		}

		manifest, signature := release.manifest, release.signature

		detail.MinimumSource = &manifest.MinimumSource
		detail.ProtocolMinimum, detail.ProtocolMaximum = &manifest.Protocol.Minimum, &manifest.Protocol.Maximum
		detail.MigrationLevel = &manifest.Migrations.Level
		detail.PendingMigrations = new(len(manifest.Pending(found.applied)))
		detail.Signature = &generated.UpdateSignature{
			Repository: signature.Repository, Workflow: signature.Workflow, Commit: signature.Commit,
			VerifiedAt: signature.VerifiedAt,
		}

		for _, archive := range manifest.Archives {
			detail.Artifacts = append(detail.Artifacts, generated.UpdateArtifact{
				Kind: generated.UpdateArtifactArchive, Name: archive.Name, Digest: "sha256:" + archive.SHA256,
				Platform: new(archive.System + "/" + archive.Architecture), SizeBytes: &archive.Size,
			})
		}

		for _, image := range manifest.Images {
			detail.Artifacts = append(detail.Artifacts, generated.UpdateArtifact{
				Kind: generated.UpdateArtifactImage, Name: image.Repository, Digest: image.Digest,
			})
		}

		slices.SortFunc(detail.Artifacts, func(first, second generated.UpdateArtifact) int {
			return strings.Compare(first.Name, second.Name)
		})

		return detail, nil
	})
}
