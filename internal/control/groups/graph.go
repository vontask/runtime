package groups

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// graph holds the homes and inclusions of a workspace. Everything it decides follows the edges once, so the cost
// depends on the number of groups and never on the number of paths.
type graph struct {
	// homes maps each group and application to its parent, and residents is the reverse.
	homes map[uuid.UUID]uuid.UUID

	residents map[uuid.UUID][]uuid.UUID

	inclusions map[uuid.UUID][]inclusion

	// rules numbers the state of each rule. A change that can match more takes the next number.
	rules map[uuid.UUID]int

	instances map[uuid.UUID][]included
}

// inclusion is a group or application that a group includes. Without environments it is included as a whole.
type inclusion struct {
	Group uuid.UUID

	Member uuid.UUID

	Environments []uuid.UUID
}

// included is an instance that a group names.
type included struct {
	Group uuid.UUID

	Instance uuid.UUID

	Application uuid.UUID

	Environment uuid.UUID
}

// unit is something that a grant on included members reaches, now and later.
type unit struct {
	id uuid.UUID

	environment uuid.UUID

	rule int
}

func loadGraph(ctx context.Context, source database.Source, workspace uuid.UUID) (graph, error) {
	const scopes = `
		SELECT id, coalesce(parent_id, '00000000-0000-0000-0000-000000000000') FROM scopes WHERE workspace_id = $1`

	const references = "SELECT group_id, member_id, environments FROM scope_inclusions WHERE workspace_id = $1"

	const members = `
		SELECT m.group_id, i.id, i.application_id, i.environment_id
		FROM included_instances m JOIN instances i ON i.id = m.instance_id WHERE m.workspace_id = $1`

	type resident struct {
		ID uuid.UUID

		Home uuid.UUID
	}

	loaded := graph{
		homes:      map[uuid.UUID]uuid.UUID{},
		residents:  map[uuid.UUID][]uuid.UUID{},
		inclusions: map[uuid.UUID][]inclusion{},
		rules:      map[uuid.UUID]int{},
		instances:  map[uuid.UUID][]included{},
	}

	residents, err := collectRows(ctx, source, pgx.RowToStructByPos[resident], scopes, workspace)

	if err != nil {
		return loaded, err
	}

	for _, item := range residents {
		loaded.homes[item.ID] = item.Home
		loaded.residents[item.Home] = append(loaded.residents[item.Home], item.ID)
	}

	inclusions, err := collectRows(ctx, source, pgx.RowToStructByPos[inclusion], references, workspace)

	if err != nil {
		return loaded, err
	}

	for _, item := range inclusions {
		loaded.inclusions[item.Group] = append(loaded.inclusions[item.Group], item)
	}

	instances, err := collectRows(ctx, source, pgx.RowToStructByPos[included], members, workspace)

	if err != nil {
		return loaded, err
	}

	for _, item := range instances {
		loaded.instances[item.Group] = append(loaded.instances[item.Group], item)
	}

	const rules = "SELECT group_id FROM group_rules WHERE workspace_id = $1 AND ruled"

	ruled, err := collectRows(ctx, source, pgx.RowTo[uuid.UUID], rules, workspace)

	for _, id := range ruled {
		loaded.rules[id] = 1
	}

	return loaded, err
}

// move returns a copy in which the scope lives in another group.
func (graph graph) move(scope uuid.UUID, home uuid.UUID) graph {
	previous := graph.homes[scope]

	graph.homes = maps.Clone(graph.homes)
	graph.residents = maps.Clone(graph.residents)

	graph.homes[scope] = home
	graph.residents[previous] = slices.DeleteFunc(slices.Clone(graph.residents[previous]), func(id uuid.UUID) bool {
		return id == scope
	})
	graph.residents[home] = append(slices.Clone(graph.residents[home]), scope)

	return graph.drop(home, []uuid.UUID{scope})
}

// include returns a copy in which the group includes these members. They replace what it had under the same names.
func (graph graph) include(group uuid.UUID, members []inclusion) graph {
	names := make([]uuid.UUID, len(members))

	for index, member := range members {
		names[index] = member.Member
	}

	graph = graph.drop(group, names)
	graph.inclusions[group] = append(graph.inclusions[group], members...)

	return graph
}

func (graph graph) drop(group uuid.UUID, members []uuid.UUID) graph {
	graph.inclusions = maps.Clone(graph.inclusions)

	graph.inclusions[group] = slices.DeleteFunc(slices.Clone(graph.inclusions[group]), func(item inclusion) bool {
		return slices.Contains(members, item.Member)
	})

	return graph
}

// children lists what a group contains as a whole.
func (graph graph) children(id uuid.UUID) []uuid.UUID {
	children := slices.Clone(graph.residents[id])

	for _, item := range graph.inclusions[id] {
		if len(item.Environments) == 0 {
			children = append(children, item.Member)
		}
	}

	return children
}

// above lists the scope and everything that contains it.
func (graph graph) above(start uuid.UUID) []uuid.UUID {
	includers := map[uuid.UUID][]uuid.UUID{}

	for group, items := range graph.inclusions {
		for _, item := range items {
			if len(item.Environments) == 0 {
				includers[item.Member] = append(includers[item.Member], group)
			}
		}
	}

	return visit(start, func(id uuid.UUID) []uuid.UUID {
		if home := graph.homes[id]; home != uuid.Nil {
			return append(slices.Clone(includers[id]), home)
		}

		return includers[id]
	})
}

// visit follows the edges breadth first and returns each scope once, beginning with the first.
func visit(start uuid.UUID, next func(uuid.UUID) []uuid.UUID) []uuid.UUID {
	seen := map[uuid.UUID]bool{start: true}
	found := []uuid.UUID{start}

	for index := 0; index < len(found); index++ {
		for _, id := range next(found[index]) {
			if !seen[id] {
				seen[id] = true
				found = append(found, id)
			}
		}
	}

	return found
}

// path returns a shortest path from one scope to another that it contains, or nil.
func (graph graph) path(start uuid.UUID, goal uuid.UUID) []uuid.UUID {
	return findPath(graph.children, start, func(id uuid.UUID) bool { return id == goal })
}

// findPath searches breadth first, so the first path that it finds is a shortest one.
func findPath(next func(uuid.UUID) []uuid.UUID, start uuid.UUID, reached func(uuid.UUID) bool) []uuid.UUID {
	origins := map[uuid.UUID]uuid.UUID{start: uuid.Nil}

	for queue := []uuid.UUID{start}; len(queue) > 0; queue = queue[1:] {
		current := queue[0]

		if reached(current) {
			var path []uuid.UUID

			for id := current; id != uuid.Nil; id = origins[id] {
				path = append(path, id)
			}

			slices.Reverse(path)

			return path
		}

		for _, child := range next(current) {
			if _, visited := origins[child]; !visited {
				origins[child] = current
				queue = append(queue, child)
			}
		}
	}

	return nil
}

// units returns what a grant on the group reaches through inclusions, and where somebody would grant the same access
// directly. A rule can match an instance of any application, so its place is the workspace.
func (graph graph) units(group uuid.UUID, environment *uuid.UUID) map[unit]access.Place {
	living := map[uuid.UUID]bool{}
	found := map[unit]access.Place{}

	for _, id := range visit(group, func(id uuid.UUID) []uuid.UUID { return graph.residents[id] }) {
		living[id] = true
	}

	covered := func(chosen uuid.UUID) bool { return environment == nil || *environment == chosen }

	for _, id := range visit(group, graph.children) {
		if !living[id] {
			found[unit{id: id}] = access.Place{Scope: id, Environment: environment}
		}

		if graph.rules[id] > 0 {
			found[unit{id: id, rule: graph.rules[id]}] = access.Place{Environment: environment}
		}

		for _, item := range graph.inclusions[id] {
			for _, chosen := range item.Environments {
				if !living[item.Member] && covered(chosen) {
					found[unit{id: item.Member, environment: chosen}] = access.Place{Scope: item.Member, Environment: &chosen}
				}
			}
		}

		for _, item := range graph.instances[id] {
			if !living[item.Application] && covered(item.Environment) {
				found[unit{id: item.Instance}] = access.Place{Scope: item.Application, Environment: &item.Environment}
			}
		}
	}

	return found
}

// holding is what a grant or group mapping gives, and where.
type holding struct {
	Scope uuid.UUID

	Environment *uuid.UUID

	Authority []string

	Automatic bool
}

// findWidened returns the places where the change from one graph to the other extends a grant without approval, after
// checking that the caller may grant the same role at each of them. Moved is the scope that gets another home, if any.
func findWidened(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	before graph,
	after graph,
	changed uuid.UUID,
	moved *uuid.UUID,
) ([]access.Place, error) {
	const statement = `
		SELECT g.scope_id, g.environment_id, g.authority, g.included = 'automatic'
		FROM grants g LEFT JOIN tokens t ON t.id = g.token_id
		WHERE g.workspace_id = $1 AND g.scope_id = ANY ($2) AND t.revoked_at IS NULL
		UNION
		SELECT m.scope_id, m.environment_id, coalesce(r.permissions, ARRAY[m.role]), false
		FROM group_mappings m LEFT JOIN roles r ON r.id = m.role_id
		WHERE m.workspace_id = $1 AND m.scope_id = ANY ($2)`

	type demand struct {
		place access.Place

		authority []string
	}

	var demands []demand
	var places []access.Place

	// A grant above both homes reaches the same as before.
	gained := map[uuid.UUID]bool{}

	if moved != nil {
		for id := after.homes[*moved]; id != uuid.Nil; id = after.homes[id] {
			gained[id] = true
		}

		for id := before.homes[*moved]; id != uuid.Nil; id = before.homes[id] {
			delete(gained, id)
		}
	}

	holdings, err := collectRows(
		ctx, tx, pgx.RowToStructByPos[holding], statement, workspace, after.above(changed),
	)

	if err != nil {
		return nil, err
	}

	for _, item := range holdings {
		if gained[item.Scope] {
			place := access.Place{Scope: *moved, Environment: item.Environment}
			demands = append(demands, demand{place: place, authority: item.Authority})
		}

		if !item.Automatic {
			continue
		}

		reached := before.units(item.Scope, item.Environment)

		for unit, place := range after.units(item.Scope, item.Environment) {
			if _, known := reached[unit]; !known {
				demands = append(demands, demand{place: place, authority: item.Authority})
			}
		}
	}

	for _, item := range demands {
		if !slices.ContainsFunc(places, item.place.Equals) {
			places = append(places, item.place)
		}
	}

	warrants := access.Warrants{}

	if err := warrants.Prepare(ctx, tx, workspace, places); err != nil {
		return nil, err
	}

	for _, item := range demands {
		if warrants.Check(item.place, access.Expand(item.authority)) != nil {
			return nil, fault.New(
				403, "access_widened", "This would give people access that you may not grant. Ask somebody who manages "+
					"access to what you add, or to the whole workspace for a rule.",
			)
		}
	}

	return places, nil
}

// RefuseCycle refuses to give a scope a home that already belongs to it, directly or through other groups.
func RefuseCycle(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, scope uuid.UUID, home uuid.UUID) error {
	graph, err := loadGraph(ctx, tx, workspace)

	if err != nil {
		return err
	}

	if path := graph.path(scope, home); path != nil {
		return refuseCircle(ctx, tx, append(path, scope))
	}

	return nil
}

// AdmitMove refuses to give a scope another home when a group would then contain itself, or when that would extend
// somebody's access and the caller may not grant it. The caller has authorised the move and makes it in the same
// transaction, after which the database settles the access to included members by itself.
func AdmitMove(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, scope uuid.UUID, home uuid.UUID) error {
	const forget = "DELETE FROM scope_inclusions WHERE group_id = $1 AND member_id = $2"

	if err := access.LockGroups(ctx, tx, workspace); err != nil {
		return err
	}

	before, err := loadGraph(ctx, tx, workspace)

	if err != nil {
		return err
	}

	if path := before.path(scope, home); path != nil {
		return refuseCircle(ctx, tx, append(path, scope))
	}

	if _, err := findWidened(ctx, tx, workspace, before, before.move(scope, home), home, &scope); err != nil {
		return err
	}

	// What lives in a group is not included in it as well.
	if _, err := tx.Exec(ctx, forget, home, scope); err != nil {
		return fmt.Errorf("remove inclusion in the new home: %w", err)
	}

	return nil
}

// refuseCircle names the circle that a change would close. The path starts and ends with the same scope. A step that
// the caller cannot see has no name.
func refuseCircle(ctx context.Context, tx pgx.Tx, circle []uuid.UUID) error {
	statement := "SELECT s.id, s.name FROM scopes s WHERE s.id = ANY ($1) AND " + access.ScopedNameable(ctx, "s", 2)

	// A message with every step of a deep circle would be unreadable. The details have all of them.
	const most = 8

	type step struct {
		ID *uuid.UUID `json:"id"`

		Name string `json:"name"`
	}

	found, err := collectRows(ctx, tx, pgx.RowToStructByPos[step], statement, circle, access.Subject(ctx))

	if err != nil {
		return err
	}

	path := make([]step, len(circle))
	names := make([]string, len(circle))

	for index, id := range circle {
		path[index].Name = "something you cannot see"

		for _, item := range found {
			if *item.ID == id {
				path[index] = item
			}
		}

		names[index] = path[index].Name
	}

	if len(names) > most {
		names = slices.Concat(names[:most-2], []string{"…"}, names[len(names)-1:])
	}

	message := "This would make a group contain itself: " + strings.Join(names, " → ") + "."

	return fault.Conflict("scope_cycle", message).Detailed(map[string]any{"path": path})
}

// narrows reports whether every instance that the new rule matches was matched by the old one.
func narrows(older generated.GroupRule, newer generated.GroupRule) bool {
	labels := map[string]string{}

	if newer.Labels != nil {
		labels = *newer.Labels
	}

	if older.Labels != nil {
		for name, value := range *older.Labels {
			if found, exists := labels[name]; !exists || found != value {
				return false
			}
		}
	}

	return keeps(older.ApplicationIds, newer.ApplicationIds) && keeps(older.EnvironmentIds, newer.EnvironmentIds) &&
		keeps(older.Providers, newer.Providers)
}

// keeps reports whether the new list of a criterion allows nothing that the old one refused. An empty list allows
// everything.
func keeps[Value comparable](older *[]Value, newer *[]Value) bool {
	if older == nil || len(*older) == 0 {
		return true
	}

	if newer == nil || len(*newer) == 0 {
		return false
	}

	return !slices.ContainsFunc(*newer, func(value Value) bool { return !slices.Contains(*older, value) })
}
