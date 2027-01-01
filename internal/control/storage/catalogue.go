package storage

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/delivery"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/secrets"
)

// tenantMark starts the reference of a profile that a workspace owns. The name of an operator's profile cannot contain a
// colon, so the two can never be confused.
const tenantMark = "workspace:"

// ImportCredentials is where the credentials of import profiles are kept.
var ImportCredentials = secrets.Shelf{
	Name: "importCredentials", Table: "import_profiles", Kind: "import:", Identity: "workspace_id, id, version",
	Present: "true",
}

// Tenancy holds what import profiles borrow from the rest of the control plane.
type Tenancy struct {
	Vault *secrets.Vault

	Gate access.Gate

	// Networks lists the private networks that the operator allows. Storage at other private addresses is refused.
	Networks []netip.Prefix

	Roots *x509.CertPool
}

// Catalogue finds what a workspace may import from, and serves the profiles that workspaces own.
type Catalogue struct {
	pool *pgxpool.Pool

	depot *Depot

	vault *secrets.Vault

	gate access.Gate

	networks []netip.Prefix

	client *http.Client
}

func NewCatalogue(pool *pgxpool.Pool, depot *Depot, tenancy Tenancy) *Catalogue {
	return &Catalogue{
		pool: pool, depot: depot, vault: tenancy.Vault, gate: tenancy.Gate, networks: tenancy.Networks,
		client: newClient(tenancy.Networks, tenancy.Roots),
	}
}

// tenant is a profile that a workspace owns. Never log it.
type tenant struct {
	id uuid.UUID

	version int

	store asset.Backend
}

type importKeys struct {
	Identifier string `json:"identifier"`

	Secret string `json:"secret"`
}

// Find returns the storage that the reference names within the workspace. It answers for a profile of another workspace
// as it does for one that does not exist.
func (catalogue *Catalogue) Find(ctx context.Context, workspace uuid.UUID, reference string) (Place, error) {
	if !strings.HasPrefix(reference, tenantMark) {
		shelf := catalogue.depot.Shelf(asset.PurposeImports)

		if !catalogue.admits(workspace, reference) {
			return Place{}, shelf.missing(reference)
		}

		return shelf.Find(ctx, reference)
	}

	id, err := dereference(reference)

	if err != nil {
		return Place{}, err
	}

	found, err := catalogue.open(ctx, workspace, id)

	if err != nil {
		return Place{}, err
	}

	opened := &place{
		depot: catalogue.depot, profile: &profile{name: reference}, purpose: asset.PurposeImports, backend: found.store,
	}

	return Place{Store: fence{place: opened}, Profile: reference}, nil
}

// admits reports whether the operator lets the workspace import from a profile. An undefined one is not refused here.
func (catalogue *Catalogue) admits(workspace uuid.UUID, name string) bool {
	defined := catalogue.depot.profiles[name]

	return defined == nil || defined.workspaces == nil || slices.Contains(defined.workspaces, workspace)
}

func (catalogue *Catalogue) open(ctx context.Context, workspace uuid.UUID, id uuid.UUID) (tenant, error) {
	const statement = `
		SELECT endpoint, region, bucket, prefix, path_style, version, ciphertext, nonce, wrapped_key, key_nonce,
			coalesce(key_id, '')
		FROM import_profiles WHERE workspace_id = $1 AND id = $2`

	var access asset.Access
	var sealed secrets.Envelope

	found := tenant{id: id}
	row := catalogue.pool.QueryRow(ctx, statement, workspace, id)

	err := row.Scan(
		&access.Endpoint, &access.Region, &access.Bucket, &access.Prefix, &access.Path, &found.version,
		&sealed.Ciphertext, &sealed.Nonce, &sealed.Wrapped, &sealed.Binding, &sealed.KeyID,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return tenant{}, fault.Missing("import profile")
	}

	if err != nil {
		return tenant{}, fmt.Errorf("read import profile: %w", err)
	}

	plain, err := catalogue.vault.Unseal(ctx, ImportCredentials, workspace, id, found.version, sealed)

	if err != nil {
		return tenant{}, fault.Unavailable(
			delivery.CodeCredential, "The credentials of this import profile cannot be decrypted. Enter them again.", err,
		)
	}

	var keys importKeys

	if json.Unmarshal([]byte(plain), &keys) != nil {
		// The parser's error could quote a credential.
		return tenant{}, errors.New("read import credentials")
	}

	access.Identifier, access.Secret, access.Client = keys.Identifier, keys.Secret, catalogue.client
	found.store = guarded{asset.NewRemote(access)}

	return found, nil
}

// Retain keeps a profile that a workspace owns from being deleted until the transaction ends. Call it in the transaction
// that records the reference, because the profile may be gone since it was found.
func Retain(ctx context.Context, source database.Source, workspace uuid.UUID, reference string) error {
	const statement = "SELECT id FROM import_profiles WHERE workspace_id = $1 AND id = $2 FOR KEY SHARE"

	if !strings.HasPrefix(reference, tenantMark) {
		return nil
	}

	id, err := dereference(reference)

	if err != nil {
		return err
	}

	err = source.QueryRow(ctx, statement, workspace, id).Scan(&id)

	if errors.Is(err, pgx.ErrNoRows) {
		return fault.Missing("import profile")
	}

	if err != nil {
		return fmt.Errorf("retain import profile: %w", err)
	}

	return nil
}

func refer(id uuid.UUID) string {
	return tenantMark + id.String()
}

// dereference accepts only the spelling that refer returns, since stored references are compared as text.
func dereference(reference string) (uuid.UUID, error) {
	id, err := uuid.Parse(strings.TrimPrefix(reference, tenantMark))

	if err != nil || refer(id) != reference {
		return uuid.Nil, fault.Missing("import profile")
	}

	return id, nil
}
