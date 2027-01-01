package mirrors

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/intake"
)

// snapshot is everything that one commit is made from, except for the content of files and templates. Its fields are
// exported only so that they enter the fingerprint.
type snapshot struct {
	Header header

	Message string

	Environments []environmentFile

	Scopes []scopeRow

	Secrets []secretFile

	Assets []assetFile

	Datastores []datastoreFile

	Templates []templateRow

	Entries []entryRow
}

type scopeRow struct {
	scopeFile

	Parent *uuid.UUID
}

type templateRow struct {
	templateFile

	Stored []storedVersion
}

type storedVersion struct {
	Version int

	Digest string

	Note string

	Allowed []string
}

type entryRow struct {
	entryFile

	Scope uuid.UUID

	Environment *uuid.UUID

	Content string

	Patch []byte

	Workload []byte

	Literal *string

	Secret *uuid.UUID

	SecretVersion *int

	Permitted []string
}

// fingerprint is equal for snapshots that lead to equal trees. Included is whether content is copied where somebody
// allowed a credential in it.
func (snapshot *snapshot) fingerprint(policies map[intake.Location]intake.Policy, included bool) (string, error) {
	rules := map[string]intake.Policy{}

	for location, policy := range policies {
		rules[location.Scope.String()+"/"+location.Environment.String()] = policy
	}

	content, err := json.Marshal([]any{formatVersion, included, snapshot, rules})

	if err != nil {
		return "", fmt.Errorf("encode snapshot: %w", err)
	}

	sum := sha256.Sum256(content)

	return hex.EncodeToString(sum[:]), nil
}

func collect[Row any](
	ctx context.Context,
	source database.Source,
	scan pgx.RowToFunc[Row],
	statement string,
	arguments ...any,
) ([]Row, error) {
	rows, err := source.Query(ctx, statement, arguments...)

	if err != nil {
		return nil, fmt.Errorf("read mirror content: %w", err)
	}

	found, err := pgx.CollectRows(rows, scan)

	if err != nil {
		return nil, fmt.Errorf("read mirror content: %w", err)
	}

	return found, nil
}

// readHeader describes a revision. Revision zero stands for a workspace that has published nothing yet.
func readHeader(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	revision int64,
) (header, string, error) {
	const named = "SELECT id, name, slug, created_at FROM workspaces WHERE id = $1"

	const published = `
		SELECT r.message, r.author_kind, r.author_id, r.author_name, r.created_at, m.scope_id, m.former_id, m.parent_id
		FROM revisions r LEFT JOIN scope_moves m ON m.workspace_id = r.workspace_id AND m.revision = r.number
		WHERE r.workspace_id = $1 AND r.number = $2`

	found := header{Format: formatVersion, Revision: edition{Number: revision}}
	about := &found.Workspace

	err := source.QueryRow(ctx, named, workspace).Scan(&about.ID, &about.Name, &about.Slug, &found.Revision.PublishedAt)

	if err != nil {
		return found, "", fmt.Errorf("read workspace: %w", err)
	}

	found.Revision.PublishedAt = found.Revision.PublishedAt.UTC()

	if revision == 0 {
		return found, "Describe the workspace before its first revision", nil
	}

	var message string
	var writer author
	var scope, former, parent *uuid.UUID

	err = source.QueryRow(ctx, published, workspace, revision).Scan(
		&message, &writer.Kind, &writer.ID, &writer.Name, &found.Revision.PublishedAt, &scope, &former, &parent,
	)

	if err != nil {
		return found, "", fmt.Errorf("read revision: %w", err)
	}

	found.Revision.PublishedAt = found.Revision.PublishedAt.UTC()
	found.Revision.Author = &writer

	if scope != nil {
		found.Revision.Move = &move{Scope: *scope, Former: *former, Parent: *parent}
	}

	return found, message, nil
}

// readSnapshot reads the configuration at a revision. A past one leaves out what was created after it. Names, slugs,
// and archiving are always those of today, because Runtime keeps no history of them.
func readSnapshot(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	revision int64,
	past bool,
) (*snapshot, error) {
	const environments = `
		SELECT id, name, slug, archived_at IS NOT NULL FROM environments
		WHERE workspace_id = $1 AND ($2::timestamptz IS NULL OR created_at <= $2) ORDER BY id`

	// A scope under a deleted one is not reached and stays out together with it.
	const scopes = `
		WITH RECURSIVE former AS (
			SELECT DISTINCT ON (scope_id) scope_id, former_id FROM scope_moves
			WHERE workspace_id = $1 AND revision > $3 ORDER BY scope_id, revision
		), homes AS MATERIALIZED (
			SELECT s.id, s.kind, s.name, s.slug, s.archived_at IS NOT NULL AS archived,
				coalesce(f.former_id, s.parent_id) AS parent_id
			FROM scopes s LEFT JOIN former f ON f.scope_id = s.id
			WHERE s.workspace_id = $1 AND s.deleted_at IS NULL AND ($2::timestamptz IS NULL OR s.created_at <= $2)
		), tree AS (
			SELECT homes.*, 0 AS depth FROM homes WHERE parent_id IS NULL
			UNION ALL
			SELECT h.*, t.depth + 1 FROM tree t JOIN homes h ON h.parent_id = t.id
		)
		SELECT id, kind, name, slug, archived, parent_id FROM tree ORDER BY depth, id`

	const secrets = `
		SELECT id, name, scope_id, environment_id, latest_version FROM secrets
		WHERE workspace_id = $1 AND latest_version > 0 AND ($2::timestamptz IS NULL OR created_at <= $2) ORDER BY id`

	const assets = `
		SELECT a.id, a.name, a.scope_id, a.archived_at IS NOT NULL, v.list FROM assets a
		JOIN LATERAL (
			SELECT json_agg(json_build_object('version', version, 'digest', digest, 'size', size) ORDER BY version) AS list
			FROM asset_versions WHERE asset_id = a.id AND ($2::timestamptz IS NULL OR created_at <= $2)
		) v ON v.list IS NOT NULL
		WHERE a.workspace_id = $1 ORDER BY a.id`

	const datastores = `
		SELECT b.id, d.name, b.scope_id, b.environment_id, coalesce(
			(SELECT array_agg(DISTINCT output_name ORDER BY output_name) FROM datastore_binding_items
				WHERE binding_id = b.id), '{}')
		FROM datastore_bindings b JOIN datastores d ON d.id = b.datastore_id
		WHERE b.workspace_id = $1 AND ($2::timestamptz IS NULL OR b.created_at <= $2) ORDER BY b.id`

	const templates = `
		SELECT t.id, t.name, t.description, t.scope_id, t.archived_at IS NOT NULL, v.list FROM templates t
		JOIN LATERAL (
			SELECT json_agg(json_build_object('Version', version, 'Digest', digest, 'Note', coalesce(note, ''),
				'Allowed', to_json(allowed)) ORDER BY version) AS list
			FROM template_versions WHERE template_id = t.id AND ($2::timestamptz IS NULL OR created_at <= $2)
		) v ON v.list IS NOT NULL
		WHERE t.workspace_id = $1 ORDER BY t.id`

	const entries = `
		SELECT e.id, x.kind, e.path, x.revision, x.mandatory, x.include, x.exclude, x.executable, x.template, b.size,
			e.scope_id, e.environment_id, coalesce(x.digest, ''), x.patch::text, x.workload::text, x.literal, x.secret_id,
			x.secret_version, x.asset_id, x.asset_version, a.name, v.digest, v.size, x.allowed
		FROM entries e
		JOIN LATERAL (
			SELECT * FROM entry_versions WHERE entry_id = e.id AND revision <= $2 ORDER BY revision DESC LIMIT 1
		) x ON NOT x.deleted
		LEFT JOIN blobs b ON b.workspace_id = e.workspace_id AND b.digest = x.digest
		LEFT JOIN assets a ON a.id = x.asset_id
		LEFT JOIN asset_versions v ON v.asset_id = x.asset_id AND v.version = x.asset_version
		WHERE e.workspace_id = $1 ORDER BY e.id`

	var loaded snapshot
	var until *time.Time
	var err error

	if loaded.Header, loaded.Message, err = readHeader(ctx, source, workspace, revision); err != nil {
		return nil, err
	}

	if past {
		until = &loaded.Header.Revision.PublishedAt
	}

	loaded.Environments, err = collect(ctx, source, func(row pgx.CollectableRow) (found environmentFile, err error) {
		err = row.Scan(&found.ID, &found.Name, &found.Slug, &found.Archived)

		return found, err
	}, environments, workspace, until)

	if err != nil {
		return nil, err
	}

	loaded.Scopes, err = collect(ctx, source, func(row pgx.CollectableRow) (found scopeRow, err error) {
		err = row.Scan(&found.ID, &found.Kind, &found.Name, &found.Slug, &found.Archived, &found.Parent)

		return found, err
	}, scopes, workspace, until, revision)

	if err != nil {
		return nil, err
	}

	loaded.Secrets, err = collect(ctx, source, func(row pgx.CollectableRow) (found secretFile, err error) {
		err = row.Scan(&found.ID, &found.Name, &found.Scope, &found.Environment, &found.Version)

		return found, err
	}, secrets, workspace, until)

	if err != nil {
		return nil, err
	}

	loaded.Assets, err = collect(ctx, source, func(row pgx.CollectableRow) (found assetFile, err error) {
		err = row.Scan(&found.ID, &found.Name, &found.Scope, &found.Archived, &found.Versions)

		return found, err
	}, assets, workspace, until)

	if err != nil {
		return nil, err
	}

	loaded.Datastores, err = collect(ctx, source, func(row pgx.CollectableRow) (found datastoreFile, err error) {
		err = row.Scan(&found.ID, &found.Datastore, &found.Scope, &found.Environment, &found.Outputs)

		return found, err
	}, datastores, workspace, until)

	if err != nil {
		return nil, err
	}

	loaded.Templates, err = collect(ctx, source, func(row pgx.CollectableRow) (found templateRow, err error) {
		err = row.Scan(&found.ID, &found.Name, &found.Description, &found.Scope, &found.Archived, &found.Stored)

		return found, err
	}, templates, workspace, until)

	if err != nil {
		return nil, err
	}

	loaded.Entries, err = collect(ctx, source, scanEntry, entries, workspace, revision)

	return &loaded, err
}

func scanEntry(row pgx.CollectableRow) (entryRow, error) {
	var found entryRow
	var asset *uuid.UUID
	var version *int
	var name, digest, patch, workload *string
	var size *int64

	err := row.Scan(
		&found.ID, &found.Kind, &found.Path, &found.Revision, &found.Mandatory, &found.Include, &found.Exclude,
		&found.Executable, &found.Template, &found.Size, &found.Scope, &found.Environment, &found.Content, &patch,
		&workload, &found.Literal, &found.Secret, &found.SecretVersion, &asset, &version, &name, &digest, &size,
		&found.Permitted,
	)

	if err != nil {
		return found, err
	}

	if patch != nil {
		found.Patch = []byte(*patch)
	}

	if workload != nil {
		found.Workload = []byte(*workload)
	}

	if asset != nil {
		found.Asset = &assetUse{ID: *asset, Name: *name, Version: *version, Digest: *digest}
		found.Size = size
	}

	return found, nil
}
