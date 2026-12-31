package audit_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/databasetest"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/keyring"
	"github.com/vontask/runtime/internal/ledger"
)

var installation = uuid.Nil

// fixture is a database with one workspace and the sealer of one server.
type fixture struct {
	*testing.T

	pool *pgxpool.Pool

	sealer *audit.Sealer

	logs *journal

	workspace uuid.UUID

	root uuid.UUID
}

type journal struct {
	mutex sync.Mutex

	content bytes.Buffer
}

func (journal *journal) Write(content []byte) (int, error) {
	journal.mutex.Lock()

	defer journal.mutex.Unlock()

	return journal.content.Write(content)
}

func (journal *journal) String() string {
	journal.mutex.Lock()

	defer journal.mutex.Unlock()

	return journal.content.String()
}

func open(t *testing.T) *fixture {
	t.Helper()

	fixture := &fixture{T: t, pool: databasetest.Open(t), logs: &journal{}}
	fixture.sealer = fixture.server(1)
	fixture.workspace, fixture.root = fixture.tenant("main")

	return fixture
}

// server returns a sealer that remembers nothing, as after a restart. Only the installation's own master key is 1.
func (fixture *fixture) server(master byte) *audit.Sealer {
	fixture.Helper()

	return audit.NewSealer(fixture.pool, fixture.ring(master), slog.New(slog.NewJSONHandler(fixture.logs, nil)))
}

// ring returns the keys of one server.
func (fixture *fixture) ring(masters ...byte) *keyring.Ring {
	fixture.Helper()

	ring, err := keyring.New(fixture.pool, func() ([][]byte, error) {
		var secrets [][]byte

		for _, master := range masters {
			secrets = append(secrets, secret(master))
		}

		return secrets, nil
	}, slog.New(slog.NewJSONHandler(fixture.logs, nil)))

	if err != nil {
		fixture.Fatal(err)
	}

	return ring
}

// restore returns a fixture on a copy of the database as it is now, which stands for a backup that is put to use later.
func (fixture *fixture) restore() *fixture {
	fixture.Helper()

	name := "copy_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	configuration := fixture.pool.Config().ConnConfig.Copy()
	source := configuration.Database
	configuration.Database = "postgres"

	server, err := pgx.ConnectConfig(fixture.Context(), configuration)

	if err != nil {
		fixture.Fatal(err)
	}

	defer func() {
		_ = server.Close(context.Background())
	}()

	fixture.pool.Reset()

	// A database cannot be copied while anyone is connected to it.
	for _, statement := range []string{
		"SELECT pg_terminate_backend(pid, 5000) FROM pg_stat_activity WHERE datname = '" + source + "'",
		"CREATE DATABASE " + name + " TEMPLATE " + source,
	} {
		if _, err := server.Exec(fixture.Context(), statement); err != nil {
			fixture.Fatalf("%s: %v", statement, err)
		}
	}

	fixture.Cleanup(func() {
		server, err := pgx.ConnectConfig(context.Background(), configuration)

		if err != nil {
			fixture.Error(err)

			return
		}

		defer func() {
			_ = server.Close(context.Background())
		}()

		if _, err := server.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
			fixture.Error(err)
		}
	})

	address := fixture.pool.Config()
	address.ConnConfig.Database = name

	pool, err := pgxpool.NewWithConfig(fixture.Context(), address)

	if err != nil {
		fixture.Fatal(err)
	}

	fixture.Cleanup(pool.Close)

	restored := *fixture
	restored.pool = pool
	restored.logs = &journal{}
	restored.sealer = restored.server(1)

	return &restored
}

func secret(master byte) []byte {
	return bytes.Repeat([]byte{master}, 32)
}

// public returns the key that verifies what the installation signs.
func (fixture *fixture) public(master byte) ledger.Key {
	fixture.Helper()

	signer, err := ledger.NewSigner(secret(master))

	if err != nil {
		fixture.Fatal(err)
	}

	return signer.Key()
}

func (fixture *fixture) execute(statement string, arguments ...any) {
	fixture.Helper()

	if _, err := fixture.pool.Exec(fixture.Context(), statement, arguments...); err != nil {
		fixture.Fatalf("%s: %v", statement, err)
	}
}

func (fixture *fixture) count(statement string, arguments ...any) int {
	fixture.Helper()

	var total int

	if err := fixture.pool.QueryRow(fixture.Context(), statement, arguments...).Scan(&total); err != nil {
		fixture.Fatalf("%s: %v", statement, err)
	}

	return total
}

// tamper acts as someone with full control of the database but without the signing key.
func (fixture *fixture) tamper(statements ...string) {
	fixture.Helper()

	err := database.Transact(fixture.Context(), fixture.pool, func(tx pgx.Tx) error {
		for _, statement := range append([]string{"SET LOCAL session_replication_role = replica"}, statements...) {
			if _, err := tx.Exec(fixture.Context(), statement); err != nil {
				return err
			}
		}

		return nil
	})

	if err != nil {
		fixture.Fatalf("%v: %v", statements, err)
	}
}

func (fixture *fixture) tenant(slug string) (uuid.UUID, uuid.UUID) {
	fixture.Helper()

	workspace, root := uuid.New(), uuid.New()

	// The two rows refer to each other, which PostgreSQL checks at the end of the statement.
	fixture.execute(
		`WITH space AS (INSERT INTO workspaces (id, slug, name, root_scope_id) VALUES ($1, $2, $2, $3))
		INSERT INTO scopes (id, workspace_id, kind, slug, name, lineage) VALUES ($3, $1, 'root', '', $2, $4)`,
		workspace, slug, root, []uuid.UUID{root},
	)

	return workspace, root
}

func (fixture *fixture) scope(slug string) uuid.UUID {
	fixture.Helper()

	id := uuid.New()

	fixture.execute(
		`INSERT INTO scopes (id, workspace_id, parent_id, kind, slug, name, lineage)
		VALUES ($1, $2, $3, 'application', $4, $4, $5)`,
		id, fixture.workspace, fixture.root, slug, []uuid.UUID{fixture.root, id},
	)

	return id
}

func (fixture *fixture) user(name string, administrator bool) access.Principal {
	fixture.Helper()

	id := uuid.New()

	fixture.execute(
		"INSERT INTO users (id, email, name, password_hash, administrator) VALUES ($1, $2, $2, '', $3)",
		id, name, administrator,
	)

	return access.Principal{Kind: access.KindUser, ID: id, Name: name, Administrator: administrator}
}

func (fixture *fixture) grant(principal access.Principal, role string, scope uuid.UUID, environment *uuid.UUID) {
	fixture.Helper()

	fixture.execute(
		"INSERT INTO members (workspace_id, user_id) VALUES ($1, $2) ON CONFLICT DO NOTHING",
		fixture.workspace, principal.ID,
	)
	fixture.execute(
		`INSERT INTO grants (id, workspace_id, user_id, role, scope_id, environment_id)
		VALUES ($1, $2, $3, $4, $5, $6)`,
		uuid.New(), fixture.workspace, principal.ID, role, scope, environment,
	)
}

// record writes one record per transaction.
func (fixture *fixture) record(chain uuid.UUID, total int) {
	fixture.Helper()

	for index := range total {
		fixture.write(audit.Record{
			Workspace: chain, Action: "thing.changed", Kind: "thing", Details: map[string]any{"index": index},
		})
	}
}

func (fixture *fixture) write(record audit.Record) {
	fixture.Helper()

	err := database.Transact(fixture.Context(), fixture.pool, func(tx pgx.Tx) error {
		return audit.Write(fixture.Context(), tx, record)
	})

	if err != nil {
		fixture.Fatal(err)
	}
}

func (fixture *fixture) seal() {
	fixture.Helper()

	if err := fixture.sealer.Seal(fixture.Context()); err != nil {
		fixture.Fatal(err)
	}
}

func (fixture *fixture) verify(chain uuid.UUID, known *ledger.Link) audit.Verification {
	fixture.Helper()

	result, err := fixture.sealer.Verify(fixture.Context(), chain, known, nil)

	if err != nil {
		fixture.Fatal(err)
	}

	return result
}

func (fixture *fixture) valid(chain uuid.UUID, checked int64) audit.Verification {
	fixture.Helper()

	result := fixture.verify(chain, nil)

	if result.Problem != nil || result.Checked != checked || result.Pending != 0 {
		fixture.Fatalf(
			"got %d checked, %d pending, problem %+v, want %d checked",
			result.Checked, result.Pending, result.Problem, checked,
		)
	}

	return result
}

func (fixture *fixture) broken(code string, sequence int64) {
	fixture.Helper()

	problem := fixture.verify(fixture.workspace, nil).Problem

	if problem == nil || problem.Code != code || problem.Sequence != sequence {
		fixture.Errorf("got problem %+v, want %s at %d", problem, code, sequence)
	}
}

// gate stands in for workspace policies.
type gate struct {
	failure error

	changes []access.Change
}

func (gate *gate) AdmitChange(_ context.Context, _ pgx.Tx, change access.Change) error {
	gate.changes = append(gate.changes, change)

	return gate.failure
}

// unused gives the operations of other packages a lower priority than those of the audit handler.
type unused struct {
	generated.ServerInterface
}

type routes struct {
	unused

	*audit.Handler
}

type service struct {
	*fixture

	url string

	gate *gate

	journal *audit.Journal

	handler *audit.Handler

	mutex sync.Mutex

	principals map[string]access.Principal
}

func (fixture *fixture) serve() *service {
	fixture.Helper()

	journal := audit.NewJournal(fixture.pool, slog.New(slog.NewJSONHandler(fixture.logs, nil)))

	service := &service{
		fixture: fixture, gate: &gate{}, journal: journal, principals: map[string]access.Principal{},
	}

	service.handler = audit.NewHandler(fixture.pool, fixture.sealer, journal, service.gate)

	router := generated.Handler(routes{Handler: service.handler})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		service.mutex.Lock()

		principal := service.principals[r.Header.Get("Caller")]

		service.mutex.Unlock()

		router.ServeHTTP(w, r.WithContext(access.Attach(r.Context(), principal)))
	}))

	fixture.Cleanup(server.Close)

	service.url = server.URL

	return service
}

// send returns the status and the whole body. It fails when the server cuts the response.
func (service *service) send(caller access.Principal, method string, path string, body string) (int, string) {
	service.Helper()

	service.mutex.Lock()

	service.principals[caller.Name] = caller

	service.mutex.Unlock()

	request, err := http.NewRequestWithContext(
		service.Context(), method, service.url+path, strings.NewReader(body),
	)

	if err != nil {
		service.Fatal(err)
	}

	request.Header.Set("Caller", caller.Name)
	request.Header.Set("Content-Type", "application/json")

	response, err := http.DefaultClient.Do(request)

	if err != nil {
		service.Fatal(err)
	}

	defer func() {
		_ = response.Body.Close()
	}()

	content, err := io.ReadAll(response.Body)

	if err != nil {
		service.Fatal(err)
	}

	return response.StatusCode, string(content)
}

func (service *service) expect(
	caller access.Principal,
	status int,
	method string,
	path string,
	body string,
) string {
	service.Helper()

	actual, content := service.send(caller, method, path, body)

	if actual != status {
		service.Fatalf("%s %s returned %d, want %d: %s", method, path, actual, status, content)
	}

	return content
}

// failed returns the code of a fault, or nothing for any other error.
func failed(err error) string {
	var failure *fault.Error

	if !errors.As(err, &failure) {
		return ""
	}

	return failure.Code
}

func decode[Result any](t testing.TB, content string) Result {
	t.Helper()

	var result Result

	if err := json.Unmarshal([]byte(content), &result); err != nil {
		t.Fatalf("%s: %v", content, err)
	}

	return result
}
