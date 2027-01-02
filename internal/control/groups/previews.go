package groups

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// errPreviewed undoes a change that was only made to see its effect.
var errPreviewed = errors.New("the change was only previewed")

// stateWhole marks an instance that receives the whole role, because it lives beneath the grant.
const stateWhole = "whole"

func (handler *Handler) PreviewGroupContents(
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

	// The preview shows what would wait. Whether the caller may approve it is decided when they do.
	body.Approved = nil

	var preview generated.GroupPreview

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		viewer, err := governGroup(ctx, tx, workspace, id)

		if err != nil {
			return err
		}

		graph, err := loadGraph(ctx, tx, workspace)

		if err != nil {
			return err
		}

		// The group itself cannot get another container here, so the same groups are affected before and after.
		groups := graph.above(id)
		before, err := captureState(ctx, tx, workspace, viewer, groups, nil)

		if err != nil {
			return err
		}

		if err := handler.changeContents(ctx, tx, workspace, id, body, true); err != nil {
			return err
		}

		after, err := captureState(ctx, tx, workspace, viewer, groups, nil)

		if err != nil {
			return err
		}

		preview, err = compareStates(ctx, tx, workspace, before, after)

		return cmp.Or(err, errPreviewed)
	})

	respondPreview(w, r, preview, err)
}

func respondPreview(w http.ResponseWriter, r *http.Request, preview generated.GroupPreview, err error) {
	if !errors.Is(err, errPreviewed) {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, preview)
}

// PreviewMoveAccess makes the move in the scope tree alone, which decides about access, and undoes it.
func (handler *Handler) PreviewMoveAccess(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.ScopeID,
	params generated.PreviewMoveAccessParams,
) {
	const relocate = `
		UPDATE scopes SET lineage = p.lineage || scopes.lineage[array_position(scopes.lineage, $1):],
			parent_id = CASE WHEN scopes.id = $1 THEN p.id ELSE scopes.parent_id END
		FROM scopes p WHERE p.id = $2 AND scopes.lineage @> ARRAY[$1::uuid]`

	ctx := r.Context()

	var preview generated.GroupPreview

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		viewer, home, err := governMove(ctx, tx, workspace, id, params.ParentID)

		if err != nil || home == params.ParentID {
			return cmp.Or(err, errPreviewed)
		}

		graph, err := loadGraph(ctx, tx, workspace)

		if err != nil {
			return err
		}

		groups := slices.Concat(graph.above(home), graph.above(params.ParentID))
		before, err := captureState(ctx, tx, workspace, viewer, groups, &id)

		if err != nil {
			return err
		}

		if err := AdmitMove(ctx, tx, workspace, id, params.ParentID); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, relocate, id, params.ParentID); err != nil {
			if database.Constraint(err) != "" {
				return fault.Conflict("slug_taken", "Something in that group already has this slug.")
			}

			return fmt.Errorf("preview move: %w", err)
		}

		after, err := captureState(ctx, tx, workspace, viewer, groups, &id)

		if err != nil {
			return err
		}

		preview, err = compareStates(ctx, tx, workspace, before, after)

		return cmp.Or(err, errPreviewed)
	})

	if preview.Groups == nil {
		preview = generated.GroupPreview{Groups: []generated.GroupDifference{}, Grants: []generated.GrantDifference{}}
	}

	respondPreview(w, r, preview, err)
}

// governMove requires what the move itself does, and returns the present home.
func governMove(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	parent uuid.UUID,
) (viewer, uuid.UUID, error) {
	if err := access.LockGroups(ctx, tx, workspace); err != nil {
		return viewer{}, uuid.Nil, err
	}

	viewer, err := identifyViewer(ctx, tx, workspace)

	if err != nil {
		return viewer, uuid.Nil, err
	}

	scope, err := findScope(ctx, tx, workspace, viewer, id)

	if err != nil {
		return viewer, uuid.Nil, err
	}

	if scope.Kind == generated.ScopeKindRoot {
		return viewer, uuid.Nil, fault.Conflict("root_scope", "The workspace cannot be renamed or moved.")
	}

	target, err := findScope(ctx, tx, workspace, viewer, parent)

	if err != nil {
		return viewer, uuid.Nil, err
	}

	if target.Kind == generated.ScopeKindApplication {
		return viewer, uuid.Nil, fault.Unprocessable("invalid_parent", "An application cannot contain other groups or applications.")
	}

	var home uuid.UUID

	if err := tx.QueryRow(ctx, "SELECT parent_id FROM scopes WHERE id = $1", id).Scan(&home); err != nil {
		return viewer, uuid.Nil, fmt.Errorf("read home: %w", err)
	}

	for _, place := range []uuid.UUID{id, home, parent} {
		request := access.Request{Workspace: workspace, Permission: access.ScopeManage, Scope: place}

		if err := access.Require(ctx, tx, request); err != nil {
			return viewer, home, err
		}
	}

	return viewer, home, nil
}

// pair is an instance within a group or a grant.
type pair struct {
	Holder uuid.UUID

	Instance uuid.UUID
}

// state is what a preview compares: the instances of the groups concerned, and the grants on them.
type state struct {
	names map[uuid.UUID]generated.ScopeReference

	// members holds the readableClause(ctx) instances of each visible group. Hidden ones are only noted.
	members map[pair]generated.InstanceSummary

	hidden map[pair]bool

	// coverage maps each instance that a grant reaches to how it does.
	coverage map[pair]string
}

func captureState(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	viewer viewer,
	groups []uuid.UUID,
	moved *uuid.UUID,
) (state, error) {
	names := "SELECT " + referenceColumns + ` FROM scopes s
		WHERE s.workspace_id = $1 AND $3::text[] IS NOT NULL AND s.id = ANY ($4) AND ` + nameableClause(ctx)

	// Nothing can join or leave the root, which contains everything.
	members := `
		WITH RECURSIVE below (root, id) AS (
			SELECT id, id FROM scopes WHERE id = ANY ($4) AND kind <> 'root'
			UNION SELECT b.root, e.child_id FROM below b JOIN group_edges e ON e.parent_id = b.id
		)
		SELECT DISTINCT b.root, i.id, i.name, i.application_id, i.environment_id, ` + readableClause(ctx) + `
		FROM below b JOIN group_matches m ON m.group_id = b.id JOIN instances i ON i.id = m.instance_id
		WHERE i.workspace_id = $1`

	const coverage = `
		SELECT x.grant_id, x.instance_id, x.state FROM grants g JOIN instance_access x ON x.grant_id = g.id
		WHERE g.scope_id = ANY ($1)
		UNION ALL
		SELECT g.id, i.id, 'whole' FROM scopes s JOIN instances i ON i.application_id = s.id AND i.removed_at IS NULL
		JOIN grants g ON g.scope_id = ANY (s.lineage) AND g.scope_id = ANY ($1)
			AND (g.environment_id IS NULL OR g.environment_id = i.environment_id)
		WHERE s.lineage @> ARRAY[$2::uuid]`

	found := state{
		names:    map[uuid.UUID]generated.ScopeReference{},
		members:  map[pair]generated.InstanceSummary{},
		hidden:   map[pair]bool{},
		coverage: map[pair]string{},
	}

	scopes, err := collectRows(ctx, tx, scanReference, names, viewer.arguments(workspace, groups)...)

	if err != nil {
		return state{}, err
	}

	for _, scope := range scopes {
		found.names[scope.ID] = scope
	}

	_, err = collectRows(ctx, tx, func(row pgx.CollectableRow) (key pair, err error) {
		var item generated.InstanceSummary
		var seen bool

		err = row.Scan(&key.Holder, &key.Instance, &item.Name, &item.ApplicationID, &item.EnvironmentID, &seen)

		if _, visible := found.names[key.Holder]; seen && visible {
			item.InstanceID = key.Instance
			found.members[key] = item
		} else {
			found.hidden[key] = true
		}

		return key, err
	}, members, viewer.arguments(workspace, groups)...)

	if err != nil {
		return state{}, err
	}

	_, err = collectRows(ctx, tx, func(row pgx.CollectableRow) (key pair, err error) {
		var how string

		err = row.Scan(&key.Holder, &key.Instance, &how)
		found.coverage[key] = how

		return key, err
	}, coverage, groups, moved)

	return found, err
}

func compareStates(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	before state,
	after state,
) (generated.GroupPreview, error) {
	preview := generated.GroupPreview{Groups: []generated.GroupDifference{}, Grants: []generated.GrantDifference{}}
	changes := map[uuid.UUID]*generated.GroupDifference{}

	change := func(group uuid.UUID) *generated.GroupDifference {
		if changes[group] == nil {
			changes[group] = &generated.GroupDifference{
				Group: before.names[group], Joining: []generated.InstanceSummary{}, Leaving: []generated.InstanceSummary{},
			}
		}

		return changes[group]
	}

	for key, item := range after.members {
		if _, stays := before.members[key]; !stays {
			difference := change(key.Holder)
			difference.Joining = append(difference.Joining, item)
		}
	}

	for key, item := range before.members {
		if _, stays := after.members[key]; !stays {
			difference := change(key.Holder)
			difference.Leaving = append(difference.Leaving, item)
		}
	}

	for key := range after.hidden {
		preview.Incomplete = preview.Incomplete || !before.hidden[key]
	}

	for key := range before.hidden {
		preview.Incomplete = preview.Incomplete || !after.hidden[key]
	}

	for _, difference := range changes {
		slices.SortFunc(difference.Joining, compareInstances)
		slices.SortFunc(difference.Leaving, compareInstances)

		preview.Groups = append(preview.Groups, *difference)
	}

	slices.SortFunc(preview.Groups, func(first generated.GroupDifference, second generated.GroupDifference) int {
		return cmp.Or(
			strings.Compare(first.Group.Path, second.Group.Path),
			strings.Compare(first.Group.ID.String(), second.Group.ID.String()),
		)
	})

	return preview, compareGrants(ctx, tx, workspace, before, after, &preview)
}

func compareInstances(first generated.InstanceSummary, second generated.InstanceSummary) int {
	return cmp.Or(
		strings.Compare(first.Name, second.Name), strings.Compare(first.InstanceID.String(), second.InstanceID.String()),
	)
}

func compareGrants(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	before state,
	after state,
	preview *generated.GroupPreview,
) error {
	statement := `
		SELECT g.id, ` + referenceColumns + `, g.included, g.role, c.name, g.subject_id,
			CASE WHEN g.user_id IS NULL THEN 'token' ELSE 'user' END, coalesce(u.name, t.name)
		FROM grants g JOIN scopes s ON s.id = g.scope_id
		LEFT JOIN users u ON u.id = g.user_id LEFT JOIN tokens t ON t.id = g.token_id
		LEFT JOIN roles c ON c.id = g.role_id
		WHERE g.workspace_id = $1 AND g.id = ANY ($4) AND ` + access.ScopedClause(ctx, "g.scope_id", "g.environment_id", 2) + `
		ORDER BY 5, g.id`

	differences := map[uuid.UUID]*generated.GrantDifference{}

	difference := func(grant uuid.UUID) *generated.GrantDifference {
		if differences[grant] == nil {
			differences[grant] = &generated.GrantDifference{}
		}

		return differences[grant]
	}

	open := func(how string) bool { return how == stateWhole || how == "approved" }

	for key, how := range after.coverage {
		if before.coverage[key] == how {
			continue
		}

		switch how {
		case stateWhole:
			difference(key.Holder).Whole++
		case "approved":
			difference(key.Holder).Approved++
		case "waiting":
			difference(key.Holder).Waiting++
		}
	}

	for key, how := range before.coverage {
		if open(how) && !open(after.coverage[key]) {
			difference(key.Holder).Ending++
		}
	}

	identifiers := make([]uuid.UUID, 0, len(differences))

	for id := range differences {
		identifiers = append(identifiers, id)
	}

	found, err := collectRows(ctx, tx, func(row pgx.CollectableRow) (item generated.GrantDifference, err error) {
		scope := &item.Scope

		err = row.Scan(
			&item.GrantID, &scope.ID, &scope.Kind, &scope.Name, &scope.Path, &item.Included, &item.Role, &item.RoleName,
			&item.Subject.ID, &item.Subject.Kind, &item.Subject.Name,
		)

		if counted := differences[item.GrantID]; counted != nil {
			item.Whole = counted.Whole
			item.Approved = counted.Approved
			item.Waiting = counted.Waiting
			item.Ending = counted.Ending
		}

		return item, err
	}, statement, workspace, access.Subject(ctx), access.Allowed(ctx, access.AccessManage), identifiers)

	preview.Grants = append(preview.Grants, found...)
	preview.HiddenGrants = len(identifiers) - len(found)

	return err
}
