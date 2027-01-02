package workflows_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/databasetest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/workflows"
)

func createWorkflow(t *testing.T, server *testServer, tenant *tenant, body map[string]any) uuid.UUID {
	t.Helper()

	response := server.call(t, http.MethodPost, "/workspaces/"+tenant.workspace.String()+"/workflows", tenant.user, body)

	if response.status != http.StatusCreated {
		t.Fatalf("create workflow: status %d: %s", response.status, response.body)
	}

	var created struct {
		ID string `json:"id"`
	}

	if err := json.Unmarshal(response.body, &created); err != nil {
		t.Fatal(err)
	}

	id, err := uuid.Parse(created.ID)

	if err != nil {
		t.Fatal(err)
	}

	return id
}

func createRun(t *testing.T, server *testServer, tenant *tenant, workflow uuid.UUID, body any) uuid.UUID {
	t.Helper()

	response := server.call(
		t, http.MethodPost,
		"/workspaces/"+tenant.workspace.String()+"/workflows/"+workflow.String()+"/runs", tenant.user, body,
	)

	if response.status != http.StatusAccepted {
		t.Fatalf("create run: status %d: %s", response.status, response.body)
	}

	return runID(t, response)
}

func readRun(t *testing.T, server *testServer, tenant *tenant, run uuid.UUID) generated.WorkflowRun {
	t.Helper()

	response := server.call(
		t, http.MethodGet, "/workspaces/"+tenant.workspace.String()+"/workflow-runs/"+run.String(), tenant.user, nil,
	)

	if response.status != http.StatusOK {
		t.Fatalf("read run: status %d: %s", response.status, response.body)
	}

	var described generated.WorkflowRun

	if err := json.Unmarshal(response.body, &described); err != nil {
		t.Fatal(err)
	}

	return described
}

func seedRelease(t *testing.T, server *testServer, tenant *tenant, application uuid.UUID) uuid.UUID {
	t.Helper()

	const revision = `
		INSERT INTO revisions (id, workspace_id, number, message, origin, change_count, author_kind, author_name)
		VALUES (gen_random_uuid(), $1, 1, 'first', 'system', 0, 'system', 'Runtime')
		ON CONFLICT DO NOTHING`

	if _, err := server.pool.Exec(t.Context(), revision, tenant.workspace); err != nil {
		t.Fatal(err)
	}

	id := uuid.New()

	const release = `
		INSERT INTO releases (id, workspace_id, application_id, environment_id, revision, digest, manifest,
			file_count, author_kind, author_name)
		VALUES ($1, $2, $3, $4, 1, $5, decode('7b7d', 'hex'), 0, 'system', 'Runtime')`

	if _, err := server.pool.Exec(
		t.Context(), release, id, tenant.workspace, application, tenant.environment, strings.Repeat("a", 64),
	); err != nil {
		t.Fatal(err)
	}

	return id
}

func TestWorkflowRunSuccessDedupAndRecords(t *testing.T) {
	pool := databasetest.Open(t)
	tenant := seedTenant(t, pool)
	actions := newFakeActions()

	handler, _ := startHandler(t, pool, actions, nil)
	server := serveHTTP(t, pool, handler)
	release := seedRelease(t, server, tenant, tenant.appOne)

	workflow := createWorkflow(t, server, tenant, map[string]any{
		"scopeId": tenant.group,
		"name":    "nightly",
		"steps": []any{
			map[string]any{"kind": "power", "action": "start"},
			map[string]any{"kind": "command", "command": "say hello"},
			map[string]any{"kind": "backup", "label": "nightly"},
			map[string]any{"kind": "deploy", "releaseId": release},
			map[string]any{"kind": "wait", "seconds": 1, "timeoutSeconds": 1},
		},
		"targets": []any{
			map[string]any{"kind": "scope", "id": tenant.group},
			map[string]any{"kind": "scope", "id": tenant.appOne},
			map[string]any{"kind": "instance", "id": tenant.instances[0]},
		},
	})

	run := createRun(t, server, tenant, workflow, map[string]any{})
	waitRun(t, pool, run, "succeeded")

	described := readRun(t, server, tenant, run)

	if described.Total != 2 {
		t.Fatalf("total = %d, want 2 distinct instances", described.Total)
	}

	if described.Steps == nil || len(*described.Steps) != 5 {
		t.Fatalf("steps = %+v, want 5", described.Steps)
	}

	for _, step := range *described.Steps {
		if step.State != generated.WorkflowStepStateSucceeded {
			t.Errorf("step %d state = %s, want succeeded", step.Position, step.State)
		}
	}

	if described.Targets == nil || len(*described.Targets) != 2 {
		t.Fatalf("targets = %+v, want 2", described.Targets)
	}

	origins := map[uuid.UUID]int{}

	for _, target := range *described.Targets {
		origins[target.InstanceID] = len(target.Origins)
	}

	if origins[tenant.instances[0]] != 3 {
		t.Errorf("instance one origins = %d, want 3", origins[tenant.instances[0]])
	}

	if origins[tenant.instances[1]] != 2 {
		t.Errorf("instance two origins = %d, want 2", origins[tenant.instances[1]])
	}

	if described.Results == nil || len(*described.Results) != 10 {
		t.Fatalf("results = %d, want 10 (5 steps for 2 instances)", len(*described.Results))
	}

	deployments := map[uuid.UUID]bool{}

	for _, result := range *described.Results {
		if result.State != generated.WorkflowResultStateSucceeded {
			t.Errorf("result at %d for %s state = %s", result.Position, result.InstanceID, result.State)
		}

		switch result.Position {
		case 0:
			if result.OperationID == nil {
				t.Errorf("power result has no operation ID")
			}
		case 2:
			if result.BackupID == nil {
				t.Errorf("backup result has no backup ID")
			}
		case 3:
			if result.DeploymentID == nil {
				t.Errorf("deploy result has no deployment ID")
			} else {
				deployments[*result.DeploymentID] = true
			}
		}
	}

	if len(deployments) != 1 {
		t.Errorf("deployment results reference %d deployments, want 1 shared by both instances", len(deployments))
	}

	if len(actions.commands) != 2 {
		t.Errorf("commands sent = %d, want 2", len(actions.commands))
	}

	for _, command := range actions.commands {
		if command.Line != "say hello" {
			t.Errorf("command line = %q", command.Line)
		}
	}

	var created, started, completed, successful int

	err := pool.QueryRow(t.Context(), `
		SELECT
			count(*) FILTER (WHERE action = 'workflow.created'),
			count(*) FILTER (WHERE action = 'workflow.run.started'),
			count(*) FILTER (WHERE action = 'workflow.run.completed'),
			count(*) FILTER (WHERE action = 'workflow.run.completed' AND outcome = 'succeeded')
		FROM audits WHERE workspace_id = $1`, tenant.workspace,
	).Scan(&created, &started, &completed, &successful)

	if err != nil {
		t.Fatal(err)
	}

	if created != 1 || started != 1 || completed != 1 || successful != 1 {
		t.Errorf("audit counts created=%d started=%d completed=%d successful=%d", created, started, completed, successful)
	}

	var leaked int

	_ = pool.QueryRow(t.Context(), `
		SELECT count(*) FROM audits WHERE workspace_id = $1 AND details::text LIKE '%say hello%'`, tenant.workspace,
	).Scan(&leaked)

	if leaked != 0 {
		t.Errorf("the audit log contains the command text")
	}
}

func TestWorkflowRetriesAndTimeout(t *testing.T) {
	t.Run("retry succeeds on the next attempt", func(t *testing.T) {
		pool := databasetest.Open(t)
		tenant := seedTenant(t, pool)
		actions := newFakeActions()
		actions.powerHook = func(ctx context.Context, request workflows.PowerRequest, work *fakeWork) (workflows.Work, error) {
			if strings.HasSuffix(request.Key, ":1") {
				work.complete(errors.New("first attempt failed"))
			} else {
				work.complete(nil)
			}

			return work, nil
		}

		handler, _ := startHandler(t, pool, actions, nil)
		server := serveHTTP(t, pool, handler)
		workflow := createWorkflow(t, server, tenant, map[string]any{
			"scopeId": tenant.appTwo, "name": "retry",
			"steps":   []any{map[string]any{"kind": "power", "action": "start", "retries": 1, "timeoutSeconds": 5}},
			"targets": []any{map[string]any{"kind": "scope", "id": tenant.appTwo}},
		})

		run := createRun(t, server, tenant, workflow, map[string]any{})
		waitRun(t, pool, run, "succeeded")

		described := readRun(t, server, tenant, run)

		if (*described.Results)[0].Attempt != 2 {
			t.Errorf("attempt = %d, want 2", (*described.Results)[0].Attempt)
		}

		if len(actions.keys("power")) != 2 {
			t.Errorf("power keys = %v, want 2 attempts", actions.keys("power"))
		}
	})

	t.Run("timeout is retried and then succeeds", func(t *testing.T) {
		pool := databasetest.Open(t)
		tenant := seedTenant(t, pool)
		actions := newFakeActions()
		actions.powerHook = func(ctx context.Context, request workflows.PowerRequest, work *fakeWork) (workflows.Work, error) {
			if strings.HasSuffix(request.Key, ":2") {
				work.complete(nil)
			}

			return work, nil
		}

		handler, _ := startHandler(t, pool, actions, nil)
		server := serveHTTP(t, pool, handler)
		workflow := createWorkflow(t, server, tenant, map[string]any{
			"scopeId": tenant.appTwo, "name": "timeout",
			"steps":   []any{map[string]any{"kind": "power", "action": "start", "retries": 1, "timeoutSeconds": 1}},
			"targets": []any{map[string]any{"kind": "scope", "id": tenant.appTwo}},
		})

		started := time.Now()
		run := createRun(t, server, tenant, workflow, map[string]any{})
		waitRun(t, pool, run, "succeeded")

		if time.Since(started) < 900*time.Millisecond {
			t.Errorf("run finished before the one-second timeout could elapse")
		}

		described := readRun(t, server, tenant, run)

		if (*described.Results)[0].Attempt != 2 {
			t.Errorf("attempt = %d, want 2 after timeout", (*described.Results)[0].Attempt)
		}
	})

	t.Run("a wait longer than its limit fails", func(t *testing.T) {
		pool := databasetest.Open(t)
		tenant := seedTenant(t, pool)
		handler, _ := startHandler(t, pool, newFakeActions(), nil)
		server := serveHTTP(t, pool, handler)
		workflow := createWorkflow(t, server, tenant, map[string]any{
			"scopeId": tenant.appTwo, "name": "long wait",
			"steps":   []any{map[string]any{"kind": "wait", "seconds": 60, "timeoutSeconds": 1}},
			"targets": []any{map[string]any{"kind": "scope", "id": tenant.appTwo}},
		})

		run := createRun(t, server, tenant, workflow, map[string]any{})
		waitRun(t, pool, run, "failed")

		result := (*readRun(t, server, tenant, run).Results)[0]

		if result.Code == nil || *result.Code != "timeout" {
			t.Errorf("code = %v, want timeout", result.Code)
		}
	})

	t.Run("cancel stops a running wait", func(t *testing.T) {
		pool := databasetest.Open(t)
		tenant := seedTenant(t, pool)
		actions := newFakeActions()
		actions.powerHook = func(ctx context.Context, request workflows.PowerRequest, work *fakeWork) (workflows.Work, error) {
			return work, nil
		}

		handler, _ := startHandler(t, pool, actions, nil)
		server := serveHTTP(t, pool, handler)
		workflow := createWorkflow(t, server, tenant, map[string]any{
			"scopeId": tenant.appTwo, "name": "cancel",
			"steps":   []any{map[string]any{"kind": "power", "action": "start", "timeoutSeconds": 30}},
			"targets": []any{map[string]any{"kind": "scope", "id": tenant.appTwo}},
		})

		run := createRun(t, server, tenant, workflow, map[string]any{})

		waitFor(t, 5*time.Second, func() bool {
			return len(actions.keys("power")) > 0
		}, "power action to start")

		var state string

		_ = pool.QueryRow(
			t.Context(), "SELECT state FROM workflow_instance_results WHERE run_id = $1", run,
		).Scan(&state)

		waitFor(t, 5*time.Second, func() bool {
			_ = pool.QueryRow(
				t.Context(), "SELECT state FROM workflow_instance_results WHERE run_id = $1", run,
			).Scan(&state)

			return state == "running"
		}, "step result to run")

		response := server.call(
			t, http.MethodPost,
			"/workspaces/"+tenant.workspace.String()+"/workflow-runs/"+run.String()+"/cancel", tenant.user, nil,
		)

		if response.status != http.StatusAccepted {
			t.Fatalf("cancel: status %d: %s", response.status, response.body)
		}

		waitRun(t, pool, run, "cancelled")

		described := readRun(t, server, tenant, run)

		if (*described.Results)[0].State != generated.WorkflowResultStateCancelled {
			t.Errorf("result state = %s, want cancelled", (*described.Results)[0].State)
		}
	})
}

func TestPermissionWithdrawnHalfwayRefusesNextStep(t *testing.T) {
	pool := databasetest.Open(t)
	tenant := seedTenant(t, pool)
	actions := newFakeActions()
	actions.powerHook = func(ctx context.Context, request workflows.PowerRequest, work *fakeWork) (workflows.Work, error) {
		return work, nil
	}

	handler, _ := startHandler(t, pool, actions, nil)
	server := serveHTTP(t, pool, handler)
	workflow := createWorkflow(t, server, tenant, map[string]any{
		"scopeId": tenant.appTwo, "name": "withdrawn",
		"steps": []any{
			map[string]any{"kind": "power", "action": "start", "timeoutSeconds": 30},
			map[string]any{"kind": "command", "command": "say still here"},
		},
		"targets": []any{map[string]any{"kind": "scope", "id": tenant.appTwo}},
	})

	run := createRun(t, server, tenant, workflow, map[string]any{})

	waitFor(t, 5*time.Second, func() bool {
		return len(actions.keys("power")) > 0
	}, "power action to start")

	if _, err := pool.Exec(
		t.Context(), "DELETE FROM grants WHERE workspace_id = $1 AND user_id = $2", tenant.workspace, tenant.user,
	); err != nil {
		t.Fatal(err)
	}

	actions.keys("power")
	work := actions.work("power", actions.keys("power")[0])

	work.complete(nil)
	waitRun(t, pool, run, "failed")

	// Restore a grant only so the test can inspect the recorded run.
	if _, err := pool.Exec(
		t.Context(),
		"INSERT INTO grants (id, workspace_id, user_id, role, scope_id) VALUES (gen_random_uuid(), $1, $2, 'admin', $3)",
		tenant.workspace, tenant.user, tenant.root,
	); err != nil {
		t.Fatal(err)
	}

	described := readRun(t, server, tenant, run)

	if (*described.Results)[0].State != generated.WorkflowResultStateSucceeded {
		t.Errorf("first step state = %s, want succeeded", (*described.Results)[0].State)
	}

	second := (*described.Results)[1]

	if second.State != generated.WorkflowResultStateRefused || second.Code == nil || *second.Code != "forbidden" {
		t.Errorf("second step result = %s code %v, want refused forbidden", second.State, second.Code)
	}

	if len(actions.commands) != 0 {
		t.Errorf("commands sent = %d, want 0 after permission loss", len(actions.commands))
	}
}

func TestRestartDuringRunResumesWithoutDuplicatingWork(t *testing.T) {
	pool := databasetest.Open(t)
	tenant := seedTenant(t, pool)
	actions := newFakeActions()
	actions.powerHook = func(ctx context.Context, request workflows.PowerRequest, work *fakeWork) (workflows.Work, error) {
		return work, nil
	}

	first, stopFirst := startHandler(t, pool, actions, func(options *workflows.Options) {
		options.ClaimDuration = 300 * time.Millisecond
	})
	server := serveHTTP(t, pool, first)
	workflow := createWorkflow(t, server, tenant, map[string]any{
		"scopeId": tenant.appTwo, "name": "restart",
		"steps":   []any{map[string]any{"kind": "power", "action": "start", "timeoutSeconds": 30}},
		"targets": []any{map[string]any{"kind": "scope", "id": tenant.appTwo}},
	})
	run := createRun(t, server, tenant, workflow, map[string]any{})

	waitFor(t, 5*time.Second, func() bool {
		return len(actions.keys("power")) == 1
	}, "first server to start the action")

	stopFirst()

	second, _ := startHandler(t, pool, actions, func(options *workflows.Options) {
		options.ClaimDuration = 300 * time.Millisecond
	})
	_ = second

	waitFor(t, 5*time.Second, func() bool {
		var attempt int64

		_ = pool.QueryRow(t.Context(), "SELECT attempt FROM workflow_runs WHERE id = $1", run).Scan(&attempt)

		return attempt >= 2
	}, "second server to claim the run")

	keys := actions.keys("power")
	work := actions.work("power", keys[0])

	work.complete(nil)
	waitRun(t, pool, run, "succeeded")

	if len(actions.keys("power")) != 1 {
		t.Errorf("distinct power actions = %v, want 1 key reused after restart", actions.keys("power"))
	}

	described := readRun(t, server, tenant, run)

	if (*described.Results)[0].State != generated.WorkflowResultStateSucceeded {
		t.Errorf("result state = %s, want succeeded", (*described.Results)[0].State)
	}
}

func TestRestartNeverRepeatsAnUnconfirmedCommand(t *testing.T) {
	pool := databasetest.Open(t)
	tenant := seedTenant(t, pool)
	actions := newFakeActions()
	sent := make(chan struct{}, 4)
	actions.commandHook = func(ctx context.Context, _ workflows.CommandRequest) error {
		sent <- struct{}{}

		<-ctx.Done()

		return ctx.Err()
	}

	first, stopFirst := startHandler(t, pool, actions, func(options *workflows.Options) {
		options.ClaimDuration = 300 * time.Millisecond
	})
	server := serveHTTP(t, pool, first)
	workflow := createWorkflow(t, server, tenant, map[string]any{
		"scopeId": tenant.appTwo, "name": "restart",
		"steps":   []any{map[string]any{"kind": "command", "command": "give", "retries": 2, "timeoutSeconds": 30}},
		"targets": []any{map[string]any{"kind": "scope", "id": tenant.appTwo}},
	})
	run := createRun(t, server, tenant, workflow, map[string]any{})

	select {
	case <-sent:
	case <-time.After(5 * time.Second):
		t.Fatal("the first server never sent the command")
	}

	stopFirst()
	startHandler(t, pool, actions, func(options *workflows.Options) {
		options.ClaimDuration = 300 * time.Millisecond
	})

	waitRun(t, pool, run, "failed")

	if repeated := len(sent); repeated != 0 {
		t.Errorf("the command was sent %d more times after the restart", repeated)
	}

	result := (*readRun(t, server, tenant, run).Results)[0]

	if result.State != generated.WorkflowResultStateFailed || result.Code == nil || *result.Code != "command_unconfirmed" {
		t.Errorf("result = %s %v, want failed with command_unconfirmed", result.State, result.Code)
	}
}

func TestTwoServersExecuteRunWithoutDuplicates(t *testing.T) {
	pool := databasetest.Open(t)
	tenant := seedTenant(t, pool)
	actions := newFakeActions()

	first, _ := startHandler(t, pool, actions, nil)
	_, _ = startHandler(t, pool, actions, nil)
	server := serveHTTP(t, pool, first)
	workflow := createWorkflow(t, server, tenant, map[string]any{
		"scopeId": tenant.group, "name": "shared",
		"steps": []any{map[string]any{"kind": "power", "action": "restart"}},
		"targets": []any{
			map[string]any{"kind": "scope", "id": tenant.group},
			map[string]any{"kind": "scope", "id": tenant.appTwo},
		},
		"batchSize": 2,
	})

	run := createRun(t, server, tenant, workflow, map[string]any{})
	waitRun(t, pool, run, "succeeded")

	described := readRun(t, server, tenant, run)

	if described.Total != 3 {
		t.Fatalf("total = %d, want 3", described.Total)
	}

	if len(actions.keys("power")) != 3 {
		t.Errorf("power keys = %v, want exactly one per instance", actions.keys("power"))
	}

	references := map[uuid.UUID]bool{}

	for _, result := range *described.Results {
		if result.State != generated.WorkflowResultStateSucceeded {
			t.Errorf("result state = %s", result.State)
		}

		if result.OperationID == nil {
			t.Errorf("result has no operation ID")
		} else if references[*result.OperationID] {
			t.Errorf("two instances share operation %s", *result.OperationID)
		} else {
			references[*result.OperationID] = true
		}
	}
}

func TestPartialFailureFailureLimitAndRetry(t *testing.T) {
	pool := databasetest.Open(t)
	tenant := seedTenant(t, pool)
	actions := newFakeActions()
	actions.backupHook = func(ctx context.Context, request workflows.BackupRequest, work *fakeWork) (workflows.Work, error) {
		if request.Instance == tenant.instances[0] || request.Instance == tenant.instances[1] {
			work.complete(errors.New("disk full"))
		} else {
			work.complete(nil)
		}

		return work, nil
	}

	handler, _ := startHandler(t, pool, actions, nil)
	server := serveHTTP(t, pool, handler)
	workflow := createWorkflow(t, server, tenant, map[string]any{
		"scopeId": tenant.root, "name": "partial",
		"steps": []any{map[string]any{"kind": "backup", "label": "daily"}},
		"targets": []any{
			map[string]any{"kind": "scope", "id": tenant.group},
			map[string]any{"kind": "scope", "id": tenant.appTwo},
		},
		"batchSize": 1, "failureLimit": 2,
	})

	run := createRun(t, server, tenant, workflow, map[string]any{})
	waitRun(t, pool, run, "failed")

	described := readRun(t, server, tenant, run)

	if described.Code == nil || *described.Code != "failure_limit" {
		t.Fatalf("run code = %v, want failure_limit", described.Code)
	}

	states := map[uuid.UUID]generated.WorkflowResultState{}

	for _, result := range *described.Results {
		states[result.InstanceID] = result.State
	}

	if states[tenant.instances[0]] != generated.WorkflowResultStateFailed ||
		states[tenant.instances[1]] != generated.WorkflowResultStateFailed ||
		states[tenant.instances[2]] != generated.WorkflowResultStateSkipped {
		t.Errorf("result states = %v, want two failed and the third skipped by the failure limit", states)
	}

	actions.mutex.Lock()
	actions.backupHook = nil
	actions.mutex.Unlock()

	retried := server.call(
		t, http.MethodPost,
		"/workspaces/"+tenant.workspace.String()+"/workflow-runs/"+run.String()+"/retry", tenant.user, map[string]any{},
	)

	if retried.status != http.StatusAccepted {
		t.Fatalf("retry: status %d: %s", retried.status, retried.body)
	}

	retryID := runID(t, retried)
	waitRun(t, pool, retryID, "succeeded")

	retriedRun := readRun(t, server, tenant, retryID)

	if retriedRun.Total != 2 {
		t.Errorf("retried total = %d, want 2 failed instances", retriedRun.Total)
	}

	if retriedRun.Trigger != generated.WorkflowTriggerRetry || retriedRun.RetryOf == nil || *retriedRun.RetryOf != run {
		t.Errorf("retried trigger = %s retryOf = %v", retriedRun.Trigger, retriedRun.RetryOf)
	}

	for _, target := range *retriedRun.Targets {
		if target.InstanceID == tenant.instances[2] {
			t.Errorf("retry targeted the instance that was skipped, not failed")
		}
	}
}

func TestScheduledRunsOverlapAndMissedRules(t *testing.T) {
	pool := databasetest.Open(t)
	tenant := seedTenant(t, pool)
	actions := newFakeActions()
	actions.powerHook = func(ctx context.Context, request workflows.PowerRequest, work *fakeWork) (workflows.Work, error) {
		return work, nil
	}

	var clock atomic.Int64
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock.Store(base.UnixNano())
	setClock := func(at time.Time) { clock.Store(at.UnixNano()) }
	now := func() time.Time { return time.Unix(0, clock.Load()).UTC() }

	handler, _ := startHandler(t, pool, actions, func(options *workflows.Options) {
		options.Now = now
		options.ScheduleGrace = 10 * time.Second
		options.PollInterval = 10 * time.Millisecond
	})
	server := serveHTTP(t, pool, handler)

	workflow := createWorkflow(t, server, tenant, map[string]any{
		"scopeId": tenant.appTwo, "name": "scheduled",
		"steps":   []any{map[string]any{"kind": "power", "action": "start", "timeoutSeconds": 60}},
		"targets": []any{map[string]any{"kind": "scope", "id": tenant.appTwo}},
	})

	response := server.call(
		t, http.MethodPost,
		"/workspaces/"+tenant.workspace.String()+"/workflows/"+workflow.String()+"/schedules", tenant.user,
		map[string]any{"cron": "* * * * *", "timeZone": "UTC", "overlap": "skip", "missedRun": "skip"},
	)

	if response.status != http.StatusCreated {
		t.Fatalf("create schedule: status %d: %s", response.status, response.body)
	}

	var schedule generated.WorkflowSchedule

	if err := json.Unmarshal(response.body, &schedule); err != nil {
		t.Fatal(err)
	}

	// Next occurrence is 00:01:00. The schedule runs when noticed within the grace period.
	setClock(base.Add(time.Minute + 5*time.Second))

	waitFor(t, 5*time.Second, func() bool {
		var count int

		_ = pool.QueryRow(
			t.Context(), "SELECT count(*) FROM workflow_runs WHERE workflow_id = $1", workflow,
		).Scan(&count)

		return count == 1
	}, "first scheduled run")

	waitFor(t, 5*time.Second, func() bool {
		return len(actions.keys("power")) == 1
	}, "first scheduled run action")

	// The next occurrence at 00:02:00 arrives while the first run is active, so it is skipped.
	setClock(base.Add(2*time.Minute + 5*time.Second))

	waitFor(t, 5*time.Second, func() bool {
		var skipped int

		_ = pool.QueryRow(
			t.Context(), "SELECT count(*) FROM workflow_runs WHERE workflow_id = $1 AND state = 'skipped'", workflow,
		).Scan(&skipped)

		return skipped == 1
	}, "overlapping run to be skipped")

	if len(actions.keys("power")) != 1 {
		t.Errorf("power keys = %v, want still one run's work", actions.keys("power"))
	}

	// Complete the first run.
	key := actions.keys("power")[0]
	work := actions.work("power", key)

	work.complete(nil)

	// A missed occurrence with skip creates nothing and advances to the following occurrence.
	secondWorkflow := createWorkflow(t, server, tenant, map[string]any{
		"scopeId": tenant.appTwo, "name": "missed skip",
		"steps":   []any{map[string]any{"kind": "power", "action": "start", "timeoutSeconds": 60}},
		"targets": []any{map[string]any{"kind": "scope", "id": tenant.appTwo}},
	})

	missedAt := time.Date(2026, 1, 1, 3, 0, 0, 0, time.UTC)
	setClock(missedAt)

	created := server.call(
		t, http.MethodPost,
		"/workspaces/"+tenant.workspace.String()+"/workflows/"+secondWorkflow.String()+"/schedules", tenant.user,
		map[string]any{"cron": "0 * * * *", "timeZone": "UTC", "missedRun": "skip"},
	)

	if created.status != http.StatusCreated {
		t.Fatalf("create missed schedule: %d: %s", created.status, created.body)
	}

	var skipSchedule generated.WorkflowSchedule

	if err := json.Unmarshal(created.body, &skipSchedule); err != nil {
		t.Fatal(err)
	}

	// The server was away from 04:00 until 04:05, beyond the ten-second grace period.
	setClock(time.Date(2026, 1, 1, 4, 5, 0, 0, time.UTC))

	waitFor(t, 5*time.Second, func() bool {
		var next time.Time

		_ = pool.QueryRow(
			t.Context(), "SELECT next_run_at FROM workflow_schedules WHERE id = $1", skipSchedule.ID,
		).Scan(&next)

		return next.Equal(time.Date(2026, 1, 1, 5, 0, 0, 0, time.UTC))
	}, "missed schedule to advance")

	var missedRuns int

	_ = pool.QueryRow(
		t.Context(), "SELECT count(*) FROM workflow_runs WHERE workflow_id = $1", secondWorkflow,
	).Scan(&missedRuns)

	if missedRuns != 0 {
		t.Errorf("missed skip created %d runs, want 0", missedRuns)
	}

	// The same miss with run_once catches up once.
	thirdWorkflow := createWorkflow(t, server, tenant, map[string]any{
		"scopeId": tenant.appTwo, "name": "missed catch up",
		"steps":   []any{map[string]any{"kind": "power", "action": "start", "timeoutSeconds": 60}},
		"targets": []any{map[string]any{"kind": "scope", "id": tenant.appTwo}},
	})

	created = server.call(
		t, http.MethodPost,
		"/workspaces/"+tenant.workspace.String()+"/workflows/"+thirdWorkflow.String()+"/schedules", tenant.user,
		map[string]any{"cron": "0 * * * *", "timeZone": "UTC", "missedRun": "run_once"},
	)

	if created.status != http.StatusCreated {
		t.Fatalf("create catch-up schedule: %d: %s", created.status, created.body)
	}

	var catchSchedule generated.WorkflowSchedule

	if err := json.Unmarshal(created.body, &catchSchedule); err != nil {
		t.Fatal(err)
	}

	setClock(time.Date(2026, 1, 1, 6, 5, 0, 0, time.UTC))

	waitFor(t, 5*time.Second, func() bool {
		var next time.Time

		_ = pool.QueryRow(
			t.Context(), "SELECT next_run_at FROM workflow_schedules WHERE id = $1", catchSchedule.ID,
		).Scan(&next)

		return next.Equal(time.Date(2026, 1, 1, 7, 0, 0, 0, time.UTC))
	}, "catch-up schedule to advance")

	var caught int

	_ = pool.QueryRow(
		t.Context(), "SELECT count(*) FROM workflow_runs WHERE workflow_id = $1 AND state IN ('queued', 'running')",
		thirdWorkflow,
	).Scan(&caught)

	if caught != 1 {
		t.Errorf("missed run_once created %d active runs, want 1", caught)
	}

	// Preview lists the next occurrences from the current clock.
	preview := server.call(
		t, http.MethodGet,
		"/workspaces/"+tenant.workspace.String()+"/workflows/"+thirdWorkflow.String()+"/schedules", tenant.user, nil,
	)

	if preview.status != http.StatusOK {
		t.Fatalf("list schedules: %d", preview.status)
	}

	var page struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}

	if err := json.Unmarshal(preview.body, &page); err != nil {
		t.Fatal(err)
	}

	previewRuns := server.call(
		t, http.MethodGet,
		"/workspaces/"+tenant.workspace.String()+"/workflow-schedules/"+page.Items[0].ID+"/next-runs?count=3",
		tenant.user, nil,
	)

	if previewRuns.status != http.StatusOK {
		t.Fatalf("preview: %d: %s", previewRuns.status, previewRuns.body)
	}

	var next generated.WorkflowNextRuns

	if err := json.Unmarshal(previewRuns.body, &next); err != nil {
		t.Fatal(err)
	}

	if len(next.Items) != 3 {
		t.Errorf("preview items = %d, want 3", len(next.Items))
	}
}

func TestTenantIsolationAndValidation(t *testing.T) {
	pool := databasetest.Open(t)
	first := seedTenant(t, pool)
	second := seedTenant(t, pool)
	actions := newFakeActions()
	handler, _ := startHandler(t, pool, actions, nil)
	server := serveHTTP(t, pool, handler)

	workflow := createWorkflow(t, server, first, map[string]any{
		"scopeId": first.appTwo, "name": "private",
		"steps":   []any{map[string]any{"kind": "power", "action": "start"}},
		"targets": []any{map[string]any{"kind": "scope", "id": first.appTwo}},
	})

	run := createRun(t, server, first, workflow, map[string]any{})
	waitRun(t, pool, run, "succeeded")

	for _, path := range []string{
		"/workspaces/" + first.workspace.String() + "/workflows/" + workflow.String(),
		"/workspaces/" + first.workspace.String() + "/workflow-runs/" + run.String(),
		"/workspaces/" + first.workspace.String() + "/workflows",
		"/workspaces/" + first.workspace.String() + "/workflow-runs",
	} {
		response := server.call(t, http.MethodGet, path, second.user, nil)

		if response.status != http.StatusNotFound {
			t.Errorf("second tenant GET %s: status %d, want 404: %s", path, response.status, response.body)
		}
	}

	// A workspace cannot target another workspace's scope or instance.
	foreign := server.call(
		t, http.MethodPost, "/workspaces/"+second.workspace.String()+"/workflows", second.user,
		map[string]any{
			"scopeId": second.appTwo, "name": "foreign",
			"steps":   []any{map[string]any{"kind": "power", "action": "start"}},
			"targets": []any{map[string]any{"kind": "scope", "id": first.appTwo}},
		},
	)

	if foreign.status != http.StatusBadRequest {
		t.Errorf("foreign target: status %d, want 400: %s", foreign.status, foreign.body)
	}

	duplicateTargets := server.call(
		t, http.MethodPost, "/workspaces/"+first.workspace.String()+"/workflows", first.user,
		map[string]any{
			"scopeId": first.appTwo, "name": "duplicate",
			"steps": []any{map[string]any{"kind": "power", "action": "start"}},
			"targets": []any{
				map[string]any{"kind": "scope", "id": first.appTwo},
				map[string]any{"kind": "scope", "id": first.appTwo},
			},
		},
	)

	if duplicateTargets.status != http.StatusBadRequest {
		t.Errorf("duplicate targets: status %d, want 400: %s", duplicateTargets.status, duplicateTargets.body)
	}

	emptyCommand := server.call(
		t, http.MethodPost, "/workspaces/"+first.workspace.String()+"/workflows", first.user,
		map[string]any{
			"scopeId": first.appTwo, "name": "bad command",
			"steps":   []any{map[string]any{"kind": "command", "command": ""}},
			"targets": []any{map[string]any{"kind": "scope", "id": first.appTwo}},
		},
	)

	if emptyCommand.status != http.StatusBadRequest {
		t.Errorf("empty command: status %d, want 400: %s", emptyCommand.status, emptyCommand.body)
	}
}
