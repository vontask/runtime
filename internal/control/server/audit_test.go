package server_test

import (
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func count(t *testing.T, control *controltest.Control, query string, arguments ...any) int {
	t.Helper()

	var total int

	if err := control.Pool.QueryRow(t.Context(), query, arguments...).Scan(&total); err != nil {
		t.Fatal(err)
	}

	return total
}

func breakAudits(t *testing.T, control *controltest.Control) {
	t.Helper()

	execute(t, control, `CREATE FUNCTION broken() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'injected failure'; END $$`)
	execute(t, control, "CREATE TRIGGER broken BEFORE INSERT ON audits FOR EACH ROW EXECUTE FUNCTION broken()")
}

func TestChangesFailWhenTheyCannotBeAudited(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	member, memberID := addMember(t, control, root, prefix, "member")
	token := create[generated.TokenCreated](t, root, prefix+"/tokens", object{"name": "ci"}).Token

	succeed(t, root, 201, post, prefix+"/grants", grant(memberID, "user", "viewer", workspace.RootScopeID, nil))

	tables := []string{"workspaces", "environments", "scopes", "tokens", "grants", "sessions", "events"}
	before := map[string]int{}

	for _, table := range tables {
		before[table] = count(t, control, "SELECT count(*) FROM "+table)
	}

	breakAudits(t, control)

	for _, request := range []struct {
		method string
		path   string
		body   any
	}{
		{post, "/workspaces", object{"slug": "other", "name": "Other"}},
		{patch, prefix, object{"name": "changed"}},
		{post, prefix + "/environments", object{"slug": "live", "name": "Live"}},
		{post, prefix + "/scopes", object{
			"parentId": workspace.RootScopeID, "kind": "group", "slug": "a", "name": "A",
		}},
		{post, prefix + "/tokens", object{"name": "second"}},
		{remove, prefix + "/tokens/" + token.ID.String(), nil},
		{remove, prefix + "/members/" + memberID.String(), nil},
		{post, "/sessions", object{"email": "root@example.com", "password": controltest.Password}},
		{remove, "/sessions/current", nil},
	} {
		refuse(t, root, "audit_unavailable", request.method, request.path, request.body)
	}

	for _, table := range tables {
		if after := count(t, control, "SELECT count(*) FROM "+table); after != before[table] {
			t.Errorf("%s went from %d to %d rows", table, before[table], after)
		}
	}

	if count(t, control, "SELECT count(*) FROM tokens WHERE revoked_at IS NOT NULL") != 0 {
		t.Error("a token was revoked without a record")
	}

	if read[generated.Workspace](t, root, prefix).Name != "main" {
		t.Error("the workspace was renamed without a record")
	}

	// A refusal that cannot be recorded is still a refusal, and the loss is visible.
	refuse(t, member, "forbidden", post, prefix+"/tokens", object{"name": "x"})

	if !strings.Contains(control.Logs.String(), "A refused attempt could not be recorded.") {
		t.Error("the lost record was not logged")
	}
}

// Policies decide whether a change is admitted. They never decide whether it is recorded.
func TestAuditingNeedsNoPolicy(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	application := addScope(t, root, prefix, workspace.RootScopeID, "application", "app")

	environment := addEnvironment(t, root, prefix, "live")
	_, memberID := addMember(t, control, root, prefix, "member")

	succeed(t, root, 201, post, prefix+"/grants", grant(memberID, "user", "viewer", application.ID, nil))
	succeed(t, root, 201, post, prefix+"/tokens", object{"name": "ci"})
	succeed(t, root, 201, post, prefix+"/enrolments", object{"name": "node"})
	succeed(t, root, 201, post, prefix+"/secrets", object{
		"name": "key", "scopeId": application.ID, "value": "hidden",
	})

	draft := prefix + "/drafts/" + create[generated.Draft](t, root, prefix+"/drafts", object{"title": "x"}).ID.String()

	succeed(t, root, 200, put, draft+"/changes", object{
		"scopeId": application.ID, "kind": "file", "path": "a.txt", "file": object{"text": "a"},
	})
	succeed(t, root, 201, post, draft+"/publish", object{})
	succeed(t, root, 201, post, prefix+"/releases", object{
		"applicationId": application.ID, "environmentId": environment.ID,
	})

	recorded := map[string]generated.Audit{}

	for _, record := range read[generated.AuditPage](t, root, prefix+"/audit").Items {
		recorded[record.Action] = record
	}

	for _, action := range []string{
		"workspace.created", "scope.created", "environment.created", "member.created", "grant.created",
		"token.created", "enrolment.created", "secret.created", "draft.created", "draft.updated",
		"revision.published", "release.created",
	} {
		record, found := recorded[action]

		if !found {
			t.Errorf("%s was not recorded", action)

			continue
		}

		if record.Outcome != generated.AuditOutcomeSucceeded || record.Policies != nil && len(*record.Policies) != 0 {
			t.Errorf("%s was recorded as %+v", action, record)
		}
	}
}

func TestAuditRecordsCannotBeChanged(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	first, _ := controltest.Tenant(t, root, "first")
	second, _ := controltest.Tenant(t, root, "second")
	total := count(t, control, "SELECT count(*) FROM audits")

	attempt := func(prune string, statement string, arguments ...any) error {
		return database.Transact(t.Context(), control.Pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(t.Context(), "SELECT set_config('runtime.audit_prune', $1, true)", prune); err != nil {
				return err
			}

			_, err := tx.Exec(t.Context(), statement, arguments...)

			return err
		})
	}

	for _, check := range []struct {
		prune     string
		statement string
	}{
		{"", "UPDATE audits SET actor_name = 'x'"},
		{"", "DELETE FROM audits"},
		{"", "DELETE FROM audits WHERE workspace_id IS NULL"},
		{"", "TRUNCATE audits"},
		{first.ID.String(), "UPDATE audits SET actor_name = 'x'"},
		{first.ID.String(), "DELETE FROM audits"},
		{first.ID.String(), "TRUNCATE audits"},
	} {
		err := attempt(check.prune, check.statement)

		if err == nil || !strings.Contains(err.Error(), "audit records cannot be changed") {
			t.Errorf("%q with prune %q returned %v", check.statement, check.prune, err)
		}
	}

	if count(t, control, "SELECT count(*) FROM audits") != total {
		t.Fatal("a rejected statement removed records")
	}

	if err := attempt(first.ID.String(), "DELETE FROM audits WHERE workspace_id = $1", first.ID); err != nil {
		t.Fatal(err)
	}

	if count(t, control, "SELECT count(*) FROM audits WHERE workspace_id = $1", first.ID) != 0 {
		t.Error("the pruner could not delete its workspace's records")
	}

	if count(t, control, "SELECT count(*) FROM audits WHERE workspace_id = $1", second.ID) == 0 {
		t.Error("the pruner deleted another workspace's records")
	}

	if _, err := control.Pool.Exec(t.Context(), "DELETE FROM audits"); err == nil {
		t.Error("the exception outlived its transaction")
	}
}

func TestRefusalsAreRecordedAndCoalesced(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	application := addScope(t, root, prefix, workspace.RootScopeID, "application", "app")
	member, memberID := addMember(t, control, root, prefix, "member")
	path := prefix + "/scopes/" + application.ID.String()

	succeed(t, root, 201, post, prefix+"/grants", grant(memberID, "user", "viewer", application.ID, nil))

	var group sync.WaitGroup

	for range 8 {
		group.Go(func() {
			if status := member.Send(t, patch, path, object{"name": "x"}).Status; status != 403 {
				t.Errorf("status %d, want 403", status)
			}
		})
	}

	group.Wait()

	denied := prefix + "/audit?outcome=denied&actorKind=user"
	page := read[generated.AuditPage](t, root, denied)

	if len(page.Items) != 1 {
		t.Fatalf("eight identical refusals made %d records", len(page.Items))
	}

	record := page.Items[0]

	if record.Action != "scope.updated" || record.Code == nil || *record.Code != "forbidden" ||
		record.Actor.ID == nil || *record.Actor.ID != memberID || record.ScopeID != application.ID ||
		record.ResourceID == nil || *record.ResourceID != application.ID ||
		record.Occurrences != 1 || record.RequestID == nil {
		t.Fatalf("unexpected record %+v", record)
	}

	if err := audit.Settle(t.Context(), control.Pool, time.Hour); err != nil {
		t.Fatal(err)
	}

	if items := read[generated.AuditPage](t, root, denied).Items; len(items) != 1 {
		t.Fatal("an open window was closed early")
	}

	if err := audit.Settle(t.Context(), control.Pool, 0); err != nil {
		t.Fatal(err)
	}

	items := read[generated.AuditPage](t, root, denied).Items

	if len(items) != 2 || items[0].Occurrences != 7 || items[0].RepeatsID == nil || *items[0].RepeatsID != record.ID {
		t.Fatalf("unexpected total %+v", items)
	}

	// The window closed, so the next refusal is recorded in full again.
	refuse(t, member, "forbidden", patch, path, object{"name": "x"})

	if items := read[generated.AuditPage](t, root, denied).Items; len(items) != 3 {
		t.Fatalf("%d records after a new window", len(items))
	}

	succeed(t, root, 201, post, prefix+"/environments", object{"slug": "live", "name": "Live"})
	refuse(t, root, "slug_taken", post, prefix+"/environments", object{"slug": "live", "name": "Live"})

	failed := read[generated.AuditPage](t, root, prefix+"/audit?outcome=failed").Items

	if len(failed) != 1 || failed[0].Action != "environment.created" || *failed[0].Code != "slug_taken" {
		t.Fatalf("unexpected failures %+v", failed)
	}

	if count(t, control, "SELECT count(*) FROM events WHERE type = 'environment.created'") != 1 {
		t.Error("a refused change published an event")
	}
}

func TestOneSourceCannotFloodTheAuditLog(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	_, prefix := controltest.Tenant(t, root, "main")

	for range 60 {
		refuse(t, root, "not_found", patch, prefix+"/scopes/"+uuid.NewString(), object{"name": "x"})
	}

	if total := count(t, control, "SELECT count(*) FROM audits WHERE action = 'scope.updated'"); total != 50 {
		t.Errorf("%d separate refusals, want 50", total)
	}

	if count(t, control, "SELECT r.occurrences FROM audit_repeats r JOIN audits a ON a.id = r.audit_id "+
		"WHERE a.action = 'refusals.combined'") != 9 {
		t.Error("the remaining refusals were not combined")
	}
}

func TestRejectedCredentialsAreRecorded(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	_, prefix := controltest.Tenant(t, root, "main")
	created := create[generated.TokenCreated](t, root, prefix+"/tokens", object{"name": "ci"})
	person := read[generated.Principal](t, root, "/me").ID
	bearer := control.Bearer(created.Value)

	if me := read[generated.Principal](t, bearer, "/me"); me.OwnerID == nil || *me.OwnerID != person {
		t.Fatalf("the token has owner %v", me.OwnerID)
	}

	if created.Token.OwnerID != person || created.Token.OwnerName != "Root" {
		t.Fatalf("unexpected token %+v", created.Token)
	}

	succeed(t, root, 204, remove, prefix+"/tokens/"+created.Token.ID.String(), nil)
	refuse(t, bearer, "unauthenticated", get, prefix, nil)

	items := read[generated.AuditPage](t, root, prefix+"/audit?action=credential.rejected").Items

	if len(items) != 1 || *items[0].Code != "credential_revoked" || items[0].Outcome != generated.AuditOutcomeDenied ||
		items[0].Actor.Kind != generated.ActorKindToken || *items[0].Actor.ID != created.Token.ID ||
		items[0].Owner == nil || *items[0].Owner.ID != person {
		t.Fatalf("unexpected records %+v", items)
	}

	// Following a person includes what their tokens did.
	followed := read[generated.AuditPage](t, root, prefix+"/audit?principalId="+person.String()).Items

	if len(followed) == 0 || followed[0].Action != "credential.rejected" {
		t.Fatalf("unexpected records %+v", followed)
	}

	wrong := object{"email": "root@example.com", "password": "not the password"}
	absent := object{"email": "typed-secret@example.com", "password": "not the password"}

	refuse(t, control.Anonymous(), "credentials_rejected", post, "/sessions", wrong)
	refuse(t, control.Anonymous(), "credentials_rejected", post, "/sessions", absent)
	refuse(t, control.Bearer("vtr_invented"), "unauthenticated", get, "/me", nil)
	refuse(t, control.Anonymous(), "unauthenticated", get, "/me", nil)

	const signIn = `SELECT count(*) FROM audits WHERE action = 'session.created' AND outcome = 'denied'
		AND actor_kind = 'unknown' AND details ? 'address'`

	if total := count(t, control, signIn); total != 2 {
		t.Errorf("%d failed sign-ins, want 2", total)
	}

	if count(t, control, signIn+" AND resource_id = $1", person) != 1 {
		t.Error("the targeted account was not recorded")
	}

	if count(t, control, "SELECT count(*) FROM audits WHERE action = 'credential.rejected'") != 2 {
		t.Error("expected one record for the revoked token and one for the invented one")
	}

	const leaked = `SELECT count(*) FROM audits a
		WHERE a::text LIKE '%typed-secret%' OR a::text LIKE '%vtr_%' OR a::text LIKE '%not the password%'`

	if count(t, control, leaked) != 0 {
		t.Error("a record contains what the caller typed")
	}
}

func TestAuditorsReadWithoutChanging(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	group := addScope(t, root, prefix, workspace.RootScopeID, "group", "group")
	application := addScope(t, root, prefix, group.ID, "application", "app")
	other := addScope(t, root, prefix, workspace.RootScopeID, "application", "other")
	auditor, auditorID := addMember(t, control, root, prefix, "auditor")

	succeed(t, root, 201, post, prefix+"/grants", grant(auditorID, "user", "auditor", group.ID, nil))

	seen := map[uuid.UUID]bool{}

	for _, record := range read[generated.AuditPage](t, auditor, prefix+"/audit").Items {
		seen[record.ScopeID] = true
	}

	if len(seen) != 2 || !seen[group.ID] || !seen[application.ID] {
		t.Fatalf("the auditor sees scopes %v", seen)
	}

	succeed(t, auditor, 200, get, prefix+"/scopes/"+application.ID.String(), nil)
	refuse(t, auditor, "forbidden", patch, prefix+"/scopes/"+application.ID.String(), object{"name": "x"})
	refuse(t, auditor, "not_found", patch, prefix+"/scopes/"+other.ID.String(), object{"name": "x"})

	if held := access.Permissions("auditor"); len(held) != 2 {
		t.Fatalf("an auditor holds %v", held)
	}

	// Roles combine instead of the larger one winning.
	succeed(t, root, 201, post, prefix+"/grants", grant(auditorID, "user", "viewer", application.ID, nil))

	ctx := access.Attach(t.Context(), access.Principal{Kind: access.KindUser, ID: auditorID})

	for _, permission := range []access.Permission{access.AuditRead, access.InstanceRead} {
		request := access.Request{Workspace: workspace.ID, Permission: permission, Scope: application.ID}

		if err := access.Require(ctx, control.Pool, request); err != nil {
			t.Errorf("%s: %v", permission, err)
		}
	}
}

func TestAuditFilters(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	group := addScope(t, root, prefix, workspace.RootScopeID, "group", "group")
	application := addScope(t, root, prefix, group.ID, "application", "app")
	environment := addEnvironment(t, root, prefix, "live")
	reporter := uuid.New()
	release := uuid.New()
	operation := uuid.New()
	ctx := access.Attach(t.Context(), access.Unknown)

	err := database.Transact(ctx, control.Pool, func(tx pgx.Tx) error {
		return audit.Write(ctx, tx, audit.Record{
			Workspace: workspace.ID, Action: "drift.detected", Kind: "instance", Scope: application.ID,
			Environment: &environment.ID, Reporter: reporter, Revision: 7, Release: release, Operation: operation,
			Policies: []map[string]any{{"version": 3}},
		})
	})

	if err != nil {
		t.Fatal(err)
	}

	drift := read[generated.AuditPage](t, root, prefix+"/audit?actorKind=unknown").Items

	if len(drift) != 1 || drift[0].Actor.ID != nil || *drift[0].ReporterID != reporter || *drift[0].Revision != 7 ||
		*drift[0].ReleaseID != release || *drift[0].OperationID != operation || len(*drift[0].Policies) != 1 {
		t.Fatalf("unexpected records %+v", drift)
	}

	added := read[generated.AuditPage](t, root, prefix+"/audit?resourceId="+application.ID.String()).Items[0]
	past := url.QueryEscape(time.Now().Add(-time.Hour).Format(time.RFC3339))
	future := url.QueryEscape(time.Now().Add(time.Hour).Format(time.RFC3339))
	all := len(read[generated.AuditPage](t, root, prefix+"/audit").Items)

	for query, want := range map[string]int{
		"scopeId=" + group.ID.String():                            3,
		"scopeId=" + application.ID.String():                      2,
		"environmentId=" + environment.ID.String():                2,
		"requestId=" + *added.RequestID:                           1,
		"action=scope.created":                                    2,
		"action=scope.created&scopeId=" + application.ID.String(): 1,
		"outcome=denied":                                          0,
		"from=" + past:                                            all,
		"to=" + past:                                              0,
		"from=" + future:                                          0,
		"to=" + future:                                            all,
	} {
		if got := len(read[generated.AuditPage](t, root, prefix+"/audit?"+query).Items); got != want {
			t.Errorf("%s returned %d records, want %d", query, got, want)
		}
	}
}
