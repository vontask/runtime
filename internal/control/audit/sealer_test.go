package audit_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/ledger"
)

const third = "(SELECT audit_id FROM audit_seals WHERE sequence = 3)"

// The columns come from the database, so a column added later fails here until it is sealed.
func TestEveryColumnIsSealed(t *testing.T) {
	f := open(t)

	var columns []string

	err := f.pool.QueryRow(t.Context(), `
		SELECT array_agg(attname::text) FROM pg_attribute
		WHERE attrelid = 'audits'::regclass AND attnum > 0 AND NOT attisdropped`).Scan(&columns)

	if err != nil {
		t.Fatal(err)
	}

	id := "gen_random_uuid()"

	changes := map[string][]string{
		"id":             {id},
		"transaction":    {"'1'::xid8"},
		"workspace_id":   {id, "NULL"},
		"at":             {"at + interval '1 microsecond'", "'infinity'"},
		"actor_kind":     {"'user'"},
		"actor_id":       {id, "NULL"},
		"actor_name":     {"actor_name || ' '", "''"},
		"owner_id":       {id, "NULL"},
		"owner_name":     {"'x'", "NULL"},
		"reporter_id":    {id, "NULL"},
		"action":         {"'thing.kept'"},
		"outcome":        {"'succeeded'"},
		"code":           {"'x'", "NULL"},
		"occurrences":    {"occurrences + 1"},
		"repeats_id":     {id, "NULL"},
		"resource_kind":  {"'x'"},
		"resource_id":    {id, "NULL"},
		"scope_id":       {id, "NULL"},
		"lineage":        {"lineage || gen_random_uuid()", "'{}'", "NULL"},
		"environment_id": {id, "NULL"},
		"revision":       {"revision + 1", "NULL"},
		"release_id":     {id, "NULL"},
		"operation_id":   {id, "NULL"},
		"policies":       {"'[]'"},
		"request_id":     {"'x'", "NULL"},
		"details":        {"details || '{\"x\": null}'", "'{}'", "jsonb_set(details, '{count}', '1.0')"},
	}

	for _, column := range columns {
		if changes[column] == nil {
			t.Errorf("column %s has no case", column)
		}
	}

	// Constraints would stop some of these edits, and whoever controls the database can drop them.
	f.execute(`DO $$ DECLARE name text; BEGIN
		FOR name IN SELECT conname FROM pg_constraint WHERE conrelid = 'audits'::regclass AND contype = 'c' LOOP
			EXECUTE format('ALTER TABLE audits DROP CONSTRAINT %I', name);
		END LOOP; END $$`)

	f.record(f.workspace, 2)
	f.execute(`
		INSERT INTO audits (id, workspace_id, actor_kind, actor_id, actor_name, owner_id, owner_name, reporter_id,
			action, outcome, code, repeats_id, resource_kind, resource_id, scope_id, lineage, environment_id, revision,
			release_id, operation_id, policies, request_id, details)
		VALUES ($1, $2, 'token', $1, 'ci <&> é', $1, 'owner', $1, 'thing.changed', 'failed', 'broken', $1, 'thing', $1,
			$3, ARRAY[$3::uuid], $1, 7, $1, $1, '[{"id": 1}]', 'request', '{"count": 1, "text": "\"\\\n\u2028"}')`,
		uuid.New(), f.workspace, f.root,
	)
	f.record(f.workspace, 2)
	f.seal()
	f.valid(f.workspace, 5)
	f.execute("CREATE TABLE copy AS SELECT * FROM audits")

	for column, values := range changes {
		for _, value := range values {
			code := ledger.CodeAltered

			if column == "id" {
				code = ledger.CodeMissing
			}

			f.tamper(fmt.Sprintf("UPDATE audits SET %s = %s WHERE id = %s", column, value, third))

			if problem := f.verify(f.workspace, nil).Problem; problem == nil || problem.Code != code ||
				problem.Sequence != 3 {
				t.Errorf("%s = %s gave %+v", column, value, problem)
			}

			f.tamper("DELETE FROM audits", "DELETE FROM audit_queue", "INSERT INTO audits SELECT * FROM copy")
			f.valid(f.workspace, 5)
		}
	}
}

func TestTamperingIsFound(t *testing.T) {
	const newest = "(SELECT audit_id FROM audit_seals WHERE sequence = 5)"

	for name, test := range map[string]struct {
		statements []string
		code       string
		sequence   int64
	}{
		"record deleted in the middle": {
			[]string{"DELETE FROM audits WHERE id = " + third}, ledger.CodeMissing, 3,
		},
		"record and seal deleted in the middle": {
			[]string{"DELETE FROM audits WHERE id = " + third, "DELETE FROM audit_seals WHERE sequence = 3"},
			ledger.CodeGap, 3,
		},
		"later seals renumbered over a deletion": {
			[]string{
				"DELETE FROM audits WHERE id = " + third, "DELETE FROM audit_seals WHERE sequence = 3",
				"UPDATE audit_seals SET sequence = 3 WHERE sequence = 4",
				"UPDATE audit_seals SET sequence = 4 WHERE sequence = 5",
			},
			ledger.CodeAltered, 3,
		},
		"oldest record and seal deleted": {
			[]string{
				"DELETE FROM audits WHERE id = (SELECT audit_id FROM audit_seals WHERE sequence = 1)",
				"DELETE FROM audit_seals WHERE sequence = 1",
			},
			ledger.CodeGap, 1,
		},
		"record deleted at the tail": {
			[]string{"DELETE FROM audits WHERE id = " + newest}, ledger.CodeMissing, 5,
		},
		"record and seal deleted at the tail": {
			[]string{"DELETE FROM audits WHERE id = " + newest, "DELETE FROM audit_seals WHERE sequence = 5"},
			ledger.CodeTruncated, 4,
		},
		"tail deleted and head rewound without a signature": {
			[]string{
				"DELETE FROM audits WHERE id = " + newest, "DELETE FROM audit_seals WHERE sequence = 5",
				"DELETE FROM audit_checkpoints",
				"UPDATE audit_chains SET sequence = 4, hash = (SELECT hash FROM audit_seals WHERE sequence = 4)",
			},
			ledger.CodeSignature, 4,
		},
		"everything deleted": {
			[]string{
				"DELETE FROM audits", "DELETE FROM audit_seals", "DELETE FROM audit_checkpoints",
				"UPDATE audit_chains SET sequence = 0, hash = decode(repeat('00', 32), 'hex')",
			},
			"", 0,
		},
		"records reordered": {
			[]string{
				"CREATE TEMPORARY TABLE pair ON COMMIT DROP AS SELECT * FROM audit_seals WHERE sequence IN (3, 4)",
				"DELETE FROM audit_seals WHERE sequence IN (3, 4)",
				"INSERT INTO audit_seals SELECT chain, 7 - sequence, audit_id, hash FROM pair",
			},
			ledger.CodeAltered, 3,
		},
		"seal altered": {
			[]string{"UPDATE audit_seals SET hash = sha256(hash) WHERE sequence = 3"}, ledger.CodeAltered, 3,
		},
		"signature altered": {
			[]string{"UPDATE audit_chains SET signature = sha512(signature)"}, ledger.CodeSignature, 5,
		},
		"signed time altered": {
			[]string{"UPDATE audit_chains SET signed_at = signed_at + interval '1 day'"}, ledger.CodeSignature, 5,
		},
		"stored checkpoint altered": {
			[]string{"UPDATE audit_checkpoints SET hash = sha256(hash)"}, ledger.CodeSignature, 5,
		},
		"record withheld from the sealer": {
			[]string{
				"INSERT INTO audits SELECT (jsonb_populate_record(a, '{\"id\": \"" + uuid.NewString() + "\"}')).* " +
					"FROM audits a WHERE id = " + third,
			},
			ledger.CodeUnsealed, 0,
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := open(t)

			f.record(f.workspace, 5)
			f.seal()
			f.valid(f.workspace, 5)

			if test.code == "" {
				// A running server remembers how far the chain reached.
				f.tamper(test.statements...)
				f.broken(ledger.CodeTruncated, 0)

				return
			}

			// A restarted server finds the rest without that memory.
			f.sealer = f.server(1)
			f.tamper(test.statements...)
			f.broken(test.code, test.sequence)

			if f.count("SELECT count(*) FROM audit_chains WHERE fault = $1", test.code) != 1 {
				t.Error("the chain is not marked")
			}

			if f.count("SELECT count(*) FROM audits WHERE action = 'audit.verification_failed'") != 1 {
				t.Error("the failure is not recorded")
			}

			if !strings.Contains(f.logs.String(), test.code) {
				t.Error("the failure is not logged")
			}
		})
	}
}

// Whoever controls the database can seal a consistent chain of their own, but not with this installation's key.
func TestRebuiltChainsAreRefused(t *testing.T) {
	f := open(t)

	f.record(f.workspace, 4)
	f.seal()

	f.tamper(
		"UPDATE audits SET details = '{}' WHERE id = "+third,
		"DELETE FROM audit_seals", "DELETE FROM audit_checkpoints", "DELETE FROM audit_chains", "DELETE FROM master_keys",
		"INSERT INTO audit_queue (chain, transaction, audit_id) SELECT workspace_id, transaction, id FROM audits",
	)

	forger := f.server(2)

	if err := forger.Seal(t.Context()); err != nil {
		t.Fatal(err)
	}

	if result, err := forger.Verify(t.Context(), f.workspace, nil, nil); err != nil || result.Problem != nil {
		t.Fatalf("the forged chain is not consistent: %+v, %v", result.Problem, err)
	}

	f.sealer = f.server(1)

	if _, err := f.sealer.Verify(t.Context(), f.workspace, nil, nil); failed(err) != "master_key_unavailable" {
		t.Errorf("a chain under a foreign key gave %v", err)
	}

	key := f.public(1).ID

	f.tamper(
		"UPDATE audit_chains SET key_id = '"+key+"'", "UPDATE audit_checkpoints SET key_id = '"+key+"'",
		"UPDATE master_keys SET id = '"+key+"'",
	)

	if problem := f.verify(f.workspace, nil).Problem; problem == nil || problem.Code != ledger.CodeSignature {
		t.Errorf("the relabelled chain gave %+v", problem)
	}

	// The sealer must not vouch for the forged chain by extending it.
	f.record(f.workspace, 1)
	f.seal()

	if f.count("SELECT count(*) FROM audit_seals WHERE chain = $1", f.workspace) != 4 {
		t.Error("the sealer extended a chain it did not sign")
	}

	if f.count("SELECT count(*) FROM audit_queue WHERE chain = $1", f.workspace) == 0 {
		t.Error("the unsealed records were dropped from the queue")
	}
}

// This states a limit. The older state carries a genuine signature, so only evidence kept elsewhere shows the loss.
func TestRollbackNeedsAnExternalCheckpoint(t *testing.T) {
	f := open(t)

	f.record(f.workspace, 3)
	f.seal()
	f.execute("CREATE TABLE old_chains AS SELECT * FROM audit_chains")
	f.record(f.workspace, 2)
	f.seal()

	kept := f.valid(f.workspace, 5).Head.Link()

	f.tamper(
		"DELETE FROM audits WHERE id IN (SELECT audit_id FROM audit_seals WHERE sequence > 3)",
		"DELETE FROM audit_seals WHERE sequence > 3", "DELETE FROM audit_checkpoints WHERE sequence > 3",
		"DELETE FROM audit_chains", "INSERT INTO audit_chains SELECT * FROM old_chains",
	)
	f.broken(ledger.CodeTruncated, 3)

	// The server that noticed the loss left a note for the others.
	f.sealer = f.server(1)

	f.broken(ledger.CodeTruncated, 3)

	f.sealer = f.server(1)

	f.tamper(
		"DELETE FROM audits WHERE action = 'audit.verification_failed'", "DELETE FROM audit_queue",
		"DELETE FROM audit_chains", "INSERT INTO audit_chains SELECT * FROM old_chains",
	)
	f.valid(f.workspace, 3)

	problem := f.verify(f.workspace, &kept).Problem

	if problem == nil || problem.Code != ledger.CodeTruncated {
		t.Errorf("the saved checkpoint gave %+v", problem)
	}

	if f.count("SELECT count(*) FROM audit_chains WHERE fault IS NOT NULL") != 0 {
		t.Error("a claim of the caller marked the chain as broken")
	}
}

func TestRecordsDeletedBeforeSealingAreReported(t *testing.T) {
	f := open(t)

	f.record(f.workspace, 3)
	f.tamper("DELETE FROM audits WHERE (details ->> 'index')::int > 0")
	f.seal()
	f.seal()

	if f.count("SELECT (details ->> 'count')::int FROM audits WHERE action = 'audit.record_missing'") != 2 {
		t.Error("the missing records were not reported")
	}

	f.valid(f.workspace, 2)
}

func TestLateTransactionsAreSealed(t *testing.T) {
	f := open(t)
	ctx := t.Context()

	late, err := f.pool.Begin(ctx)

	if err != nil {
		t.Fatal(err)
	}

	defer func() {
		_ = late.Rollback(context.Background())
	}()

	record := audit.Record{Workspace: f.workspace, Action: "late.changed", Kind: "thing"}

	if err := audit.Write(ctx, late, record); err != nil {
		t.Fatal(err)
	}

	// The records after it are sealed while it is still open.
	f.record(f.workspace, 3)
	f.seal()
	f.valid(f.workspace, 3)

	if err := late.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	f.seal()
	f.valid(f.workspace, 4)
}

func TestSeveralSealersShareTheWork(t *testing.T) {
	const writers, records = 6, 150

	f := open(t)
	ctx := t.Context()
	finished := make(chan struct{})
	failures := make(chan error, 100)

	var writing, sealing sync.WaitGroup

	for writer := range writers {
		writing.Go(func() {
			for index := range records {
				chain := f.workspace

				if index%3 == 0 {
					chain = installation
				}

				err := database.Transact(ctx, f.pool, func(tx pgx.Tx) error {
					return audit.Write(ctx, tx, audit.Record{
						Workspace: chain, Action: "thing.changed", Kind: "thing",
						Details: map[string]any{"writer": writer, "index": index},
					})
				})

				if err != nil {
					failures <- err

					return
				}
			}
		})
	}

	sealers := []*audit.Sealer{f.sealer, f.server(1), f.server(1)}

	for _, sealer := range sealers {
		sealing.Go(func() {
			for {
				if err := sealer.Seal(ctx); err != nil {
					failures <- err

					return
				}

				select {
				case <-finished:
					return
				default:
				}
			}
		})
	}

	writing.Wait()
	close(finished)
	sealing.Wait()
	close(failures)

	for err := range failures {
		t.Error(err)
	}

	f.seal()
	f.valid(f.workspace, writers*records*2/3)
	f.valid(installation, writers*records/3)

	for _, sealer := range sealers {
		if result, err := sealer.Verify(ctx, f.workspace, nil, nil); err != nil || result.Problem != nil {
			t.Errorf("a replica found %+v, %v", result.Problem, err)
		}
	}

	// Each writer's records keep their order.
	unordered := f.count(`
		SELECT count(*) FROM (
			SELECT (a.details ->> 'index')::int AS index, lag((a.details ->> 'index')::int) OVER (
				PARTITION BY s.chain, a.details ->> 'writer' ORDER BY s.sequence
			) AS previous FROM audit_seals s JOIN audits a ON a.id = s.audit_id
		) AS ordered WHERE index < previous`)

	if unordered != 0 {
		t.Errorf("%d records were sealed before an earlier one", unordered)
	}
}

func TestWritersDoNotWaitForTheSealer(t *testing.T) {
	f := open(t)
	ctx := t.Context()

	f.record(f.workspace, 1)
	f.seal()

	tx, err := f.pool.Begin(ctx)

	if err != nil {
		t.Fatal(err)
	}

	defer func() {
		_ = tx.Rollback(context.Background())
	}()

	if _, err := tx.Exec(ctx, "SELECT 1 FROM audit_chains FOR UPDATE"); err != nil {
		t.Fatal(err)
	}

	err = database.Transact(ctx, f.pool, func(writer pgx.Tx) error {
		if _, err := writer.Exec(ctx, "SET LOCAL lock_timeout = '1s'"); err != nil {
			return err
		}

		return audit.Write(ctx, writer, audit.Record{Workspace: f.workspace, Action: "a.b", Kind: "a"})
	})

	if err != nil {
		t.Errorf("a writer waited for the sealer: %v", err)
	}

	// Another replica leaves the chain alone instead of waiting.
	f.seal()

	if f.count("SELECT count(*) FROM audit_queue") != 1 {
		t.Error("a locked chain was sealed")
	}
}

func TestSealingResumesAfterACrash(t *testing.T) {
	f := open(t)

	// The connection dies after the seals are written and before the batch commits.
	f.execute(`CREATE FUNCTION crash() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF NEW.sequence > 0 THEN PERFORM pg_terminate_backend(pg_backend_pid()); END IF; RETURN NEW; END $$`)
	f.execute("CREATE TRIGGER crash BEFORE UPDATE ON audit_chains FOR EACH ROW EXECUTE FUNCTION crash()")
	f.record(f.workspace, 700)

	if err := f.sealer.Seal(t.Context()); err == nil {
		t.Fatal("the crash did not happen")
	}

	if f.count("SELECT count(*) FROM audit_seals") != 0 || f.count("SELECT count(*) FROM audit_queue") != 700 {
		t.Error("a partial batch was kept")
	}

	f.execute("DROP TRIGGER crash ON audit_chains")

	f.sealer = f.server(1)

	f.seal()
	f.valid(f.workspace, 700)
}

func TestSealsRefuseOrdinaryChanges(t *testing.T) {
	f := open(t)

	f.record(f.workspace, 1)
	f.seal()

	for _, statement := range []string{
		"UPDATE audit_seals SET sequence = 9", "DELETE FROM audit_seals", "TRUNCATE audit_seals",
		"UPDATE audit_checkpoints SET sequence = 9", "DELETE FROM audit_checkpoints", "TRUNCATE audit_checkpoints",
	} {
		if _, err := f.pool.Exec(t.Context(), statement); err == nil {
			t.Errorf("%s was allowed", statement)
		}
	}
}

func TestRunSealsUntilItIsStopped(t *testing.T) {
	f := open(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})

	f.record(installation, 3)

	go func() {
		defer close(done)

		f.sealer.Run(ctx)
	}()

	for deadline := time.Now().Add(20 * time.Second); f.count("SELECT count(*) FROM audit_queue") > 0; {
		if time.Now().After(deadline) {
			t.Fatal("nothing was sealed")
		}

		time.Sleep(50 * time.Millisecond)
	}

	cancel()
	<-done
	f.valid(installation, 3)
}
