package loop

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/bundles"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/protections"
	"github.com/vontask/runtime/internal/patch"
	"github.com/vontask/runtime/internal/protocol"
)

func (handler *Handler) ListLoopChanges(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListLoopChangesParams,
) {
	ctx := r.Context()
	statement := selectChanges(false) + `
		WHERE c.workspace_id = $1 AND ($2::uuid IS NULL OR c.id < $2)
			AND ($3::text[] IS NULL OR c.state = ANY ($3))
			AND ($4::uuid IS NULL OR EXISTS (
				SELECT 1 FROM scopes s WHERE s.id = c.application_id AND $4 = ANY (s.lineage)))
			AND ($5::uuid IS NULL OR EXISTS (
				SELECT 1 FROM scopes s WHERE s.id = c.application_id AND $5 = ANY (s.lineage)
			) OR EXISTS (
				SELECT 1 FROM included_members($5) m WHERE m.application_id = c.application_id
					AND (m.environment_id IS NULL OR m.environment_id = c.environment_id)
					AND (m.instance_id IS NULL OR m.instance_id = c.instance_id)))
			AND ($6::uuid IS NULL OR c.environment_id = $6) AND ($7::uuid IS NULL OR c.instance_id = $7)
			AND ($8::text IS NULL OR strpos(lower(c.path), lower($8)) > 0)
			AND ($9::text[] IS NULL OR (c.state = ANY ($9)) = $10::boolean)
			AND ` + access.ScopedClause(ctx, "c.application_id", "c.environment_id", 11) + `
		ORDER BY c.id DESC LIMIT $13`

	if err := access.Anywhere(ctx, handler.pool, workspace, access.ConfigRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	after, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := handler.requireGroup(ctx, workspace, params.GroupID); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var open []generated.LoopState

	if params.Open != nil {
		open = openStates
	}

	limit := httpapi.Limit(params.Limit)

	changes, err := readChanges(
		ctx, handler.pool, statement, workspace, after, params.State, params.ScopeID, params.GroupID,
		params.EnvironmentID, params.InstanceID, params.Path, open, params.Open, access.Subject(ctx),
		access.Allowed(ctx, access.ConfigRead), limit+1,
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	changes, next, err := httpapi.Paginate(changes, limit, func(change change) uuid.UUID { return change.ID })

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, err := handler.presentChanges(ctx, handler.pool, changes)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.LoopChangePage{Items: items, NextCursor: next})
}

// requireGroup refuses a group that the caller cannot see, whose members would otherwise be revealed.
func (handler *Handler) requireGroup(ctx context.Context, workspace uuid.UUID, group *uuid.UUID) error {
	statement := "SELECT EXISTS (SELECT 1 FROM scopes s WHERE s.workspace_id = $1 AND s.id = $2 AND " +
		access.ScopedVisible(ctx, "s", 3) + ")"

	if group == nil {
		return nil
	}

	var visible bool

	row := handler.pool.QueryRow(ctx, statement, workspace, *group, access.Subject(ctx))

	if err := row.Scan(&visible); err != nil {
		return fmt.Errorf("read group: %w", err)
	}

	if !visible {
		return fault.Missing("group")
	}

	return nil
}

// companion is what a change's own row does not hold.
type companion struct {
	name string

	others []uuid.UUID
}

// presentChanges adds the names of instances, and the other instances that made the same change.
func (handler *Handler) presentChanges(
	ctx context.Context,
	source database.Source,
	changes []change,
) ([]generated.LoopChange, error) {
	const statement = `
		SELECT c.id, i.name, coalesce((
			SELECT array_agg(o.instance_id ORDER BY o.instance_id) FROM loop_changes o
			WHERE o.application_id = c.application_id AND o.environment_id = c.environment_id AND o.path = c.path
				AND o.payload = c.payload AND o.current AND c.current AND o.instance_id <> c.instance_id
		), '{}')
		FROM loop_changes c JOIN instances i ON i.id = c.instance_id WHERE c.id = ANY ($1)`

	rows, err := source.Query(ctx, statement, listIDs(changes))

	if err != nil {
		return nil, fmt.Errorf("read instances of live changes: %w", err)
	}

	defer rows.Close()

	companions := map[uuid.UUID]companion{}

	for rows.Next() {
		var id uuid.UUID
		var found companion

		if err := rows.Scan(&id, &found.name, &found.others); err != nil {
			return nil, fmt.Errorf("read instances of live changes: %w", err)
		}

		companions[id] = found
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read instances of live changes: %w", err)
	}

	receipts, err := handler.listUploads(ctx, source, changes)

	if err != nil {
		return nil, err
	}

	items := make([]generated.LoopChange, len(changes))

	for index, change := range changes {
		others := companions[change.ID].others

		items[index] = change.present()
		items[index].InstanceName = companions[change.ID].name

		if receipt, asked := receipts[change.ID]; asked {
			items[index].Upload = presentUpload(receipt)
		}

		if len(others) > 0 {
			items[index].Instances = &others
		}
	}

	return items, nil
}

func (change change) present() generated.LoopChange {
	item := generated.LoopChange{
		ID:            change.ID,
		ApplicationID: change.Application,
		EnvironmentID: change.Environment,
		InstanceID:    change.Instance,
		ReleaseID:     change.Release,
		Path:          change.Path,
		Form:          change.Form,
		Digest:        optional(change.Digest),
		State:         change.State,
		Reason:        change.Reason,
		Message:       change.Message,
		Action:        change.Action,
		DueAt:         change.Due,
		Count:         change.Count,
		FirstAt:       change.First,
		LatestAt:      change.Latest,
		Origin:        generated.LoopOrigin{Kind: change.OriginKind, SessionID: change.Session},
		Policy: generated.LoopPolicyReference{
			PolicyID: change.Policy, Version: change.PolicyVersion, Mode: change.Mode, Drift: change.Drift,
		},
		DraftID:    change.Draft,
		ProposalID: change.Proposal,
		Revision:   change.Revision,
		DecidedAt:  change.DecidedAt,
		UpdatedAt:  change.Updated,
	}

	if change.Form != generated.LoopFormMissing {
		item.Size = &change.Size
	}

	if successor := change.Successor; successor != nil {
		item.Successor = &generated.LoopSuccessor{
			Path: successor.Path, Digest: successor.Digest, Size: successor.Size,
		}
	}

	if change.OriginKind == generated.LoopOriginSession {
		item.Origin.Actor = &generated.Actor{
			Kind: generated.ActorKind(change.ActorKind), ID: change.ActorID, Name: change.ActorName,
		}
	}

	if change.DecidedKind != nil {
		item.DecidedBy = &generated.Actor{
			Kind: generated.ActorKind(*change.DecidedKind), ID: change.DecidedID, Name: *change.DecidedName,
		}
	}

	if len(change.Withheld) > 0 {
		parts := make([]generated.LoopWithheldPart, len(change.Withheld))

		for index, part := range change.Withheld {
			parts[index] = generated.LoopWithheldPart{Reason: part.Reason, Key: append([]string{}, part.Key...)}
		}

		item.Withheld = &parts
	}

	if len(change.Findings) > 0 {
		findings := make([]generated.LoopFinding, len(change.Findings))

		for index, finding := range change.Findings {
			findings[index] = generated.LoopFinding{
				Kind: finding.Kind, Confidence: generated.LoopFindingConfidence(finding.Confidence),
				Key: append([]string{}, finding.Key...), Reference: optional(finding.Reference),
			}

			if finding.Line > 0 {
				findings[index].Line = &finding.Line
			}
		}

		item.Findings = &findings
	}

	return item
}

func (handler *Handler) GetLoopChange(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id uuid.UUID,
) {
	ctx := r.Context()
	statement := selectChanges(true) + `
		WHERE c.workspace_id = $1 AND c.id = $2 AND ` + access.ScopedClause(ctx, "c.application_id", "c.environment_id", 3)

	var item generated.LoopChange

	err := handler.readStage(ctx, func(tx pgx.Tx) error {
		if err := access.Anywhere(ctx, tx, workspace, access.ConfigRead); err != nil {
			return err
		}

		subject := access.Subject(ctx)
		found, err := readChanges(ctx, tx, statement, workspace, id, subject, access.Allowed(ctx, access.ConfigRead))

		if err != nil {
			return err
		}

		if len(found) == 0 {
			return fault.Missing("live change")
		}

		items, err := handler.presentChanges(ctx, tx, found)

		if err != nil {
			return err
		}

		item = items[0]

		held, err := access.Held(ctx, tx, access.Request{
			Workspace: workspace, Scope: found[0].Application, Environment: &found[0].Environment,
			Instance: found[0].Instance,
		})

		if err != nil || !slices.Contains(held, access.FileRead) {
			return err
		}

		hidden, err := hidesPath(ctx, tx, found[0])

		if err != nil || hidden {
			return err
		}

		item.Detail, err = handler.describeDetail(ctx, tx, found)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, item)
}

// hidesPath reports whether a policy protects the live file from the caller, who may then neither see its content nor
// bring it into configuration that others can read.
func hidesPath(ctx context.Context, source database.Source, change change) (bool, error) {
	binding, err := protections.Binding(ctx, source, change.Workspace, []uuid.UUID{change.Instance})

	var refused *fault.Error

	// Rules that cannot be resolved hide the file from everybody they might bind.
	if errors.As(err, &refused) && refused.Status < http.StatusInternalServerError {
		return true, nil
	}

	return slices.ContainsFunc(change.paths(), func(path string) bool {
		_, covered := binding[change.Instance].Match("", path)

		return covered
	}), err
}

// describeDetail shows one change against the source it was made from, and what the source would become now.
func (handler *Handler) describeDetail(
	ctx context.Context,
	source database.Source,
	changes []change,
) (*generated.LoopDetail, error) {
	change := changes[0]
	target := change.target()

	detail := &generated.LoopDetail{
		Destination: generated.LoopPlace{ScopeID: change.Application, EnvironmentID: &change.Environment},
		Violations:  append([]generated.Violation{}, change.Violations...),
	}

	conflicts := change.Conflicts

	if format, err := patch.DetectFormat(change.Path); err == nil {
		detail.Format = new(string(format))
	}

	if change.Patch != nil {
		detail.Patch = (*generated.PatchDocument)(&change.Patch)
	}

	rules, err := handler.readRules(ctx, source, target, changes)

	if err != nil {
		return nil, err
	}

	route := rules[change.ID].route()

	if route.destination == generated.DestinationApplication {
		detail.Destination.EnvironmentID = nil
	}

	evaluator, err := openEvaluator(ctx, source, target, false)

	if err != nil {
		return nil, err
	}

	if err := evaluator.readUploads(ctx, handler, changes); err != nil {
		return nil, err
	}

	if !change.usable() {
		released, err := evaluator.readReleased(ctx, change.Release, change.Path)

		if err != nil {
			return nil, err
		}

		if released != nil && !released.asset {
			detail.Before = new(string(released.content))
		}

		return completeDetail(detail, conflicts), nil
	}

	found, err := evaluator.inspectChange(ctx, changes, route)

	if err != nil {
		return nil, err
	}

	if found.released != nil && !found.released.asset {
		detail.Before = new(string(found.released.content))
	}

	if found.merged != nil {
		detail.After = new(string(found.merged.content))
	}

	// What is still open is described as it is now, and not as it was at the last reconciliation.
	if found.settled && change.open() && change.State != generated.LoopConflict {
		detail.Violations = append([]generated.Violation{}, found.verdict.violations...)
		conflicts = found.verdict.conflicts
	}

	return completeDetail(detail, conflicts), nil
}

func completeDetail(detail *generated.LoopDetail, conflicts []string) *generated.LoopDetail {
	detail.Conflicts = make([]struct {
		Path string `json:"path"`
	}, len(conflicts))

	for index, conflict := range conflicts {
		detail.Conflicts[index].Path = conflict
	}

	return detail
}

func (handler *Handler) ListLoopEvents(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListLoopEventsParams,
) {
	ctx := r.Context()
	statement := `
		SELECT e.id, e.change_id, e.application_id, e.environment_id, e.state, e.reason, e.message, e.actor_kind,
			e.actor_id, e.actor_name, e.created_at
		FROM loop_events e
		WHERE e.workspace_id = $1 AND ($2::uuid IS NULL OR e.id < $2) AND ($3::uuid IS NULL OR e.change_id = $3)
			AND ($4::uuid IS NULL OR e.application_id = $4) AND ($5::uuid IS NULL OR e.environment_id = $5)
			AND ` + access.ScopedClause(ctx, "e.application_id", "e.environment_id", 6) + `
		ORDER BY e.id DESC LIMIT $8`

	if err := access.Anywhere(ctx, handler.pool, workspace, access.ConfigRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	after, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)

	rows, err := handler.pool.Query(
		ctx, statement, workspace, after, params.ChangeID, params.ApplicationID, params.EnvironmentID,
		access.Subject(ctx), access.Allowed(ctx, access.ConfigRead), limit+1,
	)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list Loop events: %w", err))

		return
	}

	events, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (event generated.LoopEvent, err error) {
		err = row.Scan(
			&event.ID, &event.ChangeID, &event.ApplicationID, &event.EnvironmentID, &event.State, &event.Reason,
			&event.Message, &event.Actor.Kind, &event.Actor.ID, &event.Actor.Name, &event.At,
		)

		return event, err
	})

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list Loop events: %w", err))

		return
	}

	items, next, err := httpapi.Paginate(events, limit, func(event generated.LoopEvent) uuid.UUID { return event.ID })

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.LoopEventPage{Items: items, NextCursor: next})
}

// ListDecisions returns the rulings about an agent's instances and whether Loop is suspended for them.
func (handler *Handler) ListDecisions(
	ctx context.Context,
	source database.Source,
	agent uuid.UUID,
) (map[uuid.UUID]bundles.Decision, error) {
	const suspended = `
		SELECT i.id FROM instances i
		JOIN loop_targets t ON t.application_id = i.application_id AND t.environment_id = i.environment_id
		WHERE i.agent_id = $1 AND i.removed_at IS NULL AND t.suspended_at IS NOT NULL`

	const losses = `
		SELECT o.instance_id, o.missing, o.managed FROM loop_instances o
		JOIN instances i ON i.id = o.instance_id AND i.placement = o.placement
		WHERE i.agent_id = $1 AND i.removed_at IS NULL AND o.missing > 0`

	const rulings = `
		SELECT c.instance_id, c.id::text, c.path, c.digest, c.ruling FROM loop_changes c
		JOIN instances i ON i.id = c.instance_id AND i.placement = c.placement
		WHERE i.agent_id = $1 AND i.removed_at IS NULL AND c.current AND c.ruling IS NOT NULL
		ORDER BY c.instance_id, c.path`

	decisions := map[uuid.UUID]bundles.Decision{}
	rows, err := source.Query(ctx, suspended, agent)

	if err != nil {
		return nil, fmt.Errorf("read suspended instances: %w", err)
	}

	stopped, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

	if err != nil {
		return nil, fmt.Errorf("read suspended instances: %w", err)
	}

	for _, instance := range stopped {
		decisions[instance] = bundles.Decision{Suspended: true}
	}

	rows, err = source.Query(ctx, losses, agent)

	if err != nil {
		return nil, fmt.Errorf("read losses: %w", err)
	}

	var loser uuid.UUID
	var missing, managed int

	_, err = pgx.ForEachRow(rows, []any{&loser, &missing, &managed}, func() error {
		found := decisions[loser]

		found.Missing, found.Managed = missing, managed
		decisions[loser] = found

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("read losses: %w", err)
	}

	rows, err = source.Query(ctx, rulings, agent)

	if err != nil {
		return nil, fmt.Errorf("read rulings: %w", err)
	}

	var instance uuid.UUID
	var ruling protocol.Ruling

	scanned := []any{&instance, &ruling.ChangeID, &ruling.Path, &ruling.Digest, &ruling.Action}

	_, err = pgx.ForEachRow(rows, scanned, func() error {
		found := decisions[instance]

		found.Rulings = append(found.Rulings, ruling)
		decisions[instance] = found

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("read rulings: %w", err)
	}

	return decisions, handler.listWanted(ctx, source, agent, decisions)
}

// listWanted adds the credentials that no agent has delivered yet.
func (handler *Handler) listWanted(
	ctx context.Context,
	source database.Source,
	agent uuid.UUID,
	decisions map[uuid.UUID]bundles.Decision,
) error {
	const statement = `
		SELECT c.instance_id, g.id::text, c.path, c.digest, g.reference, ` + chosenStage + ` FROM secret_stages g
		JOIN loop_changes c ON c.id = g.change_id
		JOIN instances i ON i.id = c.instance_id AND i.placement = c.placement
		WHERE i.agent_id = $1 AND i.removed_at IS NULL AND c.current AND g.answered_at IS NULL
		ORDER BY c.instance_id, c.path, g.reference`

	rows, err := source.Query(ctx, statement, agent)

	if err != nil {
		return fmt.Errorf("read requests for credentials: %w", err)
	}

	var instance uuid.UUID
	var wanted protocol.WantedSecret

	scanned := []any{
		&instance, &wanted.Request, &wanted.Path, &wanted.Digest, &wanted.Reference, &wanted.Decided,
	}

	_, err = pgx.ForEachRow(rows, scanned, func() error {
		found := decisions[instance]

		found.Secrets = append(found.Secrets, wanted)
		decisions[instance] = found

		return nil
	})

	if err != nil {
		return fmt.Errorf("read requests for credentials: %w", err)
	}

	return nil
}

var _ bundles.Decisions = (*Handler)(nil)
