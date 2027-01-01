package discovery

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/protections"
	"github.com/vontask/runtime/internal/control/secrets"
	"github.com/vontask/runtime/internal/discovery"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/sensitive"
)

// beneath finds the instances of a group and of the groups beneath it. A group that the caller cannot see has none.
func beneath(ctx context.Context) string {
	return `
	WITH RECURSIVE below (id) AS (
		SELECT s.id FROM scopes s WHERE s.workspace_id = $1 AND s.id = $6::uuid AND ` + access.ScopedNameable(ctx, "s", 2) + `
		UNION SELECT e.child_id FROM below b JOIN group_edges e ON e.parent_id = b.id
	), members AS MATERIALIZED (
		SELECT DISTINCT m.instance_id FROM below b JOIN group_matches m ON m.group_id = b.id
	)`
}

// selected keeps the instances, i, that the caller can read and that pass the filters. The parameters are the
// workspace, the caller, their roles, the position, the scope, the group, the environment, and the instance.
func selected(ctx context.Context) string {
	return `
	i.workspace_id = $1 AND i.removed_at IS NULL
	AND ` + access.ScopedInstanceClause(ctx, "i.id", "i.application_id", "i.environment_id", 2) + `
	AND ($5::uuid IS NULL OR EXISTS (
		SELECT 1 FROM scopes s WHERE s.id = i.application_id AND $5 = ANY (s.lineage)
	))
	AND ($6::uuid IS NULL OR i.id IN (SELECT instance_id FROM members))
	AND ($7::uuid IS NULL OR i.environment_id = $7)
	AND ($8::uuid IS NULL OR i.id = $8)`
}

func (handler *Handler) ListDiscoveredFiles(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListDiscoveredFilesParams,
) {
	ctx := r.Context()
	// The page is chosen first, so that instances with the same content are counted for its rows alone.
	statement := beneath(ctx) + `, page AS MATERIALIZED (
			SELECT f.*, i.application_id, i.environment_id, i.name FROM discovery_files f
			JOIN instances i ON i.id = f.instance_id
			WHERE f.workspace_id = $1 AND ($4::uuid IS NULL OR f.id < $4) AND ` + selected(ctx) + `
				AND ($9::text IS NULL OR strpos(lower(f.path), lower($9)) > 0)
				AND ($10::text[] IS NULL OR f.state = ANY ($10))
				AND ($14::text[] IS NULL OR f.adoption = ANY ($14))
			ORDER BY f.id DESC LIMIT $11
		)
		SELECT f.id, f.application_id, f.environment_id, f.instance_id, f.name, f.path, f.size, f.digest, f.modified_at,
			f.first_at, f.latest_at, f.state, f.withheld, coalesce(f.expires_at > now(), false),
			CASE WHEN f.expires_at > now() THEN f.expires_at END,
			(SELECT d.id FROM drafts d WHERE d.id = f.draft_id AND ` + configuration.ReadableDraft(ctx, 12) + `),
			(SELECT count(*) FROM instances i JOIN discovery_files o ON o.instance_id = i.id AND o.path = f.path
				WHERE i.application_id = f.application_id AND i.environment_id = f.environment_id
					AND i.removed_at IS NULL
					AND (o.id = f.id OR (o.digest = f.digest AND NOT o.managed AND NOT o.gone))
					AND ` + access.ScopedInstanceClause(ctx, "i.id", "i.application_id", "i.environment_id", 2) + `),
			u.state, u.code, f.adoption, f.adoption_code, f.adoption_message
		FROM page f LEFT JOIN LATERAL (
			SELECT nullif(r.state, 'withdrawn') AS state, r.code FROM asset_requests r
			WHERE r.workspace_id = f.workspace_id AND r.holder = '` + Holder + `' AND r.reference = f.id
				AND r.digest = f.digest
			ORDER BY r.id DESC LIMIT 1
		) u ON true ORDER BY f.id DESC`

	if err := access.Reachable(ctx, handler.pool, workspace, access.InstanceRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	before, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	caller := access.Author(ctx).ID

	found, err := collect(
		ctx, handler.pool, scanFile, statement, workspace, caller, access.Allowed(ctx, access.InstanceRead), before,
		params.ScopeID, params.GroupID, params.EnvironmentID, params.InstanceID, params.Path, params.State, limit+1,
		caller, access.Allowed(ctx, access.ConfigRead), params.Adoption,
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := httpapi.Paginate(found, limit, func(item generated.DiscoveredFile) uuid.UUID {
		return item.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.DiscoveredFilePage{Items: items, NextCursor: next})
}

func scanFile(row pgx.CollectableRow) (generated.DiscoveredFile, error) {
	var file generated.DiscoveredFile
	var state *generated.DiscoveredUploadState
	var adoption *generated.DiscoveredAdoptionState
	var code, reason, message *string

	err := row.Scan(
		&file.ID, &file.ApplicationID, &file.EnvironmentID, &file.InstanceID, &file.InstanceName, &file.Path,
		&file.Size, &file.Digest, &file.ModifiedAt, &file.FirstAt, &file.LatestAt, &file.State, &file.Withheld,
		&file.Content, &file.ExpiresAt, &file.DraftID, &file.Instances,
		&state, &code, &adoption, &reason, &message,
	)

	if state != nil {
		file.Upload = &generated.DiscoveredUpload{State: *state, Code: code}
	}

	if adoption != nil {
		file.Adoption = &generated.DiscoveredAdoption{State: *adoption, Code: reason, Message: message}
	}

	return file, err
}

func (handler *Handler) ListInventories(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListInventoriesParams,
) {
	ctx := r.Context()

	statement := beneath(ctx) + `
		SELECT v.instance_id, i.name, i.application_id, i.environment_id, v.searched_at, v.complete, v.limited, v.files,
			v.folders, v.requested_at
		FROM discovery_inventories v JOIN instances i ON i.id = v.instance_id
		WHERE v.workspace_id = $1 AND ($4::uuid IS NULL OR v.instance_id > $4) AND ` + selected(ctx) + `
		ORDER BY v.instance_id LIMIT $9`

	if err := access.Reachable(ctx, handler.pool, workspace, access.InstanceRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	after, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)

	found, err := collect(
		ctx, handler.pool, scanInventory, statement, workspace, access.Subject(ctx),
		access.Allowed(ctx, access.InstanceRead), after, params.ScopeID, params.GroupID, params.EnvironmentID,
		params.InstanceID, limit+1,
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := httpapi.Paginate(found, limit, func(item generated.DiscoveryInventory) uuid.UUID {
		return item.InstanceID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.DiscoveryInventoryPage{Items: items, NextCursor: next})
}

func scanInventory(row pgx.CollectableRow) (generated.DiscoveryInventory, error) {
	var inventory generated.DiscoveryInventory
	var content []byte
	var folders []protocol.Folder

	err := row.Scan(
		&inventory.InstanceID, &inventory.InstanceName, &inventory.ApplicationID, &inventory.EnvironmentID,
		&inventory.At, &inventory.Complete, &inventory.Limit, &inventory.Files, &content, &inventory.RequestedAt,
	)

	if err != nil {
		return inventory, err
	}

	if err := json.Unmarshal(content, &folders); err != nil {
		return inventory, fmt.Errorf("decode folders: %w", err)
	}

	inventory.Folders = make([]generated.DiscoveryFolder, len(folders))

	for index, folder := range folders {
		inventory.Folders[index] = generated.DiscoveryFolder{
			Path: folder.Path, Files: folder.Files, Bytes: folder.Bytes,
		}
	}

	return inventory, nil
}

// GetDiscoveredContent returns the text only after its record commits, as for a secret.
func (handler *Handler) GetDiscoveredContent(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id uuid.UUID,
) {
	ctx := r.Context()

	var body generated.DiscoveredContent

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		body, err = handler.reveal(ctx, tx, workspace, id)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.Header().Set("Cache-Control", "no-store")

	httpapi.Respond(w, r, http.StatusOK, body)
}

func (handler *Handler) reveal(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
) (generated.DiscoveredContent, error) {
	var body generated.DiscoveredContent

	if err := access.Reachable(ctx, tx, workspace, access.InstanceRead); err != nil {
		return body, err
	}

	files, err := findFiles(ctx, tx, workspace, []uuid.UUID{id}, "")

	if err != nil {
		return body, err
	}

	file, visible := files[id]

	if !visible {
		return body, fault.Missing("file")
	}

	// Asking for the permissions one by one makes the refusal and its record name the missing one.
	for _, request := range []access.Request{
		{Permission: access.FileRead, Instance: file.spot.instance},
		{Permission: access.ConfigRead},
	} {
		request.Workspace = workspace
		request.Scope = file.spot.application
		request.Environment = &file.spot.environment

		if err := access.Require(ctx, tx, request); err != nil {
			return body, err
		}
	}

	if file.hidden {
		return body, fault.New(http.StatusForbidden, protections.CodeProtected, "This path is protected from you.")
	}

	if file.refusal != nil {
		return body, file.refusal
	}

	held, err := handler.open(ctx, file)

	if err != nil {
		return body, err
	}

	body.Content = held.Content
	body.Findings = describeFindings(held.Findings)
	body.Digest = *file.digest
	body.ExpiresAt = *file.expires

	return body, audit.Write(ctx, tx, audit.Record{
		Workspace: workspace, Action: "discovered_file.read", Kind: "discovered_file", Resource: id,
		Scope: file.spot.application, Environment: &file.spot.environment,
		Details: map[string]any{"instanceId": file.spot.instance, "path": file.path, "digest": body.Digest},
	})
}

func (handler *Handler) open(ctx context.Context, file *stored) (collected, error) {
	var held collected

	text, err := handler.vault.Unseal(ctx, Contents, file.spot.workspace, file.id, file.version, file.sealed)

	if err != nil {
		return held, fmt.Errorf("open discovered content: %w", err)
	}

	if err := json.Unmarshal([]byte(text), &held); err != nil {
		return held, fmt.Errorf("decode discovered content: %w", err)
	}

	return held, nil
}

// stored is a file as an action on it needs it.
type stored struct {
	id uuid.UUID

	spot place

	path string

	digest *string

	size int64

	placement int64

	state generated.DiscoveredState

	version int

	sealed secrets.Envelope

	expires *time.Time

	// lineage leads from the workspace to the application.
	lineage []uuid.UUID

	// withheld is empty for a file whose text may be collected.
	withheld discovery.Reason

	// refusal is why the content cannot be used, whoever asks for it.
	refusal *fault.Error

	// reads and edits say whether the caller may read the content, and change the configuration of the target.
	reads bool

	edits bool

	// hidden is true when a policy protects the path from the caller.
	hidden bool

	// detector follows the detection policies of the target. Only an import sets it.
	detector *sensitive.Detector
}

// findFiles reads the files whose instance the caller can read. Others are absent, as if they did not exist. The server
// itself reads all of them when it acts for a policy. Locking is a clause for f, or empty.
func findFiles(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	ids []uuid.UUID,
	locking string,
) (map[uuid.UUID]*stored, error) {
	statement := `
		SELECT f.id, i.id, i.application_id, i.environment_id, f.path, f.digest, f.size, i.placement, f.state, f.withheld, f.version,
			f.ciphertext, f.nonce, f.wrapped_key, f.key_nonce, f.key_id, f.expires_at,
			coalesce(f.expires_at > now(), false), s.lineage,
			$11 OR (` + access.ScopedInstanceClause(ctx, "i.id", "i.application_id", "i.environment_id", 5) + `
				AND ` + access.ScopedClause(ctx, "i.application_id", "i.environment_id", 7) + `),
			$11 OR ` + access.ScopedClause(ctx, "i.application_id", "i.environment_id", 9) + `
		FROM discovery_files f JOIN instances i ON i.id = f.instance_id JOIN scopes s ON s.id = i.application_id
		WHERE f.workspace_id = $1 AND f.id = ANY ($2) AND i.removed_at IS NULL
			AND ($11 OR ` + access.ScopedInstanceClause(ctx, "i.id", "i.application_id", "i.environment_id", 3) + `)
		ORDER BY f.id ` + locking

	caller := access.Author(ctx).ID

	rows, err := source.Query(
		ctx, statement, workspace, ids, caller, access.Allowed(ctx, access.InstanceRead), caller,
		access.Allowed(ctx, access.FileRead), caller, access.Allowed(ctx, access.ConfigRead), caller,
		access.Allowed(ctx, access.ConfigWrite), configuration.Entrusted(ctx),
	)

	if err != nil {
		return nil, fmt.Errorf("read discovered files: %w", err)
	}

	defer rows.Close()

	files := make(map[uuid.UUID]*stored, len(ids))

	for rows.Next() {
		var withheld, key *string
		var available bool

		file := &stored{spot: place{workspace: workspace}}

		err := rows.Scan(
			&file.id, &file.spot.instance, &file.spot.application, &file.spot.environment, &file.path, &file.digest,
			&file.size, &file.placement, &file.state, &withheld, &file.version, &file.sealed.Ciphertext, &file.sealed.Nonce, &file.sealed.Wrapped,
			&file.sealed.Binding, &key, &file.expires, &available, &file.lineage, &file.reads,
			&file.edits,
		)

		if err != nil {
			return nil, fmt.Errorf("read discovered files: %w", err)
		}

		if key != nil {
			file.sealed.KeyID = *key
		}

		if withheld != nil {
			file.withheld = discovery.Reason(*withheld)
			file.refusal = fault.Conflict("content_withheld", "The content of this file was not collected.").
				Detailed(map[string]any{"withheld": *withheld})
		} else if !available {
			file.refusal = fault.Conflict(
				"content_unavailable", "The content of this file is not stored now. Ask its instance to search again.",
			)
		}

		files[file.id] = file
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read discovered files: %w", err)
	}

	// Loop holds no grant, and what it may do is up to its mandate.
	if configuration.Entrusted(ctx) || len(files) == 0 {
		return files, nil
	}

	instances := make([]uuid.UUID, 0, len(files))

	for _, file := range files {
		instances = append(instances, file.spot.instance)
	}

	protected, err := protections.Binding(ctx, source, workspace, instances)

	if err != nil {
		return nil, err
	}

	for _, file := range files {
		_, file.hidden = protected[file.spot.instance].Match("", file.path)
	}

	return files, nil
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
		return nil, fmt.Errorf("read discovery: %w", err)
	}

	items, err := pgx.CollectRows(rows, scan)

	if err != nil {
		return nil, fmt.Errorf("read discovery: %w", err)
	}

	return items, nil
}
