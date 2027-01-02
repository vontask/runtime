package mcp

import (
	"context"
	"net/http"

	"github.com/vontask/runtime/internal/client"
)

type submitInput struct {
	Draft     string   `json:"draft" jsonschema:"draft ID"`
	Reason    string   `json:"reason" jsonschema:"why the change should be made"`
	Workspace string   `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	Tickets   []string `json:"tickets,omitempty" jsonschema:"external ticket references"`
}

type proposalInput struct {
	Proposal  string `json:"proposal" jsonschema:"change request ID"`
	Workspace string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
}

type decideInput struct {
	Kind      string `json:"kind" jsonschema:"what is being decided"`
	Reference string `json:"id" jsonschema:"change request or deployment ID"`
	Decision  string `json:"decision" jsonschema:"approve, reject, or comment (comment is for change requests only)"`
	Content   string `json:"content,omitempty" jsonschema:"to approve: the content digest you reviewed"`
	Impact    string `json:"impact,omitempty" jsonschema:"to approve: the impact digest you reviewed"`
	Comment   string `json:"comment,omitempty" jsonschema:"required to reject or comment"`
	Workspace string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
}

type policyInput struct {
	Kind      string `json:"kind,omitempty" jsonschema:"policy kind, required with an application, group, or workspace"`
	Scope     string `json:"scope,omitempty" jsonschema:"application, group, or workspace path or ID, to show what applies there"`
	Path      string `json:"path,omitempty" jsonschema:"file path or variable name, with an application, group, or workspace"`
	Cursor    string `json:"cursor,omitempty" jsonschema:"nextCursor of the previous page"`
	Limit     int    `json:"limit,omitempty" jsonschema:"page size, default 25"`
	Workspace string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`

	Environment string `json:"environment,omitempty" jsonschema:"environment slug or ID, with an application, group, or workspace"`
}

func (link *bridge) governance() {
	register(link, "inspect_proposal",
		"Show a change request, the digests and requirements of its approval, its changes, and its decisions.",
		reads, nil, bounded(link, link.proposal))

	register(link, "read_policies",
		"List policies, or with an application, group, or workspace and kind show which apply there. They cover approval, live changes, detection of "+
			"credentials, and protected paths.",
		reads, choices[policyInput](map[string][]string{
			"kind": {"publication", "deployment", "administration", "loop", "detection", "protected"},
		}), bounded(link, link.policies))

	register(link, "submit_proposal", "Submit a draft for review. It is published only through the change request.",
		adds, nil, bounded(link, link.submit))

	register(link, "decide",
		"Approve, reject, or comment on a change request, or approve or reject a waiting deployment, as the owner of your "+
			"token. Rejecting closes a change request or cancels a deployment. Only decide when the user asked you to.",
		replaces, choices[decideInput](map[string][]string{
			"kind":     {"proposal", "deployment"},
			"decision": {"approve", "reject", "comment"},
		}), bounded(link, link.decide))

	register(link, "publish_proposal", "Publish an approved change request as the next revision.",
		replaces, nil, bounded(link, link.accept))
}

func (link *bridge) proposal(ctx context.Context, input proposalInput) (report, error) {
	result := report{Record: map[string]any{}, Related: map[string]any{}, Notice: notice}

	space, found, err := link.target(ctx, input.Workspace, "proposal", input.Proposal)

	if err != nil {
		return result, err
	}

	result.Record, err = record(link.api.GetProposal(ctx, space, found))

	if err != nil {
		return result, err
	}

	params := &client.ListProposalDecisionsParams{}

	result.Related["decisions"], err = record(link.api.ListProposalDecisions(ctx, space, found, params))

	if err != nil {
		return result, err
	}

	draft, _ := result.Record["draftId"].(string)

	if draft == "" {
		return result, nil
	}

	parsed, err := identifier("draft", draft)

	if err != nil {
		return result, err
	}

	result.Related["changes"], err = record(link.api.ListChanges(ctx, space, parsed, &client.ListChangesParams{}))

	return result, err
}

func (link *bridge) policies(ctx context.Context, input policyInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	space, err := link.workspace(ctx, input.Workspace)

	if err != nil {
		return result, err
	}

	if input.Scope == "" {
		items, err := gather(func(limit *int, cursor *string) (*http.Response, error) {
			params := &client.ListPoliciesParams{Limit: limit, Cursor: cursor}

			if input.Kind != "" {
				kind := client.PolicyKind(input.Kind)

				params.Kind = &kind
			}

			return link.api.ListPolicies(ctx, space, params)
		}, input.Limit, input.Cursor, nil)

		result.Record["items"] = items.Items

		if items.Cursor != "" {
			result.Record["nextCursor"] = items.Cursor
		}

		return result, err
	}

	if input.Kind == "" {
		return result, invalid("Name the policy kind to see what applies at an application, group, or workspace.")
	}

	params := &client.GetEffectivePolicyParams{Kind: client.PolicyKind(input.Kind)}

	if params.ScopeID, err = link.scope(ctx, space, input.Scope); err != nil {
		return result, err
	}

	if input.Environment != "" {
		stage, err := link.environment(ctx, space, input.Environment)

		if err != nil {
			return result, err
		}

		params.EnvironmentID = &stage
	}

	if input.Path != "" {
		params.Path = &input.Path
	}

	result.Record, err = record(link.api.GetEffectivePolicy(ctx, space, params))

	return result, err
}

func (link *bridge) submit(ctx context.Context, input submitInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	space, draft, err := link.target(ctx, input.Workspace, "draft", input.Draft)

	if err != nil {
		return result, err
	}

	body := client.ProposalCreate{DraftID: &draft, Reason: input.Reason}

	if len(input.Tickets) > 0 {
		body.Tickets = &input.Tickets
	}

	result.Record, err = record(link.api.CreateProposal(ctx, space, body))
	result.Next = "Reviewers inspect and approve the change request; call publish_proposal once they have."

	return result, err
}

func (link *bridge) decide(ctx context.Context, input decideInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	if input.Decision == "approve" && (input.Content == "" || input.Impact == "") {
		return result, invalid(
			"Approving requires the content and impact digests you reviewed; use inspect to read them first.",
		)
	}

	if input.Decision != "approve" && input.Comment == "" {
		return result, invalid("A comment is required to reject or to comment.")
	}

	if input.Decision == "comment" && input.Kind == "deployment" {
		return result, invalid("Deployments take no comments. Approve or reject.")
	}

	space, found, err := link.target(ctx, input.Workspace, input.Kind, input.Reference)

	if err != nil {
		return result, err
	}

	approval := client.ApprovalCreate{Content: input.Content, Impact: input.Impact}

	if input.Comment != "" {
		approval.Comment = &input.Comment
	}

	remark := client.CommentCreate{Comment: input.Comment}

	switch {
	case input.Kind == "deployment" && input.Decision == "approve":
		result.Record, err = record(link.api.ApproveDeployment(ctx, space, found, approval))
		result.Next = "Once every requirement is met, start it with control."
	case input.Kind == "deployment":
		result.Record, err = record(link.api.RejectDeployment(ctx, space, found, remark))
	case input.Decision == "approve":
		result.Record, err = record(link.api.ApproveProposal(ctx, space, found, approval))
	case input.Decision == "reject":
		result.Record, err = record(link.api.RejectProposal(ctx, space, found, remark))
	default:
		result.Record, err = record(link.api.CommentProposal(ctx, space, found, remark))
	}

	return result, err
}

func (link *bridge) accept(ctx context.Context, input proposalInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	space, found, err := link.target(ctx, input.Workspace, "proposal", input.Proposal)

	if err != nil {
		return result, err
	}

	result.Record, err = record(link.api.PublishProposal(ctx, space, found))

	return result, err
}
