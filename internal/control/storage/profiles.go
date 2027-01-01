package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/delivery"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/identity"
	"github.com/vontask/runtime/internal/control/secrets"
)

const (
	tenantLimit = 50

	defaultRegion = "us-east-1"

	// trialLimit leaves time to answer after a test that used all of its own.
	trialLimit = probeLimit + 30*time.Second
)

const tenantColumns = `id, name, endpoint, region, bucket, prefix, path_style, tested_at, passed, author_kind, author_id,
	author_name, created_at, updated_at`

var (
	titlePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

	// regionPattern and bucketPattern keep the SDK from reading either as part of another host name or as an ARN.
	regionPattern = regexp.MustCompile(`^[a-z0-9-]{1,50}$`)

	bucketPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{1,62}$`)
)

// source is where a profile reads. Everything except the name belongs to the credentials.
type source struct {
	name string

	endpoint string

	region string

	bucket string

	prefix string

	path bool
}

// outline describes the profile for approvals and the audit log.
func (source source) outline() map[string]any {
	return map[string]any{
		"name": source.name, "endpoint": source.endpoint, "region": source.region, "bucket": source.bucket,
		"prefix": source.prefix, "pathStyle": source.path,
	}
}

func invalid(field string, message string) error {
	return fault.Invalid(message).Detailed(map[string]any{"field": field})
}

// normalise checks a profile and returns it as it is stored.
func (catalogue *Catalogue) normalise(given source) (source, error) {
	given.endpoint = strings.TrimRight(strings.TrimSpace(given.endpoint), "/")
	given.prefix = strings.Trim(given.prefix, "/")

	if given.region == "" {
		given.region = defaultRegion
	}

	if !titlePattern.MatchString(given.name) {
		return source{}, invalid(
			"name", "A name has at most 63 characters, which are lowercase letters, digits, and hyphens.",
		)
	}

	if uuid.Validate(given.name) == nil {
		return source{}, invalid("name", "The name must not be a UUID, because it could be mistaken for an ID.")
	}

	if !regionPattern.MatchString(given.region) {
		return source{}, invalid("region", "A region consists of lowercase letters, digits, and hyphens.")
	}

	if !bucketPattern.MatchString(given.bucket) {
		return source{}, invalid(
			"bucket", "A bucket has 2 to 63 characters, which are letters, digits, dots, underscores, and hyphens.",
		)
	}

	if len(given.prefix) > 512 || strings.ContainsFunc(given.prefix, unicode.IsControl) ||
		(given.prefix != "" && (path.Clean(given.prefix) != given.prefix || strings.HasPrefix(given.prefix, ".."))) {
		return source{}, invalid("prefix", "The prefix must be a relative path without empty, . or .. parts.")
	}

	if given.endpoint == "" {
		return given, nil
	}

	return given, catalogue.inspect(given)
}

func (catalogue *Catalogue) inspect(given source) error {
	const message = "The endpoint must be an http or https address without a user, query, or fragment."

	parsed, err := url.Parse(given.endpoint)

	if err != nil || len(given.endpoint) > 2048 || (parsed.Scheme != "http" && parsed.Scheme != "https") ||
		parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery ||
		strings.Contains(given.endpoint, "#") {
		return invalid("endpoint", message)
	}

	if strings.HasSuffix(parsed.Path, "/"+given.bucket) {
		return invalid("endpoint", "The endpoint must not end with the name of the bucket.")
	}

	if !delivery.Permits(parsed.Hostname(), catalogue.networks) {
		return fault.Unprocessable(delivery.CodeAddress, addressMessage).Detailed(map[string]any{"field": "endpoint"})
	}

	return nil
}

// accept checks the credentials, which are always given together.
func accept(identifier *string, secret *string) (importKeys, error) {
	if identifier == nil || secret == nil {
		return importKeys{}, invalid("secretAccessKey", "Enter the access key ID and the secret access key.")
	}

	keys := importKeys{Identifier: *identifier, Secret: *secret}

	if !printable(keys.Identifier, 256) {
		return importKeys{}, invalid("accessKeyId", "The access key ID must be one line of printable ASCII characters.")
	}

	if !printable(keys.Secret, 1024) {
		return importKeys{}, invalid(
			"secretAccessKey", "The secret access key must be one line of printable ASCII characters.",
		)
	}

	return keys, nil
}

func printable(text string, limit int) bool {
	return text != "" && len(text) <= limit && !strings.ContainsFunc(text, func(letter rune) bool {
		return letter <= ' ' || letter > '~'
	})
}

func manage(ctx context.Context, source database.Source, workspace uuid.UUID) error {
	return access.Require(ctx, source, access.Request{Workspace: workspace, Permission: access.WorkspaceManage})
}

// ListImportSources shows a member what an import can read, without anything about the operator's storage but its name.
func (catalogue *Catalogue) ListImportSources(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
) {
	const statement = "SELECT id, name FROM import_profiles WHERE workspace_id = $1 ORDER BY name"

	ctx := r.Context()
	err := access.Anywhere(ctx, catalogue.pool, workspace, access.ConfigWrite)

	// Somebody who may only back up included instances can import their backups as well.
	if err != nil {
		err = access.Reachable(ctx, catalogue.pool, workspace, access.BackupCreate)
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	rows, err := catalogue.pool.Query(ctx, statement, workspace)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list import sources: %w", err))

		return
	}

	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (generated.ImportSource, error) {
		var id uuid.UUID

		item := generated.ImportSource{Origin: generated.ImportSourceWorkspace}
		err := row.Scan(&id, &item.Name)
		item.Reference = refer(id)

		return item, err
	})

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list import sources: %w", err))

		return
	}

	for _, name := range catalogue.depot.names() {
		if catalogue.depot.profiles[name].places[asset.PurposeImports] != nil && catalogue.admits(workspace, name) {
			items = append(items, generated.ImportSource{
				Reference: name, Name: name, Origin: generated.ImportSourceInstallation,
			})
		}
	}

	httpapi.Respond(w, r, http.StatusOK, generated.ImportSourceList{Items: items})
}

func (catalogue *Catalogue) ListImportProfiles(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
) {
	const statement = "SELECT " + tenantColumns + " FROM import_profiles WHERE workspace_id = $1 ORDER BY name"

	ctx := r.Context()

	if err := manage(ctx, catalogue.pool, workspace); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	rows, err := catalogue.pool.Query(ctx, statement, workspace)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list import profiles: %w", err))

		return
	}

	items, err := pgx.CollectRows(rows, scanProfile)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list import profiles: %w", err))

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.ImportProfileList{Items: items})
}

func scanProfile(row pgx.CollectableRow) (generated.ImportProfile, error) {
	var found generated.ImportProfile
	var endpoint string

	err := row.Scan(
		&found.ID, &found.Name, &endpoint, &found.Region, &found.Bucket, &found.Prefix, &found.PathStyle,
		&found.TestedAt, &found.Passed, &found.Author.Kind, &found.Author.ID, &found.Author.Name, &found.CreatedAt,
		&found.UpdatedAt,
	)

	found.Reference, found.Endpoint = refer(found.ID), optional(endpoint)

	return found, err
}

// fetch reads the one profile that a statement returns.
func fetch(
	ctx context.Context,
	source database.Source,
	statement string,
	arguments ...any,
) (generated.ImportProfile, error) {
	rows, err := source.Query(ctx, statement, arguments...)

	if err != nil {
		return generated.ImportProfile{}, fmt.Errorf("query import profile: %w", err)
	}

	found, err := pgx.CollectExactlyOneRow(rows, scanProfile)

	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return found, fault.Missing("import profile")
	case database.Constraint(err) == "import_profiles_workspace_id_name_key":
		return found, fault.Conflict("import_profile_exists", "The workspace already has an import profile of this name.")
	case err != nil:
		return found, fmt.Errorf("query import profile: %w", err)
	}

	return found, nil
}

func (catalogue *Catalogue) GetImportProfile(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.ImportProfilePath,
) {
	const statement = "SELECT " + tenantColumns + " FROM import_profiles WHERE workspace_id = $1 AND id = $2"

	ctx := r.Context()

	if err := manage(ctx, catalogue.pool, workspace); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	found, err := fetch(ctx, catalogue.pool, statement, workspace, id)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, found)
}

func (catalogue *Catalogue) CreateImportProfile(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
) {
	ctx := r.Context()

	var body generated.ImportProfileCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	given, err := catalogue.normalise(source{
		name: body.Name, endpoint: value(body.Endpoint), region: value(body.Region), bucket: body.Bucket,
		prefix: value(body.Prefix), path: value(body.PathStyle),
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	keys, err := accept(body.AccessKeyID, body.SecretAccessKey)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var created generated.ImportProfile

	err = database.Transact(ctx, catalogue.pool, func(tx pgx.Tx) (err error) {
		created, err = catalogue.create(ctx, tx, workspace, given, keys)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, created)
}

func (catalogue *Catalogue) create(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	given source,
	keys importKeys,
) (generated.ImportProfile, error) {
	const serial = "SELECT pg_advisory_xact_lock(hashtextextended('import-profiles:' || $1::text, 0))"

	const count = "SELECT count(*) FROM import_profiles WHERE workspace_id = $1"

	const insert = `
		INSERT INTO import_profiles (id, workspace_id, name, endpoint, region, bucket, prefix, path_style, ciphertext,
			nonce, wrapped_key, key_nonce, key_id, author_kind, author_id, author_name)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
		RETURNING ` + tenantColumns

	var none generated.ImportProfile
	var held int

	if err := identity.RequireFresh(ctx, tx); err != nil {
		return none, err
	}

	if err := manage(ctx, tx, workspace); err != nil {
		return none, err
	}

	if _, err := tx.Exec(ctx, serial, workspace); err != nil {
		return none, fmt.Errorf("lock import profiles: %w", err)
	}

	if err := tx.QueryRow(ctx, count, workspace).Scan(&held); err != nil {
		return none, fmt.Errorf("count import profiles: %w", err)
	}

	if held >= tenantLimit {
		return none, fault.Conflict("import_profile_limit", "A workspace can have at most 50 import profiles.").
			Detailed(map[string]any{"limit": tenantLimit})
	}

	id, err := uuid.NewV7()

	if err != nil {
		return none, fmt.Errorf("create import profile ID: %w", err)
	}

	change := access.Change{
		Workspace: workspace, Action: "import_profile.created", Resource: id, Places: []access.Place{{}},
		Content: given.outline(),
	}

	if err := catalogue.gate.AdmitChange(ctx, tx, change); err != nil {
		return none, err
	}

	sealed, err := catalogue.seal(ctx, tx, workspace, id, 1, keys)

	if err != nil {
		return none, err
	}

	author := access.Current(ctx)

	created, err := fetch(
		ctx, tx, insert, id, workspace, given.name, given.endpoint, given.region, given.bucket, given.prefix,
		given.path, sealed.Ciphertext, sealed.Nonce, sealed.Wrapped, sealed.Binding, sealed.KeyID, author.Kind,
		author.Identifier(), author.Name,
	)

	if err != nil {
		return none, err
	}

	return created, report(ctx, tx, workspace, id, "import_profile.created", given.outline())
}

func (catalogue *Catalogue) seal(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	version int,
	keys importKeys,
) (secrets.Envelope, error) {
	content, err := json.Marshal(keys)

	if err != nil {
		return secrets.Envelope{}, errors.New("encode import credentials")
	}

	return catalogue.vault.Seal(ctx, tx, ImportCredentials, workspace, id, version, string(content))
}

func report(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	action string,
	details map[string]any,
) error {
	return audit.Write(ctx, tx, audit.Record{
		Workspace: workspace, Action: action, Kind: "import_profile", Resource: id, Details: details,
	})
}

func (catalogue *Catalogue) UpdateImportProfile(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.ImportProfilePath,
) {
	ctx := r.Context()

	var body generated.ImportProfileUpdate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var updated generated.ImportProfile

	err := database.Transact(ctx, catalogue.pool, func(tx pgx.Tx) (err error) {
		updated, err = catalogue.update(ctx, tx, workspace, id, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, updated)
}

// hold locks a profile for a change. The lock waits for transactions that retain it.
func hold(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID) (source, int, error) {
	const statement = `
		SELECT name, endpoint, region, bucket, prefix, path_style, version FROM import_profiles
		WHERE workspace_id = $1 AND id = $2 FOR UPDATE`

	var held source
	var version int

	err := tx.QueryRow(ctx, statement, workspace, id).
		Scan(&held.name, &held.endpoint, &held.region, &held.bucket, &held.prefix, &held.path, &version)

	if errors.Is(err, pgx.ErrNoRows) {
		return held, 0, fault.Missing("import profile")
	}

	if err != nil {
		return held, 0, fmt.Errorf("lock import profile: %w", err)
	}

	return held, version, nil
}

func (catalogue *Catalogue) update(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	body generated.ImportProfileUpdate,
) (generated.ImportProfile, error) {
	const rename = `
		UPDATE import_profiles SET name = $3, updated_at = now() WHERE workspace_id = $1 AND id = $2
		RETURNING ` + tenantColumns

	const replace = `
		UPDATE import_profiles SET name = $3, endpoint = $4, region = $5, bucket = $6, prefix = $7, path_style = $8,
			version = $9, ciphertext = $10, nonce = $11, wrapped_key = $12, key_nonce = $13, key_id = $14,
			tested_at = NULL, passed = NULL, updated_at = now()
		WHERE workspace_id = $1 AND id = $2
		RETURNING ` + tenantColumns

	var none generated.ImportProfile

	if err := identity.RequireFresh(ctx, tx); err != nil {
		return none, err
	}

	if err := manage(ctx, tx, workspace); err != nil {
		return none, err
	}

	held, version, err := hold(ctx, tx, workspace, id)

	if err != nil {
		return none, err
	}

	given, err := catalogue.normalise(source{
		name: either(body.Name, held.name), endpoint: either(body.Endpoint, held.endpoint),
		region: either(body.Region, held.region), bucket: either(body.Bucket, held.bucket),
		prefix: either(body.Prefix, held.prefix), path: either(body.PathStyle, held.path),
	})

	if err != nil {
		return none, err
	}

	renamed := held

	renamed.name = given.name

	// The credentials were given for one place. Without this rule, a new address would receive requests signed with them.
	moved := given != renamed
	replaced := moved || body.AccessKeyID != nil || body.SecretAccessKey != nil

	var keys importKeys

	if replaced {
		if keys, err = accept(body.AccessKeyID, body.SecretAccessKey); err != nil {
			return none, err
		}
	}

	details := given.outline()

	details["credentialsChanged"], details["previous"] = replaced, held.outline()

	change := access.Change{
		Workspace: workspace, Action: "import_profile.updated", Resource: id, Places: []access.Place{{}},
		Content: details,
	}

	if err := catalogue.gate.AdmitChange(ctx, tx, change); err != nil {
		return none, err
	}

	var updated generated.ImportProfile

	if replaced {
		sealed, err := catalogue.seal(ctx, tx, workspace, id, version+1, keys)

		if err != nil {
			return none, err
		}

		updated, err = fetch(
			ctx, tx, replace, workspace, id, given.name, given.endpoint, given.region, given.bucket, given.prefix,
			given.path, version+1, sealed.Ciphertext, sealed.Nonce, sealed.Wrapped, sealed.Binding, sealed.KeyID,
		)

		if err != nil {
			return none, err
		}
	} else if updated, err = fetch(ctx, tx, rename, workspace, id, given.name); err != nil {
		return none, err
	}

	if moved {
		if err := forget(ctx, tx, workspace, id); err != nil {
			return none, err
		}
	}

	return updated, report(ctx, tx, workspace, id, "import_profile.updated", details)
}

// forget removes what imports learned about the objects at a location that the profile no longer names.
func forget(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID) error {
	const statement = "DELETE FROM asset_origins WHERE workspace_id = $1 AND profile = $2"

	if _, err := tx.Exec(ctx, statement, workspace, refer(id)); err != nil {
		return fmt.Errorf("remove origins of import profile: %w", err)
	}

	return nil
}

func (catalogue *Catalogue) DeleteImportProfile(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.ImportProfilePath,
) {
	ctx := r.Context()

	err := database.Transact(ctx, catalogue.pool, func(tx pgx.Tx) error {
		return catalogue.remove(ctx, tx, workspace, id)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

func (catalogue *Catalogue) remove(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID) error {
	const count = `
		SELECT (SELECT count(*) FROM asset_imports
				WHERE workspace_id = $1 AND profile = $2 AND finished_at IS NULL),
			(SELECT count(*) FROM backups WHERE workspace_id = $1 AND archive_profile = $2 AND owner = 'external')`

	const erase = "DELETE FROM import_profiles WHERE workspace_id = $1 AND id = $2"

	if err := identity.RequireFresh(ctx, tx); err != nil {
		return err
	}

	if err := manage(ctx, tx, workspace); err != nil {
		return err
	}

	held, _, err := hold(ctx, tx, workspace, id)

	if err != nil {
		return err
	}

	var imports, backups int

	if err := tx.QueryRow(ctx, count, workspace, refer(id)).Scan(&imports, &backups); err != nil {
		return fmt.Errorf("count uses of import profile: %w", err)
	}

	if imports > 0 || backups > 0 {
		return fault.Conflict(
			"import_profile_in_use", "Unfinished imports or external backups still need this import profile.",
		).Detailed(map[string]any{"imports": imports, "backups": backups})
	}

	change := access.Change{
		Workspace: workspace, Action: "import_profile.deleted", Resource: id, Places: []access.Place{{}},
		Content: held.outline(),
	}

	if err := catalogue.gate.AdmitChange(ctx, tx, change); err != nil {
		return err
	}

	if err := forget(ctx, tx, workspace, id); err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, erase, workspace, id); err != nil {
		return fmt.Errorf("delete import profile: %w", err)
	}

	return report(ctx, tx, workspace, id, "import_profile.deleted", held.outline())
}

func (catalogue *Catalogue) TestImportProfile(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.ImportProfilePath,
) {
	// A change in the meantime has cleared the result, and this test says nothing about the new settings.
	const statement = `
		UPDATE import_profiles SET tested_at = now(), passed = $4
		WHERE workspace_id = $1 AND id = $2 AND version = $3`

	ctx := r.Context()

	if err := manage(ctx, catalogue.pool, workspace); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	found, err := catalogue.open(ctx, workspace, id)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(trialLimit))

	limited, cancel := context.WithTimeout(ctx, probeLimit)

	defer cancel()

	result := found.store.Sample(limited)
	passed := result.Passed()

	err = database.Transact(ctx, catalogue.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, statement, workspace, id, found.version, passed); err != nil {
			return fmt.Errorf("record import profile test: %w", err)
		}

		return report(ctx, tx, workspace, id, "import_profile.tested", map[string]any{
			"passed": passed, "codes": codes(result.Steps),
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.ImportProfileTest{
		Passed: passed, Steps: presentSteps(result.Steps),
	})
}

// codes returns why steps failed.
func codes(steps []asset.Step) []string {
	found := []string{}

	for _, step := range steps {
		if step.Code != "" && !slices.Contains(found, step.Code) {
			found = append(found, step.Code)
		}
	}

	return found
}

func value[Value any](present *Value) Value {
	var zero Value

	return either(present, zero)
}

func either[Value any](present *Value, fallback Value) Value {
	if present == nil {
		return fallback
	}

	return *present
}
