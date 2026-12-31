package assets

import (
	"context"
	"crypto/sha256"
	"encoding"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/storage"
)

const (
	// PartLimit bounds the body of one part, which the server holds in memory.
	PartLimit = 64 << 20

	// partFloor satisfies the smallest part S3 accepts.
	partFloor = 8 << 20

	// partCount stays below the 10,000 parts S3 accepts.
	partCount = 9000

	// slotCount bounds the parts held in memory at once.
	slotCount = 16

	slotWait = 20 * time.Second

	receiveLimit = 5 * time.Minute

	storeLimit = 2 * time.Minute

	// finishLimit covers storage that copies every part of a large object to finish it.
	finishLimit = 15 * time.Minute

	// claimMargin makes a claim outlast the storage limit it covers, so a request whose claim lapsed has already
	// given up on storage.
	claimMargin = time.Minute

	// openLimit bounds the unfinished uploads of one workspace.
	openLimit = 100

	uploadColumns = `u.id, u.scope_id, u.name, u.label, u.digest, u.size, u.part_size, u.received, u.created_at,
		u.expires_at`

	// claimFree is true when no request is working on an upload, u.
	claimFree = "(u.claimed_until IS NULL OR u.claimed_until < now())"

	lifetime = "now() + interval '24 hours'"
)

var namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// errReplaced means that content which seemed to be stored already was collected before it could be used.
var errReplaced = errors.New("stored content was collected")

// upload is an unfinished upload with everything needed to continue it.
type upload struct {
	generated.Upload

	workspace uuid.UUID

	// profile and key say where the content is stored.
	profile string

	key string

	session *string

	tags []string

	progress []byte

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
		SELECT ` + uploadColumns + ` FROM asset_uploads u
		WHERE u.workspace_id = $1 AND u.author_id = $2 AND ($3::uuid IS NULL OR u.id < $3) AND u.asset_id IS NULL
			AND u.expires_at > now()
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

	items, next, err := httpapi.Paginate(found, limit, func(item generated.Upload) uuid.UUID {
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

	var created generated.Upload

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		created, err = handler.createUpload(ctx, tx, workspace, place, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, created)
}

func (handler *Handler) createUpload(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	place storage.Place,
	body generated.UploadCreate,
) (generated.Upload, error) {
	const serialise = "SELECT pg_advisory_xact_lock(hashtextextended('asset_uploads' || $1::text, 0))"

	const resume = `
		UPDATE asset_uploads u SET expires_at = ` + lifetime + `
		WHERE u.id = (
			SELECT id FROM asset_uploads
			WHERE workspace_id = $1 AND author_id = $2 AND scope_id = $3 AND name = $4 AND digest = $5 AND size = $6
				AND label IS NOT DISTINCT FROM $7 AND asset_id IS NULL AND expires_at > now()
			ORDER BY id LIMIT 1
		)
		RETURNING ` + uploadColumns

	const count = `
		SELECT count(*) FROM asset_uploads WHERE workspace_id = $1 AND asset_id IS NULL AND expires_at > now()`

	const insert = `
		INSERT INTO asset_uploads AS u (id, workspace_id, scope_id, name, label, digest, size, part_size, author_kind,
			author_id, author_name, profile, key, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, ` + lifetime + `)
		RETURNING ` + uploadColumns

	if body.ScopeID == uuid.Nil {
		return generated.Upload{}, fault.Missing("scope")
	}

	request := access.Request{Workspace: workspace, Permission: access.ConfigWrite, Scope: body.ScopeID}

	if err := access.Require(ctx, tx, request); err != nil {
		return generated.Upload{}, err
	}

	if !namePattern.MatchString(body.Name) {
		return generated.Upload{}, fault.Invalid("The asset name is not valid.")
	}

	if body.Size > handler.limit {
		return generated.Upload{}, fault.New(
			http.StatusRequestEntityTooLarge, "asset_too_large", "The asset is larger than this installation allows.",
		).Detailed(map[string]any{"limit": handler.limit})
	}

	// Two requests must not both find nothing to resume, or both take the last place.
	if _, err := tx.Exec(ctx, serialise, workspace); err != nil {
		return generated.Upload{}, fmt.Errorf("lock uploads: %w", err)
	}

	author := access.Current(ctx)

	resumed, err := collect(
		ctx, tx, scanUpload, resume, workspace, author.ID, body.ScopeID, body.Name, body.Digest, body.Size, body.Label,
	)

	if err != nil {
		return generated.Upload{}, err
	}

	if len(resumed) > 0 {
		return resumed[0], nil
	}

	var open int

	if err := tx.QueryRow(ctx, count, workspace).Scan(&open); err != nil {
		return generated.Upload{}, fmt.Errorf("count uploads: %w", err)
	}

	if open >= openLimit {
		return generated.Upload{}, fault.Conflict(
			"upload_limit", "This workspace has too many unfinished uploads. Finish or cancel one first.",
		)
	}

	id, err := uuid.NewV7()

	if err != nil {
		return generated.Upload{}, fmt.Errorf("create upload ID: %w", err)
	}

	created, err := collect(
		ctx, tx, scanUpload, insert, id, workspace, body.ScopeID, body.Name, body.Label, body.Digest, body.Size,
		choosePart(body.Size), author.Kind, author.ID, author.Name, place.Profile,
		place.Key(workspace, body.Digest[:2], body.Digest, id.String()),
	)

	if err != nil {
		return generated.Upload{}, err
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

// choosePart returns whole mebibytes, large enough for the file to fit in the number of parts storage accepts.
func choosePart(size int64) int64 {
	const unit = 1 << 20

	needed := (size + partCount - 1) / partCount

	return max(partFloor, (needed+unit-1)/unit*unit)
}

func (handler *Handler) GetUpload(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.UploadPath,
) {
	found, err := handler.findUpload(r.Context(), workspace, id)

	if err == nil && found.asset != nil {
		err = fault.Missing("upload")
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, found.Upload)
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
	const statement = `
		UPDATE asset_uploads SET expires_at = now()
		WHERE workspace_id = $1 AND id = $2 AND author_id = $3 AND asset_id IS NULL AND expires_at > now()
		RETURNING scope_id, name`

	var scope uuid.UUID
	var name string

	err := tx.QueryRow(ctx, statement, workspace, id, access.Current(ctx).ID).Scan(&scope, &name)

	if errors.Is(err, pgx.ErrNoRows) {
		return fault.Missing("upload")
	}

	if err != nil {
		return fmt.Errorf("cancel upload: %w", err)
	}

	return audit.Write(ctx, tx, audit.Record{
		Workspace: workspace,
		Action:    "upload.cancelled",
		Kind:      "upload",
		Resource:  id,
		Scope:     scope,
		Details:   map[string]any{"name": name},
	})
}

func (handler *Handler) WriteUpload(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.UploadPath,
	params generated.WriteUploadParams,
) {
	control := http.NewResponseController(w)
	deadline := time.Now().Add(slotWait + receiveLimit)

	// The server's own deadlines suit small requests. A connection without deadlines needs none.
	_ = control.SetReadDeadline(deadline)
	_ = control.SetWriteDeadline(deadline.Add(storeLimit))

	written, err := handler.writePart(r, workspace, id, params.Offset)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, written)
}

func (handler *Handler) writePart(
	r *http.Request,
	workspace uuid.UUID,
	id uuid.UUID,
	offset int64,
) (generated.Upload, error) {
	ctx := r.Context()

	found, err := handler.findUpload(ctx, workspace, id)

	if err != nil {
		return generated.Upload{}, err
	}

	if found.asset != nil {
		return generated.Upload{}, fault.Missing("upload")
	}

	if err := permitUpload(ctx, handler.pool, found); err != nil {
		return generated.Upload{}, err
	}

	if found.Received != offset || found.Received == found.Size {
		return generated.Upload{}, misplaced(found.Received)
	}

	if err := handler.occupy(ctx); err != nil {
		return generated.Upload{}, err
	}

	defer func() {
		<-handler.slots
	}()

	content, err := receivePart(r.Body, min(found.PartSize, found.Size-offset))

	if err != nil {
		return generated.Upload{}, err
	}

	claim, err := handler.claimUpload(ctx, &found, storeLimit)

	if err != nil {
		return generated.Upload{}, err
	}

	stored, err := handler.storePart(ctx, found, claim, content)

	if err != nil {
		handler.dropClaim(ctx, id, claim)
	}

	return stored, err
}

// occupy waits for one of the slots that bound the memory of concurrent parts. The caller empties it.
func (handler *Handler) occupy(ctx context.Context) error {
	timer := time.NewTimer(slotWait)

	defer timer.Stop()

	select {
	case handler.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return fault.New(
			http.StatusServiceUnavailable, "uploads_busy", "The server is receiving too many parts. Try again.",
		)
	}
}

func receivePart(body io.Reader, size int64) ([]byte, error) {
	refused := fault.Unprocessable(
		"upload_part_size", "Every part but the last must have exactly the upload's part size.",
	).Detailed(map[string]any{"expected": size})

	content := make([]byte, size)

	if _, err := io.ReadFull(body, content); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, refused
		}

		return nil, fault.Invalid("The part could not be read.")
	}

	if count, _ := io.ReadFull(body, make([]byte, 1)); count > 0 {
		return nil, refused
	}

	return content, nil
}

func (handler *Handler) storePart(
	ctx context.Context,
	found upload,
	claim uuid.UUID,
	content []byte,
) (generated.Upload, error) {
	const begin = "UPDATE asset_uploads SET session = $3 WHERE id = $1 AND claim = $2"

	const advance = `
		UPDATE asset_uploads u SET received = u.received + $3, tags = array_append(u.tags, $4), progress = $5,
			claim = NULL, claimed_until = NULL, expires_at = ` + lifetime + `
		WHERE u.id = $1 AND u.claim = $2 AND u.expires_at > now()
		RETURNING ` + uploadColumns

	limited, cancel := context.WithTimeout(ctx, storeLimit)

	defer cancel()

	place, err := handler.shelf.Find(limited, found.profile)

	if err != nil {
		return generated.Upload{}, err
	}

	if found.session == nil {
		session, err := place.Begin(limited, found.key)

		if err != nil {
			return generated.Upload{}, unavailable(err)
		}

		if _, err := handler.pool.Exec(ctx, begin, found.ID, claim, session); err != nil {
			return generated.Upload{}, fmt.Errorf("record upload session: %w", err)
		}

		found.session = &session
	}

	hash := sha256.New()

	if len(found.progress) > 0 {
		if err := hash.(encoding.BinaryUnmarshaler).UnmarshalBinary(found.progress); err != nil {
			return generated.Upload{}, fmt.Errorf("resume digest: %w", err)
		}
	}

	_, _ = hash.Write(content)

	progress, err := hash.(encoding.BinaryMarshaler).MarshalBinary()

	if err != nil {
		return generated.Upload{}, fmt.Errorf("save digest: %w", err)
	}

	part := asset.Part{Key: found.key, Session: *found.session, Number: len(found.tags) + 1, Offset: found.Received}
	tag, err := place.Write(limited, part, content)

	if err != nil {
		return generated.Upload{}, unavailable(err)
	}

	advanced, err := collect(ctx, handler.pool, scanUpload, advance, found.ID, claim, len(content), tag, progress)

	if err != nil {
		return generated.Upload{}, err
	}

	if len(advanced) == 0 {
		return generated.Upload{}, contested()
	}

	return advanced[0], nil
}

func (handler *Handler) CompleteUpload(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.UploadPath,
) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(finishLimit + claimMargin))

	version, err := handler.completeUpload(r.Context(), workspace, id)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, version)
}

func (handler *Handler) completeUpload(
	ctx context.Context,
	workspace uuid.UUID,
	id uuid.UUID,
) (generated.AssetVersion, error) {
	found, err := handler.findUpload(ctx, workspace, id)

	if err != nil {
		return generated.AssetVersion{}, err
	}

	if err := permitUpload(ctx, handler.pool, found); err != nil {
		return generated.AssetVersion{}, err
	}

	if found.asset != nil {
		return findVersion(ctx, handler.pool, *found.asset, *found.version)
	}

	if found.Received != found.Size {
		return generated.AssetVersion{}, misplaced(found.Received)
	}

	if err := handler.verifyUpload(ctx, found); err != nil {
		return generated.AssetVersion{}, err
	}

	claim, err := handler.claimUpload(ctx, &found, finishLimit)

	if err != nil {
		return generated.AssetVersion{}, err
	}

	// A proxy or the caller may give up before storage finishes. A repeated request then finds the version.
	version, err := handler.finishUpload(context.WithoutCancel(ctx), found, claim)

	if err != nil {
		handler.dropClaim(ctx, id, claim)
	}

	return version, err
}

// verifyUpload ends an upload whose content is not what its author declared, because no further part could correct it.
func (handler *Handler) verifyUpload(ctx context.Context, found upload) error {
	const reject = "UPDATE asset_uploads SET expires_at = now() WHERE id = $1 AND asset_id IS NULL"

	hash := sha256.New()

	if err := hash.(encoding.BinaryUnmarshaler).UnmarshalBinary(found.progress); err != nil {
		return fmt.Errorf("resume digest: %w", err)
	}

	if hex.EncodeToString(hash.Sum(nil)) == found.Digest {
		return nil
	}

	if _, err := handler.pool.Exec(ctx, reject, found.ID); err != nil {
		return fmt.Errorf("reject upload: %w", err)
	}

	return fault.Unprocessable(
		"digest_mismatch", "The received content does not have the declared digest. Start the upload again.",
	)
}

func (handler *Handler) finishUpload(
	ctx context.Context,
	found upload,
	claim uuid.UUID,
) (generated.AssetVersion, error) {
	const stored = `
		SELECT EXISTS (SELECT 1 FROM asset_objects WHERE workspace_id = $1 AND digest = $2 AND discarded_at IS NULL)`

	var known bool

	// The caller has sent every byte, so using content the workspace already had tells them nothing.
	if err := handler.pool.QueryRow(ctx, stored, found.workspace, found.Digest).Scan(&known); err != nil {
		return generated.AssetVersion{}, fmt.Errorf("read asset object: %w", err)
	}

	for {
		if !known {
			if err := handler.finishObject(ctx, found); err != nil {
				return generated.AssetVersion{}, err
			}
		}

		var version generated.AssetVersion

		err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
			version, err = publishVersion(ctx, tx, found, claim, !known)

			return err
		})

		if !errors.Is(err, errReplaced) {
			return version, err
		}

		if !known {
			return generated.AssetVersion{}, contested()
		}

		known = false
	}
}

func (handler *Handler) finishObject(ctx context.Context, found upload) error {
	limited, cancel := context.WithTimeout(ctx, finishLimit)

	defer cancel()

	place, err := handler.shelf.Find(limited, found.profile)

	if err != nil {
		return err
	}

	whole := asset.Whole{Key: found.key, Session: *found.session, Tags: found.tags, Size: found.Size}

	if err := place.Finish(limited, whole); err != nil {
		return unavailable(err)
	}

	return nil
}

// publishVersion makes the content a version. Finished says that storage holds the upload's own object, which is
// otherwise deleted with the upload because the workspace already had the same content.
func publishVersion(
	ctx context.Context,
	tx pgx.Tx,
	found upload,
	claim uuid.UUID,
	finished bool,
) (generated.AssetVersion, error) {
	const store = `
		INSERT INTO asset_objects (id, workspace_id, digest, size, profile, key)
		SELECT id, workspace_id, digest, size, profile, key FROM asset_uploads WHERE id = $1
		ON CONFLICT DO NOTHING`

	// The lock keeps collection away from content that only this transaction is about to reference.
	const choose = `
		SELECT id FROM asset_objects WHERE workspace_id = $1 AND digest = $2 AND discarded_at IS NULL FOR SHARE`

	// The row stays until it expires, so that a repeated request returns the same version.
	const settle = `
		UPDATE asset_uploads SET asset_id = $3, version = $4, claim = NULL, claimed_until = NULL
		WHERE id = $1 AND claim = $2 AND expires_at > now()`

	if err := permitUpload(ctx, tx, found); err != nil {
		return generated.AssetVersion{}, err
	}

	if finished {
		if _, err := tx.Exec(ctx, store, found.ID); err != nil {
			return generated.AssetVersion{}, fmt.Errorf("record asset object: %w", err)
		}
	}

	var content uuid.UUID

	err := tx.QueryRow(ctx, choose, found.workspace, found.Digest).Scan(&content)

	if errors.Is(err, pgx.ErrNoRows) {
		return generated.AssetVersion{}, errReplaced
	}

	if err != nil {
		return generated.AssetVersion{}, fmt.Errorf("read asset object: %w", err)
	}

	id, version, created, err := appendVersion(ctx, tx, found, content)

	if err != nil {
		return generated.AssetVersion{}, err
	}

	settled, err := tx.Exec(ctx, settle, found.ID, claim, id, version)

	if err != nil {
		return generated.AssetVersion{}, fmt.Errorf("settle upload: %w", err)
	}

	if settled.RowsAffected() == 0 {
		return generated.AssetVersion{}, contested()
	}

	err = audit.Write(ctx, tx, audit.Record{
		Workspace: found.workspace,
		Action:    "asset.published",
		Kind:      "asset",
		Resource:  id,
		Scope:     found.ScopeID,
		Details: map[string]any{
			"name": found.Name, "version": version, "digest": found.Digest, "size": found.Size, "created": created,
		},
	})

	if err != nil {
		return generated.AssetVersion{}, err
	}

	return findVersion(ctx, tx, id, version)
}

// appendVersion returns the asset and version that hold the content, and whether the version is new.
func appendVersion(
	ctx context.Context,
	tx pgx.Tx,
	found upload,
	content uuid.UUID,
) (uuid.UUID, int, bool, error) {
	const name = `
		INSERT INTO assets AS a (id, workspace_id, scope_id, name) VALUES ($1, $2, $3, $4)
		ON CONFLICT (scope_id, name) WHERE archived_at IS NULL DO UPDATE SET updated_at = now()
		RETURNING a.id, a.latest_version`

	const same = `
		SELECT EXISTS (SELECT 1 FROM asset_versions WHERE asset_id = $1 AND version = $2 AND object_id = $3)`

	const insert = `
		INSERT INTO asset_versions (workspace_id, asset_id, version, digest, size, label, object_id, author_kind,
			author_id, author_name)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`

	const advance = "UPDATE assets SET latest_version = $2 WHERE id = $1"

	id, err := uuid.NewV7()

	if err != nil {
		return uuid.Nil, 0, false, fmt.Errorf("create asset ID: %w", err)
	}

	var latest int

	err = tx.QueryRow(ctx, name, id, found.workspace, found.ScopeID, found.Name).Scan(&id, &latest)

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

	author := access.Current(ctx)

	_, err = tx.Exec(
		ctx, insert, found.workspace, id, latest+1, found.Digest, found.Size, found.Label, content, author.Kind,
		author.Identifier(), author.Name,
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

// permitUpload repeats the check that started the upload, because the grant may have ended since.
func permitUpload(ctx context.Context, source database.Source, found upload) error {
	return access.Require(ctx, source, access.Request{
		Workspace: found.workspace, Permission: access.ConfigWrite, Scope: found.ScopeID,
	})
}

// findUpload returns only the caller's own uploads.
func (handler *Handler) findUpload(ctx context.Context, workspace uuid.UUID, id uuid.UUID) (upload, error) {
	const statement = `
		SELECT ` + uploadColumns + `, u.session, u.tags, u.progress, u.asset_id, u.version, u.profile,
			u.key FROM asset_uploads u
		WHERE u.workspace_id = $1 AND u.id = $2 AND u.author_id = $3 AND u.expires_at > now()`

	found := upload{workspace: workspace}

	fields := append(
		uploadFields(&found.Upload), &found.session, &found.tags, &found.progress, &found.asset, &found.version,
		&found.profile, &found.key,
	)

	err := handler.pool.QueryRow(ctx, statement, workspace, id, access.Current(ctx).ID).Scan(fields...)

	if errors.Is(err, pgx.ErrNoRows) {
		return upload{}, fault.Missing("upload")
	}

	if err != nil {
		return upload{}, fmt.Errorf("read upload: %w", err)
	}

	return found, nil
}

// claimUpload gives this request the only right to touch the upload's storage, without holding a connection for it.
func (handler *Handler) claimUpload(
	ctx context.Context,
	found *upload,
	limit time.Duration,
) (uuid.UUID, error) {
	const statement = `
		UPDATE asset_uploads u SET claim = $3, claimed_until = now() + $4::interval
		WHERE u.id = $1 AND u.received = $2 AND u.asset_id IS NULL AND u.expires_at > now() AND ` + claimFree + `
		RETURNING u.session, u.tags, u.progress`

	claim := uuid.New()
	row := handler.pool.QueryRow(ctx, statement, found.ID, found.Received, claim, limit+claimMargin)
	err := row.Scan(&found.session, &found.tags, &found.progress)

	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, contested()
	}

	if err != nil {
		return uuid.Nil, fmt.Errorf("claim upload: %w", err)
	}

	return claim, nil
}

func (handler *Handler) dropClaim(ctx context.Context, id uuid.UUID, claim uuid.UUID) {
	const statement = "UPDATE asset_uploads SET claim = NULL, claimed_until = NULL WHERE id = $1 AND claim = $2"

	// The request may have been cancelled. A claim that cannot be dropped lapses.
	limited, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)

	defer cancel()

	if _, err := handler.pool.Exec(limited, statement, id, claim); err != nil {
		handler.logger.WarnContext(limited, "An upload claim could not be released.", "error", err)
	}
}

func contested() error {
	return fault.Conflict("upload_busy", "Another request is working on this upload. Read its progress and try again.")
}

func misplaced(received int64) error {
	return fault.Conflict("upload_offset", "Continue the upload where the server stopped receiving it.").
		Detailed(map[string]any{"received": received})
}

func uploadFields(found *generated.Upload) []any {
	return []any{
		&found.ID, &found.ScopeID, &found.Name, &found.Label, &found.Digest, &found.Size, &found.PartSize,
		&found.Received, &found.CreatedAt, &found.ExpiresAt,
	}
}

func scanUpload(row pgx.CollectableRow) (generated.Upload, error) {
	var found generated.Upload

	err := row.Scan(uploadFields(&found)...)

	return found, err
}
