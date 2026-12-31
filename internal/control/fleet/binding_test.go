package fleet_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

func (machine *machine) renew(t *testing.T, operation string, attempt int) (int, []byte) {
	t.Helper()
	path := protocol.PathOperations + "/" + operation + "/renewals"
	return machine.send(t, http.MethodPost, path, protocol.Renewal{Attempt: attempt, Placement: 1})
}

func TestReissuedOperationKeepsItsBinding(t *testing.T) { // RC-GOV-16
	world := newGoverned(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	world.expire(t)
	main.scale(t, 1, 1)
	first := main.release(t, main.application, "first", mebibyte)
	main.deploy(t, first)
	old := agent.must(t)
	judged := world.gate.seen[len(world.gate.seen)-1]
	if old.AgentID != agent.id.String() || old.Release.ID != judged.Release.String() || old.Release.Digest != judged.Digest {
		t.Fatalf("issued %+v, but the gate judged %+v", old, judged)
	}
	world.clock.advance(protocol.LeaseDuration + time.Second)
	world.expire(t)
	agent.report(t)
	again := agent.must(t)
	if again.ID != old.ID || again.InstanceID != old.InstanceID || again.AgentID != old.AgentID ||
		again.Release.ID != old.Release.ID || again.Release.Digest != old.Release.Digest || again.Attempt != old.Attempt+1 {
		t.Fatalf("reissued %+v as %+v", old, again)
	}
	if status, content := agent.renew(t, old.ID, old.Attempt); status != 409 || codeOf(t, content) != "lease_lost" {
		t.Fatalf("old renewal: %d %s", status, content)
	}
	status, content := agent.result(t, old, protocol.Result{Status: protocol.StatusSucceeded})
	if status != 409 || codeOf(t, content) != "lease_lost" {
		t.Fatalf("old result: %d %s", status, content)
	}
	if status, _ := agent.renew(t, again.ID, again.Attempt); status != 200 {
		t.Fatalf("current renewal: %d", status)
	}
}

func TestOperationsBelongToOneAgentAndInstance(t *testing.T) { // RC-GOV-16
	world := newWorld(t)
	main := world.main
	agents := []*machine{main.enrol(t, "one", 100*mebibyte), main.enrol(t, "two", 100*mebibyte)}
	main.scale(t, 1, 1)
	main.deploy(t, main.release(t, main.application, "first", mebibyte))
	second := main.scope(t, "second")
	main.target(t, second, object{"replicas": 1})
	call[generated.Deployment](t, main, 201, http.MethodPost, "/deployments",
		object{"releaseId": main.release(t, second, "second", mebibyte)})
	held := []*protocol.Operation{agents[0].must(t), agents[1].must(t)}
	for index, agent := range agents {
		foreign := held[1-index]
		if status, _ := agent.renew(t, foreign.ID, foreign.Attempt); status != 404 {
			t.Fatalf("another agent renewed: %d", status)
		}
		if status, _ := agent.result(t, foreign, protocol.Result{Status: protocol.StatusSucceeded}); status != 404 {
			t.Fatalf("another agent finished: %d", status)
		}
		path := protocol.PathBlobs + "/" + foreign.Release.Manifest.Files[0].Digest
		if status, _ := agent.send(t, http.MethodGet, path, nil); status != 404 {
			t.Fatalf("another agent read content: %d", status)
		}
		status, _ := agent.result(t, held[index], protocol.Result{
			Status:   protocol.StatusSucceeded,
			Instance: &protocol.Instance{ID: foreign.InstanceID, State: protocol.StateRunning, Ready: true},
		})
		if status != 400 {
			t.Fatalf("a result for another instance: %d", status)
		}
	}
	if count := query[int](t, world, "SELECT count(*) FROM operations WHERE state = 'leased'"); count != 2 {
		t.Fatalf("%d operations are still leased", count)
	}
}

func TestInstanceHasOneUnfinishedOperationIssued(t *testing.T) { // RC-GOV-16
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	world.expire(t)
	main.serving(t, 1, 1, agent)
	main.deploy(t, main.release(t, main.application, "second", mebibyte))
	instance := main.instances(t)[0].ID.String()
	restart := call[generated.Operation](t, main, 202, http.MethodPost, "/instances/"+instance+"/commands", object{"action": "restart"})
	update := agent.must(t)
	if update.Kind != protocol.KindDeploy || agent.claim(t) != nil {
		t.Fatal("a second operation was issued beside an unfinished one")
	}
	world.clock.advance(protocol.LeaseDuration + time.Second)
	world.expire(t)
	agent.report(t)
	again := agent.must(t)
	if again.ID != update.ID || agent.claim(t) != nil {
		t.Fatal("the later operation overtook a reissued one")
	}
	agent.succeed(t, again)
	if next := agent.must(t); next.ID != restart.ID.String() || next.Release != nil {
		t.Fatalf("unexpected operation %+v", next)
	}
}

func TestChangedReleaseIsNeverSent(t *testing.T) { // RC-GOV-16
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	first := main.serving(t, 1, 1, agent)
	other := main.release(t, main.application, "other", mebibyte)
	world.exec(t, `UPDATE releases r SET digest = o.digest, manifest = o.manifest FROM releases o
		WHERE r.id = $1 AND o.id = $2`, first, other)
	main.scale(t, 2, 1) // A new instance is bound to what was deployed, not to what the release says now.
	if operation := agent.claim(t); operation != nil {
		t.Fatalf("content that nobody judged was sent: %+v", operation)
	}
	if !strings.Contains(world.logs.content.String(), "no longer has the digest") {
		t.Fatal("the refusal was not logged")
	}
	if _, err := world.pool.Exec(t.Context(), `UPDATE operations SET release_id = $1
		WHERE deployment_id IS NOT NULL AND release_id = $2`, other, first); err == nil {
		t.Fatal("an operation was moved to a release its deployment was not started with")
	}
}

// slowVault runs a step while the secrets are being opened.
type slowVault struct{ during func() }

func (slow slowVault) Open(
	ctx context.Context, source database.Source, workspace uuid.UUID, references []release.Secret,
) (map[release.Secret]string, error) {
	slow.during()
	return vault{}.Open(ctx, source, workspace, references)
}

func TestSecretsReachOnlyTheCurrentAttempt(t *testing.T) { // RC-GOV-16
	for name, end := range map[string]func(*testing.T, *world, *machine){
		"expired": func(t *testing.T, world *world, _ *machine) {
			world.clock.advance(protocol.LeaseDuration + time.Second)
			world.expire(t)
		},
		"revoked": func(t *testing.T, world *world, agent *machine) {
			status, content := world.main.send(t, http.MethodDelete, "/agents/"+agent.id.String(), nil)
			if status >= 300 {
				t.Errorf("revoke: %d %s", status, content)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			world := newWorld(t)
			main := world.main
			agent := main.enrol(t, "one", 100*mebibyte)
			world.expire(t)
			main.scale(t, 1, 1)
			main.deploy(t, main.release(t, main.application, "first", mebibyte))
			calls := 0
			address := serveSlow(t, world, world.pool, func() {
				calls++
				if calls == 1 {
					end(t, world, agent)
				}
			})
			header := http.Header{"Authorization": {"Bearer " + agent.credential}, protocol.HeaderVersion: {strconv.Itoa(protocol.Version)}}
			status, content := transmit(t, http.MethodPost, address+protocol.PathClaims, protocol.Claim{}, header)
			if name == "revoked" && (status == 200 || strings.Contains(string(content), secretValue)) {
				t.Fatalf("a revoked agent received work: %d", status)
			}
			if name == "expired" && (status != 200 || !strings.Contains(string(content), `"attempt":2`)) {
				t.Fatalf("the ended attempt was sent: %d", status)
			}
		})
	}
}

func newServer(t *testing.T, handler http.Handler) string {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server.URL
}

func serveSlow(t *testing.T, world *world, pool *pgxpool.Pool, during func()) string {
	t.Helper()
	handler := fleet.NewHandler(pool, fleet.Options{
		Loader: load, Reader: configuration.ReadBlob, Vault: slowVault{during}, Clock: world.clock.read,
		Refuse: audit.NewJournal(pool, slog.Default()).Refuse,
	})
	return newServer(t, handler.Gateway())
}
