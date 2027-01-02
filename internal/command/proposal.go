package command

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var proposals = view[client.Proposal]{
	titles: []string{"ID", "KIND", "STATE", "READY", "TITLE", "SUBMITTER", "CREATED", "REASON"},
	row: func(item client.Proposal) []string {
		var ready string

		if item.Readiness != nil {
			ready = strconv.FormatBool(item.Readiness.Ready)
		}

		return []string{
			item.ID.String(), string(item.Kind), string(item.State), ready, optional(item.Title), item.Submitter.Name,
			moment(item.CreatedAt), item.Reason,
		}
	},
	name: func(item client.Proposal) string { return item.ID.String() },
}

// proposalDetails adds what a reviewer needs to name in an approval.
var proposalDetails = view[client.Proposal]{
	titles: []string{
		"ID", "KIND", "STATE", "SUBMITTER", "REASON", "TICKETS", "DRAFT ID", "ACTION", "REVISION", "READY", "CONTENT",
		"IMPACT", "QUOTA",
	},
	row: func(item client.Proposal) []string {
		var action, ready, content, impact, quota string

		if item.Change != nil {
			action = string(item.Change.Action)
			quota = describeSubject(item.Change.QuotaSubject)
		}

		if item.Readiness != nil {
			ready = strconv.FormatBool(item.Readiness.Ready)
			content = optional(item.Readiness.Content)
			impact = optional(item.Readiness.Impact)
		}

		return []string{
			item.ID.String(), string(item.Kind), string(item.State), item.Submitter.Name, item.Reason,
			strings.Join(item.Tickets, " "), optional(item.DraftID), action, optional(item.Revision), ready, content,
			impact, quota,
		}
	},
	name: proposals.name,
}

// describeSubject summarises what a quota change concerns, leaving out what the reader may not see.
func describeSubject(subject *client.QuotaSubject) string {
	if subject == nil {
		return ""
	}

	parts := []string{string(subject.Resource), "at " + cmp.Or(optional(subject.ScopePath), subject.ScopeID.String())}

	if subject.PrincipalKind != nil {
		name := cmp.Or(optional(subject.PrincipalName), optional(subject.PrincipalID), "hidden")
		parts = append(parts, "for "+string(*subject.PrincipalKind)+" "+name)
	}

	if subject.CurrentLimit != nil {
		parts = append(parts, "limit "+strconv.FormatInt(*subject.CurrentLimit, 10))
	}

	if subject.ProposedLimit != nil {
		parts = append(parts, "proposed "+strconv.FormatInt(*subject.ProposedLimit, 10))
	}

	if subject.Used != nil {
		parts = append(parts, "used "+strconv.FormatInt(*subject.Used, 10))
	}

	return strings.Join(parts, ", ")
}

var readinesses = view[client.ApprovalReadiness]{
	titles: []string{"READY", "CONTENT", "IMPACT"},
	row: func(item client.ApprovalReadiness) []string {
		return []string{strconv.FormatBool(item.Ready), optional(item.Content), optional(item.Impact)}
	},
	name: func(item client.ApprovalReadiness) string { return strconv.FormatBool(item.Ready) },
}

var decisions = view[client.Decision]{
	titles: []string{"AT", "ACTOR", "ACTION", "COMMENT"},
	row: func(item client.Decision) []string {
		return []string{moment(item.At), item.Actor.Name, string(item.Action), optional(item.Comment)}
	},
	name: func(item client.Decision) string { return item.ID.String() },
}

var approvals = view[client.DeploymentApproval]{
	titles: []string{"DEPLOYMENT ID", "STATE", "READY", "CONTENT", "IMPACT"},
	row: func(item client.DeploymentApproval) []string {
		readiness := item.Readiness

		return []string{
			item.DeploymentID.String(), string(item.State), strconv.FormatBool(readiness.Ready),
			optional(readiness.Content), optional(readiness.Impact),
		}
	},
	name: func(item client.DeploymentApproval) string { return item.DeploymentID.String() },
}

// verdict holds the flags of a decision.
type verdict struct {
	comment, reason string

	content, impact string

	requirements []string
}

func (choice *verdict) approval(cmd *cobra.Command) {
	flags := cmd.Flags()

	flags.StringVarP(&choice.comment, "message", "m", "", "comment kept with the approval")
	flags.StringVar(&choice.content, "content", "", "content digest you reviewed")
	flags.StringVar(&choice.impact, "impact", "", "impact digest you reviewed")
}

func (choice *verdict) override(cmd *cobra.Command) {
	flags := cmd.Flags()

	flags.StringVar(&choice.reason, "reason", "", "why this cannot wait for approval")
	flags.StringSliceVar(&choice.requirements, "requirement", nil,
		"unmet requirement to override, as <policy-id>@<version>, repeatable")
}

// endorse never looks the digests up, because that would approve something the reviewer has not seen.
func (choice *verdict) endorse() (client.ApprovalCreate, error) {
	body := client.ApprovalCreate{Content: choice.content, Impact: choice.impact}

	if body.Content == "" || body.Impact == "" {
		return body, usage("--content and --impact are required. Take them from the change you reviewed.")
	}

	if choice.comment != "" {
		body.Comment = &choice.comment
	}

	return body, nil
}

func (choice *verdict) bypass() (client.OverrideCreate, error) {
	body := client.OverrideCreate{Reason: choice.reason}

	if body.Reason == "" || len(choice.requirements) == 0 {
		return body, usage("--reason and every unmet --requirement are required.")
	}

	for _, reference := range choice.requirements {
		name, version, _ := strings.Cut(reference, "@")

		policy, err := uuid.Parse(name)

		if err != nil {
			return body, usage("--requirement must look like <policy-id>@<version>")
		}

		revision, err := strconv.Atoi(version)

		if err != nil {
			return body, usage("--requirement must look like <policy-id>@<version>")
		}

		body.Requirements = append(body.Requirements, client.RequirementReference{PolicyID: policy, Version: revision})
	}

	return body, nil
}

func (choice *verdict) remark() (client.CommentCreate, error) {
	if choice.comment == "" {
		return client.CommentCreate{}, usage("-m is required.")
	}

	return client.CommentCreate{Comment: choice.comment}, nil
}

// outstanding writes what still stands in the way to standard error.
func (cli *console) outstanding(readiness client.ApprovalReadiness) {
	for _, requirement := range readiness.Requirements {
		if requirement.Met {
			continue
		}

		cli.note("Unmet %s requirement %s@%d: %d of %d approvals.",
			requirement.Kind, requirement.PolicyID, requirement.Version, requirement.Received, requirement.Approvals)
	}

	for _, blocker := range readiness.Blockers {
		cli.note("Blocked by %s: %s", blocker.Code, blocker.Message)
	}
}

type dispatch func(ctx context.Context, api *client.Client, space, found uuid.UUID) (*http.Response, error)

// proposed builds a command that acts on one proposal and shows where it stands afterwards.
func (cli *console) proposed(use, short string, send dispatch) *cobra.Command {
	return leaf(use, short, 1, func(ctx context.Context, arguments []string) error {
		api, space, found, err := cli.located(ctx, arguments[0])

		if err != nil {
			return err
		}

		return cli.examine(send(ctx, api, space, found))
	})
}

func (cli *console) examine(response *http.Response, err error) error {
	item, err := fetch[client.Proposal](response, err)

	if err != nil {
		return err
	}

	if item.value.Readiness != nil {
		cli.outstanding(*item.value.Readiness)
	}

	return show(cli, proposalDetails, item)
}

func (cli *console) proposals() *cobra.Command {
	list, history := cli.proposalReads()

	get := cli.proposed("get <proposal-id>", "Show a change request and what it still needs.",
		func(ctx context.Context, api *client.Client, space, found uuid.UUID) (*http.Response, error) {
			return api.GetProposal(ctx, space, found)
		})

	publish := cli.proposed("publish <proposal-id>", "Publish an approved change request.",
		func(ctx context.Context, api *client.Client, space, found uuid.UUID) (*http.Response, error) {
			return api.PublishProposal(ctx, space, found)
		})

	cancel := cli.proposed("cancel <proposal-id>", "Withdraw a change request and reopen its draft.",
		func(ctx context.Context, api *client.Client, space, found uuid.UUID) (*http.Response, error) {
			return api.CancelProposal(ctx, space, found)
		})

	return group("proposal", "Submit, review, and publish changes that need approval.",
		list, get, history, cli.submit(), cli.request(), cli.proposalApprove(), cli.proposalReject(),
		cli.proposalComment(), cancel, publish, cli.proposalOverride())
}

func (cli *console) proposalReads() (*cobra.Command, *cobra.Command) {
	var state, kind string
	var examine bool

	list := listed(cli, "list", "List change requests, newest first.", 0, proposals,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params := &client.ListProposalsParams{Limit: limit, Cursor: cursor}

				if state != "" {
					params.State = new(client.ProposalState(state))
				}

				if kind != "" {
					params.Kind = new(client.ProposalKind(kind))
				}

				if examine {
					params.Readiness = &examine
				}

				return api.ListProposals(ctx, space, params)
			}, nil
		})

	list.Flags().StringVar(&state, "state", "", "open, published, rejected, or cancelled")
	list.Flags().StringVar(&kind, "kind", "", "publication or administration")
	list.Flags().BoolVar(&examine, "readiness", false, "also calculate whether each open change request is ready")

	history := listed(cli, "history <proposal-id>", "List every decision on a change request.", 1, decisions,
		func(ctx context.Context, arguments []string) (pager, error) {
			api, space, found, err := cli.located(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params := &client.ListProposalDecisionsParams{Limit: limit, Cursor: cursor}

				return api.ListProposalDecisions(ctx, space, found, params)
			}, nil
		})

	return list, history
}

func (cli *console) submit() *cobra.Command {
	var reason string
	var tickets []string

	cmd := leaf("submit <draft>", "Submit a draft for review.", 1,
		func(ctx context.Context, arguments []string) error {
			if reason == "" {
				return usage("--reason is required.")
			}

			api, space, found, err := cli.selection(ctx, arguments[0])

			if err != nil {
				return err
			}

			body := client.ProposalCreate{DraftID: &found, Reason: reason}

			if len(tickets) != 0 {
				body.Tickets = &tickets
			}

			return cli.examine(api.CreateProposal(ctx, space, body))
		})

	bindReason(cmd, &reason, &tickets)

	return cmd
}

func bindReason(cmd *cobra.Command, reason *string, tickets *[]string) {
	cmd.Flags().StringVar(reason, "reason", "", "why the change is needed")
	cmd.Flags().StringSliceVar(tickets, "ticket", nil, "reference to an external tracker, repeatable")
}

func (cli *console) request() *cobra.Command {
	var file, reason string
	var tickets []string

	cmd := leaf("request", "Open a change request for an administrative change, such as a policy, access, or audit setting.", 0,
		func(ctx context.Context, _ []string) error {
			if reason == "" {
				return usage("--reason is required.")
			}

			content, err := cli.source(file)

			if err != nil {
				return err
			}

			encoded, err := document(content)

			if err != nil {
				return err
			}

			var change client.ProposalChange

			if err := json.Unmarshal(encoded, &change); err != nil {
				return usage("The input is not a change request.")
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			body := client.ProposalCreate{Change: &change, Reason: reason}

			if len(tickets) != 0 {
				body.Tickets = &tickets
			}

			return cli.examine(api.CreateProposal(ctx, space, body))
		})

	cmd.Flags().StringVarP(&file, "file", "f", "", "JSON or YAML change, - for standard input")

	bindReason(cmd, &reason, &tickets)

	cmd.Example = "  echo '{action: policy.delete, resourceId: <policy-id>}' | runtime proposal request -f - --reason Old"

	return cmd
}

func (cli *console) proposalApprove() *cobra.Command {
	var choice verdict

	cmd := cli.proposed("approve <proposal-id>", "Approve exactly the content and impact you reviewed.",
		func(ctx context.Context, api *client.Client, space, found uuid.UUID) (*http.Response, error) {
			body, err := choice.endorse()

			if err != nil {
				return nil, err
			}

			return api.ApproveProposal(ctx, space, found, body)
		})

	choice.approval(cmd)

	return cmd
}

func (cli *console) proposalReject() *cobra.Command {
	var choice verdict

	cmd := cli.proposed("reject <proposal-id>", "Reject a change request and reopen its draft.",
		func(ctx context.Context, api *client.Client, space, found uuid.UUID) (*http.Response, error) {
			body, err := choice.remark()

			if err != nil {
				return nil, err
			}

			return api.RejectProposal(ctx, space, found, body)
		})

	cmd.Flags().StringVarP(&choice.comment, "message", "m", "", "why it was rejected")

	return cmd
}

func (cli *console) proposalComment() *cobra.Command {
	var choice verdict

	cmd := shown(cli, "comment <proposal-id>", "Comment on a change request.", 1, decisions,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			body, err := choice.remark()

			if err != nil {
				return nil, err
			}

			api, space, found, err := cli.located(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.CommentProposal(ctx, space, found, body)
		})

	cmd.Flags().StringVarP(&choice.comment, "message", "m", "", "the comment")

	return cmd
}

func (cli *console) proposalOverride() *cobra.Command {
	var choice verdict

	cmd := cli.proposed("override <proposal-id>", "Publish once in an emergency without the missing approvals.",
		func(ctx context.Context, api *client.Client, space, found uuid.UUID) (*http.Response, error) {
			body, err := choice.bypass()

			if err != nil {
				return nil, err
			}

			return api.OverrideProposal(ctx, space, found, body)
		})

	choice.override(cmd)

	return cmd
}

// approvals builds the deployment commands that concern approval.
func (cli *console) approvals() []*cobra.Command {
	var approval, refusal, bypass verdict

	examined := func(use, short string, send dispatch) *cobra.Command {
		return leaf(use, short, 1, func(ctx context.Context, arguments []string) error {
			api, space, found, err := cli.located(ctx, arguments[0])

			if err != nil {
				return err
			}

			item, err := fetch[client.DeploymentApproval](send(ctx, api, space, found))

			if err != nil {
				return err
			}

			cli.outstanding(item.value.Readiness)

			return show(cli, approvals, item)
		})
	}

	get := examined("approval <deployment-id>", "Show what a deployment still needs.",
		func(ctx context.Context, api *client.Client, space, found uuid.UUID) (*http.Response, error) {
			return api.GetDeploymentApproval(ctx, space, found)
		})

	approve := examined("approve <deployment-id>", "Approve exactly the release and settings you reviewed.",
		func(ctx context.Context, api *client.Client, space, found uuid.UUID) (*http.Response, error) {
			body, err := approval.endorse()

			if err != nil {
				return nil, err
			}

			return api.ApproveDeployment(ctx, space, found, body)
		})

	approval.approval(approve)

	reject := examined("reject <deployment-id>", "Reject and cancel a waiting deployment.",
		func(ctx context.Context, api *client.Client, space, found uuid.UUID) (*http.Response, error) {
			body, err := refusal.remark()

			if err != nil {
				return nil, err
			}

			return api.RejectDeployment(ctx, space, found, body)
		})

	reject.Flags().StringVarP(&refusal.comment, "message", "m", "", "why it was rejected")

	override := examined("override <deployment-id>", "Start once in an emergency without the missing approvals.",
		func(ctx context.Context, api *client.Client, space, found uuid.UUID) (*http.Response, error) {
			body, err := bypass.bypass()

			if err != nil {
				return nil, err
			}

			return api.OverrideDeployment(ctx, space, found, body)
		})

	bypass.override(override)

	start := shown(cli, "start <deployment-id>", "Start an approved deployment.", 1, deployments,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := cli.located(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.ResumeDeployment(ctx, space, found)
		})

	return []*cobra.Command{get, approve, reject, start, override}
}
