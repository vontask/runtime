package server_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/events"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/idempotency"
)

const insertTarget = `INSERT INTO targets (id, workspace_id, application_id, environment_id, replicas, provider)
	VALUES (gen_random_uuid(), $1, $2, $3, 1, 'docker')`

func TestArchivingAnEnvironmentInUseFails(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	application := addScope(t, root, prefix, workspace.RootScopeID, "application", "app")
	environment := addEnvironment(t, root, prefix, "live")
	path := prefix + "/environments/" + environment.ID.String()

	execute(t, control, insertTarget, workspace.ID, application.ID, environment.ID)
	refuse(t, root, "environment_in_use", patch, path, object{"archived": true})
	// The scheduler may have created the instance already, and nothing here would remove it.
	execute(t, control, "UPDATE targets SET replicas = 0")
	execute(t, control, "UPDATE instances SET removed_at = now(), desired_removed = true")
	succeed(t, root, 200, patch, path, object{"archived": true})

	if page := read[generated.EnvironmentPage](t, root, prefix+"/environments"); len(page.Items) != 0 {
		t.Fatal("an archived environment is still listed")
	}

	succeed(t, root, 200, patch, path, object{"archived": false})

	if page := read[generated.EnvironmentPage](t, root, prefix+"/environments"); len(page.Items) != 1 {
		t.Fatal("the environment was not restored")
	}
}

func TestAuditFollowsTheTransaction(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	application := addScope(t, root, prefix, workspace.RootScopeID, "application", "app")
	preview := addEnvironment(t, root, prefix, "preview")
	limited, limitedID := addMember(t, control, root, prefix, "limited")

	succeed(t, root, 201, post, prefix+"/grants", grant(limitedID, "user", "admin", application.ID, &preview.ID))
	refuse(t, root, "slug_taken", post, prefix+"/environments", object{"slug": "preview", "name": "x"})

	page := read[generated.AuditPage](t, root, prefix+"/audit?action=environment.created&outcome=succeeded")

	if len(page.Items) != 1 || page.Items[0].Actor.Name != "Root" || page.Items[0].RequestID == nil {
		t.Fatalf("unexpected audit records %+v", page.Items)
	}

	page = read[generated.AuditPage](t, limited, prefix+"/audit")

	if len(page.Items) != 1 || page.Items[0].Action != "grant.created" {
		t.Fatalf("a limited administrator sees %+v", page.Items)
	}

	stopped := errors.New("stop")

	err := database.Transact(t.Context(), control.Pool, func(tx pgx.Tx) error {
		record := audit.Record{Workspace: workspace.ID, Action: "x.y", Kind: "x"}

		if err := audit.Write(t.Context(), tx, record); err != nil {
			return err
		}

		return stopped
	})

	if !errors.Is(err, stopped) {
		t.Fatal(err)
	}

	if page := read[generated.AuditPage](t, root, prefix+"/audit?action=x.y"); len(page.Items) != 0 {
		t.Fatal("a rolled back action was audited")
	}
}

func TestIdempotencyKeysReturnTheOriginalResource(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, _ := controltest.Tenant(t, root, "main")
	key := "key"

	reserve := func(body string, resource uuid.UUID) (original uuid.UUID, created bool, err error) {
		err = database.Transact(t.Context(), control.Pool, func(tx pgx.Tx) (err error) {
			original, created, err = idempotency.Reserve(t.Context(), tx, idempotency.Claim{
				Workspace: workspace.ID, Action: "release.create", Key: &key, Body: body, Resource: resource,
			})

			return err
		})

		return original, created, err
	}

	first := uuid.New()

	if original, created, err := reserve("a", first); err != nil || !created || original != first {
		t.Fatal(original, created, err)
	}

	if original, created, err := reserve("a", uuid.New()); err != nil || created || original != first {
		t.Fatal(original, created, err)
	}

	if _, _, err := reserve("b", uuid.New()); err == nil || !strings.HasPrefix(err.Error(), "idempotency_mismatch") {
		t.Fatal(err)
	}
}

type stream struct {
	messages chan generated.Event

	cancel context.CancelFunc
}

func openStream(
	t *testing.T,
	control *controltest.Control,
	caller *controltest.Caller,
	prefix string,
	after string,
) stream {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())

	t.Cleanup(cancel)

	request, err := http.NewRequestWithContext(ctx, get, control.URL+"/api/v1"+prefix+"/events", nil)

	if err != nil {
		t.Fatal(err)
	}

	caller.Authorise(request)

	if after != "" {
		request.Header.Set("Last-Event-ID", after)
	}

	//nolint:bodyclose // The reading goroutine closes it.
	response, err := http.DefaultClient.Do(request)

	if err != nil {
		t.Fatal(err)
	}

	if response.StatusCode != 200 {
		_ = response.Body.Close()

		t.Fatalf("stream returned %d", response.StatusCode)
	}

	messages := make(chan generated.Event, 100)

	go func() {
		defer close(messages)

		defer response.Body.Close()

		scanner := bufio.NewScanner(response.Body)

		for scanner.Scan() {
			var event generated.Event

			data, found := strings.CutPrefix(scanner.Text(), "data: ")

			if found && json.Unmarshal([]byte(data), &event) == nil {
				messages <- event
			}
		}
	}()

	return stream{messages: messages, cancel: cancel}
}

func (stream stream) next(t *testing.T) generated.Event {
	t.Helper()

	select {
	case event, open := <-stream.messages:
		if !open {
			t.Fatal("the stream ended")
		}

		return event
	case <-time.After(15 * time.Second):
		t.Fatal("no event arrived")
	}

	return generated.Event{}
}

func TestEventsResumeAfterTheLastDelivered(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	application := addScope(t, root, prefix, workspace.RootScopeID, "application", "app")
	hidden := addScope(t, root, prefix, workspace.RootScopeID, "application", "hidden")
	member, memberID := addMember(t, control, root, prefix, "member")

	succeed(t, root, 201, post, prefix+"/grants", grant(memberID, "user", "viewer", application.ID, nil))

	first := openStream(t, control, member, prefix, "")

	if event := first.next(t); event.Type != "stream.ready" {
		t.Fatalf("stream opened with %+v", event)
	}

	rename := func(scope uuid.UUID, name string) {
		succeed(t, root, 200, patch, prefix+"/scopes/"+scope.String(), object{"name": name})
	}

	rename(hidden.ID, "a")
	rename(application.ID, "a")

	delivered := first.next(t)

	// A transaction still running anywhere on the server moves the start back, so the setup's own events may arrive.
	for delivered.Type == "grant.created" || delivered.Type == "scope.created" {
		if *delivered.ResourceID == hidden.ID {
			t.Fatalf("member received %+v", delivered)
		}

		delivered = first.next(t)
	}

	if delivered.Type != "scope.updated" || *delivered.ResourceID != application.ID {
		t.Fatalf("member received %+v", delivered)
	}

	first.cancel()
	rename(application.ID, "b")

	second := openStream(t, control, member, prefix, delivered.ID)

	if event := second.next(t); event.Type != "scope.updated" || event.ID == delivered.ID {
		t.Fatalf("resumed stream returned %+v", event)
	}

	if err := events.Prune(t.Context(), control.Pool, "0 seconds"); err != nil {
		t.Fatal(err)
	}

	third := openStream(t, control, member, prefix, delivered.ID)

	if event := third.next(t); event.Type != "stream.reset" {
		t.Fatalf("a pruned position returned %+v", event)
	}

	succeed(t, member, 204, remove, "/sessions/current", nil)

	deadline := time.After(15 * time.Second)

	for {
		select {
		case _, open := <-third.messages:
			if !open {
				return
			}
		case <-deadline:
			t.Fatal("the stream outlived its session")
		}
	}
}

func TestEventsNeverSkipALateCommit(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	opened := openStream(t, control, root, prefix, "")

	opened.next(t)

	prior, err := control.Pool.Begin(t.Context())

	if err != nil {
		t.Fatal(err)
	}

	defer func() {
		_ = prior.Rollback(context.Background())
	}()

	if err := events.Append(t.Context(), prior, events.Event{Workspace: workspace.ID, Type: "prior"}); err != nil {
		t.Fatal(err)
	}

	slow, err := control.Pool.Begin(t.Context())

	if err != nil {
		t.Fatal(err)
	}

	defer func() {
		_ = slow.Rollback(context.Background())
	}()

	if err := events.Append(t.Context(), slow, events.Event{Workspace: workspace.ID, Type: "slow"}); err != nil {
		t.Fatal(err)
	}

	err = database.Transact(t.Context(), control.Pool, func(tx pgx.Tx) error {
		return events.Append(t.Context(), tx, events.Event{Workspace: workspace.ID, Type: "fast"})
	})

	if err != nil {
		t.Fatal(err)
	}

	// Committing the older transaction proves that the stream reacted to the later notification while slow was open.
	if err := prior.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}

	if first := opened.next(t).Type; first != "prior" {
		t.Fatalf("received %s before the older transactions ended", first)
	}

	if err := slow.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}

	first := opened.next(t).Type
	second := opened.next(t).Type

	if first != "slow" || second != "fast" {
		t.Fatalf("received %s then %s", first, second)
	}
}

func TestOnlyOneOperationMayBeLeased(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	application := addScope(t, root, prefix, workspace.RootScopeID, "application", "app")
	environment := addEnvironment(t, root, prefix, "live")
	agent := uuid.New()
	instance := uuid.New()

	execute(t, control, insertTarget, workspace.ID, application.ID, environment.ID)
	execute(t, control, "INSERT INTO agents (id, workspace_id, name, digest) VALUES ($1, $2, 'a', sha256('a'))",
		agent, workspace.ID)
	execute(t, control, `
		INSERT INTO instances (id, workspace_id, application_id, environment_id, ordinal, name, provider, agent_id)
		VALUES ($1, $2, $3, $4, 0, 'app-0', 'docker', $5)`,
		instance, workspace.ID, application.ID, environment.ID, agent)

	const lease = `
		INSERT INTO operations (id, workspace_id, instance_id, agent_id, kind, state, running, attempt,
			lease_expires_at, author_kind, author_name)
		VALUES (gen_random_uuid(), $1, $2, $3, 'start', 'leased', true, 1, now(), 'system', 'Runtime')`

	execute(t, control, lease, workspace.ID, instance, agent)

	_, err := control.Pool.Exec(t.Context(), lease, workspace.ID, instance, agent)

	if database.Constraint(err) != "operations_leased" {
		t.Fatalf("a second lease was accepted: %v", err)
	}
}
