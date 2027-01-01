package access

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
)

// pluginBlocked lists permissions that a plugin can never exercise, even when an approval row exists. They disclose
// secret values or control installation administration, access, tokens or governance.
var pluginBlocked = []Permission{
	SecretReveal, SecretDeclassify, DatastoreReveal, AccessManage, TokenManage, ProposalReview, GovernanceOverride,
}

func pluginBlockedText() string {
	values := make([]string, len(pluginBlocked))

	for index, permission := range pluginBlocked {
		values[index] = quote(string(permission))
	}

	return strings.Join(values, ", ")
}

// NewPluginPrincipal returns the principal of an activation. Name is the package ID, version is the running package
// version, and caller is the exact principal that triggered the call, or the zero Principal for background work.
func NewPluginPrincipal(
	activation uuid.UUID,
	packageID string,
	version string,
	workspace uuid.UUID,
	caller Principal,
) Principal {
	principal := Principal{
		Kind: KindPlugin, ID: activation, Activation: activation, Name: packageID, Version: version, Workspace: workspace,
	}

	if caller != (Principal{}) {
		trigger := caller
		principal.Caller = &trigger

		if person := caller.Person(); person != uuid.Nil {
			principal.Owner = person

			if caller.Kind == KindUser {
				principal.OwnerName = caller.Name
			} else {
				principal.OwnerName = caller.OwnerName
			}
		}
	}

	return principal
}

// Author returns the principal credited with resources and decisions: the caller behind a triggered plugin, or the
// current principal for background work and every other principal. Audit records still name the plugin actor.
func Author(ctx context.Context) Principal {
	principal := Current(ctx)

	if principal.Kind == KindPlugin && principal.Caller != nil {
		return *principal.Caller
	}

	return principal
}

// Subject returns the principal whose grants decide access: the triggering caller for a plugin, and the principal
// itself otherwise.
func Subject(ctx context.Context) uuid.UUID {
	principal := Current(ctx)

	if principal.Kind == KindPlugin {
		if principal.Caller == nil {
			return uuid.Nil
		}

		return principal.Caller.ID
	}

	return principal.ID
}

// Allowed returns the authority that grants permission. For a plugin the caller's authority is combined with the
// plugin approval condition in PluginClause.
func Allowed(ctx context.Context, permission Permission) []string {
	return Roles(permission)
}

// PluginClause returns the approval condition for a plugin at a scope row, using parameters first and first+1 like
// Clause. It is empty for every other principal and FALSE for a plugin that cannot exercise the requested authority.
func PluginClause(ctx context.Context, scope string, environment string, first int) string {
	principal := Current(ctx)

	if principal.Kind != KindPlugin {
		return ""
	}

	if !usablePlugin(principal) {
		return "FALSE"
	}

	subject := "$" + strconv.Itoa(first)
	roles := "$" + strconv.Itoa(first+1)
	active := "('active', 'update_pending')"

	return `(EXISTS (
		SELECT 1 FROM extension_activations plugin_activation
		JOIN extension_approvals plugin_approval
			ON plugin_approval.workspace_id = plugin_activation.workspace_id
			AND plugin_approval.activation_id = plugin_activation.id
		JOIN scopes plugin_covered
			ON plugin_covered.workspace_id = plugin_activation.workspace_id
			AND plugin_covered.id = ` + scope + `
		WHERE plugin_activation.id = ` + quote(principal.ID.String()) + `::uuid
			AND plugin_activation.workspace_id = ` + quote(principal.Workspace.String()) + `::uuid
			AND plugin_activation.state IN ` + active + `
			AND plugin_approval.kind = 'permission' AND plugin_approval.state = 'approved'
			AND plugin_approval.value = ANY (` + roles + `::text[])
			AND plugin_approval.value NOT IN (` + pluginBlockedText() + `)
			AND plugin_approval.value NOT IN ('viewer', 'developer', 'operator', 'admin', 'auditor')
			AND plugin_activation.scope_id = ANY (plugin_covered.lineage))
		AND (` + subject + `::uuid IS NULL OR true)
		AND (` + environment + ` IS NULL OR true))`
}

// ScopedClause is Clause for the current principal, including plugin approvals and caller intersection.
func ScopedClause(ctx context.Context, scope string, environment string, first int) string {
	principal := Current(ctx)

	if principal.Kind != KindPlugin {
		return Clause(scope, environment, first)
	}

	approval := PluginClause(ctx, scope, environment, first)

	if principal.Caller == nil {
		return approval
	}

	return "(" + Clause(scope, environment, first) + " AND " + approval + ")"
}

// ScopedSharedClause is SharedClause for the current principal, including plugin approvals on instances beneath the
// activation scope.
func ScopedSharedClause(ctx context.Context, instance string, first int) string {
	principal := Current(ctx)

	if principal.Kind != KindPlugin {
		return SharedClause(instance, first)
	}

	if !usablePlugin(principal) {
		return "FALSE"
	}

	subject := "$" + strconv.Itoa(first)
	roles := "$" + strconv.Itoa(first+1)

	approval := `(EXISTS (
		SELECT 1 FROM extension_activations plugin_activation
		JOIN extension_approvals plugin_approval
			ON plugin_approval.workspace_id = plugin_activation.workspace_id
			AND plugin_approval.activation_id = plugin_activation.id
		JOIN instances plugin_instance
			ON plugin_instance.workspace_id = plugin_activation.workspace_id
			AND plugin_instance.id = ` + instance + `
		JOIN scopes plugin_app
			ON plugin_app.workspace_id = plugin_instance.workspace_id
			AND plugin_app.id = plugin_instance.application_id
		WHERE plugin_activation.id = ` + quote(principal.ID.String()) + `::uuid
			AND plugin_activation.workspace_id = ` + quote(principal.Workspace.String()) + `::uuid
			AND plugin_activation.state IN ('active', 'update_pending')
			AND plugin_approval.kind = 'permission' AND plugin_approval.state = 'approved'
			AND plugin_approval.value = ANY (` + roles + `::text[])
			AND plugin_approval.value NOT IN (` + pluginBlockedText() + `)
			AND plugin_approval.value NOT IN ('viewer', 'developer', 'operator', 'admin', 'auditor')
			AND plugin_activation.scope_id = ANY (plugin_app.lineage))
		AND (` + subject + `::uuid IS NULL OR true))`

	if principal.Caller == nil {
		return approval
	}

	return "(" + SharedClause(instance, first) + " AND " + approval + ")"
}

// ScopedInstanceClause is InstanceClause for the current principal, including plugin approvals.
func ScopedInstanceClause(ctx context.Context, instance string, scope string, environment string, first int) string {
	if Current(ctx).Kind != KindPlugin {
		return InstanceClause(instance, scope, environment, first)
	}

	return "(" + ScopedClause(ctx, scope, environment, first) + " OR " +
		ScopedSharedClause(ctx, instance, first) + ")"
}

// ScopedVisible is Visible for the current principal, including plugin approvals.
func ScopedVisible(ctx context.Context, scope string, position int) string {
	principal := Current(ctx)

	if principal.Kind != KindPlugin {
		return Visible(scope, position)
	}

	if !usablePlugin(principal) {
		return "FALSE"
	}

	approval := `EXISTS (
		SELECT 1 FROM extension_activations plugin_activation
		JOIN extension_approvals plugin_approval
			ON plugin_approval.workspace_id = plugin_activation.workspace_id
			AND plugin_approval.activation_id = plugin_activation.id
			AND plugin_approval.kind = 'permission' AND plugin_approval.state = 'approved'
		JOIN scopes plugin_scope
			ON plugin_scope.workspace_id = plugin_activation.workspace_id
			AND plugin_scope.id = plugin_activation.scope_id
		WHERE plugin_activation.id = ` + quote(principal.ID.String()) + `::uuid
			AND plugin_activation.workspace_id = ` + quote(principal.Workspace.String()) + `::uuid
			AND plugin_activation.state IN ('active', 'update_pending')
			AND plugin_approval.value NOT IN (` + pluginBlockedText() + `)
			AND plugin_approval.value NOT IN ('viewer', 'developer', 'operator', 'admin', 'auditor')
			AND (plugin_activation.scope_id = ANY (` + scope + `.lineage)
				OR ` + scope + `.id = ANY (plugin_scope.lineage))
			AND ($` + strconv.Itoa(position) + `::uuid IS NULL OR true))`

	if principal.Caller == nil {
		return approval
	}

	return "(" + Visible(scope, position) + " AND " + approval + ")"
}

// ScopedNameable is Nameable for the current principal, including plugin approvals.
func ScopedNameable(ctx context.Context, scope string, position int) string {
	principal := Current(ctx)

	if principal.Kind != KindPlugin {
		return Nameable(scope, position)
	}

	if principal.Caller == nil {
		return ScopedVisible(ctx, scope, position)
	}

	return "(" + Nameable(scope, position) + " AND " + ScopedVisible(ctx, scope, position) + ")"
}

func usablePlugin(principal Principal) bool {
	if principal.ID == uuid.Nil || principal.Workspace == uuid.Nil {
		return false
	}

	if principal.Activation != uuid.Nil && principal.Activation != principal.ID {
		return false
	}

	if principal.Caller == nil {
		return true
	}

	return principal.Caller.Kind != KindPlugin
}

func quote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func heldPlugin(
	ctx context.Context,
	source database.Source,
	request Request,
	principal Principal,
) ([]Permission, error) {
	if !usablePlugin(principal) || request.Workspace != principal.Workspace {
		return nil, nil
	}

	var statement string
	var arguments []any

	if request.Instance == uuid.Nil {
		statement = `
			SELECT DISTINCT ap.value
			FROM extension_activations act
			JOIN extension_approvals ap ON ap.workspace_id = act.workspace_id AND ap.activation_id = act.id
			JOIN scopes covered ON covered.workspace_id = act.workspace_id
			WHERE act.id = $1 AND act.workspace_id = $2 AND act.state IN ('active', 'update_pending')
				AND (covered.id = $3 OR ($3 = '00000000-0000-0000-0000-000000000000' AND covered.kind = 'root'))
				AND act.scope_id = ANY (covered.lineage)
				AND ap.kind = 'permission' AND ap.state = 'approved'
				AND ($4::uuid IS NULL OR EXISTS (
					SELECT 1 FROM environments e WHERE e.workspace_id = act.workspace_id AND e.id = $4))`
		arguments = []any{principal.ID, principal.Workspace, request.Scope, request.Environment}
	} else {
		statement = `
			SELECT DISTINCT ap.value
			FROM extension_activations act
			JOIN extension_approvals ap ON ap.workspace_id = act.workspace_id AND ap.activation_id = act.id
			JOIN instances i ON i.workspace_id = act.workspace_id AND i.id = $2
			JOIN scopes app ON app.workspace_id = i.workspace_id AND app.id = i.application_id
			WHERE act.id = $1 AND act.workspace_id = $3 AND act.state IN ('active', 'update_pending')
				AND act.scope_id = ANY (app.lineage)
				AND ap.kind = 'permission' AND ap.state = 'approved'`
		arguments = []any{principal.ID, request.Instance, principal.Workspace}
	}

	approved, err := readPermissions(ctx, source, statement, arguments...)

	if err != nil {
		return nil, err
	}

	if len(approved) == 0 {
		return nil, nil
	}

	if principal.Caller == nil {
		return approved, nil
	}

	if principal.Caller.Kind == KindPlugin {
		return nil, nil
	}

	callerHeld, err := heldGrants(ctx, source, request, principal.Caller.ID)

	if err != nil {
		return nil, err
	}

	return intersect(approved, callerHeld), nil
}

func readPermissions(
	ctx context.Context,
	source database.Source,
	statement string,
	arguments ...any,
) ([]Permission, error) {
	rows, err := source.Query(ctx, statement, arguments...)

	if err != nil {
		return nil, fmt.Errorf("read plugin approvals: %w", err)
	}

	defer rows.Close()

	var allowed []Permission

	for rows.Next() {
		var value string

		if err := rows.Scan(&value); err != nil {
			return nil, fmt.Errorf("read plugin approvals: %w", err)
		}

		permission := Permission(value)

		if slices.Contains(pluginBlocked, permission) {
			continue
		}

		allowed = append(allowed, permission)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read plugin approvals: %w", err)
	}

	slices.Sort(allowed)

	return slices.Compact(allowed), nil
}

func intersect(first []Permission, second []Permission) []Permission {
	var common []Permission

	for _, permission := range first {
		if slices.Contains(second, permission) {
			common = append(common, permission)
		}
	}

	return common
}

func anywherePlugin(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	permission Permission,
	principal Principal,
) error {
	if !usablePlugin(principal) || workspace != principal.Workspace {
		return fault.Missing("workspace")
	}

	const visibility = `
		SELECT EXISTS (
			SELECT 1 FROM extension_activations act
			WHERE act.id = $1 AND act.workspace_id = $2 AND act.state IN ('active', 'update_pending'))`

	allowed := `
		SELECT EXISTS (
			SELECT 1 FROM extension_activations act
			JOIN extension_approvals ap ON ap.workspace_id = act.workspace_id AND ap.activation_id = act.id
			JOIN scopes activation_scope
				ON activation_scope.workspace_id = act.workspace_id AND activation_scope.id = act.scope_id
			WHERE act.id = $1 AND act.workspace_id = $2 AND act.state IN ('active', 'update_pending')
				AND ap.kind = 'permission' AND ap.state = 'approved' AND ap.value = $3
				AND ap.value NOT IN (` + pluginBlockedText() + `)
				AND ap.value NOT IN ('viewer', 'developer', 'operator', 'admin', 'auditor')`

	var visible, permitted bool

	if err := source.QueryRow(ctx, visibility, principal.ID, workspace).Scan(&visible); err != nil {
		return fmt.Errorf("read plugin activation: %w", err)
	}

	arguments := []any{principal.ID, workspace, permission}
	statement := allowed

	if principal.Caller != nil {
		if principal.Caller.Kind == KindPlugin {
			return fault.Forbidden("You need the " + string(permission) + " permission.")
		}

		statement += `
				AND EXISTS (
					SELECT 1 FROM grants g
					JOIN scopes granted ON granted.workspace_id = g.workspace_id AND granted.id = g.scope_id
					WHERE g.workspace_id = $2 AND g.subject_id = $4 AND g.authority && $5::text[]
						AND (g.scope_id = ANY (activation_scope.lineage)
							OR activation_scope.id = ANY (granted.lineage)))`
		arguments = append(arguments, principal.Caller.ID, Roles(permission))
	}

	statement += ")"

	if err := source.QueryRow(ctx, statement, arguments...).Scan(&permitted); err != nil {
		return fmt.Errorf("read plugin grants: %w", err)
	}

	if !visible && !permitted {
		return fault.Missing("workspace")
	}

	if !permitted {
		return fault.Forbidden("You need the " + string(permission) + " permission.")
	}

	return nil
}

func reachablePlugin(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	permission Permission,
	principal Principal,
	refused error,
) error {
	if principal.Caller == nil || principal.Caller.Kind == KindPlugin ||
		!Shared(permission) || slices.Contains(pluginBlocked, permission) {
		return refused
	}

	const statement = `
		SELECT EXISTS (
			SELECT 1 FROM extension_activations act
			JOIN extension_approvals ap ON ap.workspace_id = act.workspace_id AND ap.activation_id = act.id
			JOIN (
				SELECT ig.instance_id FROM instance_grants ig
				WHERE ig.workspace_id = $1 AND ig.subject_id = $4 AND ig.authority && $5::text[]
				UNION
				SELECT ia.instance_id FROM instance_access ia
				JOIN grants g ON g.id = ia.grant_id
				WHERE g.workspace_id = $1 AND g.subject_id = $4 AND g.authority && $5::text[] AND ia.state = 'approved'
			) reached ON true
			JOIN instances i ON i.workspace_id = $1 AND i.id = reached.instance_id
			JOIN scopes app ON app.workspace_id = $1 AND app.id = i.application_id
			WHERE act.id = $2 AND act.workspace_id = $1 AND act.state IN ('active', 'update_pending')
				AND ap.kind = 'permission' AND ap.state = 'approved' AND ap.value = $3
				AND act.scope_id = ANY (app.lineage))`

	var allowed bool

	if err := source.QueryRow(
		ctx, statement, workspace, principal.ID, permission, principal.Caller.ID, Roles(permission),
	).Scan(&allowed); err != nil {
		return fmt.Errorf("read plugin instance approvals: %w", err)
	}

	if allowed {
		return nil
	}

	return refused
}

func enterPlugin(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	principal Principal,
	refused error,
) error {
	if principal.Caller == nil || principal.Caller.Kind == KindPlugin {
		return refused
	}

	const statement = `
		SELECT EXISTS (
			SELECT 1 FROM extension_activations act
			JOIN extension_approvals ap ON ap.workspace_id = act.workspace_id AND ap.activation_id = act.id
			JOIN instance_grants granted ON granted.workspace_id = act.workspace_id AND granted.subject_id = $4
			JOIN instances i ON i.workspace_id = act.workspace_id AND i.id = granted.instance_id
			JOIN scopes app ON app.workspace_id = i.workspace_id AND app.id = i.application_id
			WHERE act.id = $2 AND act.workspace_id = $1 AND act.state IN ('active', 'update_pending')
				AND ap.kind = 'permission' AND ap.state = 'approved' AND ap.value = 'config.read'
				AND act.scope_id = ANY (app.lineage))`

	var allowed bool

	if err := source.QueryRow(ctx, statement, workspace, principal.ID, principal.Caller.ID).Scan(&allowed); err != nil {
		return fmt.Errorf("read plugin instance approvals: %w", err)
	}

	if allowed {
		return nil
	}

	return refused
}

func seesPlugin(
	ctx context.Context,
	source database.Source,
	request Request,
	principal Principal,
) (bool, error) {
	if !usablePlugin(principal) || request.Workspace != principal.Workspace {
		return false, nil
	}

	var statement string
	var arguments []any

	if request.Instance == uuid.Nil {
		statement = `
			SELECT EXISTS (
				SELECT 1 FROM extension_activations act
				JOIN scopes covered ON covered.workspace_id = act.workspace_id
				WHERE act.id = $1 AND act.workspace_id = $2 AND act.state IN ('active', 'update_pending')
					AND (covered.id = $3 OR ($3 = '00000000-0000-0000-0000-000000000000' AND covered.kind = 'root'))
					AND act.scope_id = ANY (covered.lineage)
					AND ($4::uuid IS NULL OR EXISTS (
						SELECT 1 FROM environments e WHERE e.workspace_id = act.workspace_id AND e.id = $4)))`
		arguments = []any{principal.ID, principal.Workspace, request.Scope, request.Environment}
	} else {
		statement = `
			SELECT EXISTS (
				SELECT 1 FROM extension_activations act
				JOIN instances i ON i.workspace_id = act.workspace_id AND i.id = $3
				JOIN scopes app ON app.workspace_id = i.workspace_id AND app.id = i.application_id
				WHERE act.id = $1 AND act.workspace_id = $2 AND act.state IN ('active', 'update_pending')
					AND act.scope_id = ANY (app.lineage))`
		arguments = []any{principal.ID, principal.Workspace, request.Instance}
	}

	var visible bool

	if err := source.QueryRow(ctx, statement, arguments...).Scan(&visible); err != nil {
		return false, fmt.Errorf("read plugin visibility: %w", err)
	}

	return visible, nil
}
