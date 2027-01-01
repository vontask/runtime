package keyring_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/databasetest"
	"github.com/vontask/runtime/internal/control/delivery"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/keyring"
	"github.com/vontask/runtime/internal/control/secrets"
	"github.com/vontask/runtime/internal/control/settings"
	"github.com/vontask/runtime/internal/ledger"
	"github.com/vontask/runtime/internal/release"
)

type object = map[string]any

// replica is one server's share of the work, without its loops, so that a test decides when each step runs.
type replica struct {
	*keyring.Ring

	vault *secrets.Vault

	sealer *audit.Sealer

	mutex sync.Mutex

	masters []byte
}

func secret(master byte) []byte {
	return bytes.Repeat([]byte{master}, 32)
}

func identify(t testing.TB, master byte) string {
	t.Helper()

	signer, err := ledger.NewSigner(secret(master))

	if err != nil {
		t.Fatal(err)
	}

	return signer.Key().ID
}

func load(masters []byte) [][]byte {
	var loaded [][]byte

	for _, master := range masters {
		loaded = append(loaded, secret(master))
	}

	return loaded
}

func join(t testing.TB, pool *pgxpool.Pool, masters ...byte) *replica {
	t.Helper()

	joined := &replica{masters: masters}
	logger := slog.New(slog.DiscardHandler)

	ring, err := keyring.New(pool, func() ([][]byte, error) {
		joined.mutex.Lock()

		defer joined.mutex.Unlock()

		return load(joined.masters), nil
	}, logger)

	if err != nil {
		t.Fatal(err)
	}

	joined.Ring = ring
	joined.vault = secrets.NewVault(ring)
	joined.sealer = audit.NewSealer(pool, ring, logger)

	ring.Adopt(
		secrets.RecordRetirement, joined.vault.Holding(pool, secrets.Versions, logger),
		joined.vault.Holding(pool, delivery.Credentials, logger), joined.sealer.Holding(),
	)
	joined.hold(t, masters...)

	return joined
}

// hold changes the configured keys and lets the server notice.
func (replica *replica) hold(t testing.TB, masters ...byte) {
	t.Helper()

	replica.mutex.Lock()

	replica.masters = masters

	replica.mutex.Unlock()

	if err := replica.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func (replica *replica) state(t testing.TB, pool *pgxpool.Pool, id string) keyring.Status {
	t.Helper()

	report, err := replica.Inspect(t.Context(), pool)

	if err != nil {
		t.Fatal(err)
	}

	for _, status := range report.Keys {
		if status.ID == id {
			return status
		}
	}

	t.Fatalf("key %s is not listed", id)

	return keyring.Status{}
}

// installation is a running server that holds the keys 1 and 2, with key 1 active.
type installation struct {
	*controltest.Control

	root *controltest.Caller

	workspace generated.Workspace

	prefix string
}

func install(t *testing.T) *installation {
	t.Helper()

	control := controltest.Start(t, func(configured *settings.Settings) {
		configured.Masters = func() ([][]byte, error) {
			return load([]byte{1, 2}), nil
		}
	})
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")

	return &installation{control, root, workspace, prefix}
}

func (installation *installation) secret(t testing.TB, name string, value string) release.Secret {
	t.Helper()

	created := controltest.Expect[generated.Secret](
		t, installation.root, http.StatusCreated, "POST", installation.prefix+"/secrets",
		object{"scopeId": installation.workspace.RootScopeID, "name": name, "value": value},
	)

	return release.Secret{ID: created.ID.String(), Version: 1}
}

func (installation *installation) count(t testing.TB, statement string, arguments ...any) int {
	t.Helper()

	var total int

	if err := installation.Pool.QueryRow(t.Context(), statement, arguments...).Scan(&total); err != nil {
		t.Fatal(err)
	}

	return total
}

func TestConversionsSurviveAChangeOfMasterKey(t *testing.T) {
	const planted = "correct-horse-battery-7391"

	control := install(t)
	server := join(t, control.Pool, 1, 2)
	path := control.prefix + "/variables/conversions"
	draft := controltest.Expect[generated.Draft](t, control.root, 201, "POST", control.prefix+"/drafts", object{"title": "First"})
	location := control.prefix + "/drafts/" + draft.ID.String()

	controltest.Expect[any](t, control.root, 200, "PUT", location+"/changes", object{
		"scopeId": control.workspace.RootScopeID, "kind": "variable", "path": "token", "variable": object{"literal": planted},
		"credentials": object{"all": "allow"},
	})
	controltest.Expect[any](t, control.root, 201, "POST", location+"/publish", object{})

	page := controltest.Expect[generated.EntryPage](
		t, control.root, 200, "GET", control.prefix+"/scopes/"+control.workspace.RootScopeID.String()+"/entries", nil,
	)
	body := object{"to": "secret", "entryIds": []uuid.UUID{page.Items[0].ID}}

	controltest.Expect[any](t, control.root, 201, "POST", path, body)

	body["to"] = "plaintext"
	preview := controltest.Expect[generated.ConversionPreview](t, control.root, 200, "POST", path+"/preview", body)

	controltest.Expect[any](t, control.root, 200, "POST", "/master-keys/"+identify(t, 2)+"/activation", object{"reason": "test"})

	if err := server.Renew(t.Context()); err != nil {
		t.Fatal(err)
	}

	// Wrapping the version again under another key does not make it another version.
	body["confirmation"] = *preview.Confirmation

	controltest.Expect[any](t, control.root, 201, "POST", path, body)

	if control.count(t, "SELECT count(*) FROM entry_versions WHERE revision = 3 AND literal = $1", planted) != 1 {
		t.Fatal("the value did not survive")
	}
}

func TestMasterKeyChangesWithoutDowntime(t *testing.T) {
	control := install(t)
	first, second := identify(t, 1), identify(t, 2)
	path := "/master-keys/" + second + "/activation"
	written := map[release.Secret]string{}

	for index := range 30 {
		value := fmt.Sprintf("before %d", index)
		written[control.secret(t, fmt.Sprintf("before-%d", index), value)] = value
	}

	controltest.Expect[any](t, control.root, 201, "POST", control.prefix+"/audit/destinations", object{
		"name": "collector", "url": "https://collector.example.com/", "credential": "collector-token", "enabled": false,
	})
	controltest.Expect[any](t, control.root, 200, "PUT", control.prefix+"/audit/retention", object{"days": 90})

	replicas := []*replica{join(t, control.Pool, 1), join(t, control.Pool, 1, 2)}

	if err := replicas[0].sealer.Seal(t.Context()); err != nil {
		t.Fatal(err)
	}

	kept := controltest.Expect[generated.AuditCheckpoint](
		t, control.root, 200, "GET", control.prefix+"/audit/checkpoint", nil,
	)

	body := object{"reason": "yearly change"}
	missing := controltest.Refuse(t, control.root, "master_key_missing", "POST", path, body)

	if fmt.Sprint(missing.Details) == "" {
		t.Error("the refusal does not say how many servers lack the key")
	}

	replicas[0].hold(t, 1, 2)

	// Requests go on in every server while the key changes and stored data moves.
	var writers, movers sync.WaitGroup
	var mutex sync.Mutex

	stop := make(chan struct{})

	for writer := range 4 {
		writers.Go(func() {
			for index := 0; ; index++ {
				select {
				case <-stop:
					return
				default:
				}

				name := fmt.Sprintf("during-%d-%d", writer, index)
				value := "value of " + name
				stored := control.secret(t, name, value)

				mutex.Lock()

				written[stored] = value

				mutex.Unlock()

				for _, replica := range replicas {
					if err := replica.sealer.Seal(t.Context()); err != nil {
						t.Error(err)
					}
				}
			}
		})
	}

	controltest.Expect[generated.MasterKeyList](t, control.root, 200, "POST", path, body)
	controltest.Refuse(t, control.root, "master_key_active", "POST", path, body)

	for _, replica := range replicas {
		movers.Go(func() {
			for range 5 {
				if err := replica.Renew(t.Context()); err != nil {
					t.Error(err)
				}
			}
		})
	}

	movers.Wait()
	close(stop)
	writers.Wait()

	for range 2 {
		if err := replicas[0].Renew(t.Context()); err != nil {
			t.Fatal(err)
		}
	}

	if status := replicas[0].state(t, control.Pool, first); status.State != keyring.StateRetired || status.RetiredAt == nil {
		t.Fatalf("the old key is %+v", status)
	}

	usage := replicas[0].state(t, control.Pool, second)

	if usage.Usage["secretVersions"] != int64(len(written)) || usage.Usage["credentials"] != 1 ||
		usage.Usage["auditChains"] != 2 {
		t.Errorf("the new key protects %v, and %d secrets were written", usage.Usage, len(written))
	}

	if control.count(t, "SELECT count(*) FROM audits WHERE action IN ('master_key.activated', 'master_key.retired') AND outcome = 'succeeded'") != 2 {
		t.Error("the change of key is not recorded")
	}

	controltest.Refuse(t, control.root, "master_key_retired", "POST", "/master-keys/"+first+"/activation", body)

	// A server without the old key reads and verifies everything.
	later := join(t, control.Pool, 2)

	var references []release.Secret

	for reference := range written {
		references = append(references, reference)
	}

	values, err := later.vault.Open(t.Context(), control.Pool, control.workspace.ID, references)

	if err != nil {
		t.Fatal(err)
	}

	for reference, value := range written {
		if values[reference] != value {
			t.Fatalf("secret %s changed", reference.ID)
		}
	}

	if err := later.sealer.Seal(t.Context()); err != nil {
		t.Fatal(err)
	}

	known := ledger.Link{Sequence: kept.Sequence}

	if err := known.Hash.UnmarshalText([]byte(kept.Hash)); err != nil {
		t.Fatal(err)
	}

	for _, chain := range []uuid.UUID{control.workspace.ID, uuid.Nil} {
		claim := &known

		if chain == uuid.Nil {
			claim = nil
		}

		result, err := later.sealer.Verify(t.Context(), chain, claim, nil)

		if err != nil || result.Problem != nil || len(result.Breaks) != 0 || result.Head.KeyID != second {
			t.Errorf("%s gave %+v: %v", chain, result, err)
		}
	}

	// Somebody who trusted the first key can follow the change in an export.
	export := control.root.Send(t, "POST", control.prefix+"/audit/export", nil)

	for _, master := range []byte{1, 2} {
		signer, _ := ledger.NewSigner(secret(master))
		report, err := ledger.Verify(bytes.NewReader(export.Body), signer.Key(), nil)

		if err != nil || !report.Valid || !report.Intact {
			t.Errorf("with key %d: %+v, problem %+v, %v", master, report, report.Problem, err)
		}
	}

	stranger, _ := ledger.NewSigner(secret(9))

	if report, err := ledger.Verify(bytes.NewReader(export.Body), stranger.Key(), nil); err == nil && report.Valid {
		t.Error("a foreign key verified the export")
	}
}

// Renewal commits in batches, so an interrupted one keeps its progress and the old key stays until the rest moved.
func TestInterruptedRenewalContinues(t *testing.T) {
	const copies = `
		INSERT INTO secret_versions (id, workspace_id, secret_id, version, ciphertext, nonce, wrapped_key, key_nonce,
			key_id, author_kind, author_name)
		SELECT gen_random_uuid(), workspace_id, secret_id, $2 + 1, '\x00', '\x00', $3, $4, $5, 'system', 'test'
		FROM secret_versions WHERE secret_id = $1 AND version = 1`

	const fail = `
		CREATE FUNCTION refuse() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF (SELECT count(*) FROM secret_versions WHERE key_id = new.key_id) >= 200 THEN
				RAISE EXCEPTION 'injected failure';
			END IF;
			RETURN new;
		END $$;
		CREATE TRIGGER refuse BEFORE UPDATE ON secret_versions FOR EACH ROW EXECUTE FUNCTION refuse()`

	control := install(t)
	server := join(t, control.Pool, 1, 2)
	first, second := identify(t, 1), identify(t, 2)
	reference := control.secret(t, "token", "value")

	for version := 1; version < 450; version++ {
		err := database.Transact(t.Context(), control.Pool, func(tx pgx.Tx) error {
			sealed, err := server.vault.Seal(
				t.Context(), tx, secrets.Versions, control.workspace.ID, uuid.MustParse(reference.ID), version+1, "copy",
			)

			if err != nil {
				return err
			}

			_, err = tx.Exec(t.Context(), copies, reference.ID, version, sealed.Wrapped, sealed.Binding, sealed.KeyID)

			return err
		})

		if err != nil {
			t.Fatal(err)
		}
	}

	// These two were written before versions named their key.
	if _, err := control.Pool.Exec(t.Context(), "UPDATE secret_versions SET key_id = NULL WHERE version IN (1, 2)"); err != nil {
		t.Fatal(err)
	}

	controltest.Expect[any](t, control.root, 200, "POST", "/master-keys/"+second+"/activation", object{"reason": "test"})

	if _, err := control.Pool.Exec(t.Context(), fail); err != nil {
		t.Fatal(err)
	}

	if err := server.Renew(t.Context()); err == nil || !strings.Contains(err.Error(), "injected failure") {
		t.Fatalf("the interruption gave %v", err)
	}

	progress := server.state(t, control.Pool, second).Usage["secretVersions"]
	remaining := server.state(t, control.Pool, first)

	if progress != 200 || remaining.State != keyring.StateRetiring || remaining.Usage["secretVersions"] < 240 {
		t.Fatalf("%d moved and the old key is %+v", progress, remaining)
	}

	if _, err := control.Pool.Exec(t.Context(), "DROP FUNCTION refuse CASCADE"); err != nil {
		t.Fatal(err)
	}

	// Another server finishes the work.
	if err := join(t, control.Pool, 1, 2).Renew(t.Context()); err != nil {
		t.Fatal(err)
	}

	if status := server.state(t, control.Pool, first); status.State != keyring.StateRetired {
		t.Errorf("the old key is %+v", status)
	}

	values, err := join(t, control.Pool, 2).vault.Open(
		t.Context(), control.Pool, control.workspace.ID, []release.Secret{reference},
	)

	if err != nil || values[reference] != "value" {
		t.Errorf("the value was lost: %v", err)
	}
}

func TestLostMasterKeysAreAbandonedVisibly(t *testing.T) {
	pool := databasetest.Open(t)
	owner := join(t, pool, 1)
	first, second := identify(t, 1), identify(t, 2)

	note := func() {
		t.Helper()

		err := database.Transact(t.Context(), pool, func(tx pgx.Tx) error {
			return audit.Write(t.Context(), tx, audit.Record{Action: "thing.changed", Kind: "thing"})
		})

		if err != nil {
			t.Fatal(err)
		}
	}

	activate := func(server *replica, id string, abandon bool) error {
		return database.Transact(t.Context(), pool, func(tx pgx.Tx) error {
			_, err := server.Activate(t.Context(), tx, id, abandon)

			return err
		})
	}

	note()

	if err := owner.sealer.Seal(t.Context()); err != nil {
		t.Fatal(err)
	}

	server := join(t, pool, 2)

	note()

	// A server with the wrong key changes nothing, and the records wait.
	if err := server.sealer.Seal(t.Context()); err == nil || !strings.Contains(err.Error(), "master_key_unavailable") {
		t.Fatalf("sealing with the wrong key gave %v", err)
	}

	if err := activate(server, second, true); err == nil || !strings.Contains(err.Error(), "master_key_missing") {
		t.Errorf("abandoning a key that a running server holds gave %v", err)
	}

	owner.hold(t, 1, 2)

	if err := activate(owner, second, true); err == nil || !strings.Contains(err.Error(), "master_key_held") {
		t.Errorf("abandoning a held key gave %v", err)
	}

	if err := activate(server, second, false); err == nil || !strings.Contains(err.Error(), "master_key_lost") {
		t.Errorf("replacing an unreadable key gave %v", err)
	}

	if err := activate(server, second, true); err != nil {
		t.Fatal(err)
	}

	if status := server.state(t, pool, first); status.State != keyring.StateAbandoned {
		t.Errorf("the lost key is %+v", status)
	}

	if err := server.sealer.Seal(t.Context()); err != nil {
		t.Fatal(err)
	}

	result, err := server.sealer.Verify(t.Context(), uuid.Nil, nil, nil)

	if err != nil || result.Problem != nil || len(result.Breaks) != 1 || result.Breaks[0].Cause != ledger.CauseKey ||
		result.Pending != 0 {
		t.Errorf("got %+v, problem %+v, %v", result, result.Problem, err)
	}
}

// Two administrators who choose different keys at once must leave exactly one active.
func TestConcurrentActivationsAgree(t *testing.T) {
	pool := databasetest.Open(t)
	server := join(t, pool, 1, 2, 3)

	if err := server.Renew(t.Context()); err != nil {
		t.Fatal(err)
	}

	var group sync.WaitGroup

	for index := range 8 {
		group.Go(func() {
			_ = database.Transact(t.Context(), pool, func(tx pgx.Tx) error {
				_, err := server.Activate(t.Context(), tx, identify(t, byte(2+index%2)), false)

				return err
			})
		})
	}

	group.Wait()

	var active int

	err := pool.QueryRow(t.Context(), "SELECT count(*) FROM master_keys WHERE state = 'active'").Scan(&active)

	if err != nil || active != 1 {
		t.Fatalf("%d keys are active: %v", active, err)
	}
}

func TestFirstKeyIsChosenOnce(t *testing.T) {
	pool := databasetest.Open(t)

	var group sync.WaitGroup

	for _, server := range []*replica{join(t, pool, 1, 2), join(t, pool, 2, 1), join(t, pool, 1, 2)} {
		group.Go(func() {
			err := database.Transact(t.Context(), pool, func(tx pgx.Tx) error {
				_, err := server.Writer(t.Context(), tx)

				return err
			})

			if err != nil {
				t.Error(err)
			}
		})
	}

	group.Wait()

	var total int

	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM master_keys").Scan(&total); err != nil || total != 1 {
		t.Errorf("%d keys were stored: %v", total, err)
	}
}

func TestStoppedServersDoNotDelayAChange(t *testing.T) {
	pool := databasetest.Open(t)
	server := join(t, pool, 1, 2)
	ctx, cancel := context.WithCancel(t.Context())

	var group sync.WaitGroup

	leaving := join(t, pool, 1)

	group.Go(func() {
		leaving.Run(ctx)
	})

	cancel()
	group.Wait()

	report, err := server.Inspect(t.Context(), pool)

	if err != nil || report.Replicas != 1 {
		t.Errorf("%d servers are listed: %v", report.Replicas, err)
	}
}
