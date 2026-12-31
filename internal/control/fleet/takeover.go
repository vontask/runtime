package fleet

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"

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
		httpapi.Fail(w, r, fault.Invalid("An instance cannot take over its own volume."))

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

	if err := notifyWaiter(ctx, tx, *found.agent); err != nil {
		return generated.Operation{}, err
	}

	err = audit.Write(ctx, tx, audit.Record{
		Workspace:   workspace,
		Action:      "instance.volume_taken",
		Kind:        "instance",
		Resource:    instance,
		Scope:       found.application,
		Environment: &found.environment,
		Details: map[string]any{
			"operationId": id, "agentId": *found.agent, "volume": takeover.Name, "sourceInstanceId": source,
			"sourceVolume": takeover.Volume, "replace": takeover.Replace,
		},
	})

	if err != nil {
		return generated.Operation{}, err
	}

	return readOperation(ctx, tx, workspace, id)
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
		return fault.Unprocessable("provider_unsupported", "The instance's agent cannot take over volumes.")
	}

	if found.running {
		return fault.Conflict("instance_running", "Stop the instance first. A volume may have only one writer.")
	}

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
			"data_elsewhere", "Another agent keeps the volume. Only an instance on that agent can take it over.",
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
