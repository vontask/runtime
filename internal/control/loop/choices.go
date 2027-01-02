package loop

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/governance"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/protections"
	"github.com/vontask/runtime/internal/patch"
	"github.com/vontask/runtime/internal/resolve"
)

// chosenStage tells of a request g whether a person is waiting for its answer.
const chosenStage = `EXISTS (
	SELECT 1 FROM credential_decisions d WHERE d.change_id = g.change_id AND d.reference = g.reference
		AND d.state = 'waiting' AND d.decision IN ('adopt', 'rotate')
)`

// choice is a stored decision about one credential.
type choice struct {
	ID uuid.UUID `db:"id"`

	Workspace uuid.UUID `db:"workspace_id"`

	Change uuid.UUID `db:"change_id"`

	// Batch joins everything that one request decided for one target, which becomes one revision or proposal.
	Batch uuid.UUID `db:"batch_id"`

	Reference string `db:"reference"`

	Key []string `db:"key"`

	Digest string `db:"digest"`

	Decision generated.LoopCredentialChoice `db:"decision"`

	Action generated.LoopCredentialAction `db:"action"`

	Reason string `db:"reason"`

	Name *string `db:"name"`

	Scope *uuid.UUID `db:"scope_id"`

	Environment *uuid.UUID `db:"environment_id"`

	Secret *uuid.UUID `db:"secret_id"`

	Confirmation *string `db:"confirmation"`

	AuthorKind string `db:"author_kind"`

	AuthorID uuid.UUID `db:"author_id"`

	AuthorName string `db:"author_name"`

	State generated.LoopCredentialState `db:"state"`

	Code *string `db:"code"`

	Message *string `db:"message"`

	Draft *uuid.UUID `db:"draft_id"`

	Policy *uuid.UUID `db:"policy_id"`

	Proposal *uuid.UUID `db:"proposal_id"`

	Revision *int64 `db:"revision"`

	Created time.Time `db:"created_at"`
}

const selectChoices = `
	SELECT d.id, d.workspace_id, d.change_id, d.batch_id, d.reference, d.key, d.digest, d.decision, d.action, d.reason,
		d.name, d.scope_id, d.environment_id, d.secret_id, d.confirmation, d.author_kind, d.author_id, d.author_name,
		d.state, d.code, d.message, d.draft_id, d.policy_id, d.proposal_id, d.revision, d.created_at
	FROM credential_decisions d`

func readChoices(
	ctx context.Context,
	source database.Source,
	statement string,
	arguments ...any,
) ([]choice, error) {
	rows, err := source.Query(ctx, statement, arguments...)

	if err != nil {
		return nil, fmt.Errorf("read decisions about credentials: %w", err)
	}

	found, err := pgx.CollectRows(rows, pgx.RowToStructByName[choice])

	if err != nil {
		return nil, fmt.Errorf("read decisions about credentials: %w", err)
	}

	return found, nil
}

// readLatest returns the latest decision about every key of some changes.
func readLatest(
	ctx context.Context,
	source database.Source,
	changes []uuid.UUID,
) (map[uuid.UUID]map[string]choice, error) {
	const statement = selectChoices + " WHERE d.change_id = ANY ($1) ORDER BY d.id"

	found, err := readChoices(ctx, source, statement, changes)
	latest := map[uuid.UUID]map[string]choice{}

	for _, item := range found {
		if latest[item.Change] == nil {
			latest[item.Change] = map[string]choice{}
		}

		latest[item.Change][joinKey(item.Key)] = item
	}

	return latest, err
}

func (choice choice) describe() *generated.LoopCredentialOutcome {
	return &generated.LoopCredentialOutcome{
		Decision: choice.Decision, Action: choice.Action, State: choice.State, Reason: choice.Reason,
		Author: generated.Actor{
			Kind: generated.ActorKind(choice.AuthorKind), ID: &choice.AuthorID, Name: choice.AuthorName,
		},
		DecidedAt: choice.Created, Code: choice.Code, Message: choice.Message, PolicyID: choice.Policy,
		ProposalID: choice.Proposal, Revision: choice.Revision,
	}
}

// matches reports whether two decisions ask for the same.
func (choice choice) matches(other choice) bool {
	return choice.Digest == other.Digest && choice.Decision == other.Decision && choice.Action == other.Action &&
		choice.AuthorID == other.AuthorID && equalPointers(choice.Name, other.Name) &&
		equalPointers(choice.Scope, other.Scope) && equalPointers(choice.Environment, other.Environment) &&
		equalPointers(choice.Secret, other.Secret)
}

// fetches reports whether the decision needs the value from the agent.
func (choice choice) fetches() bool {
	return choice.Decision == generated.CredentialAdopt || choice.Decision == generated.CredentialRotate
}

// holds reports whether the result of a former decision still stands, so that repeating it must not do anything again.
func (choice choice) holds(change change, found finding) bool {
	switch {
	case choice.State == generated.CredentialWaiting:
		return true
	case choice.State != generated.CredentialDone || choice.Decision == generated.CredentialExcept:
		return false
	case change.State == generated.LoopPublished:
		return choice.Revision != nil && equalPointers(change.Revision, choice.Revision)
	case change.State == generated.LoopProposed:
		return choice.Proposal != nil && equalPointers(change.Proposal, choice.Proposal)
	}

	// The change goes on about its other keys.
	return choice.Revision != nil && change.open() && found.variable != "" &&
		(choice.Secret == nil || *choice.Secret == *found.owned.Secret)
}

// petition is one item of a request on its way to an answer.
type petition struct {
	item generated.LoopCredentialItem

	change change

	choice choice

	// place is where configuration records the change.
	place generated.LoopPlace

	obstacle obstacle

	// replayed is true when an earlier decision is the answer.
	replayed bool
}

func (petition *petition) refuse(code string, message string) {
	petition.obstacle = obstacle{code, message}
}

// fail refuses the item because of an error, or returns the error when it is not about the request.
func (petition *petition) fail(err error) error {
	var refused *fault.Error

	if err == nil || !errors.As(err, &refused) || refused.Status >= http.StatusInternalServerError {
		return err
	}

	petition.refuse(refused.Code, refused.Message)

	return nil
}

func (petition *petition) refused() bool {
	return petition.obstacle.code != ""
}

func (petition *petition) answer() generated.LoopCredentialVerdict {
	verdict := generated.LoopCredentialVerdict{
		ChangeID: petition.item.ChangeID, Key: append([]string{}, petition.item.Key...),
	}

	if petition.refused() {
		verdict.Code = &petition.obstacle.code
		verdict.Message = &petition.obstacle.message

		return verdict
	}

	stored := petition.choice

	verdict.Accepted = stored.State != generated.CredentialRefused
	verdict.State = &stored.State
	verdict.Code = stored.Code
	verdict.Message = stored.Message
	verdict.PolicyID = stored.Policy
	verdict.ProposalID = stored.Proposal
	verdict.Revision = stored.Revision

	return verdict
}

// complete copies the details that the decision can have, and refuses others.
func (petition *petition) complete(reference string) error {
	item, chosen := petition.item, &petition.choice
	mapped := chosen.Decision == generated.CredentialMap
	placed := chosen.Decision == generated.CredentialAdopt || chosen.Decision == generated.CredentialExcept
	named := mapped || chosen.Decision == generated.CredentialAdopt

	if (item.Name != nil && !named) || (item.Place != nil && !placed) || (item.SecretID != nil) != mapped {
		return fault.Invalid("The item has a property that its decision does not take, or lacks one that it needs.")
	}

	if item.Name != nil {
		reserved := slices.Contains(resolve.ReservedVariableNames(), *item.Name)

		if reserved || !resolve.ValidVariableName(*item.Name) {
			return fault.Invalid("A name has lowercase letters, digits, and hyphens, in parts that dots separate.")
		}
	}

	chosen.Reference = reference
	chosen.Name = item.Name
	chosen.Secret = item.SecretID

	if chosen.Decision == generated.CredentialRotate {
		chosen.Confirmation = item.Confirmation
	}

	if !placed {
		return nil
	}

	place := petition.place

	if item.Place != nil {
		place = *item.Place
	}

	chosen.Scope = &place.ScopeID
	chosen.Environment = place.EnvironmentID

	return nil
}

func (handler *Handler) DecideLoopCredentials(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
) {
	ctx := r.Context()

	var body generated.LoopCredentialDecision

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := checkReason(body.Reason); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := access.Anywhere(ctx, handler.pool, workspace, access.ConfigRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	verdicts, err := handler.decideCredentials(ctx, workspace, body)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.LoopCredentialResult{Items: verdicts})
}

func (handler *Handler) decideCredentials(
	ctx context.Context,
	workspace uuid.UUID,
	body generated.LoopCredentialDecision,
) ([]generated.LoopCredentialVerdict, error) {
	petitions, err := handler.openPetitions(ctx, workspace, body)

	if err != nil {
		return nil, err
	}

	groups := map[target][]*petition{}
	order := []target{}

	for _, petition := range petitions {
		if !petition.refused() {
			target := petition.change.target()

			order = appendNew(order, target)
			groups[target] = append(groups[target], petition)
		}
	}

	for _, target := range order {
		if err := handler.decideTarget(ctx, target, groups[target]); err != nil {
			return nil, err
		}
	}

	handler.wakeUp()

	verdicts := make([]generated.LoopCredentialVerdict, len(petitions))

	for index, petition := range petitions {
		verdicts[index] = petition.answer()
	}

	return verdicts, nil
}

// openPetitions pairs the items of a request with the changes that the caller can see. Two items about the same
// credential exclude each other.
func (handler *Handler) openPetitions(
	ctx context.Context,
	workspace uuid.UUID,
	body generated.LoopCredentialDecision,
) ([]*petition, error) {
	statement := selectChanges(true) + `
		WHERE c.workspace_id = $1 AND c.id = ANY ($2)
			AND ` + access.ScopedClause(ctx, "c.application_id", "c.environment_id", 3)

	author := access.Author(ctx)
	ids := make([]uuid.UUID, len(body.Items))

	for index, item := range body.Items {
		ids[index] = item.ChangeID
	}

	changes, err := readChanges(
		ctx, handler.pool, statement, workspace, ids, author.ID, access.Allowed(ctx, access.ConfigRead),
	)

	if err != nil {
		return nil, err
	}

	visible := make(map[uuid.UUID]change, len(changes))

	for _, change := range changes {
		visible[change.ID] = change
	}

	petitions := make([]*petition, len(body.Items))
	taken := map[string]bool{}

	for index, item := range body.Items {
		opened := &petition{item: item}
		petitions[index] = opened

		found, known := visible[item.ChangeID]

		if !known {
			opened.refuse("not_found", "There is no such change, or you may not see it.")

			continue
		}

		place := item.ChangeID.String() + "\x00" + joinKey(item.Key)

		if taken[place] {
			opened.refuse("duplicate_item", "The request decides about this credential twice.")

			continue
		}

		taken[place] = true

		opened.change = found
		opened.choice = choice{
			Workspace: workspace, Change: found.ID, Key: append([]string{}, item.Key...), Digest: item.Digest,
			Decision: item.Decision, Action: body.Action, Reason: body.Reason, AuthorKind: author.Kind,
			AuthorID: author.ID, AuthorName: author.Name, State: generated.CredentialWaiting,
		}

		if item.Digest != found.Digest {
			opened.refuse("content_changed", "The file is not the one you looked at any more. Look at it again.")
		}
	}

	return petitions, nil
}

// decideTarget checks and records what concerns one application and environment, and carries out what it can at once.
func (handler *Handler) decideTarget(ctx context.Context, target target, petitions []*petition) error {
	err := handler.readStage(ctx, func(tx pgx.Tx) error {
		return handler.checkPetitions(ctx, tx, target, petitions)
	})

	if err != nil {
		return err
	}

	batch, exceptions := []*petition{}, []*petition{}

	for _, petition := range petitions {
		switch {
		case petition.refused() || petition.replayed:
		case petition.choice.Decision == generated.CredentialExcept:
			exceptions = append(exceptions, petition)
		default:
			batch = append(batch, petition)
		}
	}

	if err := handler.exemptPlaces(ctx, target, exceptions); err != nil {
		return err
	}

	ready, err := handler.recordBatch(ctx, target, batch)

	if err != nil || ready == uuid.Nil {
		return err
	}

	if err := handler.carryNow(ctx, target, ready); err != nil {
		return err
	}

	return handler.refreshChoices(ctx, batch)
}

// checkPetitions refuses what the change, its configuration, or the caller's permissions rule out, and completes the
// others. Repeating a decision that still holds returns its result.
func (handler *Handler) checkPetitions(
	ctx context.Context,
	tx pgx.Tx,
	target target,
	petitions []*petition,
) error {
	changes := []change{}

	for _, petition := range petitions {
		known := slices.ContainsFunc(changes, func(change change) bool { return change.ID == petition.change.ID })

		if !known {
			changes = append(changes, petition.change)
		}
	}

	rules, err := handler.readRules(ctx, tx, target, changes)

	if err != nil {
		return err
	}

	latest, err := readLatest(ctx, tx, listIDs(changes))

	if err != nil {
		return err
	}

	evaluator, err := openEvaluator(ctx, tx, target, false)

	if err != nil {
		return err
	}

	examined := map[uuid.UUID][]finding{}

	for _, change := range changes {
		examined[change.ID], err = evaluator.examineFindings(ctx, change)

		if err != nil {
			return err
		}
	}

	for _, petition := range petitions {
		id := petition.change.ID
		petition.place = rules[id].route().place(target)

		index := slices.IndexFunc(examined[id], func(found finding) bool {
			return slices.Equal(found.key, petition.choice.Key)
		})

		if index < 0 {
			petition.refuse("credential_unknown", "The change holds no credential there.")

			continue
		}

		former, decided := latest[id][joinKey(petition.choice.Key)]

		if !decided {
			former.State = generated.CredentialRefused
		}

		err := handler.checkPetition(ctx, tx, petition, examined[id][index], former)

		if err := petition.fail(err); err != nil {
			return err
		}
	}

	return nil
}

func (handler *Handler) checkPetition(
	ctx context.Context,
	tx pgx.Tx,
	petition *petition,
	found finding,
	former choice,
) error {
	if err := petition.complete(found.credential.reference); err != nil {
		return err
	}

	if former.matches(petition.choice) && former.holds(petition.change, found) {
		petition.choice = former
		petition.replayed = true

		return nil
	}

	if barrier := checkChoice(petition.change); barrier.code != "" {
		return fault.Conflict(barrier.code, barrier.message)
	}

	decision := petition.choice.Decision

	if !slices.Contains(found.decisions(), decision) {
		if found.obstacle.code != "" && decision != generated.CredentialExcept {
			return fault.Conflict(found.obstacle.code, found.obstacle.message)
		}

		return fault.Conflict(
			"decision_unavailable", "This credential does not allow the decision. List what can be decided about it.",
		)
	}

	// The governing policies check an exception themselves.
	if decision == generated.CredentialExcept {
		return nil
	}

	if err := refuseSuspended(ctx, tx, petition.change.target()); err != nil {
		return err
	}

	if err := admitChoice(ctx, tx, petition.change, petition.choice, petition.place); err != nil {
		return err
	}

	if decision == generated.CredentialRotate {
		return admitRotation(ctx, tx, petition.change.target(), petition.choice, found)
	}

	return nil
}

// admitChoice checks everything about the caller that carrying out the decision needs. It runs again when that happens
// later.
func admitChoice(
	ctx context.Context,
	source database.Source,
	change change,
	choice choice,
	place generated.LoopPlace,
) error {
	target := change.target()

	held, err := access.Held(ctx, source, access.Request{
		Workspace: target.workspace, Scope: target.application, Environment: &target.environment,
	})

	if err != nil {
		return err
	}

	if !slices.Contains(held, access.ConfigRead) {
		return fault.Missing("live change")
	}

	publishes := choice.Action == generated.CredentialPublish

	if !slices.Contains(held, access.ConfigWrite) || (publishes && !slices.Contains(held, access.ConfigPublish)) {
		return fault.Forbidden("You may not decide this for the application and environment.")
	}

	hidden, err := hidesPath(ctx, source, change)

	if err != nil {
		return err
	}

	if hidden {
		return fault.Conflict(protections.CodeProtected, "The file is protected, and you may not read it.")
	}

	switch choice.Decision {
	case generated.CredentialAdopt:
		home := generated.LoopPlace{ScopeID: *choice.Scope, EnvironmentID: choice.Environment}

		if err := checkPlace(ctx, source, target, home, place.EnvironmentID); err != nil {
			return err
		}

		return access.Require(ctx, source, access.Request{
			Workspace: target.workspace, Permission: access.SecretWrite, Scope: home.ScopeID,
			Environment: home.EnvironmentID,
		})
	case generated.CredentialMap:
		return admitMapping(ctx, source, target, *choice.Secret, place.EnvironmentID)
	}

	return nil
}

// checkPlace refuses a place that does not reach the application. Limit is the environment that it may be restricted to.
func checkPlace(
	ctx context.Context,
	source database.Source,
	target target,
	place generated.LoopPlace,
	limit *uuid.UUID,
) error {
	const statement = "SELECT EXISTS (SELECT 1 FROM scopes WHERE workspace_id = $1 AND id = $2 AND $3 = ANY (lineage))"

	var above bool

	err := source.QueryRow(ctx, statement, target.workspace, target.application, place.ScopeID).Scan(&above)

	if err != nil {
		return fmt.Errorf("read place: %w", err)
	}

	if !above || (place.EnvironmentID != nil && !equalPointers(place.EnvironmentID, limit)) {
		return fault.Unprocessable(
			"invalid_place", "Choose the application or a group or workspace above it, and either its environment or all of them.",
		)
	}

	return nil
}

// admitMapping answers alike for a secret that does not exist, one that does not reach the application, and one that the
// caller may not use.
func admitMapping(
	ctx context.Context,
	source database.Source,
	target target,
	secret uuid.UUID,
	environment *uuid.UUID,
) error {
	statement := `
		SELECT EXISTS (
			SELECT 1 FROM secrets n JOIN scopes s ON s.id = $3
			WHERE n.workspace_id = $1 AND n.id = $2 AND n.latest_version > 0 AND n.scope_id = ANY (s.lineage)
				AND (n.environment_id IS NULL OR n.environment_id = $4)
				AND ` + access.ScopedClause(ctx, "n.scope_id", "n.environment_id", 5) + `
		)`

	var usable bool

	row := source.QueryRow(
		ctx, statement, target.workspace, secret, target.application, environment, access.Subject(ctx),
		access.Allowed(ctx, access.SecretUse),
	)

	if err := row.Scan(&usable); err != nil {
		return fmt.Errorf("read secret: %w", err)
	}

	if !usable {
		return fault.Missing("secret")
	}

	return nil
}

// admitRotation checks the caller at the places of the secret and of the variable that refers to it, and that they know
// what else the new version reaches.
func admitRotation(
	ctx context.Context,
	source database.Source,
	target target,
	choice choice,
	found finding,
) error {
	const statement = "SELECT scope_id, environment_id FROM secrets WHERE workspace_id = $1 AND id = $2"

	request := access.Request{Workspace: target.workspace, Permission: access.SecretWrite}
	row := source.QueryRow(ctx, statement, target.workspace, *found.owned.Secret)

	if err := row.Scan(&request.Scope, &request.Environment); err != nil {
		return fmt.Errorf("read place of secret: %w", err)
	}

	if err := access.Require(ctx, source, request); err != nil {
		return err
	}

	permissions := []access.Permission{access.ConfigWrite}

	if choice.Action == generated.CredentialPublish {
		permissions = append(permissions, access.ConfigPublish)
	}

	for _, permission := range permissions {
		err := access.Require(ctx, source, access.Request{
			Workspace: target.workspace, Permission: permission, Scope: found.owned.Scope,
			Environment: found.owned.Environment,
		})

		if err != nil {
			return err
		}
	}

	if expected := found.confirmation(); expected != "" && deref(choice.Confirmation) != expected {
		return fault.Conflict(
			"confirmation_required", "The secret behind "+found.variable+" is used elsewhere as well, and a new version "+
				"reaches every use. Look at the uses, and repeat their confirmation.",
		)
	}

	return nil
}

// recordBatch stores decisions with their audit records and asks the agents for the values they need. It returns the
// batch when nothing has to be waited for.
func (handler *Handler) recordBatch(ctx context.Context, target target, batch []*petition) (uuid.UUID, error) {
	const unanswered = `
		SELECT EXISTS (
			SELECT 1 FROM credential_decisions d
			LEFT JOIN secret_stages g ON g.change_id = d.change_id AND g.reference = d.reference
			WHERE d.batch_id = $1 AND d.decision IN ('adopt', 'rotate') AND g.answered_at IS NULL
		)`

	if len(batch) == 0 {
		return uuid.Nil, nil
	}

	id, err := uuid.NewV7()

	if err != nil {
		return uuid.Nil, fmt.Errorf("create batch ID: %w", err)
	}

	waiting := true

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := lockTarget(ctx, tx, target); err != nil {
			return err
		}

		accepted, err := confirmPetitions(ctx, tx, batch)

		if err != nil || len(accepted) == 0 {
			return err
		}

		requests, moves := []request{}, []move{}
		asked := map[uuid.UUID]bool{}

		for _, petition := range accepted {
			if err := storeChoice(ctx, tx, id, petition); err != nil {
				return err
			}

			if !petition.choice.fetches() {
				continue
			}

			change := petition.change
			requests = append(requests, request{change: change, reference: petition.choice.Reference})

			if asked[change.ID] || !change.open() {
				continue
			}

			asked[change.ID] = true

			// The file must stay as it is until the agent has answered.
			moves = append(moves, move{change: change, verdict: verdict{
				state: generated.LoopPending, reason: credentialRequested, ruling: tolerate,
				message: "The agent was asked for the credentials in this file.",
			}})
		}

		if err := handler.moveAll(ctx, tx, moves); err != nil {
			return err
		}

		if err := handler.requestSecrets(ctx, tx, requests); err != nil {
			return err
		}

		if err := tx.QueryRow(ctx, unanswered, id).Scan(&waiting); err != nil {
			return fmt.Errorf("read answers of agents: %w", err)
		}

		return touchTarget(ctx, tx, target, 0)
	})

	if err != nil || waiting {
		return uuid.Nil, err
	}

	return id, nil
}

// confirmPetitions reads the changes again under the lock and returns the items that still stand.
func confirmPetitions(ctx context.Context, tx pgx.Tx, batch []*petition) ([]*petition, error) {
	ids := []uuid.UUID{}

	for _, petition := range batch {
		ids = appendNew(ids, petition.change.ID)
	}

	current, err := readPlaced(ctx, tx, ids, false)

	if err != nil {
		return nil, err
	}

	latest, err := readLatest(ctx, tx, ids)

	if err != nil {
		return nil, err
	}

	accepted := []*petition{}

	for _, petition := range batch {
		index := slices.IndexFunc(current, func(change change) bool { return change.ID == petition.change.ID })

		if index < 0 {
			petition.refuse("instance_moved", "The instance moved to another machine, or it was removed.")

			continue
		}

		if barrier := checkChoice(current[index]); barrier.code != "" {
			petition.obstacle = barrier

			continue
		}

		former, decided := latest[petition.change.ID][joinKey(petition.choice.Key)]

		switch {
		case !decided || former.State != generated.CredentialWaiting:
			petition.change = current[index]
			accepted = append(accepted, petition)
		case former.matches(petition.choice):
			petition.choice = former
		default:
			petition.refuse("decision_pending", "Another decision about this credential still waits for the agent.")
		}
	}

	return accepted, nil
}

// readPlaced returns the changes whose instances are still on the same machine.
func readPlaced(ctx context.Context, source database.Source, ids []uuid.UUID, content bool) ([]change, error) {
	statement := selectChanges(content) + `
		JOIN instances i ON i.id = c.instance_id AND i.removed_at IS NULL AND i.placement = c.placement
		WHERE c.id = ANY ($1) ORDER BY c.path, c.instance_id`

	return readChanges(ctx, source, statement, ids)
}

// storeChoice keeps a decision. Its audit record belongs to the same transaction, so there is none without the other.
func storeChoice(ctx context.Context, tx pgx.Tx, batch uuid.UUID, petition *petition) error {
	const statement = `
		INSERT INTO credential_decisions (id, workspace_id, change_id, batch_id, reference, key, digest, decision, action,
			reason, name, scope_id, environment_id, secret_id, confirmation, author_kind, author_id, author_name, state,
			policy_id, proposal_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21)
		RETURNING created_at`

	id, err := uuid.NewV7()

	if err != nil {
		return fmt.Errorf("create decision ID: %w", err)
	}

	chosen := &petition.choice

	chosen.ID = id
	chosen.Batch = batch

	row := tx.QueryRow(
		ctx, statement, id, chosen.Workspace, chosen.Change, batch, chosen.Reference, chosen.Key, chosen.Digest,
		chosen.Decision, chosen.Action, chosen.Reason, chosen.Name, chosen.Scope, chosen.Environment, chosen.Secret,
		chosen.Confirmation, chosen.AuthorKind, chosen.AuthorID, chosen.AuthorName, chosen.State, chosen.Policy,
		chosen.Proposal,
	)

	if err := row.Scan(&chosen.Created); err != nil {
		return fmt.Errorf("store decision about credential: %w", err)
	}

	return auditChoice(ctx, tx, petition.change, *chosen, "loop.credential_decided")
}

// auditChoice records the place and the kind of a decision. It knows no value.
func auditChoice(ctx context.Context, tx pgx.Tx, change change, choice choice, action string) error {
	details := map[string]any{
		"decision": choice.Decision, "action": choice.Action, "reason": choice.Reason, "path": change.Path,
		"key": patch.Conflict{Path: choice.Key}.String(), "instanceId": change.Instance, "digest": choice.Digest,
	}

	if choice.Name != nil {
		details["name"] = *choice.Name
	}

	if choice.Scope != nil {
		details["place"] = generated.LoopPlace{ScopeID: *choice.Scope, EnvironmentID: choice.Environment}
	}

	if choice.Secret != nil {
		details["secretId"] = *choice.Secret
	}

	if choice.Confirmation != nil {
		details["confirmed"] = true
	}

	if choice.Policy != nil {
		details["policyId"] = *choice.Policy
	}

	if choice.Proposal != nil {
		details["proposalId"] = *choice.Proposal
	}

	record := audit.Record{
		Workspace:   change.Workspace,
		Action:      action,
		Kind:        "loop_change",
		Resource:    change.ID,
		Scope:       change.Application,
		Environment: &change.Environment,
		Release:     change.Release,
		Details:     details,
	}

	if choice.Code != nil {
		details["code"] = *choice.Code
	}

	return audit.Write(ctx, tx, record)
}

// exemptPlaces records exceptions in the detection policies of the chosen places. Those of one place become one version
// or one proposal.
func (handler *Handler) exemptPlaces(ctx context.Context, target target, petitions []*petition) error {
	type position struct {
		scope uuid.UUID

		environment uuid.UUID
	}

	groups := map[position][]*petition{}
	order := []position{}

	for _, petition := range petitions {
		place := position{scope: *petition.choice.Scope, environment: deref(petition.choice.Environment)}

		order = appendNew(order, place)
		groups[place] = append(groups[place], petition)
	}

	for _, place := range order {
		err := handler.exemptPlace(ctx, target, groups[place])

		for _, petition := range groups[place] {
			if err := petition.fail(err); err != nil {
				return err
			}
		}
	}

	return nil
}

func (handler *Handler) exemptPlace(ctx context.Context, target target, petitions []*petition) error {
	first := petitions[0].choice
	place := generated.LoopPlace{ScopeID: *first.Scope, EnvironmentID: first.Environment}

	if err := checkPlace(ctx, handler.pool, target, place, &target.environment); err != nil {
		return err
	}

	batch, err := uuid.NewV7()

	if err != nil {
		return fmt.Errorf("create batch ID: %w", err)
	}

	exemption := governance.Exemption{
		Workspace: target.workspace, Scope: place.ScopeID, Environment: place.EnvironmentID,
		Application: target.application, Stage: target.environment, Reason: first.Reason,
		Propose: first.Action == generated.CredentialPropose,
	}

	for _, petition := range petitions {
		exemption.Places = append(exemption.Places, governance.ExemptPlace{
			Path: petition.change.Path, Key: petition.choice.Key,
		})
	}

	// The record joins the transaction of the policy, so that no exception lacks it.
	exemption.Record = func(tx pgx.Tx, result governance.Exempted) error {
		for _, petition := range petitions {
			petition.choice.State = generated.CredentialDone
			petition.choice.Policy = result.Policy
			petition.choice.Proposal = result.Proposal

			if err := storeChoice(ctx, tx, batch, petition); err != nil {
				return err
			}
		}

		return nil
	}

	return handler.proposals.ExemptCredentials(ctx, exemption)
}

// refreshChoices reads what became of decisions that were carried out.
func (handler *Handler) refreshChoices(ctx context.Context, batch []*petition) error {
	ids := make([]uuid.UUID, len(batch))

	for index, petition := range batch {
		ids[index] = petition.choice.ID
	}

	found, err := readChoices(ctx, handler.pool, selectChoices+" WHERE d.id = ANY ($1)", ids)

	if err != nil {
		return err
	}

	for _, petition := range batch {
		for _, choice := range found {
			if choice.ID == petition.choice.ID {
				petition.choice = choice
			}
		}
	}

	return nil
}

// dismissChoices ends decisions that still wait when the change does. What a draft already holds follows that draft.
func dismissChoices(ctx context.Context, tx pgx.Tx, change uuid.UUID) error {
	const statement = `
		UPDATE credential_decisions SET state = 'refused', code = 'change_closed',
			message = 'The change was settled, or the file changed again, before this was done.'
		WHERE change_id = $1 AND state = 'waiting' AND draft_id IS NULL`

	if _, err := tx.Exec(ctx, statement, change); err != nil {
		return fmt.Errorf("end decisions about credentials: %w", err)
	}

	return nil
}
