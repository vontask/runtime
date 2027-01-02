package loop

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/governance"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/patch"
	"github.com/vontask/runtime/internal/protocol"
)

// frequentKeys is how many keys a diagnostic names.
const frequentKeys = 5

// position is where a page of targets ended.
type position struct {
	Application uuid.UUID `json:"a"`

	Environment uuid.UUID `json:"e"`
}

// listing is a target with what decides whether it is listed. Loop concerns it when policy covers it or something was
// observed there.
type listing struct {
	item generated.LoopTarget

	concerned bool

	rule rule
}

func (listing *listing) position() position {
	return position{Application: listing.item.ApplicationID, Environment: listing.item.EnvironmentID}
}

func (handler *Handler) ListLoopTargets(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListLoopTargetsParams,
) {
	ctx := r.Context()

	if err := access.Anywhere(ctx, handler.pool, workspace, access.ConfigRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	after, err := httpapi.Position[position](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := handler.requireGroup(ctx, workspace, params.GroupID); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	items := []generated.LoopTarget{}

	// Policy decides what is listed, and the query cannot tell. Pages are read until enough remains.
	err = handler.readStage(ctx, func(tx pgx.Tx) error {
		for len(items) <= limit {
			found, err := readTargets(ctx, tx, workspace, params, after, limit+1)

			if err != nil {
				return err
			}

			if err := handler.completeTargets(ctx, tx, workspace, found); err != nil {
				return err
			}

			for _, listed := range found {
				if listed.concerned {
					items = append(items, listed.item)
				}
			}

			if len(found) <= limit {
				return nil
			}

			after = new(found[len(found)-1].position())
		}

		return nil
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := httpapi.Paginate(items, limit, func(target generated.LoopTarget) position {
		return position{Application: target.ApplicationID, Environment: target.EnvironmentID}
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.LoopTargetPage{Items: items, NextCursor: next})
}

func readTargets(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	params generated.ListLoopTargetsParams,
	after *position,
	limit int,
) ([]*listing, error) {
	statement := `
		SELECT t.application_id, t.environment_id, l.application_id IS NOT NULL, l.suspended_at, l.suspension_code,
			l.suspension_missing, l.suspension_managed, l.suspension_instance_id, l.suspension_message,
			(SELECT max(c.latest_at) FROM loop_changes c
				WHERE c.application_id = t.application_id AND c.environment_id = t.environment_id)
		FROM targets t LEFT JOIN loop_targets l
			ON l.application_id = t.application_id AND l.environment_id = t.environment_id
		WHERE t.workspace_id = $1
			AND ($2::uuid IS NULL OR (t.application_id, t.environment_id) > ($2, $3::uuid))
			AND ($4::uuid IS NULL OR EXISTS (
				SELECT 1 FROM scopes s WHERE s.id = t.application_id AND $4 = ANY (s.lineage)))
			AND ($5::uuid IS NULL OR EXISTS (
				SELECT 1 FROM scopes s WHERE s.id = t.application_id AND $5 = ANY (s.lineage)
			) OR EXISTS (
				SELECT 1 FROM included_members($5) m WHERE m.application_id = t.application_id
					AND (m.environment_id IS NULL OR m.environment_id = t.environment_id)))
			AND ($6::uuid IS NULL OR t.environment_id = $6)
			AND ($7::boolean IS NULL OR (l.suspended_at IS NOT NULL) = $7)
			AND ` + access.ScopedClause(ctx, "t.application_id", "t.environment_id", 8) + `
		ORDER BY t.application_id, t.environment_id LIMIT $10`

	var application, environment *uuid.UUID

	if after != nil {
		application, environment = &after.Application, &after.Environment
	}

	rows, err := source.Query(
		ctx, statement, workspace, application, environment, params.ScopeID, params.GroupID, params.EnvironmentID,
		params.Suspended, access.Subject(ctx), access.Allowed(ctx, access.ConfigRead), limit,
	)

	if err != nil {
		return nil, fmt.Errorf("list Loop targets: %w", err)
	}

	found, err := pgx.CollectRows(rows, scanTarget)

	if err != nil {
		return nil, fmt.Errorf("list Loop targets: %w", err)
	}

	return found, nil
}

func scanTarget(row pgx.CollectableRow) (*listing, error) {
	var since *time.Time
	var code, message *string
	var missing, managed *int
	var instance *uuid.UUID

	found := &listing{}

	err := row.Scan(
		&found.item.ApplicationID, &found.item.EnvironmentID, &found.concerned, &since, &code, &missing, &managed,
		&instance, &message, &found.item.LatestAt,
	)

	if since != nil {
		found.item.Suspension = &generated.LoopSuspension{
			Since: *since, Code: generated.LoopSuspensionCode(*code), Missing: *missing, Managed: *managed,
			InstanceID: *instance, Message: *message,
		}
	}

	found.item.Counts = map[string]int{}
	found.item.Diagnostics = []generated.LoopDiagnostic{}

	return found, err
}

// completeTargets adds policy, counts, diagnostics, and the freshness of the agents.
func (handler *Handler) completeTargets(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	targets []*listing,
) error {
	if len(targets) == 0 {
		return nil
	}

	index := make(map[position]*listing, len(targets))
	places := make([]governance.LoopPlace, len(targets))
	applications := []uuid.UUID{}

	for order, listed := range targets {
		place := listed.position()

		index[place] = listed
		applications = appendNew(applications, place.Application)
		places[order] = governance.LoopPlace{Application: place.Application, Environment: place.Environment}
	}

	policies, err := handler.resolve(ctx, source, workspace, places)

	if err != nil {
		return err
	}

	for order, listed := range targets {
		listed.rule = overallRule(policies[places[order]])
		listed.concerned = listed.concerned || listed.rule.policy != nil

		listed.item.Mode = listed.rule.mode
		listed.item.Drift = listed.rule.drift
		listed.item.Apply = listed.rule.apply
	}

	if err := countStates(ctx, source, workspace, applications, index); err != nil {
		return err
	}

	if err := readAgents(ctx, source, workspace, applications, index); err != nil {
		return err
	}

	if err := nameFrequent(ctx, source, workspace, applications, index); err != nil {
		return err
	}

	for _, listed := range targets {
		slices.SortFunc(listed.item.Diagnostics, func(left, right generated.LoopDiagnostic) int {
			return cmp.Or(
				strings.Compare(left.InstanceID.String(), right.InstanceID.String()),
				strings.Compare(left.Code, right.Code), strings.Compare(deref(left.Path), deref(right.Path)),
			)
		})
	}

	return nil
}

func countStates(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	applications []uuid.UUID,
	index map[position]*listing,
) error {
	const statement = `
		SELECT c.application_id, c.environment_id, c.state, count(*) FROM loop_changes c
		WHERE c.workspace_id = $1 AND c.application_id = ANY ($2) AND c.current AND c.state = ANY ($3)
		GROUP BY 1, 2, 3`

	var place position
	var state string
	var number int

	rows, err := source.Query(ctx, statement, workspace, applications, openStates)

	if err != nil {
		return fmt.Errorf("count live changes: %w", err)
	}

	_, err = pgx.ForEachRow(rows, []any{&place.Application, &place.Environment, &state, &number}, func() error {
		if listed := index[place]; listed != nil {
			listed.item.Counts[state] = number
		}

		return nil
	})

	if err != nil {
		return fmt.Errorf("count live changes: %w", err)
	}

	return nil
}

func readAgents(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	applications []uuid.UUID,
	index map[position]*listing,
) error {
	// One agent reports for all of its instances with the same bundle, so the latest version that any of them was
	// reported with is the least that the agent holds.
	const statement = `
		SELECT i.application_id, i.environment_id, i.id, o.policy_version IS NOT NULL,
			coalesce(o.policy_version < max(o.policy_version) OVER (PARTITION BY i.agent_id), false),
			coalesce(extract(epoch FROM now() - o.received_at), 0)::bigint, coalesce(o.diagnostics, '[]')
		FROM instances i LEFT JOIN loop_instances o ON o.instance_id = i.id AND o.placement = i.placement
		WHERE i.workspace_id = $1 AND i.application_id = ANY ($2) AND i.removed_at IS NULL AND i.agent_id IS NOT NULL`

	rows, err := source.Query(ctx, statement, workspace, applications)

	if err != nil {
		return fmt.Errorf("read instances of Loop targets: %w", err)
	}

	defer rows.Close()

	for rows.Next() {
		var place position
		var instance uuid.UUID
		var reported, outdated bool
		var age int64
		var diagnostics []protocol.Diagnostic

		err := rows.Scan(
			&place.Application, &place.Environment, &instance, &reported, &outdated, &age, &diagnostics,
		)

		if err != nil {
			return fmt.Errorf("read instances of Loop targets: %w", err)
		}

		listed := index[place]

		if listed == nil {
			continue
		}

		listed.item.Instances++

		switch {
		case !reported:
			listed.item.Agents.Missing++
		case outdated || age > int64(listed.rule.freshness)*3600:
			listed.item.Agents.Stale++
		default:
			listed.item.Agents.Current++
		}

		for _, found := range diagnostics {
			listed.item.Diagnostics = append(listed.item.Diagnostics, generated.LoopDiagnostic{
				Code: found.Code, InstanceID: instance, Path: optional(found.Path), Message: found.Message,
			})
		}
	}

	if err := rows.Err(); err != nil {
		return fmt.Errorf("read instances of Loop targets: %w", err)
	}

	return nil
}

// nameFrequent says which keys of a slowed path change most, so that somebody can decide whether they are volatile.
func nameFrequent(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	applications []uuid.UUID,
	index map[position]*listing,
) error {
	const statement = `
		SELECT slow.application_id, slow.environment_id, slow.instance_id, slow.path,
			convert_to(recent.patch::text, 'UTF8')
		FROM (
			SELECT c.application_id, c.environment_id, c.path, min(c.instance_id::text)::uuid AS instance_id
			FROM loop_changes c
			WHERE c.workspace_id = $1 AND c.application_id = ANY ($2) AND c.current AND c.reason = 'slowed'
			GROUP BY 1, 2, 3 LIMIT 100
		) slow LEFT JOIN LATERAL (
			SELECT c.patch FROM loop_changes c
			WHERE c.application_id = slow.application_id AND c.environment_id = slow.environment_id
				AND c.path = slow.path AND c.patch IS NOT NULL AND c.origin_kind = 'unknown'
				AND c.received_at > now() - interval '1 day'
			ORDER BY c.id DESC LIMIT 50
		) recent ON true`

	type spot struct {
		position

		instance uuid.UUID

		path string
	}

	rows, err := source.Query(ctx, statement, workspace, applications)

	if err != nil {
		return fmt.Errorf("read frequent changes: %w", err)
	}

	defer rows.Close()

	frequent := map[spot]map[string]int{}

	for rows.Next() {
		var place spot
		var encoded []byte

		err := rows.Scan(&place.Application, &place.Environment, &place.instance, &place.path, &encoded)

		if err != nil {
			return fmt.Errorf("read frequent changes: %w", err)
		}

		if frequent[place] == nil {
			frequent[place] = map[string]int{}
		}

		// Text without keys leaves the list empty.
		parsed, err := patch.ParsePatch(encoded)

		if err != nil {
			continue
		}

		for _, operation := range parsed.Operations {
			if name := nameKey(operation.Path); name != "" {
				frequent[place][name]++
			}
		}
	}

	if err := rows.Err(); err != nil {
		return fmt.Errorf("read frequent changes: %w", err)
	}

	for place, keys := range frequent {
		listed := index[place.position]

		if listed == nil {
			continue
		}

		message := "This file changes often, so Runtime publishes its latest content only now and then."

		if len(keys) > 0 {
			message += " Keys that change most: " + strings.Join(rankKeys(keys), ", ") + "."
		}

		listed.item.Diagnostics = append(listed.item.Diagnostics, generated.LoopDiagnostic{
			Code: "churn", InstanceID: place.instance, Path: &place.path, Message: message,
		})
	}

	return nil
}

// nameKey writes the keys of a path. An item of a list is left out, because its selector holds values.
func nameKey(segments []patch.Segment) string {
	names := []string{}

	for _, segment := range segments {
		if segment.Match != nil {
			break
		}

		names = append(names, segment.Key)
	}

	return strings.Join(names, ".")
}

func rankKeys(keys map[string]int) []string {
	ranked := slices.SortedFunc(maps.Keys(keys), func(left string, right string) int {
		return cmp.Or(cmp.Compare(keys[right], keys[left]), strings.Compare(left, right))
	})

	ranked = ranked[:min(frequentKeys, len(ranked))]

	for index, name := range ranked {
		ranked[index] = fmt.Sprintf("%s (%d)", name, keys[name])
	}

	return ranked
}
