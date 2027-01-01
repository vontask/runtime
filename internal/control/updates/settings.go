package updates

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/schedule"
	"github.com/vontask/runtime/internal/update"
)

func loadSettings(
	ctx context.Context, source database.Source, now time.Time,
) (generated.UpdateSettings, calendar, error) {
	const statement = `
		SELECT revision, channel, automatic, pin_version, pin_until_release, time_zone, windows, batch_size,
			failure_limit, settle_seconds, snapshot_days, changed_at, author_kind, author_id, author_name
		FROM update_settings`

	var settings generated.UpdateSettings
	var windows []byte
	var pin *string
	var until bool
	var kind, name *string
	var author *uuid.UUID

	err := source.QueryRow(ctx, statement).Scan(
		&settings.Revision, &settings.Channel, &settings.Automatic, &pin, &until, &settings.TimeZone, &windows,
		&settings.BatchSize, &settings.FailureLimit, &settings.SettleSeconds, &settings.SnapshotDays,
		&settings.ChangedAt, &kind, &author, &name,
	)

	if err == nil {
		err = json.Unmarshal(windows, &settings.Windows)
	}

	if err != nil {
		return generated.UpdateSettings{}, calendar{}, fmt.Errorf("read update settings: %w", err)
	}

	if pin != nil {
		settings.Pin = &generated.UpdatePin{Version: *pin, UntilChannelRelease: until}
	}

	settings.ChangedBy = describeActor(kind, author, name)

	zone, err := time.LoadLocation(settings.TimeZone)

	if err != nil {
		return generated.UpdateSettings{}, calendar{}, fmt.Errorf("find the time zone of the update settings: %w", err)
	}

	plan := calendar{windows: settings.Windows, zone: zone}

	if open, next := plan.look(now); !open {
		settings.NextWindowAt = &next
	}

	return settings, plan, nil
}

func (handler *Handler) settings(ctx context.Context) (generated.UpdateSettings, error) {
	now, err := readClock(ctx, handler.pool)

	if err != nil {
		return generated.UpdateSettings{}, err
	}

	settings, _, err := loadSettings(ctx, handler.pool, now)

	return settings, err
}

// GetUpdateSettings returns the settings of the installation.
func (handler *Handler) GetUpdateSettings(w http.ResponseWriter, r *http.Request) {
	administer(w, r, http.StatusOK, handler.settings)
}

// SetUpdateSettings replaces the settings that the caller has read.
func (handler *Handler) SetUpdateSettings(w http.ResponseWriter, r *http.Request) {
	administer(w, r, http.StatusOK, func(ctx context.Context) (generated.UpdateSettings, error) {
		var body generated.UpdateSettingsPut

		if err := httpapi.Decode(r, &body); err != nil {
			return generated.UpdateSettings{}, err
		}

		if err := handler.examine(body); err != nil {
			return generated.UpdateSettings{}, err
		}

		err := handler.change(ctx, func(tx pgx.Tx) error { return replaceSettings(ctx, tx, body) })

		if err != nil {
			return generated.UpdateSettings{}, err
		}

		handler.stir()

		return handler.settings(ctx)
	})
}

// examine refuses what the contract cannot express.
func (handler *Handler) examine(body generated.UpdateSettingsPut) error {
	if _, err := schedule.LoadZone(body.TimeZone); err != nil {
		return err
	}

	if body.Pin == nil {
		return nil
	}

	pinned, err := update.ParseVersion(body.Pin.Version)

	if err != nil {
		return fault.Invalid("A pin names a released version such as 1.2.3 or 1.2.3-beta.1.")
	}

	if installed, err := update.ParseVersion(handler.options.Version); err == nil && pinned.Compare(installed) < 0 {
		return fault.Conflict(
			"downgrade_unsupported", "The pinned version is below the installed one, and Runtime never installs an older one.",
		)
	}

	return nil
}

func replaceSettings(ctx context.Context, tx pgx.Tx, body generated.UpdateSettingsPut) error {
	const statement = `
		UPDATE update_settings SET revision = revision + 1, channel = $2, automatic = $3, pin_version = $4,
			pin_until_release = $5, time_zone = $6, windows = $7, batch_size = $8, failure_limit = $9,
			settle_seconds = $10, snapshot_days = $11, changed_at = now(), author_kind = $12, author_id = $13,
			author_name = $14
		WHERE revision = $1`

	var pin *string
	var until bool

	if body.Pin != nil {
		pin, until = &body.Pin.Version, body.Pin.UntilChannelRelease
	}

	windows := body.Windows

	if windows == nil {
		windows = []generated.UpdateWindow{}
	}

	encoded, err := json.Marshal(windows)

	if err != nil {
		return fmt.Errorf("encode maintenance windows: %w", err)
	}

	settle := 60

	if body.SettleSeconds != nil {
		settle = *body.SettleSeconds
	}

	author := access.Current(ctx)

	tag, err := tx.Exec(
		ctx, statement, body.Revision, body.Channel, body.Automatic, pin, until, body.TimeZone, encoded,
		orDefault(body.BatchSize, 1), orDefault(body.FailureLimit, 1), settle, orDefault(body.SnapshotDays, 7),
		author.Kind, author.Identifier(), author.Name,
	)

	if err != nil {
		return fmt.Errorf("store update settings: %w", err)
	}

	if tag.RowsAffected() == 0 {
		return fault.Conflict(
			"update_settings_changed", "Somebody has changed the update settings since you read them. Read them again.",
		)
	}

	details := map[string]any{
		"channel": body.Channel, "automatic": body.Automatic, "pin": body.Pin, "timeZone": body.TimeZone,
		"windows": windows, "revision": body.Revision + 1,
	}

	if err := record(ctx, tx, "update.settings_changed", uuid.Nil, details); err != nil {
		return err
	}

	return announce(ctx, tx, "runtime.update_settings_changed", uuid.Nil)
}

// orDefault is for values that the contract keeps above zero.
func orDefault(value *int, fallback int) int {
	if value == nil {
		return fallback
	}

	return cmp.Or(*value, fallback)
}

// unpin ends a pin that waits for a release of the channel once there is one above it.
func (handler *Handler) unpin(ctx context.Context, tx pgx.Tx) error {
	const statement = `
		UPDATE update_settings SET revision = revision + 1, pin_version = NULL, pin_until_release = false,
			changed_at = now(), author_kind = $1, author_id = NULL, author_name = $2`

	ctx = access.Attach(ctx, access.System)

	found, err := handler.load(ctx, tx)

	if err != nil {
		return err
	}

	pin := found.settings.Pin

	if pin == nil || !pin.UntilChannelRelease {
		return nil
	}

	pinned, err := update.ParseVersion(pin.Version)

	if err != nil {
		return err
	}

	for _, release := range found.releases {
		offered := update.Channel(found.settings.Channel).Offers(release.parsed.Channel())

		if release.manifest == nil || !offered || release.parsed.Compare(pinned) <= 0 {
			continue
		}

		if _, err := tx.Exec(ctx, statement, access.System.Kind, access.System.Name); err != nil {
			return fmt.Errorf("end the pin: %w", err)
		}

		details := map[string]any{"pinEnded": pin.Version, "release": release.version, "channel": found.settings.Channel}

		if err := record(ctx, tx, "update.settings_changed", uuid.Nil, details); err != nil {
			return err
		}

		return announce(ctx, tx, "runtime.update_settings_changed", uuid.Nil)
	}

	return nil
}
