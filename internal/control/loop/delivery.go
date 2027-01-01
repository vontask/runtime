package loop

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/governance"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	// deliveryLimit bounds a request, whose value is encoded in base64.
	deliveryLimit = 128 << 10

	credentialLimit = 64 << 10
)

// ServeSecrets stores a credential that a policy bundle asked for. Repeating an answer has no effect. Nothing here may
// log the value or anything derived from it, or return it.
func (handler *Handler) ServeSecrets(
	w http.ResponseWriter,
	r *http.Request,
	agent uuid.UUID,
	workspace uuid.UUID,
) error {
	var delivery protocol.SecretDelivery

	r.Body = http.MaxBytesReader(w, r.Body, deliveryLimit)

	if err := httpapi.Decode(r, &delivery); err != nil {
		return err
	}

	value := string(delivery.Value)

	if value == "" || len(value) > credentialLimit || !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
		return fault.Unprocessable(
			"invalid_credential", "A credential is text of 1 byte to 64 KiB without null characters.",
		)
	}

	err := database.Transact(r.Context(), handler.pool, func(tx pgx.Tx) error {
		return handler.acceptSecret(r.Context(), tx, workspace, agent, delivery)
	})

	if err != nil {
		return err
	}

	handler.wakeUp()
	w.WriteHeader(http.StatusNoContent)

	return nil
}

// acceptSecret refuses everything but the answer to a request that is still current. The request carries the path, the
// digest, and the key, so the agent need not repeat them.
func (handler *Handler) acceptSecret(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	agent uuid.UUID,
	delivery protocol.SecretDelivery,
) error {
	const find = `
		SELECT c.application_id, c.environment_id FROM secret_stages g JOIN loop_changes c ON c.id = g.change_id
		WHERE g.id = $1 AND g.workspace_id = $2`

	const confirm = `
		SELECT g.answered_at IS NOT NULL, c.path, ` + chosenStage + ` FROM secret_stages g
		JOIN loop_changes c ON c.id = g.change_id
		JOIN instances i ON i.id = c.instance_id
		WHERE g.id = $1 AND g.workspace_id = $2 AND i.id = $3 AND i.agent_id = $4 AND i.removed_at IS NULL
			AND i.placement = $5 AND c.placement = $5 AND c.current
		FOR UPDATE OF g`

	stage, err := uuid.Parse(delivery.Request)

	if err != nil {
		return fault.Missing("request")
	}

	instance, err := uuid.Parse(delivery.InstanceID)

	if err != nil {
		return fault.Missing("request")
	}

	target := target{workspace: workspace}
	err = tx.QueryRow(ctx, find, stage, workspace).Scan(&target.application, &target.environment)

	if errors.Is(err, pgx.ErrNoRows) {
		return fault.Missing("request")
	}

	if err != nil {
		return fmt.Errorf("read request for credential: %w", err)
	}

	if err := lockTarget(ctx, tx, target); err != nil {
		return err
	}

	var answered, chosen bool
	var path string

	row := tx.QueryRow(ctx, confirm, stage, workspace, instance, agent, delivery.Placement)
	err = row.Scan(&answered, &path, &chosen)

	if errors.Is(err, pgx.ErrNoRows) {
		return fault.Missing("request")
	}

	if err != nil {
		return fmt.Errorf("read request for credential: %w", err)
	}

	if answered {
		return nil
	}

	place := target.place(instance)
	policies, err := handler.resolve(ctx, tx, workspace, []governance.LoopPlace{place})

	if err != nil {
		return err
	}

	if rule := chooseRule(policies[place], path); !chosen && !rule.adopts() {
		return fault.Missing("request")
	}

	if err := handler.vault.FillStage(ctx, tx, workspace, stage, string(delivery.Value)); err != nil {
		return err
	}

	if err := touchTarget(ctx, tx, target, 0); err != nil {
		return err
	}

	return handler.informAgents(ctx, tx, workspace, []uuid.UUID{instance})
}
