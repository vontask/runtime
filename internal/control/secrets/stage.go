package secrets

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// Stages is the shelf of values that wait for the publication of a live change. No release can refer to one.
var Stages = Shelf{
	Name: "stagedSecrets", Table: "secret_stages", Kind: "stage:", Identity: "workspace_id, id, 1",
	Present: "ciphertext IS NOT NULL",
}

// StagePrefix starts the name of a secret that has no version yet. The name that it is meant to have stays free until
// publication.
const StagePrefix = "staged-"

// FillStage stores the answer to a request. The caller holds the row and has found that it has none.
func (vault *Vault) FillStage(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	stage uuid.UUID,
	value string,
) error {
	const statement = `
		UPDATE secret_stages SET answered_at = now(), ciphertext = $2, nonce = $3, wrapped_key = $4, key_nonce = $5,
			key_id = $6
		WHERE id = $1`

	sealed, err := vault.Seal(ctx, tx, Stages, workspace, stage, 1, value)

	if err != nil {
		return err
	}

	_, err = tx.Exec(
		ctx, statement, stage, sealed.Ciphertext, sealed.Nonce, sealed.Wrapped, sealed.Binding, sealed.KeyID,
	)

	if err != nil {
		return fmt.Errorf("store staged secret: %w", err)
	}

	return nil
}

// OpenStages returns the values that agents delivered. Never log the result or return it from an endpoint.
func (vault *Vault) OpenStages(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	stages []uuid.UUID,
) (map[uuid.UUID]string, error) {
	const statement = `
		SELECT id, ciphertext, nonce, wrapped_key, key_nonce, key_id FROM secret_stages
		WHERE workspace_id = $1 AND id = ANY ($2) AND ciphertext IS NOT NULL`

	rows, err := source.Query(ctx, statement, workspace, stages)

	if err != nil {
		return nil, fmt.Errorf("read staged secrets: %w", err)
	}

	envelopes := map[uuid.UUID]Envelope{}

	var id uuid.UUID
	var sealed Envelope

	scanned := []any{&id, &sealed.Ciphertext, &sealed.Nonce, &sealed.Wrapped, &sealed.Binding, &sealed.KeyID}

	_, err = pgx.ForEachRow(rows, scanned, func() error {
		envelopes[id] = sealed
		sealed = Envelope{}

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("read staged secrets: %w", err)
	}

	values := make(map[uuid.UUID]string, len(envelopes))

	for id, sealed := range envelopes {
		values[id], err = vault.Unseal(ctx, Stages, workspace, id, 1, sealed)

		if err != nil {
			return nil, fmt.Errorf("open staged secret %s: %w", id, err)
		}
	}

	return values, nil
}

// SettleStages turns the staged values of a draft into versions, in the transaction that publishes it.
func (vault *Vault) SettleStages(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, draft uuid.UUID) error {
	const read = `
		SELECT id, secret_id, name FROM secret_stages WHERE workspace_id = $1 AND draft_id = $2
		ORDER BY secret_id FOR UPDATE`

	const advance = `
		UPDATE secrets s SET latest_version = latest_version + 1, updated_at = now(),
			name = CASE WHEN latest_version = 0 THEN $3 ELSE name END
		WHERE workspace_id = $1 AND id = $2 RETURNING ` + secretColumns

	const erase = "DELETE FROM secret_stages WHERE id = ANY ($1)"

	type stage struct {
		ID uuid.UUID

		Secret uuid.UUID

		Name string
	}

	rows, err := tx.Query(ctx, read, workspace, draft)

	if err != nil {
		return fmt.Errorf("read staged secrets: %w", err)
	}

	stages, err := pgx.CollectRows(rows, pgx.RowToStructByPos[stage])

	if err != nil {
		return fmt.Errorf("read staged secrets: %w", err)
	}

	if len(stages) == 0 {
		return nil
	}

	ids := make([]uuid.UUID, len(stages))

	for index, stage := range stages {
		ids[index] = stage.ID
	}

	values, err := vault.OpenStages(ctx, tx, workspace, ids)

	if err != nil {
		return err
	}

	for _, stage := range stages {
		rows, err := tx.Query(ctx, advance, workspace, stage.Secret, stage.Name)

		if err != nil {
			return fmt.Errorf("create version of secret: %w", err)
		}

		secret, err := pgx.CollectExactlyOneRow(rows, scanSecret)

		if err := explainName(err); err != nil {
			return err
		}

		version := identity{workspace: workspace, secret: stage.Secret, version: secret.LatestVersion}

		if err := vault.store(ctx, tx, version, values[stage.ID]); err != nil {
			return err
		}

		if err := recordStage(ctx, tx, workspace, secret); err != nil {
			return err
		}
	}

	if _, err := tx.Exec(ctx, erase, ids); err != nil {
		return fmt.Errorf("erase staged secrets: %w", err)
	}

	return nil
}

// explainName tells that another secret took the name since the change was evaluated. The next evaluation avoids it.
func explainName(err error) error {
	var failure *pgconn.PgError

	if errors.As(err, &failure) && failure.Code == "23505" {
		return fault.Conflict("secret_name_taken", "Another secret has received the same name in the meantime.")
	}

	if err != nil {
		return fmt.Errorf("create version of secret: %w", err)
	}

	return nil
}

func recordStage(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, secret generated.Secret) error {
	action := "secret.rotated"

	if secret.LatestVersion == 1 {
		action = "secret.created"
	}

	return recordSecret(ctx, tx, workspace, secret, secret.LatestVersion, action)
}
