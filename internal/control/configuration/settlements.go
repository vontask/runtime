package configuration

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/secrets"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
)

const (
	// protectionPermission is needed where a variable is held to store its value as a secret there.
	protectionPermission = access.SecretWrite

	// exposurePermission is needed where a secret is held to turn a variable that refers to it into plaintext.
	exposurePermission = access.SecretDeclassify
)

// settlement is what the publication of one conversion stores. Exactly one of literal and secret goes into the entry.
type settlement struct {
	change record

	literal *string

	secret *uuid.UUID

	details map[string]any
}

// usage is one application in which a converted variable has effect.
type usage struct {
	change uuid.UUID

	application generated.ConversionApplication
}

func (record record) protectsValue() bool {
	return record.conversion != nil && *record.conversion == generated.ConversionSecret
}

func (record record) exposesSecret() bool {
	return record.conversion != nil && *record.conversion == generated.ConversionPlaintext && record.secret != nil
}

// missesRotation reports whether the published entry now uses another version than the change would expose.
func (record record) missesRotation(published record) bool {
	exact := published.exactSecret()

	return exact == nil || exact.Version != *record.version
}

// convertEntry gives the resolver what the variable becomes. Unless a publication has read the value, a reference that
// belongs to no secret stands for the result, so it always differs from what is published.
func (record record) convertEntry(entry *resolve.Entry) {
	entry.Literal = record.disclosed
	entry.Secret = nil

	if record.disclosed == nil {
		entry.Secret = &release.Secret{ID: record.sourceID(), Version: 1}
		entry.Exposed = *record.conversion == generated.ConversionPlaintext
	}
}

// describeConversion identifies the effect of a conversion for approvals.
func (record record) describeConversion() string {
	description := "conversion\n" + string(*record.conversion)

	if exact := record.exactSecret(); exact != nil {
		description = fmt.Sprintf("%s\n%s\n%d", description, exact.ID, exact.Version)
	}

	return description
}

func (record record) secretReference() *generated.SecretReference {
	if record.secret == nil {
		return nil
	}

	return &generated.SecretReference{ID: *record.secret, Name: record.label, Version: record.version}
}

// requireConversions checks what conversions need beyond the permissions of any other change. It applies to whoever
// adds one to a draft and again to whoever publishes the draft.
func requireConversions(ctx context.Context, source database.Source, changes []record) error {
	var protected, exposed []record

	for _, change := range changes {
		if change.protectsValue() {
			protected = append(protected, change)
		}

		if change.exposesSecret() {
			exposed = append(exposed, change)
		}
	}

	if err := requirePlaces(ctx, source, protectionPermission, protected); err != nil {
		return err
	}

	return requireSecrets(ctx, source, exposurePermission, exposed)
}

// requirePlaces needs the permission at the scope and environment of every change.
func requirePlaces(
	ctx context.Context,
	source database.Source,
	permission access.Permission,
	changes []record,
) error {
	statement := `
		SELECT wanted.position FROM unnest($1::int[], $2::uuid[], $3::uuid[]) AS wanted (position, scope, environment)
		WHERE NOT ` + access.ScopedClause(ctx, "wanted.scope", "wanted.environment", 4) + ` ORDER BY 1`

	scopes, environments := make([]uuid.UUID, len(changes)), make([]*uuid.UUID, len(changes))

	for index, change := range changes {
		scopes[index] = change.scope
		environments[index] = change.environment
	}

	return refuseUnauthorised(ctx, source, permission, changes, statement, scopes, environments)
}

// requireSecrets needs the permission where the secret of every change is held, which can be above the variable.
func requireSecrets(
	ctx context.Context,
	source database.Source,
	permission access.Permission,
	changes []record,
) error {
	statement := `
		SELECT wanted.position FROM unnest($1::int[], $2::uuid[]) AS wanted (position, secret)
		JOIN secrets n ON n.id = wanted.secret
		WHERE NOT ` + access.ScopedClause(ctx, "n.scope_id", "n.environment_id", 3) + ` ORDER BY 1`

	references := make([]uuid.UUID, len(changes))

	for index, change := range changes {
		references[index] = *change.secret
	}

	return refuseUnauthorised(ctx, source, permission, changes, statement, references)
}

// refuseUnauthorised runs a statement that returns the positions of the changes for which the permission is missing.
func refuseUnauthorised(
	ctx context.Context,
	source database.Source,
	permission access.Permission,
	changes []record,
	statement string,
	places ...any,
) error {
	if len(changes) == 0 {
		return nil
	}

	positions := make([]int, len(changes))

	for index := range positions {
		positions[index] = index
	}

	arguments := append([]any{positions}, places...)
	arguments = append(arguments, access.Subject(ctx), access.Allowed(ctx, permission))

	rows, err := source.Query(ctx, statement, arguments...)

	if err != nil {
		return fmt.Errorf("authorise conversions: %w", err)
	}

	refused, err := pgx.CollectRows(rows, pgx.RowTo[int])

	if err != nil {
		return fmt.Errorf("authorise conversions: %w", err)
	}

	if len(refused) == 0 {
		return nil
	}

	failures := make([]map[string]any, len(refused))

	for index, position := range refused {
		change := changes[position]
		failures[index] = map[string]any{"entryId": change.entry, "name": change.path, "code": "forbidden"}
	}

	return fault.Forbidden(
		"You need the " + string(permission) + " permission for every variable. The details name those without it.",
	).Detailed(map[string]any{"entries": failures})
}

// revealValues reads the exact version that each conversion to plaintext would expose, to check it and to publish it.
// The caller has authorised it and must never return the values.
func (handler *Handler) revealValues(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	changes []record,
) error {
	references := []release.Secret{}

	for _, change := range changes {
		if change.exposesSecret() {
			references = append(references, *change.exactSecret())
		}
	}

	if len(references) == 0 {
		return nil
	}

	values, err := handler.vault.Open(ctx, source, workspace, references)

	if err != nil {
		return err
	}

	for index, change := range changes {
		if change.exposesSecret() {
			changes[index].disclosed = new(values[*change.exactSecret()])
		}
	}

	return nil
}

// traceConversions lists conversions that can no longer be published as they were recorded, because the secret was
// rotated or an unrelated secret took the name.
func traceConversions(
	ctx context.Context,
	source database.Source,
	snapshot *snapshot,
	changes []record,
) ([]generated.Violation, error) {
	statement := `
		SELECT wanted.change
		FROM unnest($1::uuid[], $2::uuid[], $3::uuid[], $4::text[]) AS wanted (change, scope, environment, name)
		JOIN secrets n ON n.scope_id = wanted.scope AND n.environment_id IS NOT DISTINCT FROM wanted.environment
			AND n.name = wanted.name
		WHERE NOT ` + secrets.Reusable("n")

	var identifiers, scopes []uuid.UUID
	var environments []*uuid.UUID
	var names []string

	obstacles := []generated.Violation{}
	protected := map[uuid.UUID]record{}

	report := func(change record, code string, message string) {
		obstacles = append(obstacles, generated.Violation{
			Code: code, Message: message, Path: &change.path, ChangeID: change.change,
			EnvironmentID: change.environment, Introduced: true,
		})
	}

	for _, change := range changes {
		if change.protectsValue() {
			identifiers = append(identifiers, *change.change)
			scopes = append(scopes, change.scope)
			environments = append(environments, change.environment)
			names = append(names, change.path)
			protected[*change.change] = change
		}

		if !change.exposesSecret() {
			continue
		}

		if published, ok := snapshot.findPublished(change); ok && change.missesRotation(published) {
			report(change, "conversion_stale", "The secret was rotated after this was recorded. Convert it again.")
		}
	}

	if len(identifiers) == 0 {
		return obstacles, nil
	}

	rows, err := source.Query(ctx, statement, identifiers, scopes, environments, names)

	if err != nil {
		return nil, fmt.Errorf("read secret names: %w", err)
	}

	taken, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

	if err != nil {
		return nil, fmt.Errorf("read secret names: %w", err)
	}

	for _, id := range taken {
		report(protected[id], "secret_exists", "An unrelated secret of the same application, group, or workspace and environment has this name.")
	}

	return obstacles, nil
}

// traceUses lists the conversions that define a variable of the target, with the templates that refer to it.
func (snapshot *snapshot) traceUses(target target, result resolve.Result) []usage {
	uses := []usage{}
	positions := map[string]int{}

	if target.partial {
		return uses
	}

	for name, definition := range result.Variables {
		origin := snapshot.origins[definition.Origin.EntryID]

		if origin.conversion == nil {
			continue
		}

		positions[name] = len(uses)

		uses = append(uses, usage{change: *origin.change, application: generated.ConversionApplication{
			ApplicationID:   target.scope,
			ApplicationPath: snapshot.tree.scopePath(target.scope),
			EnvironmentID:   target.environment,
			Inherited:       origin.scope != target.scope,
			Files:           []string{},
		}})
	}

	if len(uses) == 0 {
		return uses
	}

	for _, file := range result.Manifest.Files {
		if !file.Template {
			continue
		}

		for name := range scanNames(result.Content[file.Digest]) {
			if position, ok := positions[name]; ok {
				application := &uses[position].application
				application.Files = append(application.Files, file.Path)
			}
		}
	}

	// The workload holds only text, numbers, and flags, which always encode, and encoding keeps every reference.
	encoded, _ := json.Marshal(result.Manifest.Workload)

	for name := range scanNames(encoded) {
		if position, ok := positions[name]; ok {
			uses[position].application.Workload = true
		}
	}

	return uses
}

func scanNames(template []byte) map[string]bool {
	names := map[string]bool{}

	for _, reference := range resolve.Scan(template) {
		names[reference.Name] = true
	}

	return names
}

// settleConversions creates the secrets and takes the values that a locked publication needs. It returns ErrMoved when
// a secret was rotated since the draft was validated.
func (handler *Handler) settleConversions(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	validated proposal,
) ([]settlement, error) {
	settled := []settlement{}

	if err := validated.holdVersions(ctx, tx); err != nil {
		return nil, err
	}

	for _, change := range validated.changes {
		if change.exposesSecret() {
			settled = append(settled, settlement{change: change, literal: change.disclosed, details: map[string]any{
				"name":          change.path,
				"secretId":      *change.secret,
				"secretName":    *change.label,
				"secretVersion": *change.version,
			}})
		}

		if !change.protectsValue() {
			continue
		}

		published, _ := validated.impact.snapshot.findPublished(change)

		secret, err := handler.vault.Deposit(ctx, tx, workspace, generated.SecretCreate{
			ScopeID: change.scope, EnvironmentID: change.environment, Name: change.path, Value: *published.literal,
		})

		if err != nil {
			return nil, err
		}

		settled = append(settled, settlement{change: change, secret: &secret.ID, details: map[string]any{
			"name":          change.path,
			"secretId":      secret.ID,
			"secretName":    secret.Name,
			"secretVersion": secret.LatestVersion,
		}})
	}

	return settled, nil
}

// holdVersions keeps the secrets of all exposures from being rotated before the commit, and marks those that a variable
// leaves behind under its own name.
func (proposal proposal) holdVersions(ctx context.Context, tx pgx.Tx) error {
	const hold = "SELECT id, latest_version FROM secrets WHERE id = ANY ($1) ORDER BY id FOR NO KEY UPDATE"

	const mark = `
		UPDATE secrets n SET converted = true
		FROM unnest($1::uuid[], $2::uuid[], $3::uuid[], $4::text[]) AS abandoned (secret, scope, environment, name)
		WHERE n.id = abandoned.secret AND n.scope_id = abandoned.scope AND n.name = abandoned.name
			AND n.environment_id IS NOT DISTINCT FROM abandoned.environment`

	var references, scopes []uuid.UUID
	var environments []*uuid.UUID
	var names []string

	for _, change := range proposal.changes {
		if change.exposesSecret() {
			references = append(references, *change.secret)
			scopes = append(scopes, change.scope)
			environments = append(environments, change.environment)
			names = append(names, change.path)
		}
	}

	if len(references) == 0 {
		return nil
	}

	rows, err := tx.Query(ctx, hold, references)

	if err != nil {
		return fmt.Errorf("lock secrets: %w", err)
	}

	var id uuid.UUID
	var version int

	latest := map[uuid.UUID]int{}

	_, err = pgx.ForEachRow(rows, []any{&id, &version}, func() error {
		latest[id] = version

		return nil
	})

	if err != nil {
		return fmt.Errorf("lock secrets: %w", err)
	}

	for _, change := range proposal.changes {
		if !change.exposesSecret() {
			continue
		}

		published, _ := proposal.impact.snapshot.findPublished(change)

		if published.version == nil && latest[*change.secret] != *change.version {
			return ErrMoved
		}
	}

	if _, err := tx.Exec(ctx, mark, references, scopes, environments, names); err != nil {
		return fmt.Errorf("mark secrets: %w", err)
	}

	return nil
}

func recordConversions(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	settled []settlement,
	number int64,
) error {
	for _, item := range settled {
		action := "variable.protected"

		if item.literal != nil {
			action = "variable.exposed"
		}

		err := audit.Write(ctx, tx, audit.Record{
			Workspace:   workspace,
			Action:      action,
			Kind:        "variable",
			Resource:    *item.change.entry,
			Scope:       item.change.scope,
			Environment: item.change.environment,
			Revision:    number,
			Details:     item.details,
		})

		if err != nil {
			return err
		}
	}

	return nil
}
