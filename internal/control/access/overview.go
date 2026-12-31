package access

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/database"
)

// Inquiry asks who can reach which instances and scopes. Name a subject to go from a person or token to targets, and a
// target to go to people. Every filter that is present must match.
type Inquiry struct {
	Workspace uuid.UUID

	Subject *uuid.UUID

	Instance *uuid.UUID

	// Group covers everything that a group contains, at any depth.
	Group *uuid.UUID

	// Scope limits findings to this scope and everything beneath it.
	Scope *uuid.UUID

	// Environment limits findings to access that applies in it.
	Environment *uuid.UUID

	// Role limits findings to those with a reason of this role, custom role name, or custom role ID.
	Role string

	// Permission limits findings to those whose effective permissions include it.
	Permission Permission

	// Origin limits findings to direct or mapped grants.
	Origin string

	// Reader limits findings to targets where this subject holds access.manage or the auditor role.
	// A nil Reader places no limit.
	Reader *uuid.UUID

	// After continues behind the last finding of the previous page.
	After *Pair

	Limit int
}

// Pair is a person or token and an instance that at least one grant connects.
type Pair struct {
	Subject uuid.UUID

	Instance uuid.UUID
}

// ScopePair is a person or token and a scope that at least one grant reaches.
type ScopePair struct {
	Subject uuid.UUID

	Scope uuid.UUID
}

// Finding explains the access of one subject to one instance.
type Finding struct {
	Pair

	// Permissions are those that Held returns for this instance. The list is empty when every grant waits or has no
	// effect on an instance.
	Permissions []Permission

	Reasons []Reason
}

// ScopeFinding explains the access of one subject to one scope.
type ScopeFinding struct {
	ScopePair

	Permissions []Permission

	Reasons []Reason
}

// Reason is a grant that reaches the instance or scope.
type Reason struct {
	Grant uuid.UUID

	Role string

	RoleID *uuid.UUID

	// Permissions are what the grant contributes, or would after its approval.
	Permissions []Permission

	// State is approved, waiting, or rejected. Only an approved grant has an effect.
	State string

	// Home is true when the instance lives beneath Scope and so receives the whole role.
	Home bool

	// Scope and Environment are the target of an ordinary grant, and Instance that of a grant on one instance.
	Scope *uuid.UUID

	Environment *uuid.UUID

	Instance *uuid.UUID

	// Included is how a grant on a scope treats members that live elsewhere.
	Included *string

	// Mapping is the group mapping that made the grant.
	Mapping *uuid.UUID
}

// Explain returns one page of findings, ordered by subject and instance, with a single query. It reads the same
// grants as Held. It checks no permission of the caller, who must be allowed to see whatever the inquiry can return.
func Explain(ctx context.Context, source database.Source, inquiry Inquiry) ([]Finding, error) {
	const statement = `
		WITH RECURSIVE below (id) AS (
			SELECT id FROM scopes WHERE workspace_id = $1 AND id = $4
			UNION SELECT e.child_id FROM below b JOIN group_edges e ON e.parent_id = b.id
		), page AS (
			SELECT DISTINCT h.subject_id, h.instance_id
			FROM instance_authority h JOIN instances i ON i.id = h.instance_id AND i.removed_at IS NULL
			JOIN scopes a ON a.id = i.application_id
			WHERE h.workspace_id = $1 AND ($2::uuid IS NULL OR h.subject_id = $2)
				AND ($3::uuid IS NULL OR h.instance_id = $3)
				AND ($4::uuid IS NULL OR h.instance_id IN (
					SELECT m.instance_id FROM below b JOIN group_matches m ON m.group_id = b.id
				))
				AND ($8::uuid IS NULL OR $8 = ANY (a.lineage))
				AND ($9::uuid IS NULL OR i.environment_id = $9)
				AND ($5::uuid IS NULL OR (h.subject_id, h.instance_id) > ($5, $6::uuid))
				AND ($10::text IS NULL OR EXISTS (
					SELECT 1 FROM instance_authority r
					LEFT JOIN grants rg ON rg.id = r.grant_id
					LEFT JOIN instance_grants rn ON rn.id = r.grant_id
					LEFT JOIN roles rc ON rc.id = coalesce(rg.role_id, rn.role_id)
					WHERE r.workspace_id = $1 AND r.instance_id = h.instance_id AND r.subject_id = h.subject_id
						AND (coalesce(rg.role, rn.role) = $10 OR lower(rc.name) = lower($10)
							OR coalesce(rg.role_id, rn.role_id)::text = $10)
				))
				AND ($11::text IS NULL OR EXISTS (
					SELECT 1 FROM instance_authority r LEFT JOIN grants rg ON rg.id = r.grant_id
					WHERE r.workspace_id = $1 AND r.instance_id = h.instance_id AND r.subject_id = h.subject_id
						AND (($11 = 'direct' AND (rg.id IS NULL OR rg.mapping_id IS NULL))
							OR ($11 = 'mapped' AND rg.mapping_id IS NOT NULL))
				))
				AND ($12::text IS NULL OR EXISTS (
					SELECT 1 FROM instance_authority r
					WHERE r.workspace_id = $1 AND r.instance_id = h.instance_id AND r.subject_id = h.subject_id
						AND r.state = 'approved' AND r.authority && $13::text[] AND (r.direct OR $14::boolean)
				))
				AND ($15::uuid IS NULL OR EXISTS (
					SELECT 1 FROM grants held JOIN scopes covered ON covered.workspace_id = held.workspace_id
					WHERE covered.id = i.application_id AND held.scope_id = ANY (covered.lineage)
						AND held.subject_id = $15 AND (held.authority && $16::text[] OR held.role = 'auditor')
						AND (held.environment_id IS NULL OR held.environment_id = i.environment_id)
				))
			ORDER BY 1, 2 LIMIT $7
		)
		SELECT h.subject_id, h.instance_id, h.grant_id, coalesce(g.role, n.role), coalesce(g.role_id, n.role_id),
			h.authority, h.state, h.direct, g.scope_id, g.environment_id, n.instance_id, g.included, g.mapping_id
		FROM page p JOIN instance_authority h ON h.subject_id = p.subject_id AND h.instance_id = p.instance_id
		LEFT JOIN grants g ON g.id = h.grant_id
		LEFT JOIN instance_grants n ON n.id = h.grant_id
		ORDER BY 1, 2, 3`

	var subject, instance *uuid.UUID

	if inquiry.After != nil {
		subject = &inquiry.After.Subject
		instance = &inquiry.After.Instance
	}

	role, origin, permission := filterText(inquiry)

	rows, err := source.Query(
		ctx, statement, inquiry.Workspace, inquiry.Subject, inquiry.Instance, inquiry.Group, subject, instance,
		inquiry.Limit, inquiry.Scope, inquiry.Environment, role, origin, permission, permissionRoles(inquiry),
		Shared(inquiry.Permission), inquiry.Reader, readerRoles(inquiry.Reader),
	)

	if err != nil {
		return nil, fmt.Errorf("explain access: %w", err)
	}

	defer rows.Close()

	findings, err := collectFindings(rows)

	if err != nil {
		return nil, fmt.Errorf("explain access: %w", err)
	}

	return findings, nil
}

func collectFindings(rows interface {
	Next() bool
	Scan(...any) error
	Err() error
}) ([]Finding, error) {
	var findings []Finding

	for rows.Next() {
		var pair Pair
		var reason Reason
		var authority []string

		err := rows.Scan(
			&pair.Subject, &pair.Instance, &reason.Grant, &reason.Role, &reason.RoleID, &authority, &reason.State,
			&reason.Home, &reason.Scope, &reason.Environment, &reason.Instance, &reason.Included, &reason.Mapping,
		)

		if err != nil {
			return nil, err
		}

		reason.Permissions = effective(authority, reason.Home)

		if last := len(findings) - 1; last < 0 || findings[last].Pair != pair {
			findings = append(findings, Finding{Pair: pair, Permissions: []Permission{}})
		}

		finding := &findings[len(findings)-1]
		finding.Reasons = append(finding.Reasons, reason)

		if reason.State == "approved" {
			finding.Permissions = merge(finding.Permissions, reason.Permissions)
		}
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	return findings, nil
}

// ExplainScopes returns one page of scope findings, ordered by subject and scope. A scope's permissions are the whole
// roles granted on it or above it. It reads the same grants as Held and checks no permission of the caller.
func ExplainScopes(ctx context.Context, source database.Source, inquiry Inquiry) ([]ScopeFinding, error) {
	if inquiry.Instance != nil {
		return nil, nil
	}

	const statement = `
		WITH RECURSIVE below (id) AS (
			SELECT id FROM scopes WHERE workspace_id = $1 AND id = $4
			UNION SELECT e.child_id FROM below b JOIN group_edges e ON e.parent_id = b.id
		), page AS (
			SELECT DISTINCT g.subject_id, s.id AS scope_id
			FROM grants g
			JOIN scopes s ON s.workspace_id = $1 AND g.scope_id = ANY (s.lineage)
			LEFT JOIN roles c ON c.id = g.role_id
			WHERE g.workspace_id = $1
				AND ($3::uuid IS NULL) AND ($14::boolean IS NOT NULL)
				AND ($2::uuid IS NULL OR g.subject_id = $2)
				AND ($8::uuid IS NULL OR $8 = ANY (s.lineage))
				AND ($4::uuid IS NULL OR s.id IN (SELECT id FROM below))
				AND ($9::uuid IS NULL OR g.environment_id IS NULL OR g.environment_id = $9)
				AND ($5::uuid IS NULL OR (g.subject_id, s.id) > ($5, $6::uuid))
				AND ($10::text IS NULL OR g.role = $10 OR lower(c.name) = lower($10)
					OR g.role_id::text = $10)
				AND ($11::text IS NULL OR ($11 = 'direct' AND g.mapping_id IS NULL)
					OR ($11 = 'mapped' AND g.mapping_id IS NOT NULL))
				AND ($12::text IS NULL OR g.authority && $13::text[])
				AND ($15::uuid IS NULL OR EXISTS (
					SELECT 1 FROM grants held JOIN scopes covered ON covered.workspace_id = held.workspace_id
					WHERE covered.id = s.id AND held.scope_id = ANY (covered.lineage)
						AND held.subject_id = $15 AND (held.authority && $16::text[] OR held.role = 'auditor')
						AND (held.environment_id IS NULL OR g.environment_id IS NULL
							OR held.environment_id = g.environment_id)
				))
			ORDER BY 1, 2 LIMIT $7
		)
		SELECT p.subject_id, p.scope_id, g.id, g.role, g.role_id, g.authority, g.scope_id, g.environment_id,
			g.included, g.mapping_id
		FROM page p JOIN scopes target ON target.id = p.scope_id
		JOIN grants g ON g.workspace_id = $1 AND g.subject_id = p.subject_id
			AND g.scope_id = ANY (target.lineage)
			AND ($9::uuid IS NULL OR g.environment_id IS NULL OR g.environment_id = $9)
			AND ($15::uuid IS NULL OR EXISTS (
				SELECT 1 FROM grants held JOIN scopes covered ON covered.workspace_id = held.workspace_id
				WHERE covered.id = p.scope_id AND held.scope_id = ANY (covered.lineage)
					AND held.subject_id = $15 AND (held.authority && $16::text[] OR held.role = 'auditor')
					AND (held.environment_id IS NULL OR g.environment_id IS NULL
						OR held.environment_id = g.environment_id)
			))
		ORDER BY 1, 2, 3`

	var subject, scope *uuid.UUID

	if inquiry.After != nil {
		subject = &inquiry.After.Subject
		scope = &inquiry.After.Instance
	}

	role, origin, permission := filterText(inquiry)

	rows, err := source.Query(
		ctx, statement, inquiry.Workspace, inquiry.Subject, nil, inquiry.Group, subject, scope,
		inquiry.Limit, inquiry.Scope, inquiry.Environment, role, origin, permission, permissionRoles(inquiry),
		Shared(inquiry.Permission), inquiry.Reader, readerRoles(inquiry.Reader),
	)

	if err != nil {
		return nil, fmt.Errorf("explain scopes: %w", err)
	}

	defer rows.Close()

	var findings []ScopeFinding

	for rows.Next() {
		var pair ScopePair
		var reason Reason
		var authority []string

		err := rows.Scan(
			&pair.Subject, &pair.Scope, &reason.Grant, &reason.Role, &reason.RoleID, &authority, &reason.Scope,
			&reason.Environment, &reason.Included, &reason.Mapping,
		)

		if err != nil {
			return nil, fmt.Errorf("explain scopes: %w", err)
		}

		reason.State = "approved"
		reason.Permissions = Expand(authority)

		if last := len(findings) - 1; last < 0 || findings[last].ScopePair != pair {
			findings = append(findings, ScopeFinding{ScopePair: pair, Permissions: []Permission{}})
		}

		finding := &findings[len(findings)-1]
		finding.Reasons = append(finding.Reasons, reason)
		finding.Permissions = merge(finding.Permissions, reason.Permissions)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("explain scopes: %w", err)
	}

	return findings, nil
}

func filterText(inquiry Inquiry) (*string, *string, *string) {
	var role, origin, permission *string

	if inquiry.Role != "" {
		role = &inquiry.Role
	}

	if inquiry.Origin != "" {
		origin = &inquiry.Origin
	}

	if inquiry.Permission != "" {
		text := string(inquiry.Permission)
		permission = &text
	}

	return role, origin, permission
}

func permissionRoles(inquiry Inquiry) []string {
	if inquiry.Permission == "" {
		return nil
	}

	return Roles(inquiry.Permission)
}

func readerRoles(reader *uuid.UUID) []string {
	if reader == nil {
		return nil
	}

	return Roles(AccessManage)
}

// effective returns what a grant's authority allows on an instance. One that does not reach it through
// its home is limited to the permissions that concern an instance.
func effective(authority []string, direct bool) []Permission {
	if direct {
		return Expand(authority)
	}

	return Shareable(authority)
}

func merge(held []Permission, others []Permission) []Permission {
	held = append(held, others...)

	slices.Sort(held)

	return slices.Compact(held)
}
