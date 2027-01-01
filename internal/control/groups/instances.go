package groups

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func optionalText(text *string) string {
	if text == nil {
		return ""
	}

	return *text
}

// lowerText matches the order of PostgreSQL's lower for a cursor.
func lowerText(text string) string {
	return strings.ToLower(text)
}

func (handler *Handler) ListGroupInstances(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.ScopeID,
	params generated.ListGroupInstancesParams,
) {
	ctx := r.Context()
	statement := `
		WITH RECURSIVE below (id) AS (
			SELECT $4::uuid UNION SELECT e.child_id FROM below b JOIN group_edges e ON e.parent_id = b.id
		), above (id) AS (
			SELECT $4::uuid UNION SELECT e.parent_id FROM above a JOIN group_edges e ON e.child_id = a.id
		), members AS (
			SELECT DISTINCT m.instance_id AS id FROM below b JOIN group_matches m ON m.group_id = b.id
		), listed AS (
			SELECT i.id, i.name, i.application_id, i.environment_id,
				CASE WHEN $4::uuid = ANY (s.lineage) THEN 'home' ELSE 'included' END AS relation
			FROM members m JOIN instances i ON i.id = m.id JOIN scopes s ON s.id = i.application_id
			WHERE i.workspace_id = $1 AND ` + readableClause(ctx) + `
		), page AS MATERIALIZED (
			SELECT * FROM listed l
			WHERE ($5::text IS NULL OR l.relation = $5) AND strpos(lower(l.name), lower($6)) > 0
				AND ($7::text IS NULL OR (l.name, l.id) > ($7, $8::uuid))
			ORDER BY l.name, l.id LIMIT $9
		)
		SELECT p.id, p.name, p.application_id, p.environment_id, p.relation, EXISTS (
			SELECT 1 FROM above a JOIN grants g ON g.scope_id = a.id JOIN instance_access x ON x.grant_id = g.id
			WHERE x.instance_id = p.id AND x.state = 'waiting'
		)
		FROM page p ORDER BY p.name, p.id`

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

	found, err := collectRows(ctx, handler.pool, func(row pgx.CollectableRow) (item generated.GroupInstance, err error) {
		err = row.Scan(
			&item.InstanceID, &item.Name, &item.ApplicationID, &item.EnvironmentID, &item.Relation, &item.Waiting,
		)

		return item, err
	}, statement, viewer.arguments(workspace, id, params.Relation, optionalText(params.Search), name, last, limit+1)...)

	var page generated.GroupInstancePage

	if err == nil {
		page.Items, page.NextCursor, err = httpapi.Paginate(found, limit, func(item generated.GroupInstance) position {
			return position{Name: item.Name, ID: item.InstanceID}
		})
	}

	var tallies []tally

	if err == nil {
		tallies, err = countInstances(ctx, handler.pool, workspace, viewer, []subject{{ID: id}})
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	page.Incomplete = tallies[0].every > tallies[0].seen

	httpapi.Respond(w, r, http.StatusOK, page)
}

func (handler *Handler) ExplainGroupInstance(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.ScopeID,
	instance generated.InstancePath,
) {
	ctx := r.Context()
	viewer, err := identifyViewer(ctx, handler.pool, workspace)

	if err == nil {
		_, err = findScope(ctx, handler.pool, workspace, viewer, id)
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	provenance, err := explainInstance(ctx, handler.pool, workspace, viewer, id, instance)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, provenance)
}

// explainInstance returns the part of the graph that lies between a group and an instance. It has every path, although
// their number can grow exponentially.
func explainInstance(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	viewer viewer,
	group uuid.UUID,
	instance uuid.UUID,
) (generated.GroupProvenance, error) {
	const between = `
		WITH RECURSIVE below (id) AS (
			SELECT $4::uuid UNION SELECT e.child_id FROM below b JOIN group_edges e ON e.parent_id = b.id
		), above (id) AS (
			SELECT m.group_id FROM group_matches m WHERE m.instance_id = $5
			UNION SELECT e.parent_id FROM above a JOIN group_edges e ON e.child_id = a.id
		), passed AS (SELECT id FROM below INTERSECT SELECT id FROM above)`

	scopes := between + " SELECT " + referenceColumns + ", " + nameableClause(ctx) + `,
			(SELECT coalesce(array_agg(DISTINCT m.cause), '{}') FROM group_matches m
				WHERE m.group_id = s.id AND m.instance_id = $5)
		FROM passed p JOIN scopes s ON s.id = p.id
		WHERE EXISTS (SELECT 1 FROM instances i WHERE i.workspace_id = $1 AND i.id = $5 AND ` + readableClause(ctx) + `)
		ORDER BY lower(s.name), s.id`

	const edges = between + `
		SELECT e.parent_id, e.child_id, CASE WHEN e.home THEN 'home' ELSE 'included' END
		FROM passed p JOIN group_edges e ON e.parent_id = p.id JOIN passed c ON c.id = e.child_id
		WHERE $1::uuid IS NOT NULL AND $2::uuid IS NOT NULL AND $3::text[] IS NOT NULL ORDER BY 3, 1, 2`

	provenance := generated.GroupProvenance{
		Reasons: []generated.GroupReason{}, Scopes: []generated.ScopeReference{}, Edges: []generated.GroupEdge{},
		Path: []generated.ScopeReference{},
	}

	names := map[uuid.UUID]generated.ScopeReference{}
	holders := map[uuid.UUID]bool{}
	arguments := viewer.arguments(workspace, group, instance)

	passed, err := collectRows(ctx, source, func(row pgx.CollectableRow) (scope generated.ScopeReference, err error) {
		var seen bool
		var causes []string

		err = row.Scan(&scope.ID, &scope.Kind, &scope.Name, &scope.Path, &seen, &causes)
		holders[scope.ID] = len(causes) > 0

		if !seen {
			provenance.Incomplete = true

			return scope, err
		}

		names[scope.ID] = scope
		provenance.Scopes = append(provenance.Scopes, scope)

		if len(causes) > 0 {
			provenance.Reasons = append(provenance.Reasons, generated.GroupReason{
				Scope: scope, Home: slices.Contains(causes, "home"), Included: slices.Contains(causes, "included"),
				Matched: slices.Contains(causes, "rule"),
			})
		}

		return scope, err
	}, scopes, arguments...)

	if err != nil {
		return provenance, err
	}

	if len(passed) == 0 {
		return provenance, fault.Missing("instance")
	}

	children := map[uuid.UUID][]uuid.UUID{}

	_, err = collectRows(ctx, source, func(row pgx.CollectableRow) (edge generated.GroupEdge, err error) {
		err = row.Scan(&edge.ParentID, &edge.ChildID, &edge.Relation)

		_, upper := names[edge.ParentID]
		_, lower := names[edge.ChildID]

		children[edge.ParentID] = append(children[edge.ParentID], edge.ChildID)

		if upper && lower {
			provenance.Edges = append(provenance.Edges, edge)
		}

		return edge, err
	}, edges, arguments...)

	if err != nil {
		return provenance, err
	}

	path := findPath(
		func(id uuid.UUID) []uuid.UUID { return children[id] }, group, func(id uuid.UUID) bool { return holders[id] },
	)

	// Leaving out a hidden step would claim an edge that does not exist.
	for _, id := range path {
		scope, seen := names[id]

		if !seen {
			provenance.Path = []generated.ScopeReference{}

			break
		}

		provenance.Path = append(provenance.Path, scope)
	}

	return provenance, nil
}
