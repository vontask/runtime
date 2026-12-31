package server_test

import (
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// deploy gives the instances of an application a release and an agent that can restart them.
func (yard *yard) deploy(application uuid.UUID) {
	yard.Helper()

	draft := yard.prefix + "/drafts/" + create[generated.Draft](yard.T, yard.root, yard.prefix+"/drafts", object{
		"title": "First",
	}).ID.String()

	succeed(yard.T, yard.root, 200, put, draft+"/changes", object{
		"scopeId": application, "kind": "file", "path": "a.txt", "file": object{"text": "a"},
	})
	succeed(yard.T, yard.root, 201, post, draft+"/publish", object{})

	release := create[generated.Release](yard.T, yard.root, yard.prefix+"/releases", object{
		"applicationId": application, "environmentId": yard.live,
	})
	agent := uuid.New()

	execute(yard.T, yard.control, "INSERT INTO agents (id, workspace_id, name, digest) VALUES ($1, $2, 'a', sha256('a'))",
		agent, yard.space.ID)
	execute(yard.T, yard.control, `INSERT INTO agent_providers (workspace_id, agent_id, name, available, capabilities)
		VALUES ($1, $2, 'docker', true, '{lifecycle}')`, yard.space.ID, agent)
	execute(yard.T, yard.control, `UPDATE instances SET agent_id = $1, placement = 1, desired_release_id = $2
		WHERE application_id = $3`, agent, release.ID, application)
}

// end finishes the queued operations of these instances, or of all.
func (yard *yard) end(state string, instances ...uuid.UUID) {
	yard.Helper()

	execute(yard.T, yard.control, `UPDATE operations SET state = $1, finished_at = now(),
			code = CASE WHEN $1 = 'failed' THEN 'broken' END, message = CASE WHEN $1 = 'failed' THEN 'It broke.' END
		WHERE state = 'queued' AND ($2::uuid[] IS NULL OR instance_id = ANY ($2))`, state, instances)
}

func (yard *yard) confirm(caller *controltest.Caller, selection object) generated.BulkPreview {
	yard.Helper()

	return controltest.Expect[generated.BulkPreview](
		yard.T, caller, 200, post, yard.prefix+"/bulk-operations/preview", object{"selection": selection},
	)
}

func (yard *yard) begin(caller *controltest.Caller, selection object, more object) generated.BulkOperation {
	yard.Helper()

	body := object{"action": "restart", "selection": selection, "digest": yard.confirm(caller, selection).Digest}

	for name, value := range more {
		body[name] = value
	}

	return create[generated.BulkOperation](yard.T, caller, yard.prefix+"/bulk-operations", body)
}

func (yard *yard) bulk(id uuid.UUID, verb string) string {
	return yard.prefix + "/bulk-operations/" + id.String() + verb
}

// awaits waits until the operation looks as wanted and returns it.
func (yard *yard) awaits(id uuid.UUID, what string, wanted func(generated.BulkOperation) bool) generated.BulkOperation {
	yard.Helper()

	var found generated.BulkOperation

	eventually(yard.T, what, func() bool {
		found = read[generated.BulkOperation](yard.T, yard.root, yard.bulk(id, ""))

		return wanted(found)
	})

	return found
}

func (yard *yard) results(caller *controltest.Caller, id uuid.UUID) map[uuid.UUID]generated.BulkResult {
	yard.Helper()

	found := map[uuid.UUID]generated.BulkResult{}

	for cursor := ""; ; {
		page := read[generated.BulkResultPage](yard.T, caller, yard.bulk(id, "/results?limit=2")+cursor)

		for _, item := range page.Items {
			found[item.InstanceID] = item
		}

		if page.NextCursor == nil {
			return found
		}

		cursor = "&cursor=" + *page.NextCursor
	}
}

func (yard *yard) operations() int {
	yard.Helper()

	return count(yard.T, yard.control, "SELECT count(*) FROM operations WHERE kind = 'restart'")
}

func TestBulkOperationsSpreadWork(t *testing.T) {
	yard := newYard(t)
	near := yard.scale(yard.near, 6)

	yard.deploy(yard.near)

	// Two servers work on the same operations, and neither does anything twice.
	controltest.Join(t, yard.control)

	group := yard.group("Group", including(yard.near))
	selection := object{"scopeIds": []uuid.UUID{group}}
	begun := yard.begin(yard.root, selection, object{"batchSize": 3, "parallel": 2, "failureLimit": 1})

	if begun.Counts.Total != 6 || begun.Selection.Names[0] != "group" || begun.FinishedAt != nil {
		t.Fatalf("the operation is %+v", begun)
	}

	yard.awaits(begun.ID, "two at a time", func(found generated.BulkOperation) bool { return found.Counts.Running == 2 })
	yard.end("succeeded")

	// The third belongs to the first batch, and the next batch waits for it.
	yard.awaits(begun.ID, "the end of the first batch", func(found generated.BulkOperation) bool {
		return found.Counts.Succeeded == 2 && found.Counts.Running == 1 && found.Counts.Pending == 3
	})

	if yard.operations() != 3 {
		t.Fatalf("%d operations were queued", yard.operations())
	}

	yard.end("failed")
	yard.awaits(begun.ID, "the second batch", func(found generated.BulkOperation) bool {
		return found.Counts.Failed == 1 && found.Counts.Running == 2
	})
	yard.end("failed")

	paused := yard.awaits(begun.ID, "the limit of failures", func(found generated.BulkOperation) bool {
		return found.State == "paused"
	})

	if paused.Code == nil || *paused.Code != "failure_limit" || paused.Counts.Pending != 1 || paused.Counts.Failed != 3 {
		t.Fatalf("the operation is %+v", paused)
	}

	refuse(t, yard.root, "bulk_active", post, yard.bulk(begun.ID, "/retry"), nil)
	succeed(t, yard.root, 200, post, yard.bulk(begun.ID, "/resume"), nil)
	yard.awaits(begun.ID, "the last one", func(found generated.BulkOperation) bool { return found.Counts.Running == 1 })
	yard.end("succeeded")

	finished := yard.awaits(begun.ID, "the end", func(found generated.BulkOperation) bool { return found.FinishedAt != nil })

	if finished.State != "finished" || finished.Counts.Succeeded != 3 || finished.Counts.Failed != 3 || yard.operations() != 6 {
		t.Fatalf("the operation is %+v", finished)
	}

	failed := []uuid.UUID{}

	for id, result := range yard.results(yard.root, begun.ID) {
		if result.State == "failed" {
			failed = append(failed, id)

			if result.Error == nil || result.Error.Code != "broken" || result.OperationID == nil || result.Reasons[0] != "near" {
				t.Errorf("a failure is %+v", result)
			}
		}
	}

	again := create[generated.BulkOperation](t, yard.root, yard.bulk(begun.ID, "/retry"), nil)

	if again.Counts.Total != 3 || again.OriginID == nil || *again.OriginID != begun.ID || again.Parallel != 2 {
		t.Fatalf("the repetition is %+v", again)
	}

	for id := range yard.results(yard.root, again.ID) {
		if !slices.Contains(failed, id) {
			t.Errorf("the repetition has an instance that did not fail")
		}
	}

	// Cancelling ends what has not begun, and what has begun keeps its result.
	yard.awaits(again.ID, "two at a time", func(found generated.BulkOperation) bool { return found.Counts.Running == 2 })
	succeed(t, yard.root, 200, post, yard.bulk(again.ID, "/cancel"), nil)
	yard.end("succeeded")

	cancelled := yard.awaits(again.ID, "the end", func(found generated.BulkOperation) bool { return found.FinishedAt != nil })

	if cancelled.State != "cancelled" || cancelled.Counts.Succeeded != 2 || cancelled.Counts.Cancelled != 1 {
		t.Fatalf("the operation is %+v", cancelled)
	}

	refuse(t, yard.root, "bulk_ended", post, yard.bulk(again.ID, "/resume"), nil)
	refuse(t, yard.root, "bulk_empty", post, yard.bulk(again.ID, "/retry"), nil)

	// A server that stopped between a command and its result left the command behind, and the next one finds it.
	held := yard.begin(yard.root, object{"instanceIds": near[:1]}, nil)

	yard.awaits(held.ID, "the start", func(found generated.BulkOperation) bool { return found.Counts.Running == 1 })

	before := yard.operations()
	first := yard.results(yard.root, held.ID)[near[0]].OperationID

	succeed(t, yard.root, 200, post, yard.bulk(held.ID, "/pause"), nil)
	execute(t, yard.control, "UPDATE bulk_results SET state = 'pending', operation_id = NULL WHERE bulk_id = $1", held.ID)
	succeed(t, yard.root, 200, post, yard.bulk(held.ID, "/resume"), nil)
	yard.awaits(held.ID, "the repeated start", func(found generated.BulkOperation) bool { return found.Counts.Running == 1 })

	if repeated := yard.results(yard.root, held.ID)[near[0]].OperationID; *repeated != *first || yard.operations() != before {
		t.Error("the interrupted command was queued twice")
	}
}

func TestBulkOperationsActOnFixedTargets(t *testing.T) {
	yard := newYard(t)
	near, far := yard.scale(yard.near, 3), yard.scale(yard.far, 2)

	yard.deploy(yard.near)

	group := yard.group("Group", object{"includeInstanceIds": []uuid.UUID{near[0], near[1], far[0]}})
	selection := object{"scopeIds": []uuid.UUID{group}}
	confirmed := yard.confirm(yard.root, selection)
	path := yard.prefix + "/bulk-operations"
	body := object{"action": "restart", "selection": selection, "digest": confirmed.Digest}

	if confirmed.Total != 3 || confirmed.Refused != 0 || confirmed.Incomplete || len(confirmed.Applications) != 2 {
		t.Fatalf("the preview is %+v", confirmed)
	}

	keyed := *yard.root
	keyed.Header = http.Header{"Idempotency-Key": {"once"}}
	run := create[generated.BulkOperation](t, &keyed, path, body)

	yard.edit(yard.root, group, object{"includeInstanceIds": far[1:], "removeInstanceIds": near[:1]})

	// The group changes, and neither the operation nor its repetition does.
	if repeated := create[generated.BulkOperation](t, &keyed, path, body); repeated.ID != run.ID || repeated.Counts.Total != 3 {
		t.Errorf("the repetition is %+v", repeated)
	}

	refuse(t, yard.root, "targets_changed", post, path, body)
	body["action"] = "stop"
	refuse(t, &keyed, "idempotency_mismatch", post, path, body)
	yard.awaits(run.ID, "the start", func(found generated.BulkOperation) bool {
		return found.Counts.Running == 2 && found.Counts.Skipped == 1
	})

	if result := yard.results(yard.root, run.ID)[far[0]]; result.Error == nil || result.Error.Code != "instance_pending" {
		t.Errorf("an instance without an agent has %+v", result)
	}

	yard.end("succeeded")

	// Each instance is authorised on its own.
	member, memberID := addMember(t, yard.control, yard.root, yard.prefix, "member")
	other, otherID := addMember(t, yard.control, yard.root, yard.prefix, "other")

	yard.share(memberID, "viewer", group)
	refuse(t, member, "forbidden", post, path+"/preview", object{"selection": selection})
	yard.lend(memberID, "operator", near[1])
	yard.lend(otherID, "operator", near[1])

	mixed := yard.confirm(member, selection)

	if mixed.Total != 3 || mixed.Refused != 2 {
		t.Fatalf("the member's preview is %+v", mixed)
	}

	refuse(t, member, "targets_refused", post, path,
		object{"action": "restart", "selection": selection, "digest": mixed.Digest, "requireAll": true})

	partial := yard.begin(member, selection, nil)

	yard.awaits(partial.ID, "two refusals", func(found generated.BulkOperation) bool {
		return found.Counts.Refused == 2 && found.Counts.Running == 1
	})
	yard.end("succeeded")

	for id, result := range yard.results(member, partial.ID) {
		if (id == near[1]) != (result.Error == nil) || result.Error != nil && result.Error.Code != "forbidden" {
			t.Errorf("%s has %+v", result.Name, result)
		}
	}

	refuse(t, other, "not_found", get, yard.bulk(partial.ID, ""), nil)
	refuse(t, other, "not_found", post, yard.bulk(partial.ID, "/cancel"), nil)

	if listed := read[generated.BulkOperationPage](t, member, path).Items; len(listed) != 1 || listed[0].ID != partial.ID {
		t.Errorf("the member lists %+v", listed)
	}

	// Somebody who sees one of the group's instances learns that there are more.
	succeed(t, yard.root, 201, post, yard.prefix+"/grants", object{
		"subjectKind": "user", "subjectId": otherID, "role": "viewer", "scopeId": group, "included": "none",
	})

	if narrow := yard.confirm(other, selection); narrow.Total != 1 || !narrow.Incomplete {
		t.Errorf("the other's preview is %+v", narrow)
	}

	// An operation stops when the token behind it is revoked.
	token := create[generated.TokenCreated](t, yard.root, yard.prefix+"/tokens", object{"name": "robot"})

	succeed(t, yard.root, 201, post, yard.prefix+"/grants",
		grant(token.Token.ID, "token", "operator", yard.space.RootScopeID, nil))

	robot := yard.control.Bearer(token.Value)
	automated := yard.begin(robot, object{"filter": object{"applicationIds": []uuid.UUID{yard.near}}}, object{"parallel": 1})

	yard.awaits(automated.ID, "the start", func(found generated.BulkOperation) bool { return found.Counts.Running == 1 })
	succeed(t, yard.root, 204, remove, yard.prefix+"/tokens/"+token.Token.ID.String(), nil)
	yard.end("succeeded")

	stopped := yard.awaits(automated.ID, "the pause", func(found generated.BulkOperation) bool { return found.State == "paused" })

	if stopped.Code == nil || *stopped.Code != "author_refused" || stopped.Counts.Pending != 2 {
		t.Errorf("the operation is %+v", stopped)
	}

	empty := object{"scopeIds": []uuid.UUID{yard.group("Empty", nil)}}

	refuse(t, yard.root, "bulk_empty", post, path,
		object{"action": "stop", "selection": empty, "digest": yard.confirm(yard.root, empty).Digest})
	refuse(t, yard.root, "not_found", post, path+"/preview", object{"selection": object{"scopeIds": []uuid.UUID{uuid.New()}}})
	refuse(t, yard.root, "not_found", post, path+"/preview",
		object{"selection": object{"instanceIds": []uuid.UUID{uuid.New()}}})
}
