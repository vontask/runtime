package secrets_test

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/keyring"
	"github.com/vontask/runtime/internal/control/secrets"
	"github.com/vontask/runtime/internal/release"
)

type object = map[string]any

type fixture struct {
	control   *controltest.Control
	root      *controltest.Caller
	workspace generated.Workspace
	prefix    string
	vault     *secrets.Vault
}

func newFixture(t *testing.T) *fixture {
	t.Helper()

	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")

	// The same key as controltest.
	return &fixture{control, root, workspace, prefix, secrets.NewVault(newRing(t, control.Pool, 0))}
}

// newRing returns the ring of another server that holds the given keys. Each number stands for one key.
func newRing(t *testing.T, pool *pgxpool.Pool, keys ...byte) *keyring.Ring {
	t.Helper()

	ring, err := keyring.New(pool, func() ([][]byte, error) {
		var masters [][]byte

		for _, key := range keys {
			masters = append(masters, bytes.Repeat([]byte{key}, 32))
		}

		return masters, nil
	}, slog.New(slog.DiscardHandler))

	if err != nil {
		t.Fatal(err)
	}

	return ring
}

func (f *fixture) secret(t *testing.T, name, value string) string {
	t.Helper()

	return controltest.Expect[generated.Secret](t, f.root, 201, "POST", f.prefix+"/secrets",
		object{"scopeId": f.workspace.RootScopeID, "name": name, "value": value}).ID.String()
}

func (f *fixture) open(t *testing.T, references ...release.Secret) (map[release.Secret]string, error) {
	t.Helper()

	return f.vault.Open(t.Context(), f.control.Pool, f.workspace.ID, references)
}

func TestVaultOpensExactVersions(t *testing.T) {
	f := newFixture(t)
	id := f.secret(t, "token", "first")
	other := f.secret(t, "other", "third")

	version := controltest.Expect[generated.Version](t, f.root, 201, "POST", f.prefix+"/secrets/"+id+"/versions",
		object{"value": "second"})

	if version.Version != 2 {
		t.Fatalf("the new version is %d", version.Version)
	}

	first, second := release.Secret{ID: id, Version: 1}, release.Secret{ID: id, Version: 2}
	third := release.Secret{ID: other, Version: 1}
	values, err := f.open(t, first, second, third, first)

	if err != nil || len(values) != 3 || values[first] != "first" ||
		values[second] != "second" || values[third] != "third" {
		t.Fatalf("opened %d values: %v", len(values), err)
	}

	if _, err := f.open(t, first, release.Secret{ID: id, Version: 3}); err == nil {
		t.Fatal("a missing version was ignored")
	}

	if _, err := f.vault.Open(t.Context(), f.control.Pool, uuid.New(), []release.Secret{first}); err == nil {
		t.Fatal("another workspace opened the secret")
	}

	wrong := secrets.NewVault(newRing(t, f.control.Pool, 1))

	if _, err := wrong.Open(t.Context(), f.control.Pool, f.workspace.ID, []release.Secret{first}); err == nil {
		t.Fatal("another master key opened the secret")
	}

	controltest.Refuse(t, f.root, "secret_exists", "POST", f.prefix+"/secrets",
		object{"scopeId": f.workspace.RootScopeID, "name": "token", "value": "x"})
}

func TestAlteredCiphertextIsRejected(t *testing.T) {
	const flip = "UPDATE secret_versions SET %c = set_byte(%c, 0, get_byte(%c, 0) # 1) WHERE secret_id = $1"

	f := newFixture(t)

	for _, column := range []string{"ciphertext", "nonce", "wrapped_key", "key_nonce"} {
		id := f.secret(t, "altered-"+column, "canary value")

		if _, err := f.control.Pool.Exec(t.Context(), strings.ReplaceAll(flip, "%c", column), id); err != nil {
			t.Fatal(err)
		}

		if _, err := f.open(t, release.Secret{ID: id, Version: 1}); err == nil {
			t.Errorf("an altered %s was accepted", column)
		}

		response := f.root.Send(t, "POST", f.prefix+"/secrets/"+id+"/versions/1/reveal", object{})

		if response.Status != 500 || strings.Contains(string(response.Body), "canary value") {
			t.Errorf("revealing an altered %s returned %d: %s", column, response.Status, response.Body)
		}
	}

	// A complete row copied from another secret is authentic, but not for this identity.
	const swap = `
		UPDATE secret_versions v SET ciphertext = s.ciphertext, nonce = s.nonce, wrapped_key = s.wrapped_key,
			key_nonce = s.key_nonce
		FROM secret_versions s WHERE v.secret_id = $1 AND s.secret_id = $2`

	target, source := f.secret(t, "target", "a"), f.secret(t, "source", "b")

	if _, err := f.control.Pool.Exec(t.Context(), swap, target, source); err != nil {
		t.Fatal(err)
	}

	if _, err := f.open(t, release.Secret{ID: target, Version: 1}); err == nil {
		t.Fatal("a value moved from another secret was accepted")
	}
}

func TestRevealFailsWhenItCannotBeAudited(t *testing.T) {
	f := newFixture(t)
	id := f.secret(t, "token", "canary value")

	const refuse = "ALTER TABLE audits ADD CHECK (action <> 'secret.revealed')"

	if _, err := f.control.Pool.Exec(t.Context(), refuse); err != nil {
		t.Fatal(err)
	}

	response := f.root.Send(t, "POST", f.prefix+"/secrets/"+id+"/versions/1/reveal", object{})

	if response.Status < 500 || strings.Contains(string(response.Body), "canary value") {
		t.Fatalf("an unaudited reveal returned %d: %s", response.Status, response.Body)
	}
}
