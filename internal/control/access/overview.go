package access

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/database"
)

// Inquiry asks who can reach which instances. Name a subject to go from a person or token to instances, and an
// instance or group to go to people. Every filter that is present must match.
type Inquiry struct {
	Workspace uuid.UUID

	Subject *uuid.UUID

	Instance *uuid.UUID

	// Group covers everything that a group contains, at any depth.
	Group *uuid.UUID

	// After continues behind the last finding of the previous page.
	After *Pair

	Limit int
}

// Pair is a person or token and an instance that at least one grant connects.
type Pair struct {
	Subject uuid.UUID

	Instance uuid.UUID
}

// Finding explains the access of one subject to one instance.
type Finding struct {
	Pair

	// Permissions are those that Held returns for this instance. The list is empty when every grant waits or has no
	// effect on an instance.
	Permissions []Permission

	Reasons []Reason
}

// Reason is a grant that reaches the instance.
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
			WHERE h.workspace_id = $1 AND ($2::uuid IS NULL OR h.subject_id = $2)
				AND ($3::uuid IS NULL OR h.instance_id = $3)
				AND ($4::uuid IS NULL OR h.instance_id IN (
					SELECT m.instance_id FROM below b JOIN group_matches m ON m.group_id = b.id
				))
				AND ($5::uuid IS NULL OR (h.subject_id, h.instance_id) > ($5, $6::uuid))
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

	rows, err := source.Query(
		ctx, statement, inquiry.Workspace, inquiry.Subject, inquiry.Instance, inquiry.Group, subject, instance,
		inquiry.Limit,
	)

	if err != nil {
		return nil, fmt.Errorf("explain access: %w", err)
	}

	defer rows.Close()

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
			return nil, fmt.Errorf("explain access: %w", err)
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
		return nil, fmt.Errorf("explain access: %w", err)
	}

	return findings, nil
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
