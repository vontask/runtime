// Package audit records who attempted what and how it ended. Records are append-only.
package audit

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/events"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// Outcome is how an action ended.
type Outcome = generated.AuditOutcome

const (
	Succeeded = generated.AuditOutcomeSucceeded
	Failed    = generated.AuditOutcomeFailed
	Denied    = generated.AuditOutcomeDenied
)

// Record describes one action. Details must never contain a secret value, a credential, or error text from an
// application or provider.
type Record struct {
	// Workspace is zero only for installation-level actions, which no workspace can read.
	Workspace uuid.UUID

	// Action is the resource kind and a past-tense verb, such as grant.created.
	Action string

	Kind string

	Resource uuid.UUID

	// Scope is the workspace root when zero. It decides who may read the record.
	Scope uuid.UUID

	Environment *uuid.UUID

	Details map[string]any

	// Outcome is Succeeded when empty.
	Outcome Outcome

	// Code is the stable error code of an action that did not succeed.
	Code string

	// Reporter is the agent that found a change. Attach access.Unknown as the principal of such a change.
	Reporter uuid.UUID

	Revision int64

	Release uuid.UUID

	Operation uuid.UUID

	// Policies is a list describing the policy versions that decided the action. It must encode as a JSON array.
	Policies any

	// Source is the network address of a caller who proved no identity.
	Source string
}

// Write stores the record for the current principal and publishes an event whose type is the action. Return its error
// from the transaction that makes the change: a change that cannot be recorded must not happen.
func Write(ctx context.Context, tx pgx.Tx, record Record) error {
	_, err := write(ctx, tx, record)

	return err
}

func write(ctx context.Context, tx pgx.Tx, record Record) (uuid.UUID, error) {
	id, err := insert(ctx, tx, record)

	if err != nil {
		return uuid.Nil, fault.Unavailable(
			"audit_unavailable", "Nothing was changed because the audit log could not record it. Try again.", err,
		)
	}

	if record.Workspace == uuid.Nil {
		return id, nil
	}

	return id, events.Append(ctx, tx, events.Event{
		Workspace:   record.Workspace,
		Type:        record.Action,
		Resource:    record.Resource,
		Scope:       record.Scope,
		Environment: record.Environment,
	})
}

// insert adds the owner of a token that the principal leaves out, because background work knows only whose name it uses.
func insert(ctx context.Context, tx pgx.Tx, record Record) (uuid.UUID, error) {
	const statement = `
		INSERT INTO audits (id, workspace_id, actor_kind, actor_id, actor_name, owner_id, owner_name, reporter_id,
			action, outcome, code, resource_kind, resource_id, scope_id, lineage, environment_id, revision, release_id,
			operation_id, policies, request_id, details)
		SELECT $1::uuid, $2::uuid, $3::text, $4::uuid, $5::text, coalesce($6::uuid, sponsor.id),
			CASE WHEN $6::uuid IS NULL THEN sponsor.name ELSE $7::text END, $8::uuid,
			$9::text, $10::text, $11::text, $12::text, $13::uuid, place.id, place.lineage, $15::uuid, $16::bigint,
			$17::uuid, $18::uuid, $19::jsonb, $20::text, $21::jsonb
		FROM (VALUES (1)) AS single
		LEFT JOIN (
			SELECT s.id, s.lineage FROM workspaces w JOIN scopes s ON s.workspace_id = w.id
			WHERE w.id = $2 AND s.id = coalesce($14::uuid, w.root_scope_id)
		) AS place ON true
		LEFT JOIN (
			SELECT u.id, u.name FROM tokens t JOIN users u ON u.id = t.owner_id WHERE $3 = 'token' AND t.id = $4
		) AS sponsor ON true`

	id, err := uuid.NewV7()

	if err != nil {
		return uuid.Nil, fmt.Errorf("create audit ID: %w", err)
	}

	if record.Outcome == "" {
		record.Outcome = Succeeded
	}

	if record.Policies == nil {
		record.Policies = []any{}
	}

	principal := access.Current(ctx)

	details, err := describe(ctx, tx, record, principal)

	if err != nil {
		return uuid.Nil, err
	}

	_, err = tx.Exec(
		ctx,
		statement,
		id,
		optional(record.Workspace),
		principal.Kind,
		principal.Identifier(),
		principal.Name,
		optional(principal.Owner),
		optional(principal.OwnerName),
		optional(record.Reporter),
		record.Action,
		record.Outcome,
		optional(record.Code),
		record.Kind,
		optional(record.Resource),
		optional(record.Scope),
		record.Environment,
		optional(record.Revision),
		optional(record.Release),
		optional(record.Operation),
		record.Policies,
		optional(httpapi.Correlation(ctx)),
		details,
	)

	if err != nil {
		return uuid.Nil, fmt.Errorf("write audit record: %w", err)
	}

	return id, nil
}

func describe(ctx context.Context, tx pgx.Tx, record Record, principal access.Principal) (map[string]any, error) {
	details := map[string]any{}

	for name, value := range record.Details {
		details[name] = value
	}

	if record.Source != "" {
		details["address"] = record.Source
	}

	if principal.Kind != access.KindPlugin {
		return details, nil
	}

	activation := principal.Activation

	if activation == uuid.Nil {
		activation = principal.ID
	}

	details["activationId"] = activation
	details["packageId"] = principal.Name

	version := principal.Version

	if version == "" {
		const read = `
			SELECT v.version FROM extension_activations a
			JOIN extension_package_versions v ON v.id = a.version_id
			WHERE a.id = $1`

		err := tx.QueryRow(ctx, read, activation).Scan(&version)

		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("read activation version: %w", err)
		}
	}

	if version != "" {
		details["version"] = version
	}

	if principal.Caller != nil {
		details["callerKind"] = principal.Caller.Kind
		details["callerName"] = principal.Caller.Name
	}

	return details, nil
}

func optional[Value comparable](value Value) *Value {
	var zero Value

	if value == zero {
		return nil
	}

	return &value
}
