package governance

import (
	"context"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// historyLimit bounds the decisions returned with a deployment, which rarely has more than a handful.
const historyLimit = 1000

// appraisal is a deployment as the gate sees it.
type appraisal struct {
	state generated.DeploymentState

	matter matter

	policies []policy

	requirements []generated.Requirement

	authors []uuid.UUID
}

func (handler *Handler) GetDeploymentApproval(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.DeploymentPath,
) {
	handler.respondDeployment(w, r, workspace, id)
}

func (handler *Handler) ApproveDeployment(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.DeploymentPath,
) {
	ctx := r.Context()

	var body generated.ApprovalCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	comment := ""

	if body.Comment != nil {
		comment = *body.Comment
	}

	if err := checkText(comment); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		appraised, err := appraiseDeployment(ctx, tx, workspace, id, access.ProposalReview)

		if err != nil {
			return err
		}

		matter := appraised.matter

		if appraised.state != generated.DeploymentStateAwaitingApproval {
			return startedDeployment()
		}

		if matter.content != body.Content || matter.impact != body.Impact {
			return changedMatter()
		}

		if err := admitApproval(ctx, tx, matter, appraised.policies); err != nil {
			return err
		}

		if _, err := storeDecision(ctx, tx, matter, generated.DecisionApproved, comment, nil); err != nil {
			return err
		}

		record := matter.auditRecord("deployment.approved")
		record.Details = map[string]any{"content": matter.content}
		record.Policies = describePolicies(appraised.policies)

		return audit.Write(ctx, tx, record)
	})

	if err != nil {
		httpapi.Fail(w, r, protectReading(err))

		return
	}

	handler.respondDeployment(w, r, workspace, id)
}

func (handler *Handler) RejectDeployment(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.DeploymentPath,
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

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		appraised, err := appraiseDeployment(ctx, tx, workspace, id, access.ProposalReview)

		if err != nil {
			return err
		}

		if err := handler.rollouts.DeclineDeployment(ctx, tx, workspace, id); err != nil {
			return err
		}

		_, err = storeDecision(ctx, tx, appraised.matter, generated.DecisionRejected, body.Comment, nil)

		if err != nil {
			return err
		}

		return audit.Write(ctx, tx, appraised.matter.auditRecord("deployment.rejected"))
	})

	if err != nil {
		httpapi.Fail(w, r, protectReading(err))

		return
	}

	handler.respondDeployment(w, r, workspace, id)
}

// OverrideDeployment stores the override, which the gate then finds when the deployment starts and at every claim. It
// covers only the policy versions it names, so a policy tightened later holds the deployment again.
func (handler *Handler) OverrideDeployment(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.DeploymentPath,
) {
	ctx := r.Context()

	var body generated.OverrideCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := checkText(body.Reason); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	chosen := override{reason: body.Reason, requirements: body.Requirements}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		appraised, err := appraiseDeployment(ctx, tx, workspace, id, access.DeploymentCreate)

		if err != nil {
			return err
		}

		matter := appraised.matter

		if appraised.state != generated.DeploymentStateAwaitingApproval {
			return startedDeployment()
		}

		if err := admitOverride(ctx, tx, matter, appraised.requirements, chosen); err != nil {
			return err
		}

		_, err = storeDecision(ctx, tx, matter, generated.DecisionOverridden, chosen.reason, chosen.requirements)

		if err != nil {
			return err
		}

		record := matter.auditRecord("governance.overridden")
		record.Policies = describePolicies(appraised.policies)

		if err := raiseAttention(ctx, tx, record, chosen); err != nil {
			return err
		}

		return handler.rollouts.LaunchDeployment(ctx, tx, workspace, id)
	})

	if err != nil {
		httpapi.Fail(w, r, protectReading(err))

		return
	}

	handler.respondDeployment(w, r, workspace, id)
}

func (handler *Handler) respondDeployment(
	w http.ResponseWriter,
	r *http.Request,
	workspace uuid.UUID,
	id uuid.UUID,
) {
	ctx := r.Context()
	response := generated.DeploymentApproval{DeploymentID: id}

	options := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}

	err := pgx.BeginTxFunc(ctx, handler.pool, options, func(tx pgx.Tx) error {
		appraised, err := appraiseDeployment(ctx, tx, workspace, id, access.OperationRead)

		if err != nil {
			return err
		}

		matter := appraised.matter

		response.State = appraised.state
		response.Readiness = generated.ApprovalReadiness{
			Ready:        len(unmetRequirements(appraised.requirements)) == 0,
			Content:      &matter.content,
			Impact:       &matter.impact,
			Authors:      appraised.authors,
			Requirements: appraised.requirements,
			Blockers:     []generated.Blocker{},
		}

		response.Decisions, err = listDecisions(ctx, tx, matter, nil, historyLimit)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, protectReading(err))

		return
	}

	httpapi.Respond(w, r, http.StatusOK, response)
}

func appraiseDeployment(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	permission access.Permission,
) (appraisal, error) {
	candidate, state, err := fleet.DescribeCandidate(ctx, tx, workspace, id)

	if err != nil {
		return appraisal{}, err
	}

	request := access.Request{
		Workspace:   workspace,
		Permission:  permission,
		Scope:       candidate.Application,
		Environment: &candidate.Environment,
	}

	if err := requireResource(ctx, tx, request, "deployment"); err != nil {
		return appraisal{}, err
	}

	appraised := appraisal{state: generated.DeploymentState(state)}

	appraised.matter, err = describeCandidate(candidate)

	if err != nil {
		return appraisal{}, err
	}

	appraised.policies, err = ruleDeployment(ctx, tx, candidate)

	if err != nil {
		return appraisal{}, err
	}

	appraised.requirements, err = assessPolicies(ctx, tx, appraised.matter, appraised.policies)

	if err != nil {
		return appraisal{}, err
	}

	appraised.authors, err = findAuthors(ctx, tx, appraised.matter)

	return appraised, err
}

func startedDeployment() error {
	return fault.Conflict("deployment_started", "The deployment has already started or finished.")
}
