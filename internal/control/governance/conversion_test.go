package governance_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// TestReviewedConversionsDiscloseNothingEarly relies on the control plane's own search as well: every response is
// checked for the planted value as it arrives, and Disclose checks the logs and all tables.
func TestReviewedConversionsDiscloseNothingEarly(t *testing.T) {
	const planted = "correct-horse-battery-7391"

	f := newFixture(t)
	secret := expect[generated.Secret](t, f.root, 201, post, f.prefix+"/secrets",
		object{"scopeId": f.app, "name": "db.password", "value": planted})

	f.publish(t, f.root,
		object{"scopeId": f.app, "kind": "variable", "path": "db.password", "variable": object{"secret": object{"id": secret.ID}}},
		object{"scopeId": f.app, "kind": "variable", "path": "plain", "variable": object{"literal": "nothing special"}},
		object{"scopeId": f.app, "kind": "file", "path": "a.conf", "file": object{"text": "${db.password}", "template": true}},
	)
	f.policy(t, "publication", f.app, asks(1))

	entries := map[string]uuid.UUID{}

	for _, entry := range expect[generated.EntryPage](t, f.root, 200, get, f.prefix+"/scopes/"+f.app.String()+"/entries", nil).Items {
		entries[entry.Path] = entry.ID
	}

	path := f.prefix + "/variables/conversions"

	// confirmed adds the confirmation of a new preview.
	confirmed := func(body object) object {
		preview := expect[generated.ConversionPreview](t, f.root, 200, post, path+"/preview", body)

		return merge(object{"confirmation": *preview.Confirmation}, body)
	}

	exposure := object{"to": "plaintext", "entryIds": []uuid.UUID{entries["db.password"]}}

	// A policy applies to a direct conversion as to any other publication, and nothing remains of the attempt.
	refuse(t, f.root, "approval_required", post, path, object{"to": "secret", "entryIds": []uuid.UUID{entries["plain"]}})
	refuse(t, f.root, "approval_required", post, path, confirmed(exposure))

	if f.count(t, "SELECT count(*) FROM secrets") != 1 || f.count(t, "SELECT count(*) FROM drafts") != 1 {
		t.Fatal("a refused conversion left something behind")
	}

	propose := func() string {
		draft := f.draft(t, f.root)

		expect[any](t, f.root, 201, post, path, confirmed(merge(object{"draftId": draft}, exposure)))
		expect[any](t, f.root, 201, post, path, object{
			"to": "secret", "entryIds": []uuid.UUID{entries["plain"]}, "draftId": draft,
		})

		return f.propose(t, f.root, object{"draftId": draft, "reason": "Because"})
	}

	rejected := propose()
	expect[any](t, f.ben, 200, post, rejected+"/reject", object{"comment": "It is a password"})

	proposal := propose()
	found := read(t, f.ben, proposal)

	query := "?applicationId=" + f.app.String() + "&environmentId=" + f.preview.String()
	diff := expect[generated.Diff](t, f.ben, 200, get, f.draftPath(*found.DraftID)+"/diff"+query, nil)

	if len(diff.Variables) != 2 || *diff.Variables[0].Conversion != generated.ConversionPlaintext ||
		*diff.Variables[0].After.Secret.Version != 1 || *diff.Variables[1].Conversion != generated.ConversionSecret {
		t.Fatalf("the reviewer sees %+v", diff.Variables)
	}

	if !approve(t, f.ben, proposal).Readiness.Ready {
		t.Fatal("the approval did not count")
	}

	// Ada may publish configuration, and still not disclose this secret.
	refuse(t, f.ada, "forbidden", post, proposal+"/publish", nil)

	f.control.Disclose(t, planted)

	if state := expect[generated.Proposal](t, f.root, 200, post, proposal+"/publish", nil).State; state != generated.ProposalPublished {
		t.Fatalf("the proposal is %s", state)
	}

	const published = "SELECT count(*) FROM entry_versions WHERE revision = 2 AND (literal = $1 OR secret_id <> $2)"

	if f.count(t, published, planted, secret.ID) != 2 {
		t.Fatal("the conversions were not published")
	}

	// Repeating a publication whose response was lost creates no second version.
	expect[any](t, f.root, 200, post, proposal+"/publish", nil)

	if f.count(t, "SELECT count(*) FROM secret_versions") != 2 {
		t.Fatal("the repeated publication stored another version")
	}

	for _, table := range []string{"audits", "events", "drafts", "draft_changes", "proposals", "webhook_deliveries"} {
		if f.count(t, "SELECT count(*) FROM "+table+" item WHERE to_jsonb(item)::text LIKE '%' || $1 || '%'", planted) != 0 {
			t.Errorf("%s holds the value", table)
		}
	}
}
