package loop_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// Reading a change needs its configuration, reading its content also needs its files, and nothing else exists.
func TestAccessFollowsTheApplication(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopObserve)

	change := f.edit(t, 0, "notes.txt", edited)
	one := f.prefix + "/loop/changes/" + change.ID.String()
	elsewhere := f.scope(t, f.base, "application", "other")

	viewer := f.member(t, "viewer", "viewer", f.group, nil)
	stranger := f.member(t, "stranger", "developer", elsewhere, nil)
	confined := f.member(t, "confined", "developer", f.app, &f.production)
	decision := object{"action": "publish", "changeIds": []uuid.UUID{change.ID, uuid.New()}, "reason": "Because"}

	if found := expect[generated.LoopChange](t, viewer, 200, get, one, nil); found.Detail != nil {
		t.Errorf("a viewer sees %+v", found.Detail)
	}

	refuse(t, viewer, "forbidden", post, f.prefix+"/loop/decisions", decision)

	for name, outsider := range map[string]*person{"stranger": stranger, "confined": confined} {
		refuse(t, outsider, "not_found", get, one, nil)

		for _, listing := range []string{"changes", "targets", "events", "changes?scopeId=" + f.app.String()} {
			response := outsider.Send(t, get, f.prefix+"/loop/"+listing, nil)

			if text := string(response.Body); response.Status == 200 && text != "{\"items\":[]}\n" && text != "{\"items\":[]}" {
				t.Errorf("%s sees %s of %s", name, text, listing)
			}
		}

		// An ID that exists and one that does not look the same.
		found := expect[generated.LoopDecisionResult](t, outsider, 200, post, f.prefix+"/loop/decisions", decision)

		for _, verdict := range found.Items {
			if verdict.Accepted || *verdict.Code != "not_found" {
				t.Errorf("%s: %+v", name, verdict)
			}
		}
	}

	if f.change(t, change.ID).State != generated.LoopObserved {
		t.Error("an outsider changed the state")
	}
}

// Content of a protected path is no easier to reach through Loop than through a file session.
func TestProtectedPathsStayHidden(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopObserve)
	f.execute(t, "UPDATE agents SET capabilities = ARRAY['files.protected']")

	change := f.edit(t, 0, "notes.txt", edited)
	open := f.edit(t, 0, "config.yml", replace(inherited, "motd: hi", "motd: x"))
	editor := f.member(t, "editor", "operator", f.app, nil)
	one := f.prefix + "/loop/changes/"

	if found := expect[generated.LoopChange](t, editor, 200, get, one+change.ID.String(), nil); found.Detail == nil {
		t.Fatal("an operator cannot see the content of an ordinary file")
	}

	expect[any](t, f.root, 201, post, f.prefix+"/policies", object{
		"kind": "protected", "scopeId": f.app, "path": "notes.txt", "settings": object{
			"mandatory": true, "approvals": 0, "separateAuthors": false, "separatePublisher": false,
		},
	})

	if found := expect[generated.LoopChange](t, editor, 200, get, one+change.ID.String(), nil); found.Detail != nil {
		t.Errorf("an operator sees %+v", found.Detail)
	}

	if found := expect[generated.LoopChange](t, editor, 200, get, one+open.ID.String(), nil); found.Detail == nil {
		t.Error("another file is hidden as well")
	}

	if verdict := f.decide(t, editor, "propose", change.ID)[0]; verdict.Accepted || *verdict.Code != "secret_protected" {
		t.Errorf("verdict %+v", verdict)
	}

	if found := f.change(t, change.ID); found.Detail == nil {
		t.Error("an administrator cannot see the content")
	}
}

// Every filter of the fleet and a decision about several changes, each with an answer of its own.
func TestFleetFiltersAndBulkDecisions(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopObserve)

	first := f.edit(t, 0, "notes.txt", edited)
	second := f.edit(t, 1, "config.yml", replace(inherited, "motd: hi", "motd: x"))

	for filter, want := range map[string]int{
		"": 2, "?scopeId=" + f.group.String(): 2, "?scopeId=" + f.app.String(): 2, "?groupId=" + f.group.String(): 2,
		"?environmentId=" + f.production.String(): 0, "?instanceId=" + f.instances[1].String(): 1, "?path=notes": 1,
		"?state=held": 0, "?state=held&state=observed": 2, "?open=true": 2,
	} {
		page := expect[generated.LoopChangePage](t, f.root, 200, get, f.prefix+"/loop/changes"+filter, nil)

		if len(page.Items) != want {
			t.Errorf("%s: %d changes, want %d", filter, len(page.Items), want)
		}
	}

	page := expect[generated.LoopChangePage](t, f.root, 200, get, f.prefix+"/loop/changes?limit=1", nil)
	rest := expect[generated.LoopChangePage](t, f.root, 200, get, f.prefix+"/loop/changes?limit=1&cursor="+*page.NextCursor, nil)

	if len(rest.Items) != 1 || rest.Items[0].ID == page.Items[0].ID || rest.NextCursor != nil {
		t.Errorf("second page %+v", rest)
	}

	f.decide(t, f.root, "restore", first.ID)

	verdicts := f.decide(t, f.root, "publish", second.ID, uuid.New())

	if !verdicts[0].Accepted || verdicts[0].Revision == nil || verdicts[1].Accepted {
		t.Errorf("verdicts %+v", verdicts)
	}

	refuse(t, f.root, "invalid_request", post, f.prefix+"/loop/decisions",
		object{"action": "keep", "changeIds": []uuid.UUID{first.ID}, "reason": " "})

	events := expect[generated.LoopEventPage](t, f.root, 200, get, f.prefix+"/loop/events?changeId="+second.ID.String(), nil)

	if len(events.Items) < 2 || events.Items[0].State != "published" || events.Items[0].Actor.Kind != "user" {
		t.Errorf("events %+v", events.Items)
	}
}
