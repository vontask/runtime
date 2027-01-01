// Package quotas limits what delegated users and tokens may create.
package quotas

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// Resource names one thing a quota limits. The unit follows from the resource.
type Resource = generated.QuotaResource

const (
	ResourceInstances    = generated.QuotaResourceInstances
	ResourceBackups      = generated.QuotaResourceBackups
	ResourceBackupBytes  = generated.QuotaResourceBackupBytes
	ResourceApplications = generated.QuotaResourceApplications
	ResourceEnvironments = generated.QuotaResourceEnvironments
	ResourceGroups       = generated.QuotaResourceGroups
	ResourceTemplates    = generated.QuotaResourceTemplates
	ResourceAssets       = generated.QuotaResourceAssets
	ResourceAssetBytes   = generated.QuotaResourceAssetBytes
	ResourceDatastores   = generated.QuotaResourceDatastores
	ResourceWorkflows    = generated.QuotaResourceWorkflows
)

// orderedResources lists every resource in a stable order for previews.
var orderedResources = []Resource{
	ResourceInstances, ResourceBackups, ResourceBackupBytes, ResourceApplications, ResourceEnvironments,
	ResourceGroups, ResourceTemplates, ResourceAssets, ResourceAssetBytes, ResourceDatastores, ResourceWorkflows,
}

// Request asks to create a resource or an amount of it at a scope.
type Request struct {
	Workspace uuid.UUID

	Resource Resource

	// Scope is the scope the resource is created in. Quotas on this scope and its ancestors apply.
	Scope uuid.UUID

	// Amount is the number of resources or bytes requested. Zero checks the current total without adding to it.
	Amount int64

	// Principal overrides the request principal, for background work that acts in an author's name.
	Principal *access.Principal
}

// Resources returns every quota resource in a stable order.
func Resources() []Resource {
	return slices.Clone(orderedResources)
}

// Unit returns the unit of a quota resource.
func Unit(resource Resource) generated.QuotaUnit {
	switch resource {
	case ResourceBackupBytes, ResourceAssetBytes:
		return generated.QuotaUnitBytes
	default:
		return generated.QuotaUnitCount
	}
}

// IsExceeded reports whether an error is a quota refusal.
func IsExceeded(err error) bool {
	var failure *fault.Error

	return errors.As(err, &failure) && failure.Code == "quota_exceeded"
}

// Check locks every applicable quota and refuses the request when any has too little room. The caller invokes it in
// the transaction that creates the resource, before its row becomes visible.
func Check(ctx context.Context, source database.Source, request Request) error {
	if request.Amount < 0 {
		return fmt.Errorf("quota request amount must not be negative")
	}

	if !request.Resource.Valid() {
		return fmt.Errorf("unknown quota resource %q", request.Resource)
	}

	principal := access.Current(ctx)
	if request.Principal != nil {
		principal = *request.Principal
	}

	if exempt(principal) {
		return nil
	}

	owner, token, err := identities(ctx, source, request.Workspace, principal)
	if err != nil {
		return err
	}

	applicable, err := lockQuotas(ctx, source, request.Workspace, request.Resource, request.Scope, owner, token)
	if err != nil {
		return err
	}

	var chosen *quotaRow
	var chosenUsed int64

	for index := range applicable {
		quota := &applicable[index]

		used, err := usage(
			ctx, source, request.Workspace, request.Resource, quota.scope, quota.principalKind, quota.principalID,
		)
		if err != nil {
			return err
		}

		if used+request.Amount <= quota.limit {
			continue
		}

		if chosen == nil || tighter(quota, used, request.Amount, chosen, chosenUsed) {
			chosen = quota
			chosenUsed = used
		}
	}

	if chosen == nil {
		return nil
	}

	return refusal(request.Resource, chosen, chosenUsed, request.Amount)
}

func exempt(principal access.Principal) bool {
	return principal.Kind != access.KindUser && principal.Kind != access.KindToken && principal.Kind != access.KindPlugin
}

// identities resolves the owner user and token ID a principal represents. A user is their own owner; a token also
// belongs to its owning user, so a user quota applies to tokens and counts what they create. A plugin counts against
// the identity of the person or token that triggered it, and has no personal identity for background work.
func identities(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	principal access.Principal,
) (*uuid.UUID, *uuid.UUID, error) {
	switch principal.Kind {
	case access.KindPlugin:
		if principal.Caller != nil {
			if principal.Caller.Kind == access.KindPlugin {
				return nil, nil, nil
			}

			return identities(ctx, source, workspace, *principal.Caller)
		}

		if principal.Owner != uuid.Nil {
			owner := principal.Owner
			return &owner, nil, nil
		}

		return nil, nil, nil
	case access.KindUser:
		owner := principal.ID
		return &owner, nil, nil
	case access.KindToken:
		token := principal.ID
		if principal.Owner != uuid.Nil {
			owner := principal.Owner
			return &owner, &token, nil
		}

		var owner uuid.UUID

		err := source.QueryRow(ctx,
			"SELECT owner_id FROM tokens WHERE workspace_id = $1 AND id = $2", workspace, principal.ID,
		).Scan(&owner)

		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &token, nil
		}

		if err != nil {
			return nil, nil, fmt.Errorf("read token owner: %w", err)
		}

		return &owner, &token, nil
	default:
		return nil, nil, nil
	}
}

type quotaRow struct {
	id uuid.UUID

	scope uuid.UUID

	principalKind *string

	principalID *uuid.UUID

	limit int64
}

func lockQuotas(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	resource Resource,
	scope uuid.UUID,
	owner *uuid.UUID,
	token *uuid.UUID,
) ([]quotaRow, error) {
	const statement = `
		SELECT q.id, q.scope_id, q.principal_kind, q.principal_id, q.limit_amount
		FROM quotas q
		JOIN scopes s ON s.workspace_id = $1 AND s.id = $3
		WHERE q.workspace_id = $1 AND q.resource = $2
			AND q.scope_id = ANY (s.lineage)
			AND (
				q.principal_kind IS NULL
				OR (q.principal_kind = 'user' AND $4::uuid IS NOT NULL AND q.principal_id = $4::uuid)
				OR (q.principal_kind = 'token' AND $5::uuid IS NOT NULL AND q.principal_id = $5::uuid)
			)
		ORDER BY q.id
		FOR UPDATE OF q`

	rows, err := source.Query(ctx, statement, workspace, resource, scope, owner, token)
	if err != nil {
		return nil, fmt.Errorf("lock quotas: %w", err)
	}

	defer rows.Close()

	var found []quotaRow

	for rows.Next() {
		var row quotaRow
		if err := rows.Scan(&row.id, &row.scope, &row.principalKind, &row.principalID, &row.limit); err != nil {
			return nil, fmt.Errorf("lock quotas: %w", err)
		}
		found = append(found, row)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("lock quotas: %w", err)
	}

	return found, nil
}

func tighter(
	candidate *quotaRow,
	candidateUsed int64,
	amount int64,
	chosen *quotaRow,
	chosenUsed int64,
) bool {
	candidateRoom := candidate.limit - candidateUsed - amount
	chosenRoom := chosen.limit - chosenUsed - amount

	if candidateRoom != chosenRoom {
		return candidateRoom < chosenRoom
	}

	if candidate.limit != chosen.limit {
		return candidate.limit < chosen.limit
	}

	return bytes.Compare(candidate.id[:], chosen.id[:]) < 0
}

func refusal(resource Resource, quota *quotaRow, used int64, amount int64) error {
	unit := Unit(resource)
	label := strings.ReplaceAll(string(resource), "_", " ")
	message := fmt.Sprintf(
		"The quota for %s is %d; %d are already in use.", label, quota.limit, used,
	)

	details := map[string]any{
		"resource": string(resource),
		"unit":     string(unit),
		"limit":    quota.limit,
		"used":     used,
		"scopeId":  quota.scope,
	}

	if amount > 0 {
		details["requested"] = amount
	}

	return fault.Conflict("quota_exceeded", message).Detailed(details)
}

// principalCondition is an SQL condition matching usage authored by the quota's principal. The quota's kind and ID
// are $3 and $4; the workspace is $1. A null kind means the quota applies to every author.
func principalCondition(kind string, id string) string {
	return `($3::text IS NULL OR (
		$3 = 'user' AND (
			(` + kind + ` = 'user' AND ` + id + ` = $4::uuid)
			OR (` + kind + ` = 'token' AND ` + id + ` IN (
				SELECT t.id FROM tokens t WHERE t.workspace_id = $1 AND t.owner_id = $4::uuid))
		)
	) OR (
		$3 = 'token' AND ` + kind + ` = 'token' AND ` + id + ` = $4::uuid
	))`
}

// usage counts the resource at a scope, optionally for the principal a quota names. Parameters are workspace $1,
// scope $2, principal kind $3, and principal ID $4.
func usage(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	resource Resource,
	scope uuid.UUID,
	principalKind *string,
	principalID *uuid.UUID,
) (int64, error) {
	statement := usageStatement(resource)

	var used int64

	if err := source.QueryRow(ctx, statement, workspace, scope, principalKind, principalID).Scan(&used); err != nil {
		return 0, fmt.Errorf("count quota usage for %s: %w", resource, err)
	}

	return used, nil
}

func usageStatement(resource Resource) string {
	switch resource {
	case ResourceInstances:
		return `
			SELECT coalesce(sum(greatest(t.replicas, coalesce(present.count, 0))), 0)
			FROM targets t
			JOIN scopes s ON s.id = t.application_id AND s.workspace_id = t.workspace_id
			LEFT JOIN LATERAL (
				SELECT count(*) AS count FROM instances i
				WHERE i.workspace_id = t.workspace_id AND i.application_id = t.application_id
					AND i.environment_id = t.environment_id AND i.removed_at IS NULL
			) present ON true
			WHERE t.workspace_id = $1 AND $2::uuid = ANY (s.lineage)
				AND ` + principalCondition("t.replicas_author_kind", "t.replicas_author_id")
	case ResourceBackups:
		return `
			SELECT count(*)
			FROM backups b
			JOIN scopes s ON s.id = b.application_id AND s.workspace_id = b.workspace_id
			WHERE b.workspace_id = $1 AND $2::uuid = ANY (s.lineage) AND b.state <> 'failed'
				AND ` + principalCondition("b.author_kind", "b.author_id")
	case ResourceBackupBytes:
		return `
			SELECT
				coalesce((
					SELECT sum(coalesce(b.archive_size, at.size, 0) + coalesce(b.manifest_size, mt.size, 0))
					FROM backups b
					JOIN scopes s ON s.id = b.application_id AND s.workspace_id = b.workspace_id
					LEFT JOIN transfers at ON at.workspace_id = b.workspace_id AND at.id = b.archive_transfer_id
					LEFT JOIN transfers mt ON mt.workspace_id = b.workspace_id AND mt.id = b.manifest_transfer_id
					WHERE b.workspace_id = $1 AND $2::uuid = ANY (s.lineage) AND b.state <> 'failed'
						AND ` + principalCondition("b.author_kind", "b.author_id") + `
				), 0)
				+ coalesce((
					SELECT sum(r.size)
					FROM backup_restores r
					JOIN scopes s ON s.id = r.application_id AND s.workspace_id = r.workspace_id
					WHERE r.workspace_id = $1 AND $2::uuid = ANY (s.lineage)
						AND (r.state IN ('staging', 'manifest', 'queued', 'restoring', 'restored', 'accepting', 'undoing')
							OR (r.state IN ('accepted', 'undone') AND r.kept))
						AND ` + principalCondition("r.author_kind", "r.author_id") + `
				), 0)`
	case ResourceApplications:
		return scopeCountStatement("application")
	case ResourceGroups:
		return scopeCountStatement("group")
	case ResourceEnvironments:
		return `
			SELECT count(*)
			FROM environments e
			JOIN scopes root ON root.workspace_id = e.workspace_id AND root.kind = 'root'
			WHERE e.workspace_id = $1 AND $2::uuid = ANY (root.lineage)
				AND ` + principalCondition("e.creator_kind", "e.creator_id")
	case ResourceTemplates:
		return `
			SELECT count(*)
			FROM templates t
			JOIN scopes s ON s.id = t.scope_id AND s.workspace_id = t.workspace_id
			WHERE t.workspace_id = $1 AND $2::uuid = ANY (s.lineage)
				AND ` + principalCondition("t.creator_kind", "t.creator_id")
	case ResourceAssets:
		return `
			SELECT
				(SELECT count(*)
				 FROM assets a
				 JOIN scopes s ON s.id = a.scope_id AND s.workspace_id = a.workspace_id
				 WHERE a.workspace_id = $1 AND $2::uuid = ANY (s.lineage)
					AND ` + principalCondition("a.creator_kind", "a.creator_id") + `)
				+ (SELECT count(DISTINCT (u.scope_id, u.name))
				   FROM transfers t
				   JOIN asset_uploads u ON u.id = t.id AND u.workspace_id = t.workspace_id
				   JOIN scopes s ON s.id = u.scope_id AND s.workspace_id = t.workspace_id
				   WHERE t.workspace_id = $1 AND t.purpose = 'asset' AND t.finished_at IS NULL
					AND $2::uuid = ANY (s.lineage)
					AND NOT EXISTS (
						SELECT 1 FROM assets a
						WHERE a.workspace_id = u.workspace_id AND a.scope_id = u.scope_id
							AND a.name = u.name AND a.archived_at IS NULL)
					AND ` + principalCondition("t.author_kind", "t.author_id") + `)`
	case ResourceAssetBytes:
		return `
			SELECT
				coalesce((
					SELECT sum(v.size)
					FROM asset_versions v
					JOIN assets a ON a.id = v.asset_id AND a.workspace_id = v.workspace_id
					JOIN scopes s ON s.id = a.scope_id AND s.workspace_id = a.workspace_id
					WHERE v.workspace_id = $1 AND v.object_id IS NOT NULL AND $2::uuid = ANY (s.lineage)
						AND ` + principalCondition("v.author_kind", "v.author_id") + `
				), 0)
				+ coalesce((
					SELECT sum(coalesce(t.size, 0))
					FROM transfers t
					JOIN transfer_ends te ON te.transfer_id = t.id AND te.side = 'target'
					JOIN scopes s ON s.id = te.scope_id AND s.workspace_id = t.workspace_id
					WHERE t.workspace_id = $1 AND t.purpose = 'asset' AND t.finished_at IS NULL
						AND $2::uuid = ANY (s.lineage)
						AND ` + principalCondition("t.author_kind", "t.author_id") + `
				), 0)`
	case ResourceDatastores:
		return `
			SELECT count(*)
			FROM datastores d
			JOIN scopes s ON s.id = d.scope_id AND s.workspace_id = d.workspace_id
			WHERE d.workspace_id = $1 AND $2::uuid = ANY (s.lineage)
				AND ` + principalCondition("d.creator_kind", "d.creator_id")
	case ResourceWorkflows:
		return `
			SELECT count(*)
			FROM workflows w
			JOIN scopes s ON s.id = w.scope_id AND s.workspace_id = w.workspace_id
			WHERE w.workspace_id = $1 AND $2::uuid = ANY (s.lineage)
				AND ` + principalCondition("w.author_kind", "w.author_id")
	default:
		return "SELECT 0::bigint WHERE false"
	}
}

func scopeCountStatement(kind string) string {
	return `
		SELECT count(*)
		FROM scopes s
		JOIN scopes parent ON parent.id = s.parent_id AND parent.workspace_id = s.workspace_id
		WHERE s.workspace_id = $1 AND s.kind = '` + kind + `' AND $2::uuid = ANY (parent.lineage)
			AND ` + principalCondition("s.creator_kind", "s.creator_id")
}
