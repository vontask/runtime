package loop

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

// openStates are those that nobody and nothing has decided yet. Every state except withheld is looked at again when
// something relevant changes.
var openStates = []generated.LoopState{
	generated.LoopObserved, generated.LoopPending, generated.LoopHeld, generated.LoopConflict,
	generated.LoopProposed, generated.LoopWithheld, generated.LoopSuppressed,
}

// change is a stored row.
type change struct {
	ID uuid.UUID `db:"id"`

	Workspace uuid.UUID `db:"workspace_id"`

	Application uuid.UUID `db:"application_id"`

	Environment uuid.UUID `db:"environment_id"`

	Instance uuid.UUID `db:"instance_id"`

	Placement int64 `db:"placement"`

	Release uuid.UUID `db:"release_id"`

	Path string `db:"path"`

	Form generated.LoopForm `db:"form"`

	Digest string `db:"digest"`

	Baseline string `db:"baseline"`

	Size int64 `db:"size"`

	Executable bool `db:"executable"`

	Template bool `db:"template"`

	Payload string `db:"payload"`

	Patch []byte `db:"patch"`

	Content []byte `db:"content"`

	// Successor is set for a missing asset that another version replaced under a different name.
	Successor *protocol.Successor `db:"successor"`

	Withheld []protocol.Withholding `db:"withheld"`

	Findings []protocol.Finding `db:"findings"`

	First time.Time `db:"first_at"`

	Latest time.Time `db:"latest_at"`

	Count int `db:"count"`

	Received time.Time `db:"received_at"`

	OriginKind generated.LoopOriginKind `db:"origin_kind"`

	Session *uuid.UUID `db:"session_id"`

	ActorKind string `db:"actor_kind"`

	ActorID *uuid.UUID `db:"actor_id"`

	ActorName string `db:"actor_name"`

	Policy *uuid.UUID `db:"policy_id"`

	PolicyVersion *int `db:"policy_version"`

	Mode generated.LoopMode `db:"mode"`

	Drift generated.LoopDrift `db:"drift"`

	Action *generated.LoopDrift `db:"action"`

	Due *time.Time `db:"due_at"`

	Current bool `db:"current"`

	Ancestor *uuid.UUID `db:"ancestor_id"`

	State generated.LoopState `db:"state"`

	Reason *string `db:"reason"`

	Message *string `db:"message"`

	Violations []generated.Violation `db:"violations"`

	Conflicts []string `db:"conflicts"`

	Result *string `db:"result"`

	Draft *uuid.UUID `db:"draft_id"`

	Proposal *uuid.UUID `db:"proposal_id"`

	Revision *int64 `db:"revision"`

	Published *time.Time `db:"published_at"`

	Ruling *string `db:"ruling"`

	DecidedKind *string `db:"decided_kind"`

	DecidedID *uuid.UUID `db:"decided_id"`

	DecidedName *string `db:"decided_name"`

	DecidedAt *time.Time `db:"decided_at"`

	Purged *time.Time `db:"purged_at"`

	Updated time.Time `db:"updated_at"`
}

// selectChanges returns a query of whole rows named c. Without content, it reads neither patches nor files.
func selectChanges(content bool) string {
	payload := "NULL::bytea AS patch, NULL::bytea AS content"

	if content {
		payload = "convert_to(c.patch::text, 'UTF8') AS patch, c.content"
	}

	return `SELECT c.id, c.workspace_id, c.application_id, c.environment_id, c.instance_id, c.placement, c.release_id,
		c.path, c.form, c.digest, c.baseline, c.size, c.executable, c.template, c.payload, ` + payload + `, c.successor, c.withheld,
		c.findings, c.first_at, c.latest_at, c.count, c.received_at, c.origin_kind, c.session_id, c.actor_kind, c.actor_id,
		c.actor_name, c.policy_id, c.policy_version, c.mode, c.drift, c.action, c.due_at, c.current, c.ancestor_id, c.state,
		c.reason, c.message, c.violations, c.conflicts, c.result, c.draft_id, c.proposal_id, c.revision, c.published_at, c.ruling,
		c.decided_kind, c.decided_id, c.decided_name, c.decided_at, c.purged_at, c.updated_at
		FROM loop_changes c`
}

func readChanges(
	ctx context.Context,
	source database.Source,
	statement string,
	arguments ...any,
) ([]change, error) {
	rows, err := source.Query(ctx, statement, arguments...)

	if err != nil {
		return nil, fmt.Errorf("read live changes: %w", err)
	}

	changes, err := pgx.CollectRows(rows, pgx.RowToStructByName[change])

	if err != nil {
		return nil, fmt.Errorf("read live changes: %w", err)
	}

	return changes, nil
}

func (change change) target() target {
	return target{
		workspace: change.Workspace, application: change.Application, environment: change.Environment,
	}
}

// author returns whoever edited the file. Nobody is guessed.
func (change change) author() access.Principal {
	author := access.Principal{Kind: change.ActorKind, Name: change.ActorName}

	if change.ActorID != nil {
		author.ID = *change.ActorID
	}

	if author.Kind == access.KindPlugin {
		author.Activation = author.ID
		author.Workspace = change.Workspace
	}

	return author
}

// usable reports whether the content is known and still stored.
func (change change) usable() bool {
	return change.Form != generated.LoopFormWithheld && change.Purged == nil
}

func (change change) open() bool {
	return slices.Contains(openStates, change.State)
}

// verdict is what a change becomes.
type verdict struct {
	state generated.LoopState

	reason string

	message string

	violations []generated.Violation

	conflicts []string

	result *string

	draft *uuid.UUID

	proposal *uuid.UUID

	revision *int64

	ruling string

	// carried is true when Loop created the revision and not when it already held the change.
	carried bool

	// closed ends the row's hold on its path.
	closed bool

	// remains is true when the row goes on at once about the keys that were left out.
	remains bool

	// decided is true when a person chose this.
	decided bool
}

// matches reports whether the row already says the same.
func (verdict verdict) matches(change change) bool {
	return change.State == verdict.state &&
		deref(change.Reason) == verdict.reason &&
		deref(change.Message) == verdict.message &&
		deref(change.Ruling) == verdict.ruling &&
		equalPointers(change.Draft, verdict.draft) &&
		equalPointers(change.Proposal, verdict.proposal) &&
		equalPointers(change.Revision, verdict.revision) &&
		slices.Equal(change.Conflicts, verdict.conflicts) &&
		len(change.Violations) == len(verdict.violations) &&
		(len(verdict.violations) == 0 || reflect.DeepEqual(change.Violations, verdict.violations)) &&
		!verdict.decided && change.Current == !verdict.closed
}

// moveChange applies a verdict as the context's principal. A new state or reason is recorded once, in the history of
// the change, the audit log, and the event stream. It returns whether the agent must learn a new ruling.
func moveChange(ctx context.Context, tx pgx.Tx, change change, verdict verdict) (bool, error) {
	const statement = `
		UPDATE loop_changes SET state = $2, reason = nullif($3, ''), message = nullif($4, ''), violations = $5,
			conflicts = $6, result = coalesce($7, result), draft_id = $8, proposal_id = $9, revision = $10,
			ruling = nullif($11, ''), published_at = CASE WHEN $12 THEN now() ELSE published_at END,
			current = current AND NOT $13, decided_kind = CASE WHEN $14 THEN $15 ELSE decided_kind END,
			decided_id = CASE WHEN $14 THEN $16::uuid ELSE decided_id END,
			decided_name = CASE WHEN $14 THEN $17 ELSE decided_name END,
			decided_at = CASE WHEN $14 THEN now() ELSE decided_at END, updated_at = now()
		WHERE id = $1`

	if verdict.matches(change) {
		return false, nil
	}

	if verdict.violations == nil {
		verdict.violations = []generated.Violation{}
	}

	if verdict.conflicts == nil {
		verdict.conflicts = []string{}
	}

	actor := access.Current(ctx)

	_, err := tx.Exec(
		ctx, statement, change.ID, verdict.state, verdict.reason, verdict.message, verdict.violations,
		verdict.conflicts, verdict.result, verdict.draft, verdict.proposal, verdict.revision, verdict.ruling,
		verdict.carried, verdict.closed, verdict.decided, actor.Kind, actor.Identifier(), actor.Name,
	)

	if err != nil {
		return false, fmt.Errorf("update live change: %w", err)
	}

	// Whatever still waits for a publication is erased with the change that brought it.
	if verdict.closed || (!verdict.remains && !slices.Contains(openStates, verdict.state)) {
		if _, err := tx.Exec(ctx, "DELETE FROM secret_stages WHERE change_id = $1", change.ID); err != nil {
			return false, fmt.Errorf("erase staged secrets: %w", err)
		}

		if err := dismissChoices(ctx, tx, change.ID); err != nil {
			return false, err
		}
	}

	ruled := deref(change.Ruling) != verdict.ruling

	if change.State == verdict.state && deref(change.Reason) == verdict.reason && !verdict.decided {
		return ruled, nil
	}

	return ruled, recordTransition(ctx, tx, change, verdict, uuid.Nil)
}

// recordTransition writes the history of one change. The reporter is the agent that found it, if this is about that.
func recordTransition(
	ctx context.Context,
	tx pgx.Tx,
	change change,
	verdict verdict,
	reporter uuid.UUID,
) error {
	if err := recordEvent(ctx, tx, change.target(), &change.ID, verdict); err != nil {
		return err
	}

	details := map[string]any{
		"path": change.Path, "instanceId": change.Instance, "form": change.Form, "digest": change.Digest,
	}

	if verdict.reason != "" {
		details["reason"] = verdict.reason
	}

	if verdict.message != "" && verdict.decided {
		details["comment"] = verdict.message
	}

	if verdict.draft != nil {
		details["draftId"] = *verdict.draft
	}

	if verdict.proposal != nil {
		details["proposalId"] = *verdict.proposal
	}

	record := audit.Record{
		Workspace:   change.Workspace,
		Action:      "loop_change." + string(verdict.state),
		Kind:        "loop_change",
		Resource:    change.ID,
		Scope:       change.Application,
		Environment: &change.Environment,
		Release:     change.Release,
		Reporter:    reporter,
		Details:     details,
	}

	if verdict.revision != nil {
		record.Revision = *verdict.revision
	}

	if change.Policy != nil {
		record.Policies = []map[string]any{{"id": *change.Policy, "version": *change.PolicyVersion}}
	}

	return audit.Write(ctx, tx, record)
}

func recordEvent(ctx context.Context, tx pgx.Tx, target target, change *uuid.UUID, verdict verdict) error {
	const statement = `
		INSERT INTO loop_events (id, workspace_id, application_id, environment_id, change_id, state, reason, message,
			actor_kind, actor_id, actor_name)
		VALUES ($1, $2, $3, $4, $5, $6, nullif($7, ''), nullif($8, ''), $9, $10, $11)`

	id, err := uuid.NewV7()

	if err != nil {
		return fmt.Errorf("create event ID: %w", err)
	}

	actor := access.Current(ctx)

	_, err = tx.Exec(
		ctx, statement, id, target.workspace, target.application, target.environment, change, verdict.state,
		verdict.reason, verdict.message, actor.Kind, actor.Identifier(), actor.Name,
	)

	if err != nil {
		return fmt.Errorf("record live change: %w", err)
	}

	return nil
}

// moveAll applies one verdict to several changes and tells the agents about new rulings.
func (handler *Handler) moveAll(ctx context.Context, tx pgx.Tx, moves []move) error {
	ruled := []uuid.UUID{}

	for _, move := range moves {
		changed, err := moveChange(ctx, tx, move.change, move.verdict)

		if err != nil {
			return err
		}

		if changed {
			ruled = append(ruled, move.change.Instance)
		}
	}

	if len(ruled) == 0 {
		return nil
	}

	return handler.informAgents(ctx, tx, moves[0].change.Workspace, ruled)
}

// move pairs a change with what it becomes.
type move struct {
	change change

	verdict verdict
}

// informAgents issues new bundles to the agents of some instances.
func (handler *Handler) informAgents(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	instances []uuid.UUID,
) error {
	const statement = `
		SELECT DISTINCT agent_id FROM instances
		WHERE workspace_id = $1 AND id = ANY ($2) AND agent_id IS NOT NULL AND removed_at IS NULL ORDER BY agent_id`

	if handler.bundles == nil {
		return nil
	}

	rows, err := tx.Query(ctx, statement, workspace, instances)

	if err != nil {
		return fmt.Errorf("read agents: %w", err)
	}

	agents, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

	if err != nil {
		return fmt.Errorf("read agents: %w", err)
	}

	if len(agents) == 0 {
		return nil
	}

	return handler.bundles.Refresh(ctx, tx, workspace, agents)
}

// lockTarget serialises everything that alters the changes of one application and environment. Take it before a draft.
func lockTarget(ctx context.Context, tx pgx.Tx, target target) error {
	const create = `
		INSERT INTO loop_targets (workspace_id, application_id, environment_id) VALUES ($1, $2, $3)
		ON CONFLICT DO NOTHING`

	const lock = "SELECT 1 FROM loop_targets WHERE application_id = $1 AND environment_id = $2 FOR UPDATE"

	if _, err := tx.Exec(ctx, create, target.workspace, target.application, target.environment); err != nil {
		return fmt.Errorf("create Loop target: %w", err)
	}

	if _, err := tx.Exec(ctx, lock, target.application, target.environment); err != nil {
		return fmt.Errorf("lock Loop target: %w", err)
	}

	return nil
}

// touchTarget makes a locked target due after a delay, unless it is due earlier.
func touchTarget(ctx context.Context, tx pgx.Tx, target target, delay time.Duration) error {
	const statement = `
		UPDATE loop_targets SET touched = touched + 1,
			due_at = least(CASE WHEN attempts = 0 THEN due_at END, now() + $3::bigint * interval '1 millisecond')
		WHERE application_id = $1 AND environment_id = $2`

	if _, err := tx.Exec(ctx, statement, target.application, target.environment, delay.Milliseconds()); err != nil {
		return fmt.Errorf("schedule Loop target: %w", err)
	}

	return nil
}

func provenance(items []item) map[string]any {
	instances, releases, paths := []uuid.UUID{}, []uuid.UUID{}, []string{}

	for _, change := range listChanges(items) {
		instances = appendNew(instances, change.Instance)
		releases = appendNew(releases, change.Release)

		for _, path := range change.paths() {
			paths = appendNew(paths, path)
		}
	}

	for _, offer := range listOffers(items) {
		instances = appendNew(instances, offer.Instance)
		paths = appendNew(paths, offer.Path)
	}

	slices.Sort(paths)

	return map[string]any{
		"instances": instances, "releases": releases, "paths": paths, "digest": digestItems(items),
	}
}

func authors(items []item) []access.Principal {
	found := []access.Principal{}

	for _, change := range listChanges(items) {
		found = appendNew(found, change.author())
	}

	// A search does not tell who put a file there.
	if len(listOffers(items)) > 0 {
		found = appendNew(found, access.Unknown)
	}

	return found
}

func appendNew[Item comparable](items []Item, item Item) []Item {
	if slices.Contains(items, item) {
		return items
	}

	return append(items, item)
}

func deref[Value any](value *Value) Value {
	var empty Value

	if value == nil {
		return empty
	}

	return *value
}

func equalPointers[Value comparable](left *Value, right *Value) bool {
	if left == nil || right == nil {
		return left == right
	}

	return *left == *right
}

// optional returns nil for text that says nothing.
func optional(text string) *string {
	if text == "" {
		return nil
	}

	return &text
}

// Loop acts as this principal in everything it does by itself.
var principal = configuration.Loop

func encode(value any) []byte {
	// Only maps, strings, and API types are encoded, which cannot fail.
	content, _ := json.Marshal(value)

	return content
}

func sortedKeys[Value any](items map[string]Value) []string {
	return slices.Sorted(maps.Keys(items))
}
