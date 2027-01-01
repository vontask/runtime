package discovery

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const (
	codeMissing = "not_found"

	codeForbidden = "forbidden"
)

// wanted is an instance that somebody asks to be searched.
type wanted struct {
	spot place

	agent *uuid.UUID

	allowed bool
}

func (handler *Handler) RequestSearch(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()

	var body generated.SearchRequest
	var items []generated.SearchOutcome

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		items, err = handler.request(ctx, tx, workspace, body.InstanceIds)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusAccepted, generated.SearchResult{Items: items})
}

// request raises the number of each instance. A search that somebody already waits for answers this request as well.
func (handler *Handler) request(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	ids []uuid.UUID,
) ([]generated.SearchOutcome, error) {
	const raise = `
		INSERT INTO discovery_inventories AS v (instance_id, workspace_id, request, requested_at)
		SELECT id, $2, 1, now() FROM unnest($1::uuid[]) AS wanted (id) ORDER BY id
		ON CONFLICT (instance_id) DO UPDATE SET requested_at = now(),
			request = CASE WHEN v.requested_at IS NULL THEN v.request + 1 ELSE v.request END`

	if err := access.Reachable(ctx, tx, workspace, access.FileRead); err != nil {
		return nil, err
	}

	found, err := findInstances(ctx, tx, workspace, ids)

	if err != nil {
		return nil, err
	}

	items := make([]generated.SearchOutcome, len(ids))
	agents := map[uuid.UUID]bool{}

	var accepted []uuid.UUID
	var spots []place

	for index, id := range ids {
		item, visible := found[id]
		outcome := generated.SearchOutcome{InstanceID: id}

		switch {
		case !visible:
			outcome.Code, outcome.Message = explain(codeMissing, "The instance does not exist.")
		case !item.allowed:
			outcome.Code, outcome.Message = explain(codeForbidden, "You need the file.read permission here.")
		case item.agent == nil:
			outcome.Code, outcome.Message = explain("not_placed", "The instance is not on any machine.")
		default:
			outcome.Accepted = true
			accepted = append(accepted, id)
			spots = append(spots, item.spot)
			agents[*item.agent] = true
		}

		items[index] = outcome
	}

	if len(accepted) == 0 {
		return items, nil
	}

	if _, err := tx.Exec(ctx, raise, accepted, workspace); err != nil {
		return nil, fmt.Errorf("request searches: %w", err)
	}

	if err := recordEach(ctx, tx, "inventory.requested", spots, nil); err != nil {
		return nil, err
	}

	if handler.refresher == nil {
		return items, nil
	}

	return items, handler.refresher.Refresh(ctx, tx, workspace, slices.SortedFunc(maps.Keys(agents), order))
}

// findInstances returns the instances that the caller can read.
func findInstances(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	ids []uuid.UUID,
) (map[uuid.UUID]wanted, error) {
	statement := `
		SELECT i.id, i.application_id, i.environment_id, i.agent_id,
			` + access.ScopedInstanceClause(ctx, "i.id", "i.application_id", "i.environment_id", 5) + `
		FROM instances i WHERE i.workspace_id = $1 AND i.id = ANY ($2) AND i.removed_at IS NULL
			AND ` + access.ScopedInstanceClause(ctx, "i.id", "i.application_id", "i.environment_id", 3)

	scan := func(row pgx.CollectableRow) (wanted, error) {
		item := wanted{spot: place{workspace: workspace}}
		err := row.Scan(
			&item.spot.instance, &item.spot.application, &item.spot.environment, &item.agent, &item.allowed,
		)

		return item, err
	}

	caller := access.Subject(ctx)

	items, err := collect(
		ctx, tx, scan, statement, workspace, ids, caller, access.Allowed(ctx, access.InstanceRead), caller,
		access.Allowed(ctx, access.FileRead),
	)

	if err != nil {
		return nil, err
	}

	found := make(map[uuid.UUID]wanted, len(items))

	for _, item := range items {
		found[item.spot.instance] = item
	}

	return found, nil
}

func (handler *Handler) DismissFiles(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()

	var body generated.FileDismissal
	var items []generated.FileOutcome

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		items, err = handler.dismiss(ctx, tx, workspace, body)

		return err
	})

	if err == nil {
		err = handler.reconsider(ctx, workspace, items)
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.FileDismissalResult{Items: items})
}

func (handler *Handler) dismiss(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.FileDismissal,
) ([]generated.FileOutcome, error) {
	// The decision is about the target, so it covers the path on every instance, including those removed since. The
	// order prevents deadlocks with an inventory that arrives meanwhile.
	const statement = `
		WITH decided AS (
			SELECT o.id FROM discovery_files f JOIN instances i ON i.id = f.instance_id
			JOIN instances n ON n.application_id = i.application_id AND n.environment_id = i.environment_id
			JOIN discovery_files o ON o.instance_id = n.id AND o.path = f.path
			WHERE f.id = ANY ($1) ORDER BY o.id FOR UPDATE OF o
		)
		UPDATE discovery_files SET dismissed = $2, adoption = NULL, adoption_code = NULL, adoption_message = NULL,
			adoption_draft_id = NULL
		WHERE id IN (SELECT id FROM decided) AND dismissed <> $2`

	if err := access.Anywhere(ctx, tx, workspace, access.ConfigWrite); err != nil {
		return nil, err
	}

	files, err := findFiles(ctx, tx, workspace, body.FileIds, "FOR UPDATE OF f")

	if err != nil {
		return nil, err
	}

	items := make([]generated.FileOutcome, len(body.FileIds))

	var accepted []uuid.UUID
	var spots []place

	for index, id := range body.FileIds {
		file, visible := files[id]
		outcome := generated.FileOutcome{FileID: id}

		switch {
		case !visible:
			outcome.Code, outcome.Message = explain(codeMissing, "The file does not exist.")
		case !file.edits:
			outcome.Code, outcome.Message = explain(codeForbidden, "You need the config.write permission here.")
		default:
			outcome.Accepted = true
			accepted = append(accepted, id)
			spots = append(spots, file.spot)
		}

		items[index] = outcome
	}

	if len(accepted) == 0 {
		return items, nil
	}

	if _, err := tx.Exec(ctx, statement, accepted, body.Dismissed); err != nil {
		return nil, fmt.Errorf("dismiss files: %w", err)
	}

	if err := handler.withdraw(ctx, tx, body, files); err != nil {
		return nil, err
	}

	details := map[string]any{"dismissed": body.Dismissed, "reason": body.Reason}

	return items, recordEach(ctx, tx, "discovered_file.dismissed", spots, details)
}

// reconsider lets the adopter look at the files that somebody has decided about. It runs after the decision, because
// whoever adopts files locks their target first.
func (handler *Handler) reconsider(ctx context.Context, workspace uuid.UUID, items []generated.FileOutcome) error {
	const find = `
		SELECT DISTINCT ON (i.application_id, i.environment_id) i.id FROM discovery_files f
		JOIN instances i ON i.id = f.instance_id WHERE f.workspace_id = $1 AND f.id = ANY ($2)
		ORDER BY i.application_id, i.environment_id`

	if handler.adopter == nil {
		return nil
	}

	var accepted []uuid.UUID

	for _, item := range items {
		if item.Accepted {
			accepted = append(accepted, item.FileID)
		}
	}

	instances, err := collect(ctx, handler.pool, pgx.RowTo[uuid.UUID], find, workspace, accepted)

	if err != nil {
		return err
	}

	for _, instance := range instances {
		err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
			return handler.adopter.ExpectFiles(ctx, tx, workspace, instance)
		})

		if err != nil {
			return err
		}
	}

	return nil
}

// withdraw ends the uploads of the files that somebody has just dismissed.
func (handler *Handler) withdraw(
	ctx context.Context,
	tx pgx.Tx,
	body generated.FileDismissal,
	files map[uuid.UUID]*stored,
) error {
	if handler.uploads == nil || !body.Dismissed {
		return nil
	}

	for _, id := range body.FileIds {
		file := files[id]

		if file == nil || !file.edits || !file.uncollected() {
			continue
		}

		if err := handler.uploads.WithdrawContent(ctx, tx, file.spot.workspace, Holder, id); err != nil {
			return err
		}
	}

	return nil
}

// recordEach writes one record for each application and environment, because their readers may differ. Every record
// says how many files or searches it covers, and names their instances.
func recordEach(
	ctx context.Context,
	tx pgx.Tx,
	action string,
	spots []place,
	details map[string]any,
) error {
	// The instance is zero in every key.
	affected := map[place][]uuid.UUID{}

	for _, spot := range spots {
		instance := spot.instance
		spot.instance = uuid.Nil
		affected[spot] = append(affected[spot], instance)
	}

	targets := slices.SortedFunc(maps.Keys(affected), func(first place, second place) int {
		if result := order(first.application, second.application); result != 0 {
			return result
		}

		return order(first.environment, second.environment)
	})

	for _, target := range targets {
		instances := affected[target]
		described := map[string]any{"count": len(instances)}

		maps.Copy(described, details)

		slices.SortFunc(instances, order)

		described["instanceIds"] = slices.Compact(instances)

		err := audit.Write(ctx, tx, audit.Record{
			Workspace: target.workspace, Action: action, Kind: "discovery", Scope: target.application,
			Environment: &target.environment, Details: described,
		})

		if err != nil {
			return err
		}
	}

	return nil
}

func order(first uuid.UUID, second uuid.UUID) int {
	return bytes.Compare(first[:], second[:])
}

func explain(code string, message string) (*string, *string) {
	return &code, &message
}
