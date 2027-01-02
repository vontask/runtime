package fleet

import (
	"bytes"
	"context"
	"encoding/json"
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
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/idempotency"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// holding is what an agent last reported about the data of a removed instance.
type holding struct {
	agent uuid.UUID

	volumes []protocol.Storage
}

func (handler *Handler) TakeVolume(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	instanceID generated.InstancePath,
	volume generated.VolumePath,
	params generated.TakeVolumeParams,
) {
	ctx := r.Context()

	var body generated.VolumeTakeover

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	request := protocol.Takeover{InstanceID: body.SourceInstanceID.String(), Volume: volume, Name: volume}

	if body.SourceVolume != nil {
		request.Volume = *body.SourceVolume
	}

	request.Replace = body.Replace != nil && *body.Replace

	if !release.ValidVolume(request.Volume) || !release.ValidVolume(request.Name) {
		httpapi.Fail(w, r, fault.Invalid("A volume's name is invalid."))

		return
	}

	if body.SourceInstanceID == instanceID {
		httpapi.Fail(w, r, fault.Invalid("An instance cannot use data from its own volume."))

		return
	}

	var operation generated.Operation

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		operation, err = handler.queueTakeover(ctx, tx, workspaceID, instanceID, request, params.IdempotencyKey)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusAccepted, operation)
}

// queueTakeover checks both instances under the locks of their targets, so that neither the erasure of the data nor
// another takeover can be queued at the same time.
func (handler *Handler) queueTakeover(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	instance uuid.UUID,
	takeover protocol.Takeover,
	key *string,
) (generated.Operation, error) {
	const attach = "INSERT INTO operations (id, workspace_id, instance_id, agent_id, kind, running, author_kind, " +
		"author_id, author_name, created_at, placement, takeover) " +
		"SELECT $1, $2, id, agent_id, 'takeover', false, $4, $5, $6, $7, placement, $8 FROM instances WHERE id = $3"

	source, err := uuid.Parse(takeover.InstanceID)

	if err != nil {
		return generated.Operation{}, fmt.Errorf("read source instance: %w", err)
	}

	places := make([]subject, 2)

	for index, id := range []uuid.UUID{instance, source} {
		if places[index], err = authoriseData(ctx, tx, workspace, id); err != nil {
			return generated.Operation{}, err
		}
	}

	id, err := uuid.NewV7()

	if err != nil {
		return generated.Operation{}, fmt.Errorf("create operation ID: %w", err)
	}

	id, created, err := idempotency.Reserve(ctx, tx, idempotency.Claim{
		Workspace: workspace,
		Action:    "instance.volume_taken",
		Key:       key,
		Body:      map[string]any{"instance": instance, "takeover": takeover},
		Resource:  id,
	})

	if err != nil {
		return generated.Operation{}, err
	}

	if !created {
		return readOperation(ctx, tx, workspace, id)
	}

	targets := []uuid.UUID{places[0].target, places[1].target}

	// Everybody takes these locks in the same order, because two takeovers could otherwise wait for each other.
	slices.SortFunc(targets, func(left uuid.UUID, right uuid.UUID) int { return bytes.Compare(left[:], right[:]) })

	for _, target := range slices.Compact(targets) {
		if _, err := lockTarget(ctx, tx, target, false); err != nil {
			return generated.Operation{}, err
		}
	}

	// The instance may have changed before the lock was taken.
	found, err := findSubject(ctx, tx, workspace, instance)

	if err != nil {
		return generated.Operation{}, err
	}

	// A volume that arrived after the last copy would stay behind on the old machine.
	if err := CheckMoving(ctx, tx, instance); err != nil {
		return generated.Operation{}, err
	}

	if err := handler.checkReceiver(ctx, tx, workspace, found, takeover.Name); err != nil {
		return generated.Operation{}, err
	}

	if err := checkSource(ctx, tx, source, *found.agent, takeover.Volume); err != nil {
		return generated.Operation{}, err
	}

	now, err := handler.clock(ctx, tx)

	if err != nil {
		return generated.Operation{}, err
	}

	for _, held := range []uuid.UUID{instance, source} {
		if err := CheckHeld(ctx, tx, workspace, held, now); err != nil {
			return generated.Operation{}, err
		}
	}

	capturedAt := now.UTC().Truncate(time.Microsecond)
	origin, err := readOrigin(ctx, tx, workspace, source)

	if err != nil {
		return generated.Operation{}, err
	}

	if origin.agent != nil {
		takeover.Source = &protocol.TakeoverSource{
			InstanceName: origin.name, ApplicationID: origin.application.String(),
			EnvironmentID: origin.environment.String(), AgentID: origin.agent.String(),
			Placement: origin.placement, Provider: origin.provider, CapturedAt: capturedAt,
		}
	}

	verification := protocol.VerificationUnavailable
	var sourceInstance, sourceName, sourceApplication, sourceEnvironment, sourceAgent, sourcePlacement,
		sourceProvider any

	if takeover.Source != nil {
		verification = protocol.VerificationPending
		sourceInstance, sourceName = source, origin.name
		sourceApplication, sourceEnvironment = origin.application, origin.environment
		sourceAgent, sourcePlacement, sourceProvider = *origin.agent, origin.placement, origin.provider
	}

	content, err := json.Marshal(takeover)

	if err != nil {
		return generated.Operation{}, fmt.Errorf("encode takeover: %w", err)
	}

	author := access.Current(ctx)

	err = runStatement(
		ctx, tx, "queue takeover", attach, id, workspace, instance, author.Kind, author.Identifier(), author.Name, now,
		string(content),
	)

	if err != nil {
		return generated.Operation{}, err
	}

	const provenance = `
		INSERT INTO volume_takeovers (workspace_id, operation_id, volume, source_volume, source_instance_id,
			source_instance_name, source_application_id, source_environment_id, source_agent_id, source_placement,
			source_provider, captured_at, verification)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`

	err = runStatement(
		ctx, tx, "record takeover provenance", provenance, workspace, id, takeover.Name, takeover.Volume,
		sourceInstance, sourceName, sourceApplication, sourceEnvironment, sourceAgent, sourcePlacement,
		sourceProvider, capturedAt, verification,
	)

	if err != nil {
		return generated.Operation{}, err
	}

	if err := notifyWaiter(ctx, tx, *found.agent); err != nil {
		return generated.Operation{}, err
	}

	details := map[string]any{
		"operationId": id, "agentId": *found.agent, "volume": takeover.Name, "sourceInstanceId": source,
		"sourceVolume": takeover.Volume, "replace": takeover.Replace,
	}

	if takeover.Source != nil {
		details["sourceInstanceName"] = takeover.Source.InstanceName
		details["sourceAgentId"] = takeover.Source.AgentID
		details["sourcePlacement"] = takeover.Source.Placement
		details["sourceProvider"] = takeover.Source.Provider
	}

	err = audit.Write(ctx, tx, audit.Record{
		Workspace:   workspace,
		Action:      "instance.volume_taken",
		Kind:        "instance",
		Resource:    instance,
		Scope:       found.application,
		Environment: &found.environment,
		Details:     details,
	})

	if err != nil {
		return generated.Operation{}, err
	}

	return readOperation(ctx, tx, workspace, id)
}

// origin is what the control plane knew about a removed instance when a takeover was queued.
type origin struct {
	name string

	application uuid.UUID

	environment uuid.UUID

	agent *uuid.UUID

	placement int64

	provider string
}

func readOrigin(ctx context.Context, tx pgx.Tx, workspace, instance uuid.UUID) (origin, error) {
	const statement = `
		SELECT name, application_id, environment_id, agent_id, placement, provider
		FROM instances WHERE workspace_id = $1 AND id = $2`

	var found origin

	err := tx.QueryRow(ctx, statement, workspace, instance).Scan(
		&found.name, &found.application, &found.environment, &found.agent, &found.placement, &found.provider,
	)

	if err != nil {
		return origin{}, fmt.Errorf("read takeover source: %w", err)
	}

	return found, nil
}

// takenRecord is one stored row of volume provenance.
type takenRecord struct {
	operation uuid.UUID

	volume string

	sourceVolume string

	sourceInstance *uuid.UUID

	sourceName *string

	sourceApplication *uuid.UUID

	sourceEnvironment *uuid.UUID

	sourceAgent *uuid.UUID

	sourcePlacement *int64

	sourceProvider *string

	capturedAt time.Time

	verification string

	verifiedAt *time.Time
}

// attachTakeovers adds the source and verification of every taken volume to the given operations.
func attachTakeovers(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	operations []generated.Operation,
) error {
	if len(operations) == 0 {
		return nil
	}

	const statement = `
		SELECT operation_id, volume, source_volume, source_instance_id, source_instance_name,
			source_application_id, source_environment_id, source_agent_id, source_placement, source_provider,
			captured_at, verification, verified_at
		FROM volume_takeovers
		WHERE workspace_id = $1 AND operation_id = ANY ($2)
		ORDER BY operation_id, volume`

	scan := func(row pgx.CollectableRow) (takenRecord, error) {
		var taken takenRecord

		err := row.Scan(
			&taken.operation, &taken.volume, &taken.sourceVolume, &taken.sourceInstance, &taken.sourceName,
			&taken.sourceApplication, &taken.sourceEnvironment, &taken.sourceAgent, &taken.sourcePlacement,
			&taken.sourceProvider, &taken.capturedAt, &taken.verification, &taken.verifiedAt,
		)

		return taken, err
	}

	ids := make([]uuid.UUID, len(operations))

	for index := range operations {
		ids[index] = operations[index].ID
	}

	found, err := collectRows(ctx, source, scan, "read taken volumes", statement, workspace, ids)

	if err != nil {
		return err
	}

	grouped := make(map[uuid.UUID][]generated.TakenVolume, len(operations))

	for _, taken := range found {
		item := generated.TakenVolume{
			Volume: taken.volume, SourceVolume: taken.sourceVolume, CapturedAt: taken.capturedAt,
			Verification: generated.TakenVolumeVerification(taken.verification), VerifiedAt: taken.verifiedAt,
		}

		if taken.sourceInstance != nil && taken.sourceAgent != nil && taken.sourcePlacement != nil {
			item.Source = &generated.TakenVolumeSource{
				InstanceID: *taken.sourceInstance, AgentID: *taken.sourceAgent, Placement: *taken.sourcePlacement,
			}

			item.Source.InstanceName = taken.sourceName
			item.Source.ApplicationID = taken.sourceApplication
			item.Source.EnvironmentID = taken.sourceEnvironment
			item.Source.Provider = taken.sourceProvider
		}

		if item.Source == nil {
			item.Verification = generated.TakenVolumeVerificationUnavailable
		}

		grouped[taken.operation] = append(grouped[taken.operation], item)
	}

	var missing []uuid.UUID

	for index := range operations {
		if items, exists := grouped[operations[index].ID]; exists {
			copied := items
			operations[index].TakenVolumes = &copied
		} else if operations[index].Kind == generated.OperationKindTakeover {
			missing = append(missing, operations[index].ID)
		}
	}

	if len(missing) == 0 {
		return nil
	}

	const legacy = `
		SELECT id, coalesce(takeover ->> 'name', takeover ->> 'volume', ''),
			coalesce(takeover ->> 'volume', takeover ->> 'name', '')
		FROM operations WHERE workspace_id = $1 AND id = ANY ($2) AND kind = 'takeover'`

	type untraced struct {
		id uuid.UUID

		volume string

		sourceVolume string
	}

	scanUntraced := func(row pgx.CollectableRow) (untraced, error) {
		var item untraced

		err := row.Scan(&item.id, &item.volume, &item.sourceVolume)

		return item, err
	}

	old, err := collectRows(ctx, source, scanUntraced, "read untraced takeovers", legacy, workspace, missing)

	if err != nil {
		return err
	}

	positions := make(map[uuid.UUID]int, len(operations))

	for index := range operations {
		positions[operations[index].ID] = index
	}

	for _, item := range old {
		position := positions[item.id]
		operations[position].TakenVolumes = &[]generated.TakenVolume{{
			Volume: item.volume, SourceVolume: item.sourceVolume, CapturedAt: operations[position].CreatedAt,
			Verification: generated.TakenVolumeVerificationUnavailable,
		}}
	}

	return nil
}

// authoriseData finds an instance whose data the caller may control and change.
func authoriseData(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, instance uuid.UUID) (subject, error) {
	found, err := findSubject(ctx, tx, workspace, instance)

	if err != nil {
		return subject{}, err
	}

	for _, permission := range []access.Permission{access.InstanceControl, access.FileWrite} {
		request := access.Request{
			Workspace: workspace, Permission: permission, Scope: found.application, Environment: &found.environment,
			Instance: instance,
		}

		if err := requireResource(ctx, tx, request, "instance"); err != nil {
			return subject{}, err
		}
	}

	return found, nil
}

func (handler *Handler) checkReceiver(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	found subject,
	volume string,
) error {
	if err := checkCommand(found); err != nil {
		return err
	}

	if !(provider{Capabilities: found.capabilities}).offers(protocol.CapabilityTakeover) {
		return fault.Unprocessable("provider_unsupported", "The instance's agent cannot use data from removed instances.")
	}

	if found.running {
		return fault.Conflict("instance_running", "Stop the instance first. A volume may have only one writer.")
	}

	return handler.checkDeclared(ctx, tx, workspace, found, volume)
}

// checkDeclared refuses a volume that the instance's release does not mount.
func (handler *Handler) checkDeclared(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	found subject,
	volume string,
) error {
	manifest, _, err := handler.loader(ctx, tx, workspace, *found.release)

	if err != nil {
		return fmt.Errorf("load release: %w", err)
	}

	for _, declared := range manifest.Workload.Volumes {
		if declared.Name == volume {
			return nil
		}
	}

	return fault.Unprocessable("volume_undeclared", "The instance's release has no volume with this name.")
}

// checkSource confirms that the agent holds the volume and that nothing else is about to happen to it.
func checkSource(ctx context.Context, tx pgx.Tx, source uuid.UUID, agent uuid.UUID, volume string) error {
	const read = "SELECT agent_id, volumes FROM retained_data WHERE instance_id = $1"

	const erasing = `
		SELECT EXISTS (SELECT 1 FROM operations WHERE instance_id = $1 AND kind = 'erase' AND state IN ` + openStates + `)`

	scan := func(row pgx.CollectableRow) (kept holding, err error) {
		err = row.Scan(&kept.agent, &kept.volumes)

		return kept, err
	}

	kept, err := collectOne(ctx, tx, scan, "retained data", read, source)

	if err != nil {
		return err
	}

	if kept.agent != agent {
		return fault.Conflict(
			"data_elsewhere", "Another machine keeps the volume. Only an instance on that machine can use it.",
		)
	}

	if !slices.ContainsFunc(kept.volumes, func(kept protocol.Storage) bool { return kept.Name == volume }) {
		return fault.Missing("retained volume")
	}

	pending, err := collectOne(ctx, tx, pgx.RowTo[bool], "erasure", erasing, source)

	if err != nil {
		return err
	}

	if pending {
		return fault.Conflict("data_erasing", "The data is being deleted.")
	}

	return checkTakeovers(ctx, tx, source)
}

// checkTakeovers fails while an instance is about to take over a volume of the given one.
func checkTakeovers(ctx context.Context, tx pgx.Tx, source uuid.UUID) error {
	const statement = `
		SELECT EXISTS (SELECT 1 FROM operations WHERE kind = 'takeover' AND takeover ->> 'instanceId' = $1
			AND state IN ` + openStates + `)`

	pending, err := collectOne(ctx, tx, pgx.RowTo[bool], "takeover", statement, source.String())

	if err != nil {
		return err
	}

	if pending {
		return fault.Conflict("data_claimed", "Another instance is taking over a volume of this one.")
	}

	return nil
}
