package audit_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/ledger"
)

const canary = "canary-7f3a-secret"

func inspect(t *testing.T, file string, key ledger.Key, known *ledger.Checkpoint) ledger.Report {
	t.Helper()

	report, err := ledger.Verify(strings.NewReader(file), key, known)

	if err != nil {
		t.Fatal(err)
	}

	return report
}

func (service *service) path(suffix string) string {
	return "/workspaces/" + service.workspace.String() + "/audit" + suffix
}

// age makes the oldest records look as if they were written long ago. Call it before they are sealed.
func (fixture *fixture) age(chain uuid.UUID, total int) {
	fixture.Helper()

	fixture.tamper(fmt.Sprintf(`
		UPDATE audits SET at = at - interval '100 days' WHERE id IN (
			SELECT id FROM audits WHERE coalesce(workspace_id, '%s') = '%s' ORDER BY id LIMIT %d
		)`, installation, chain, total))
}

func TestCompleteExportsProveThemselves(t *testing.T) {
	f := open(t)
	service := f.serve()
	auditor := f.user("auditor", false)

	f.grant(auditor, "auditor", f.root, nil)
	f.record(f.workspace, 1500)
	f.write(audit.Record{
		Workspace: f.workspace, Action: "thing.changed", Kind: "thing",
		Details: map[string]any{"text": "<é&\u2028\">\\\n\x01", "number": 1.5, "list": []any{nil, true}},
	})
	f.seal()

	file := service.expect(auditor, 200, "POST", service.path("/export"), "")
	report := inspect(t, file, f.sealer.Key(), nil)

	if !report.Valid || !report.Complete || report.Records != 1501 || report.Checkpoint == nil {
		t.Fatalf("got %+v, problem %+v", report, report.Problem)
	}

	// The export recorded itself, so the next one continues with that record.
	f.seal()

	next := service.expect(auditor, 200, "POST", service.path("/export?after=1501"), "")
	report = inspect(t, next, f.sealer.Key(), nil)

	if !report.Valid || report.After != 1501 || report.Records != 1 || !strings.Contains(next, "audit.exported") {
		t.Fatalf("got %+v, problem %+v", report, report.Problem)
	}

	service.expect(auditor, 409, "POST", service.path("/export?after=9999"), "")

	// The export of an altered record fails verification at that record.
	f.tamper("UPDATE audits SET actor_name = 'someone' WHERE id = " + third)

	file = service.expect(auditor, 200, "POST", service.path("/export"), "")
	report = inspect(t, file, f.sealer.Key(), nil)

	if report.Problem == nil || report.Problem.Code != ledger.CodeAltered || report.Problem.Sequence != 3 {
		t.Errorf("an altered record gave %+v", report.Problem)
	}
}

func TestExportsAreRecordedBeforeTheyStart(t *testing.T) {
	f := open(t)
	service := f.serve()
	auditor := f.user("auditor", false)

	f.grant(auditor, "auditor", f.root, nil)
	f.record(f.workspace, 2)
	f.seal()
	f.execute(`CREATE FUNCTION broken() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'injected failure'; END $$`)
	f.execute("CREATE TRIGGER broken BEFORE INSERT ON audits FOR EACH ROW EXECUTE FUNCTION broken()")

	status, content := service.send(auditor, "POST", service.path("/export"), "")

	if status != 503 || strings.Contains(content, "thing.changed") {
		t.Errorf("an unrecorded export returned %d: %s", status, content)
	}
}

func TestExportsStayWithinGrants(t *testing.T) {
	f := open(t)
	service := f.serve()
	own, foreign := f.scope("own"), f.scope("foreign")
	live := uuid.New()

	f.execute(
		"INSERT INTO environments (id, workspace_id, slug, name) VALUES ($1, $2, 'live', 'live')", live, f.workspace,
	)

	scoped, limited, whole := f.user("scoped", false), f.user("limited", false), f.user("whole", false)
	viewer, outsider := f.user("viewer", false), f.user("outsider", true)

	f.grant(scoped, "auditor", own, nil)
	f.grant(limited, "auditor", f.root, &live)
	f.grant(whole, "auditor", f.root, nil)
	f.grant(viewer, "viewer", f.root, nil)

	for _, record := range []audit.Record{
		{Scope: own, Details: map[string]any{"mark": "own-record"}},
		{Scope: foreign, Details: map[string]any{"mark": "foreign-record"}},
		{Scope: own, Details: map[string]any{"mark": "live-record"}, Environment: &live},
		{Details: map[string]any{"mark": "root-record"}},
	} {
		record.Workspace, record.Action, record.Kind = f.workspace, "thing.changed", "thing"

		f.write(record)
	}

	f.write(audit.Record{Action: "session.created", Kind: "session", Details: map[string]any{"mark": "sign-in"}})
	f.seal()

	marks := []string{"own-record", "foreign-record", "live-record", "root-record", "sign-in"}

	for name, test := range map[string]struct {
		caller   access.Principal
		query    string
		marks    []string
		complete bool
	}{
		"one scope":            {scoped, "", []string{"own-record", "live-record"}, false},
		"one environment":      {limited, "", []string{"live-record"}, false},
		"everything":           {whole, "", marks[:4], true},
		"filtered":             {whole, "?scopeId=" + foreign.String(), []string{"foreign-record"}, false},
		"filtered beyond them": {scoped, "?scopeId=" + foreign.String(), nil, false},
	} {
		file := service.expect(test.caller, 200, "POST", service.path("/export"+test.query), "")
		report := inspect(t, file, f.sealer.Key(), nil)

		if !report.Valid || report.Complete != test.complete {
			t.Errorf("%s: got %+v, problem %+v", name, report, report.Problem)
		}

		if !test.complete && !strings.Contains(file, "It does not prove that nothing was left out.") {
			t.Errorf("%s: the file does not state its limit", name)
		}

		for _, mark := range marks {
			expected := false

			for _, wanted := range test.marks {
				expected = expected || wanted == mark
			}

			if strings.Contains(file, mark) != expected {
				t.Errorf("%s: %s is present: %v", name, mark, !expected)
			}
		}
	}

	service.expect(viewer, 403, "POST", service.path("/export"), "")
	service.expect(outsider, 404, "POST", service.path("/export"), "")

	// A hash or a verification covers records that a scoped auditor may not read.
	for _, suffix := range []string{"/verification", "/checkpoint", "/retention"} {
		service.expect(scoped, 403, "GET", service.path(suffix), "")
		service.expect(limited, 403, "GET", service.path(suffix), "")
		service.expect(outsider, 404, "GET", service.path(suffix), "")
		service.expect(whole, 200, "GET", service.path(suffix), "")
	}
}

func TestInstallationRecordsNeedAnAdministrator(t *testing.T) {
	f := open(t)
	service := f.serve()
	root, owner := f.user("root", true), f.user("owner", false)

	f.grant(owner, "admin", f.root, nil)
	f.write(audit.Record{Action: "session.created", Kind: "session"})
	f.record(f.workspace, 1)
	f.seal()

	for _, path := range []string{
		"/audit", "/audit/verification", "/audit/checkpoint", "/audit/retention", "/audit/health",
	} {
		service.expect(owner, 403, "GET", path, "")
		service.expect(root, 200, "GET", path, "")
	}

	service.expect(owner, 403, "POST", "/audit/export", "")
	service.expect(owner, 403, "PUT", "/audit/retention", `{"days": 30}`)

	page := decode[generated.InstallationAuditPage](t, service.expect(root, 200, "GET", "/audit", ""))

	if len(page.Items) != 1 || page.Items[0].Action != "session.created" {
		t.Errorf("got %+v", page.Items)
	}

	file := service.expect(root, 200, "POST", "/audit/export", "")
	report := inspect(t, file, f.sealer.Key(), nil)

	if !report.Valid || !report.Complete || report.Chain != ledger.Installation || report.Records != 1 {
		t.Errorf("got %+v, problem %+v", report, report.Problem)
	}

	// Administering the installation gives no access to a workspace.
	service.expect(root, 404, "GET", service.path(""), "")
}

func TestVerificationEndpoint(t *testing.T) {
	f := open(t)
	service := f.serve()
	auditor := f.user("auditor", false)

	f.grant(auditor, "auditor", f.root, nil)
	service.expect(auditor, 404, "GET", service.path("/checkpoint"), "")
	f.record(f.workspace, 5)
	f.seal()

	head := decode[generated.AuditCheckpoint](t, service.expect(auditor, 200, "GET", service.path("/checkpoint"), ""))
	claim := service.path(fmt.Sprintf("/verification?sequence=%d&hash=%s", head.Sequence, head.Hash))
	result := decode[generated.AuditVerification](t, service.expect(auditor, 200, "GET", claim, ""))

	if !result.Valid || result.Checked != 5 || result.Checkpoint == nil || result.Checkpoint.Hash != head.Hash {
		t.Errorf("got %+v", result)
	}

	wrong := service.path("/verification?sequence=5&hash=" + strings.Repeat("0", 64))
	result = decode[generated.AuditVerification](t, service.expect(auditor, 200, "GET", wrong, ""))

	if result.Valid || result.Problem.Code != ledger.CodeDiverged {
		t.Errorf("a wrong checkpoint gave %+v", result)
	}

	service.expect(auditor, 400, "GET", service.path("/verification?sequence=5"), "")

	key := decode[generated.AuditKey](t, service.expect(auditor, 200, "GET", "/audit/key", ""))

	if key.KeyID != head.KeyID || key.Algorithm != ledger.Algorithm {
		t.Errorf("got key %+v", key)
	}

	f.tamper("DELETE FROM audits WHERE id = " + third)

	result = decode[generated.AuditVerification](t, service.expect(
		auditor, 200, "GET", service.path("/verification"), "",
	))

	if result.Valid || result.Problem.Code != ledger.CodeMissing || result.Problem.Sequence != 3 {
		t.Errorf("a deleted record gave %+v", result.Problem)
	}
}

func TestPrunedChainsVerify(t *testing.T) {
	for _, chain := range []string{"workspace", ledger.Installation} {
		t.Run(chain, func(t *testing.T) {
			f := open(t)
			service := f.serve()
			administrator := f.user("administrator", true)
			id, path := f.workspace, service.path("")

			if chain == ledger.Installation {
				id, path = installation, "/audit"
			}

			f.grant(administrator, "admin", f.root, nil)
			f.record(id, 6)
			f.age(id, 4)
			f.seal()

			// Everything is kept until someone chooses a limit.
			if err := f.sealer.Prune(t.Context()); err != nil {
				t.Fatal(err)
			}

			f.valid(id, 6)

			setting := decode[generated.AuditRetention](t, service.expect(
				administrator, 200, "PUT", path+"/retention", `{"days": 90}`,
			))

			if setting.Days == nil || *setting.Days != 90 {
				t.Errorf("got %+v", setting)
			}

			if err := f.sealer.Prune(t.Context()); err != nil {
				t.Fatal(err)
			}

			f.seal()

			// Two old records are left, and the setting and the pruning were recorded.
			result := f.valid(id, 4)

			if result.Pruned == nil || result.Pruned.Sequence != 4 {
				t.Fatalf("got pruning %+v", result.Pruned)
			}

			file := service.expect(administrator, 200, "POST", path+"/export", "")
			report := inspect(t, file, f.sealer.Key(), nil)

			if !report.Valid || !report.Complete || report.Pruned == nil || report.After != 4 {
				t.Errorf("got %+v, problem %+v", report, report.Problem)
			}

			for _, action := range []string{"retention.updated", "audit.pruned"} {
				if !strings.Contains(file, action) {
					t.Errorf("%s is not recorded", action)
				}
			}

			service.expect(administrator, 409, "POST", path+"/export?after=2", "")

			setting = decode[generated.AuditRetention](t, service.expect(
				administrator, 200, "PUT", path+"/retention", `{}`,
			))

			if setting.Days != nil || setting.Pruned == nil {
				t.Errorf("got %+v", setting)
			}

			// Moving the start of the chain needs a signature.
			f.sealer = f.server(1)

			f.tamper(
				"DELETE FROM audits WHERE id = (SELECT audit_id FROM audit_seals WHERE sequence = 5)",
				"UPDATE audit_checkpoints SET sequence = 5, hash = (SELECT hash FROM audit_seals WHERE sequence = 5) "+
					"WHERE purpose = 'prune'",
				"DELETE FROM audit_seals WHERE sequence = 5",
			)

			if problem := f.verify(id, nil).Problem; problem == nil || problem.Code != ledger.CodeSignature {
				t.Errorf("a forged pruning gave %+v", problem)
			}
		})
	}
}

func TestPruningNeverHidesTampering(t *testing.T) {
	f := open(t)
	service := f.serve()
	owner := f.user("owner", false)

	f.grant(owner, "admin", f.root, nil)
	f.record(f.workspace, 5)
	f.age(f.workspace, 4)
	f.seal()
	f.tamper(`UPDATE audit_chains SET retention_days = 30, retention_at = now(), retention_key = 'x',
		retention_signature = 'x'`)

	if err := f.sealer.Prune(t.Context()); err != nil {
		t.Fatal(err)
	}

	if f.count("SELECT count(*) FROM audit_seals") != 5 ||
		f.count("SELECT count(*) FROM audit_chains WHERE fault = $1", ledger.CodeSignature) != 1 {
		t.Error("an unsigned limit was obeyed or not reported")
	}

	service.expect(owner, 200, "PUT", service.path("/retention"), `{"days": 30}`)
	f.tamper("UPDATE audits SET actor_name = 'someone' WHERE id = " + third)

	if err := f.sealer.Prune(t.Context()); err != nil {
		t.Fatal(err)
	}

	if f.count("SELECT count(*) FROM audit_seals") != 5 {
		t.Error("altered records were pruned")
	}

	f.broken(ledger.CodeAltered, 3)
}

func TestRetentionNeedsPermissionAndApproval(t *testing.T) {
	f := open(t)
	service := f.serve()
	owner, auditor := f.user("owner", false), f.user("auditor", false)

	f.grant(owner, "admin", f.root, nil)
	f.grant(auditor, "auditor", f.root, nil)
	service.expect(auditor, 403, "PUT", service.path("/retention"), `{"days": 30}`)

	service.gate.failure = fault.Conflict("approval_required", "Needs approval.")

	service.expect(owner, 409, "PUT", service.path("/retention"), `{"days": 30}`)

	if f.count("SELECT count(*) FROM audit_chains WHERE retention_days IS NOT NULL") != 0 {
		t.Error("the limit changed without approval")
	}

	if changes := service.gate.changes; len(changes) != 1 || changes[0].Workspace != f.workspace ||
		changes[0].Action != "retention.update" || changes[0].Content["days"] != 30 {
		t.Errorf("got %+v", changes)
	}
}

func TestHealthShowsWhatNeedsAttention(t *testing.T) {
	f := open(t)
	service := f.serve()
	root := f.user("root", true)

	measure := func() generated.AuditHealth {
		t.Helper()

		return decode[generated.AuditHealth](t, service.expect(root, 200, "GET", "/audit/health", ""))
	}

	f.record(f.workspace, 2)

	if health := measure(); !health.Healthy || health.PendingRecords != 2 {
		t.Errorf("got %+v", health)
	}

	f.execute("UPDATE audit_queue SET queued_at = now() - interval '5 minutes'")

	if health := measure(); health.Healthy || health.SealingLagSeconds < 300 {
		t.Errorf("a lagging sealer gave %+v", health)
	}

	f.seal()

	if health := measure(); !health.Healthy {
		t.Errorf("a caught up sealer gave %+v", health)
	}

	f.tamper("UPDATE audits SET actor_name = 'someone' WHERE id = (SELECT audit_id FROM audit_seals LIMIT 1)")
	f.verify(f.workspace, nil)

	if health := measure(); health.Healthy || health.BrokenChains != 1 || health.VerificationFailures != 1 {
		t.Errorf("a broken chain gave %+v", health)
	}

	// A repair clears the signal, and the record of the failure stays.
	f.tamper("UPDATE audits SET actor_name = 'Runtime'")
	f.seal()
	f.valid(f.workspace, 3)

	if health := measure(); !health.Healthy {
		t.Errorf("a repaired chain gave %+v", health)
	}

	cancelled, cancel := context.WithTimeout(t.Context(), time.Minute)

	defer cancel()

	f.execute("ALTER TABLE audit_repeats RENAME TO hidden")
	service.journal.Refuse(cancelled, audit.Record{Action: "thing.changed", Kind: "thing", Code: "forbidden"})
	f.execute("ALTER TABLE hidden RENAME TO audit_repeats")

	if health := measure(); health.Healthy || health.LostRefusals != 1 {
		t.Errorf("a lost refusal gave %+v", health)
	}
}

// Someone may paste a secret into a filter. It must not reach the log, the export, or a record.
func TestFiltersDoNotLeak(t *testing.T) {
	f := open(t)
	service := f.serve()
	auditor := f.user("auditor", false)

	f.grant(auditor, "auditor", f.root, nil)
	f.record(f.workspace, 1)
	f.seal()

	for _, query := range []string{"?action=" + canary, "?requestId=" + canary} {
		file := service.expect(auditor, 200, "POST", service.path("/export"+query), "")

		if strings.Contains(file, canary) || !strings.Contains(file, "unrecognised") {
			t.Errorf("the export repeats the filter: %s", file)
		}
	}

	if f.count("SELECT count(*) FROM audits a WHERE a::text LIKE '%' || $1 || '%'", canary) != 0 {
		t.Error("a record repeats the filter")
	}

	if strings.Contains(f.logs.String(), canary) {
		t.Error("the log repeats the filter")
	}
}
