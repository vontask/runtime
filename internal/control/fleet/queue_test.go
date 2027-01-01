package fleet_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/credential"
	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

func TestConcurrentClaimsNeverShareWork(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.serving(t, 6, 6, agent)
	for _, instance := range main.instances(t) {
		for range 2 {
			path := "/instances/" + instance.ID.String() + "/commands"
			call[generated.Operation](t, main, 202, http.MethodPost, path, object{"action": "restart"})
		}
	}
	main.deploy(t, main.release(t, main.application, "second", mebibyte))
	var mutex sync.Mutex
	var group sync.WaitGroup
	claimed, busy := map[string]bool{}, map[string]bool{}
	for range 16 {
		group.Go(func() {
			status, content := agent.send(t, http.MethodPost, protocol.PathClaims, protocol.Claim{})
			if status == 204 {
				return
			}
			var operation protocol.Operation
			if err := json.Unmarshal(content, &operation); err != nil || status != 200 {
				t.Errorf("claim: %d %s", status, content)
				return
			}
			mutex.Lock()
			defer mutex.Unlock()
			if claimed[operation.ID] || busy[operation.InstanceID] {
				t.Errorf("operation %s was issued twice or beside another", operation.ID)
			}
			claimed[operation.ID], busy[operation.InstanceID] = true, true
		})
	}
	group.Wait()
	if len(claimed) != 6 {
		t.Fatalf("%d operations were claimed for 6 instances", len(claimed))
	}
}

func TestExpiredLeaseIsReissuedAndFencesTheOldAttempt(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	world.expire(t)
	main.scale(t, 1, 1)
	main.deploy(t, main.release(t, main.application, "first", mebibyte))
	first := agent.must(t)
	world.clock.advance(protocol.LeaseDuration + time.Second)
	world.expire(t)
	agent.report(t)
	second := agent.must(t)
	if second.ID != first.ID || second.Attempt != 2 {
		t.Fatalf("unexpected attempt %+v", second)
	}
	if status, content := agent.result(t, first, protocol.Result{Status: protocol.StatusSucceeded}); status != 409 || codeOf(t, content) != "lease_lost" {
		t.Fatalf("late result: %d %s", status, content)
	}
	agent.succeed(t, second)
	agent.succeed(t, second)
	found := call[generated.Operation](t, main, 200, http.MethodGet, "/operations/"+first.ID, nil)
	if found.State != generated.OperationStateSucceeded || len(*found.Attempts) != 2 ||
		(*found.Attempts)[0].State != generated.OperationAttemptStateExpired {
		t.Fatalf("unexpected operation %+v", found)
	}
	if count := query[int](t, world, "SELECT count(*) FROM audits WHERE action = 'operation.finished'"); count != 1 {
		t.Fatalf("%d outcomes were recorded", count)
	}
}

func TestAttemptsRunOut(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	world.expire(t)
	main.scale(t, 1, 1)
	deployment := main.deploy(t, main.release(t, main.application, "first", mebibyte))
	for range 5 {
		agent.report(t)
		agent.must(t)
		world.clock.advance(protocol.LeaseDuration + time.Second)
		world.expire(t)
	}
	main.expect(t, deployment.ID, generated.DeploymentStateFailed)
	page := call[generated.OperationPage](t, main, 200, http.MethodGet, "/operations?state=failed", nil)
	if len(page.Items) != 1 || text(page.Items[0].Code) != "attempts_exhausted" {
		t.Fatalf("unexpected operations %+v", page.Items)
	}
}

func TestLeasesSurviveAControlPlaneRestart(t *testing.T) { // RC-GOV-14
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	world.expire(t)
	main.scale(t, 1, 1)
	main.deploy(t, main.release(t, main.application, "first", mebibyte))
	held := agent.must(t)
	world.clock.advance(10 * time.Minute)
	restarted := []*fleet.Handler{newHandler(world, world.pool, nil), newHandler(world, world.pool, nil)}
	sweep := func(ctx context.Context) {
		t.Helper()
		for _, handler := range restarted {
			if err := handler.ExpireLeases(ctx); err != nil && ctx.Err() == nil {
				t.Fatal(err)
			}
		}
	}
	state := func() string { return query[string](t, world, "SELECT state FROM operations") }
	sweep(t.Context())
	world.clock.advance(protocol.LeaseDuration - time.Second)
	sweep(t.Context())
	if state() != "leased" {
		t.Fatal("a lease was reissued before its agent could renew it")
	}
	// An outage starts the wait again.
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	sweep(gone)
	world.clock.advance(2 * time.Second)
	sweep(t.Context())
	if state() != "leased" {
		t.Fatal("a database outage did not restart the wait")
	}
	status, _ := agent.send(t, http.MethodPost, protocol.PathOperations+"/"+held.ID+"/renewals", protocol.Renewal{Attempt: 1, Placement: 1})
	if status != 200 {
		t.Fatalf("renewal: %d", status)
	}
	world.clock.advance(protocol.LeaseDuration + time.Second)
	sweep(t.Context())
	if state() != "queued" {
		t.Fatal("an abandoned lease was never reissued")
	}
}

func TestEventsAreStoredOnce(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.scale(t, 1, 1)
	main.deploy(t, main.release(t, main.application, "first", mebibyte))
	operation := agent.must(t)
	event := func(sequence int) protocol.Event {
		return protocol.Event{Sequence: sequence, Stage: "prepare", Message: "step", At: time.Now()}
	}
	path := protocol.PathOperations + "/" + operation.ID + "/renewals"
	agent.send(t, http.MethodPost, path, protocol.Renewal{Attempt: 1, Placement: 1, Events: []protocol.Event{event(1)}})
	agent.send(t, http.MethodPost, path, protocol.Renewal{Attempt: 1, Placement: 1, Events: []protocol.Event{event(1), event(2)}})
	found := call[generated.Operation](t, main, 200, http.MethodGet, "/operations/"+operation.ID, nil)
	if len(*found.Events) != 2 {
		t.Fatalf("%d events were stored", len(*found.Events))
	}
	for _, stored := range *found.Events {
		if stored.Procedure != nil {
			t.Fatalf("a plain event carries procedure metadata: %+v", stored.Procedure)
		}
	}
	if found.TakenVolumes != nil {
		t.Fatalf("a plain operation carries taken volumes: %+v", found.TakenVolumes)
	}
	listed := call[generated.OperationPage](t, main, 200, http.MethodGet, "/operations", nil)
	if len(listed.Items) != 1 || listed.Items[0].TakenVolumes != nil {
		t.Fatalf("listed operation = %+v", listed.Items)
	}
}

func TestAgentRestartKeepsItsIdentityAndIgnoresOldReports(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.serving(t, 1, 1, agent)
	restarted := *agent
	restarted.report(t)
	stale := *agent
	stale.sequence = 0
	stale.instances = nil
	stale.report(t)
	if instances := main.instances(t); instances[0].Observed.State != generated.InstanceStateRunning {
		t.Fatalf("an old report replaced a newer one: %s", instances[0].Observed.State)
	}
	if restarted.claim(t) != nil {
		t.Fatal("a restarted agent received work that was already done")
	}
}

func TestLongPollWakesForWork(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.scale(t, 1, 1)
	release := main.release(t, main.application, "first", mebibyte)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		world.handler.RunLoops(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()
	blocker, err := world.pool.Begin(t.Context())

	if err != nil {
		t.Fatal(err)
	}

	defer func() {
		_ = blocker.Rollback(context.Background())
	}()

	if _, err := blocker.Exec(t.Context(), "LOCK TABLE operations IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}

	received := make(chan time.Duration, 1)
	began := time.Now()
	go func() {
		status, content := agent.send(t, http.MethodPost, protocol.PathClaims, protocol.Claim{WaitSeconds: 20})
		if status != 200 {
			t.Errorf("claim: %d %s", status, content)
		}
		received <- time.Since(began)
	}()
	const blockedClaim = `
		SELECT count(*) FROM pg_stat_activity
		WHERE datname = current_database() AND wait_event_type = 'Lock'
			AND query LIKE '%FROM operations o JOIN agents a%'`
	waitFor := func(what string, done func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !done() {
			if time.Now().After(deadline) {
				t.Fatal("timed out waiting for " + what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitFor("the claim request to reach the database", func() bool {
		return query[int](t, world, blockedClaim) > 0
	})
	if err := blocker.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitFor("the claim request to release its connection while waiting", func() bool {
		return query[int](t, world, blockedClaim) == 0 && world.pool.Stat().AcquiredConns() <= 1
	})
	select {
	case waited := <-received:
		t.Fatalf("the long poll returned after %s before work existed", waited)
	default:
	}
	main.deploy(t, release)
	if waited := <-received; waited > 4*time.Second {
		t.Fatalf("the agent waited %s", waited)
	}
}

func TestConcurrentPlacementNeverOvercommits(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agents := []*machine{main.enrol(t, "one", 100*mebibyte), main.enrol(t, "two", 100*mebibyte)}
	var group sync.WaitGroup
	for index := range 8 {
		application := main.scope(t, "app-"+string(rune('a'+index)))
		release := main.release(t, application, uuid.NewString(), 30*mebibyte)
		main.target(t, application, object{"replicas": 2, "maxUnavailable": 2})
		group.Go(func() {
			status, content := main.send(t, http.MethodPost, "/deployments", object{"releaseId": release})
			if status != 201 {
				t.Errorf("deploy: %d %s", status, content)
			}
		})
	}
	for range 3 {
		other := newHandler(world, world.pool, nil)
		group.Go(func() {
			if err := other.ReconcileTargets(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	world.reconcile(t)
	for _, agent := range agents {
		used := query[int64](t, world, "SELECT coalesce(sum(reserved_memory_bytes), 0)::bigint FROM instances WHERE agent_id = $1", agent.id)
		if used != 90*mebibyte {
			t.Fatalf("an agent with 100 MiB has %d MiB reserved", used/mebibyte)
		}
	}
}

func TestIdempotencyKeyRepeatsTheAnswer(t *testing.T) {
	world := newWorld(t)
	main := world.main
	main.scale(t, 1, 1)
	body := object{"releaseId": main.release(t, main.application, "first", mebibyte)}
	send := func() uuid.UUID {
		status, content := transmit(t, http.MethodPost, world.url+"/api/v1/workspaces/"+main.id.String()+"/deployments", body,
			http.Header{"Test-User": {main.user.String()}, "Idempotency-Key": {"same-key"}})
		var found generated.Deployment
		if err := json.Unmarshal(content, &found); err != nil || status != 201 {
			t.Fatalf("deploy: %d %s", status, content)
		}
		return found.ID
	}
	first, second := send(), send()
	if first != second {
		t.Fatal("a repeated request created another deployment")
	}
}

func TestIsolation(t *testing.T) {
	world := newWorld(t)
	main, other := world.main, world.tenant(t, "other")
	agent, neighbour := main.enrol(t, "one", 100*mebibyte), main.enrol(t, "two", 0)
	stranger := other.enrol(t, "stranger", 100*mebibyte)
	main.scale(t, 1, 1)
	release := main.release(t, main.application, "first", mebibyte)
	deployment := main.deploy(t, release)
	operation := agent.must(t)
	digest := operation.Release.Manifest.Files[0].Digest
	if status, content := agent.send(t, http.MethodGet, protocol.PathBlobs+"/"+digest, nil); status != 200 || string(content) != "content of first" {
		t.Fatalf("blob: %d", status)
	}
	for _, intruder := range []*machine{neighbour, stranger} {
		if status, _ := intruder.send(t, http.MethodGet, protocol.PathBlobs+"/"+digest, nil); status != 404 {
			t.Fatalf("another agent read a blob: %d", status)
		}
		if status, _ := intruder.result(t, operation, protocol.Result{Status: protocol.StatusFailed}); status != 404 {
			t.Fatalf("another agent ended an operation: %d", status)
		}
		intruder.instances[operation.InstanceID] = protocol.Instance{ID: operation.InstanceID, State: protocol.StateFailed}
		intruder.report(t)
		if intruder.claim(t) != nil {
			t.Fatal("another agent received work")
		}
	}
	instance := main.instances(t)[0]
	if instance.Observed.State != generated.InstanceStateUnknown {
		t.Fatalf("another agent reported an instance as %s", instance.Observed.State)
	}
	for _, path := range []string{
		"/deployments/" + deployment.ID.String(), "/operations/" + operation.ID, "/instances/" + instance.ID.String(),
		"/agents/" + agent.id.String(),
	} {
		other.refuse(t, "not_found", http.MethodGet, path, nil)
	}
	other.refuse(t, "not_found", http.MethodPost, "/deployments", object{"releaseId": release})
	if status, _ := transmit(t, http.MethodGet, world.url+"/api/v1/workspaces/"+main.id.String()+"/instances", nil,
		http.Header{"Test-User": {other.user.String()}}); status != 404 && status != 403 {
		t.Fatalf("a stranger listed instances: %d", status)
	}
}

func TestEnrolmentTokensWorkOnce(t *testing.T) {
	world := newWorld(t)
	main := world.main
	current := strconv.Itoa(protocol.Version)
	var identity protocol.Identity
	request := func(token, version, digest string) (int, string) {
		status, content := transmit(t, http.MethodPost, world.url+protocol.PathEnrol, protocol.Enrolment{Token: token, Name: "x", Credential: digest},
			http.Header{protocol.HeaderVersion: {version}})
		if status == 201 {
			if err := json.Unmarshal(content, &identity); err != nil {
				t.Fatal(err)
			}
			return status, ""
		}
		return status, codeOf(t, content)
	}
	enrol := func(token, version string) (int, string) {
		_, digest := credential.Generate(credential.PrefixAgent)
		return request(token, version, hex.EncodeToString(digest))
	}
	create := func() generated.EnrolmentCreated {
		return call[generated.EnrolmentCreated](t, main, 201, http.MethodPost, "/enrolments", object{"lifetimeMinutes": 5})
	}
	used, revoked, late := create(), create(), create()
	if _, code := enrol(used.Token, "99"); code != "protocol_unsupported" {
		t.Fatalf("code %s", code)
	}
	if status, _ := request(used.Token, current, "vta_plain"); status != 400 {
		t.Fatalf("a credential without a digest was accepted: %d", status)
	}
	_, digest := credential.Generate(credential.PrefixAgent)
	mine := hex.EncodeToString(digest)
	if status, code := request(used.Token, current, mine); status != 201 {
		t.Fatalf("a refused request spent the token: %s", code)
	}
	first := identity
	if status, code := request(late.Token, current, mine); status != 409 || code != "credential_used" {
		t.Fatalf("two agents share a credential: %d %s", status, code)
	}
	main.refuse(t, "enrolment_used", http.MethodDelete, "/enrolments/"+used.Enrolment.ID.String(), nil)
	call[any](t, main, 204, http.MethodDelete, "/enrolments/"+revoked.Enrolment.ID.String(), nil)
	world.clock.advance(6 * time.Minute)
	for _, token := range []string{used.Token, revoked.Token, late.Token, "nonsense"} {
		if status, code := enrol(token, current); status != 401 || code != "enrolment_invalid" {
			t.Fatalf("status %d, code %s", status, code)
		}
	}
	// The response may have been lost, so the agent that spent the token gets the same answer, even after expiry.
	if status, code := request(used.Token, current, mine); status != 201 || identity != first {
		t.Fatalf("the repeat got %d %s, %+v instead of %+v", status, code, identity, first)
	}
	if agents := query[int](t, world, "SELECT count(*) FROM agents"); agents != 1 {
		t.Fatalf("%d agents exist", agents)
	}
	call[any](t, main, 204, http.MethodDelete, "/agents/"+first.AgentID, nil)
	if status, _ := request(used.Token, current, mine); status != 401 {
		t.Fatalf("a revoked agent enrolled again: %d", status)
	}
	if stored := query[int](t, world, "SELECT count(*) FROM audits WHERE action = 'agent.enrolled' AND outcome = 'denied'"); stored != 1 {
		t.Fatalf("%d refusals were recorded", stored)
	}
}

// Requests that overlap because the first one seemed lost still create one agent.
func TestOverlappingEnrolmentsCreateOneAgent(t *testing.T) {
	world := newWorld(t)
	created := call[generated.EnrolmentCreated](t, world.main, 201, http.MethodPost, "/enrolments", object{})
	_, digest := credential.Generate(credential.PrefixAgent)
	statuses := make(chan int, 8)
	for range cap(statuses) {
		go func() {
			status, _ := transmit(t, http.MethodPost, world.url+protocol.PathEnrol,
				protocol.Enrolment{Token: created.Token, Credential: hex.EncodeToString(digest)}, http.Header{})
			statuses <- status
		}()
	}
	for range cap(statuses) {
		if status := <-statuses; status != 201 {
			t.Errorf("an overlapping request got %d", status)
		}
	}
	if agents := query[int](t, world, "SELECT count(*) FROM agents"); agents != 1 {
		t.Fatalf("%d agents exist", agents)
	}
}

// An instance placed again fences the agent that held it: its lease, its result, its queue, and its reports.
func TestNewerPlacementFencesTheOldAgent(t *testing.T) {
	world := newWorld(t)
	main := world.main
	old, next := main.enrol(t, "one", 100*mebibyte), main.enrol(t, "two", 100*mebibyte)
	next.labels = map[string]string{"spare": "yes"}
	main.scale(t, 1, 1)
	main.deploy(t, main.release(t, main.application, "first", mebibyte))
	operation := old.claim(t)
	if operation == nil {
		old, next = next, old
		operation = old.must(t)
	}
	if operation.Placement != 1 || operation.Ordinal != 0 || operation.Name == "" {
		t.Fatalf("operation = %+v", operation)
	}
	verdict := func(agent *machine) protocol.Verdict {
		t.Helper()
		agent.sequence++
		status, content := agent.send(t, http.MethodPost, protocol.PathReports, protocol.Report{
			Sequence: agent.sequence, Providers: agent.providers, Capacity: release.Resources{MemoryBytes: 1 << 30},
			Instances: []protocol.Instance{agent.instances[operation.InstanceID]},
		})
		var answer protocol.Verdict
		if err := json.Unmarshal(content, &answer); err != nil || status != 200 {
			t.Fatalf("report: %d %s", status, content)
		}
		return answer
	}
	old.succeed(t, operation)
	if answer := verdict(old); len(answer.Fenced) != 0 {
		t.Fatalf("the holder was fenced: %+v", answer)
	}
	call[any](t, main, 202, http.MethodPost, "/instances/"+operation.InstanceID+"/commands", object{"action": "restart"})
	restart := old.must(t)
	call[any](t, main, 202, http.MethodPost, "/instances/"+operation.InstanceID+"/commands", object{"action": "stop"})

	// Moving instances is later work, so the test does what placement would do.
	world.exec(t, "UPDATE instances SET agent_id = $1, placement = placement + 1", next.id)
	if status, content := old.renew(t, restart.ID, restart.Attempt); status != 409 || codeOf(t, content) != "lease_lost" {
		t.Fatalf("a fenced lease was renewed: %d %s", status, content)
	}
	status, content := old.result(t, restart, protocol.Result{Status: protocol.StatusSucceeded})
	if status != 409 || codeOf(t, content) != "lease_lost" {
		t.Fatalf("a fenced result was taken: %d %s", status, content)
	}
	if found := old.claim(t); found != nil {
		t.Fatalf("a fenced agent got work: %+v", found)
	}
	fence := protocol.Fence{InstanceID: operation.InstanceID, Placement: 2}
	if answer := verdict(old); !slices.Equal(answer.Fenced, []protocol.Fence{fence}) {
		t.Fatalf("verdict = %+v", answer)
	}
	if seen := query[int](t, world, "SELECT count(*) FROM instance_observations WHERE agent_id = $1 AND reported_at = $2", old.id, world.clock.now); seen > 1 {
		t.Fatal("a fenced report was stored")
	}

	// The same agent can hold a stale copy too. Neither its old generation nor a lost record counts.
	for _, stale := range []int64{0, 1} {
		next.instances[operation.InstanceID] = protocol.Instance{ID: operation.InstanceID, Placement: stale, State: protocol.StateRunning}
		if answer := verdict(next); !slices.Equal(answer.Fenced, []protocol.Fence{fence}) {
			t.Fatalf("placement %d: verdict = %+v", stale, answer)
		}
	}
	next.instances[operation.InstanceID] = protocol.Instance{ID: operation.InstanceID, Placement: 2, State: protocol.StateRunning}
	if answer := verdict(next); len(answer.Fenced) != 0 {
		t.Fatalf("the new holder was fenced: %+v", answer)
	}
	if holder := query[string](t, world, "SELECT agent_id::text FROM instance_observations"); holder != next.id.String() {
		t.Fatalf("the observation belongs to %s", holder)
	}

	// The abandoned attempt ends instead of returning to a queue that nobody may claim.
	world.expire(t)
	world.clock.advance(protocol.LeaseDuration + time.Second)
	world.expire(t)
	if code := query[string](t, world, "SELECT code FROM operations WHERE id = $1", restart.ID); code != "placement_superseded" {
		t.Fatalf("code = %s", code)
	}
}

func TestUnsupportedProtocolIsVisible(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 0)
	status, content := transmit(t, http.MethodPost, world.url+protocol.PathReports, protocol.Report{Sequence: 9}, http.Header{
		"Authorization": {"Bearer " + agent.credential}, protocol.HeaderVersion: {strconv.Itoa(protocol.Version + 1)},
	})
	if status != 400 || codeOf(t, content) != "protocol_unsupported" {
		t.Fatalf("report: %d %s", status, content)
	}
	if found := call[generated.Agent](t, main, 200, http.MethodGet, "/agents/"+agent.id.String(), nil); found.State != generated.AgentStateIncompatible {
		t.Fatalf("the agent is %s", found.State)
	}
}

func TestNothingLeaksSecretsOrProviderText(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.serving(t, 1, 1, agent)
	main.deploy(t, main.release(t, main.application, "second", mebibyte))
	agent.fail(t, agent.must(t), "provider said: "+secretValue, "provider text zebra")
	var seen strings.Builder
	for _, path := range []string{"/agents", "/targets", "/instances", "/operations", "/deployments", "/capacity", "/enrolments"} {
		_, content := main.send(t, http.MethodGet, path, nil)
		seen.Write(content)
	}
	page := call[generated.OperationPage](t, main, 200, http.MethodGet, "/operations?state=failed", nil)
	_, content := main.send(t, http.MethodGet, "/operations/"+page.Items[0].ID.String(), nil)
	seen.Write(content)
	for _, table := range []string{"audits", "events"} {
		stored := query[string](t, world, "SELECT coalesce(string_agg(x::text, ' '), '') FROM "+table+" x")
		if strings.Contains(stored, "zebra") {
			t.Fatalf("%s holds provider text", table)
		}
		seen.WriteString(stored)
	}
	seen.WriteString(world.logs.content.String())
	for _, secret := range []string{secretValue, agent.credential} {
		if strings.Contains(seen.String(), secret) {
			t.Fatal("a secret left the agent API")
		}
	}
}

func TestOutcomesNameWhoActedAndWhoAsked(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.serving(t, 1, 1, agent)
	for action, actor := range map[string]string{
		"target.updated": "user", "deployment.created": "user", "deployment.started": "user", "instance.created": "system",
		"instance.placed": "system", "operation.finished": "agent", "deployment.finished": "system", "agent.enrolled": "agent",
		"enrolment.created": "user",
	} {
		if kind := query[string](t, world, "SELECT actor_kind FROM audits WHERE action = $1 LIMIT 1", action); kind != actor {
			t.Errorf("%s was done by %s, want %s", action, kind, actor)
		}
	}
	requester := query[string](t, world, "SELECT details -> 'requestedBy' ->> 'name' FROM audits WHERE action = 'operation.finished'")
	if requester != "User main" {
		t.Fatalf("the operation was requested by %q", requester)
	}
	world.exec(t, "ALTER TABLE audits RENAME TO audits_gone")
	main.refuse(t, "audit_unavailable", http.MethodPut, "/applications/"+main.application.String()+"/targets/"+main.env.String(),
		object{"replicas": 2, "provider": "docker"})
	world.exec(t, "ALTER TABLE audits_gone RENAME TO audits")
	path := "/instances/" + main.instances(t)[0].ID.String() + "/commands"
	call[generated.Operation](t, main, 202, http.MethodPost, path, object{"action": "restart"})
	operation := agent.must(t)
	world.exec(t, "ALTER TABLE audits RENAME TO audits_gone")
	if status, _ := agent.result(t, operation, protocol.Result{Status: protocol.StatusSucceeded}); status != 503 {
		t.Fatalf("an unrecorded result was acknowledged with %d", status)
	}
	world.exec(t, "ALTER TABLE audits_gone RENAME TO audits")
	agent.succeed(t, operation)
}
