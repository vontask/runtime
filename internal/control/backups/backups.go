// Package backups owns backup policies, backup records, restoration, and their retention.
//
// Archives and their file lists are objects of the backups storage purpose. They move through the ordinary transfer
// subsystem as transfers of purpose backups; this package only decides what to back up, when to keep it, and how a
// verified archive is put back.
package backups

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/events"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/quotas"
	"github.com/vontask/runtime/internal/control/storage"
	"github.com/vontask/runtime/internal/control/transfers"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

const (
	purpose = "backups"

	defaultRetentionDays = 30

	defaultRetentionCount = 10

	defaultPollInterval = time.Second

	retentionInterval = time.Hour

	defaultScheduleGrace = time.Minute

	defaultScheduleBatch = 10

	defaultOccurrenceBatch = 25
)

// Sources finds the read-only storage of panel archives, as far as the workspace may read it.
type Sources interface {
	Find(ctx context.Context, workspace uuid.UUID, reference string) (storage.Place, error)
}

// Shelf is the storage of backups. New objects go to the assigned profile, existing ones stay where they are.
type Shelf interface {
	Assigned() bool

	Assign(ctx context.Context) (storage.Place, error)

	Find(ctx context.Context, profile string) (storage.Place, error)
}

// Holding finds the recorded backup objects for storage checks. Only an available backup of Runtime must have its objects:
// a key is recorded before the upload begins, and an external archive belongs to its panel.
var Holding = storage.Holding{
	Live: `SELECT key, size FROM (
			SELECT archive_key AS key, archive_size AS size FROM backups
			WHERE archive_profile = $1 AND state = 'available' AND owner = 'runtime'
			UNION ALL
			SELECT manifest_key AS key, manifest_size AS size FROM backups
			WHERE manifest_profile = $1 AND state = 'available' AND owner = 'runtime'
		) objects`,
	Known: `SELECT key FROM (
			SELECT archive_key AS key FROM backups WHERE archive_profile = $1 AND archive_key IS NOT NULL
			UNION ALL
			SELECT manifest_key AS key FROM backups WHERE manifest_profile = $1 AND manifest_key IS NOT NULL
		) objects`,
}

// Options holds what backups borrow from the rest of the control plane.
type Options struct {
	Shelf Shelf

	// Sources holds panel archives before a handover.
	Sources Sources

	Transfers *transfers.Handler

	// QueueRestore records a KindRestore operation for an instance.
	QueueRestore func(
		ctx context.Context, tx pgx.Tx, workspace, instance uuid.UUID, payload protocol.Restore, running bool,
	) (uuid.UUID, error)

	// Entries and Bytes limit the panel archives that verification or manifest extraction may read.
	Entries int

	Bytes int64

	Logger *slog.Logger

	// Now supplies the time used for schedules. It defaults to the system clock in UTC.
	Now func() time.Time

	// ScheduleGrace is how late a scheduled occurrence may be noticed and still run normally. Defaults to a minute.
	ScheduleGrace time.Duration

	// PollInterval is how often backups check for work. It defaults to one second.
	PollInterval time.Duration

	// UndoWindow is how long the data replaced by an accepted restore, or displaced by an undo, stays on the machine.
	// Defaults to seven days.
	UndoWindow time.Duration
}

// Handler serves backups, policies, restores, and batches, and runs their background work.
type Handler struct {
	pool *pgxpool.Pool

	shelf Shelf

	sources Sources

	core *transfers.Handler

	queueRestore func(
		ctx context.Context, tx pgx.Tx, workspace, instance uuid.UUID, payload protocol.Restore, running bool,
	) (uuid.UUID, error)

	entries int

	bytes int64

	logger *slog.Logger

	resolver Resolver

	now func() time.Time

	scheduleGrace time.Duration

	pollInterval time.Duration

	undoWindow time.Duration
}

func NewHandler(pool *pgxpool.Pool, options Options) *Handler {
	if options.Entries <= 0 {
		options.Entries = 50_000
	}

	if options.Bytes <= 0 {
		options.Bytes = 16 << 30
	}

	handler := &Handler{
		pool: pool, shelf: options.Shelf, sources: options.Sources, core: options.Transfers, logger: options.Logger,
		queueRestore: options.QueueRestore, resolver: GroupResolver{}, entries: options.Entries, bytes: options.Bytes,
		now: options.Now, scheduleGrace: options.ScheduleGrace, pollInterval: options.PollInterval,
		undoWindow: options.UndoWindow,
	}

	if handler.now == nil {
		handler.now = func() time.Time { return time.Now().UTC() }
	}

	if handler.scheduleGrace <= 0 {
		handler.scheduleGrace = defaultScheduleGrace
	}

	if handler.pollInterval <= 0 {
		handler.pollInterval = defaultPollInterval
	}

	if handler.undoWindow <= 0 {
		handler.undoWindow = defaultUndoWindow
	}

	if handler.logger == nil {
		handler.logger = slog.Default()
	}

	if options.Transfers != nil {
		options.Transfers.Adopt(purpose, handler)
	}

	return handler
}

// SetResolver replaces how a scope is expanded to instances. When included groups are available, their resolver is
// installed here and no policy or batch code changes.
func (handler *Handler) SetResolver(resolver Resolver) {
	if resolver != nil {
		handler.resolver = resolver
	}
}

// Store returns a storage place of the backups purpose.
func (handler *Handler) Store(ctx context.Context, profile string) (asset.Store, error) {
	place, err := handler.place(ctx, profile)

	if err != nil {
		return nil, err
	}

	return place, nil
}

func (handler *Handler) place(ctx context.Context, profile string) (storage.Place, error) {
	if handler.shelf == nil {
		return storage.Place{}, fault.Unavailable(
			"storage_missing", "This installation has no storage configured for backups.", nil,
		)
	}

	if profile == "" {
		return handler.shelf.Assign(ctx)
	}

	return handler.shelf.Find(ctx, profile)
}

// Present reports that backups never reuse another backup's object.
func (handler *Handler) Present(context.Context, database.Source, *transfers.Transfer) (bool, error) {
	return false, nil
}

// Publish records a verified object of a backup. The server calculated the digest from the bytes it received, and the
// store finished the object before this runs. Finishing the list makes the backup available.
func (handler *Handler) Publish(
	ctx context.Context,
	tx pgx.Tx,
	transfer *transfers.Transfer,
	_ bool,
) (bool, error) {
	const archive = `
		UPDATE backups SET archive_digest = $2, archive_size = $3, updated_at = now()
		WHERE workspace_id = $4 AND archive_transfer_id = $1 AND state NOT IN ('available', 'failed')`

	const manifest = `
		UPDATE backups SET manifest_digest = $2, manifest_size = $3, state = 'available', completed_at = now(),
			updated_at = now()
		WHERE workspace_id = $4 AND manifest_transfer_id = $1 AND state NOT IN ('available', 'failed')
		RETURNING id, instance_id, application_id, environment_id, archive_size, manifest_size, protected,
			author_kind, author_id, author_name`

	ctx = access.Attach(ctx, access.System)

	tag, err := tx.Exec(ctx, archive, transfer.ID, value(transfer.Digest), value(transfer.Size), transfer.Workspace)

	if err != nil {
		return false, err
	}

	if tag.RowsAffected() > 0 {
		return false, nil
	}

	item, found, err := readCompletion(ctx, tx, manifest, transfer)
	if err != nil || !found {
		return false, err
	}

	if err := recordBackupCompletion(ctx, tx, item); err != nil {
		return false, err
	}

	return false, nil
}

// Offers reports that clients never upload backup objects directly to storage.
func (handler *Handler) Offers(context.Context, string) (bool, error) {
	return false, nil
}

// Declare records that an object for a backup is complete and waits for the server to verify it.
func (handler *Handler) Declare(ctx context.Context, tx pgx.Tx, transfer *transfers.Transfer) error {
	return nil
}

// Confirm records the verified object and finishes the backup once its list is stored too.
func (handler *Handler) Confirm(ctx context.Context, tx pgx.Tx, transfer *transfers.Transfer) (bool, error) {
	const archive = `
		UPDATE backups SET archive_digest = $2, archive_size = $3, updated_at = now()
		WHERE archive_transfer_id = $1 AND workspace_id = $4 AND state <> 'available'`

	const manifest = `
		UPDATE backups SET manifest_digest = $2, manifest_size = $3, state = 'available', completed_at = now(),
			updated_at = now()
		WHERE manifest_transfer_id = $1 AND workspace_id = $4 AND state <> 'available'
		RETURNING id, instance_id, application_id, environment_id, archive_size, manifest_size, protected,
			author_kind, author_id, author_name`

	ctx = access.Attach(ctx, access.System)

	tag, err := tx.Exec(ctx, archive, transfer.ID, value(transfer.Digest), value(transfer.Size), transfer.Workspace)

	if err != nil {
		return false, err
	}

	if tag.RowsAffected() > 0 {
		return false, nil
	}

	item, found, err := readCompletion(ctx, tx, manifest, transfer)
	if err != nil || !found {
		return false, err
	}

	if err := recordBackupCompletion(ctx, tx, item); err != nil {
		return false, err
	}

	return true, nil
}

type backupCompletion struct {
	workspace uuid.UUID

	id uuid.UUID

	instance uuid.UUID

	application uuid.UUID

	environment uuid.UUID

	archiveSize *int64

	manifestSize *int64

	protected bool

	digest string

	author access.Principal
}

func readCompletion(
	ctx context.Context,
	source database.Source,
	statement string,
	transfer *transfers.Transfer,
) (backupCompletion, bool, error) {
	item := backupCompletion{workspace: transfer.Workspace, digest: value(transfer.Digest)}
	var authorKind string
	var authorID uuid.UUID
	var authorName string

	err := source.QueryRow(
		ctx, statement, transfer.ID, value(transfer.Digest), value(transfer.Size), transfer.Workspace,
	).Scan(
		&item.id, &item.instance, &item.application, &item.environment, &item.archiveSize, &item.manifestSize,
		&item.protected, &authorKind, &authorID, &authorName,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return backupCompletion{}, false, nil
	}

	if err != nil {
		return backupCompletion{}, false, err
	}

	item.author = access.Principal{
		Kind: authorKind, ID: authorID, Name: authorName, Workspace: transfer.Workspace,
	}

	return item, true, nil
}

func recordBackupCompletion(ctx context.Context, tx pgx.Tx, item backupCompletion) error {
	err := quotas.Check(ctx, tx, quotas.Request{
		Workspace: item.workspace, Resource: quotas.ResourceBackupBytes, Scope: item.application, Amount: 0,
		Principal: &item.author,
	})

	if quotas.IsExceeded(err) {
		_, err := tx.Exec(ctx, `
			UPDATE backups SET state = 'failed', code = 'quota_exceeded', updated_at = now()
			WHERE workspace_id = $1 AND id = $2`, item.workspace, item.id)
		if err != nil {
			return err
		}

		if err := audit.Write(ctx, tx, audit.Record{
			Workspace: item.workspace, Action: "backup.failed", Kind: "backup", Resource: item.id,
			Scope: item.application, Environment: &item.environment, Outcome: audit.Failed, Code: "quota_exceeded",
			Details: map[string]any{"instanceId": item.instance},
		}); err != nil {
			return err
		}

		return events.Append(ctx, tx, events.Event{
			Workspace: item.workspace, Type: "backup.changed", Resource: item.id,
			Scope: item.application, Environment: &item.environment,
		})
	}

	if err != nil {
		return err
	}

	if err := audit.Write(ctx, tx, audit.Record{
		Workspace: item.workspace, Action: "backup.completed", Kind: "backup", Resource: item.id,
		Scope: item.application, Environment: &item.environment,
		Details: map[string]any{
			"instanceId": item.instance, "size": value(item.archiveSize) + value(item.manifestSize),
			"protected": item.protected, "digest": item.digest,
		},
	}); err != nil {
		return err
	}

	return events.Append(ctx, tx, events.Event{
		Workspace: item.workspace, Type: "backup.changed", Resource: item.id,
		Scope: item.application, Environment: &item.environment,
	})
}

// Reject marks a backup failed when its archive or list fails verification.
func (handler *Handler) Reject(ctx context.Context, tx pgx.Tx, transfer *transfers.Transfer, code string) error {
	const statement = `
		UPDATE backups SET state = 'failed', code = $2, updated_at = now()
		WHERE (archive_transfer_id = $1 OR manifest_transfer_id = $1) AND workspace_id = $3 AND state <> 'available'`

	_, err := tx.Exec(ctx, statement, transfer.ID, code, transfer.Workspace)

	return err
}

func value[Value any](pointer *Value) Value {
	if pointer == nil {
		var zero Value

		return zero
	}

	return *pointer
}

func collect[Item any](
	ctx context.Context,
	source database.Source,
	scan pgx.RowToFunc[Item],
	statement string,
	arguments ...any,
) ([]Item, error) {
	rows, err := source.Query(ctx, statement, arguments...)

	if err != nil {
		return nil, err
	}

	items, err := pgx.CollectRows(rows, scan)

	if err != nil {
		return nil, err
	}

	return items, nil
}

// instanceInfo is what a backup needs to know about its instance.
type instanceInfo struct {
	ID uuid.UUID

	Application uuid.UUID

	Environment uuid.UUID

	Agent *uuid.UUID

	Placement int64

	Name string

	Removed bool

	State string

	Running bool

	DesiredRunning bool
}

func loadInstance(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	instance uuid.UUID,
) (instanceInfo, error) {
	const statement = `
		SELECT i.id, i.application_id, i.environment_id, i.agent_id, i.placement, i.name, i.removed_at IS NOT NULL,
			coalesce(o.state, 'unknown'), coalesce(o.state = 'running', false), i.desired_running
		FROM instances i
		LEFT JOIN instance_observations o ON o.instance_id = i.id AND o.agent_id = i.agent_id
		WHERE i.workspace_id = $1 AND i.id = $2`

	var found instanceInfo
	var state sql.NullString

	err := source.QueryRow(ctx, statement, workspace, instance).Scan(
		&found.ID, &found.Application, &found.Environment, &found.Agent, &found.Placement, &found.Name,
		&found.Removed, &state, &found.Running, &found.DesiredRunning,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return instanceInfo{}, fault.Missing("instance")
	}

	if err != nil {
		return instanceInfo{}, err
	}

	found.State = state.String

	return found, nil
}

func lockInstanceTarget(ctx context.Context, tx pgx.Tx, instance uuid.UUID) error {
	_, err := tx.Exec(ctx, `
		SELECT t.id FROM targets t JOIN instances i
			ON t.application_id = i.application_id AND t.environment_id = i.environment_id
		WHERE i.id = $1 FOR NO KEY UPDATE OF t`, instance)
	if err != nil {
		return fmt.Errorf("lock instance target: %w", err)
	}

	return nil
}

// backupRow is one backup as stored.
type backupRow struct {
	ID uuid.UUID

	Workspace uuid.UUID

	Instance uuid.UUID

	Application uuid.UUID

	Environment uuid.UUID

	Policy *uuid.UUID

	Source string

	Owner string

	Label *string

	Volumes []string

	Protected bool

	State string

	Code *string

	Running bool

	ArchiveTransfer *uuid.UUID

	ManifestTransfer *uuid.UUID

	ArchiveDigest *string

	ArchiveSize *int64

	ArchiveProfile *string

	ArchiveKey *string

	ManifestDigest *string

	ManifestSize *int64

	ManifestProfile *string

	ManifestKey *string

	ExternalPanel *string

	ExternalUUID *uuid.UUID

	ExternalServer *uuid.UUID

	ExternalName *string

	ExternalChecksum *string

	ExternalSize *int64

	ExternalLocked bool

	ExternalCompletedAt *time.Time

	ExternalIgnoredFiles []string

	ExternalVerifiedAt *time.Time

	OriginalProfile *string

	OriginalKey *string

	HandoverAt *time.Time

	HandoverByName *string

	AuthorKind string

	AuthorID uuid.UUID

	AuthorName string

	CreatedAt time.Time

	UpdatedAt time.Time

	CompletedAt *time.Time
}

const backupColumns = `
	b.id, b.workspace_id, b.instance_id, b.application_id, b.environment_id, b.policy_id, b.source, b.owner, b.label,
	b.volumes, b.protected, b.state, b.code, b.running, b.archive_transfer_id, b.manifest_transfer_id, b.archive_digest,
	b.archive_size, b.archive_profile, b.archive_key, b.manifest_digest, b.manifest_size, b.manifest_profile,
	b.manifest_key, b.external_panel, b.external_uuid, b.external_server, b.external_name, b.external_checksum,
	b.external_size, b.external_locked, b.external_completed_at, b.external_ignored_files, b.external_verified_at,
	b.original_profile, b.original_key, b.handover_at, b.handover_by_name, b.author_kind, b.author_id,
	b.author_name, b.created_at, b.updated_at, b.completed_at`

func scanBackup(row pgx.CollectableRow) (*backupRow, error) {
	found := &backupRow{}

	err := row.Scan(
		&found.ID, &found.Workspace, &found.Instance, &found.Application, &found.Environment, &found.Policy,
		&found.Source, &found.Owner, &found.Label, &found.Volumes, &found.Protected, &found.State, &found.Code,
		&found.Running, &found.ArchiveTransfer, &found.ManifestTransfer, &found.ArchiveDigest, &found.ArchiveSize,
		&found.ArchiveProfile, &found.ArchiveKey, &found.ManifestDigest, &found.ManifestSize,
		&found.ManifestProfile, &found.ManifestKey, &found.ExternalPanel, &found.ExternalUUID, &found.ExternalServer,
		&found.ExternalName, &found.ExternalChecksum, &found.ExternalSize, &found.ExternalLocked,
		&found.ExternalCompletedAt, &found.ExternalIgnoredFiles, &found.ExternalVerifiedAt, &found.OriginalProfile,
		&found.OriginalKey, &found.HandoverAt, &found.HandoverByName, &found.AuthorKind, &found.AuthorID,
		&found.AuthorName, &found.CreatedAt, &found.UpdatedAt, &found.CompletedAt,
	)

	return found, err
}

func findBackup(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
	lock bool,
) (*backupRow, error) {
	statement := "SELECT " + backupColumns + " FROM backups b WHERE b.workspace_id = $1 AND b.id = $2"

	if lock {
		statement += " FOR UPDATE OF b"
	}

	found, err := collect(ctx, source, scanBackup, statement, workspace, id)

	if err != nil {
		return nil, err
	}

	if len(found) == 0 {
		return nil, fault.Missing("backup")
	}

	return found[0], nil
}

func requireInstance(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	instance instanceInfo,
	permission access.Permission,
) error {
	return access.Require(ctx, source, access.Request{
		Workspace: workspace, Permission: permission, Scope: instance.Application, Environment: &instance.Environment,
		Instance: instance.ID,
	})
}

// requireBackup checks a permission at the backup's own instance.
func requireBackup(
	ctx context.Context,
	source database.Source,
	backup *backupRow,
	permission access.Permission,
) error {
	return access.Require(ctx, source, access.Request{
		Workspace: backup.Workspace, Permission: permission, Scope: backup.Application, Environment: &backup.Environment,
		Instance: backup.Instance,
	})
}

func isCode(err error, code string) bool {
	var failure *fault.Error

	return errors.As(err, &failure) && failure.Code == code
}

func storageUnavailable(err error) error {
	return storage.Unavailable("storage_unavailable", "Backup storage could not complete the request. Try again.", err)
}

func normaliseVolumes(names []string) ([]string, error) {
	out := make([]string, 0, len(names))
	seen := make(map[string]bool, len(names))

	for _, name := range names {
		if !release.ValidVolume(name) {
			return nil, fault.Unprocessable("volume_invalid", "A volume name is invalid.").
				Detailed(map[string]any{"volume": name})
		}

		if seen[name] {
			continue
		}

		seen[name] = true
		out = append(out, name)
	}

	return out, nil
}

func normaliseExcludes(patterns []string) []string {
	out := make([]string, 0, len(patterns))

	for _, pattern := range patterns {
		pattern = strings.TrimSpace(strings.ReplaceAll(pattern, "\\", "/"))

		if pattern == "" {
			continue
		}

		out = append(out, pattern)
	}

	return out
}

func (handler *Handler) appendChanged(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	kind string,
	resource uuid.UUID,
	scope uuid.UUID,
	environment *uuid.UUID,
) error {
	return events.Append(ctx, tx, events.Event{
		Workspace: workspace, Type: kind, Resource: resource, Scope: scope, Environment: environment,
	})
}
