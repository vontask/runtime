package audit_test

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/vontask/runtime/internal/control/databasetest"
	"github.com/vontask/runtime/internal/ledger"
)

// auditMigrations are the versions that shape the audit tables.
const (
	beforeAudit = 20

	firstAudit = 30

	latestAudit = 51
)

// migrate empties the database and returns what moves it between versions. Later versions are left out, because their
// down steps belong to other tests.
func (fixture *fixture) migrate() *goose.Provider {
	fixture.Helper()

	const directory = "../database/migrations"

	files := fstest.MapFS{}
	entries, err := os.ReadDir(directory)

	if err != nil {
		fixture.Fatal(err)
	}

	for _, entry := range entries {
		number, _, _ := strings.Cut(entry.Name(), "_")
		version, err := strconv.Atoi(number)

		if err != nil {
			fixture.Fatal(err)
		}

		if version > latestAudit {
			continue
		}

		content, err := os.ReadFile(directory + "/" + entry.Name())

		if err != nil {
			fixture.Fatal(err)
		}

		files[entry.Name()] = &fstest.MapFile{Data: content}
	}

	fixture.execute("DROP SCHEMA public CASCADE")
	fixture.execute("CREATE SCHEMA public")

	connection := stdlib.OpenDBFromPool(fixture.pool)

	fixture.Cleanup(func() {
		_ = connection.Close()
	})

	provider, err := goose.NewProvider(goose.DialectPostgres, connection, files)

	if err != nil {
		fixture.Fatal(err)
	}

	return provider
}

func (fixture *fixture) move(provider *goose.Provider, version int64, up bool) {
	fixture.Helper()

	var err error

	if up {
		_, err = provider.UpTo(fixture.Context(), version)
	} else {
		_, err = provider.DownTo(fixture.Context(), version)
	}

	// Connections remember types and plans of the previous tables.
	fixture.pool.Reset()

	if err != nil {
		fixture.Fatalf("move to version %d: %v", version, err)
	}
}

// populate writes records of every kind of actor in several workspaces and in the installation, as version 20 did.
func (fixture *fixture) populate(workspaces []uuid.UUID) {
	fixture.Helper()

	const statement = `
		INSERT INTO audits (id, workspace_id, at, actor_kind, actor_id, actor_name, owner_id, owner_name, reporter_id,
			action, outcome, code, occurrences, repeats_id, resource_kind, resource_id, scope_id, lineage, environment_id,
			revision, policies, request_id, details)
		SELECT gen_random_uuid(), $1::uuid, now() - make_interval(hours => 5000 - n),
			(ARRAY['user', 'token', 'agent', 'system', 'unknown'])[n % 5 + 1],
			CASE WHEN n % 5 < 3 THEN gen_random_uuid() END, 'Ada Lovelace – ' || n,
			CASE WHEN n % 5 = 1 THEN gen_random_uuid() END, CASE WHEN n % 5 = 1 THEN 'Zoë "Z"' END,
			CASE WHEN n % 5 = 4 THEN gen_random_uuid() END, 'release.created',
			(ARRAY['succeeded', 'failed', 'denied'])[n % 3 + 1], CASE WHEN n % 3 > 0 THEN 'forbidden' END, n % 4 + 1,
			CASE WHEN n % 7 = 0 THEN gen_random_uuid() END, 'release', gen_random_uuid(),
			CASE WHEN $1::uuid IS NOT NULL THEN gen_random_uuid() END,
			CASE WHEN $1::uuid IS NOT NULL THEN ARRAY[gen_random_uuid(), gen_random_uuid()] END,
			CASE WHEN n % 2 = 0 THEN gen_random_uuid() END, CASE WHEN n % 3 = 0 THEN n END,
			CASE WHEN n % 6 = 0 THEN '[{"id": "a", "version": 3}]'::jsonb ELSE '[]' END, 'request-' || n,
			jsonb_build_object('n', n, 'text', E'line\n<é& >', 'number', 1.50, 'list', '[null, true]'::jsonb)
		FROM generate_series($2::int, $3::int) AS n`

	// Several transactions, so that the order of the chain comes from more than the ID.
	for step := range 10 {
		for _, workspace := range append(slices.Clone(workspaces), uuid.Nil) {
			var target *uuid.UUID

			if workspace != uuid.Nil {
				target = &workspace
			}

			fixture.execute(statement, target, step*60+1, step*60+60)
		}
	}
}

// digest identifies the exact content of every record.
func (fixture *fixture) digest() string {
	fixture.Helper()

	var digest string

	const statement = "SELECT count(*) || ' ' || md5(string_agg(a::text, '|' ORDER BY id)) FROM audits a"

	if err := fixture.pool.QueryRow(fixture.Context(), statement).Scan(&digest); err != nil {
		fixture.Fatal(err)
	}

	return digest
}

func TestMigrationsKeepAndSealExistingRecords(t *testing.T) {
	f := &fixture{T: t, pool: databasetest.Open(t), logs: &journal{}}
	provider := f.migrate()
	workspaces := []uuid.UUID{uuid.New(), uuid.New()}
	chains := append(slices.Clone(workspaces), installation)

	f.move(provider, beforeAudit, true)
	f.populate(workspaces)

	original := f.digest()

	f.move(provider, firstAudit, true)

	const unqueued = `
		SELECT count(*) FROM audits a FULL JOIN audit_queue q ON q.audit_id = a.id AND q.transaction = a.transaction
			AND q.chain = coalesce(a.workspace_id, '00000000-0000-0000-0000-000000000000')
		WHERE a.id IS NULL OR q.audit_id IS NULL`

	if f.count("SELECT count(*) FROM audit_queue") != 1800 || f.count(unqueued) != 0 {
		t.Fatal("the backfill does not match the records")
	}

	f.move(provider, latestAudit, true)

	f.sealer = f.server(1)

	f.seal()

	hashes := map[uuid.UUID]ledger.Link{}

	for _, chain := range chains {
		hashes[chain] = f.valid(chain, 600).Head.Link()
	}

	// Going back leaves exactly what version 30 wrote, and forward again keeps the chains without a break.
	f.move(provider, firstAudit, false)

	if f.digest() != original || f.count("SELECT count(*) FROM audit_seals") != 1800 {
		t.Fatal("the down step changed records or seals")
	}

	if f.count(`SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public'
		AND table_name IN ('audit_breaks', 'master_keys', 'audit_destinations')`) != 0 {
		t.Error("the down step left tables behind")
	}

	f.move(provider, latestAudit, true)

	f.sealer = f.server(1)

	for _, chain := range chains {
		if result := f.valid(chain, 600); result.Head.Link() != hashes[chain] || len(result.Breaks) != 0 {
			t.Errorf("%s gave %+v", chain, result)
		}
	}

	f.seal()
	f.record(installation, 1)
	f.seal()
	f.valid(installation, 601)

	// A server with another key must not adopt chains that it cannot verify.
	f.execute("DELETE FROM master_keys")

	if err := f.server(2).Seal(t.Context()); err != nil {
		t.Fatal(err)
	}

	f.record(installation, 1)

	if err := f.server(2).Seal(t.Context()); failed(err) != "master_key_unavailable" {
		t.Errorf("sealing with another key gave %v", err)
	}

	f.seal()

	// The first audit migration can be undone and applied again. It forgets the seals and never the records.
	complete := f.digest()

	f.move(provider, beforeAudit, false)

	if f.digest() != complete {
		t.Fatal("undoing the audit migration changed records")
	}

	if _, err := f.pool.Exec(t.Context(), "UPDATE audits SET actor_name = 'x'"); err == nil {
		t.Error("records can be changed after the down step")
	}

	f.move(provider, latestAudit, true)

	f.sealer = f.server(1)

	f.seal()

	for _, chain := range workspaces {
		if result := f.valid(chain, 600); result.Head.Link() != hashes[chain] {
			t.Errorf("sealing again gave another chain for %s", chain)
		}
	}
}

// A chain that was restarted and pruned under two keys must also survive a step back, and say that it is broken when the
// account of its breaks is gone.
func TestDownStepOfARestartedChain(t *testing.T) {
	f := &fixture{T: t, pool: databasetest.Open(t), logs: &journal{}}
	provider := f.migrate()

	f.move(provider, latestAudit, true)

	f.sealer = f.server(1)

	f.record(installation, 5)
	f.seal()
	f.tamper("DELETE FROM audits WHERE id = " + third)

	if problem := f.verify(installation, nil).Problem; problem == nil {
		t.Fatal("the damage was not found")
	}

	service := f.serve()
	root := f.user("root", true)

	service.expect(root, 204, "POST", "/audit/restart", accept(ledger.CodeMissing, 3))
	f.seal()
	f.tamper(`INSERT INTO audit_checkpoints (chain, purpose, sequence, hash, at, key_id, signature)
		SELECT chain, purpose, sequence, hash, at - interval '1 day', 'older', signature FROM audit_checkpoints`)

	kept := f.count("SELECT count(*) FROM audit_checkpoints WHERE key_id <> 'older'")

	f.move(provider, firstAudit, false)

	if f.count("SELECT count(*) FROM audit_checkpoints WHERE key_id <> 'older'") != kept ||
		f.count("SELECT count(*) FROM audit_checkpoints") != kept {
		t.Error("the down step kept the wrong signatures")
	}

	f.move(provider, latestAudit, true)

	f.sealer = f.server(1)

	if problem := f.verify(installation, nil).Problem; problem == nil || problem.Code != ledger.CodeMissing {
		t.Errorf("a chain without its account gave %+v", problem)
	}
}
