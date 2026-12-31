package groups

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/membership"
)

func (handler *Handler) UpdateGroupContents(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.ScopeID,
) {
	ctx := r.Context()

	var body generated.GroupUpdate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		return handler.ChangeContents(ctx, tx, workspace, id, body)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.GetGroupContents(w, r, workspace, id)
}

// ChangeContents changes what a group includes and its rule, as the context's principal, and settles the access of
// everybody with a grant on the group or on one that contains it. It never changes a setting.
func (handler *Handler) ChangeContents(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	body generated.GroupUpdate,
) error {
	return handler.changeContents(ctx, tx, workspace, id, body, false)
}

func (handler *Handler) changeContents(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	body generated.GroupUpdate,
	previewed bool,
) error {
	viewer, err := governGroup(ctx, tx, workspace, id)

	if err != nil {
		return err
	}

	if err := raiseVersion(ctx, tx, workspace, id, body.Version); err != nil {
		return err
	}

	before, err := loadGraph(ctx, tx, workspace)

	if err != nil {
		return err
	}

	after, err := applyUpdate(ctx, tx, workspace, viewer, id, body, before)

	if err != nil {
		return err
	}

	widened, err := findWidened(ctx, tx, workspace, before, after, id, nil)

	if err != nil {
		return err
	}

	if err := access.SettleGroups(ctx, tx, workspace, id); err != nil {
		return err
	}

	details := describeUpdate(body)

	err = handler.approver.SettleJoined(ctx, tx, membership.Joining{
		Change: access.Change{
			Workspace: workspace, Action: "group.update", Resource: id, Places: widened, Content: details,
		},
		Approved: body.Approved,
		Strict:   len(widened) > 0 && !previewed,
	})

	if err != nil {
		return err
	}

	return audit.Write(ctx, tx, audit.Record{
		Workspace: workspace,
		Action:    "group.updated",
		Kind:      "scope",
		Resource:  id,
		Scope:     id,
		Details:   details,
	})
}

// governGroup makes changes to groups take turns and requires the permission to change what this one includes.
func governGroup(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID) (viewer, error) {
	if err := access.LockGroups(ctx, tx, workspace); err != nil {
		return viewer{}, err
	}

	viewer, err := identifyViewer(ctx, tx, workspace)

	if err != nil {
		return viewer, err
	}

	scope, err := findScope(ctx, tx, workspace, viewer, id)

	if err != nil {
		return viewer, err
	}

	switch scope.Kind {
	case generated.ScopeKindRoot:
		return viewer, fault.Unprocessable("root_scope", "The root already contains the whole workspace.")
	case generated.ScopeKindApplication:
		return viewer, requireGroup(scope)
	}

	return viewer, access.Require(ctx, tx, access.Request{
		Workspace: workspace, Permission: access.GroupManage, Scope: id,
	})
}

// raiseVersion fails unless the caller has seen the latest version of the contents.
func raiseVersion(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID, version int) error {
	const statement = `
		INSERT INTO group_rules (group_id, workspace_id, version) SELECT $1, $2, 2 WHERE $3 = 1
		ON CONFLICT (group_id) DO UPDATE SET version = group_rules.version + 1 WHERE group_rules.version = $3`

	// A first change has no row to compare with, and any other must not create one.
	const update = "UPDATE group_rules SET version = version + 1 WHERE group_id = $1 AND version = $2"

	tag, err := tx.Exec(ctx, update, id, version)

	if err == nil && tag.RowsAffected() == 0 && version == 1 {
		tag, err = tx.Exec(ctx, statement, id, workspace, version)
	}

	if err != nil {
		return fmt.Errorf("raise version of group: %w", err)
	}

	if tag.RowsAffected() == 0 {
		return fault.Conflict("group_changed", "Someone else changed this group. Read it again.")
	}

	return nil
}

// applyUpdate stores the change and returns the graph that it makes. Removals come first, so one request can replace a
// member by another that would close a circle with it. Instances named one by one are left out of the new graph,
// because they wait for approval instead of refusing the change.
func applyUpdate(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	viewer viewer,
	id uuid.UUID,
	body generated.GroupUpdate,
	before graph,
) (graph, error) {
	const drop = "DELETE FROM included_instances WHERE group_id = $1 AND instance_id = ANY ($2)"

	const detach = "DELETE FROM scope_inclusions WHERE group_id = $1 AND member_id = ANY ($2)"

	after := before

	if body.RemoveInstanceIds != nil {
		if _, err := tx.Exec(ctx, drop, id, *body.RemoveInstanceIds); err != nil {
			return after, fmt.Errorf("remove included instances: %w", err)
		}
	}

	if body.RemoveScopeIds != nil {
		if _, err := tx.Exec(ctx, detach, id, *body.RemoveScopeIds); err != nil {
			return after, fmt.Errorf("remove included scopes: %w", err)
		}

		after = after.drop(id, *body.RemoveScopeIds)
	}

	after, err := storeRule(ctx, tx, workspace, id, body, after)

	if err != nil {
		return after, err
	}

	if body.IncludeInstanceIds != nil {
		if err := includeInstances(ctx, tx, workspace, viewer, id, *body.IncludeInstanceIds); err != nil {
			return after, err
		}
	}

	if body.IncludeScopes != nil {
		return includeScopes(ctx, tx, workspace, id, *body.IncludeScopes, after)
	}

	return after, nil
}

func storeRule(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	body generated.GroupUpdate,
	graph graph,
) (graph, error) {
	const read = "SELECT applications, environments, providers, labels FROM group_rules WHERE group_id = $1"

	const update = `
		UPDATE group_rules SET applications = $2, environments = $3, providers = $4, labels = $5 WHERE group_id = $1`

	clear := body.ClearRule != nil && *body.ClearRule

	if body.Rule == nil && !clear {
		return graph, nil
	}

	if body.Rule != nil && clear {
		return graph, fault.Invalid("Send either a rule or clearRule.")
	}

	var applications, environments []uuid.UUID
	var providers []string
	var labels generated.Labels

	if err := tx.QueryRow(ctx, read, id).Scan(&applications, &environments, &providers, &labels); err != nil {
		return graph, fmt.Errorf("read rule: %w", err)
	}

	previous := composeRule(applications, environments, providers, labels)
	rules := map[uuid.UUID]int{}

	for group, state := range graph.rules {
		rules[group] = state
	}

	switch {
	case clear:
		delete(rules, id)
	case rules[id] == 0 || !narrows(previous, *body.Rule):
		rules[id]++
	}

	graph.rules = rules
	applications, environments, providers, labels = []uuid.UUID{}, []uuid.UUID{}, []string{}, generated.Labels{}

	if wanted := body.Rule; wanted != nil {
		if wanted.ApplicationIds != nil {
			applications = *wanted.ApplicationIds
		}

		if wanted.EnvironmentIds != nil {
			environments = *wanted.EnvironmentIds
		}

		if wanted.Providers != nil {
			providers = *wanted.Providers
		}

		if wanted.Labels != nil {
			labels = *wanted.Labels
		}

		// Without a criterion the rule would match the whole workspace.
		if len(applications)+len(environments)+len(providers)+len(labels) == 0 {
			return graph, fault.Invalid("A rule needs at least one application, environment, provider, or label.")
		}

		if err := fleet.CheckLabels(labels); err != nil {
			return graph, err
		}
	}

	if err := checkCriteria(ctx, tx, workspace, applications, environments); err != nil {
		return graph, err
	}

	if _, err := tx.Exec(ctx, update, id, applications, environments, providers, labels); err != nil {
		return graph, fmt.Errorf("store rule: %w", err)
	}

	return graph, nil
}

// checkCriteria accepts only applications that the caller can see, so a rule cannot be used to find out which exist.
func checkCriteria(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	applications []uuid.UUID,
	environments []uuid.UUID,
) error {
	statement := `
		SELECT (SELECT count(*) FROM scopes s WHERE s.workspace_id = $1 AND s.id = ANY ($3)
				AND s.kind = 'application' AND ` + nameable + `),
			(SELECT count(*) FROM environments WHERE workspace_id = $1 AND id = ANY ($4))`

	var known, staged int

	row := tx.QueryRow(ctx, statement, workspace, access.Current(ctx).ID, applications, environments)

	if err := row.Scan(&known, &staged); err != nil {
		return fmt.Errorf("check rule: %w", err)
	}

	if known != len(applications) {
		return fault.Missing("application")
	}

	if staged != len(environments) {
		return fault.Missing("environment")
	}

	return nil
}

func includeInstances(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	viewer viewer,
	id uuid.UUID,
	instances []uuid.UUID,
) error {
	// Removed instances have left every group for good. A removal in progress waits for LockGroups, and then takes the
	// instance out again. Locking its row here could deadlock with that.
	find := `
		SELECT i.id FROM instances i
		WHERE i.workspace_id = $1 AND i.id = ANY ($4) AND i.removed_at IS NULL AND ` + readable

	const insert = `
		INSERT INTO included_instances (workspace_id, group_id, instance_id) SELECT $1, $2, unnest($3::uuid[])
		ON CONFLICT DO NOTHING`

	found, err := collectRows(ctx, tx, pgx.RowTo[uuid.UUID], find, viewer.arguments(workspace, instances)...)

	if err != nil {
		return err
	}

	if len(found) != len(instances) {
		return fault.Missing("instance")
	}

	if _, err := tx.Exec(ctx, insert, workspace, id, instances); err != nil {
		return fmt.Errorf("include instances: %w", err)
	}

	return nil
}

// includeScopes adds groups and applications, unless one would make the group contain itself. No other edge can appear
// meanwhile, because LockGroups is held.
func includeScopes(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	wanted []generated.ScopeInclusion,
	graph graph,
) (graph, error) {
	const read = "SELECT kind, $2 = ANY (lineage) FROM scopes WHERE workspace_id = $1 AND id = $3"

	const store = `
		INSERT INTO scope_inclusions (workspace_id, group_id, member_id, environments) VALUES ($1, $2, $3, $4)
		ON CONFLICT (group_id, member_id) DO UPDATE SET environments = excluded.environments`

	members := make([]inclusion, 0, len(wanted))
	warrants := access.Warrants{}

	var places []access.Place

	for _, item := range wanted {
		member := inclusion{Group: id, Member: item.ScopeID, Environments: []uuid.UUID{}}

		if item.EnvironmentIds != nil && len(*item.EnvironmentIds) > 0 {
			member.Environments = *item.EnvironmentIds

			for _, environment := range member.Environments {
				places = append(places, access.Place{Scope: member.Member, Environment: &environment})
			}
		} else {
			places = append(places, access.Place{Scope: member.Member})
		}

		members = append(members, member)
	}

	if err := warrants.Prepare(ctx, tx, workspace, places); err != nil {
		return graph, err
	}

	for _, place := range places {
		if place.Scope == uuid.Nil || !warrants.Holds(place, access.ConfigRead) {
			return graph, fault.Missing("scope")
		}
	}

	for _, member := range members {
		var kind generated.ScopeKind
		var resident bool

		if err := tx.QueryRow(ctx, read, workspace, id, member.Member).Scan(&kind, &resident); err != nil {
			return graph, fmt.Errorf("read included scope: %w", err)
		}

		if resident && member.Member != id {
			return graph, fault.Conflict("already_home", "It lives in this group already, so there is nothing to include.")
		}

		if kind == generated.ScopeKindRoot {
			return graph, fault.Unprocessable("root_scope", "The root is the whole workspace and cannot be included.")
		}

		if len(member.Environments) > 0 {
			if kind != generated.ScopeKindApplication {
				return graph, fault.Unprocessable("application_required", "Only an application can be limited to environments.")
			}

			if err := checkCriteria(ctx, tx, workspace, []uuid.UUID{member.Member}, member.Environments); err != nil {
				return graph, err
			}
		}

		if path := graph.path(member.Member, id); path != nil {
			return graph, refuseCircle(ctx, tx, append([]uuid.UUID{id}, path...))
		}

		if _, err := tx.Exec(ctx, store, workspace, id, member.Member, member.Environments); err != nil {
			return graph, fmt.Errorf("include scope: %w", err)
		}
	}

	return graph.include(id, members), nil
}

// describeUpdate lists what a change does, for the gate and the audit log.
func describeUpdate(body generated.GroupUpdate) map[string]any {
	details := map[string]any{}

	lists := map[string]*[]uuid.UUID{
		"includedInstanceIds": body.IncludeInstanceIds, "removedInstanceIds": body.RemoveInstanceIds,
		"removedScopeIds": body.RemoveScopeIds,
	}

	for name, list := range lists {
		if list != nil && len(*list) > 0 {
			details[name] = *list
		}
	}

	if body.IncludeScopes != nil && len(*body.IncludeScopes) > 0 {
		details["includedScopes"] = *body.IncludeScopes
	}

	if body.Rule != nil {
		details["rule"] = body.Rule
	}

	if body.ClearRule != nil && *body.ClearRule {
		details["ruleCleared"] = true
	}

	return details
}

func (handler *Handler) DeleteScope(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.ScopeID,
) {
	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		return deleteGroup(ctx, tx, workspace, id)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

func deleteGroup(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID) error {
	const read = "SELECT parent_id FROM scopes WHERE id = $1"

	if err := access.LockGroups(ctx, tx, workspace); err != nil {
		return err
	}

	viewer, err := identifyViewer(ctx, tx, workspace)

	if err != nil {
		return err
	}

	scope, err := findScope(ctx, tx, workspace, viewer, id)

	if err != nil {
		return err
	}

	switch scope.Kind {
	case generated.ScopeKindRoot:
		return fault.Conflict("root_scope", "The root scope cannot be deleted.")
	case generated.ScopeKindApplication:
		return fault.Unprocessable("group_required", "Only a group can be deleted.")
	}

	var home uuid.UUID

	if err := tx.QueryRow(ctx, read, id).Scan(&home); err != nil {
		return fmt.Errorf("read home of group: %w", err)
	}

	for _, place := range []uuid.UUID{id, home} {
		request := access.Request{Workspace: workspace, Scope: place}

		if err := access.RequireEither(ctx, tx, request, access.GroupManage, access.ScopeManage); err != nil {
			return err
		}
	}

	if err := checkUses(ctx, tx, workspace, viewer, id); err != nil {
		return err
	}

	// Everybody who can read them can read those of the group that it lived in.
	if _, err := tx.Exec(ctx, "UPDATE events SET scope_id = $2 WHERE scope_id = $1", id, home); err != nil {
		return fmt.Errorf("keep events of group: %w", err)
	}

	_, err = tx.Exec(ctx, "DELETE FROM scopes WHERE id = $1", id)

	if database.Constraint(err) != "" {
		return fault.Conflict(
			"group_in_use", "Configuration, policies, or history belong to this group, so it cannot be deleted.",
		)
	}

	if err != nil {
		return fmt.Errorf("delete group: %w", err)
	}

	// What only this group brought to the groups above it has left them.
	if err := access.SettleGroups(ctx, tx, workspace, home); err != nil {
		return err
	}

	return audit.Write(ctx, tx, audit.Record{
		Workspace: workspace,
		Action:    "scope.deleted",
		Kind:      "scope",
		Resource:  id,
		Scope:     home,
		Details:   map[string]any{"path": scope.Path, "name": scope.Name},
	})
}

// grantUse is a grant that keeps a group from being deleted, as an error lists it.
type grantUse struct {
	ID uuid.UUID `json:"id"`

	SubjectID uuid.UUID `json:"subjectId"`

	SubjectName string `json:"subjectName"`
}

// checkUses refuses to delete a group that something depends on, and names what the viewer can see of it.
func checkUses(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, viewer viewer, id uuid.UUID) error {
	residents := "SELECT " + referenceColumns + ` FROM scopes s
		WHERE s.workspace_id = $1 AND s.parent_id = $4 AND $3::text[] IS NOT NULL AND ` + nameable + " ORDER BY s.name, s.id"

	groups := "SELECT " + referenceColumns + ` FROM scope_inclusions n JOIN scopes s ON s.id = n.group_id
		WHERE s.workspace_id = $1 AND n.member_id = $4 AND $3::text[] IS NOT NULL AND ` + nameable + " ORDER BY s.name, s.id"

	const grants = `
		SELECT g.id, g.subject_id, coalesce(u.name, t.name) FROM grants g
		LEFT JOIN users u ON u.id = g.user_id LEFT JOIN tokens t ON t.id = g.token_id
		WHERE g.scope_id = $1 AND t.revoked_at IS NULL ORDER BY g.id`

	const count = `
		SELECT (SELECT count(*) FROM scopes WHERE parent_id = $1)
			+ (SELECT count(*) FROM scope_inclusions WHERE member_id = $1)
			+ (SELECT count(*) FROM grants g LEFT JOIN tokens t ON t.id = g.token_id
				WHERE g.scope_id = $1 AND t.revoked_at IS NULL)
			+ (SELECT count(*) FROM group_mappings WHERE scope_id = $1)`

	// A revoked token keeps its grants, which have no effect.
	const forget = `
		DELETE FROM grants g USING tokens t WHERE g.scope_id = $1 AND t.id = g.token_id AND t.revoked_at IS NOT NULL`

	var total int

	if err := tx.QueryRow(ctx, count, id).Scan(&total); err != nil {
		return fmt.Errorf("count uses of group: %w", err)
	}

	if total == 0 {
		if _, err := tx.Exec(ctx, forget, id); err != nil {
			return fmt.Errorf("remove grants without effect: %w", err)
		}

		return nil
	}

	living, err := collectRows(ctx, tx, scanReference, residents, viewer.arguments(workspace, id)...)

	if err != nil {
		return err
	}

	including, err := collectRows(ctx, tx, scanReference, groups, viewer.arguments(workspace, id)...)

	if err != nil {
		return err
	}

	held, err := access.Held(ctx, tx, access.Request{Workspace: workspace, Scope: id})

	if err != nil {
		return err
	}

	given := []grantUse{}

	if slices.Contains(held, access.AccessManage) {
		given, err = collectRows(ctx, tx, pgx.RowToStructByPos[grantUse], grants, id)

		if err != nil {
			return err
		}
	}

	return fault.Conflict(
		"group_in_use", "Empty the group, and remove it from other groups and the grants on it, first.",
	).Detailed(map[string]any{
		"members": living, "groups": including, "grants": given, "others": total - len(living) - len(including) - len(given),
	})
}
