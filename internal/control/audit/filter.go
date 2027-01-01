package audit

import (
	"context"
	"fmt"
	"regexp"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// actionName is the form of every action.
var actionName = regexp.MustCompile(`^[a-z_]+\.[a-z_]+$`)

// matching narrows records a, joined to their current scope s, to the filter in parameters 2 to 11 and 14 to 20.
// Parameter 1 is the chain.
const matching = `
	($2::uuid IS NULL OR a.actor_id = $2 OR a.owner_id = $2)
	AND ($3::text IS NULL OR a.actor_kind = $3)
	AND ($4::uuid IS NULL OR a.resource_id = $4)
	AND ($5::text IS NULL OR a.action = $5)
	AND ($6::text IS NULL OR a.outcome = $6)
	AND ($7::uuid IS NULL OR $7 = ANY (coalesce(s.lineage, a.lineage)))
	AND ($8::uuid IS NULL OR a.environment_id = $8 OR (a.resource_kind = 'environment' AND a.resource_id = $8))
	AND ($9::text IS NULL OR a.request_id = $9)
	AND ($10::timestamptz IS NULL OR a.at >= $10)
	AND ($11::timestamptz IS NULL OR a.at < $11)` + concerning

const (
	// permitted keeps the records that the principal in parameter 12 may read through the authority in parameter 13. The
	// current lineage follows a scope that has moved. The recorded one serves a scope that no longer exists.
	permitted = `
		AND EXISTS (
			SELECT 1 FROM grants g
			WHERE g.workspace_id = $1 AND g.subject_id = $12 AND g.authority && $13
				AND g.scope_id = ANY (coalesce(s.lineage, a.lineage))
				AND (g.environment_id IS NULL OR g.environment_id = a.environment_id)
		)`

	// unrestricted is for callers already known to be allowed every record of the chain.
	unrestricted = " AND $12::uuid IS NOT NULL AND $13::text[] IS NOT NULL"
)

// filter selects records. Every field is optional.
type filter struct {
	principal *uuid.UUID

	kind *generated.ActorKind

	resource *uuid.UUID

	action *string

	outcome *Outcome

	scope *uuid.UUID

	environment *uuid.UUID

	request *string

	from *time.Time

	to *time.Time

	group *uuid.UUID

	instance *uuid.UUID

	// reach is what the group covers. Call resolve to read it.
	reach *reach
}

// accessPermitted returns the read authority condition for the principal, including plugin approvals.
func accessPermitted(ctx context.Context) string {
	principal := access.Current(ctx)

	if principal.Kind != access.KindPlugin {
		return permitted
	}

	if principal.Caller != nil && principal.Caller.Kind == access.KindPlugin {
		return " AND FALSE"
	}

	activation := principal.Activation

	if activation == uuid.Nil {
		activation = principal.ID
	}

	approval := fmt.Sprintf(` AND EXISTS (
		SELECT 1 FROM extension_activations plugin_activation
		JOIN extension_approvals plugin_approval
			ON plugin_approval.workspace_id = plugin_activation.workspace_id
			AND plugin_approval.activation_id = plugin_activation.id
		WHERE plugin_activation.id = '%s'::uuid
			AND plugin_activation.workspace_id = $1
			AND plugin_activation.state IN ('active', 'update_pending')
			AND plugin_approval.kind = 'permission' AND plugin_approval.state = 'approved'
			AND plugin_approval.value = ANY ($13::text[])
			AND plugin_approval.value NOT IN ('viewer', 'developer', 'operator', 'admin', 'auditor')
			AND plugin_activation.scope_id = ANY (coalesce(s.lineage, a.lineage))
			AND ($12::uuid IS NULL OR true))`, activation)

	if principal.Caller == nil {
		return approval
	}

	return permitted + approval
}

// arguments returns parameters 1 to 20 of a statement made from the clauses above.
func (filter filter) arguments(ctx context.Context, chain uuid.UUID) []any {
	arguments := append([]any{
		chain, filter.principal, filter.kind, filter.resource, filter.action, filter.outcome, filter.scope,
		filter.environment, filter.request, filter.from, filter.to, access.Subject(ctx),
		access.Allowed(ctx, access.AuditRead),
	}, filter.reach.arguments()...)

	return append(arguments, filter.instance)
}

// describe names what was selected. Free text that has the form of no real value is not repeated, because it may be a
// secret pasted by mistake.
func (filter filter) describe() map[string]any {
	const unrecognised = "unrecognised"

	described := map[string]any{}

	insertID(described, "principalId", filter.principal)
	insertID(described, "resourceId", filter.resource)
	insertID(described, "scopeId", filter.scope)
	insertID(described, "environmentId", filter.environment)
	insertID(described, "groupId", filter.group)
	insertID(described, "instanceId", filter.instance)

	if filter.kind != nil {
		described["actorKind"] = *filter.kind
	}

	if filter.outcome != nil {
		described["outcome"] = *filter.outcome
	}

	if filter.action != nil {
		described["action"] = unrecognised

		if actionName.MatchString(*filter.action) {
			described["action"] = *filter.action
		}
	}

	if filter.request != nil {
		described["requestId"] = unrecognised

		if id, err := uuid.Parse(*filter.request); err == nil {
			described["requestId"] = id
		}
	}

	if filter.from != nil {
		described["from"] = filter.from.UTC()
	}

	if filter.to != nil {
		described["to"] = filter.to.UTC()
	}

	return described
}
