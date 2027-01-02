package governance

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/quotas"
)

const describeProposal = `
	SELECT p.id, p.kind, p.state, p.reason, p.tickets, p.draft_id, d.title, d.revision, p.change, p.submitter_kind,
		nullif(p.submitter_id, '00000000-0000-0000-0000-000000000000'), p.submitter_name, p.created_at, p.closed_at,
		p.submitter_person, d.provenance IS NOT NULL
	FROM proposals p LEFT JOIN drafts d ON d.id = p.draft_id
	WHERE p.workspace_id = $1`

// examinedLimit bounds a listing that also calculates readiness.
const examinedLimit = 20

// record is a proposal with the person behind its submitter.
type record struct {
	generated.Proposal

	// person is zero for a proposal of Loop's own.
	person uuid.UUID

	// loop is true when the draft holds live changes.
	loop bool
}

// examination is what an open proposal would do now, and which policies decide it.
type examination struct {
	matter matter

	policies []policy

	readiness generated.ApprovalReadiness
}

func (handler *Handler) ListProposals(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListProposalsParams,
) {
	ctx := r.Context()

	statement := describeProposal + `
		AND ($2::uuid IS NULL OR p.id < $2) AND ($3::text IS NULL OR p.state = $3)
		AND ($4::text IS NULL OR p.kind = $4) AND ($5::uuid IS NULL OR p.draft_id = $5)
		AND ` + readableProposal(ctx, 6) + `
		ORDER BY p.id DESC LIMIT $9`

	if err := access.Anywhere(ctx, handler.pool, workspace, access.ConfigRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	before, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	examining := params.Readiness != nil && *params.Readiness

	if examining {
		limit = min(limit, examinedLimit)
	}

	subject := access.Author(ctx).ID
	readers := access.Allowed(ctx, access.ConfigRead)
	reviewers := access.Allowed(ctx, access.ProposalReview)

	rows, err := handler.pool.Query(
		ctx, statement, workspace, before, params.State, params.Kind, params.DraftID, subject, readers, reviewers, limit+1,
	)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list proposals: %w", err))

		return
	}

	records, err := pgx.CollectRows(rows, scanProposal)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list proposals: %w", err))

		return
	}

	records, next, err := httpapi.Paginate(records, limit, func(record record) uuid.UUID {
		return record.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if examining {
		if err := handler.examineRecords(ctx, workspace, records); err != nil {
			httpapi.Fail(w, r, protectReading(err))

			return
		}
	}

	items := make([]generated.Proposal, len(records))

	for index, record := range records {
		open := record.State == generated.ProposalOpen

		if err := quotas.Present(ctx, handler.pool, workspace, record.Change, open); err != nil {
			httpapi.Fail(w, r, err)

			return
		}

		items[index] = record.Proposal
	}

	httpapi.Respond(w, r, http.StatusOK, generated.ProposalPage{Items: items, NextCursor: next})
}

// examineRecords adds the readiness of each open proposal, a few at a time because each one measures its whole impact.
// One that closed or became unreadable since it was listed keeps none.
func (handler *Handler) examineRecords(ctx context.Context, workspace uuid.UUID, records []record) error {
	var group sync.WaitGroup

	failures := make([]error, len(records))
	slots := make(chan struct{}, 4)

	for index := range records {
		record := &records[index]

		if record.State != generated.ProposalOpen {
			continue
		}

		slots <- struct{}{}

		group.Go(func() {
			defer func() { <-slots }()

			examined, err := handler.examineProposal(ctx, workspace, *record)

			var refused *fault.Error

			switch {
			case err == nil:
				record.Readiness = &examined.readiness
			case !errors.As(err, &refused) || refused.Status >= http.StatusInternalServerError:
				failures[index] = err
			}
		})
	}

	group.Wait()

	return errors.Join(failures...)
}

func (handler *Handler) GetDraftReadiness(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	draft generated.DraftPath,
) {
	examined, err := handler.examineDraft(r.Context(), matter{workspace: workspace, draft: draft})

	if err != nil {
		httpapi.Fail(w, r, protectReading(err))

		return
	}

	if len(examined.matter.places) == 0 {
		examined.readiness.Ready = false
		examined.readiness.Blockers = append(examined.readiness.Blockers, generated.Blocker{
			Code: "empty_draft", Message: "This draft has no changes to publish.",
		})
	}

	httpapi.Respond(w, r, http.StatusOK, examined.readiness)
}

func (handler *Handler) CreateProposal(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()

	var body generated.ProposalCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	id, err := handler.submitProposal(ctx, workspace, body)

	if err != nil {
		httpapi.Fail(w, r, protectReading(err))

		return
	}

	handler.respondProposal(w, r, http.StatusCreated, workspace, id)
}

func (handler *Handler) submitProposal(
	ctx context.Context,
	workspace uuid.UUID,
	body generated.ProposalCreate,
) (uuid.UUID, error) {
	const insert = `
		INSERT INTO proposals (id, workspace_id, kind, reason, tickets, draft_id, change, scope_id, environment_id,
			submitter_kind, submitter_id, submitter_name, submitter_person)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`

	if (body.DraftID == nil) == (body.Change == nil) {
		return uuid.Nil, fault.Invalid("Send either a draft or a change.")
	}

	tickets := []string{}

	if body.Tickets != nil {
		tickets = *body.Tickets
	}

	for _, text := range append([]string{body.Reason}, tickets...) {
		if err := checkText(text); err != nil {
			return uuid.Nil, err
		}
	}

	id, err := uuid.NewV7()

	if err != nil {
		return uuid.Nil, fmt.Errorf("create proposal ID: %w", err)
	}

	kind := generated.ProposalPublication
	submitted := matter{workspace: workspace, proposal: id}

	var place access.Place
	var demanded bool

	// The trial run holds the caller to every permission and check of the change itself.
	if body.Change != nil {
		// Only the server says what a quota change concerns.
		body.Change.QuotaSubject = nil

		change, err := handler.rehearseChange(ctx, workspace, *body.Change)

		if err != nil {
			return uuid.Nil, err
		}

		submitted, err = describeChange(change, id)

		if err != nil {
			return uuid.Nil, err
		}

		kind = generated.ProposalAdministration
		place = change.Places[0]
		demanded, err = handler.demandChange(ctx, change)

		if err != nil {
			return uuid.Nil, err
		}

		body.Change.QuotaSubject, err = quotas.Snapshot(ctx, handler.pool, workspace, *body.Change)

		if err != nil {
			return uuid.Nil, err
		}
	} else {
		demanded, err = handler.demandReview(ctx, workspace, *body.DraftID)

		if err != nil {
			return uuid.Nil, err
		}
	}

	author := access.Author(ctx)

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if body.DraftID != nil {
			if err := handler.drafts.SubmitDraft(ctx, tx, workspace, *body.DraftID); err != nil {
				return err
			}
		}

		_, err := tx.Exec(
			ctx, insert, id, workspace, kind, body.Reason, tickets, body.DraftID, body.Change, optionalValue(place.Scope),
			place.Environment, author.Kind, author.ID, author.Name, author.Person(),
		)

		if err != nil {
			return fmt.Errorf("create proposal: %w", err)
		}

		if _, err := storeDecision(ctx, tx, submitted, generated.DecisionSubmitted, "", nil); err != nil {
			return err
		}

		record := submitted.auditRecord("proposal.submitted")
		record.Details = map[string]any{"kind": kind, "tickets": tickets}

		if body.DraftID != nil {
			record.Details["draftId"] = *body.DraftID
		} else {
			record.Details["action"] = body.Change.Action
		}

		if err := audit.Write(ctx, tx, record); err != nil || !demanded {
			return err
		}

		return announceDemand(ctx, tx, submitted)
	})

	return id, err
}

func (handler *Handler) GetProposal(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.ProposalPath,
) {
	handler.respondProposal(w, r, http.StatusOK, workspace, id)
}

func (handler *Handler) ListProposalDecisions(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.ProposalPath,
	params generated.ListProposalDecisionsParams,
) {
	ctx := r.Context()

	if _, err := handler.findProposal(ctx, workspace, id); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	after, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	decisions, err := listDecisions(ctx, handler.pool, matter{proposal: id}, after, limit+1)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := httpapi.Paginate(decisions, limit, func(decision generated.Decision) uuid.UUID {
		return decision.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.DecisionPage{Items: items, NextCursor: next})
}

func (handler *Handler) ApproveProposal(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.ProposalPath,
) {
	ctx := r.Context()

	var body generated.ApprovalCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := handler.acceptProposal(ctx, workspace, id, body); err != nil {
		httpapi.Fail(w, r, protectReading(err))

		return
	}

	handler.respondProposal(w, r, http.StatusOK, workspace, id)
}

func (handler *Handler) acceptProposal(
	ctx context.Context,
	workspace uuid.UUID,
	id uuid.UUID,
	body generated.ApprovalCreate,
) error {
	comment := ""

	if body.Comment != nil {
		comment = *body.Comment

		if err := checkText(comment); err != nil {
			return err
		}
	}

	found, err := handler.findProposal(ctx, workspace, id)

	if err != nil {
		return err
	}

	if found.State != generated.ProposalOpen {
		return closedProposal()
	}

	examined, err := handler.examineProposal(ctx, workspace, found)

	if err != nil {
		return err
	}

	matter := examined.matter

	if err := requirePlaces(ctx, handler.pool, matter, access.ProposalReview); err != nil {
		return err
	}

	if matter.content == "" || matter.content != body.Content || matter.impact != body.Impact {
		return changedMatter()
	}

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := lockProposal(ctx, tx, matter); err != nil {
			return err
		}

		if err := requirePlaces(ctx, tx, matter, access.ProposalReview); err != nil {
			return err
		}

		if err := admitApproval(ctx, tx, matter, examined.policies); err != nil {
			return err
		}

		if _, err := storeDecision(ctx, tx, matter, generated.DecisionApproved, comment, nil); err != nil {
			return err
		}

		record := matter.auditRecord("proposal.approved")
		record.Details = map[string]any{"content": matter.content, "impact": matter.impact}
		record.Policies = describePolicies(examined.policies)

		return audit.Write(ctx, tx, record)
	})
}

func (handler *Handler) RejectProposal(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.ProposalPath,
) {
	ctx := r.Context()

	var body generated.CommentCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	err := handler.closeProposal(ctx, workspace, id, generated.DecisionRejected, body.Comment)

	if err != nil {
		httpapi.Fail(w, r, protectReading(err))

		return
	}

	handler.respondProposal(w, r, http.StatusOK, workspace, id)
}

func (handler *Handler) CancelProposal(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.ProposalPath,
) {
	err := handler.closeProposal(r.Context(), workspace, id, generated.DecisionCancelled, "")

	if err != nil {
		httpapi.Fail(w, r, protectReading(err))

		return
	}

	handler.respondProposal(w, r, http.StatusOK, workspace, id)
}

// closeProposal ends a proposal without publishing it and returns its draft to its author. The digests of the draft no
// longer matter, so this works even when it could not be published.
func (handler *Handler) closeProposal(
	ctx context.Context,
	workspace uuid.UUID,
	id uuid.UUID,
	action generated.DecisionAction,
	comment string,
) error {
	const finish = "UPDATE proposals SET state = $2, closed_at = now() WHERE id = $1"

	if err := checkText(comment); err != nil {
		return err
	}

	found, err := handler.findProposal(ctx, workspace, id)

	if err != nil {
		return err
	}

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		closed := matter{workspace: workspace, proposal: id}

		if err := lockProposal(ctx, tx, closed); err != nil {
			return err
		}

		closed.places, err = readPlaces(ctx, tx, closed)

		if err != nil {
			return err
		}

		if action == generated.DecisionRejected {
			err = requirePlaces(ctx, tx, closed, access.ProposalReview)
		} else {
			err = requireSubmitter(ctx, tx, found)
		}

		if err != nil {
			return err
		}

		// Decisions name what happened, which here is also the state it leaves the proposal in.
		if _, err := tx.Exec(ctx, finish, id, string(action)); err != nil {
			return fmt.Errorf("close proposal: %w", err)
		}

		if found.DraftID != nil {
			if err := handler.drafts.ReopenDraft(ctx, tx, workspace, *found.DraftID); err != nil {
				return err
			}
		}

		if _, err := storeDecision(ctx, tx, closed, action, comment, nil); err != nil {
			return err
		}

		return audit.Write(ctx, tx, closed.auditRecord("proposal."+string(action)))
	})
}

func (handler *Handler) CommentProposal(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.ProposalPath,
) {
	ctx := r.Context()

	var body generated.CommentCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := checkText(body.Comment); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	found, err := handler.findProposal(ctx, workspace, id)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var decision generated.Decision

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		commented := matter{workspace: workspace, proposal: id}

		commented.places, err = readPlaces(ctx, tx, commented)

		if err != nil {
			return err
		}

		// Reading a proposal does not let somebody write to its history.
		if requireSubmitter(ctx, tx, found) != nil {
			if err := requirePlaces(ctx, tx, commented, access.ProposalReview); err != nil {
				return err
			}
		}

		decision, err = storeDecision(ctx, tx, commented, generated.DecisionCommented, body.Comment, nil)

		if err != nil {
			return err
		}

		return audit.Write(ctx, tx, commented.auditRecord("proposal.commented"))
	})

	if err != nil {
		httpapi.Fail(w, r, protectReading(err))

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, decision)
}

func (handler *Handler) PublishProposal(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.ProposalPath,
) {
	if err := handler.carryProposal(r.Context(), workspace, id, nil); err != nil {
		httpapi.Fail(w, r, protectReading(err))

		return
	}

	handler.respondProposal(w, r, http.StatusOK, workspace, id)
}

func (handler *Handler) OverrideProposal(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.ProposalPath,
) {
	var body generated.OverrideCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := checkText(body.Reason); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	chosen := &override{reason: body.Reason, requirements: body.Requirements}

	if err := handler.carryProposal(r.Context(), workspace, id, chosen); err != nil {
		httpapi.Fail(w, r, protectReading(err))

		return
	}

	handler.respondProposal(w, r, http.StatusOK, workspace, id)
}

// carryProposal publishes the draft or makes the change through the same function a direct request uses. The gate
// settles the proposal inside that function's transaction.
func (handler *Handler) carryProposal(
	ctx context.Context,
	workspace uuid.UUID,
	id uuid.UUID,
	chosen *override,
) error {
	found, err := handler.findProposal(ctx, workspace, id)

	if err != nil {
		return err
	}

	// Repeating a publication whose response was lost succeeds, and an override is never applied twice.
	if found.State == generated.ProposalPublished && chosen == nil {
		return nil
	}

	if found.State != generated.ProposalOpen {
		return closedProposal()
	}

	ctx = context.WithValue(ctx, passKey{}, &pass{proposal: id, override: chosen})

	if found.DraftID != nil {
		origin := configuration.OriginUser

		if found.loop {
			origin = configuration.OriginLoop
		}

		_, err := handler.drafts.Publish(ctx, configuration.Request{
			Workspace: workspace,
			Draft:     *found.DraftID,
			Origin:    origin,
			Proposal:  id,
		})

		return err
	}

	return handler.runChange(ctx, workspace, *found.Change, nil)
}

// rehearseChange runs an administrative change up to the gate and undoes it, so a proposal describes exactly what
// carrying it out would do.
func (handler *Handler) rehearseChange(
	ctx context.Context,
	workspace uuid.UUID,
	change generated.ProposalChange,
) (access.Change, error) {
	trial := &pass{describing: true}
	ctx = context.WithValue(ctx, passKey{}, trial)

	unchanged := fault.Unprocessable("nothing_to_change", "This request would change nothing that policies govern.")
	err := handler.runChange(ctx, workspace, change, unchanged)

	if errors.Is(err, errDescribed) {
		return trial.change, nil
	}

	return access.Change{}, err
}

// runChange makes a change in a transaction that commits only when the conclusion is nil. A move or a restoration
// validates everything beneath the scope before it locks anything, so it opens its own transactions. The gate ends its
// trial run as well, and a move that would change nothing fails without the conclusion.
func (handler *Handler) runChange(
	ctx context.Context,
	workspace uuid.UUID,
	change generated.ProposalChange,
	conclusion error,
) error {
	if change.Action == generated.ActionScopeMove && change.ResourceID != nil && change.ParentID != nil {
		return handler.scopes.MoveScope(ctx, workspace, *change.ResourceID, *change.ParentID)
	}

	if change.Action == generated.ActionScopeRestore && change.ResourceID != nil && change.Restoration != nil {
		return handler.scopes.RestoreTree(ctx, workspace, *change.ResourceID, *change.Restoration)
	}

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := handler.performChange(ctx, tx, workspace, change); err != nil {
			return err
		}

		return conclusion
	})
}

func (handler *Handler) performChange(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	change generated.ProposalChange,
) error {
	resource := uuid.Nil

	if change.ResourceID != nil {
		resource = *change.ResourceID
	}

	var err error

	switch {
	case change.Action == generated.ActionPolicyCreate && change.Policy != nil:
		_, err = handler.addPolicy(ctx, tx, workspace, *change.Policy)
	case change.Action == generated.ActionPolicyUpdate && change.Update != nil:
		_, err = handler.changePolicy(ctx, tx, workspace, resource, *change.Update)
	case change.Action == generated.ActionPolicyDelete:
		err = handler.removePolicy(ctx, tx, workspace, resource)
	case change.Action == generated.ActionGrantCreate && change.Grant != nil:
		_, err = handler.members.AddGrant(ctx, tx, workspace, *change.Grant)
	case change.Action == generated.ActionGrantDelete:
		err = handler.members.RemoveGrant(ctx, tx, workspace, resource)
	case change.Action == generated.ActionMemberDelete:
		err = handler.members.RemoveMember(ctx, tx, workspace, resource)
	case change.Action == generated.ActionRetentionUpdate && change.Retention != nil:
		err = handler.records.ChangeRetention(ctx, tx, workspace, change.Retention.Days)
	case change.Action == generated.ActionContentRetention && change.ContentRetention != nil:
		err = handler.content.ChangeRetention(ctx, tx, workspace, *change.ContentRetention)
	case change.Action == generated.ActionAuditRestart && change.Restart != nil:
		err = handler.records.RestartChain(ctx, tx, workspace, *change.Restart)
	case change.Action == generated.ActionDestinationUpdate && change.Enabled != nil:
		_, err = handler.destinations.ChangeDestination(ctx, tx, workspace, resource, generated.DestinationUpdate{
			Enabled: change.Enabled,
		})
	case change.Action == generated.ActionDestinationDelete:
		err = handler.destinations.RemoveDestination(ctx, tx, workspace, resource)
	case change.Action == generated.ActionWebhookUpdate && change.Webhook != nil:
		_, err = handler.webhooks.ChangeWebhook(ctx, tx, workspace, resource, *change.Webhook)
	case change.Action == generated.ActionWebhookDelete:
		err = handler.webhooks.RemoveWebhook(ctx, tx, workspace, resource)
	case change.Action == generated.ActionMirrorUpdate && change.Mirror != nil:
		if change.Mirror.Credential != nil {
			return fault.Invalid("A change request cannot hold a credential. Send it to the mirror after the change was applied.")
		}

		_, err = handler.mirrors.ChangeMirror(ctx, tx, workspace, resource, *change.Mirror)
	case change.Action == generated.ActionMirrorDelete:
		err = handler.mirrors.RemoveMirror(ctx, tx, workspace, resource)
	case change.Action == generated.ActionRoleUpdate && change.Role != nil:
		_, err = handler.members.ChangeRole(ctx, tx, workspace, resource, *change.Role)
	case change.Action == generated.ActionMappingCreate && change.Mapping != nil:
		_, err = handler.members.AddMapping(ctx, tx, workspace, *change.Mapping)
	case change.Action == generated.ActionMappingDelete:
		err = handler.members.RemoveMapping(ctx, tx, workspace, resource)
	case change.Action == generated.ActionInstanceGrantCreate && change.InstanceGrant != nil:
		_, err = handler.members.AddInstanceGrant(ctx, tx, workspace, *change.InstanceGrant)
	case change.Action == generated.ActionGrantUpdate && change.GrantUpdate != nil:
		_, err = handler.members.ChangeGrant(ctx, tx, workspace, resource, *change.GrantUpdate)
	case change.Action == generated.ActionGroupUpdate && change.Group != nil:
		err = handler.groups.ChangeContents(ctx, tx, workspace, resource, *change.Group)
	case change.Action == generated.ActionScopeArchive && change.Archival != nil:
		err = handler.scopes.ArchiveTree(ctx, tx, workspace, resource, *change.Archival)
	case change.Action == generated.ActionScopeDelete && change.Confirmation != nil:
		err = handler.scopes.DeleteTree(ctx, tx, workspace, resource, *change.Confirmation)
	case change.Action == generated.ActionInstanceGrantDelete:
		err = handler.members.RemoveInstanceGrant(ctx, tx, workspace, resource)
	case change.Action == generated.ActionInstanceAccessApprove && change.Approval != nil:
		_, err = handler.members.ApproveRequests(ctx, tx, workspace, *change.Approval)
	case change.Action == generated.ActionQuotaCreate && change.Quota != nil:
		_, err = handler.limits.AddQuota(ctx, tx, workspace, *change.Quota)
	case change.Action == generated.ActionQuotaUpdate && change.QuotaUpdate != nil:
		_, err = handler.limits.ChangeQuota(ctx, tx, workspace, resource, *change.QuotaUpdate)
	case change.Action == generated.ActionQuotaDelete:
		err = handler.limits.RemoveQuota(ctx, tx, workspace, resource)
	default:
		err = fault.Invalid("The change lacks a property that its action needs.")
	}

	return err
}

func (handler *Handler) respondProposal(
	w http.ResponseWriter,
	r *http.Request,
	status int,
	workspace uuid.UUID,
	id uuid.UUID,
) {
	ctx := r.Context()
	found, err := handler.findProposal(ctx, workspace, id)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if found.State == generated.ProposalOpen {
		examined, err := handler.examineProposal(ctx, workspace, found)

		if err != nil {
			httpapi.Fail(w, r, protectReading(err))

			return
		}

		found.Readiness = &examined.readiness
	}

	open := found.State == generated.ProposalOpen

	if err := quotas.Present(ctx, handler.pool, workspace, found.Change, open); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, status, found.Proposal)
}

// examineProposal calculates readiness without storing it. Its digests are what the caller approves.
func (handler *Handler) examineProposal(
	ctx context.Context,
	workspace uuid.UUID,
	found record,
) (examination, error) {
	if found.DraftID != nil {
		return handler.examineDraft(ctx, matter{workspace: workspace, proposal: found.ID, draft: *found.DraftID})
	}

	// The submitter could make the change when they proposed it. A reviewer need not be able to.
	change, err := handler.rehearseChange(access.Attach(ctx, found.submitter(workspace)), workspace, *found.Change)

	var refused *fault.Error

	if errors.As(err, &refused) && refused.Status < http.StatusInternalServerError {
		blocked := examination{readiness: generated.ApprovalReadiness{
			Requirements: []generated.Requirement{},
			Blockers:     []generated.Blocker{{Code: refused.Code, Message: refused.Message}},
		}}

		blocked.readiness.Authors, err = findAuthors(ctx, handler.pool, matter{proposal: found.ID})

		return blocked, err
	}

	if err != nil {
		return examination{}, err
	}

	examined := examination{readiness: generated.ApprovalReadiness{Blockers: []generated.Blocker{}}}

	examined.matter, err = describeChange(change, found.ID)

	if err != nil {
		return examination{}, err
	}

	return handler.assessExamination(ctx, examined, func(tx pgx.Tx) ([]policy, error) {
		return ruleChange(ctx, tx, change)
	})
}

// examineDraft measures a draft, with or without a proposal. Without one, nobody can have approved it yet.
func (handler *Handler) examineDraft(ctx context.Context, subject matter) (examination, error) {
	review, err := handler.drafts.ReviewDraft(ctx, subject.workspace, subject.draft)

	if err != nil {
		return examination{}, err
	}

	subject.content = review.Content
	subject.impact = review.Impact
	subject.places = publicationPlaces(review.Publication)

	examined := examination{
		matter:    subject,
		readiness: generated.ApprovalReadiness{Blockers: describeBlockers(review)},
	}

	return handler.assessExamination(ctx, examined, func(tx pgx.Tx) ([]policy, error) {
		return rulePublication(ctx, tx, review.Publication)
	})
}

func (handler *Handler) assessExamination(
	ctx context.Context,
	examined examination,
	judge func(tx pgx.Tx) ([]policy, error),
) (examination, error) {
	options := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}

	err := pgx.BeginTxFunc(ctx, handler.pool, options, func(tx pgx.Tx) (err error) {
		examined.policies, err = judge(tx)

		if err != nil {
			return err
		}

		examined.readiness.Requirements, err = assessPolicies(ctx, tx, examined.matter, examined.policies)

		if err != nil {
			return err
		}

		examined.readiness.Authors, err = findAuthors(ctx, tx, examined.matter)

		return err
	})

	readiness := &examined.readiness

	readiness.Content = &examined.matter.content
	readiness.Impact = &examined.matter.impact
	readiness.Ready = len(readiness.Blockers) == 0 && len(unmetRequirements(readiness.Requirements)) == 0

	return examined, err
}

func describeBlockers(review configuration.Review) []generated.Blocker {
	blockers := []generated.Blocker{}

	for _, conflict := range review.Conflicts {
		message := "%s was published by someone else in revision %d."

		if conflict.EntryID == nil {
			message = "%s has another effect since an application or group moved in revision %d."
		}

		blockers = append(blockers, generated.Blocker{
			Code: "conflict", Message: fmt.Sprintf(message, conflict.Path, conflict.Revision),
		})
	}

	for _, violation := range review.Violations {
		blockers = append(blockers, generated.Blocker{Code: violation.Code, Message: violation.Message})
	}

	return blockers
}

// readableProposal keeps a proposal when the caller may read all of its draft, or when they submitted or may review an
// administrative change. Parameters are the caller's ID, the reading roles, and the reviewing roles, starting at first.
func readableProposal(ctx context.Context, first int) string {
	// ReadableDraft and Clause each take the caller's ID and one list of roles in consecutive parameters.
	reviewing := strings.ReplaceAll(
		access.ScopedClause(ctx, "p.scope_id", "p.environment_id", first),
		fmt.Sprintf("$%d::text[]", first+1),
		fmt.Sprintf("$%d::text[]", first+2),
	)

	return `(CASE WHEN p.draft_id IS NOT NULL THEN ` + configuration.ReadableDraft(ctx, first) + `
		ELSE p.submitter_id = $` + fmt.Sprint(first) + ` OR ` + reviewing + ` END)`
}

func (handler *Handler) findProposal(ctx context.Context, workspace uuid.UUID, id uuid.UUID) (record, error) {
	statement := describeProposal + " AND p.id = $2 AND " + readableProposal(ctx, 3)

	subject := access.Author(ctx).ID
	readers := access.Allowed(ctx, access.ConfigRead)
	reviewers := access.Allowed(ctx, access.ProposalReview)

	rows, err := handler.pool.Query(ctx, statement, workspace, id, subject, readers, reviewers)

	if err != nil {
		return record{}, fmt.Errorf("read proposal: %w", err)
	}

	found, err := pgx.CollectExactlyOneRow(rows, scanProposal)

	if errors.Is(err, pgx.ErrNoRows) {
		return record{}, fault.Missing("proposal")
	}

	if err != nil {
		return record{}, fmt.Errorf("read proposal: %w", err)
	}

	return found, access.Anywhere(ctx, handler.pool, workspace, access.ConfigRead)
}

func scanProposal(row pgx.CollectableRow) (record, error) {
	var found record

	submitter := &found.Submitter

	err := row.Scan(
		&found.ID,
		&found.Kind,
		&found.State,
		&found.Reason,
		&found.Tickets,
		&found.DraftID,
		&found.Title,
		&found.Revision,
		&found.Change,
		&submitter.Kind,
		&submitter.ID,
		&submitter.Name,
		&found.CreatedAt,
		&found.ClosedAt,
		&found.person,
		&found.loop,
	)

	return found, err
}

func (record record) submitter(workspace uuid.UUID) access.Principal {
	principal := access.Principal{
		Kind: string(record.Submitter.Kind), ID: *record.Submitter.ID, Name: record.Submitter.Name,
	}

	if principal.Kind == access.KindToken || principal.Kind == access.KindPlugin {
		principal.Owner = record.person
	}

	if principal.Kind == access.KindPlugin {
		principal.Activation = principal.ID
		principal.Workspace = workspace
	}

	return principal
}

// lockProposal takes the draft's lock first, as publication does, and refuses a proposal that is no longer open.
func lockProposal(ctx context.Context, tx pgx.Tx, matter matter) error {
	const draft = `
		SELECT 1 FROM drafts WHERE id = (SELECT draft_id FROM proposals WHERE workspace_id = $1 AND id = $2) FOR UPDATE`

	const proposal = "SELECT state FROM proposals WHERE workspace_id = $1 AND id = $2 FOR UPDATE"

	if _, err := tx.Exec(ctx, draft, matter.workspace, matter.proposal); err != nil {
		return fmt.Errorf("lock draft: %w", err)
	}

	var state generated.ProposalState

	if err := tx.QueryRow(ctx, proposal, matter.workspace, matter.proposal).Scan(&state); err != nil {
		return fmt.Errorf("lock proposal: %w", err)
	}

	if state != generated.ProposalOpen {
		return closedProposal()
	}

	return nil
}

// readPlaces finds where a proposal takes effect without measuring its outcome.
func readPlaces(ctx context.Context, tx pgx.Tx, matter matter) ([]access.Place, error) {
	const statement = `
		SELECT DISTINCT c.scope_id, c.environment_id FROM proposals p JOIN draft_changes c ON c.draft_id = p.draft_id
		WHERE p.id = $1
		UNION SELECT p.scope_id, p.environment_id FROM proposals p WHERE p.id = $1 AND p.scope_id IS NOT NULL`

	rows, err := tx.Query(ctx, statement, matter.proposal)

	if err != nil {
		return nil, fmt.Errorf("read proposal places: %w", err)
	}

	places, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (place access.Place, err error) {
		err = row.Scan(&place.Scope, &place.Environment)

		return place, err
	})

	if err != nil {
		return nil, fmt.Errorf("read proposal places: %w", err)
	}

	return places, nil
}

// requireSubmitter allows the person who submitted the proposal, with any of their tokens, and the draft's author.
func requireSubmitter(ctx context.Context, tx pgx.Tx, found record) error {
	const statement = "SELECT EXISTS (SELECT 1 FROM drafts WHERE id = $1 AND author_kind = $2 AND author_id = $3)"

	principal := access.Author(ctx)

	if found.person != uuid.Nil && (principal.Kind == access.KindUser || principal.Kind == access.KindToken) &&
		principal.Person() == found.person {
		return nil
	}

	var author bool

	if err := tx.QueryRow(ctx, statement, found.DraftID, principal.Kind, principal.ID).Scan(&author); err != nil {
		return fmt.Errorf("read draft author: %w", err)
	}

	if !author {
		return fault.Forbidden("Only the person who submitted the change request or wrote its draft can do this.")
	}

	return nil
}

func closedProposal() error {
	return fault.Conflict("proposal_closed", "This change request is no longer open.")
}

func changedMatter() error {
	return fault.Conflict("proposal_changed", "What you reviewed is no longer what would happen. Read it again.")
}

func checkText(text string) error {
	if strings.ContainsFunc(text, func(letter rune) bool {
		return unicode.IsControl(letter) && letter != '\n' && letter != '\t' && letter != '\r'
	}) {
		return fault.Invalid("Text cannot contain control characters.")
	}

	return nil
}
