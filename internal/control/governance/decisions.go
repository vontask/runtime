package governance

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/events"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// matter is one proposal or deployment as it stands now. An approval counts only while both digests still match.
type matter struct {
	workspace uuid.UUID

	proposal uuid.UUID

	deployment uuid.UUID

	// draft is set only while a draft has no proposal yet.
	draft uuid.UUID

	content string

	impact string

	// places are where a reviewer needs permission.
	places []access.Place

	administrative bool
}

// reviewer is a principal who approved or could approve, with the person behind it.
type reviewer struct {
	principal uuid.UUID

	person uuid.UUID
}

// standing is what decides whether approvals count right now.
type standing struct {
	approvals []reviewer

	eligible []reviewer

	authors []uuid.UUID

	overridden []generated.RequirementReference
}

// assessPolicies works out which requirements are met if the current principal carries the matter out. It reads
// nothing when no policy asks for approvals.
func assessPolicies(
	ctx context.Context,
	reader database.Source,
	matter matter,
	policies []policy,
) ([]generated.Requirement, error) {
	requirements := make([]generated.Requirement, len(policies))

	var known standing
	var err error

	if demandsApproval(policies) {
		known, err = loadStanding(ctx, reader, matter)

		if err != nil {
			return nil, err
		}
	}

	person := access.Current(ctx).Person()

	for index, policy := range policies {
		requirement := policy.describeRequirement()
		counted := countPeople(policy, known.approvals, known)

		requirement.Received = len(counted)
		requirement.Met = len(counted) >= policy.settings.Approvals

		if policy.settings.Approvals > 0 && policy.settings.Publisher && slices.Contains(counted, person) {
			requirement.Met = false
		}

		if !requirement.Met && slices.Contains(known.overridden, policy.reference()) {
			requirement.Met = true
			requirement.Overridden = &requirement.Met
		}

		requirements[index] = requirement
	}

	return requirements, nil
}

// countPeople returns each person once, however many of their tokens approved.
func countPeople(policy policy, candidates []reviewer, known standing) []uuid.UUID {
	people := []uuid.UUID{}

	for _, candidate := range candidates {
		if !slices.Contains(known.eligible, candidate) || slices.Contains(people, candidate.person) {
			continue
		}

		if policy.settings.Authors && slices.Contains(known.authors, candidate.person) {
			continue
		}

		if len(policy.settings.Reviewers) == 0 || slices.Contains(policy.settings.Reviewers, candidate.person) {
			people = append(people, candidate.person)
		}
	}

	return people
}

func loadStanding(ctx context.Context, reader database.Source, matter matter) (standing, error) {
	const approved = `
		SELECT DISTINCT actor_id, person_id FROM decisions
		WHERE (proposal_id = $1 OR deployment_id = $2) AND action = 'approved' AND content = $3 AND impact = $4`

	const overridden = `
		SELECT DISTINCT (item->>'policyId')::uuid, (item->>'version')::integer
		FROM decisions d CROSS JOIN LATERAL jsonb_array_elements(d.requirements) item
		WHERE d.deployment_id = $1 AND d.action = 'overridden' AND d.content = $2`

	var known standing

	rows, err := reader.Query(ctx, approved, matter.proposal, matter.deployment, matter.content, matter.impact)

	if err != nil {
		return standing{}, fmt.Errorf("read approvals: %w", err)
	}

	known.approvals, err = pgx.CollectRows(rows, scanReviewer)

	if err != nil {
		return standing{}, fmt.Errorf("read approvals: %w", err)
	}

	known.authors, err = findAuthors(ctx, reader, matter)

	if err != nil {
		return standing{}, err
	}

	known.eligible, err = findReviewers(ctx, reader, matter)

	if err != nil || matter.deployment == uuid.Nil {
		return known, err
	}

	rows, err = reader.Query(ctx, overridden, matter.deployment, matter.content)

	if err != nil {
		return standing{}, fmt.Errorf("read overrides: %w", err)
	}

	known.overridden, err = pgx.CollectRows(rows, func(
		row pgx.CollectableRow,
	) (item generated.RequirementReference, err error) {
		err = row.Scan(&item.PolicyID, &item.Version)

		return item, err
	})

	if err != nil {
		return standing{}, fmt.Errorf("read overrides: %w", err)
	}

	return known, nil
}

// findAuthors lists the people behind the matter. Everyone who edited the draft stays one, even when somebody else
// replaced their change.
func findAuthors(ctx context.Context, reader database.Source, matter matter) ([]uuid.UUID, error) {
	const statement = `
		WITH drafted AS (
			SELECT d.id, d.author_kind, d.author_id FROM drafts d
			WHERE d.id = $3 OR d.id = (SELECT p.draft_id FROM proposals p WHERE p.id = $1)
		), involved AS (
			SELECT p.submitter_kind AS kind, p.submitter_id AS id FROM proposals p WHERE p.id = $1
			UNION SELECT author_kind, author_id FROM drafted
			UNION SELECT c.kind, c.principal_id FROM drafted d JOIN draft_contributors c ON c.draft_id = d.id
			UNION SELECT author_kind, author_id FROM deployments WHERE id = $2
		)
		SELECT DISTINCT CASE WHEN i.kind = 'user' THEN i.id ELSE t.owner_id END
		FROM involved i LEFT JOIN tokens t ON t.id = i.id AND i.kind = 'token'
		WHERE i.kind = 'user' OR t.id IS NOT NULL`

	rows, err := reader.Query(ctx, statement, matter.proposal, matter.deployment, matter.draft)

	if err != nil {
		return nil, fmt.Errorf("read authors: %w", err)
	}

	found, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

	if err != nil {
		return nil, fmt.Errorf("read authors: %w", err)
	}

	return found, nil
}

// findReviewers lists everyone who may review at every place now. A token stops counting when it is revoked or
// expires, and with its owner when they leave the workspace.
func findReviewers(ctx context.Context, reader database.Source, matter matter) ([]reviewer, error) {
	const statement = `
		SELECT c.principal, c.person FROM (
			SELECT DISTINCT g.subject_id AS principal, coalesce(g.user_id, t.owner_id) AS person
			FROM grants g LEFT JOIN tokens t ON t.id = g.token_id
			WHERE g.workspace_id = $1 AND g.authority && $4::text[]
				AND (t.id IS NULL OR (t.revoked_at IS NULL AND (t.expires_at IS NULL OR t.expires_at > now())))
		) c
		JOIN members m ON m.workspace_id = $1 AND m.user_id = c.person
		WHERE NOT EXISTS (
			SELECT 1 FROM unnest($2::uuid[], $3::uuid[]) AS place (scope, environment)
			WHERE NOT EXISTS (
				SELECT 1 FROM grants held JOIN scopes covered ON covered.workspace_id = held.workspace_id
				WHERE held.workspace_id = $1 AND covered.id = place.scope AND held.scope_id = ANY (covered.lineage)
					AND held.subject_id = c.principal AND held.authority && $4::text[]
					AND (held.environment_id IS NULL OR held.environment_id = place.environment)
			)
		)`

	scopes := make([]uuid.UUID, len(matter.places))
	environments := make([]*uuid.UUID, len(matter.places))

	for index, place := range matter.places {
		scopes[index] = place.Scope
		environments[index] = place.Environment
	}

	roles := access.Allowed(ctx, access.ProposalReview)
	rows, err := reader.Query(ctx, statement, matter.workspace, scopes, environments, roles)

	if err != nil {
		return nil, fmt.Errorf("read reviewers: %w", err)
	}

	found, err := pgx.CollectRows(rows, scanReviewer)

	if err != nil {
		return nil, fmt.Errorf("read reviewers: %w", err)
	}

	return found, nil
}

func scanReviewer(row pgx.CollectableRow) (reviewer, error) {
	var found reviewer

	err := row.Scan(&found.principal, &found.person)

	return found, err
}

// admitApproval refuses an approval that no applicable policy could count, so nobody mistakes it for progress.
func admitApproval(ctx context.Context, reader database.Source, matter matter, policies []policy) error {
	if access.Current(ctx).Kind == access.KindPlugin {
		return fault.Forbidden("Only a person can approve a change.")
	}

	if !demandsApproval(policies) {
		return nil
	}

	known, err := loadStanding(ctx, reader, matter)

	if err != nil {
		return err
	}

	principal := access.Current(ctx)
	candidate := []reviewer{{principal: principal.ID, person: principal.Person()}}

	for _, policy := range policies {
		if policy.settings.Approvals > 0 && len(countPeople(policy, candidate, known)) > 0 {
			return nil
		}
	}

	return fault.New(
		403, "approval_not_counted",
		"Your approval would not count, because you are an author of this change or are not one of its reviewers.",
	)
}

// admitOverride needs a permission of its own at every place and an exact list of what is missing.
func admitOverride(
	ctx context.Context,
	tx pgx.Tx,
	matter matter,
	requirements []generated.Requirement,
	override override,
) error {
	if access.Current(ctx).Kind == access.KindPlugin {
		return fault.Forbidden("Only a person can override an approval requirement.")
	}

	if err := requirePlaces(ctx, tx, matter, access.GovernanceOverride); err != nil {
		return err
	}

	unmet := unmetRequirements(requirements)

	if len(unmet) == 0 {
		return fault.Conflict("override_unneeded", "Every requirement is met, so there is nothing to override.")
	}

	matching := len(unmet) == len(override.requirements)

	for _, requirement := range unmet {
		reference := generated.RequirementReference{PolicyID: requirement.PolicyID, Version: requirement.Version}
		matching = matching && slices.Contains(override.requirements, reference)
	}

	if !matching {
		return fault.Conflict(
			"requirements_changed", "The override must name exactly the unmet requirements. The details list them.",
		).Detailed(map[string]any{"requirements": unmet})
	}

	if !matter.administrative {
		return nil
	}

	return admitRecovery(ctx, tx, matter, unmet)
}

// admitRecovery lets an administrative change past a requirement only when too few people exist to ever meet it. An
// override would otherwise make administration policies pointless, because the same people hold both permissions.
func admitRecovery(ctx context.Context, tx pgx.Tx, matter matter, unmet []generated.Requirement) error {
	known, err := loadStanding(ctx, tx, matter)

	if err != nil {
		return err
	}

	person := access.Current(ctx).Person()

	for _, requirement := range unmet {
		rule := policy{settings: settings{Authors: requirement.SeparateAuthors}}

		if requirement.Reviewers != nil {
			rule.settings.Reviewers = *requirement.Reviewers
		}

		people := countPeople(rule, known.eligible, known)

		if requirement.SeparatePublisher {
			people = slices.DeleteFunc(people, func(other uuid.UUID) bool {
				return other == person
			})
		}

		if len(people) >= requirement.Approvals {
			return fault.Conflict(
				"approval_possible",
				"Enough people can approve this administrative change, so it cannot be overridden. Ask them to review it.",
			)
		}
	}

	return nil
}

// raiseAttention records an override and announces it separately, so a notification rule needs only one event type.
func raiseAttention(ctx context.Context, tx pgx.Tx, record audit.Record, override override) error {
	record.Details = map[string]any{"reason": override.reason, "unmetRequirements": override.requirements}

	if err := audit.Write(ctx, tx, record); err != nil {
		return err
	}

	return events.Append(ctx, tx, events.Event{
		Workspace:   record.Workspace,
		Type:        "attention.raised",
		Resource:    record.Resource,
		Scope:       record.Scope,
		Environment: record.Environment,
	})
}

func requirePlaces(ctx context.Context, reader database.Source, matter matter, permission access.Permission) error {
	for _, place := range matter.places {
		err := access.Require(ctx, reader, access.Request{
			Workspace:   matter.workspace,
			Permission:  permission,
			Scope:       place.Scope,
			Environment: place.Environment,
		})

		if err != nil {
			return err
		}
	}

	return nil
}

// auditRecord places the record at the only place concerned, or at the workspace root when there are several.
func (matter matter) auditRecord(action string) audit.Record {
	record := audit.Record{
		Workspace: matter.workspace, Action: action, Kind: "proposal", Resource: matter.proposal,
	}

	if matter.deployment != uuid.Nil {
		record.Kind = "deployment"
		record.Resource = matter.deployment
	}

	if len(matter.places) == 1 {
		record.Scope = matter.places[0].Scope
		record.Environment = matter.places[0].Environment
	}

	return record
}

func storeDecision(
	ctx context.Context,
	tx pgx.Tx,
	matter matter,
	action generated.DecisionAction,
	comment string,
	requirements []generated.RequirementReference,
) (generated.Decision, error) {
	const statement = `
		INSERT INTO decisions AS d (id, workspace_id, proposal_id, deployment_id, action, actor_kind, actor_id,
			actor_name, person_id, content, impact, comment, requirements)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		RETURNING ` + decisionColumns

	id, err := uuid.NewV7()

	if err != nil {
		return generated.Decision{}, fmt.Errorf("create decision ID: %w", err)
	}

	if requirements == nil {
		requirements = []generated.RequirementReference{}
	}

	actor := access.Current(ctx)

	rows, err := tx.Query(
		ctx, statement, id, matter.workspace, optionalValue(matter.proposal), optionalValue(matter.deployment), action,
		actor.Kind, actor.ID, actor.Name, actor.Person(), optionalValue(matter.content), optionalValue(matter.impact),
		optionalValue(comment), requirements,
	)

	if err != nil {
		return generated.Decision{}, fmt.Errorf("store decision: %w", err)
	}

	decision, err := pgx.CollectExactlyOneRow(rows, scanDecision)

	if err != nil {
		return generated.Decision{}, fmt.Errorf("store decision: %w", err)
	}

	return decision, nil
}

const decisionColumns = `d.id, d.action, d.actor_kind, nullif(d.actor_id, '00000000-0000-0000-0000-000000000000'),
	d.actor_name, d.person_id, d.comment, d.content, d.impact, d.requirements, d.created_at`

// listDecisions returns the history of one matter, oldest first.
func listDecisions(
	ctx context.Context,
	reader database.Source,
	matter matter,
	after *uuid.UUID,
	limit int,
) ([]generated.Decision, error) {
	const statement = `
		SELECT ` + decisionColumns + ` FROM decisions d
		WHERE (d.proposal_id = $1 OR d.deployment_id = $2) AND ($3::uuid IS NULL OR d.id > $3)
		ORDER BY d.id LIMIT $4`

	rows, err := reader.Query(ctx, statement, matter.proposal, matter.deployment, after, limit)

	if err != nil {
		return nil, fmt.Errorf("list decisions: %w", err)
	}

	decisions, err := pgx.CollectRows(rows, scanDecision)

	if err != nil {
		return nil, fmt.Errorf("list decisions: %w", err)
	}

	return decisions, nil
}

func scanDecision(row pgx.CollectableRow) (generated.Decision, error) {
	var decision generated.Decision

	err := row.Scan(
		&decision.ID,
		&decision.Action,
		&decision.Actor.Kind,
		&decision.Actor.ID,
		&decision.Actor.Name,
		&decision.PersonID,
		&decision.Comment,
		&decision.Content,
		&decision.Impact,
		&decision.Requirements,
		&decision.At,
	)

	return decision, err
}

func unmetRequirements(requirements []generated.Requirement) []generated.Requirement {
	unmet := []generated.Requirement{}

	for _, requirement := range requirements {
		if !requirement.Met {
			unmet = append(unmet, requirement)
		}
	}

	return unmet
}

func explainUnmet(unmet []generated.Requirement) string {
	if len(unmet) != 1 {
		return strconv.Itoa(len(unmet)) + " approval requirements are not met."
	}

	requirement := unmet[0]

	if requirement.Received >= requirement.Approvals {
		return "Somebody who did not approve this must carry it out."
	}

	wanted := "approvals that count"

	if requirement.Approvals == 1 {
		wanted = "approval that counts"
	}

	return fmt.Sprintf("This needs %d %s and has %d.", requirement.Approvals, wanted, requirement.Received)
}

// explainHold says what is missing and why an approval that was given no longer counts. Reviewers' names are part of the
// decision history, which everybody who can read the deployment can read as well.
func explainHold(
	ctx context.Context,
	reader database.Source,
	matter matter,
	unmet []generated.Requirement,
) (string, error) {
	const statement = `
		SELECT DISTINCT ON (d.actor_id) d.actor_id, d.person_id, d.actor_name,
			CASE WHEN t.revoked_at IS NOT NULL THEN 'the token was revoked'
				WHEN t.expires_at <= now() THEN 'the token expired'
				WHEN m.user_id IS NULL THEN 'the reviewer left the workspace'
				ELSE 'the reviewer may no longer review here' END
		FROM decisions d LEFT JOIN tokens t ON t.id = d.actor_id
		LEFT JOIN members m ON m.workspace_id = d.workspace_id AND m.user_id = d.person_id
		WHERE d.deployment_id = $1 AND d.action = 'approved' AND d.content = $2
		ORDER BY d.actor_id, d.id DESC`

	message := explainUnmet(unmet)
	rows, err := reader.Query(ctx, statement, matter.deployment, matter.content)

	if err != nil {
		return "", fmt.Errorf("read lapsed approvals: %w", err)
	}

	type approval struct {
		reviewer reviewer

		name string

		cause string
	}

	given, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (item approval, err error) {
		err = row.Scan(&item.reviewer.principal, &item.reviewer.person, &item.name, &item.cause)

		return item, err
	})

	if err != nil {
		return "", fmt.Errorf("read lapsed approvals: %w", err)
	}

	if len(given) == 0 {
		return message, nil
	}

	eligible, err := findReviewers(ctx, reader, matter)

	if err != nil {
		return "", err
	}

	for _, item := range given {
		if !slices.Contains(eligible, item.reviewer) {
			message += fmt.Sprintf(" The approval by %s no longer counts, because %s.", item.name, item.cause)
		}
	}

	return message, nil
}

func (policy policy) reference() generated.RequirementReference {
	return generated.RequirementReference{PolicyID: policy.id, Version: policy.version}
}

func referPolicies(policies []policy) []generated.RequirementReference {
	references := make([]generated.RequirementReference, len(policies))

	for index, policy := range policies {
		references[index] = policy.reference()
	}

	return references
}

func (policy policy) describeRequirement() generated.Requirement {
	requirement := generated.Requirement{
		PolicyID:          policy.id,
		Version:           policy.version,
		Kind:              policy.kind,
		ScopeID:           policy.scope,
		EnvironmentID:     policy.environment,
		Path:              optionalValue(policy.path),
		Mandatory:         policy.settings.Mandatory,
		Approvals:         policy.settings.Approvals,
		SeparateAuthors:   policy.settings.Authors,
		SeparatePublisher: policy.settings.Publisher,
		Met:               policy.settings.Approvals == 0,
	}

	if len(policy.settings.Reviewers) > 0 {
		requirement.Reviewers = &policy.settings.Reviewers
	}

	return requirement
}

func optionalValue[Value comparable](value Value) *Value {
	var zero Value

	if value == zero {
		return nil
	}

	return &value
}
