package server_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func clientSshKey(t *testing.T, comment string) (string, string) {
	t.Helper()

	public, _, err := ed25519.GenerateKey(rand.Reader)

	if err != nil {
		t.Fatal(err)
	}

	key, err := ssh.NewPublicKey(ed25519.PublicKey(public))

	if err != nil {
		t.Fatal(err)
	}

	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))

	if comment != "" {
		line += " " + comment
	}

	return line, ssh.FingerprintSHA256(key)
}

func TestSshKeysBelongToTheAccount(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	_, prefix := controltest.Tenant(t, root, "main")

	listed := controltest.Expect[generated.SSHKeyList](t, root, 200, http.MethodGet, "/me/ssh-keys", nil)

	if len(listed.Items) != 0 {
		t.Fatalf("new account has keys: %+v", listed.Items)
	}

	controltest.Refuse(t, root, "ssh_key_invalid", http.MethodPost, "/me/ssh-keys", map[string]any{
		"name": "bad", "publicKey": "not a key",
	})

	publicKey, fingerprint := clientSshKey(t, "laptop")
	key := controltest.Expect[generated.SSHKey](t, root, 201, http.MethodPost, "/me/ssh-keys", map[string]any{
		"name": "Laptop", "publicKey": publicKey,
	})

	if key.Algorithm != ssh.KeyAlgoED25519 || key.Fingerprint != fingerprint || key.Comment != "laptop" {
		t.Fatalf("unexpected key: %+v", key)
	}

	if key.PublicKey != strings.TrimSpace(strings.Split(publicKey, " laptop")[0]) && !strings.HasPrefix(publicKey, key.PublicKey) {
		t.Fatalf("public key is not canonical: %q", key.PublicKey)
	}

	// The same key cannot be enrolled twice on one account.
	controltest.Refuse(t, root, "ssh_key_exists", http.MethodPost, "/me/ssh-keys", map[string]any{
		"name": "Again", "publicKey": publicKey,
	})

	// Another account can enrol the same public key for itself, but cannot remove someone else's.
	controltest.Expect[generated.Member](t, root, 201, http.MethodPost, prefix+"/members", map[string]any{
		"email": "ada@example.com", "name": "Ada", "password": controltest.Password,
	})
	other := control.Enter(t, "ada@example.com")
	second := controltest.Expect[generated.SSHKey](t, other, 201, http.MethodPost, "/me/ssh-keys", map[string]any{
		"name": "Shared", "publicKey": publicKey,
	})

	if second.Fingerprint != fingerprint || second.ID == key.ID {
		t.Fatalf("second account key: %+v", second)
	}

	controltest.Refuse(t, other, "not_found", http.MethodDelete, "/me/ssh-keys/"+key.ID.String(), nil)

	// An API token cannot manage how its owner signs in.
	created := controltest.Expect[generated.TokenCreated](t, root, 201, http.MethodPost, prefix+"/tokens", map[string]any{
		"name": "ci",
	})
	token := control.Bearer(created.Value)
	controltest.Refuse(t, token, "forbidden", http.MethodGet, "/me/ssh-keys", nil)
	controltest.Refuse(t, token, "forbidden", http.MethodPost, "/me/ssh-keys", map[string]any{
		"name": "Token", "publicKey": publicKey,
	})

	controltest.Expect[any](t, root, 204, http.MethodDelete, "/me/ssh-keys/"+key.ID.String(), nil)
	controltest.Refuse(t, root, "not_found", http.MethodDelete, "/me/ssh-keys/"+key.ID.String(), nil)

	items := controltest.Expect[generated.SSHKeyList](t, root, 200, http.MethodGet, "/me/ssh-keys", nil).Items
	if len(items) != 0 {
		t.Fatalf("deleted key remains: %+v", items)
	}

	if items = controltest.Expect[generated.SSHKeyList](t, other, 200, http.MethodGet, "/me/ssh-keys", nil).Items; len(items) != 1 {
		t.Fatalf("other account lost its key: %+v", items)
	}

	for _, action := range []string{"ssh_key.created", "ssh_key.deleted"} {
		var count int

		if err := control.Pool.QueryRow(t.Context(),
			"SELECT count(*) FROM audits WHERE action = $1 AND outcome = 'succeeded'", action,
		).Scan(&count); err != nil || count == 0 {
			t.Errorf("audit %s: count %d, err %v", action, count, err)
		}
	}
}

func TestSshKeysNeedAFreshSignInAndFutureExpiry(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	publicKey, _ := clientSshKey(t, "")

	controltest.Refuse(t, root, "invalid_request", http.MethodPost, "/me/ssh-keys", map[string]any{
		"name": "Expired", "publicKey": publicKey, "expiresAt": "2020-01-01T00:00:00Z",
	})

	if _, err := control.Pool.Exec(t.Context(), "UPDATE sessions SET created_at = now() - interval '1 hour'"); err != nil {
		t.Fatal(err)
	}

	controltest.Refuse(t, root, "fresh_sign_in_required", http.MethodPost, "/me/ssh-keys", map[string]any{
		"name": "Laptop", "publicKey": publicKey,
	})

	fresh := control.Enter(t, "root@example.com")
	controltest.Expect[generated.SSHKey](t, fresh, 201, http.MethodPost, "/me/ssh-keys", map[string]any{
		"name": "Laptop", "publicKey": publicKey, "expiresAt": "2099-01-01T00:00:00Z",
	})
}
