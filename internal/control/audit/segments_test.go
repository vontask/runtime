package audit_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/ledger"
)

// accept builds the request that accepts a problem.
func accept(code string, sequence int64) string {
	return fmt.Sprintf(`{"reason": "disk failure, ticket 7", "code": %q, "sequence": %d}`, code, sequence)
}

func (service *service) verification(caller access.Principal) generated.AuditVerification {
	service.Helper()

	return decode[generated.AuditVerification](service, service.expect(
		caller, 200, "GET", service.path("/verification"), "",
	))
}

func listed[Item any](items *[]Item) []Item {
	if items == nil {
		return nil
	}

	return *items
}

func (service *service) owner() access.Principal {
	service.Helper()

	owner := service.user("owner", false)

	service.grant(owner, "admin", service.root, nil)

	return owner
}

func (fixture *fixture) prune() {
	fixture.Helper()

	if err := fixture.sealer.Prune(fixture.Context()); err != nil {
		fixture.Fatal(err)
	}
}

func TestBrokenChainsContinueAfterReview(t *testing.T) {
	f := open(t)
	service := f.serve()
	owner := service.owner()
	auditor, stranger := f.user("auditor", false), f.user("stranger", false)
	path := service.path("/restart")

	f.grant(auditor, "auditor", f.root, nil)
	f.record(f.workspace, 5)
	f.seal()
	service.expect(owner, 409, "POST", path, accept(ledger.CodeAltered, 3))
	f.tamper("UPDATE audits SET actor_name = 'someone' WHERE id = " + third)

	// Until a verification reports the damage, nobody can have reviewed it.
	if content := service.expect(owner, 409, "POST", path, accept(ledger.CodeAltered, 3)); !strings.Contains(content, "intact") {
		t.Errorf("an unverified chain gave %s", content)
	}

	f.broken(ledger.CodeAltered, 3)

	service.expect(stranger, 404, "POST", path, accept(ledger.CodeAltered, 3))
	service.expect(auditor, 403, "POST", path, accept(ledger.CodeAltered, 3))
	service.expect(owner, 400, "POST", path, `{"reason": "  ", "code": "record_altered", "sequence": 3}`)

	for _, body := range []string{accept(ledger.CodeAltered, 2), accept(ledger.CodeMissing, 3)} {
		if content := service.expect(owner, 409, "POST", path, body); !strings.Contains(content, "audit_break_changed") {
			t.Errorf("%s gave %s", body, content)
		}
	}

	service.gate.failure = fault.Conflict("approval_required", "Needs approval.")

	service.expect(owner, 409, "POST", path, accept(ledger.CodeAltered, 3))

	service.gate.failure = nil
	service.gate.changes = nil

	if f.count("SELECT count(*) FROM audit_breaks") != 0 {
		t.Fatal("a refused restart changed the chain")
	}

	before := f.count("SELECT count(*) FROM audit_seals WHERE chain = $1", f.workspace)

	service.expect(owner, 204, "POST", path, accept(ledger.CodeAltered, 3))

	if changes := service.gate.changes; len(changes) != 1 || changes[0].Action != "audit.restart" ||
		changes[0].Workspace != f.workspace || changes[0].Content["code"] != ledger.CodeAltered {
		t.Errorf("the gate saw %+v", changes)
	}

	if f.count("SELECT count(*) FROM audit_seals WHERE chain = $1 AND sequence < $2", f.workspace, ledger.Stride) != before {
		t.Error("the damaged range was changed")
	}

	f.seal()
	f.record(f.workspace, 2)
	f.seal()

	result := service.verification(auditor)
	breaks, segments := listed(result.Breaks), listed(result.Segments)

	if !result.Valid || result.Intact || result.Unproven == 0 || len(breaks) != 1 || len(segments) != 1 {
		t.Fatalf("got %+v, problem %+v", result, result.Problem)
	}

	found := breaks[0]

	if found.Cause != ledger.CauseReview || found.Actor != "owner" || found.Reason == nil || *found.Reason != "disk failure, ticket 7" ||
		found.Sequence != 3 || found.Code != ledger.CodeAltered {
		t.Errorf("got break %+v", found)
	}

	if f.count("SELECT count(*) FROM audits WHERE action = 'audit.restarted' AND actor_name = 'owner'") != 1 {
		t.Error("the restart is not recorded under the person who accepted it")
	}

	// The break also travels with an export.
	file := service.expect(auditor, 200, "POST", service.path("/export"), "")
	report := inspect(t, file, f.public(1), nil)

	if !report.Valid || report.Intact || report.Unproven == 0 || len(report.Breaks) != 1 {
		t.Errorf("got %+v, problem %+v", report, report.Problem)
	}

	if hidden := strings.Replace(file, "ticket 7", "ticket 8", 1); inspect(t, hidden, f.public(1), nil).Valid {
		t.Error("a changed reason was accepted")
	}
}

func TestAcceptedBreaksCannotBeRewritten(t *testing.T) {
	const strange = "(SELECT audit_id FROM audit_seals WHERE sequence = 4)"

	for name, test := range map[string]struct {
		statement string

		code string
	}{
		"damaged record changed again": {
			"UPDATE audits SET actor_name = 'other' WHERE id = " + third, ledger.CodeEvidence,
		},
		"record after the damage removed": {"DELETE FROM audits WHERE id = " + strange, ledger.CodeEvidence},
		"seal after the damage removed":   {"DELETE FROM audit_seals WHERE sequence = 4", ledger.CodeEvidence},
		"account changed": {
			"UPDATE audit_breaks SET document = replace(convert_from(document, 'UTF8'), 'ticket 7', 'ticket 8')::bytea",
			ledger.CodeSignature,
		},
		"account removed": {"DELETE FROM audit_breaks", ledger.CodeAltered},
	} {
		t.Run(name, func(t *testing.T) {
			f := open(t)
			service := f.serve()
			owner := service.owner()

			f.record(f.workspace, 5)
			f.seal()
			f.tamper("UPDATE audits SET actor_name = 'someone' WHERE id = " + third)
			f.broken(ledger.CodeAltered, 3)
			service.expect(owner, 204, "POST", service.path("/restart"), accept(ledger.CodeAltered, 3))
			f.seal()

			if problem := f.verify(f.workspace, nil).Problem; problem != nil {
				t.Fatalf("the restarted chain gave %+v", problem)
			}

			f.tamper(test.statement)

			problem := f.verify(f.workspace, nil).Problem

			if problem == nil || problem.Code != test.code {
				t.Fatalf("got %+v, want %s", problem, test.code)
			}

			// A second review keeps the first break unless its account was destroyed.
			service.expect(owner, 204, "POST", service.path("/restart"), accept(problem.Code, problem.Sequence))
			f.seal()

			result := service.verification(owner)
			breaks := listed(result.Breaks)

			if !result.Valid || result.Intact || len(breaks) == 0 {
				t.Errorf("got %+v, problem %+v", result, result.Problem)
			}

			if test.code == ledger.CodeEvidence && len(breaks) != 2 {
				t.Errorf("got breaks %+v", breaks)
			}
		})
	}

	f := open(t)

	f.record(f.workspace, 1)

	if _, err := f.pool.Exec(t.Context(), "DELETE FROM audit_breaks"); err != nil {
		t.Errorf("an empty table refused a statement: %v", err)
	}
}

// Two reviewers who accept the same problem must not create two segments.
func TestConcurrentRestartsAgree(t *testing.T) {
	f := open(t)
	service := f.serve()
	owner := service.owner()

	f.record(f.workspace, 4)
	f.seal()
	f.tamper("DELETE FROM audits WHERE id = " + third)
	f.broken(ledger.CodeMissing, 3)

	var group sync.WaitGroup

	statuses := make([]int, 6)

	for index := range statuses {
		group.Go(func() {
			statuses[index], _ = service.send(owner, "POST", service.path("/restart"), accept(ledger.CodeMissing, 3))
		})
	}

	group.Wait()

	accepted := 0

	for _, status := range statuses {
		if status == 204 {
			accepted++
		}
	}

	if accepted != 1 || f.count("SELECT count(*) FROM audit_breaks") != 1 {
		t.Errorf("got statuses %v", statuses)
	}

	f.seal()

	if result := f.verify(f.workspace, nil); result.Problem != nil {
		t.Errorf("got %+v", result.Problem)
	}
}

func TestInstallationLogRestartsToo(t *testing.T) {
	f := open(t)
	service := f.serve()
	root, plain := f.user("root", true), f.user("plain", false)

	f.record(installation, 4)
	f.seal()
	f.tamper("DELETE FROM audits WHERE id = " + third)

	if problem := f.verify(installation, nil).Problem; problem == nil || problem.Code != ledger.CodeMissing {
		t.Fatalf("got %+v", problem)
	}

	service.expect(plain, 403, "POST", "/audit/restart", accept(ledger.CodeMissing, 3))
	service.expect(root, 204, "POST", "/audit/restart", accept(ledger.CodeMissing, 3))
	f.seal()

	result := f.verify(installation, nil)

	if result.Problem != nil || len(result.Breaks) != 1 {
		t.Errorf("got %+v", result)
	}
}

// Pruning stops before what a break left unproven, because the account of the break refers to those rows.
func TestPruningKeepsUnprovenRecords(t *testing.T) {
	f := open(t)
	service := f.serve()
	owner := service.owner()

	f.record(f.workspace, 6)
	f.age(f.workspace, 6)
	f.seal()
	f.tamper("UPDATE audits SET actor_name = 'someone' WHERE id = (SELECT audit_id FROM audit_seals WHERE sequence = 5)")
	f.broken(ledger.CodeAltered, 5)
	service.expect(owner, 204, "POST", service.path("/restart"), accept(ledger.CodeAltered, 5))
	service.expect(owner, 200, "PUT", service.path("/retention"), `{"days": 30}`)
	f.seal()
	f.prune()

	proven := f.verify(f.workspace, nil)

	if proven.Problem != nil || len(proven.Segments) != 1 {
		t.Fatalf("got %+v", proven)
	}

	kept := f.count("SELECT count(*) FROM audit_seals WHERE chain = $1 AND sequence < $2", f.workspace, ledger.Stride)

	if int64(kept) != proven.Segments[0].Unproven.Records+
		int64(f.count("SELECT count(*) FROM audit_seals WHERE sequence <= $1", proven.Segments[0].Proven.Sequence)) ||
		int64(kept) < proven.Segments[0].Unproven.Records {
		t.Errorf("%d rows of the closed segment are left, and %d are unproven", kept, proven.Segments[0].Unproven.Records)
	}
}

// rewind puts a chain back to an earlier state inside the same database, as restoring some tables would.
func (fixture *fixture) rewind(work func()) {
	fixture.Helper()
	fixture.execute("CREATE TABLE old_chains AS SELECT * FROM audit_chains")
	fixture.execute("CREATE TABLE old_audits AS SELECT id FROM audits")

	work()

	fixture.tamper(
		"DELETE FROM audits WHERE id NOT IN (SELECT id FROM old_audits)",
		"DELETE FROM audit_seals WHERE audit_id NOT IN (SELECT id FROM audits)",
		"DELETE FROM audit_checkpoints k USING old_chains c WHERE k.chain = c.id AND k.sequence > c.sequence",
		"DELETE FROM audit_queue", "DELETE FROM audit_chains", "INSERT INTO audit_chains SELECT * FROM old_chains",
		"DROP TABLE old_chains", "DROP TABLE old_audits",
	)
}

func TestRestoredBackupsContinueVisibly(t *testing.T) {
	f := open(t)

	f.record(f.workspace, 4)
	f.seal()

	backup := f.restore()

	f.record(f.workspace, 3)
	f.seal()

	lost := f.valid(f.workspace, 7).Head

	// The restored database belongs to servers that have no memory. The records written after the backup are gone.
	backup.record(f.workspace, 1)
	backup.seal()

	result := backup.verify(f.workspace, nil)

	if result.Problem != nil || len(result.Breaks) != 1 || result.Breaks[0].Cause != ledger.CauseRestore ||
		result.Breaks[0].Actor.Name != access.System.Name || result.Unproven != 0 {
		t.Fatalf("got %+v, problem %+v", result, result.Problem)
	}

	if result.Head.Sequence <= ledger.Stride {
		t.Errorf("the restored chain continues at %d, so it could repeat a lost sequence", result.Head.Sequence)
	}

	if !strings.Contains(backup.logs.String(), "new segment") {
		t.Error("the restore is not logged")
	}

	if backup.count("SELECT count(*) FROM audits WHERE action = 'audit.restarted'") == 0 {
		t.Error("the restore is not recorded")
	}

	// A checkpoint kept elsewhere shows exactly what was lost.
	known := lost.Link()

	if problem := backup.verify(f.workspace, &known).Problem; problem == nil || problem.Code != ledger.CodeDiverged {
		t.Errorf("the lost checkpoint gave %+v", problem)
	}

	// Sealing goes on, and a restarted server does not start another segment.
	backup.sealer = backup.server(1)

	backup.record(f.workspace, 2)
	backup.seal()

	if result := backup.verify(f.workspace, nil); result.Problem != nil || len(result.Breaks) != 1 {
		t.Errorf("got %+v", result)
	}
}

func TestQuietRestoredChainsAreMarkedToo(t *testing.T) {
	f := open(t)

	f.record(f.workspace, 2)
	f.seal()

	backup := f.restore()

	backup.seal()

	if result := backup.verify(f.workspace, nil); result.Problem != nil || len(result.Breaks) != 1 {
		t.Errorf("a chain without new records gave %+v", result)
	}
}

// A failover to a standby that has every record keeps the chain intact, because a running server can prove it.
func TestFailoverWithoutLossIsNoBreak(t *testing.T) {
	f := open(t)

	f.record(f.workspace, 4)
	f.seal()
	f.tamper("UPDATE audit_chains SET incarnation = '1/00000001/1/1'")
	f.record(f.workspace, 1)
	f.seal()

	if result := f.valid(f.workspace, 5); len(result.Breaks) != 0 {
		t.Errorf("got %+v", result.Breaks)
	}
}

// Restoring the database under running servers must be found by those servers, without a restart.
func TestRunningServersNoticeARestore(t *testing.T) {
	for name, moved := range map[string]bool{"same database": false, "other database": true} {
		t.Run(name, func(t *testing.T) {
			f := open(t)
			service := f.serve()
			owner := service.owner()

			f.record(f.workspace, 3)
			f.seal()
			f.rewind(func() {
				f.record(f.workspace, 2)
				f.seal()
			})

			if moved {
				f.tamper("UPDATE audit_chains SET incarnation = '1/00000001/1/1'")
			}

			f.record(f.workspace, 1)
			f.seal()

			if moved {
				result := f.verify(f.workspace, nil)

				if result.Problem != nil || len(result.Breaks) != 1 || result.Breaks[0].Known == nil ||
					result.Breaks[0].Known.Sequence != 5 {
					t.Fatalf("got %+v, problem %+v", result.Breaks, result.Problem)
				}

				return
			}

			if f.count("SELECT count(*) FROM audit_seals WHERE sequence > 3 AND chain = $1", f.workspace) != 0 {
				t.Fatal("the server signed a second version of the lost records")
			}

			// Another server never saw the lost records. It must not continue the chain either.
			f.sealer = f.server(1)

			f.seal()
			f.broken(ledger.CodeTruncated, 3)

			if f.count("SELECT count(*) FROM audit_seals WHERE sequence > 3 AND chain = $1", f.workspace) != 0 {
				t.Fatal("another server signed a second version of the lost records")
			}

			service.expect(owner, 204, "POST", service.path("/restart"), accept(ledger.CodeTruncated, 3))
			f.seal()

			result := f.verify(f.workspace, nil)

			if result.Problem != nil || len(result.Breaks) != 1 || result.Breaks[0].Known == nil ||
				result.Breaks[0].Known.Sequence != 5 || result.Pending != 0 {
				t.Errorf("got %+v, problem %+v", result, result.Problem)
			}
		})
	}
}

// One replica continues a restored chain before another that remembers the lost records looks at it.
func TestReplicasFindAForkedChain(t *testing.T) {
	f := open(t)

	f.record(f.workspace, 3)
	f.seal()
	f.rewind(func() {
		f.record(f.workspace, 2)
		f.seal()
	})

	ignorant := f.server(1)

	f.record(f.workspace, 4)

	if err := ignorant.Seal(t.Context()); err != nil {
		t.Fatal(err)
	}

	f.record(f.workspace, 1)
	f.seal()
	f.broken(ledger.CodeDiverged, 5)

	if err := ignorant.Seal(t.Context()); err != nil {
		t.Fatal(err)
	}

	if f.count("SELECT count(*) FROM audit_queue WHERE chain = $1", f.workspace) == 0 {
		t.Error("the replica that caused the fork extended it after it was found")
	}
}

// Many servers meet a restored database at once. They must agree on one new segment.
func TestReplicasShareOneRestoredSegment(t *testing.T) {
	f := open(t)

	f.record(f.workspace, 5)
	f.record(installation, 5)
	f.seal()

	backup := f.restore()

	backup.record(f.workspace, 50)

	var group sync.WaitGroup

	for range 5 {
		sealer := backup.server(1)

		group.Go(func() {
			for range 3 {
				if err := sealer.Seal(t.Context()); err != nil {
					t.Error(err)
				}
			}
		})
	}

	group.Wait()
	backup.seal()

	for _, chain := range []uuid.UUID{f.workspace, installation} {
		if result := backup.verify(chain, nil); result.Problem != nil || len(result.Breaks) != 1 || result.Pending != 0 {
			t.Errorf("%s gave %+v, problem %+v", chain, result, result.Problem)
		}
	}
}

func TestFeedDescribesHolesAndBreaks(t *testing.T) {
	f := open(t)
	service := f.serve()
	owner := service.owner()

	f.record(f.workspace, 5)
	f.seal()
	f.tamper("DELETE FROM audits WHERE id = " + third)
	f.broken(ledger.CodeMissing, 3)
	service.expect(owner, 204, "POST", service.path("/restart"), accept(ledger.CodeMissing, 3))
	f.seal()

	var kinds []string

	after := int64(0)
	seen := map[int64]bool{}

	for {
		batch, err := audit.Feed(t.Context(), f.pool, f.workspace, after, 2, 1<<20)

		if err != nil {
			t.Fatal(err)
		}

		if len(batch.Content) == 0 {
			break
		}

		for line := range bytes.Lines(batch.Content) {
			var decoded struct {
				Type string

				Chain string

				Sequence int64
			}

			if err := json.Unmarshal(line, &decoded); err != nil {
				t.Fatal(err)
			}

			if seen[decoded.Sequence] || decoded.Chain != f.workspace.String() {
				t.Errorf("unexpected line %s", line)
			}

			seen[decoded.Sequence] = true
			kinds = append(kinds, decoded.Type)
		}

		after = batch.Through
	}

	got := strings.Join(kinds, " ")

	if !strings.HasPrefix(got, "record record missing record record") || strings.Count(got, "break") != 1 {
		t.Errorf("got %s", got)
	}
}
