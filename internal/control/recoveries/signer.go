package recoveries

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/secrets"
	"github.com/vontask/runtime/internal/recovery"
)

// Signers is the shelf of the secret that signs backups.
var Signers = secrets.Shelf{
	Name: "recoverySigners", Table: "recovery_signers", Kind: "recovery-signer:",
	Identity: "'00000000-0000-0000-0000-000000000000'::uuid, id, 1", Present: "true",
}

// findSigner returns the public key, or nil before the first backup.
func findSigner(ctx context.Context, source database.Source) (*string, error) {
	var public string

	err := source.QueryRow(ctx, "SELECT signer FROM recovery_signers").Scan(&public)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read the signer of backups: %w", err)
	}

	return &public, nil
}

// openSigner creates the signer before the first backup, so that it is part of every one.
func openSigner(ctx context.Context, pool *pgxpool.Pool, vault *secrets.Vault) (*recovery.Signer, error) {
	signer, err := readSigner(ctx, pool, vault)

	if !errors.Is(err, pgx.ErrNoRows) {
		return signer, err
	}

	err = database.Transact(ctx, pool, func(tx pgx.Tx) error {
		return createSigner(ctx, tx, vault)
	})

	if err != nil {
		return nil, fmt.Errorf("create the signer of backups: %w", err)
	}

	// Another server may have been first.
	return readSigner(ctx, pool, vault)
}

func readSigner(ctx context.Context, pool *pgxpool.Pool, vault *secrets.Vault) (*recovery.Signer, error) {
	const statement = "SELECT id, ciphertext, nonce, wrapped_key, key_nonce, key_id FROM recovery_signers"

	var id uuid.UUID
	var sealed secrets.Envelope

	err := pool.QueryRow(ctx, statement).Scan(
		&id, &sealed.Ciphertext, &sealed.Nonce, &sealed.Wrapped, &sealed.Binding, &sealed.KeyID,
	)

	if err != nil {
		return nil, fmt.Errorf("read the signer of backups: %w", err)
	}

	value, err := vault.Unseal(ctx, Signers, uuid.Nil, id, 1, sealed)

	if err != nil {
		return nil, fmt.Errorf("open the signer of backups: %w", err)
	}

	seed, err := base64.StdEncoding.DecodeString(value)

	if err != nil {
		return nil, errors.New("the signer of backups is damaged")
	}

	return recovery.NewSigner(seed)
}

func createSigner(ctx context.Context, tx pgx.Tx, vault *secrets.Vault) error {
	const statement = `
		INSERT INTO recovery_signers (id, signer, ciphertext, nonce, wrapped_key, key_nonce, key_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT (singleton) DO NOTHING`

	seed := make([]byte, recovery.SeedSize)

	rand.Read(seed)

	signer, err := recovery.NewSigner(seed)

	if err != nil {
		return err
	}

	id, err := uuid.NewV7()

	if err != nil {
		return fmt.Errorf("create signer ID: %w", err)
	}

	sealed, err := vault.Seal(ctx, tx, Signers, uuid.Nil, id, 1, base64.StdEncoding.EncodeToString(seed))

	if err != nil {
		return err
	}

	_, err = tx.Exec(
		ctx, statement, id, signer.Public(), sealed.Ciphertext, sealed.Nonce, sealed.Wrapped, sealed.Binding,
		sealed.KeyID,
	)

	return err
}
