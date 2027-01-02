// Package governance decides whether a change may be published, deployed, or made to a workspace's administration.
package governance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/release"
)

// Gate judges every publication, deployment, and administrative change inside the transaction that makes it. It keeps
// no state, so a decision always uses the policies and approvals of that moment.
type Gate struct{}

var (
	_ configuration.Gate = Gate{}
	_ fleet.Gate         = Gate{}
	_ access.Gate        = Gate{}
)

// errDescribed ends a trial run of an administrative change once the gate has seen it. The transaction rolls back.
var errDescribed = errors.New("the change was only described")

// pass travels with the context while a proposal is carried out, so the gate knows whose approvals to look for. Only
// this package can attach one.
type pass struct {
	proposal uuid.UUID

	// describing asks the gate to store the change and stop.
	describing bool

	change access.Change

	override *override
}

// override names exactly the requirements that somebody chose to go without.
type override struct {
	reason string

	requirements []generated.RequirementReference
}

type passKey struct{}

// AdmitPublication implements configuration.Gate.
func (gate Gate) AdmitPublication(
	ctx context.Context,
	tx pgx.Tx,
	publication configuration.Publication,
) ([]map[string]any, error) {
	policies, err := rulePublication(ctx, tx, publication)

	if err != nil {
		return nil, protectReading(err)
	}

	if publication.Proposal == uuid.Nil {
		if err := refuseDirect(policies); err != nil {
			return describePolicies(policies), err
		}

		err := announceLapses(ctx, tx, publication.Workspace, uuid.Nil, false)

		return describePolicies(policies), protectReading(err)
	}

	carried, _ := ctx.Value(passKey{}).(*pass)

	if carried == nil || carried.proposal != publication.Proposal {
		return nil, fault.Forbidden("Publish this draft by publishing its change request.")
	}

	matter := matter{
		workspace: publication.Workspace,
		proposal:  publication.Proposal,
		content:   publication.Content,
		impact:    publication.Impact,
		places:    publicationPlaces(publication),
	}

	err = settleProposal(ctx, tx, carried, matter, policies, publication.Draft)

	if err == nil {
		err = announceLapses(ctx, tx, publication.Workspace, publication.Proposal, false)
	}

	return describePolicies(policies), protectReading(err)
}

// AdmitChange implements access.Gate.
func (gate Gate) AdmitChange(ctx context.Context, tx pgx.Tx, change access.Change) error {
	change, err := nameRoot(ctx, tx, change)

	if err != nil {
		return protectReading(err)
	}

	carried, _ := ctx.Value(passKey{}).(*pass)

	if carried != nil && carried.describing {
		carried.change = change

		return errDescribed
	}

	policies, err := ruleChange(ctx, tx, change)

	if err != nil {
		return protectReading(err)
	}

	proposal := uuid.Nil

	if carried == nil {
		err = refuseDirect(policies)
	} else {
		var matter matter

		proposal = carried.proposal
		matter, err = describeChange(change, proposal)

		if err == nil {
			err = settleProposal(ctx, tx, carried, matter, policies, uuid.Nil)
		}
	}

	if err == nil && affectsReview(change) {
		err = announceLapses(ctx, tx, change.Workspace, proposal, true)
	}

	return protectReading(err)
}

// Judge implements fleet.Gate.
func (gate Gate) Judge(ctx context.Context, tx pgx.Tx, candidate fleet.Candidate) (fleet.Ruling, error) {
	policies, err := ruleDeployment(ctx, tx, candidate)

	if err != nil {
		return fleet.Ruling{}, err
	}

	ruling := fleet.Ruling{Decision: fleet.DecisionAllow, Policies: describePolicies(policies)}

	if !demandsApproval(policies) {
		return ruling, nil
	}

	matter, err := describeCandidate(candidate)

	if err != nil {
		return fleet.Ruling{}, err
	}

	requirements, err := assessPolicies(ctx, tx, matter, policies)

	if err != nil {
		return fleet.Ruling{}, err
	}

	if unmet := unmetRequirements(requirements); len(unmet) > 0 {
		ruling.Decision = fleet.DecisionHold
		ruling.Message, err = explainHold(ctx, tx, matter, unmet)
	}

	return ruling, err
}

// rulePublication combines the policies of every place the draft changes with those of every application, environment,
// and path whose outcome it alters.
func rulePublication(ctx context.Context, tx pgx.Tx, publication configuration.Publication) ([]policy, error) {
	scopes := []uuid.UUID{}

	for _, place := range publication.Places {
		scopes = append(scopes, place.Scope)
	}

	for _, outcome := range publication.Outcomes {
		if !slices.Contains(scopes, outcome.Application) {
			scopes = append(scopes, outcome.Application)
		}
	}

	book, err := loadRules(ctx, tx, publication.Workspace, scopes, generated.PolicyPublication)

	if err != nil {
		return nil, err
	}

	found := collection{}

	if len(book.policies) == 0 {
		return nil, nil
	}

	for _, place := range publication.Places {
		found.addPlace(
			book, generated.PolicyPublication, access.Place{Scope: place.Scope, Environment: place.Environment}, place.Path,
		)

		// Outcomes leave out archived environments. Restoring one must not reveal content its policies never saw.
		for _, stage := range book.environments {
			if stage.archived && (place.Environment == nil || *place.Environment == stage.id) {
				covered := access.Place{Scope: place.Scope, Environment: &stage.id}

				found.addBranch(book, generated.PolicyPublication, covered, place.Path)
			}
		}
	}

	for _, outcome := range publication.Outcomes {
		affected := access.Place{Scope: outcome.Application, Environment: &outcome.Environment}

		found.addPlace(book, generated.PolicyPublication, affected, outcome.Path)
	}

	return found.listPolicies(), nil
}

// ruleChange combines the administration policies of every place the change reaches. A scope move can also leave
// policies of any kind behind, so it takes all of those above it, beneath it, and at its destination.
func ruleChange(ctx context.Context, tx pgx.Tx, change access.Change) ([]policy, error) {
	scopes := []uuid.UUID{}

	for _, place := range change.Places {
		scopes = append(scopes, place.Scope)
	}

	kinds := []generated.PolicyKind{generated.PolicyAdministration}

	if change.Relocates {
		kinds = nil
	}

	book, err := loadRules(ctx, tx, change.Workspace, scopes, kinds...)

	if err != nil {
		return nil, err
	}

	found := collection{}

	if change.Relocates {
		moved := change.Places[0].Scope

		for _, policy := range book.policies {
			beneath := slices.Contains(book.lineages[policy.scope], moved)

			if beneath || slices.ContainsFunc(scopes, func(scope uuid.UUID) bool {
				return slices.Contains(book.lineages[scope], policy.scope)
			}) {
				found[policy.id] = policy
			}
		}

		return found.listPolicies(), nil
	}

	for _, place := range change.Places {
		found.addBranch(book, generated.PolicyAdministration, place, "")
	}

	return found.listPolicies(), nil
}

func ruleDeployment(ctx context.Context, tx pgx.Tx, candidate fleet.Candidate) ([]policy, error) {
	scopes := []uuid.UUID{candidate.Application}
	book, err := loadRules(ctx, tx, candidate.Workspace, scopes, generated.PolicyDeployment)

	if err != nil {
		return nil, err
	}

	found := collection{}
	place := access.Place{Scope: candidate.Application, Environment: &candidate.Environment}

	found.addPlace(book, generated.PolicyDeployment, place, "")

	return found.listPolicies(), nil
}

// settleProposal closes the proposal in the transaction that carries it out, or refuses.
func settleProposal(
	ctx context.Context,
	tx pgx.Tx,
	carried *pass,
	matter matter,
	policies []policy,
	draft uuid.UUID,
) error {
	const lock = `
		SELECT state, coalesce(draft_id, '00000000-0000-0000-0000-000000000000') FROM proposals
		WHERE workspace_id = $1 AND id = $2 FOR UPDATE`

	const finish = "UPDATE proposals SET state = 'published', closed_at = now() WHERE id = $1"

	var state generated.ProposalState
	var subject uuid.UUID

	if err := tx.QueryRow(ctx, lock, matter.workspace, matter.proposal).Scan(&state, &subject); err != nil {
		return fmt.Errorf("lock proposal: %w", err)
	}

	if subject != draft {
		return fault.Forbidden("This change request belongs to another draft.")
	}

	if state != generated.ProposalOpen {
		return closedProposal()
	}

	requirements, err := assessPolicies(ctx, tx, matter, policies)

	if err != nil {
		return err
	}

	action, audited := generated.DecisionPublished, "proposal.published"
	comment := ""

	if carried.override != nil {
		if err := admitOverride(ctx, tx, matter, requirements, *carried.override); err != nil {
			return err
		}

		action, audited, comment = generated.DecisionOverridden, "governance.overridden", carried.override.reason
	} else if unmet := unmetRequirements(requirements); len(unmet) > 0 {
		return refuseUnmet(unmet)
	}

	if _, err := tx.Exec(ctx, finish, matter.proposal); err != nil {
		return fmt.Errorf("close proposal: %w", err)
	}

	decided := referPolicies(policies)

	if carried.override != nil {
		decided = carried.override.requirements
	}

	if _, err := storeDecision(ctx, tx, matter, action, comment, decided); err != nil {
		return err
	}

	record := matter.auditRecord(audited)
	record.Policies = describePolicies(policies)

	if carried.override == nil {
		return audit.Write(ctx, tx, record)
	}

	return raiseAttention(ctx, tx, record, *carried.override)
}

// refuseDirect allows a change that no policy asks an approval for.
func refuseDirect(policies []policy) error {
	if !demandsApproval(policies) {
		return nil
	}

	requirements := []generated.Requirement{}

	for _, policy := range policies {
		if policy.settings.Approvals > 0 {
			requirements = append(requirements, policy.describeRequirement())
		}
	}

	return refuseUnmet(requirements)
}

func refuseUnmet(unmet []generated.Requirement) error {
	refused := fault.New(403, "approval_required", explainUnmet(unmet))

	return refused.Detailed(map[string]any{"requirements": unmet})
}

// protectReading reports a failure to read or store governance state as unreadable policy, never as its absence.
func protectReading(err error) error {
	var refused *fault.Error

	if err == nil || errors.As(err, &refused) || errors.Is(err, errDescribed) {
		return err
	}

	return fault.Unavailable(
		"policy_unavailable", "The policy or its approvals could not be read, so nothing was changed. Try again.", err,
	)
}

// nameRoot replaces a zero scope, which stands for the workspace root.
func nameRoot(ctx context.Context, tx pgx.Tx, change access.Change) (access.Change, error) {
	change.Places = slices.Clone(change.Places)

	for index, place := range change.Places {
		if place.Scope != uuid.Nil {
			continue
		}

		err := tx.QueryRow(ctx, "SELECT root_scope_id FROM workspaces WHERE id = $1", change.Workspace).
			Scan(&change.Places[index].Scope)

		if err != nil {
			return access.Change{}, fmt.Errorf("read root scope: %w", err)
		}
	}

	return change, nil
}

func describeChange(change access.Change, proposal uuid.UUID) (matter, error) {
	content, err := hashDocument(map[string]any{
		"action":   change.Action,
		"resource": change.Resource,
		"places":   change.Places,
		"content":  change.Content,
	})

	impact := change.Impact

	if impact == "" {
		impact = content
	}

	return matter{
		workspace:      change.Workspace,
		proposal:       proposal,
		content:        content,
		impact:         impact,
		places:         change.Places,
		administrative: true,
	}, err
}

func describeCandidate(candidate fleet.Candidate) (matter, error) {
	content, err := hashDocument(map[string]any{
		"release":  candidate.Digest,
		"target":   candidate.Target,
		"settings": candidate.Settings,
	})

	return matter{
		workspace:  candidate.Workspace,
		deployment: candidate.Deployment,
		content:    content,
		impact:     content,
		places:     []access.Place{{Scope: candidate.Application, Environment: &candidate.Environment}},
	}, err
}

func publicationPlaces(publication configuration.Publication) []access.Place {
	var places []access.Place

	for _, changed := range publication.Places {
		place := access.Place{Scope: changed.Scope, Environment: changed.Environment}

		if !slices.ContainsFunc(places, place.Equals) {
			places = append(places, place)
		}
	}

	return places
}

func hashDocument(document any) (string, error) {
	encoded, err := json.Marshal(document)

	if err != nil {
		return "", fmt.Errorf("encode digest input: %w", err)
	}

	return release.HashContent(encoded), nil
}
