package membership

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/idempotency"
)

const bulkMost = 500

var errPreviewBulk = errors.New("the bulk access change was only previewed")

type bulkAddPlan struct {
	scope *generated.GrantCreate

	instance *generated.InstanceGrantCreate
}

type bulkPlan struct {
	adds []bulkAddPlan

	updates []generated.AccessBulkUpdate

	removes []generated.AccessBulkRemove

	counts generated.AccessBulkCounts
}

type bulkOutcome struct {
	created []uuid.UUID

	updated []uuid.UUID

	removed []uuid.UUID

	approvals bool
}

func bulkDigest(change generated.AccessBulkChange) string {
	encoded, _ := json.Marshal(change)
	sum := sha256.Sum256(encoded)

	return hex.EncodeToString(sum[:])
}

func planBulk(change generated.AccessBulkChange) (bulkPlan, error) {
	plan := bulkPlan{}

	var adds []generated.AccessBulkAdd
	var updates []generated.AccessBulkUpdate
	var removes []generated.AccessBulkRemove

	if change.Add != nil {
		adds = *change.Add
	}

	if change.Update != nil {
		updates = *change.Update
	}

	if change.Remove != nil {
		removes = *change.Remove
	}

	if len(adds)+len(updates)+len(removes) == 0 {
		return plan, fault.Invalid("Name at least one access entry to add, update, or remove.")
	}

	for _, block := range adds {
		if len(block.Subjects) == 0 || len(block.Targets) == 0 {
			return plan, fault.Invalid("Each added access entry needs at least one person or token and one " +
				"application, group, workspace, or instance.")
		}

		for _, subject := range block.Subjects {
			if subject.ID == uuid.Nil {
				return plan, fault.Invalid("Each subject needs an ID.")
			}

			if subject.Kind != generated.SubjectKindUser && subject.Kind != generated.SubjectKindToken {
				return plan, fault.Invalid("A subject must be a user or a token.")
			}
		}

		for _, target := range block.Targets {
			if (target.ScopeID == nil) == (target.InstanceID == nil) {
				return plan, fault.Invalid("Each access entry needs exactly one of scopeId and instanceId.")
			}

			if target.InstanceID != nil {
				if block.EnvironmentID != nil {
					return plan, fault.Invalid("Access on an instance cannot be limited to an environment.")
				}

				if block.Included != nil && *block.Included != generated.IncludedNone {
					return plan, fault.Invalid("Only access on an application, group, or workspace can include members.")
				}

				if block.Members != nil {
					return plan, fault.Invalid("Only access on a group can choose included members.")
				}
			}

			for _, subject := range block.Subjects {
				if len(plan.adds)+1 > bulkMost {
					return plan, tooManyBulkChanges()
				}

				role := block.Role
				roleID := block.RoleID

				if target.InstanceID != nil {
					body := generated.InstanceGrantCreate{
						InstanceID: *target.InstanceID, SubjectKind: subject.Kind, SubjectID: subject.ID,
						Role: role, RoleID: roleID,
					}
					plan.adds = append(plan.adds, bulkAddPlan{instance: &body})

					continue
				}

				body := generated.GrantCreate{
					SubjectKind: subject.Kind, SubjectID: subject.ID, Role: role, RoleID: roleID,
					ScopeID: *target.ScopeID, EnvironmentID: block.EnvironmentID, Included: block.Included,
					Members: block.Members,
				}
				plan.adds = append(plan.adds, bulkAddPlan{scope: &body})
			}
		}
	}

	if len(plan.adds) > bulkMost {
		return plan, tooManyBulkChanges()
	}

	updated := map[uuid.UUID]bool{}

	for _, item := range updates {
		if item.GrantID == uuid.Nil {
			return plan, fault.Invalid("Each updated access entry needs a grantId.")
		}

		if updated[item.GrantID] {
			return plan, fault.Invalid("Name each updated access entry once.")
		}

		updated[item.GrantID] = true
		plan.updates = append(plan.updates, item)
	}

	removed := map[uuid.UUID]bool{}

	for _, item := range removes {
		if item.GrantID == uuid.Nil {
			return plan, fault.Invalid("Each removed access entry needs a grantId.")
		}

		if removed[item.GrantID] {
			return plan, fault.Invalid("Name each removed access entry once.")
		}

		if updated[item.GrantID] {
			return plan, fault.Invalid("The same access entry cannot be both updated and removed in one request.")
		}

		removed[item.GrantID] = true
		plan.removes = append(plan.removes, item)
	}

	if len(plan.adds)+len(plan.updates)+len(plan.removes) > bulkMost {
		return plan, tooManyBulkChanges()
	}

	plan.counts = generated.AccessBulkCounts{
		Add: len(plan.adds), Update: len(plan.updates), Remove: len(plan.removes),
	}

	return plan, nil
}

func tooManyBulkChanges() error {
	return fault.Unprocessable(
		"too_many_changes", fmt.Sprintf("Choose at most %d access changes in one request.", bulkMost),
	)
}

func (handler *Handler) PreviewAccessBulk(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
) {
	ctx := r.Context()

	var body generated.AccessBulkRequest

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := readerAccess(ctx, handler.pool, workspace); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	plan, err := planBulk(body.Changes)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	preview := generated.AccessBulkPreview{
		Digest: bulkDigest(body.Changes), Changes: plan.counts, People: []generated.AccessBulkPerson{},
	}

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		affected, err := bulkSubjects(ctx, tx, workspace, plan)

		if err != nil {
			return err
		}

		before, err := handler.captureBulkState(ctx, tx, workspace, affected)

		if err != nil {
			return err
		}

		outcome, err := handler.applyBulkPlan(ctx, tx, workspace, plan, true)

		if err != nil {
			return err
		}

		after, err := handler.captureBulkState(ctx, tx, workspace, affected)

		if err != nil {
			return err
		}

		people, err := diffBulkState(before, after)

		if err != nil {
			return err
		}

		preview.ApprovalsRequired = outcome.approvals
		preview.People = people

		return errPreviewBulk
	})

	if !errors.Is(err, errPreviewBulk) {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, preview)
}

func (handler *Handler) ApplyAccessBulk(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ApplyAccessBulkParams,
) {
	ctx := r.Context()

	var body generated.AccessBulkApply

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := readerAccess(ctx, handler.pool, workspace); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	digest := bulkDigest(body.Changes)

	if body.Digest != digest {
		httpapi.Fail(w, r, fault.Conflict("preview_changed", "The changes differ from the preview. Preview them again."))

		return
	}

	plan, err := planBulk(body.Changes)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	id, err := uuid.NewV7()

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var result generated.AccessBulkResult

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		resource, fresh, err := idempotency.Reserve(ctx, tx, idempotency.Claim{
			Workspace: workspace, Action: "access.bulk_apply", Key: params.IdempotencyKey, Body: body, Resource: id,
		})

		if err != nil {
			return err
		}

		if !fresh {
			var raw []byte

			if err := tx.QueryRow(ctx, `
				SELECT result FROM access_bulk_operations WHERE workspace_id = $1 AND id = $2`, workspace, resource,
			).Scan(&raw); err != nil {
				return fmt.Errorf("read bulk access result: %w", err)
			}

			return json.Unmarshal(raw, &result)
		}

		affected, err := bulkSubjects(ctx, tx, workspace, plan)

		if err != nil {
			return err
		}

		before, err := handler.captureBulkState(ctx, tx, workspace, affected)

		if err != nil {
			return err
		}

		outcome, err := handler.applyBulkPlan(ctx, tx, workspace, plan, false)

		if err != nil {
			return err
		}

		after, err := handler.captureBulkState(ctx, tx, workspace, affected)

		if err != nil {
			return err
		}

		people, err := diffBulkState(before, after)

		if err != nil {
			return err
		}

		result = generated.AccessBulkResult{
			Digest: digest, Changes: plan.counts, CreatedGrantIds: emptyIDs(outcome.created),
			UpdatedGrantIds: emptyIDs(outcome.updated), RemovedGrantIds: emptyIDs(outcome.removed),
			People: people,
		}

		encoded, err := json.Marshal(result)

		if err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO access_bulk_operations (id, workspace_id, principal_id, result)
			VALUES ($1, $2, $3, $4::jsonb)`, resource, workspace, access.Subject(ctx), encoded); err != nil {
			return fmt.Errorf("store bulk access result: %w", err)
		}

		return audit.Write(ctx, tx, audit.Record{
			Workspace: workspace, Action: "access.bulk_applied", Kind: "access", Resource: resource,
			Details: map[string]any{
				"digest": digest, "changes": plan.counts, "createdGrantIds": result.CreatedGrantIds,
				"updatedGrantIds": result.UpdatedGrantIds, "removedGrantIds": result.RemovedGrantIds,
			},
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, result)
}

func emptyIDs(ids []uuid.UUID) []uuid.UUID {
	if ids == nil {
		return []uuid.UUID{}
	}

	return ids
}

func bulkSubjects(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	plan bulkPlan,
) ([]uuid.UUID, error) {
	found := map[uuid.UUID]bool{}

	for _, item := range plan.adds {
		if item.scope != nil {
			found[item.scope.SubjectID] = true
		} else {
			found[item.instance.SubjectID] = true
		}
	}

	var grantIDs []uuid.UUID

	for _, item := range plan.updates {
		grantIDs = append(grantIDs, item.GrantID)
	}

	for _, item := range plan.removes {
		grantIDs = append(grantIDs, item.GrantID)
	}

	if len(grantIDs) > 0 {
		rows, err := source.Query(ctx, `
			SELECT subject_id FROM grants WHERE workspace_id = $1 AND id = ANY ($2)
			UNION
			SELECT subject_id FROM instance_grants WHERE workspace_id = $1 AND id = ANY ($2)`, workspace, grantIDs)

		if err != nil {
			return nil, fmt.Errorf("read bulk subjects: %w", err)
		}

		for rows.Next() {
			var subject uuid.UUID

			if err := rows.Scan(&subject); err != nil {
				rows.Close()

				return nil, fmt.Errorf("read bulk subjects: %w", err)
			}

			found[subject] = true
		}

		if err := rows.Err(); err != nil {
			rows.Close()

			return nil, fmt.Errorf("read bulk subjects: %w", err)
		}

		rows.Close()
	}

	subjects := make([]uuid.UUID, 0, len(found))

	for subject := range found {
		subjects = append(subjects, subject)
	}

	slices.SortFunc(subjects, compareUUID)

	return subjects, nil
}

func (handler *Handler) applyBulkPlan(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	plan bulkPlan,
	preview bool,
) (bulkOutcome, error) {
	outcome := bulkOutcome{
		created: []uuid.UUID{}, updated: []uuid.UUID{}, removed: []uuid.UUID{},
	}

	for _, item := range plan.adds {
		if item.scope != nil {
			grant, held, err := handler.addGrant(ctx, tx, workspace, *item.scope, preview)

			if err != nil {
				return outcome, err
			}

			outcome.approvals = outcome.approvals || held
			outcome.created = append(outcome.created, grant.ID)

			continue
		}

		grant, held, err := handler.addInstanceGrant(ctx, tx, workspace, *item.instance, preview)

		if err != nil {
			return outcome, err
		}

		outcome.approvals = outcome.approvals || held
		outcome.created = append(outcome.created, grant.ID)
	}

	for _, item := range plan.updates {
		_, held, err := handler.changeGrant(
			ctx, tx, workspace, item.GrantID, generated.GrantUpdate{Included: item.Included}, preview,
		)

		if err != nil {
			return outcome, err
		}

		outcome.approvals = outcome.approvals || held
		outcome.updated = append(outcome.updated, item.GrantID)
	}

	for _, item := range plan.removes {
		var scopeGrant, instanceGrant bool

		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM grants WHERE workspace_id = $1 AND id = $2),
				EXISTS (SELECT 1 FROM instance_grants WHERE workspace_id = $1 AND id = $2)`,
			workspace, item.GrantID).Scan(&scopeGrant, &instanceGrant); err != nil {
			return outcome, fmt.Errorf("read grant to remove: %w", err)
		}

		var held bool

		var err error

		switch {
		case scopeGrant:
			held, err = handler.removeGrant(ctx, tx, workspace, item.GrantID, preview)
		case instanceGrant:
			held, err = handler.removeInstanceGrant(ctx, tx, workspace, item.GrantID, preview)
		default:
			return outcome, fault.Missing("grant")
		}

		if err != nil {
			return outcome, err
		}

		outcome.approvals = outcome.approvals || held
		outcome.removed = append(outcome.removed, item.GrantID)
	}

	return outcome, nil
}

type bulkState map[uuid.UUID]map[string]generated.AccessFinding

func targetKey(target generated.AccessTarget) string {
	return string(target.Kind) + ":" + target.ID.String()
}

func (handler *Handler) captureBulkState(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	subjects []uuid.UUID,
) (bulkState, error) {
	state := bulkState{}
	reader := access.Subject(ctx)

	for _, subject := range subjects {
		filter := accessFilter{Subject: &subject, Reader: &reader}
		findings, err := handler.allAccessFindings(ctx, source, workspace, filter)

		if err != nil {
			return nil, err
		}

		perSubject := map[string]generated.AccessFinding{}

		for _, finding := range findings {
			perSubject[targetKey(finding.Target)] = finding
		}

		state[subject] = perSubject
	}

	return state, nil
}

func diffBulkState(before, after bulkState) ([]generated.AccessBulkPerson, error) {
	subjects := map[uuid.UUID]bool{}

	for subject := range before {
		subjects[subject] = true
	}

	for subject := range after {
		subjects[subject] = true
	}

	type personWithOrder struct {
		person generated.AccessBulkPerson

		rank string
	}

	var people []personWithOrder

	for subject := range subjects {
		gains := []generated.AccessBulkEffect{}
		loses := []generated.AccessBulkEffect{}
		metadata := generated.Subject{ID: subject, Kind: generated.SubjectKindUser}

		for key, finding := range after[subject] {
			metadata = finding.Subject
			previous, existed := before[subject][key]
			var prior []generated.Permission

			if existed {
				prior = previous.Permissions
			}

			added := permissionDifference(finding.Permissions, prior)

			if len(added) > 0 {
				gains = append(gains, generated.AccessBulkEffect{Target: finding.Target, Permissions: added})
			}
		}

		for key, finding := range before[subject] {
			if metadata.Name == "" {
				metadata = finding.Subject
			}

			remaining, existed := after[subject][key]
			var current []generated.Permission

			if existed {
				current = remaining.Permissions
			}

			removed := permissionDifference(finding.Permissions, current)

			if len(removed) > 0 {
				loses = append(loses, generated.AccessBulkEffect{Target: finding.Target, Permissions: removed})
			}
		}

		if len(gains) == 0 && len(loses) == 0 {
			continue
		}

		sortEffects(gains)
		sortEffects(loses)

		people = append(people, personWithOrder{
			person: generated.AccessBulkPerson{Subject: metadata, Gains: gains, Loses: loses},
			rank:   strings.ToLower(metadata.Name + " " + metadata.ID.String()),
		})
	}

	slices.SortFunc(people, func(first, second personWithOrder) int {
		return cmp.Or(cmp.Compare(first.rank, second.rank), compareUUID(first.person.Subject.ID, second.person.Subject.ID))
	})

	result := make([]generated.AccessBulkPerson, len(people))

	for index := range people {
		result[index] = people[index].person
	}

	return result, nil
}

func permissionDifference(after, before []generated.Permission) []generated.Permission {
	prior := map[generated.Permission]bool{}

	for _, permission := range before {
		prior[permission] = true
	}

	added := []generated.Permission{}

	for _, permission := range after {
		if !prior[permission] {
			added = append(added, permission)
		}
	}

	slices.Sort(added)

	return slices.Compact(added)
}

func sortEffects(effects []generated.AccessBulkEffect) {
	slices.SortFunc(effects, func(first, second generated.AccessBulkEffect) int {
		firstRank, secondRank := 1, 1

		if first.Target.Kind == generated.AccessTargetKindScope {
			firstRank = 0
		}

		if second.Target.Kind == generated.AccessTargetKindScope {
			secondRank = 0
		}

		firstName := strings.ToLower(first.Target.Name)

		secondName := strings.ToLower(second.Target.Name)

		return cmp.Or(
			cmp.Compare(firstRank, secondRank), cmp.Compare(firstName, secondName),
			compareUUID(first.Target.ID, second.Target.ID),
		)
	})
}
