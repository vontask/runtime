// Package secrets stores encrypted values with immutable versions.
//
// Vault.Open is the only way another package obtains values. The fleet calls it for an operation it has just leased and
// passes the references from releases.LoadManifest. The caller must already have established that the receiver is
// entitled to every referenced secret.
package secrets

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/keyring"
	"github.com/vontask/runtime/internal/release"
)

// Vault encrypts and decrypts secret versions.
type Vault struct {
	ring *keyring.Ring
}

func NewVault(ring *keyring.Ring) *Vault {
	return &Vault{ring: ring}
}

// Store encrypts a value as one exact version of a secret inside the caller's transaction. The caller has authorised
// the write, chosen the version, and updated the secret's latest version.
func (vault *Vault) Store(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	secret uuid.UUID,
	version int,
	value string,
) error {
	return vault.store(ctx, tx, identity{workspace: workspace, secret: secret, version: version}, value)
}

// Open returns the value of every reference, using one query. It fails when any version is missing, belongs to another
// workspace, or was altered. Never log the result or return it from an endpoint.
func (vault *Vault) Open(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	references []release.Secret,
) (map[release.Secret]string, error) {
	const statement = `
		SELECT v.secret_id, v.version, v.ciphertext, v.nonce, v.wrapped_key, v.key_nonce,
			coalesce(v.key_id, '')
		FROM secret_versions v
		JOIN unnest($2::uuid[], $3::int[]) AS wanted (secret_id, version) USING (secret_id, version)
		WHERE v.workspace_id = $1`

	values := make(map[release.Secret]string, len(references))

	if len(references) == 0 {
		return values, nil
	}

	unique := make(map[release.Secret]struct{}, len(references))
	secrets := make([]uuid.UUID, 0, len(references))
	versions := make([]int, 0, len(references))

	for _, reference := range references {
		if _, repeated := unique[reference]; repeated {
			continue
		}

		id, err := uuid.Parse(reference.ID)

		if err != nil {
			return nil, fmt.Errorf("secret reference has an invalid ID: %w", err)
		}

		unique[reference] = struct{}{}

		secrets = append(secrets, id)
		versions = append(versions, reference.Version)
	}

	rows, err := source.Query(ctx, statement, workspace, secrets, versions)

	if err != nil {
		return nil, fmt.Errorf("read secret versions: %w", err)
	}

	type record struct {
		identity identity

		sealed Envelope
	}

	records, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (record, error) {
		found := record{identity: identity{workspace: workspace}}

		err := row.Scan(
			&found.identity.secret,
			&found.identity.version,
			&found.sealed.Ciphertext,
			&found.sealed.Nonce,
			&found.sealed.Wrapped,
			&found.sealed.Binding,
			&found.sealed.KeyID,
		)

		return found, err
	})

	if err != nil {
		return nil, fmt.Errorf("read secret versions: %w", err)
	}

	if len(records) != len(unique) {
		return nil, fmt.Errorf("%d of %d secret versions are missing", len(unique)-len(records), len(unique))
	}

	for _, found := range records {
		value, err := vault.open(ctx, found.identity, found.sealed)

		if err != nil {
			return nil, fmt.Errorf("open secret %s version %d: %w", found.identity.secret, found.identity.version, err)
		}

		values[release.Secret{ID: found.identity.secret.String(), Version: found.identity.version}] = value
	}

	return values, nil
}

// store encrypts a value as a new version. The caller holds the secret's row and has chosen the version number.
func (vault *Vault) store(ctx context.Context, tx pgx.Tx, identity identity, value string) error {
	const statement = `
		INSERT INTO secret_versions (id, workspace_id, secret_id, version, ciphertext, nonce, wrapped_key, key_nonce,
			key_id, author_kind, author_id, author_name)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`

	id, err := uuid.NewV7()

	if err != nil {
		return fmt.Errorf("create version ID: %w", err)
	}

	sealed, err := vault.seal(ctx, tx, identity, value)

	if err != nil {
		return err
	}

	author := access.Current(ctx)

	_, err = tx.Exec(
		ctx,
		statement,
		id,
		identity.workspace,
		identity.secret,
		identity.version,
		sealed.Ciphertext,
		sealed.Nonce,
		sealed.Wrapped,
		sealed.Binding,
		sealed.KeyID,
		author.Kind,
		author.Identifier(),
		author.Name,
	)

	if err != nil {
		return fmt.Errorf("store secret version: %w", err)
	}

	return nil
}
