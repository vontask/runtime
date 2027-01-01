package configuration

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// record is one version of an entry, either published or drafted.
type record struct {
	// entry is nil for a drafted key that has never been published or is currently deleted.
	entry *uuid.UUID

	// change is set only for a draft's version.
	change *uuid.UUID

	scope uuid.UUID

	environment *uuid.UUID

	kind generated.EntryKind

	path string

	mandatory bool

	include []uuid.UUID

	exclude []uuid.UUID

	deleted bool

	// revision is nil for a draft's version.
	revision *int64

	digest *string

	size *int64

	executable bool

	template bool

	patch []byte

	literal *string

	secret *uuid.UUID

	label *string

	// latest is the secret's newest version, and version the one the entry pins, if any.
	latest *int

	version *int

	// stage is the staged value that publishing the change turns into the secret's next version.
	stage *uuid.UUID

	// draft lets a change use a secret that so far exists only for its draft.
	draft uuid.UUID

	workload []byte

	asset assetRecord

	updated *time.Time

	// conversion is set for a draft's intention to convert a variable. It names what the variable becomes.
	conversion *generated.ConversionTarget

	// disclosed is the value that a conversion to plaintext would expose. It is only read to check and to publish the
	// conversion, and must never be stored in a draft or returned.
	disclosed *string

	// allowed names the places in the content that may hold what looks like a credential.
	allowed []string

	// report is what examining the content found. It is only set while a change is written.
	report *generated.CredentialReport
}

// assetRecord is the asset version that an entry pins. Every field is nil for other kinds.
type assetRecord struct {
	id *uuid.UUID

	version *int

	name *string

	digest *string

	size *int64

	verification *string

	examination *string
}

const (
	payloadColumns = `x.digest, b.size, x.executable, x.template, x.patch, x.literal, x.secret_id,
		CASE WHEN n.latest_version > 0 THEN n.name END,
		n.latest_version, x.secret_version, x.workload, x.asset_id, x.asset_version, a.name, av.digest, av.size,
		av.verification, av.examination, x.allowed`

	payloadSources = `
		LEFT JOIN blobs b ON b.workspace_id = x.workspace_id AND b.digest = x.digest
		LEFT JOIN secrets n ON n.workspace_id = x.workspace_id AND n.id = x.secret_id
		LEFT JOIN assets a ON a.workspace_id = x.workspace_id AND a.id = x.asset_id
		LEFT JOIN asset_versions av ON av.asset_id = x.asset_id AND av.version = x.asset_version`

	entryColumns = `e.id, NULL::uuid, e.scope_id, e.environment_id, x.kind, e.path, x.mandatory, x.include, x.exclude,
		x.deleted, x.revision, ` + payloadColumns + `, NULL::timestamptz,
		NULL::text`

	changeColumns = `current.id, x.id, x.scope_id, x.environment_id, x.kind, x.path, x.mandatory, x.include, x.exclude,
		x.deleted, NULL::bigint, ` + payloadColumns + `, x.updated_at, x.conversion`

	// changeSources finds the published entry that shares the change's key, unless its latest version is a deletion.
	changeSources = ` draft_changes x ` + payloadSources + `
		LEFT JOIN LATERAL (
			SELECT e.id FROM entries e JOIN entry_versions live ON live.entry_id = e.id AND live.revision = e.revision
			WHERE e.scope_id = x.scope_id AND e.environment_id IS NOT DISTINCT FROM x.environment_id
				AND e.family = x.family AND e.path = x.path AND NOT live.deleted
		) current ON true`
)

// entrySources joins each entry, e, to the version in effect at the revision held by a parameter, x.
func entrySources(position int) string {
	return ` entries e
		JOIN LATERAL (
			SELECT * FROM entry_versions v WHERE v.entry_id = e.id AND v.revision <= $` + strconv.Itoa(position) + `
			ORDER BY v.revision DESC LIMIT 1
		) x ON true` + payloadSources
}

// readableEntry returns a condition that keeps an entry version, x of e, when the caller may read its scope or when it
// applies to an application and environment the caller may read. An overridden entry still applies. Parameters are the
// caller's ID and their roles, starting at first. A plugin also needs its approved permission at that application.
func readableEntry(ctx context.Context, first int) string {
	subject := "$" + strconv.Itoa(first)
	roles := "$" + strconv.Itoa(first+1)
	scopeClause := access.ScopedClause(ctx, "e.scope_id", "e.environment_id", first)

	grant := `EXISTS (
		SELECT 1 FROM grants g
		JOIN scopes a ON a.workspace_id = g.workspace_id AND a.lineage @> ARRAY[g.scope_id, e.scope_id]
		WHERE g.workspace_id = e.workspace_id AND g.subject_id = ` + subject + ` AND g.authority && ` + roles + `::text[]
			AND (g.environment_id IS NULL OR e.environment_id IS NULL OR g.environment_id = e.environment_id)
			AND a.kind = 'application' AND (cardinality(x.include) = 0 OR x.include && a.lineage)
			AND NOT x.exclude && a.lineage)`

	principal := access.Current(ctx)

	if principal.Kind != access.KindPlugin {
		return `(` + scopeClause + ` OR ` + grant + `)`
	}

	approval := access.PluginClause(ctx, "a.id", "e.environment_id", first)

	if principal.Caller == nil {
		return `(` + scopeClause + ` OR EXISTS (
			SELECT 1 FROM scopes a
			WHERE a.workspace_id = e.workspace_id
				AND a.kind = 'application' AND (cardinality(x.include) = 0 OR x.include && a.lineage)
				AND NOT x.exclude && a.lineage
				AND ` + approval + `))`
	}

	granted := `EXISTS (
		SELECT 1 FROM grants g
		JOIN scopes a ON a.workspace_id = g.workspace_id AND a.lineage @> ARRAY[g.scope_id, e.scope_id]
		WHERE g.workspace_id = e.workspace_id AND g.subject_id = ` + subject + ` AND g.authority && ` + roles + `::text[]
			AND (g.environment_id IS NULL OR e.environment_id IS NULL OR g.environment_id = e.environment_id)
			AND a.kind = 'application' AND (cardinality(x.include) = 0 OR x.include && a.lineage)
			AND NOT x.exclude && a.lineage
			AND ` + approval + `)`

	return `(` + scopeClause + ` OR ` + granted + `)`
}

func scanRecord(row pgx.CollectableRow) (record, error) {
	var found record

	err := row.Scan(
		&found.entry,
		&found.change,
		&found.scope,
		&found.environment,
		&found.kind,
		&found.path,
		&found.mandatory,
		&found.include,
		&found.exclude,
		&found.deleted,
		&found.revision,
		&found.digest,
		&found.size,
		&found.executable,
		&found.template,
		&found.patch,
		&found.literal,
		&found.secret,
		&found.label,
		&found.latest,
		&found.version,
		&found.workload,
		&found.asset.id,
		&found.asset.version,
		&found.asset.name,
		&found.asset.digest,
		&found.asset.size,
		&found.asset.verification,
		&found.asset.examination,
		&found.allowed,
		&found.updated,
		&found.conversion,
	)

	return found, err
}

func (record record) fileContent() *generated.FileContent {
	if record.digest == nil || record.size == nil {
		return nil
	}

	return &generated.FileContent{
		Digest:     *record.digest,
		Size:       *record.size,
		Executable: record.executable,
		Template:   record.template,
	}
}

func (record record) assetReference() *generated.AssetReference {
	asset := record.asset

	if asset.id == nil {
		return nil
	}

	reference := &generated.AssetReference{
		ID:         *asset.id,
		Version:    asset.version,
		Executable: &record.executable,
		Name:       asset.name,
		Digest:     asset.digest,
		Size:       asset.size,
	}

	if asset.verification != nil {
		reference.Verification = new(generated.AssetVerification(*asset.verification))
	}

	if asset.examination != nil {
		reference.Examination = new(generated.AssetExamination(*asset.examination))
	}

	return reference
}

func (record record) variableSource() *generated.VariableSource {
	if record.secret != nil {
		reference := generated.SecretReference{ID: *record.secret, Name: record.label, Version: record.version}

		return &generated.VariableSource{Secret: &reference}
	}

	if record.literal != nil {
		return &generated.VariableSource{Literal: record.literal}
	}

	return nil
}

// marksTemplate returns the flag of a patch. That of a file is part of its content.
func (record record) marksTemplate() *bool {
	if record.kind != generated.EntryKindPatch || !record.template {
		return nil
	}

	return &record.template
}

func (record record) publicEntry() generated.Entry {
	return generated.Entry{
		ID:            *record.entry,
		ScopeID:       record.scope,
		EnvironmentID: record.environment,
		Kind:          record.kind,
		Path:          record.path,
		Mandatory:     record.mandatory,
		Include:       record.include,
		Exclude:       record.exclude,
		Deleted:       record.deleted,
		Revision:      *record.revision,
		File:          record.fileContent(),
		Patch:         optionalDocument(record.patch),
		Template:      record.marksTemplate(),
		Variable:      record.variableSource(),
		Workload:      optionalDocument(record.workload),
		Asset:         record.assetReference(),
	}
}

func (record record) publicChange() generated.Change {
	return generated.Change{
		ID:            *record.change,
		EntryID:       record.entry,
		ScopeID:       record.scope,
		EnvironmentID: record.environment,
		Kind:          record.kind,
		Path:          record.path,
		Mandatory:     record.mandatory,
		Include:       record.include,
		Exclude:       record.exclude,
		Delete:        record.deleted,
		File:          record.fileContent(),
		Patch:         optionalDocument(record.patch),
		Template:      record.marksTemplate(),
		Variable:      record.variableSource(),
		Workload:      optionalDocument(record.workload),
		Asset:         record.assetReference(),
		Conversion:    record.conversion,
		Credentials:   record.report,
		UpdatedAt:     *record.updated,
	}
}

// patchTemplate is set only for a patch whose values refer to variables. Other kinds say it elsewhere or not at all.
func optionalDocument(content []byte) *json.RawMessage {
	if content == nil {
		return nil
	}

	document := json.RawMessage(content)

	return &document
}
