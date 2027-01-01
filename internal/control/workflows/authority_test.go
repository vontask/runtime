package workflows_test

import (
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/databasetest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/workflows"
)

// Somebody who may manage schedules in one application must not reach another through the authority of the
// administrator who wrote the workflow.
func TestScheduledRunsNeverBorrowAnotherAuthor(t *testing.T) {
	for name, edit := range map[string]bool{"edited workflow": true, "added schedule": false} {
		t.Run(name, func(t *testing.T) {
			pool := databasetest.Open(t)
			tenant := seedTenant(t, pool)
			actions := newFakeActions()
			operator := uuid.New()

			for _, statement := range []string{
				"INSERT INTO users (id, email, name, password_hash) VALUES ($1::uuid, $1::uuid::text || '@example.com', 'Operator', '')",
				"INSERT INTO members (workspace_id, user_id) SELECT '" + tenant.workspace.String() + "', $1::uuid",
				"INSERT INTO grants (id, workspace_id, user_id, role, scope_id) SELECT gen_random_uuid(), '" +
					tenant.workspace.String() + "', $1::uuid, 'operator', '" + tenant.appOne.String() + "'",
			} {
				if _, err := pool.Exec(t.Context(), statement, operator); err != nil {
					t.Fatal(err)
				}
			}

			var clock atomic.Int64

			base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			clock.Store(base.UnixNano())

			handler, _ := startHandler(t, pool, actions, func(options *workflows.Options) {
				options.Now = func() time.Time { return time.Unix(0, clock.Load()).UTC() }
				options.ScheduleGrace = 10 * time.Second
			})
			server := serveHTTP(t, pool, handler)
			prefix := "/workspaces/" + tenant.workspace.String() + "/workflows/"

			definition := func(command string, application uuid.UUID) map[string]any {
				return map[string]any{
					"scopeId": tenant.appOne, "name": "shared",
					"steps":   []any{map[string]any{"kind": "command", "command": command}},
					"targets": []any{map[string]any{"kind": "scope", "id": application}},
				}
			}

			schedule := func(author uuid.UUID, workflow uuid.UUID) {
				response := server.call(t, http.MethodPost, prefix+workflow.String()+"/schedules", author,
					map[string]any{"cron": "* * * * *", "timeZone": "UTC"})

				if response.status != http.StatusCreated {
					t.Fatalf("create schedule: status %d: %s", response.status, response.body)
				}
			}

			workflow := createWorkflow(t, server, tenant, definition("say admin", tenant.appTwo))

			if edit {
				schedule(tenant.user, workflow)

				changed := definition("op operator", tenant.appTwo)
				delete(changed, "scopeId")

				response := server.call(t, http.MethodPut, prefix+workflow.String(), operator, changed)

				if response.status != http.StatusOK {
					t.Fatalf("update workflow: status %d: %s", response.status, response.body)
				}

				var updated generated.Workflow

				if err := json.Unmarshal(response.body, &updated); err != nil {
					t.Fatal(err)
				}

				if updated.Author.ID == nil || *updated.Author.ID != operator {
					t.Errorf("author = %+v, want the operator who wrote the steps", updated.Author)
				}
			} else {
				schedule(operator, workflow)
			}

			clock.Store(base.Add(time.Minute + 5*time.Second).UnixNano())

			var run uuid.UUID

			waitFor(t, 5*time.Second, func() bool {
				return pool.QueryRow(
					t.Context(), "SELECT id FROM workflow_runs WHERE workflow_id = $1", workflow,
				).Scan(&run) == nil
			}, "the scheduled run")

			waitRun(t, pool, run, "failed")

			if result := (*readRun(t, server, tenant, run).Results)[0]; result.State != generated.WorkflowResultStateRefused {
				t.Errorf("result = %s, want refused", result.State)
			}

			if len(actions.commands) != 0 {
				t.Errorf("commands = %+v, want none", actions.commands)
			}
		})
	}
}
