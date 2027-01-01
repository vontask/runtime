package fleet

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/events"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

const (
	// The digest comes from the deployment that brought the release, not from the release, because only that was
	// judged. An instance created outside a rollout takes it from the latest one that started with the same release.
	// The placement is the instance's own, so an operation can never outlive the assignment it was created for.
	insertOperation = `
		INSERT INTO operations (id, workspace_id, instance_id, agent_id, deployment_id, release_id, kind, running,
			author_kind, author_id, author_name, created_at, placement, release_digest)
		VALUES ($1, $2, $3, $4, $5::uuid, $6::uuid, $7, $8, $9, $10, $11, $12, (
			SELECT placement FROM instances WHERE id = $3), (
			SELECT d.release_digest FROM deployments d JOIN instances i ON i.id = $3
				AND i.application_id = d.application_id AND i.environment_id = d.environment_id
			WHERE d.release_id = $6::uuid AND CASE WHEN $5::uuid IS NULL THEN d.state <> 'awaiting_approval'
				ELSE d.id = $5::uuid END
			ORDER BY d.id DESC LIMIT 1))`

	removeStatement = `
		UPDATE instances SET desired_removed = true, removed_at = $2, reserved_memory_bytes = 0,
			reserved_cpu_millis = 0, reserved_ports = '{}'
		WHERE id = $1`

	markMovedErased = `
		UPDATE moved_data SET erased_at = $2, erase_operation_id = NULL WHERE erase_operation_id = $1`

	expiryBatch = 200

	eventLimit = 1000
)

// outcome is how an operation ended.
type outcome struct {
	status protocol.Status

	code string

	message string

	restored bool
}

// lease is an operation an agent holds, with what its payload is built from.
type lease struct {
	message protocol.Operation

	release *uuid.UUID

	// digest is what the gate judged.
	digest *string
}

// renewLease extends the current attempt and tells the agent whether to stop.
func (handler *Handler) renewLease(
	ctx context.Context,
	caller agentIdentity,
	operation uuid.UUID,
	renewal protocol.Renewal,
) (protocol.Directive, error) {
	const extend = "UPDATE operations SET lease_expires_at = $2 WHERE id = $1"

	var directive protocol.Directive

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		current, err := lockAttempt(ctx, tx, caller, operation)

		if err != nil {
			return err
		}

		if !current.leased || current.attempt != renewal.Attempt || current.placement != renewal.Placement {
			return lostLease()
		}

		now, err := handler.clock(ctx, tx)

		if err != nil {
			return err
		}

		if err := runStatement(ctx, tx, "renew lease", extend, operation, now.Add(protocol.LeaseDuration)); err != nil {
			return err
		}

		directive.Cancel = current.cancelling

		if renewal.Permit && handler.permits != nil {
			permit, err := handler.permits(ctx, tx, operation)

			if err != nil {
				return err
			}

			directive.Permit = &permit
		}

		added, err := storeEvents(ctx, tx, caller.workspace, operation, renewal.Attempt, renewal.Events)

		if err != nil || !added {
			return err
		}

		return announceOperation(ctx, tx, operation)
	})

	return directive, err
}

// finishOperation records the result of the current attempt. Repeating a recorded result changes nothing.
func (handler *Handler) finishOperation(
	ctx context.Context,
	caller agentIdentity,
	operation uuid.UUID,
	result protocol.Result,
) error {
	const recorded = `
		SELECT EXISTS (SELECT 1 FROM operation_attempts
			WHERE operation_id = $1 AND attempt = $2 AND agent_id = $3
				AND state IN ('succeeded', 'failed', 'cancelled'))`

	owner, err := findTarget(ctx, handler.pool, operation, caller.id)

	if err != nil {
		return err
	}

	changed := false

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if _, err := lockTarget(ctx, tx, owner, false); err != nil {
			return err
		}

		current, err := lockAttempt(ctx, tx, caller, operation)

		if err != nil {
			return err
		}

		if result.Instance != nil && result.Instance.ID != current.instance.String() {
			return fault.Invalid("The result describes another instance.")
		}

		if !current.leased || current.attempt != result.Attempt || current.placement != result.Placement {
			var repeated bool

			if err := tx.QueryRow(ctx, recorded, operation, result.Attempt, caller.id).Scan(&repeated); err != nil {
				return fmt.Errorf("read attempt: %w", err)
			}

			if repeated {
				return nil
			}

			return lostLease()
		}

		now, err := handler.clock(ctx, tx)

		if err != nil {
			return err
		}

		if _, err := storeEvents(ctx, tx, caller.workspace, operation, result.Attempt, result.Events); err != nil {
			return err
		}

		ended := outcome{
			status:   result.Status,
			code:     cleanCode(result.Code),
			message:  cleanText(result.Message, messageLimit),
			restored: result.RolledBack,
		}

		err = runStatement(
			ctx, tx, "store hook outcomes", "UPDATE operations SET change_hooks = $2 WHERE id = $1", operation,
			describeOutcomes(result.Hooks),
		)

		if err != nil {
			return err
		}

		if err := storeImported(ctx, tx, operation, result.Imported, now); err != nil {
			return err
		}

		if err := concludeOperation(ctx, tx, operation, ended, now); err != nil {
			return err
		}

		if result.Instance != nil {
			if err := storeObservations(ctx, tx, caller, []protocol.Instance{*result.Instance}, now); err != nil {
				return err
			}
		}

		changed = true

		return nil
	})

	if err == nil && changed {
		handler.settleTarget(ctx, owner)
	}

	return err
}

func (handler *Handler) expireLease(ctx context.Context, operation uuid.UUID, owner uuid.UUID) (bool, error) {
	const read = `
		SELECT o.agent_id, o.attempt, o.max_attempts, o.cancelling,
			NOT o.detached AND (i.agent_id IS DISTINCT FROM o.agent_id OR i.placement <> o.placement)
		FROM operations o JOIN instances i ON i.id = o.instance_id
		WHERE o.id = $1 AND o.state = 'leased' AND o.lease_expires_at <= $2 FOR UPDATE OF o`

	const abandon = `
		UPDATE operation_attempts SET state = 'expired', finished_at = $3 WHERE operation_id = $1 AND attempt = $2`

	const requeue = "UPDATE operations SET state = 'queued', lease_expires_at = NULL WHERE id = $1"

	concluded := false

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if _, err := lockTarget(ctx, tx, owner, false); err != nil {
			return err
		}

		now, err := handler.clock(ctx, tx)

		if err != nil {
			return err
		}

		var agent uuid.UUID
		var attempt, limit int
		var cancelling, moved bool

		err = tx.QueryRow(ctx, read, operation, now).Scan(&agent, &attempt, &limit, &cancelling, &moved)

		if errors.Is(err, pgx.ErrNoRows) {
			// Another server recovered it, or the agent renewed or finished it.
			return nil
		}

		if err != nil {
			return fmt.Errorf("read expired lease: %w", err)
		}

		if err := runStatement(ctx, tx, "expire attempt", abandon, operation, attempt, now); err != nil {
			return err
		}

		if moved || cancelling || attempt >= limit {
			ended := outcome{
				status:  protocol.StatusFailed,
				code:    "attempts_exhausted",
				message: "The agent never reported a result.",
			}

			if moved {
				ended = outcome{
					status:  protocol.StatusFailed,
					code:    "placement_superseded",
					message: "The instance was placed again before the agent reported a result.",
				}
			} else if cancelling {
				ended = outcome{
					status:  protocol.StatusCancelled,
					code:    "cancelled",
					message: "The agent stopped renewing its lease.",
				}
			}

			concluded = true

			return concludeOperation(ctx, tx, operation, ended, now)
		}

		if err := runStatement(ctx, tx, "requeue operation", requeue, operation); err != nil {
			return err
		}

		if err := notifyWaiter(ctx, tx, agent); err != nil {
			return err
		}

		return announceOperation(ctx, tx, operation)
	})

	return concluded && err == nil, err
}

// attemptState is a locked operation as its agent needs it.
type attemptState struct {
	instance uuid.UUID

	attempt int

	placement int64

	// leased is false once the instance has been placed again, whatever the operation's own state says.
	leased bool

	cancelling bool
}

func lockAttempt(
	ctx context.Context,
	tx pgx.Tx,
	caller agentIdentity,
	operation uuid.UUID,
) (attemptState, error) {
	const statement = `
		SELECT o.instance_id, o.attempt, o.placement, o.cancelling,
			o.state = 'leased' AND (o.detached OR (i.agent_id = o.agent_id AND i.placement = o.placement))
		FROM operations o JOIN agents a ON a.id = o.agent_id AND a.revoked_at IS NULL
		JOIN instances i ON i.id = o.instance_id
		WHERE o.id = $1 AND o.agent_id = $2 AND o.workspace_id = $3 FOR UPDATE OF o`

	scan := func(row pgx.CollectableRow) (state attemptState, err error) {
		err = row.Scan(&state.instance, &state.attempt, &state.placement, &state.cancelling, &state.leased)

		return state, err
	}

	return collectOne(ctx, tx, scan, "operation", statement, operation, caller.id, caller.workspace)
}

func findTarget(
	ctx context.Context,
	source database.Source,
	operation uuid.UUID,
	agent uuid.UUID,
) (uuid.UUID, error) {
	const statement = `
		SELECT t.id FROM operations o
		JOIN instances i ON i.id = o.instance_id
		JOIN targets t ON t.application_id = i.application_id AND t.environment_id = i.environment_id
		WHERE o.id = $1 AND o.agent_id = $2`

	return collectOne(ctx, source, pgx.RowTo[uuid.UUID], "operation", statement, operation, agent)
}

func lostLease() error {
	return fault.Conflict("lease_lost", "Another attempt holds this operation, or it has already ended.")
}

// storeEvents ignores sequences it already has and reports whether any were new.
func storeEvents(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	operation uuid.UUID,
	attempt int,
	received []protocol.Event,
) (bool, error) {
	const statement = `
		INSERT INTO operation_events (workspace_id, operation_id, attempt, sequence, stage, message, at, hook,
			procedure)
		SELECT $1, $2, $3, item.sequence, item.stage, item.message, item.at, item.hook, item.procedure
		FROM unnest($4::int[], $5::text[], $6::text[], $7::timestamptz[], $8::jsonb[], $9::jsonb[])
			AS item (sequence, stage, message, at, hook, procedure)
		ON CONFLICT DO NOTHING`

	received = received[:min(len(received), eventLimit)]

	if len(received) == 0 {
		return false, nil
	}

	sequences := make([]int, len(received))
	stages := make([]string, len(received))
	messages := make([]string, len(received))
	times := make([]time.Time, len(received))
	hooks := make([]*generated.HookPassage, len(received))
	procedures := make([]*generated.ProcedurePassage, len(received))

	for index, event := range received {
		if event.Sequence < 1 || event.Sequence > eventLimit {
			return false, fault.Invalid(fmt.Sprintf("Event sequences must be between 1 and %d.", eventLimit))
		}

		sequences[index] = event.Sequence
		stages[index] = cleanText(event.Stage, 100)
		messages[index] = cleanText(event.Message, messageLimit)
		times[index] = event.At
		hooks[index] = describePassage(event.Hook)
		procedures[index] = describeProcedure(event.Procedure)
	}

	tag, err := tx.Exec(
		ctx, statement, workspace, operation, attempt, sequences, stages, messages, times, hooks, procedures,
	)

	if err != nil {
		return false, fmt.Errorf("store operation events: %w", err)
	}

	return tag.RowsAffected() > 0, nil
}

// describePassage returns nil for a run it does not recognise. The event keeps its message either way.
func describePassage(passage *protocol.Passage) *generated.HookPassage {
	if passage == nil {
		return nil
	}

	described := &generated.HookPassage{
		Phase:        generated.HookPhase(passage.Phase),
		Kind:         generated.HookKind(passage.Kind),
		State:        generated.HookPassageState(passage.State),
		Code:         optionalText(cleanCode(passage.Code)),
		Try:          max(passage.Try, 1),
		Milliseconds: max(passage.Milliseconds, 0),
	}

	if passage.Phase == release.PhaseChange {
		if !ruleName.MatchString(passage.Rule) {
			return nil
		}

		described.Rule = &passage.Rule
	}

	if !described.Phase.Valid() || !described.Kind.Valid() || !described.State.Valid() {
		return nil
	}

	return described
}

// describeProcedure returns nil for a report it does not recognise. The event keeps its message either way.
func describeProcedure(passage *protocol.ProcedurePassage) *generated.ProcedurePassage {
	if passage == nil {
		return nil
	}

	name := generated.ProcedurePassageName(passage.Name)
	phase := generated.ProcedurePassagePhase(passage.Phase)

	if !name.Valid() || !phase.Valid() {
		return nil
	}

	return &generated.ProcedurePassage{
		Name:  name,
		Phase: phase,
		Code:  optionalText(cleanCode(passage.Code)),
	}
}

// concludeOperation ends an open operation and records what that means for its attempt, instance, and deployment step.
// The caller holds the target.
func concludeOperation(ctx context.Context, tx pgx.Tx, operation uuid.UUID, ended outcome, now time.Time) error {
	const finish = `
		UPDATE operations o SET state = $2, code = $3, message = $4, rolled_back = $5, finished_at = $6,
			lease_expires_at = NULL
		FROM instances i WHERE o.id = $1 AND i.id = o.instance_id AND o.state IN ` + openStates + `
		RETURNING o.workspace_id, i.application_id, i.environment_id, i.id, o.agent_id, o.deployment_id, o.release_id,
			o.kind, o.author_kind, coalesce(o.author_id, '00000000-0000-0000-0000-000000000000'), o.author_name,
			o.detached`

	const attempts = `
		UPDATE operation_attempts SET state = $2, code = $3, message = $4, finished_at = $5
		WHERE operation_id = $1 AND state = 'leased'`

	const steps = `
		UPDATE deployment_steps SET state = $2, message = $3 WHERE operation_id = $1 AND state = 'running'`

	const provenance = `
		UPDATE volume_takeovers SET verification = 'unverified' WHERE operation_id = $1 AND verification = 'pending'`

	const forget = `
		WITH crashes AS (DELETE FROM instance_crashes WHERE instance_id = $1)
		DELETE FROM instance_observations WHERE instance_id = $1`

	const erase = "DELETE FROM retained_data WHERE instance_id = $1"

	var about ending

	code := optionalText(ended.code)
	message := optionalText(ended.message)

	err := tx.QueryRow(ctx, finish, operation, ended.status, code, message, ended.restored, now).Scan(
		&about.workspace,
		&about.application,
		&about.environment,
		&about.instance,
		&about.agent,
		&about.deployment,
		&about.release,
		&about.kind,
		&about.author.Kind,
		&about.author.ID,
		&about.author.Name,
		&about.detached,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("finish operation: %w", err)
	}

	err = runStatement(ctx, tx, "finish attempt", attempts, operation, ended.status, code, message, now)

	if err != nil {
		return err
	}

	if err := runStatement(ctx, tx, "finish deployment step", steps, operation, ended.status, message); err != nil {
		return err
	}

	if err := runStatement(ctx, tx, "settle takeover provenance", provenance, operation); err != nil {
		return err
	}

	succeeded := ended.status == protocol.StatusSucceeded

	if about.kind == protocol.KindDeploy && !succeeded {
		if err := revertInstances(ctx, tx, []uuid.UUID{about.instance}); err != nil {
			return err
		}
	}

	if about.kind == protocol.KindDeploy && succeeded {
		if err := runStatement(ctx, tx, "settle server UUID", settleServer, about.instance, operation); err != nil {
			return err
		}
	}

	if about.kind == protocol.KindRemove && succeeded {
		if err := runStatement(ctx, tx, "remove instance", removeStatement, about.instance, now); err != nil {
			return err
		}

		if err := runStatement(ctx, tx, "forget observation", forget, about.instance); err != nil {
			return err
		}

		if err := abandonImports(ctx, tx, about.instance, now); err != nil {
			return err
		}
	}

	if about.kind == protocol.KindImport {
		if err := settleImport(ctx, tx, operation, ended, about, now); err != nil {
			return err
		}
	}

	if about.kind == protocol.KindErase && succeeded {
		if about.detached {
			if err := runStatement(ctx, tx, "forget moved data", markMovedErased, operation, now); err != nil {
				return err
			}
		} else if err := runStatement(ctx, tx, "forget retained data", erase, about.instance); err != nil {
			return err
		}
	}

	// Another operation may have been waiting for this instance.
	if err := notifyWaiter(ctx, tx, about.agent); err != nil {
		return err
	}

	if err := recordOperation(ctx, tx, operation, ended, about); err != nil {
		return err
	}

	if !succeeded {
		if err := reportContradiction(ctx, tx, operation); err != nil {
			return err
		}
	}

	return announceOperation(ctx, tx, operation)
}

// cancelOperations ends queued operations at once. With interrupt, those an agent holds are asked to stop.
func cancelOperations(
	ctx context.Context,
	tx pgx.Tx,
	operations []uuid.UUID,
	interrupt bool,
	stopped outcome,
	now time.Time,
) error {
	// Waiting for the row lock settles whether a concurrent claim won.
	const lock = "SELECT id FROM operations WHERE id = ANY ($1) AND state = 'queued' ORDER BY id FOR UPDATE"

	const flag = `
		UPDATE operations SET cancelling = true WHERE id = ANY ($1) AND state = 'leased' AND NOT cancelling`

	if len(operations) == 0 {
		return nil
	}

	queued, err := collectRows(ctx, tx, pgx.RowTo[uuid.UUID], "lock operations", lock, operations)

	if err != nil {
		return err
	}

	for _, operation := range queued {
		if err := concludeOperation(ctx, tx, operation, stopped, now); err != nil {
			return err
		}
	}

	if !interrupt {
		return nil
	}

	return runStatement(ctx, tx, "request cancellation", flag, operations)
}

// revertInstances wants the last release each instance deployed successfully, which is what an agent rolls back to.
func revertInstances(ctx context.Context, tx pgx.Tx, instances []uuid.UUID) error {
	const statement = `
		UPDATE instances i SET desired_release_id = (
			SELECT o.release_id FROM operations o
			WHERE o.instance_id = i.id AND o.kind = 'deploy' AND o.state = 'succeeded'
			ORDER BY o.created_at DESC, o.id DESC LIMIT 1)
		WHERE i.id = ANY ($1)`

	if len(instances) == 0 {
		return nil
	}

	return runStatement(ctx, tx, "revert desired release", statement, instances)
}

func announceOperation(ctx context.Context, tx pgx.Tx, operation uuid.UUID) error {
	const statement = `
		SELECT o.workspace_id, i.application_id, i.environment_id
		FROM operations o JOIN instances i ON i.id = o.instance_id WHERE o.id = $1`

	var environment uuid.UUID

	event := events.Event{Type: "operation.updated", Resource: operation, Environment: &environment}

	if err := tx.QueryRow(ctx, statement, operation).Scan(&event.Workspace, &event.Scope, &environment); err != nil {
		return fmt.Errorf("read operation owner: %w", err)
	}

	return events.Append(ctx, tx, event)
}

// buildPayload adds what a leased operation needs, including secrets. The result must not be logged.
func (handler *Handler) buildPayload(ctx context.Context, caller agentIdentity, held *lease) error {
	switch held.message.Kind {
	case protocol.KindDeploy:
		if held.release == nil {
			return nil
		}
	case protocol.KindStart, protocol.KindRestart, protocol.KindReinstall:
		return handler.attachRegistry(ctx, caller, held)
	default:
		return nil
	}

	manifest, digest, err := handler.loader(ctx, handler.pool, caller.workspace, *held.release)

	if err != nil {
		return fmt.Errorf("load release: %w", err)
	}

	_, actual, err := release.EncodeManifest(manifest)

	if err != nil {
		return err
	}

	if held.digest == nil || digest != *held.digest || actual != digest {
		return errors.New("the release no longer has the digest its deployment was started with")
	}

	payload := &protocol.Release{ID: held.release.String(), Digest: digest, Manifest: manifest}

	var references []release.Secret

	for _, variable := range manifest.Variables {
		if variable.Secret != nil {
			references = append(references, *variable.Secret)
		}
	}

	if len(references) > 0 {
		values, err := handler.vault.Open(ctx, handler.pool, caller.workspace, references)

		if err != nil {
			return fmt.Errorf("open release secrets: %w", err)
		}

		payload.Secrets = make(map[string]string, len(references))

		for _, variable := range manifest.Variables {
			if variable.Secret != nil {
				payload.Secrets[variable.Name] = values[*variable.Secret]
			}
		}
	}

	registries, err := handler.openRegistries(ctx, caller, manifest)

	if err != nil {
		return err
	}

	// Reading the release and its secrets takes time in which the attempt may have ended.
	if err := handler.checkLease(ctx, caller, held); err != nil {
		return err
	}

	held.message.Release = payload
	held.message.Registry = registries.workload
	held.message.Registries = registries.procedures

	return nil
}

// attachRegistry lets the agent pull the image of a release that it has already, in case the machine lost it.
func (handler *Handler) attachRegistry(ctx context.Context, caller agentIdentity, held *lease) error {
	const statement = "SELECT desired_release_id FROM instances WHERE id = $1"

	if handler.registries == nil {
		return nil
	}

	var wanted *uuid.UUID

	if err := handler.pool.QueryRow(ctx, statement, held.message.InstanceID).Scan(&wanted); err != nil {
		return fmt.Errorf("read desired release: %w", err)
	}

	if wanted == nil {
		return nil
	}

	manifest, _, err := handler.loader(ctx, handler.pool, caller.workspace, *wanted)

	if err != nil {
		return fmt.Errorf("load release: %w", err)
	}

	registries, err := handler.openRegistries(ctx, caller, manifest)

	if err != nil || (registries.workload == nil && len(registries.procedures) == 0) {
		return err
	}

	if err := handler.checkLease(ctx, caller, held); err != nil {
		return err
	}

	held.message.Registry = registries.workload
	held.message.Registries = registries.procedures

	return nil
}

// credentials is the registry access that one operation needs.
type credentials struct {
	workload *protocol.Registry

	procedures []protocol.Registry
}

func (handler *Handler) openRegistries(
	ctx context.Context,
	caller agentIdentity,
	manifest release.Manifest,
) (credentials, error) {
	var opened credentials

	if handler.registries == nil {
		return opened, nil
	}

	workload := manifest.Workload
	images := []string{workload.Image}

	for _, name := range release.ListProcedures() {
		if procedure := workload.SelectProcedure(name); procedure != nil && !slices.Contains(images, procedure.Image) {
			images = append(images, procedure.Image)
		}
	}

	for index, image := range images {
		if image == "" {
			continue
		}

		registry, err := handler.registries.Open(ctx, handler.pool, caller.workspace, image)

		if err != nil {
			return credentials{}, err
		}

		if index == 0 {
			opened.workload = registry
		} else if registry != nil {
			opened.procedures = append(opened.procedures, *registry)
		}
	}

	return opened, nil
}

// checkLease fails unless the agent still holds the attempt it is about to be sent.
func (handler *Handler) checkLease(ctx context.Context, caller agentIdentity, held *lease) error {
	const statement = `
		SELECT EXISTS (SELECT 1 FROM operations o JOIN agents a ON a.id = o.agent_id AND a.revoked_at IS NULL
			JOIN instances i ON i.id = o.instance_id AND i.agent_id = o.agent_id AND i.placement = o.placement
			WHERE o.id = $1 AND o.agent_id = $2 AND o.attempt = $3 AND o.state = 'leased' AND o.lease_expires_at > $4)`

	now, err := handler.clock(ctx, handler.pool)

	if err != nil {
		return err
	}

	var current bool

	message := held.message

	err = handler.pool.QueryRow(ctx, statement, message.ID, caller.id, message.Attempt, now).Scan(&current)

	if err != nil {
		return fmt.Errorf("read lease: %w", err)
	}

	if !current {
		return lostLease()
	}

	return nil
}
