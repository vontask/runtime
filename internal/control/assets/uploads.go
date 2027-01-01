package assets

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/quotas"
	"github.com/vontask/runtime/internal/control/storage"
	"github.com/vontask/runtime/internal/control/transfers"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	// purpose marks the transfers whose content becomes an asset.
	purpose = protocol.PurposeAsset

	// openUpload finds the unfinished uploads, u, with their transfers, t, whose content comes from a client. One that is
	// being verified is a version already.
	openUpload = `asset_uploads u JOIN transfers t ON t.id = u.id AND t.finished_at IS NULL AND t.verified IS NULL
			AND EXISTS (SELECT 1 FROM transfer_ends s
				WHERE s.transfer_id = t.id AND s.side = 'source' AND s.kind = '` + transfers.KindClient + `')`

	uploadColumns = `u.id, u.scope_id, u.name, u.label, t.digest, t.size, t.part_size, t.received, t.created_at,
		t.expires_at, t.profile`
)

var namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// upload is what an asset adds to its transfer.
type upload struct {
	id uuid.UUID

	workspace uuid.UUID

	scope uuid.UUID

	digest string

	size int64

	name string

	label *string

	// instance is the one whose live file supplied the content, or nil.
	instance *uuid.UUID

	// asset and version are set once the upload has become a version.
	asset *uuid.UUID

	version *int
}

func (handler *Handler) ListUploads(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListUploadsParams,
) {
	const statement = `
		SELECT ` + uploadColumns + ` FROM ` + openUpload + `
		WHERE u.workspace_id = $1 AND t.author_id = $2 AND ($3::uuid IS NULL OR u.id < $3)
		ORDER BY u.id DESC LIMIT $4`

	ctx := r.Context()

	if err := access.Anywhere(ctx, handler.pool, workspace, access.ConfigWrite); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	before, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	author := access.Current(ctx).ID
	found, err := collect(ctx, handler.pool, scanUpload, statement, workspace, author, before, limit+1)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	open, err := handler.presentUploads(ctx, found)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := httpapi.Paginate(open, limit, func(item generated.Upload) uuid.UUID {
		return item.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.UploadPage{Items: items, NextCursor: next})
}

func (handler *Handler) CreateUpload(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()

	var body generated.UploadCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	place, err := handler.shelf.Assign(ctx)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var created openedUpload

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		created, err = handler.createUpload(ctx, tx, workspace, place, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	shown, err := handler.presentUpload(ctx, created)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, shown)
}

func (handler *Handler) createUpload(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	place storage.Place,
	body generated.UploadCreate,
) (openedUpload, error) {
	const resume = `
		UPDATE transfers t SET expires_at = greatest(t.expires_at, now() + $8::interval) FROM asset_uploads u
		WHERE t.id = u.id AND u.id = (
			SELECT u.id FROM ` + openUpload + `
			WHERE u.workspace_id = $1 AND t.author_id = $2 AND u.scope_id = $3 AND u.name = $4 AND t.digest = $5
				AND t.size = $6 AND u.label IS NOT DISTINCT FROM $7
			ORDER BY u.id LIMIT 1
		)
		RETURNING ` + uploadColumns

	const insert = "INSERT INTO asset_uploads (id, workspace_id, scope_id, name, label) VALUES ($1, $2, $3, $4, $5)"

	const read = "SELECT " + uploadColumns + " FROM " + openUpload + " WHERE u.id = $1"

	if body.ScopeID == uuid.Nil {
		return openedUpload{}, fault.Missing("scope")
	}

	request := access.Request{Workspace: workspace, Permission: access.ConfigWrite, Scope: body.ScopeID}

	if err := access.Require(ctx, tx, request); err != nil {
		return openedUpload{}, err
	}

	if !namePattern.MatchString(body.Name) {
		return openedUpload{}, fault.Invalid("The asset name is not valid.")
	}

	if body.Size > handler.limit {
		return openedUpload{}, fault.New(
			http.StatusRequestEntityTooLarge, "asset_too_large", "The asset is larger than this installation allows.",
		).Detailed(map[string]any{"limit": handler.limit})
	}

	// Two requests must not both find nothing to resume.
	if err := lockUploads(ctx, tx, workspace); err != nil {
		return openedUpload{}, err
	}

	author := access.Current(ctx)

	resumed, err := collect(
		ctx, tx, scanUpload, resume, workspace, author.ID, body.ScopeID, body.Name, body.Digest, body.Size, body.Label,
		handler.core.Lifetime(),
	)

	if err != nil {
		return openedUpload{}, err
	}

	if len(resumed) > 0 {
		return resumed[0], nil
	}

	if err := checkAssetReservations(ctx, tx, workspace, body.ScopeID, body.Name, body.Size, uuid.Nil); err != nil {
		return openedUpload{}, err
	}

	begun, err := handler.core.Begin(ctx, tx, transfers.Draft{
		Workspace: workspace, Purpose: purpose, Class: 2, Size: &body.Size, Digest: body.Digest,
		Source: transfers.End{Kind: transfers.KindClient},
		Target: transfers.End{
			Kind: transfers.KindObject, Scope: body.ScopeID, Permission: access.ConfigWrite,
			Details: transfers.Details{Path: body.Name},
		},
		Profile: place.Profile,
		Key: func(id uuid.UUID) string {
			return place.Key(workspace, body.Digest[:2], body.Digest, id.String())
		},
	})

	if err != nil {
		return openedUpload{}, translate(err)
	}

	id := begun.ID

	if _, err := tx.Exec(ctx, insert, id, workspace, body.ScopeID, body.Name, body.Label); err != nil {
		return openedUpload{}, fmt.Errorf("create upload: %w", err)
	}

	created, err := collect(ctx, tx, scanUpload, read, id)

	if err != nil {
		return openedUpload{}, err
	}

	return created[0], audit.Write(ctx, tx, audit.Record{
		Workspace: workspace,
		Action:    "upload.created",
		Kind:      "upload",
		Resource:  id,
		Scope:     body.ScopeID,
		Details:   map[string]any{"name": body.Name, "digest": body.Digest, "size": body.Size},
	})
}

func (handler *Handler) GetUpload(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.UploadPath,
) {
	found, err := handler.readUpload(r.Context(), workspace, id)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, found)
}

// CancelUpload only ends the upload. The cleanup loop deletes what it stored, so the deletion cannot race a late part.
func (handler *Handler) CancelUpload(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.UploadPath,
) {
	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		return cancelUpload(ctx, tx, workspace, id)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

func cancelUpload(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID) error {
	transfer, err := transfers.Lock(ctx, tx, workspace, id)

	if err != nil {
		return translate(err)
	}

	found, err := findUpload(ctx, tx, transfer)

	if err != nil {
		return err
	}

	if transfer.Author.ID != access.Current(ctx).ID || transfer.Source.Kind != transfers.KindClient {
		return fault.Missing("upload")
	}

	if transfer.Ended() || transfer.Verifying() {
		return fault.Missing("upload")
	}

	err = audit.Write(ctx, tx, audit.Record{
		Workspace: workspace,
		Action:    "upload.cancelled",
		Kind:      "upload",
		Resource:  id,
		Scope:     found.scope,
		Details:   map[string]any{"name": found.name},
	})

	if err != nil {
		return err
	}

	return transfers.Cancel(ctx, tx, transfer)
}

func (handler *Handler) WriteUpload(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.UploadPath,
	params generated.WriteUploadParams,
) {
	written, err := handler.writeUpload(w, r, workspace, id, params)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, written)
}

// writeUpload accepts only the part that comes next. Clients that send several at once use the transfer's endpoints.
func (handler *Handler) writeUpload(
	w http.ResponseWriter,
	r *http.Request,
	workspace uuid.UUID,
	id uuid.UUID,
	params generated.WriteUploadParams,
) (generated.Upload, error) {
	ctx := r.Context()
	part := transfers.Part{Offset: params.Offset, Strict: true}

	if params.ContentDigest != nil {
		digest, err := protocol.ParseDigest(*params.ContentDigest)

		if err != nil {
			return generated.Upload{}, fault.Invalid("The Content-Digest header must carry one SHA-256 digest.")
		}

		part.Digest = digest
	}

	if _, err := handler.readUpload(ctx, workspace, id); err != nil {
		return generated.Upload{}, err
	}

	if _, err := handler.core.Write(w, r, workspace, id, part); err != nil {
		return generated.Upload{}, translate(err)
	}

	return handler.readUpload(ctx, workspace, id)
}

func (handler *Handler) CompleteUpload(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.UploadPath,
) {
	version, err := handler.completeUpload(w, r, workspace, id)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, version)
}

func (handler *Handler) completeUpload(
	w http.ResponseWriter,
	r *http.Request,
	workspace uuid.UUID,
	id uuid.UUID,
) (generated.AssetVersion, error) {
	completed, err := handler.core.Complete(w, r, workspace, id, "")

	if err != nil {
		return generated.AssetVersion{}, translate(err)
	}

	ctx := r.Context()
	found, err := findUpload(ctx, handler.pool, completed)

	if err != nil {
		return generated.AssetVersion{}, err
	}

	if err := handler.examinePromptly(ctx, *found.asset, *found.version); err != nil {
		return generated.AssetVersion{}, err
	}

	return findVersion(ctx, handler.pool, *found.asset, *found.version)
}

// Store and the two methods after it let transfers write the content of assets.
func (handler *Handler) Store(ctx context.Context, profile string) (asset.Store, error) {
	if profile == "" {
		return handler.shelf.Assign(ctx)
	}

	return handler.shelf.Find(ctx, profile)
}

// Present reports whether the workspace already has the content.
func (handler *Handler) Present(
	ctx context.Context,
	source database.Source,
	transfer *transfers.Transfer,
) (bool, error) {
	const statement = `
		SELECT EXISTS (SELECT 1 FROM asset_objects WHERE workspace_id = $1 AND digest = $2 AND discarded_at IS NULL)`

	var known bool

	if err := source.QueryRow(ctx, statement, transfer.Workspace, transfer.Digest).Scan(&known); err != nil {
		return false, fmt.Errorf("read asset object: %w", err)
	}

	return known, nil
}

// Publish makes the content a version. An object that is not needed, because the workspace already had the same content,
// is left to the transfer.
func (handler *Handler) Publish(
	ctx context.Context,
	tx pgx.Tx,
	transfer *transfers.Transfer,
	finished bool,
) (bool, error) {
	content, err := chooseObject(ctx, tx, transfer, finished)

	if err != nil {
		return false, err
	}

	if err := settleUpload(ctx, tx, transfer, &content); err != nil {
		return false, err
	}

	if err := satisfy(ctx, tx, transfer); err != nil {
		return false, err
	}

	return content == transfer.ID, handler.inform(ctx, tx, transfer.Workspace, *transfer.Digest)
}

// chooseObject records the transfer's own object if it is finished, and returns the one that holds this content in the
// workspace, which can be an older one.
func chooseObject(
	ctx context.Context,
	tx pgx.Tx,
	transfer *transfers.Transfer,
	finished bool,
) (uuid.UUID, error) {
	const store = `
		INSERT INTO asset_objects (id, workspace_id, digest, size, profile, key)
		SELECT id, workspace_id, digest, size, profile, object_key FROM transfers WHERE id = $1
		ON CONFLICT DO NOTHING`

	// The lock keeps collection away from content that only this transaction is about to reference.
	const choose = `
		SELECT id FROM asset_objects WHERE workspace_id = $1 AND digest = $2 AND discarded_at IS NULL FOR SHARE`

	if finished {
		if _, err := tx.Exec(ctx, store, transfer.ID); err != nil {
			return uuid.Nil, fmt.Errorf("record asset object: %w", err)
		}
	}

	var content uuid.UUID

	err := tx.QueryRow(ctx, choose, transfer.Workspace, transfer.Digest).Scan(&content)

	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, transfers.ErrReplaced
	}

	if err != nil {
		return uuid.Nil, fmt.Errorf("read asset object: %w", err)
	}

	return content, nil
}

// settleUpload turns an upload into a version. Without content the version is only declared.
func settleUpload(ctx context.Context, tx pgx.Tx, transfer *transfers.Transfer, content *uuid.UUID) error {
	// The row stays with the transfer, so that a repeated request returns the same version.
	const settle = "UPDATE asset_uploads SET asset_id = $2, version = $3 WHERE id = $1"

	found, err := findUpload(ctx, tx, transfer)

	if err != nil {
		return err
	}

	id, version, created, err := appendVersion(ctx, tx, found, content)

	if err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, settle, found.id, id, version); err != nil {
		return fmt.Errorf("settle upload: %w", err)
	}

	found.asset, found.version = &id, &version

	record := found.describe("asset.published")
	record.Details["created"] = created
	record.Details["declared"] = content == nil

	return audit.Write(ctx, tx, record)
}

// describe names the version that an upload has become.
func (upload upload) describe(action string) audit.Record {
	details := map[string]any{
		"name": upload.name, "version": *upload.version, "digest": upload.digest, "size": upload.size,
	}

	if upload.instance != nil {
		details["sourceInstanceId"] = *upload.instance
	}

	return audit.Record{
		Workspace: upload.workspace, Action: action, Kind: "asset", Resource: *upload.asset, Scope: upload.scope,
		Details: details,
	}
}

// Offers reports whether clients may send parts to the bucket themselves.
func (handler *Handler) Offers(ctx context.Context, profile string) (bool, error) {
	place, err := handler.shelf.Find(ctx, profile)

	return place.Direct, err
}

// Declare creates a version without content. The object stays with the transfer, so nothing else can use it.
func (handler *Handler) Declare(ctx context.Context, tx pgx.Tx, transfer *transfers.Transfer) error {
	return settleUpload(ctx, tx, transfer, nil)
}

// Confirm gives a declared version its content.
func (handler *Handler) Confirm(ctx context.Context, tx pgx.Tx, transfer *transfers.Transfer) (bool, error) {
	const statement = `
		UPDATE asset_versions SET verification = 'confirmed', object_id = $3
		WHERE asset_id = $1 AND version = $2 AND verification = 'declared'`

	found, err := findUpload(ctx, tx, transfer)

	if err != nil {
		return false, err
	}

	// Publication locks the version before anything else of the asset, and so does this.
	if err := lockVersion(ctx, tx, found); err != nil {
		return false, err
	}

	content, err := chooseObject(ctx, tx, transfer, true)

	if err != nil {
		return false, err
	}

	if _, err := tx.Exec(ctx, statement, found.asset, found.version, content); err != nil {
		return false, fmt.Errorf("confirm asset version: %w", err)
	}

	if err := audit.Write(ctx, tx, found.describe("asset.confirmed")); err != nil {
		return false, err
	}

	return content == found.id, handler.inform(ctx, tx, transfer.Workspace, *transfer.Digest)
}

// Reject marks a declared version whose content is wrong or gone.
func (handler *Handler) Reject(ctx context.Context, tx pgx.Tx, transfer *transfers.Transfer, code string) error {
	const statement = `
		UPDATE asset_versions SET verification = 'failed', failure = $3
		WHERE asset_id = $1 AND version = $2 AND verification = 'declared'`

	found, err := findUpload(ctx, tx, transfer)

	if err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, statement, found.asset, found.version, code); err != nil {
		return fmt.Errorf("reject asset version: %w", err)
	}

	record := found.describe("asset.rejected")
	record.Outcome, record.Code = audit.Failed, code

	return audit.Write(ctx, tx, record)
}

// checkAssetReservations enforces the asset count for a new name, unless another open upload already reserves it, and
// reserves the declared bytes. A zero transfer excludes that transfer from open same-name reservations.
func checkAssetReservations(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	scope uuid.UUID,
	name string,
	size int64,
	transfer uuid.UUID,
) error {
	if err := checkAssetName(ctx, tx, workspace, scope, name, transfer); err != nil {
		return err
	}

	return quotas.Check(ctx, tx, quotas.Request{
		Workspace: workspace, Resource: quotas.ResourceAssetBytes, Scope: scope, Amount: size,
	})
}

// checkAssetName reserves one asset slot for a name that does not exist, unless another open upload already holds it.
func checkAssetName(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	scope uuid.UUID,
	name string,
	transfer uuid.UUID,
) error {
	var existing bool

	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM assets
			WHERE workspace_id = $1 AND scope_id = $2 AND name = $3 AND archived_at IS NULL)`,
		workspace, scope, name,
	).Scan(&existing); err != nil {
		return fmt.Errorf("read asset name: %w", err)
	}

	if existing {
		return nil
	}

	var reserved bool

	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM transfers t JOIN asset_uploads u ON u.id = t.id
			WHERE t.workspace_id = $1 AND t.finished_at IS NULL AND t.purpose = 'asset'
				AND u.scope_id = $2 AND u.name = $3 AND t.id <> $4::uuid)`,
		workspace, scope, name, transfer,
	).Scan(&reserved); err != nil {
		return fmt.Errorf("read asset reservation: %w", err)
	}

	if reserved {
		return nil
	}

	return quotas.Check(ctx, tx, quotas.Request{
		Workspace: workspace, Resource: quotas.ResourceAssets, Scope: scope, Amount: 1,
	})
}

func lockVersion(ctx context.Context, tx pgx.Tx, found upload) error {
	const statement = "SELECT 1 FROM asset_versions WHERE asset_id = $1 AND version = $2 FOR UPDATE"

	if _, err := tx.Exec(ctx, statement, found.asset, found.version); err != nil {
		return fmt.Errorf("lock asset version: %w", err)
	}

	return nil
}

// appendVersion returns the asset and version that hold the content, and whether the version is new.
func appendVersion(
	ctx context.Context,
	tx pgx.Tx,
	found upload,
	content *uuid.UUID,
) (uuid.UUID, int, bool, error) {
	const name = `
		INSERT INTO assets AS a (id, workspace_id, scope_id, name, creator_kind, creator_id)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (scope_id, name) WHERE archived_at IS NULL DO UPDATE SET updated_at = now()
		RETURNING a.id, a.latest_version`

	const same = `
		SELECT EXISTS (SELECT 1 FROM asset_versions WHERE asset_id = $1 AND version = $2 AND object_id = $3)`

	const insert = `
		INSERT INTO asset_versions (workspace_id, asset_id, version, digest, size, label, object_id, author_kind,
			author_id, author_name, verification, source_instance_id, examination)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, CASE WHEN $7::uuid IS NULL THEN 'declared' ELSE 'confirmed' END,
			$11, 'pending')`

	const advance = "UPDATE assets SET latest_version = $2 WHERE id = $1"

	author := access.Current(ctx)

	id, err := uuid.NewV7()

	if err != nil {
		return uuid.Nil, 0, false, fmt.Errorf("create asset ID: %w", err)
	}

	var latest int

	err = tx.QueryRow(
		ctx, name, id, found.workspace, found.scope, found.name, author.Kind, author.Identifier(),
	).Scan(&id, &latest)

	if err != nil {
		return uuid.Nil, 0, false, fmt.Errorf("name asset: %w", err)
	}

	var repeated bool

	if err := tx.QueryRow(ctx, same, id, latest, content).Scan(&repeated); err != nil {
		return uuid.Nil, 0, false, fmt.Errorf("read asset version: %w", err)
	}

	if repeated {
		return id, latest, false, nil
	}

	_, err = tx.Exec(
		ctx, insert, found.workspace, id, latest+1, found.digest, found.size, found.label, content, author.Kind,
		author.Identifier(), author.Name, found.instance,
	)

	if err != nil {
		return uuid.Nil, 0, false, fmt.Errorf("create asset version: %w", err)
	}

	if _, err := tx.Exec(ctx, advance, id, latest+1); err != nil {
		return uuid.Nil, 0, false, fmt.Errorf("advance asset: %w", err)
	}

	return id, latest + 1, true, nil
}

func findVersion(
	ctx context.Context,
	source database.Source,
	asset uuid.UUID,
	number int,
) (generated.AssetVersion, error) {
	const statement = "SELECT " + versionColumns + " FROM asset_versions v WHERE v.asset_id = $1 AND v.version = $2"

	found, err := collect(ctx, source, scanVersion, statement, asset, number)

	if err != nil {
		return generated.AssetVersion{}, err
	}

	if len(found) == 0 {
		return generated.AssetVersion{}, fault.Missing("asset")
	}

	return found[0], nil
}

// readUpload returns only the caller's own unfinished uploads.
func (handler *Handler) readUpload(ctx context.Context, workspace uuid.UUID, id uuid.UUID) (generated.Upload, error) {
	const statement = "SELECT " + uploadColumns + " FROM " + openUpload + `
		WHERE u.workspace_id = $1 AND u.id = $2 AND t.author_id = $3`

	found, err := collect(ctx, handler.pool, scanUpload, statement, workspace, id, access.Current(ctx).ID)

	if err != nil {
		return generated.Upload{}, err
	}

	if len(found) == 0 {
		return generated.Upload{}, fault.Missing("upload")
	}

	return handler.presentUpload(ctx, found[0])
}

func (handler *Handler) presentUpload(ctx context.Context, found openedUpload) (generated.Upload, error) {
	shown, err := handler.presentUploads(ctx, []openedUpload{found})

	if err != nil {
		return generated.Upload{}, err
	}

	return shown[0], nil
}

// presentUploads adds whether parts can go straight to storage, which is asked once for each profile.
func (handler *Handler) presentUploads(ctx context.Context, found []openedUpload) ([]generated.Upload, error) {
	offers := map[string]bool{}
	shown := make([]generated.Upload, len(found))

	for index, item := range found {
		offered, known := offers[item.profile]

		if !known {
			var err error

			offered, err = handler.core.Offered(ctx, purpose, item.profile)

			var refused *fault.Error

			// An upload can be shown and cancelled while its storage cannot be used.
			if err != nil && !errors.As(err, &refused) {
				return nil, err
			}

			offers[item.profile] = offered
		}

		shown[index] = item.Upload
		shown[index].Direct = offered
	}

	return shown, nil
}

// findUpload returns what an upload adds to its transfer, whoever asks.
func findUpload(ctx context.Context, source database.Source, transfer *transfers.Transfer) (upload, error) {
	const statement = "SELECT scope_id, name, label, asset_id, version FROM asset_uploads WHERE id = $1"

	if transfer.Purpose != purpose {
		return upload{}, fault.Missing("upload")
	}

	found := upload{
		id: transfer.ID, workspace: transfer.Workspace, digest: *transfer.Digest, size: *transfer.Size,
	}

	if transfer.Source.Kind == transfers.KindAgent {
		found.instance = &transfer.Source.Instance
	}

	err := source.QueryRow(ctx, statement, transfer.ID).
		Scan(&found.scope, &found.name, &found.label, &found.asset, &found.version)

	if errors.Is(err, pgx.ErrNoRows) {
		return upload{}, fault.Missing("upload")
	}

	if err != nil {
		return upload{}, fmt.Errorf("read upload: %w", err)
	}

	return found, nil
}

// translate gives the refusals of a transfer the codes that the endpoints for uploads have always had.
func translate(err error) error {
	var failure *fault.Error

	if !errors.As(err, &failure) {
		return err
	}

	translated := *failure

	switch failure.Code {
	case "transfer_ended", "not_found":
		return fault.Missing("upload")
	case "transfer_busy":
		translated.Code = "upload_busy"
	case "transfer_incomplete":
		translated.Code = "upload_offset"
	case "part_size":
		translated.Code = "upload_part_size"
	case "transfer_too_large":
		translated.Code = "asset_too_large"
	case "storage_unavailable":
		translated.Code = "asset_storage_unavailable"
	case "transfer_limit":
		// Without a time to wait for, the workspace itself has too many.
		if failure.Wait == 0 {
			translated.Status, translated.Code = http.StatusConflict, "upload_limit"
		}
	}

	return &translated
}

// openedUpload is an unfinished upload with the profile that stores it.
type openedUpload struct {
	generated.Upload

	profile string
}

func scanUpload(row pgx.CollectableRow) (openedUpload, error) {
	var found openedUpload

	err := row.Scan(
		&found.ID, &found.ScopeID, &found.Name, &found.Label, &found.Digest, &found.Size, &found.PartSize,
		&found.Received, &found.CreatedAt, &found.ExpiresAt, &found.profile,
	)

	return found, err
}
