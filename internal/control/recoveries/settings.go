package recoveries

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/events"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/schedule"
	"github.com/vontask/runtime/internal/control/settings"
)

// state is the row of settings with what only the server uses.
type state struct {
	generated.RecoverySettings

	enabled *time.Time

	overdue *time.Time

	restored *time.Time

	now time.Time
}

func loadState(ctx context.Context, source database.Source, lock string) (state, error) {
	statement := `
		SELECT revision, mode, schedule, time_zone, keep_count, overdue_hours, next_run_at, enabled_at, overdue_since,
			restored_at, changed_at, author_kind, author_id, author_name, clock_timestamp()
		FROM recovery_settings` + lock

	var found state
	var kind, name *string
	var author *uuid.UUID

	err := source.QueryRow(ctx, statement).Scan(
		&found.Revision, &found.Mode, &found.Schedule, &found.TimeZone, &found.Keep, &found.OverdueHours,
		&found.NextRunAt, &found.enabled, &found.overdue, &found.restored, &found.ChangedAt, &kind, &author, &name,
		&found.now,
	)

	if err != nil {
		return state{}, fmt.Errorf("read recovery settings: %w", err)
	}

	if kind != nil && name != nil {
		found.ChangedBy = &generated.Actor{Kind: generated.ActorKind(*kind), ID: author, Name: *name}
	}

	return found, nil
}

// watched returns the places whose last success decides whether a backup is overdue.
func (state state) watched(configured settings.Recovery) []string {
	switch state.Mode {
	case generated.RecoveryManaged:
		return configured.Destinations()
	case generated.RecoveryExternal:
		return []string{string(generated.RecoveryPlaceExternal)}
	default:
		return nil
	}
}

// late reports whether a place has gone without a success for too long. It counts from when the mode was chosen.
func (state state) late(success *time.Time) bool {
	from := state.enabled

	if success != nil && (from == nil || success.After(*from)) {
		from = success
	}

	return from != nil && state.now.Sub(*from) > time.Duration(state.OverdueHours)*time.Hour
}

// GetRecovery returns the overview of the installation.
func (handler *Handler) GetRecovery(w http.ResponseWriter, r *http.Request) {
	administer(w, r, http.StatusOK, handler.overview)
}

func (handler *Handler) overview(ctx context.Context) (generated.RecoveryOverview, error) {
	found, err := loadState(ctx, handler.pool, "")

	if err != nil {
		return generated.RecoveryOverview{}, err
	}

	overview := generated.RecoveryOverview{
		Settings: found.RecoverySettings, Recipients: append([]string{}, handler.options.Settings.Recipients...),
		Destinations: []generated.RecoveryDestination{}, Notices: []generated.RecoveryNotice{},
		OverdueSince: found.overdue, RestoredAt: found.restored,
	}

	overview.Signer, err = findSigner(ctx, handler.pool)

	if err != nil {
		return generated.RecoveryOverview{}, err
	}

	names := handler.options.Settings.Destinations()

	if found.Mode == generated.RecoveryExternal {
		names = append(names, string(generated.RecoveryPlaceExternal))
	}

	successes, err := findSuccesses(ctx, handler.pool)

	if err != nil {
		return generated.RecoveryOverview{}, err
	}

	for _, name := range names {
		described := generated.RecoveryDestination{
			Name: generated.RecoveryPlace(name), Location: handler.locate(name), LastSuccessAt: successes[name],
		}

		described.LastRun, err = findLast(ctx, handler.pool, name)

		if err != nil {
			return generated.RecoveryOverview{}, err
		}

		overview.Destinations = append(overview.Destinations, described)
	}

	handler.assess(&overview, found, successes)

	return overview, nil
}

// assess adds everything that puts the backups at risk.
func (handler *Handler) assess(overview *generated.RecoveryOverview, found state, successes map[string]*time.Time) {
	warn := func(code string, message string) {
		overview.Notices = append(overview.Notices, generated.RecoveryNotice{Code: code, Message: message})
	}

	if found.restored != nil {
		warn("restored", "This installation was restored from a backup, which switched scheduled backups off. Choose a "+
			"mode once it has taken the place of the original.")
	}

	if found.Mode == generated.RecoveryDisabled {
		warn("backups_disabled", "Nothing backs up Runtime, or watches whether another tool does.")
	}

	if found.Mode == generated.RecoveryManaged {
		if err := handler.ready(); err != nil {
			var missing *fault.Error

			if errors.As(err, &missing) {
				warn(missing.Code, missing.Message)
			}
		}
	}

	for _, name := range found.watched(handler.options.Settings) {
		if found.late(successes[name]) {
			overview.Overdue = true
		}
	}

	if overview.Overdue {
		warn("backup_overdue", "At least one destination has no recent backup.")
	}

	for _, destination := range overview.Destinations {
		if destination.LastRun != nil && destination.LastRun.State == generated.RecoveryRunFailed {
			warn("backup_failed", "The last backup to at least one destination failed.")

			break
		}
	}
}

// locate describes a destination without credentials.
func (handler *Handler) locate(name string) string {
	configured := handler.options.Settings

	switch {
	case name == settings.DestinationLocal:
		return configured.Directory
	case name == settings.DestinationRemote && configured.Remote != nil:
		return strings.TrimSpace(configured.Remote.Endpoint + " " + path.Join(configured.Remote.Bucket, configured.Remote.Prefix))
	default:
		return "Reported by another tool"
	}
}

// ready refuses backups that nobody could read, or that have nowhere to go.
func (handler *Handler) ready() error {
	if len(handler.options.Settings.Recipients) == 0 {
		return fault.Conflict(
			"recovery_recipient_missing",
			"The server has no public recovery key, so nobody could read a backup. Create one with runtime-server "+
				"recovery keygen and set RUNTIME_RECOVERY_RECIPIENTS.",
		)
	}

	if len(handler.options.Settings.Destinations()) == 0 {
		return fault.Conflict(
			"recovery_destination_missing",
			"The server has no destination for backups. Set RUNTIME_RECOVERY_DIRECTORY or RUNTIME_RECOVERY_S3_BUCKET.",
		)
	}

	return nil
}

// SetRecoverySettings replaces the settings that the caller has read.
func (handler *Handler) SetRecoverySettings(w http.ResponseWriter, r *http.Request) {
	administer(w, r, http.StatusOK, func(ctx context.Context) (generated.RecoveryOverview, error) {
		var body generated.RecoverySettingsPut

		if err := httpapi.Decode(r, &body); err != nil {
			return generated.RecoveryOverview{}, err
		}

		if body.Mode == generated.RecoveryManaged {
			if err := handler.ready(); err != nil {
				return generated.RecoveryOverview{}, err
			}
		}

		err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
			return replaceSettings(ctx, tx, body)
		})

		if err != nil {
			return generated.RecoveryOverview{}, err
		}

		handler.stir()

		return handler.overview(ctx)
	})
}

func replaceSettings(ctx context.Context, tx pgx.Tx, body generated.RecoverySettingsPut) error {
	const statement = `
		UPDATE recovery_settings SET revision = revision + 1, mode = $1, schedule = $2, time_zone = $3, keep_count = $4,
			overdue_hours = $5, next_run_at = $6, enabled_at = CASE WHEN $1 = 'disabled' THEN NULL
				WHEN mode = $1 THEN enabled_at ELSE clock_timestamp() END, overdue_since = NULL, restored_at = NULL,
			changed_at = now(), author_kind = $7, author_id = $8, author_name = $9`

	found, err := loadState(ctx, tx, " FOR UPDATE")

	if err != nil {
		return err
	}

	if found.Revision != body.Revision {
		return fault.Conflict(
			"recovery_settings_changed", "Somebody has changed the backup settings since you read them. Read them again.",
		)
	}

	next, err := schedule.NextRun(body.Schedule, body.TimeZone, found.now, body.Mode == generated.RecoveryManaged)

	if err != nil {
		return err
	}

	author := access.Current(ctx)

	_, err = tx.Exec(
		ctx, statement, body.Mode, body.Schedule, body.TimeZone, body.Keep, body.OverdueHours, next, author.Kind,
		author.Identifier(), author.Name,
	)

	if err != nil {
		return fmt.Errorf("store recovery settings: %w", err)
	}

	err = record(ctx, tx, audit.Record{Action: "recovery.settings_changed", Details: map[string]any{
		"mode": body.Mode, "schedule": body.Schedule, "timeZone": body.TimeZone, "keep": body.Keep,
		"overdueHours": body.OverdueHours, "revision": body.Revision + 1,
	}})

	if err != nil {
		return err
	}

	return events.Broadcast(ctx, tx, "runtime.backup_settings_changed", uuid.Nil)
}
