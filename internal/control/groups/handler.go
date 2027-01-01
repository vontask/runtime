// Package groups owns what a group contains besides what lives in it: included groups, applications, and instances, and
// its rule. It answers which instances a group has and why, and guards the graph that homes and inclusions form.
package groups

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/membership"
)

// Approver decides which members that the transaction in progress has brought within reach of a grant are accessible at
// once, and asks the gate about it.
type Approver interface {
	SettleJoined(ctx context.Context, tx pgx.Tx, joining membership.Joining) error
}

// Handler serves the contents of groups.
type Handler struct {
	pool *pgxpool.Pool

	approver Approver
}

func NewHandler(pool *pgxpool.Pool, approver Approver) *Handler {
	return &Handler{pool: pool, approver: approver}
}

// viewer is what the queries of this package need to know about the caller. Its parameters are $2 and $3.
type viewer struct {
	id uuid.UUID

	roles []string
}

// Conditions that keep what the viewer can see: instances, i, and scopes, s.
func readableClause(ctx context.Context) string {
	return access.ScopedInstanceClause(ctx, "i.id", "i.application_id", "i.environment_id", 2)
}

func nameableClause(ctx context.Context) string {
	return access.ScopedNameable(ctx, "s", 2)
}

const referenceColumns = "s.id, s.kind, s.name, scope_path(s.lineage)"

// position is where a page of names ended.
type position struct {
	Rank int `json:"r"`

	Name string `json:"n"`

	ID uuid.UUID `json:"i"`
}

// split returns the parts as optional parameters.
func (position *position) split() (*int, *string, *uuid.UUID) {
	if position == nil {
		return nil, nil, nil
	}

	return &position.Rank, &position.Name, &position.ID
}

// identifyViewer requires some access to the workspace and describes the caller.
func identifyViewer(ctx context.Context, source database.Source, workspace uuid.UUID) (viewer, error) {
	if refused := access.Enter(ctx, source, workspace); refused != nil {
		if err := access.Reachable(ctx, source, workspace, access.InstanceRead); err != nil {
			return viewer{}, refused
		}
	}

	return viewer{id: access.Subject(ctx), roles: access.Allowed(ctx, access.InstanceRead)}, nil
}

func (viewer viewer) arguments(workspace uuid.UUID, others ...any) []any {
	return append([]any{workspace, viewer.id, viewer.roles}, others...)
}

// findScope returns a scope that the viewer may see.
func findScope(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	viewer viewer,
	id uuid.UUID,
) (generated.ScopeReference, error) {
	statement := "SELECT " + referenceColumns + ` FROM scopes s
		WHERE s.workspace_id = $1 AND s.id = $4 AND $3::text[] IS NOT NULL AND ` + nameableClause(ctx)

	found, err := collectRows(ctx, source, scanReference, statement, viewer.arguments(workspace, id)...)

	if err != nil {
		return generated.ScopeReference{}, err
	}

	if len(found) == 0 {
		return generated.ScopeReference{}, fault.Missing("scope")
	}

	return found[0], nil
}

func scanReference(row pgx.CollectableRow) (scope generated.ScopeReference, err error) {
	err = row.Scan(&scope.ID, &scope.Kind, &scope.Name, &scope.Path)

	return scope, err
}

func collectRows[Item any](
	ctx context.Context,
	source database.Source,
	scan pgx.RowToFunc[Item],
	statement string,
	arguments ...any,
) ([]Item, error) {
	rows, err := source.Query(ctx, statement, arguments...)

	if err != nil {
		return nil, fmt.Errorf("read groups: %w", err)
	}

	items, err := pgx.CollectRows(rows, scan)

	if err != nil {
		return nil, fmt.Errorf("read groups: %w", err)
	}

	return items, nil
}

func requireGroup(scope generated.ScopeReference) error {
	if scope.Kind == generated.ScopeKindApplication {
		return fault.Unprocessable("group_required", "An application has no members. Choose a group.")
	}

	return nil
}

// subject is a scope whose instances are counted. Environments limit an application that is included only in those.
type subject struct {
	Place int `json:"place"`

	ID uuid.UUID `json:"id"`

	Environments []uuid.UUID `json:"environments"`
}

type tally struct {
	every int

	seen int

	waiting int
}

// countInstances counts what each scope contains at any depth, and each instance once. Pairs of a scope and one it
// contains keep the cost to the edges involved, because UNION drops a pair that another path has already found.
func countInstances(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	viewer viewer,
	subjects []subject,
) ([]tally, error) {
	statement := `
		WITH RECURSIVE wanted AS (
			SELECT place, id, environments FROM jsonb_to_recordset($4) AS w (place integer, id uuid, environments uuid[])
		), below (place, id) AS (
			SELECT place, id FROM wanted
			UNION SELECT b.place, e.child_id FROM below b JOIN group_edges e ON e.parent_id = b.id
		), above (place, id) AS (
			SELECT place, id FROM wanted
			UNION SELECT a.place, e.parent_id FROM above a JOIN group_edges e ON e.child_id = a.id
		), pending AS (
			SELECT DISTINCT a.place, x.instance_id FROM above a JOIN grants g ON g.scope_id = a.id
			JOIN instance_access x ON x.grant_id = g.id AND x.state = 'waiting'
		), present AS (
			SELECT DISTINCT b.place, m.instance_id FROM below b JOIN group_matches m ON m.group_id = b.id
		)
		SELECT c.place, count(*), count(*) FILTER (WHERE c.seen),
			count(*) FILTER (WHERE c.seen AND p.instance_id IS NOT NULL)
		FROM (
			SELECT d.place, i.id, ` + readableClause(ctx) + ` AS seen FROM present d JOIN instances i ON i.id = d.instance_id
			JOIN wanted w ON w.place = d.place AND (w.environments IS NULL OR i.environment_id = ANY (w.environments))
			WHERE i.workspace_id = $1
		) c LEFT JOIN pending p ON p.place = c.place AND p.instance_id = c.id
		GROUP BY c.place`

	tallies := make([]tally, len(subjects))

	if len(subjects) == 0 {
		return tallies, nil
	}

	for index := range subjects {
		subjects[index].Place = index
	}

	_, err := collectRows(ctx, source, func(row pgx.CollectableRow) (place int, err error) {
		var found tally

		err = row.Scan(&place, &found.every, &found.seen, &found.waiting)

		if err == nil {
			tallies[place] = found
		}

		return place, err
	}, statement, viewer.arguments(workspace, subjects)...)

	return tallies, err
}

func (handler *Handler) GetGroupContents(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.ScopeID,
) {
	ctx := r.Context()
	viewer, err := identifyViewer(ctx, handler.pool, workspace)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	contents, err := readContents(ctx, handler.pool, workspace, viewer, id)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, contents)
}

func readContents(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	viewer viewer,
	id uuid.UUID,
) (generated.GroupContents, error) {
	// An application that includes nothing and lives elsewhere counts once, however many of its instances there are.
	statement := `
		WITH RECURSIVE below (id) AS (
			SELECT $4::uuid UNION SELECT e.child_id FROM below b JOIN group_edges e ON e.parent_id = b.id
		), living AS (
			SELECT ` + nameableClause(ctx) + ` AS seen FROM scopes s WHERE s.lineage @> ARRAY[$4::uuid]
				AND s.kind = 'application' AND s.archived_at IS NULL
		), visiting AS (
			SELECT ` + nameableClause(ctx) + ` AS seen FROM scopes s WHERE s.id IN (SELECT application_id FROM included_members($4))
		)
		SELECT (SELECT count(*) FROM living), (SELECT count(*) FROM living WHERE seen),
			(SELECT count(*) FROM visiting), (SELECT count(*) FROM visiting WHERE seen),
			EXISTS (SELECT 1 FROM below b JOIN scope_inclusions n ON n.group_id = b.id)
				OR EXISTS (SELECT 1 FROM below b JOIN included_instances m ON m.group_id = b.id)
				OR EXISTS (SELECT 1 FROM below b JOIN group_rules r ON r.group_id = b.id AND r.ruled)
		WHERE $1::uuid IS NOT NULL AND $3::text[] IS NOT NULL`

	var contents generated.GroupContents

	scope, err := findScope(ctx, source, workspace, viewer, id)

	if err == nil {
		err = requireGroup(scope)
	}

	if err != nil {
		return contents, err
	}

	var living, visiting int

	contents.Group = scope

	err = source.QueryRow(ctx, statement, viewer.arguments(workspace, id)...).Scan(
		&living, &contents.HomeApplications, &visiting, &contents.IncludedApplications, &contents.Included,
	)

	if err != nil {
		return contents, fmt.Errorf("count members of group: %w", err)
	}

	tallies, err := countInstances(ctx, source, workspace, viewer, []subject{{ID: id}})

	if err != nil {
		return contents, err
	}

	criteria, err := readRule(ctx, source, workspace, viewer, &contents)
	contents.Instances = tallies[0].seen
	contents.Waiting = tallies[0].waiting
	contents.Incomplete = tallies[0].every > tallies[0].seen || living > contents.HomeApplications ||
		visiting > contents.IncludedApplications || criteria

	return contents, err
}

// readRule adds the version and the rule, and reports whether the rule names an application that the viewer cannot see.
func readRule(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	viewer viewer,
	contents *generated.GroupContents,
) (bool, error) {
	statement := `
		SELECT r.version, r.ruled, r.environments, r.providers, r.labels, cardinality(r.applications), ARRAY(
			SELECT a.id FROM unnest(r.applications) WITH ORDINALITY AS a (id, place) JOIN scopes s ON s.id = a.id
			WHERE ` + nameableClause(ctx) + ` ORDER BY a.place
		)
		FROM group_rules r WHERE r.workspace_id = $1 AND r.group_id = $4 AND $3::text[] IS NOT NULL`

	var ruled bool
	var criteria int
	var applications, environments []uuid.UUID
	var providers []string
	var labels generated.Labels

	contents.Version = 1

	err := source.QueryRow(ctx, statement, viewer.arguments(workspace, contents.Group.ID)...).Scan(
		&contents.Version, &ruled, &environments, &providers, &labels, &criteria, &applications,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("read rule of group: %w", err)
	}

	if ruled {
		rule := composeRule(applications, environments, providers, labels)
		contents.Rule = &rule
	}

	return criteria > len(applications), nil
}

func composeRule(
	applications []uuid.UUID,
	environments []uuid.UUID,
	providers []string,
	labels generated.Labels,
) generated.GroupRule {
	var rule generated.GroupRule

	if len(applications) > 0 {
		rule.ApplicationIds = &applications
	}

	if len(environments) > 0 {
		rule.EnvironmentIds = &environments
	}

	if len(providers) > 0 {
		rule.Providers = &providers
	}

	if len(labels) > 0 {
		rule.Labels = &labels
	}

	return rule
}

func (handler *Handler) ListGroupMembers(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.ScopeID,
	params generated.ListGroupMembersParams,
) {
	ctx := r.Context()
	viewer, err := identifyViewer(ctx, handler.pool, workspace)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	scope, err := findScope(ctx, handler.pool, workspace, viewer, id)

	if err == nil {
		err = requireGroup(scope)
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	page, err := handler.readMembers(ctx, workspace, viewer, id, params)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, page)
}

// entry is a member with what a page needs besides.
type entry struct {
	generated.GroupMember

	rank int
}

// readMembers returns one level of a group. Homes come before inclusions, and groups before applications and
// instances. The ranks put both into one number, so that a page can continue anywhere.
func (handler *Handler) readMembers(
	ctx context.Context,
	workspace uuid.UUID,
	viewer viewer,
	id uuid.UUID,
	params generated.ListGroupMembersParams,
) (generated.GroupMemberPage, error) {
	const entries = `entries AS (
		SELECT CASE s.kind WHEN 'group' THEN 0 ELSE 1 END AS rank, 'home' AS relation, s.id, s.kind, s.name,
			NULL::uuid AS home, NULL::uuid[] AS environments
		FROM scopes s WHERE s.workspace_id = $1 AND s.parent_id = $4 AND s.archived_at IS NULL
		UNION ALL
		SELECT CASE s.kind WHEN 'group' THEN 3 ELSE 4 END, 'included', s.id, s.kind, s.name, s.parent_id,
			nullif(n.environments, '{}')
		FROM scope_inclusions n JOIN scopes s ON s.id = n.member_id AND s.archived_at IS NULL
		WHERE n.workspace_id = $1 AND n.group_id = $4
		UNION ALL
		SELECT 5, 'included', i.id, 'instance', i.name, i.application_id, NULL
		FROM included_instances m JOIN instances i ON i.id = m.instance_id
		WHERE m.workspace_id = $1 AND m.group_id = $4 AND i.removed_at IS NULL
	), visible AS (
		SELECT e.*, CASE WHEN e.kind = 'instance'
			THEN EXISTS (SELECT 1 FROM instances i WHERE i.id = e.id AND `

	common := "WITH " + entries + readableClause(ctx) + `)
			ELSE EXISTS (SELECT 1 FROM scopes s WHERE s.id = e.id AND ` + nameableClause(ctx) + `) END AS seen
		FROM entries e WHERE ($5::text IS NULL OR e.relation = $5) AND strpos(lower(e.name), lower($6)) > 0
	)`

	statement := common + `
		SELECT v.rank, v.relation, v.kind, v.id, v.name, own.path, v.environments,
			s.id, s.kind, s.name, scope_path(s.lineage),
			EXISTS (SELECT 1 FROM scopes c WHERE c.parent_id = v.id AND c.archived_at IS NULL)
				OR EXISTS (SELECT 1 FROM scope_inclusions n WHERE n.group_id = v.id)
				OR EXISTS (SELECT 1 FROM included_instances m WHERE m.group_id = v.id)
		FROM visible v LEFT JOIN scopes s ON s.id = v.home AND ` + nameableClause(ctx) + `
		LEFT JOIN LATERAL (SELECT scope_path(c.lineage) AS path FROM scopes c WHERE c.id = v.id) own ON true
		WHERE v.seen AND ($7::integer IS NULL OR (v.rank, lower(v.name), v.id) > ($7, $8, $9::uuid))
		ORDER BY v.rank, lower(v.name), v.id LIMIT $10`

	hidden := common + " SELECT EXISTS (SELECT 1 FROM visible WHERE NOT seen)"

	var page generated.GroupMemberPage

	after, err := httpapi.Position[position](params.Cursor)

	if err != nil {
		return page, err
	}

	limit := httpapi.Limit(params.Limit)
	rank, name, last := after.split()
	filters := []any{id, params.Relation, optionalText(params.Search)}

	found, err := collectRows(
		ctx, handler.pool, scanEntry, statement,
		viewer.arguments(workspace, append(filters, rank, name, last, limit+1)...)...,
	)

	if err != nil {
		return page, err
	}

	found, page.NextCursor, err = httpapi.Paginate(found, limit, func(item entry) position {
		return position{Rank: item.rank, Name: lowerText(item.Name), ID: item.ID}
	})

	if err != nil {
		return page, err
	}

	if err := handler.pool.QueryRow(ctx, hidden, viewer.arguments(workspace, filters...)...).Scan(&page.Incomplete); err != nil {
		return page, fmt.Errorf("find hidden members: %w", err)
	}

	page.Items, err = handler.countMembers(ctx, workspace, viewer, id, found)

	return page, err
}

func scanEntry(row pgx.CollectableRow) (item entry, err error) {
	var home *uuid.UUID
	var kind *generated.ScopeKind
	var name, path *string
	var environments []uuid.UUID

	err = row.Scan(
		&item.rank, &item.Relation, &item.Kind, &item.ID, &item.Name, &item.Path, &environments, &home, &kind, &name,
		&path, &item.Expandable,
	)

	if home != nil {
		item.Home = &generated.ScopeReference{ID: *home, Kind: *kind, Name: *name, Path: *path}
	}

	if len(environments) > 0 {
		item.EnvironmentIds = &environments
	}

	return item, err
}

// countMembers adds the counts. An instance waits when it does so for a grant on the group that is listed.
func (handler *Handler) countMembers(
	ctx context.Context,
	workspace uuid.UUID,
	viewer viewer,
	group uuid.UUID,
	entries []entry,
) ([]generated.GroupMember, error) {
	const waiting = `
		WITH RECURSIVE above (id) AS (
			SELECT $1::uuid UNION SELECT e.parent_id FROM above a JOIN group_edges e ON e.child_id = a.id
		)
		SELECT DISTINCT x.instance_id FROM above a JOIN grants g ON g.scope_id = a.id
		JOIN instance_access x ON x.grant_id = g.id AND x.state = 'waiting' AND x.instance_id = ANY ($2)`

	members := make([]generated.GroupMember, len(entries))
	places := map[uuid.UUID]int{}

	var subjects []subject
	var indexes []int
	var instances []uuid.UUID

	for index, item := range entries {
		members[index] = item.GroupMember

		if item.Kind == generated.MemberInstance {
			members[index].Instances = 1
			places[item.ID] = index
			instances = append(instances, item.ID)

			continue
		}

		chosen := subject{ID: item.ID}

		if item.EnvironmentIds != nil {
			chosen.Environments = *item.EnvironmentIds
		}

		subjects = append(subjects, chosen)
		indexes = append(indexes, index)
	}

	tallies, err := countInstances(ctx, handler.pool, workspace, viewer, subjects)

	if err != nil {
		return nil, err
	}

	for index, found := range tallies {
		members[indexes[index]].Instances = found.seen
		members[indexes[index]].Waiting = found.waiting
	}

	if len(instances) == 0 {
		return members, nil
	}

	pending, err := collectRows(ctx, handler.pool, pgx.RowTo[uuid.UUID], waiting, group, instances)

	for _, id := range pending {
		members[places[id]].Waiting = 1
	}

	return members, err
}

func (handler *Handler) ListIncludingGroups(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.ScopeID,
	params generated.ListIncludingGroupsParams,
) {
	ctx := r.Context()
	// A group that the scope lives in has its settings in any case, so its rule adds nothing worth telling.
	const holders = `WITH holders AS (
		SELECT group_id, false AS matched, environments FROM scope_inclusions WHERE workspace_id = $1 AND member_id = $4
		UNION ALL
		SELECT DISTINCT m.group_id, true, '{}'::uuid[] FROM group_matches m JOIN instances i ON i.id = m.instance_id
		WHERE i.application_id = $4 AND m.workspace_id = $1 AND m.cause = 'rule'
			AND NOT EXISTS (SELECT 1 FROM scope_inclusions n WHERE n.group_id = m.group_id AND n.member_id = $4)
			AND NOT EXISTS (SELECT 1 FROM scopes own WHERE own.id = $4 AND m.group_id = ANY (own.lineage))
	)`

	statement := holders + " SELECT " + referenceColumns + `, h.matched, h.environments
		FROM holders h JOIN scopes s ON s.id = h.group_id
		WHERE $3::text[] IS NOT NULL AND s.archived_at IS NULL AND ` + nameableClause(ctx) + `
			AND ($5::text IS NULL OR (lower(s.name), s.id) > ($5, $6::uuid))
		ORDER BY lower(s.name), s.id LIMIT $7`

	hidden := holders + ` SELECT EXISTS (
			SELECT 1 FROM holders h JOIN scopes s ON s.id = h.group_id WHERE $3::text[] IS NOT NULL AND NOT ` + nameableClause(ctx) + `
		)`

	viewer, err := identifyViewer(ctx, handler.pool, workspace)

	if err == nil {
		_, err = findScope(ctx, handler.pool, workspace, viewer, id)
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	after, err := httpapi.Position[position](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	_, name, last := after.split()

	found, err := collectRows(ctx, handler.pool, func(row pgx.CollectableRow) (item generated.IncludingGroup, err error) {
		var environments []uuid.UUID

		group := &item.Group

		err = row.Scan(&group.ID, &group.Kind, &group.Name, &group.Path, &item.Matched, &environments)

		if len(environments) > 0 {
			item.EnvironmentIds = &environments
		}

		return item, err
	}, statement, viewer.arguments(workspace, id, name, last, limit+1)...)

	var page generated.IncludingGroupPage

	if err == nil {
		page.Items, page.NextCursor, err = httpapi.Paginate(found, limit, func(item generated.IncludingGroup) position {
			return position{Name: lowerText(item.Group.Name), ID: item.Group.ID}
		})
	}

	if err == nil {
		err = handler.pool.QueryRow(ctx, hidden, viewer.arguments(workspace, id)...).Scan(&page.Incomplete)
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, page)
}
