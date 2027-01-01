package membership

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// listedMost is how many instances a request for access lists.
const listedMost = 1000

const stateWaiting = "waiting"

// offered holds every included member of a grant, a, that is not approved. Whole marks an application, which stands
// for its later instances. Chosen is the environment it was limited to.
const offered = `(
	SELECT a.workspace_id, a.grant_id, a.request_id, a.state, a.requested_at, false AS whole, i.id, i.name,
		i.application_id, i.environment_id, NULL::uuid AS chosen, g.scope_id, g.subject_id
	FROM instance_access a JOIN instances i ON i.id = a.instance_id JOIN grants g ON g.id = a.grant_id
	LEFT JOIN tokens t ON t.id = g.token_id WHERE t.revoked_at IS NULL AND a.request_id IS NOT NULL
	UNION ALL
	SELECT a.workspace_id, a.grant_id, a.request_id, a.state, a.requested_at, true, s.id, s.name, s.id,
		coalesce(a.environment_id, g.environment_id), a.environment_id, g.scope_id, g.subject_id
	FROM application_access a JOIN scopes s ON s.id = a.application_id JOIN grants g ON g.id = a.grant_id
	LEFT JOIN tokens t ON t.id = g.token_id WHERE t.revoked_at IS NULL AND a.request_id IS NOT NULL
) a`

// member is an included instance, or an application whose later instances a grant would cover.
type member struct {
	id uuid.UUID

	whole bool

	place access.Place
}

// choice is what somebody decides about in one request.
type choice struct {
	request uuid.UUID

	grant holding

	members []member
}

// holding is a grant on a group.
type holding struct {
	ID uuid.UUID

	Subject uuid.UUID

	Scope uuid.UUID

	Environment *uuid.UUID

	Role generated.Role

	RoleID *uuid.UUID

	Included generated.IncludedAccess

	Mapped bool

	Authority []string
}

// describe names the grant in what an approval covers and in the audit log.
func (holding holding) describe() map[string]any {
	details := map[string]any{
		"subjectId": holding.Subject, "role": holding.Role, "scopeId": holding.Scope, "included": holding.Included,
	}

	if holding.RoleID != nil {
		details["roleId"] = holding.RoleID
		details["permissions"] = holding.Authority
	}

	return details
}

// selection says which members somebody named.
type selection struct {
	applications map[uuid.UUID]bool

	instances map[uuid.UUID]bool
}

func choose(applications *[]uuid.UUID, instances *[]uuid.UUID) selection {
	index := func(list *[]uuid.UUID) map[uuid.UUID]bool {
		found := map[uuid.UUID]bool{}

		if list != nil {
			for _, id := range *list {
				found[id] = true
			}
		}

		return found
	}

	return selection{applications: index(applications), instances: index(instances)}
}

// includes reports whether the member was named itself or belongs to a named application.
func (selection selection) includes(member member) bool {
	return selection.applications[member.place.Scope] || !member.whole && selection.instances[member.id]
}

// pick returns the named members, and false when one of the names is not among them.
func (selection selection) pick(members []member) ([]member, bool) {
	var picked []member

	missing := maps.Clone(selection.instances)
	applications := maps.Clone(selection.applications)

	for _, member := range members {
		if selection.includes(member) {
			picked = append(picked, member)
		}

		if member.whole {
			delete(applications, member.id)
		} else {
			delete(missing, member.id)
		}
	}

	return picked, len(missing)+len(applications) == 0
}

// findPresent returns what a group contains without being its home, as a grant for one environment would cover it.
func findPresent(
	ctx context.Context,
	tx pgx.Tx,
	group uuid.UUID,
	environment *uuid.UUID,
) ([]member, error) {
	const statement = `
		SELECT coalesce(instance_id, application_id), instance_id IS NULL, application_id, coalesce(environment_id, $2)
		FROM included_members($1) WHERE $2::uuid IS NULL OR environment_id IS NULL OR environment_id = $2 ORDER BY 2, 1, 4`

	return query(ctx, tx, scanMember, statement, group, environment)
}

func scanMember(row pgx.CollectableRow) (found member, err error) {
	err = row.Scan(&found.id, &found.whole, &found.place.Scope, &found.place.Environment)

	return found, err
}

// findChoices returns unapproved members by a condition on offered, whose parameters start at $2, in a stable order.
// A grant has one choice for each request.
func findChoices(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	condition string,
	arguments ...any,
) ([]choice, error) {
	statement := `
		SELECT a.grant_id, a.request_id, a.id, a.whole, a.application_id, a.environment_id FROM ` + offered + `
		WHERE a.workspace_id = $1 AND ` + condition + ` ORDER BY a.request_id, a.whole DESC, a.id, a.environment_id`

	var choices []choice
	var identifiers []uuid.UUID

	_, err := query(ctx, tx, func(row pgx.CollectableRow) (found member, err error) {
		var grant, request uuid.UUID

		err = row.Scan(&grant, &request, &found.id, &found.whole, &found.place.Scope, &found.place.Environment)

		if last := len(choices) - 1; last < 0 || choices[last].request != request {
			choices = append(choices, choice{request: request})
			identifiers = append(identifiers, grant)
		}

		last := &choices[len(choices)-1]
		last.members = append(last.members, found)

		return found, err
	}, statement, append([]any{workspace}, arguments...)...)

	if err != nil || len(choices) == 0 {
		return nil, err
	}

	grants, err := readHoldings(ctx, tx, workspace, identifiers)

	if err != nil {
		return nil, err
	}

	for index := range choices {
		choices[index].grant = grants[identifiers[index]]
	}

	return choices, nil
}

func readHoldings(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	identifiers []uuid.UUID,
) (map[uuid.UUID]holding, error) {
	const statement = `
		SELECT id, subject_id, scope_id, environment_id, role, role_id, included, mapping_id IS NOT NULL, authority
		FROM grants WHERE workspace_id = $1 AND id = ANY ($2) FOR SHARE`

	found, err := query(ctx, tx, pgx.RowToStructByPos[holding], statement, workspace, identifiers)

	if err != nil {
		return nil, err
	}

	grants := make(map[uuid.UUID]holding, len(found))

	for _, grant := range found {
		grants[grant.ID] = grant
	}

	return grants, nil
}

func query[Item any](
	ctx context.Context,
	source database.Source,
	scan pgx.RowToFunc[Item],
	statement string,
	arguments ...any,
) ([]Item, error) {
	rows, err := source.Query(ctx, statement, arguments...)

	if err != nil {
		return nil, fmt.Errorf("read access to instances: %w", err)
	}

	items, err := pgx.CollectRows(rows, scan)

	if err != nil {
		return nil, fmt.Errorf("read access to instances: %w", err)
	}

	return items, nil
}

// listPlaces names each application and environment once, in the order of the members.
func listPlaces(members []member) []access.Place {
	type spot struct {
		scope, environment uuid.UUID
	}

	seen := map[spot]bool{}

	var places []access.Place

	for _, member := range members {
		key := spot{scope: member.place.Scope}

		if member.place.Environment != nil {
			key.environment = *member.place.Environment
		}

		if !seen[key] {
			seen[key] = true
			places = append(places, member.place)
		}
	}

	return places
}

// identify lists the instances or the applications among the members.
func identify(members []member, whole bool) []uuid.UUID {
	identifiers := []uuid.UUID{}

	for _, member := range members {
		if member.whole == whole {
			identifiers = append(identifiers, member.id)
		}
	}

	slices.SortFunc(identifiers, func(first uuid.UUID, second uuid.UUID) int {
		return slices.Compare(first[:], second[:])
	})

	return slices.Compact(identifiers)
}

// warrant fails unless the caller may grant the permissions on every member.
func warrant(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	warrants access.Warrants,
	members []member,
	permissions []access.Permission,
) error {
	places := listPlaces(members)

	if err := warrants.Prepare(ctx, tx, workspace, places); err != nil {
		return err
	}

	for _, place := range places {
		if err := conceal(warrants.Check(place, permissions), "instance"); err != nil {
			return err
		}
	}

	return nil
}

// Joining is what a change to a group or an instance brought within reach of grants.
type Joining struct {
	// Change describes it for the gate, which is asked once. Its places are those where the change itself widens access.
	Change access.Change

	// Approved names members that the author approves in the same request.
	Approved *generated.MemberChoice

	// Strict refuses the change when a policy asks for an approval. Otherwise the members wait for it.
	Strict bool
}

// SettleJoined decides about the members that the transaction in progress brought within reach of a grant. An
// automatic grant covers those on which the caller may give the same access, and the others wait. Under any other
// grant only the named members are covered, and naming one that the caller may not give access to fails. LockGroups
// must be held.
func (handler *Handler) SettleJoined(ctx context.Context, tx pgx.Tx, joining Joining) error {
	workspace := joining.Change.Workspace

	// A row that this transaction created carries the time at which the transaction began.
	joined, err := findChoices(ctx, tx, workspace, "a.state = 'waiting' AND a.requested_at = now()")

	if err != nil {
		return err
	}

	var named selection

	if joining.Approved != nil {
		named = choose(joining.Approved.ApplicationIds, joining.Approved.InstanceIds)
	}

	var everyone []member

	for _, item := range joined {
		everyone = append(everyone, item.members...)
	}

	if _, complete := named.pick(everyone); !complete {
		return fault.Conflict("members_changed", "A member that you approve is not new here. Read the preview again.")
	}

	warrants := access.Warrants{}

	if err := warrants.Prepare(ctx, tx, workspace, listPlaces(everyone)); err != nil {
		return err
	}

	covered := make([]choice, 0, len(joined))

	for _, item := range joined {
		permissions := access.Expand(item.grant.Authority)

		item.members = slices.DeleteFunc(item.members, func(member member) bool {
			automatic := item.grant.Included == generated.IncludedAutomatic &&
				warrants.Check(member.place, permissions) == nil

			return !automatic && !named.includes(member)
		})

		if len(item.members) > 0 {
			covered = append(covered, item)
		}
	}

	if len(covered)+len(joining.Change.Places) == 0 {
		return nil
	}

	err = handler.approve(ctx, tx, covered, warrants, joining.Change)

	var failure *fault.Error

	if !joining.Strict && joining.Approved == nil && errors.As(err, &failure) && failure.Code == "approval_required" {
		return nil
	}

	return err
}

// approve checks that the caller could grant the same access on every member, asks the gate once, and gives it.
func (handler *Handler) approve(
	ctx context.Context,
	tx pgx.Tx,
	choices []choice,
	warrants access.Warrants,
	change access.Change,
) error {
	var everyone []member

	descriptions := make([]map[string]any, len(choices))

	for index, item := range choices {
		err := warrant(ctx, tx, change.Workspace, warrants, item.members, access.Expand(item.grant.Authority))

		if err != nil {
			return err
		}

		everyone = append(everyone, item.members...)
		descriptions[index] = item.describe()
		descriptions[index]["grantId"] = item.grant.ID
	}

	change.Places = append(slices.Clone(change.Places), listPlaces(everyone)...)
	change.Content = maps.Clone(change.Content)

	if change.Content == nil {
		change.Content = map[string]any{}
	}

	change.Content["approvals"] = descriptions

	if err := handler.gate.AdmitChange(ctx, tx, change); err != nil {
		return err
	}

	for _, item := range choices {
		if err := markApproved(ctx, tx, item.grant.ID, item.members); err != nil {
			return err
		}

		if err := recordDecision(ctx, tx, change.Workspace, "instance_access.approved", item); err != nil {
			return err
		}
	}

	return nil
}

func (choice choice) describe() map[string]any {
	details := choice.grant.describe()
	details["instanceIds"] = identify(choice.members, false)
	details["applicationIds"] = identify(choice.members, true)

	return details
}

func recordDecision(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, action string, choice choice) error {
	details := choice.describe()
	details["requestId"] = choice.request

	return audit.Write(ctx, tx, audit.Record{
		Workspace: workspace, Action: action, Kind: "grant", Resource: choice.grant.ID, Scope: choice.grant.Scope,
		Environment: choice.grant.Environment, Details: details,
	})
}

// markApproved covers the members, and with an application every instance of it that the grant can reach.
func markApproved(ctx context.Context, tx pgx.Tx, grant uuid.UUID, members []member) error {
	const whole = `
		UPDATE application_access SET state = 'approved', request_id = NULL
		WHERE grant_id = $1 AND application_id = ANY ($2) AND state <> 'approved'`

	const single = `
		UPDATE instance_access a SET state = 'approved', request_id = NULL FROM instances i
		WHERE a.grant_id = $1 AND i.id = a.instance_id AND a.state <> 'approved' AND (i.id = ANY ($2) OR EXISTS (
			SELECT 1 FROM application_access w WHERE w.grant_id = $1 AND w.application_id = i.application_id
				AND w.state = 'approved' AND (w.environment_id IS NULL OR w.environment_id = i.environment_id)
		))`

	if _, err := tx.Exec(ctx, whole, grant, identify(members, true)); err != nil {
		return fmt.Errorf("approve applications: %w", err)
	}

	if _, err := tx.Exec(ctx, single, grant, identify(members, false)); err != nil {
		return fmt.Errorf("approve instances: %w", err)
	}

	return nil
}

func (handler *Handler) ListInstanceAccessRequests(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListInstanceAccessRequestsParams,
) {
	ctx := r.Context()

	statement := `
		SELECT a.request_id, a.grant_id, a.state, min(a.requested_at), count(*) FILTER (WHERE NOT a.whole)
		FROM ` + offered + `
		WHERE a.workspace_id = $1 AND ` + managed(ctx) + ` AND ($5::uuid IS NULL OR a.request_id > $5)
			AND ($6::uuid IS NULL OR a.scope_id = $6) AND ($7::uuid IS NULL OR NOT a.whole AND a.id = $7)
			AND ($8::uuid IS NULL OR a.grant_id = $8) AND ($9::uuid IS NULL OR a.subject_id = $9) AND a.state = $10
		GROUP BY a.request_id, a.grant_id, a.state ORDER BY a.request_id LIMIT $11`
	state := generated.RequestWaiting

	if params.State != nil {
		state = *params.State
	}

	everything, err := supervise(ctx, handler.pool, workspace)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	after, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	caller := access.Subject(ctx)
	roles := access.Allowed(ctx, access.AccessManage)

	scan := func(row pgx.CollectableRow) (item generated.InstanceAccessRequest, err error) {
		err = row.Scan(&item.ID, &item.Grant.ID, &item.State, &item.RequestedAt, &item.Count)

		return item, err
	}

	requests, err := query(
		ctx, handler.pool, scan, statement, workspace, everything, caller, roles, after, params.GroupID,
		params.InstanceID, params.GrantID, params.SubjectID, state, limit+1,
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := httpapi.Paginate(requests, limit, func(item generated.InstanceAccessRequest) uuid.UUID {
		return item.ID
	})

	if err == nil {
		err = handler.completeRequests(ctx, workspace, everything, state, items)
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.InstanceAccessRequestPage{Items: items, NextCursor: next})
}

// completeRequests adds the grant and the members to each request, with a fixed number of queries.
func (handler *Handler) completeRequests(
	ctx context.Context,
	workspace uuid.UUID,
	everything bool,
	state generated.AccessRequestState,
	requests []generated.InstanceAccessRequest,
) error {
	single := `
		SELECT w.id, n.id, n.name, n.application_id, n.environment_id
		FROM unnest($5::uuid[]) AS w (id) CROSS JOIN LATERAL (
			SELECT a.id, a.name, a.application_id, a.environment_id FROM ` + offered + `
			WHERE a.workspace_id = $1 AND a.request_id = w.id AND a.state = $6 AND NOT a.whole AND ` + managed(ctx) + `
			ORDER BY a.name, a.id LIMIT $7
		) n`

	whole := `
		SELECT a.request_id, a.id, a.name, scope_path(s.lineage), array_remove(array_agg(a.chosen), NULL)
		FROM ` + offered + ` JOIN scopes s ON s.id = a.id
		WHERE a.workspace_id = $1 AND a.request_id = ANY ($5) AND a.state = $6 AND a.whole AND ` + managed(ctx) + `
		GROUP BY a.request_id, a.id, a.name, s.lineage ORDER BY a.name, a.id`

	grants := make([]uuid.UUID, len(requests))
	identifiers := make([]uuid.UUID, len(requests))
	places := make(map[uuid.UUID]*generated.InstanceAccessRequest, len(requests))

	for index := range requests {
		request := &requests[index]
		request.Instances = []generated.InstanceSummary{}
		request.Applications = []generated.ApplicationSummary{}
		grants[index] = request.Grant.ID
		identifiers[index] = request.ID
		places[request.ID] = request
	}

	found, err := readGrants(ctx, handler.pool, "g.workspace_id = $1 AND g.id = ANY ($2)", len(grants), workspace, grants)

	if err != nil {
		return err
	}

	named := make(map[uuid.UUID]generated.Grant, len(found))

	for _, grant := range found {
		named[grant.ID] = grant
	}

	for index := range requests {
		requests[index].Grant = named[requests[index].Grant.ID]
	}

	arguments := []any{
		workspace, everything, access.Subject(ctx), access.Allowed(ctx, access.AccessManage), identifiers, state,
	}

	_, err = query(ctx, handler.pool, func(row pgx.CollectableRow) (id uuid.UUID, err error) {
		var item generated.InstanceSummary

		err = row.Scan(&id, &item.InstanceID, &item.Name, &item.ApplicationID, &item.EnvironmentID)

		if request := places[id]; request != nil {
			request.Instances = append(request.Instances, item)
		}

		return id, err
	}, single, append(slices.Clone(arguments), listedMost)...)

	if err != nil {
		return err
	}

	_, err = query(ctx, handler.pool, func(row pgx.CollectableRow) (id uuid.UUID, err error) {
		var item generated.ApplicationSummary
		var chosen []uuid.UUID

		err = row.Scan(&id, &item.ApplicationID, &item.Name, &item.Path, &chosen)

		if len(chosen) > 0 {
			item.EnvironmentIds = &chosen
		}

		if request := places[id]; request != nil {
			request.Applications = append(request.Applications, item)
		}

		return id, err
	}, whole, arguments...)

	return err
}

func (handler *Handler) ApproveInstanceAccess(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
) {
	handler.respondDecision(w, r, workspace, handler.ApproveRequests)
}

func (handler *Handler) RejectInstanceAccess(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
) {
	handler.respondDecision(w, r, workspace, handler.rejectRequests)
}

func (handler *Handler) respondDecision(
	w http.ResponseWriter,
	r *http.Request,
	workspace uuid.UUID,
	decide func(context.Context, pgx.Tx, uuid.UUID, generated.InstanceAccessChoice) (int, error),
) {
	ctx := r.Context()

	var body generated.InstanceAccessChoice

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var result generated.InstanceAccessResult

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		result.Changed, err = decide(ctx, tx, workspace, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, result)
}

// ApproveRequests gives access to exactly the chosen members, as the context's principal, and returns how many there
// were. A rejected member can be approved by name.
func (handler *Handler) ApproveRequests(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.InstanceAccessChoice,
) (int, error) {
	choices, err := selectChoices(ctx, tx, workspace, body, true)

	if err != nil {
		return 0, err
	}

	err = handler.approve(ctx, tx, choices, access.Warrants{}, access.Change{
		Workspace: workspace, Action: "instance_access.approve",
	})

	return countMembers(choices), err
}

func (handler *Handler) rejectRequests(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.InstanceAccessChoice,
) (int, error) {
	const whole = `
		UPDATE application_access SET state = 'rejected'
		WHERE grant_id = $1 AND application_id = ANY ($2) AND state = 'waiting'`

	const single = `
		UPDATE instance_access SET state = 'rejected'
		WHERE grant_id = $1 AND instance_id = ANY ($2) AND state = 'waiting'`

	choices, err := selectChoices(ctx, tx, workspace, body, false)

	if err != nil {
		return 0, err
	}

	warrants := access.Warrants{}

	for _, item := range choices {
		if err := warrant(ctx, tx, workspace, warrants, item.members, nil); err != nil {
			return 0, err
		}

		if _, err := tx.Exec(ctx, whole, item.grant.ID, identify(item.members, true)); err != nil {
			return 0, fmt.Errorf("reject applications: %w", err)
		}

		if _, err := tx.Exec(ctx, single, item.grant.ID, identify(item.members, false)); err != nil {
			return 0, fmt.Errorf("reject instances: %w", err)
		}

		if err := recordDecision(ctx, tx, workspace, "instance_access.rejected", item); err != nil {
			return 0, err
		}
	}

	return countMembers(choices), nil
}

func countMembers(choices []choice) int {
	total := 0

	for _, item := range choices {
		total += len(item.members)
	}

	return total
}

// selectChoices finds what the caller decides about. A filter takes only what waits and what the caller could have
// seen, so nothing that has arrived since is decided unread.
func selectChoices(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.InstanceAccessChoice,
	rejected bool,
) ([]choice, error) {
	changed := fault.Conflict("request_changed", "A member no longer waits here. Read the requests again.")

	if err := access.LockGroups(ctx, tx, workspace); err != nil {
		return nil, err
	}

	everything, err := supervise(ctx, tx, workspace)

	if err != nil {
		return nil, err
	}

	if (body.Items == nil) == (body.Filter == nil) {
		return nil, fault.Invalid("Send either items or a filter.")
	}

	if body.Filter != nil {
		return filterChoices(ctx, tx, workspace, everything, *body.Filter)
	}

	states := []string{stateWaiting}

	if rejected {
		states = append(states, "rejected")
	}

	wanted := make(map[uuid.UUID]generated.InstanceAccessItem, len(*body.Items))
	requests := make([]uuid.UUID, 0, len(*body.Items))

	for _, item := range *body.Items {
		if _, twice := wanted[item.RequestID]; twice {
			return nil, fault.Invalid("Name each request once.")
		}

		wanted[item.RequestID] = item
		requests = append(requests, item.RequestID)
	}

	choices, err := findChoices(ctx, tx, workspace, "a.request_id = ANY ($2) AND a.state = ANY ($3)", requests, states)

	if err != nil {
		return nil, err
	}

	if len(choices) != len(requests) {
		return nil, changed
	}

	for index := range choices {
		item := wanted[choices[index].request]

		if item.ApplicationIds == nil && item.InstanceIds == nil {
			continue
		}

		picked, complete := choose(item.ApplicationIds, item.InstanceIds).pick(choices[index].members)

		if !complete || len(picked) == 0 {
			return nil, changed
		}

		choices[index].members = picked
	}

	return choices, nil
}

func filterChoices(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	everything bool,
	filter generated.InstanceAccessFilter,
) ([]choice, error) {
	condition := managed(ctx) + ` AND a.state = 'waiting' AND a.requested_at <= $5
		AND ($6::uuid IS NULL OR a.scope_id = $6) AND ($7::uuid IS NULL OR NOT a.whole AND a.id = $7)
		AND ($8::uuid IS NULL OR a.grant_id = $8) AND ($9::uuid IS NULL OR a.subject_id = $9)`

	// Times lose their last digits on the way through a client.
	latest := filter.RequestedBefore.Add(time.Millisecond)

	choices, err := findChoices(
		ctx, tx, workspace, condition, everything, access.Subject(ctx), access.Allowed(ctx, access.AccessManage), latest,
		filter.GroupID, filter.InstanceID, filter.GrantID, filter.SubjectID,
	)

	if err == nil && len(choices) == 0 {
		return nil, fault.Conflict("request_changed", "Nothing waits here any more.")
	}

	return choices, err
}
