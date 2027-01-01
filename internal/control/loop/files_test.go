package loop_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/loop"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// adopting lets Loop import new files of the preview environment that match the patterns, or every one without any.
func adopting(patterns ...string) func(*policy) {
	if len(patterns) == 0 {
		patterns = []string{"**"}
	}

	return func(added *policy) {
		added.preview = true
		added.settings.Discovery = &generated.LoopDiscovery{}

		for _, pattern := range patterns {
			added.settings.Discovery.Rules = append(
				added.settings.Discovery.Rules, generated.LoopDiscoveryRule{Pattern: pattern, Adopt: new(true)},
			)
		}
	}
}

// fresh is a text file that was written long before the search.
func fresh(path, content string) protocol.Candidate {
	return protocol.Candidate{
		Path: path, Digest: release.HashContent([]byte(content)), Size: int64(len(content)),
		Modified: time.Now().Add(-24 * time.Hour), Content: []byte(content),
	}
}

func listed(path, reason, digest string) protocol.Candidate {
	return protocol.Candidate{
		Path: path, Digest: digest, Size: 7, Modified: time.Now().Add(-24 * time.Hour), Withheld: reason,
	}
}

// discover reports the complete result of a search.
func (f *fixture) discover(t *testing.T, instance int, candidates ...protocol.Candidate) {
	t.Helper()

	inventory := protocol.Inventory{
		InstanceID: f.instances[instance].String(), Placement: 1, ReleaseID: f.release.String(), At: time.Now(),
		Complete: true, Candidates: candidates,
	}

	if status := f.agent.send(t, protocol.PathInventories, inventory, nil); status >= 300 {
		t.Fatalf("inventory: %d", status)
	}
}

func (f *fixture) found(t *testing.T, instance int, path string) generated.DiscoveredFile {
	t.Helper()

	page := expect[generated.DiscoveredFilePage](t, f.root, 200, get, fmt.Sprintf(
		"%s/discovery/files?instanceId=%s&path=%s", f.prefix, f.instances[instance], path), nil)

	for _, item := range page.Items {
		if item.Path == path {
			return item
		}
	}

	t.Fatalf("%s was not found", path)

	return generated.DiscoveredFile{}
}

// become waits until a file has a state of adoption, and a code if one is given. Without a state it has no adoption.
func (f *fixture) become(
	t *testing.T, instance int, path string, state generated.DiscoveredAdoptionState, code string,
) generated.DiscoveredFile {
	t.Helper()

	var file generated.DiscoveredFile

	for range 200 {
		file = f.found(t, instance, path)

		switch {
		case file.Adoption == nil:
			if state == "" {
				return file
			}
		case file.Adoption.State == state && (code == "" || file.Adoption.Code != nil && *file.Adoption.Code == code):
			return file
		}

		time.Sleep(50 * time.Millisecond)
	}

	shown, _ := json.Marshal(file.Adoption)
	t.Fatalf("%s is not %s %s: %s\n%s", path, state, code, shown, f.control.Logs.String())

	return file
}

// own returns the kind of the application's entry for a path in the preview environment, or an empty text.
func (f *fixture) own(t *testing.T, path string) string {
	t.Helper()

	return f.entry(t, path, &f.preview)
}

func TestNewFilesAreAdopted(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopDirect, adopting("plugins/**"))
	f.discover(t, 0, fresh("plugins/new.yml", "greeting: ${name}\n"), fresh("other.yml", "a: 1\n"))
	f.discover(t, 1, fresh("plugins/new.yml", "greeting: ${name}\n"))

	for instance := range 2 {
		file := f.become(t, instance, "plugins/new.yml", generated.AdoptionPublished, "")

		if file.State != generated.DiscoveredImported {
			t.Errorf("file %+v", file)
		}
	}

	f.settled(t)
	f.become(t, 0, "other.yml", "", "")

	if f.own(t, "plugins/new.yml") != "file" || f.own(t, "other.yml") != "" || f.entry(t, "plugins/new.yml", nil) != "" {
		t.Error("the entries are wrong")
	}

	if count := f.revisions(t); count != 1 {
		t.Errorf("%d revisions", count)
	}

	if content := f.build(t)["plugins/new.yml"]; content != "greeting: $${name}\n" {
		t.Errorf("content %q", content)
	}

	if count := query[int](t, f, "SELECT count(*) FROM audits WHERE action = 'discovered_file.imported'"); count == 0 {
		t.Error("nothing was recorded")
	}

	// Once somebody has removed the file, it does not return.
	f.publish(t, f.root, object{
		"scopeId": f.app, "environmentId": f.preview, "kind": "file", "path": "plugins/new.yml", "delete": true,
	})
	f.build(t)
	f.discover(t, 0, fresh("plugins/new.yml", "greeting: again\n"))
	f.become(t, 0, "plugins/new.yml", generated.AdoptionHeld, "managed_before")

	if f.own(t, "plugins/new.yml") != "" {
		t.Error("the removed file returned")
	}
}

func TestCandidatesSayWhyTheyStay(t *testing.T) {
	f := newFixture(t)
	slowSettle := func(added *policy) { added.settings.SettleSeconds = new(300) }

	f.manage(t, "mods/tool-1.0.jar", "released")
	f.policy(t, generated.LoopDirect, adopting(), slowSettle)
	f.except(t, generated.LoopObserve, func(added *policy) { added.pattern, added.preview = "watched/**", true }, slowSettle)

	secret := "password: ${password}\n"
	moving := fresh("moving.yml", "a: 1\n")
	moving.Modified = time.Now()

	// The dismissal comes first, and covers the other instance as well.
	f.except(t, generated.LoopDisabled, func(added *policy) { added.pattern, added.preview = "refused.yml", true }, slowSettle)
	f.discover(t, 0, fresh("refused.yml", "a: 1\n"))
	f.become(t, 0, "refused.yml", generated.AdoptionHeld, "policy_mode")
	expect[any](t, f.root, 200, post, f.prefix+"/discovery/dismissals", object{
		"fileIds": []uuid.UUID{f.found(t, 0, "refused.yml").ID}, "dismissed": true, "reason": "Not ours",
	})
	// Nothing is adopted until every instance has reported. Otherwise the first report alone could be published.
	f.policy(t, generated.LoopObserve, adopting(), slowSettle)
	base := f.policies[0]
	f.except(t, generated.LoopObserve, func(added *policy) { added.pattern, added.preview = "watched/**", true }, slowSettle)

	f.discover(t, 0,
		protocol.Candidate{
			Path: "secret.yml", Digest: digest("keyed"), Size: 20, Modified: moving.Modified.Add(-time.Hour),
			Content: []byte(secret), Findings: []protocol.Finding{{
				Kind: "name", Confidence: "certain", Key: []string{"password"}, Reference: "password",
			}},
		},
		listed("id_ed25519", "credentials", ""), listed("data.db", "database", ""), listed("world", "world", ""),
		listed("logs/latest.log", "log", ""), listed("mods/tool-1.1.jar", "binary", digest("later")), moving,
		fresh("watched/a.yml", "a: 1\n"), fresh("differs.yml", "a: 1\n"), fresh("refused.yml", "a: 1\n"),
		fresh("good.yml", "a: 1\n"),
	)
	f.discover(t, 1, fresh("differs.yml", "a: 2\n"), fresh("refused.yml", "a: 1\n"))

	// Only the base policy is replaced, so that the watched files are observed throughout.
	expect[any](t, f.root, 204, http.MethodDelete, f.prefix+"/policies/"+base.String(), nil)
	f.except(t, generated.LoopDirect, adopting(), slowSettle)

	for path, code := range map[string]string{
		"secret.yml": "credentials_detected", "id_ed25519": "credentials_detected", "data.db": "content_withheld",
		"world": "content_withheld", "logs/latest.log": "content_withheld", "mods/tool-1.1.jar": "other_version",
		"watched/a.yml": "policy_mode", "differs.yml": "content_differs",
	} {
		file := f.become(t, 0, path, generated.AdoptionHeld, code)

		if file.State != generated.DiscoveredCandidate || file.Adoption.Message == nil || f.own(t, path) != "" {
			t.Errorf("%s: %+v", path, file)
		}
	}

	f.become(t, 0, "moving.yml", generated.AdoptionWaiting, "settling")
	f.become(t, 0, "good.yml", generated.AdoptionPublished, "")
	f.become(t, 0, "refused.yml", "", "")
	f.become(t, 1, "refused.yml", "", "")
	f.settled(t)

	if f.own(t, "refused.yml") != "" || f.own(t, "moving.yml") != "" {
		t.Error("a dismissed or unfinished file was adopted")
	}

	held := expect[generated.DiscoveredFilePage](
		t, f.root, 200, get, f.prefix+"/discovery/files?adoption=held&adoption=waiting", nil,
	)

	if len(held.Items) != 10 {
		t.Errorf("%d files are listed", len(held.Items))
	}

	// It stood still since, and the next look takes it.
	f.execute(t, "UPDATE discovery_files SET latest_at = latest_at - interval '1 hour' WHERE path = 'moving.yml'")
	f.touch(t)
	f.become(t, 0, "moving.yml", generated.AdoptionPublished, "")

	// The dismissal is taken back, which is a reason to look again.
	expect[any](t, f.root, 200, post, f.prefix+"/discovery/dismissals", object{
		"fileIds": []uuid.UUID{f.found(t, 1, "refused.yml").ID}, "dismissed": false, "reason": "Ours",
	})
	f.become(t, 0, "refused.yml", generated.AdoptionPublished, "")
}

func TestManyNewFilesNeedAPerson(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopDirect, adopting())

	many := make([]protocol.Candidate, 51)

	for index := range many {
		many[index] = fresh(fmt.Sprintf("many/%d.yml", index), "a: 1\n")
	}

	f.discover(t, 0, many...)
	f.become(t, 0, "many/7.yml", generated.AdoptionHeld, "too_many_files")

	// Neither a change of one of them nor later files bring the others in, and the later ones are judged on their own.
	many[7] = fresh("many/7.yml", "a: 2\n")
	f.discover(t, 0, append(many[:10:10], fresh("single.yml", "a: 1\n"))...)
	f.become(t, 0, "single.yml", generated.AdoptionPublished, "")
	f.settled(t)
	f.become(t, 0, "many/7.yml", generated.AdoptionHeld, "too_many_files")

	if count := query[int](t, f, "SELECT count(*) FROM discovery_files WHERE adoption = 'published'"); count != 1 {
		t.Errorf("%d files were adopted", count)
	}
}

func TestFilesOfAProposal(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopProposal, adopting())
	f.discover(t, 0, fresh("a.yml", "a: 1\n"), fresh("b.yml", "b: 1\n"))

	first := f.become(t, 0, "a.yml", generated.AdoptionProposed, "")
	proposal := query[uuid.UUID](t, f, "SELECT id FROM proposals WHERE state = 'open'")

	if first.State != generated.DiscoveredImported || first.DraftID == nil {
		t.Errorf("file %+v", first)
	}

	f.become(t, 0, "b.yml", generated.AdoptionProposed, "")

	// A dismissed file leaves the proposal, and the other one stays in it.
	expect[any](t, f.root, 200, post, f.prefix+"/discovery/dismissals", object{
		"fileIds": []uuid.UUID{f.found(t, 0, "b.yml").ID}, "dismissed": true, "reason": "Not ours",
	})
	f.settled(t)

	for range 200 {
		if query[int](t, f, "SELECT count(*) FROM draft_changes WHERE draft_id = $1", *first.DraftID) == 1 {
			break
		}

		time.Sleep(50 * time.Millisecond)
	}

	if file := f.found(t, 0, "b.yml"); file.State != generated.DiscoveredDismissed || file.Adoption != nil {
		t.Errorf("file %+v", file)
	}

	address := f.prefix + "/proposals/" + proposal.String()

	expect[any](t, f.root, 200, post, address+"/reject", object{"comment": "No"})
	f.become(t, 0, "a.yml", generated.AdoptionRejected, "proposal_rejected")

	// The same content is not proposed again, and other content is.
	f.discover(t, 0, fresh("a.yml", "a: 1\n"), fresh("b.yml", "b: 1\n"))
	f.settled(t)
	f.become(t, 0, "a.yml", generated.AdoptionRejected, "proposal_rejected")
	f.discover(t, 0, fresh("a.yml", "a: 2\n"), fresh("b.yml", "b: 1\n"))
	f.become(t, 0, "a.yml", generated.AdoptionProposed, "")

	// Policy that no longer asks for the file takes it back out.
	f.policy(t, generated.LoopProposal)
	f.become(t, 0, "a.yml", "", "")
	f.settled(t)

	if count := query[int](t, f, "SELECT count(*) FROM proposals WHERE state = 'open'"); count != 0 {
		t.Errorf("%d open proposals", count)
	}

	f.policy(t, generated.LoopProposal, adopting())
	f.discover(t, 0, fresh("a.yml", "a: 2\n"), fresh("b.yml", "b: 1\n"))
	f.become(t, 0, "a.yml", generated.AdoptionProposed, "")

	proposal = query[uuid.UUID](t, f, "SELECT id FROM proposals WHERE state = 'open'")

	expect[any](t, f.root, 200, post, f.prefix+"/proposals/"+proposal.String()+"/publish", nil)
	f.become(t, 0, "a.yml", generated.AdoptionPublished, "")

	if f.own(t, "a.yml") != "file" || f.own(t, "b.yml") != "" {
		t.Error("the entries are wrong")
	}
}

func TestNewBinariesAreUploaded(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopDirect, adopting())
	f.discover(t, 0,
		listed("mods/new.jar", "binary", digest("arrived")), listed("mods/lost.jar", "binary", digest("lost")),
		fresh("text.yml", "a: 1\n"),
	)

	f.become(t, 0, "mods/new.jar", generated.AdoptionWaiting, "upload_pending")
	f.become(t, 0, "mods/lost.jar", generated.AdoptionWaiting, "upload_pending")
	f.become(t, 0, "text.yml", generated.AdoptionPublished, "")
	f.settled(t)

	if waiting := f.found(t, 0, "mods/new.jar"); waiting.Upload == nil ||
		waiting.Upload.State != generated.DiscoveredUploadWanted {
		t.Errorf("upload %+v", waiting.Upload)
	}

	f.execute(t, `UPDATE asset_requests SET state = 'failed', code = 'source_changed', finished_at = now()
		WHERE digest = $1`, digest("lost"))

	err := database.Transact(t.Context(), f.control.Pool, func(tx pgx.Tx) error {
		return loop.NewHandler(f.control.Pool, loop.Options{}).ResumeAssets(t.Context(), tx, f.space, digest("lost"))
	})

	if err != nil {
		t.Fatal(err)
	}

	f.become(t, 0, "mods/lost.jar", generated.AdoptionHeld, "upload_failed")
	f.store(t, f.app, "new.jar", "arrived")
	f.become(t, 0, "mods/new.jar", generated.AdoptionPublished, "")
	f.settled(t)

	if f.pinned(t, "mods/new.jar") != digest("arrived") || f.own(t, "mods/lost.jar") != "" {
		t.Error("the entries are wrong")
	}

	if count := query[int](t, f, "SELECT count(*) FROM asset_requests WHERE state = 'wanted'"); count != 0 {
		t.Errorf("%d requests are open", count)
	}

	// Without permission, nothing is uploaded any more.
	f.discover(t, 0, listed("mods/late.jar", "binary", digest("late")))
	f.become(t, 0, "mods/late.jar", generated.AdoptionWaiting, "upload_pending")
	f.settled(t)
	f.policy(t, generated.LoopDirect)
	f.become(t, 0, "mods/late.jar", "", "")
	f.settled(t)

	if count := query[int](t, f, "SELECT count(*) FROM asset_requests WHERE state = 'wanted'"); count != 0 {
		t.Errorf("%d requests are open", count)
	}
}

// A file reaches every environment only where the others let Loop make changes as well.
func TestNewFilesForEveryEnvironment(t *testing.T) {
	f := newFixture(t)
	shared := func(added *policy) { added.settings.Destination = new(generated.DestinationApplication) }

	f.policy(t, generated.LoopObserve)
	f.except(t, generated.LoopDirect, adopting(), shared)
	f.discover(t, 0, fresh("a.yml", "a: 1\n"))
	f.become(t, 0, "a.yml", generated.AdoptionHeld, "policy_mode")

	f.policy(t, generated.LoopProposal)
	f.except(t, generated.LoopDirect, adopting(), shared)
	f.become(t, 0, "a.yml", generated.AdoptionProposed, "")
}

func TestPersonKeepsTheirFile(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopObserve, adopting())
	f.discover(t, 0, fresh("a.yml", "a: 1\n"))

	file := f.become(t, 0, "a.yml", generated.AdoptionHeld, "policy_mode")

	taken := expect[generated.FileImportResult](t, f.root, 201, post, f.prefix+"/discovery/imports",
		object{"fileIds": []uuid.UUID{file.ID}, "environmentId": f.preview, "template": false})

	f.policy(t, generated.LoopDirect, adopting())
	f.become(t, 0, "a.yml", "", "")
	f.settled(t)

	if f.revisions(t) != 0 || taken.DraftID == nil || *f.found(t, 0, "a.yml").DraftID != *taken.DraftID {
		t.Error("Loop took a file that somebody had in a draft")
	}

	expect[any](t, f.root, 201, post, f.prefix+"/drafts/"+taken.DraftID.String()+"/publish", object{})
	f.settled(t)

	if file = f.become(t, 0, "a.yml", "", ""); file.State != generated.DiscoveredImported || f.revisions(t) != 0 {
		t.Errorf("file %+v", file)
	}
}

func TestAdoptionNeverNamesASecret(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopDirect, adopting())

	// An agent that is older than the rules of this server sends the value.
	f.discover(t, 0, fresh("careless.yml", "database:\n  password: hunter2hunter2\n"))
	f.become(t, 0, "careless.yml", generated.AdoptionHeld, "credentials_detected")
	f.settled(t)

	if logs := f.control.Logs.String(); strings.Contains(logs, "hunter2") {
		t.Error("the value was logged")
	}

	if count := query[int](t, f, "SELECT count(*) FROM draft_changes WHERE path = 'careless.yml'") + f.revisions(t); count != 0 {
		t.Error("the file reached a draft")
	}
}
