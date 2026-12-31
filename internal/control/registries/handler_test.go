package registries_test

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/keyring"
	"github.com/vontask/runtime/internal/control/registries"
	"github.com/vontask/runtime/internal/control/secrets"
	"github.com/vontask/runtime/internal/control/settings"
	"github.com/vontask/runtime/internal/ledger"
	"github.com/vontask/runtime/internal/protocol"
)

type object = map[string]any

func masters(numbers ...byte) func() ([][]byte, error) {
	return func() ([][]byte, error) {
		var loaded [][]byte
		for _, number := range numbers {
			loaded = append(loaded, bytes.Repeat([]byte{number}, 32))
		}
		return loaded, nil
	}
}

// reader opens registries with nothing but the given master keys.
func reader(t *testing.T, control *controltest.Control, numbers ...byte) (*registries.Handler, *keyring.Ring) {
	t.Helper()
	logger := slog.New(slog.DiscardHandler)
	ring, err := keyring.New(control.Pool, masters(numbers...), logger)
	if err != nil {
		t.Fatal(err)
	}
	vault := secrets.NewVault(ring)
	ring.Adopt(secrets.RecordRetirement, vault.Holding(control.Pool, registries.Passwords, logger))
	if err := ring.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	return registries.NewHandler(control.Pool, vault), ring
}

func open(
	t *testing.T, control *controltest.Control, handler *registries.Handler, workspace uuid.UUID, image string,
) *protocol.Registry {
	t.Helper()
	found, err := handler.Open(t.Context(), control.Pool, workspace, image)
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// The control plane searches every response, log, and table for the passwords when each test ends.
func TestRegistriesAreStoredEncryptedAndReplaced(t *testing.T) {
	control := controltest.Start(t, func(configured *settings.Settings) { configured.Masters = masters(1, 2) })
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	other, _ := controltest.Tenant(t, root, "other")
	handler, _ := reader(t, control, 1, 2)
	path := prefix + "/registries/"

	put := func(host, username, password string) generated.Registry {
		t.Helper()
		return controltest.Expect[generated.Registry](t, root, 200, "PUT", path+host, object{
			"username": username, "password": password,
		})
	}

	put("registry.example.com:5000", "deploy", "first-password-81")
	if stored := put("Registry.Example.com:5000", "robot", "second-password-82"); stored.Host != "registry.example.com:5000" {
		t.Errorf("the host is %q", stored.Host)
	}
	put("index.docker.io", "hub", "third-password-83")

	listed := controltest.Expect[generated.RegistryList](t, root, 200, "GET", prefix+"/registries", nil).Items
	if len(listed) != 2 || listed[0].Host != "docker.io" || listed[1].Username != "robot" {
		t.Fatalf("listed %+v", listed)
	}

	for image, password := range map[string]string{
		"registry.example.com:5000/team/app:1": "second-password-82", "alpine": "third-password-83",
		"library/alpine:3": "third-password-83", "registry.example.com/team/app": "",
	} {
		found := open(t, control, handler, workspace.ID, image)
		if (found == nil) != (password == "") || (found != nil && found.Password != password) {
			t.Errorf("%s opened the wrong registry", image)
		}
		if open(t, control, handler, other.ID, image) != nil {
			t.Errorf("another workspace opened the registry of %s", image)
		}
	}

	for _, host := range []string{"registry", "bad_host.example.com", "example.com:port", "-a.example.com"} {
		controltest.Refuse(t, root, "invalid_request", "PUT", path+host, object{"username": "a", "password": "fourth-pass-84"})
	}
	controltest.Refuse(t, root, "invalid_request", "PUT", path+"b.example.com", object{
		"username": "a", "password": "fourth\npass-84",
	})

	// A value moved to another row or workspace must not open.
	if _, err := control.Pool.Exec(t.Context(), `INSERT INTO registries SELECT gen_random_uuid(), $1, host, username,
		version, ciphertext, nonce, wrapped_key, key_nonce, key_id FROM registries WHERE host = 'docker.io'`, other.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := handler.Open(t.Context(), control.Pool, other.ID, "alpine"); err == nil {
		t.Error("a copied registry opened in another workspace")
	}

	controltest.Expect[any](t, root, 204, "DELETE", path+"docker.io", nil)
	controltest.Refuse(t, root, "not_found", "DELETE", path+"docker.io", nil)
	if open(t, control, handler, workspace.ID, "alpine") != nil {
		t.Error("a deleted registry still opens")
	}

	var records int
	row := control.Pool.QueryRow(t.Context(), `SELECT count(*) FROM audits WHERE action LIKE 'registry.%'
		AND outcome = 'succeeded' AND details ->> 'host' IS NOT NULL`)
	if err := row.Scan(&records); err != nil || records != 4 {
		t.Errorf("%d audit records, %v", records, err)
	}
}

func TestRegistriesMoveToANewMasterKey(t *testing.T) {
	control := controltest.Start(t, func(configured *settings.Settings) { configured.Masters = masters(1, 2) })
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	controltest.Expect[any](t, root, 200, "PUT", prefix+"/registries/ghcr.io", object{
		"username": "deploy", "password": "rotated-password-85",
	})
	signer, err := ledger.NewSigner(bytes.Repeat([]byte{2}, 32))
	if err != nil {
		t.Fatal(err)
	}
	_, ring := reader(t, control, 1, 2)
	controltest.Expect[any](t, root, 200, "POST", "/master-keys/"+signer.Key().ID+"/activation", object{"reason": "test"})
	if err := ring.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := ring.Renew(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	later, _ := reader(t, control, 2)
	if found := open(t, control, later, workspace.ID, "ghcr.io/team/app"); found == nil || found.Password != "rotated-password-85" {
		t.Error("the password did not survive the change of key")
	}
}

func TestRegistriesHaveALimit(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	_, prefix := controltest.Tenant(t, root, "main")
	var writers sync.WaitGroup
	statuses := make([]int, 54)
	for index := range statuses {
		writers.Go(func() {
			statuses[index] = root.Send(t, "PUT", fmt.Sprintf("%s/registries/r%d.example.com", prefix, index), object{
				"username": "a", "password": strings.Repeat("p", 12),
			}).Status
		})
	}
	writers.Wait()
	counted := map[int]int{}
	for _, status := range statuses {
		counted[status]++
	}
	if counted[200] != 50 || counted[409] != 4 {
		t.Errorf("statuses %v", counted)
	}
}
