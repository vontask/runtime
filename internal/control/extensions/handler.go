package extensions

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/build"
	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/secrets"
)

const archiveCacheBytes = 64 << 20

// VersionUser names something that still depends on one package version.
type VersionUser struct {
	Kind   string
	ID     uuid.UUID
	Name   string
	Detail string
}

// VersionUsage reports uses of a package version beyond the activations and active theme that this package knows.
type VersionUsage interface {
	VersionUsers(ctx context.Context, source database.Source, versionID uuid.UUID) ([]VersionUser, error)
}

// Options carries what the extension endpoints need from the server.
type Options struct {
	// Version is the running server version. Development builds have no release version.
	Version string

	// Origin is the public scheme and host, used in package content security policies.
	Origin string

	// Disabled makes this process behave as though extensions are switched off, without changing the database.
	Disabled bool

	// Usage reports additional users of a package version when one is removed.
	Usage VersionUsage

	// Gate judges administrative changes to activations and approvals, as grants do.
	Gate access.Gate

	// Vault seals secret activation settings and opens them for dispatch. Secret settings cannot be written without it.
	Vault *secrets.Vault

	// Lifecycle receives bounded activate and deactivate calls after activation changes.
	Lifecycle LifecycleCaller
}

// LifecycleCaller invokes the lifecycle handler of an activation's running backend when it exists.
type LifecycleCaller interface {
	Lifecycle(ctx context.Context, workspace uuid.UUID, activation uuid.UUID, event string) error
}

func (handler *Handler) notifyLifecycle(
	ctx context.Context, workspace uuid.UUID, activation uuid.UUID, event string,
) {
	if handler.options.Lifecycle == nil || event == "" {
		return
	}

	_ = handler.options.Lifecycle.Lifecycle(context.WithoutCancel(ctx), workspace, activation, event)
}

// Handler serves extension endpoints and package files.
type Handler struct {
	pool    *pgxpool.Pool
	options Options
	cache   *archiveCache
}

// NewHandler builds a handler. It starts nothing.
func NewHandler(pool *pgxpool.Pool, options Options) *Handler {
	if options.Version == "" {
		options.Version = build.Version()
	}

	return &Handler{pool: pool, options: options, cache: newArchiveCache(archiveCacheBytes)}
}

type stateRecord struct {
	Enabled            bool
	SignaturesRequired bool
	ActiveThemeID      *uuid.UUID
	Revision           int64
	ChangedAt          *time.Time
	AuthorKind         *string
	AuthorID           *uuid.UUID
	AuthorName         *string
}

func requireAdministrator(ctx context.Context) error {
	if !access.Current(ctx).Administrator {
		return fault.Forbidden("Only an installation administrator can manage plugins and themes.")
	}

	return nil
}

func loadState(ctx context.Context, source database.Source, lock string) (stateRecord, error) {
	statement := `SELECT enabled, signatures_required, active_theme_version_id, revision, changed_at, author_kind,
		author_id, author_name FROM extension_settings WHERE singleton`
	if lock != "" {
		statement += " " + lock
	}

	var record stateRecord

	err := source.QueryRow(ctx, statement).Scan(
		&record.Enabled, &record.SignaturesRequired, &record.ActiveThemeID, &record.Revision, &record.ChangedAt,
		&record.AuthorKind, &record.AuthorID, &record.AuthorName,
	)

	if err != nil {
		return stateRecord{}, fmt.Errorf("read extension settings: %w", err)
	}

	return record, nil
}

func describeState(record stateRecord, disabled bool) generated.ExtensionState {
	changedBy := actorOf(record.AuthorKind, record.AuthorID, record.AuthorName)

	return generated.ExtensionState{
		Enabled:              record.Enabled,
		EffectiveEnabled:     record.Enabled && !disabled,
		EnvironmentDisabled:  disabled,
		SignaturesRequired:   record.SignaturesRequired,
		ActiveThemeVersionID: record.ActiveThemeID,
		Revision:             record.Revision,
		ChangedAt:            record.ChangedAt,
		ChangedBy:            changedBy,
	}
}

func actorOf(kind *string, id *uuid.UUID, name *string) *generated.Actor {
	if kind == nil || name == nil {
		return nil
	}

	return &generated.Actor{Kind: generated.ActorKind(*kind), ID: id, Name: *name}
}

const packageGraphLock = "SELECT pg_advisory_xact_lock(hashtextextended('extension-packages', 0))"

// lockPackageGraph serialises package installation and removal, publisher key changes, and theme activation and
// deactivation so signatures, uses, and dependencies are checked against the same committed state.
func lockPackageGraph(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, packageGraphLock); err != nil {
		return fmt.Errorf("lock extension packages: %w", err)
	}

	return nil
}

func writeAudit(
	ctx context.Context,
	tx pgx.Tx,
	action string,
	kind string,
	resource uuid.UUID,
	details map[string]any,
) error {
	return audit.Write(ctx, tx, audit.Record{Action: action, Kind: kind, Resource: resource, Details: details})
}

// GetExtensionState reports whether extensions are enabled and which theme is active.
func (handler *Handler) GetExtensionState(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	if err := requireAdministrator(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	record, err := loadState(ctx, handler.pool, "")

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, describeState(record, handler.options.Disabled))
}

// SetExtensionState changes the stored installation settings after checking the revision that was read.
func (handler *Handler) SetExtensionState(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	if err := requireAdministrator(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var body generated.ExtensionStatePut

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if body.Enabled == nil && body.SignaturesRequired == nil {
		httpapi.Fail(w, r, fault.Invalid("Name enabled or signaturesRequired to change."))

		return
	}

	var result generated.ExtensionState

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		current, err := loadState(ctx, tx, "FOR UPDATE")

		if err != nil {
			return err
		}

		if current.Revision != body.Revision {
			return fault.Conflict(
				"extension_state_changed",
				"The plugin and theme settings changed since you read them. Read them again.",
			)
		}

		enabled := current.Enabled
		if body.Enabled != nil {
			enabled = *body.Enabled
		}

		required := current.SignaturesRequired
		if body.SignaturesRequired != nil {
			required = *body.SignaturesRequired
		}

		author := access.Current(ctx)

		const update = `UPDATE extension_settings SET enabled = $1, signatures_required = $2,
			revision = revision + 1, changed_at = now(), author_kind = $3, author_id = $4, author_name = $5
			WHERE singleton`

		if _, err := tx.Exec(ctx, update, enabled, required, author.Kind, author.Identifier(), author.Name); err != nil {
			return fmt.Errorf("write extension settings: %w", err)
		}

		details := map[string]any{
			"enabled": enabled, "signaturesRequired": required, "revision": current.Revision + 1,
			"previousEnabled": current.Enabled, "previousSignaturesRequired": current.SignaturesRequired,
		}

		if err := writeAudit(ctx, tx, "extension.state.updated", "extension", uuid.Nil, details); err != nil {
			return err
		}

		updated, err := loadState(ctx, tx, "")

		if err != nil {
			return err
		}

		result = describeState(updated, handler.options.Disabled)

		return nil
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, result)
}

// ReadState returns the stored extension settings without checking a caller. It is for local server administration.
func ReadState(ctx context.Context, source database.Source) (generated.ExtensionState, error) {
	record, err := loadState(ctx, source, "")

	if err != nil {
		return generated.ExtensionState{}, err
	}

	return describeState(record, false), nil
}

// SetEnabledDirect switches extensions on or off directly in PostgreSQL with a system audit record. It needs no
// running server.
func SetEnabledDirect(ctx context.Context, pool *pgxpool.Pool, enabled bool) (generated.ExtensionState, error) {
	ctx = access.Attach(ctx, access.System)

	var result generated.ExtensionState

	err := database.Transact(ctx, pool, func(tx pgx.Tx) error {
		current, err := loadState(ctx, tx, "FOR UPDATE")

		if err != nil {
			return err
		}

		const update = `UPDATE extension_settings SET enabled = $1, revision = revision + 1, changed_at = now(),
			author_kind = 'system', author_id = NULL, author_name = $2 WHERE singleton`

		if _, err := tx.Exec(ctx, update, enabled, access.System.Name); err != nil {
			return fmt.Errorf("write extension settings: %w", err)
		}

		details := map[string]any{
			"enabled": enabled, "revision": current.Revision + 1, "previousEnabled": current.Enabled,
		}

		if err := writeAudit(ctx, tx, "extension.state.updated", "extension", uuid.Nil, details); err != nil {
			return err
		}

		updated, err := loadState(ctx, tx, "")

		if err != nil {
			return err
		}

		result = describeState(updated, false)

		return nil
	})

	if err != nil {
		return generated.ExtensionState{}, err
	}

	return result, nil
}
