package transfers_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/assets"
	"github.com/vontask/runtime/internal/control/bundles"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

// wish describes a file of an instance as a feature of the server would request it.
func (f *fixture) wish(node *node, path, name string, content []byte) assets.Wish {
	return assets.Wish{
		Workspace: f.workspace.ID, Holder: "test", Reference: uuid.New(), Instance: node.instance,
		Placement: node.placement, Path: path, Digest: digest(content), Size: int64(len(content)),
		Scope: node.scope, Name: name,
	}
}

func (f *fixture) request(author access.Principal, wish assets.Wish) error {
	ctx := access.Attach(f.Context(), author)

	return pgx.BeginFunc(ctx, f.control.Pool, func(tx pgx.Tx) error {
		_, err := f.content.RequestContent(ctx, tx, wish)

		return err
	})
}

// demand gives an agent the mandate that the server's policy bundle would carry.
func (f *fixture) demand(node *node, change ...func(*protocol.Mandate)) {
	f.Helper()

	wanted, err := f.content.ListWanted(f.Context(), f.control.Pool, node.id)
	check(f, err)

	mandate := protocol.Mandate{
		InstanceID: node.instance.String(), Placement: node.placement, Uploads: wanted[node.instance],
		Rules: []protocol.LoopRule{{Mode: protocol.LoopObserve, Assets: true}},
	}

	for _, apply := range change {
		apply(&mandate)
	}

	node.process.Demand([]protocol.Mandate{mandate})
}

func (f *fixture) errand(wish assets.Wish) assets.Errand {
	f.Helper()

	found, err := f.content.FindContent(f.Context(), f.control.Pool, wish.Workspace, wish.Holder, wish.Reference)
	check(f, err)

	if found == nil {
		f.Fatal("the request is unknown")
	}

	return *found
}

func (f *fixture) settle(wish assets.Wish, patience time.Duration) assets.Errand {
	f.Helper()

	f.await("the end of the request", patience, func() bool { return !f.errand(wish).Open() })

	return f.errand(wish)
}

func (f *fixture) version(found assets.Errand) generated.AssetVersion {
	f.Helper()

	if found.Published == nil {
		f.Fatalf("the content was not published: %q", found.Code)
	}

	for _, version := range controltest.Expect[generated.AssetVersionPage](
		f, f.root, 200, get, f.prefix+"/assets/"+found.Published.Asset.String()+"/versions", nil,
	).Items {
		if version.Version == found.Published.Version {
			return version
		}
	}

	f.Fatal("the version is not listed")

	return generated.AssetVersion{}
}

func (f *fixture) moving() (uuid.UUID, int64) {
	f.Helper()

	var id uuid.UUID
	var received int64

	_ = f.control.Pool.QueryRow(f.Context(),
		"SELECT id, received FROM transfers WHERE purpose = 'asset' AND finished_at IS NULL").Scan(&id, &received)

	return id, received
}

func TestLiveFileBecomesAnAsset(t *testing.T) {
	f := newFixture(t)
	left := f.place("left", f.control.URL, 0, 0)
	right := f.place("right", f.control.URL, 0, 0)
	content := generate(1, 2*partSize+5)

	for _, node := range []*node{left, right} {
		check(t, os.WriteFile(node.path("Plugin.jar"), content, 0o600))
	}

	first, second := f.wish(left, "Plugin.jar", "Plugin.jar", content), f.wish(right, "Plugin.jar", "Plugin.jar", content)
	check(t, f.request(access.System, first))
	check(t, f.request(f.author, second))
	f.demand(left)
	f.demand(right)

	for node, wish := range map[*node]assets.Wish{left: first, right: second} {
		version := f.version(f.settle(wish, time.Minute))

		if version.SourceInstanceID == nil || *version.SourceInstanceID != node.instance || !version.Available ||
			version.Digest != wish.Digest {
			t.Fatalf("version of %s = %+v", node.name, version)
		}

		stored := f.root.Send(t, get, f.prefix+"/assets/"+version.AssetID.String()+"/versions/1/content", nil)

		if !bytes.Equal(stored.Body, content) {
			t.Fatal("the stored content is not the file")
		}
	}

	if count := f.count("SELECT count(*) FROM transfers WHERE purpose = 'asset'"); count != 1 {
		t.Fatalf("equal files were sent %d times", count)
	}

	if count := f.count("SELECT count(*) FROM asset_objects"); count != 1 {
		t.Fatalf("equal files were stored %d times", count)
	}

	if count := f.count(`SELECT count(*) FROM audits WHERE action = 'asset.requested' OR
		(action = 'asset.published' AND details ? 'sourceInstanceId')`); count != 4 {
		t.Fatalf("%d records were written", count)
	}

	// Content that the workspace holds needs no agent.
	third := f.wish(left, "elsewhere.jar", "copy.jar", content)
	check(t, f.request(access.System, third))
	f.version(f.errand(third))

	// Nobody chose to keep the versions, so the retention of assets collects them.
	check(t, f.content.CollectAssets(t.Context()))
	f.execute("UPDATE asset_versions SET unreferenced_at = now() - interval '1 year' WHERE unreferenced_at IS NOT NULL")
	check(t, f.content.CollectAssets(t.Context()))

	if count := f.count("SELECT count(*) FROM asset_versions WHERE object_id IS NOT NULL"); count != 0 {
		t.Fatalf("%d unused versions were kept", count)
	}
}

func TestLiveUploadSurvivesInterruptions(t *testing.T) {
	f := newFixture(t)
	left := f.place("left", f.control.URL, 0, 0)
	content := generate(2, 6*partSize+1)

	check(t, os.WriteFile(left.path("world.bin"), content, 0o600))
	left.stop()
	left.pace = 12 << 20
	left.start("")

	wish := f.wish(left, "world.bin", "world.bin", content)
	check(t, f.request(access.System, wish))
	f.demand(left)
	f.await("progress", time.Minute, func() bool { _, received := f.moving(); return received > 0 })

	id, before := f.moving()

	// People neither see nor steer such an upload as one of their own.
	if open := controltest.Expect[generated.UploadPage](t, f.root, 200, get, f.prefix+"/uploads", nil); len(open.Items) != 0 {
		t.Fatalf("uploads = %+v", open.Items)
	}

	left.line.sever()
	left.stop()
	left.start("")
	f.demand(left)

	if version := f.version(f.settle(wish, 2*time.Minute)); version.Digest != wish.Digest {
		t.Fatalf("version = %+v", version)
	}

	found := f.show(id)

	if found.State != "succeeded" || before == 0 {
		t.Fatalf("the transfer began again: %+v", found)
	}

	if count := f.count("SELECT count(*) FROM transfers WHERE purpose = 'asset'"); count != 1 {
		t.Fatalf("%d transfers were needed", count)
	}
}

func TestLiveUploadGivesUp(t *testing.T) {
	f := newFixture(t)
	left := f.place("left", f.control.URL, 0, 0)

	t.Run("when the file changes during the upload", func(t *testing.T) {
		content := generate(3, 9*partSize)
		check(t, os.WriteFile(left.path("changing.bin"), content, 0o600))
		left.stop()
		left.pace = 12 << 20
		left.start("")

		wish := f.wish(left, "changing.bin", "changing.bin", content)
		check(t, f.request(access.System, wish))
		f.demand(left)
		f.await("progress", time.Minute, func() bool { _, received := f.moving(); return received > 0 })
		check(t, os.WriteFile(left.path("changing.bin"), generate(4, 9*partSize), 0o600))

		if found := f.settle(wish, time.Minute); found.Code != "source_changed" || found.Published != nil {
			t.Fatalf("request = %+v", found)
		}

		left.stop()
		left.pace = 0
		left.start("")
	})

	content := []byte("binary\x00content")
	check(t, os.WriteFile(left.path("plain.bin"), content, 0o600))

	t.Run("when the policy leaves the file out", func(t *testing.T) {
		wish := f.wish(left, "plain.bin", "plain.bin", content)
		check(t, f.request(access.System, wish))
		f.demand(left, func(mandate *protocol.Mandate) {
			mandate.Rules = slices.Insert(mandate.Rules, 0, protocol.LoopRule{Pattern: "*.bin", Mode: protocol.LoopObserve})
		})

		if found := f.settle(wish, time.Minute); found.Code != "policy_excluded" {
			t.Fatalf("request = %+v", found)
		}
	})

	t.Run("when the path is a link", func(t *testing.T) {
		if err := os.Symlink(left.path("plain.bin"), left.path("link.bin")); err != nil {
			t.Skip("links need a privilege on this machine")
		}

		wish := f.wish(left, "link.bin", "link.bin", content)
		check(t, f.request(access.System, wish))
		f.demand(left)

		if found := f.settle(wish, time.Minute); found.Published != nil || found.Code == "" {
			t.Fatalf("request = %+v", found)
		}
	})

	t.Run("when the author loses the permission", func(t *testing.T) {
		_, grant := f.member("worker", "operator", f.workspace.RootScopeID)
		f.member("reader", "viewer", f.workspace.RootScopeID)

		wish := f.wish(left, "plain.bin", "plain.bin", content)

		if err := f.request(f.principal("reader@example.com"), wish); err == nil {
			t.Fatal("somebody without the permission could request a file")
		}

		check(t, f.request(f.principal("worker@example.com"), wish))
		f.expect(f.root, 204, remove, "/grants/"+grant.String(), nil)
		f.demand(left)

		if found := f.settle(wish, time.Minute); found.Code != "forbidden" {
			t.Fatalf("request = %+v", found)
		}
	})

	t.Run("when nobody wants it any more", func(t *testing.T) {
		wish := f.wish(left, "plain.bin", "plain.bin", content)
		check(t, f.request(access.System, wish))
		check(t, pgx.BeginFunc(t.Context(), f.control.Pool, func(tx pgx.Tx) error {
			return f.content.WithdrawContent(t.Context(), tx, wish.Workspace, wish.Holder, wish.Reference)
		}))

		wanted, err := f.content.ListWanted(t.Context(), f.control.Pool, left.id)
		check(t, err)

		if len(wanted) != 0 || f.errand(wish).Open() {
			t.Fatalf("wanted = %v", wanted)
		}
	})

	if count := f.count("SELECT count(*) FROM asset_versions"); count != 0 {
		t.Fatalf("%d versions were published", count)
	}
}

func TestLiveUploadRespectsProtectedPaths(t *testing.T) {
	f := newFixture(t)
	left := f.place("left", f.control.URL, 0, 0)
	content := []byte("binary\x00content")

	check(t, os.WriteFile(left.path("hidden.bin"), content, 0o600))
	check(t, os.WriteFile(left.path("plain.bin"), content, 0o600))
	f.member("worker", "operator", f.workspace.RootScopeID)
	f.expect(f.root, 201, post, "/policies", map[string]any{
		"kind": "protected", "scopeId": f.workspace.RootScopeID, "path": "hidden.bin",
		"settings": map[string]any{
			"mandatory": true, "approvals": 0, "separateAuthors": false, "separatePublisher": false,
		},
	})

	author := f.principal("worker@example.com")

	if err := f.request(author, f.wish(left, "hidden.bin", "hidden.bin", content)); err == nil {
		t.Fatal("a protected file could be requested")
	}

	wish := f.wish(left, "plain.bin", "plain.bin", content)
	check(t, f.request(author, wish))
	f.demand(left)

	if found := f.settle(wish, time.Minute); found.Published == nil {
		t.Fatalf("request = %+v", found)
	}
}

func TestLiveUploadLeavesSecretsBehind(t *testing.T) {
	f := newFixture(t)
	left := f.place("left", f.control.URL, 0, 0)
	const value = "correct-horse-battery-staple"

	secret := controltest.Expect[generated.Secret](t, f.root, 201, post, f.prefix+"/secrets",
		object{"scopeId": left.scope, "name": "token", "value": value})
	draft := controltest.Expect[generated.Draft](t, f.root, 201, post, f.prefix+"/drafts", object{"title": "Secret"})
	path := "/drafts/" + draft.ID.String()

	for _, change := range []object{
		{"scopeId": left.scope, "kind": "variable", "path": "token", "variable": object{"secret": object{"id": secret.ID}}},
		{"scopeId": left.scope, "kind": "file", "path": "a.txt", "file": object{"text": "${token}", "template": true}},
	} {
		f.expect(f.root, 200, put, path+"/changes", change)
	}

	f.expect(f.root, 201, post, path+"/publish", object{})

	release := controltest.Expect[generated.Release](t, f.root, 201, post, f.prefix+"/releases",
		object{"applicationId": left.scope, "environmentId": f.environment})
	deployment := controltest.Expect[generated.Deployment](
		t, f.root, 201, post, f.prefix+"/deployments", object{"releaseId": release.ID},
	)

	f.await("deployment", time.Minute, func() bool {
		return f.count("SELECT count(*) FROM deployments WHERE id = $1 AND state = 'succeeded'", deployment.ID) == 1
	})

	// The value crosses the limit between two reads of the search.
	content := generate(5, partSize+(4<<20))
	copy(content[(1<<20)-9:], value)
	check(t, os.WriteFile(left.path("cache.bin"), content, 0o600))

	wish := f.wish(left, "cache.bin", "cache.bin", content)
	check(t, f.request(access.System, wish))
	f.demand(left)

	if found := f.settle(wish, time.Minute); found.Code != "secret_present" {
		t.Fatalf("request = %+v", found)
	}

	if count := f.count("SELECT count(*) FROM transfers WHERE purpose = 'asset' AND received > 0"); count != 0 {
		t.Fatal("a part of a file with a secret left the machine")
	}
}

// offer speaks for the agent on the endpoint for wanted files.
func (i *impostor) offer(node *node, instance uuid.UUID, file protocol.WantedFile) (int, string) {
	i.Helper()

	encoded, err := json.Marshal(protocol.UploadOffer{
		InstanceID: instance.String(), Placement: node.placement, WantedFile: file,
	})
	check(i, err)
	request, err := http.NewRequestWithContext(i.Context(), post, i.server+protocol.PathUploads, bytes.NewReader(encoded))
	check(i, err)
	request.Header.Set("Authorization", "Bearer "+i.credential)
	request.Header.Set(protocol.HeaderVersion, number(protocol.Version))

	return answer(http.DefaultClient.Do(request))
}

func TestAgentUploadsOnlyWhatWasRequested(t *testing.T) {
	f := newFixture(t)
	left := f.place("left", f.control.URL, 0, 0)
	right := f.place("right", f.control.URL, 0, 0)
	content := generate(6, partSize+1)
	mine, other := f.wish(left, "a.bin", "a.bin", content), f.wish(right, "b.bin", "b.bin", []byte("other"))
	check(t, f.request(access.System, mine))
	check(t, f.request(access.System, other))

	file := protocol.WantedFile{Path: mine.Path, Digest: mine.Digest, Size: mine.Size}
	i := f.impersonate(left)

	for name, change := range map[string]func(*protocol.WantedFile, *uuid.UUID){
		"another path":     func(file *protocol.WantedFile, _ *uuid.UUID) { file.Path = "c.bin" },
		"another digest":   func(file *protocol.WantedFile, _ *uuid.UUID) { file.Digest = digest([]byte("x")) },
		"another size":     func(file *protocol.WantedFile, _ *uuid.UUID) { file.Size++ },
		"another instance": func(_ *protocol.WantedFile, instance *uuid.UUID) { *instance = right.instance },
		"a foreign file": func(file *protocol.WantedFile, instance *uuid.UUID) {
			*file, *instance = protocol.WantedFile{Path: other.Path, Digest: other.Digest, Size: other.Size}, right.instance
		},
	} {
		wrong, instance := file, left.instance
		change(&wrong, &instance)

		if status, code := i.offer(left, instance, wrong); status != 404 || code != "not_found" {
			t.Fatalf("%s: %d %s", name, status, code)
		}
	}

	if count := f.count("SELECT count(*) FROM transfers"); count != 0 {
		t.Fatalf("%d transfers began", count)
	}

	if status, code := i.offer(left, left.instance, file); status != 200 {
		t.Fatalf("the wanted file: %d %s", status, code)
	}

	// Every part is what its own digest says, but together they are not what the server asked for.
	claimed := i.claim()
	forged := generate(7, partSize+1)

	for _, offset := range []int64{0, partSize} {
		part := forged[offset:min(offset+partSize, int64(len(forged)))]

		if status, code := i.deliver(claimed, offset, part, digest(part)); status != 204 {
			t.Fatalf("part at %d: %d %s", offset, status, code)
		}
	}

	if found := f.settle(mine, time.Minute); found.Code != "digest_mismatch" || found.Published != nil {
		t.Fatalf("request = %+v", found)
	}

	if count := f.count("SELECT count(*) FROM asset_versions"); count != 0 {
		t.Fatal("tampered content was published")
	}

	// The same agent cannot use what it is no longer asked for.
	if status, _ := i.offer(left, left.instance, file); status != 404 {
		t.Fatalf("a settled request was accepted: %d", status)
	}
}

func TestAbandonedLiveUploadGivesWay(t *testing.T) {
	f := newFixture(t)
	left := f.place("left", f.control.URL, 0, 0)
	right := f.place("right", f.control.URL, 0, 0)
	content := generate(8, partSize+1)

	check(t, os.WriteFile(right.path("a.bin"), content, 0o600))

	first, second := f.wish(left, "a.bin", "a.bin", content), f.wish(right, "a.bin", "a.bin", content)
	check(t, f.request(access.System, first))
	check(t, f.request(access.System, second))

	i := f.impersonate(left)
	file := protocol.WantedFile{Path: first.Path, Digest: first.Digest, Size: first.Size}

	if status, code := i.offer(left, left.instance, file); status != 200 {
		t.Fatalf("offer: %d %s", status, code)
	}

	f.execute("UPDATE transfers SET progressed_at = now() - interval '1 hour'")
	f.execute("UPDATE agents SET reported_at = now() - interval '1 hour' WHERE id = $1", left.id)
	f.demand(right)

	// Both are settled by the copy of the second instance.
	for _, wish := range []assets.Wish{second, first} {
		f.version(f.settle(wish, time.Minute))
	}
}

// mandate returns what the stored policy bundle of an agent holds for its instance, or nil.
func (f *fixture) mandate(node *node) *protocol.Mandate {
	f.Helper()

	var payload []byte

	err := f.control.Pool.QueryRow(f.Context(),
		"SELECT payload FROM policy_bundles WHERE agent_id = $1 AND version > 0", node.id).Scan(&payload)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}

	check(f, err)

	var bundle protocol.PolicyBundle

	check(f, json.Unmarshal(payload, &bundle))

	for _, mandate := range bundle.Mandates {
		if mandate.InstanceID == node.instance.String() {
			return &mandate
		}
	}

	return nil
}

func TestLiveUploadsAreWantedThroughPolicyBundles(t *testing.T) {
	f := newFixture(t)
	left := f.place("left", f.control.URL, 0, 0)
	early, late := []byte("the first plugin"), []byte("the second plugin")

	check(t, os.WriteFile(left.path("early.jar"), early, 0o600))
	check(t, os.WriteFile(left.path("late.jar"), late, 0o600))

	first := f.wish(left, "early.jar", "early.jar", early)
	check(t, f.request(access.System, first))

	if f.mandate(left) != nil {
		t.Fatal("an instance without a policy has a mandate")
	}

	controltest.Expect[generated.Policy](t, f.root, 201, post, f.prefix+"/policies", object{
		"kind": "loop", "scopeId": f.workspace.RootScopeID, "settings": object{
			"mandatory": false, "approvals": 0, "separateAuthors": false, "separatePublisher": false,
			"loop": object{"mode": "observe", "assets": true},
		},
	})

	// The next report of the agent makes the server issue the bundle.
	f.await("the bundle", time.Minute, func() bool { return f.mandate(left) != nil })

	if wanted := f.mandate(left).Uploads; len(wanted) != 1 || wanted[0].Digest != first.Digest {
		t.Fatalf("wanted = %+v", wanted)
	}

	issuer := bundles.NewHandler(f.control.Pool, nil)
	issuer.Register(bundles.DecideUploads(f.content))
	f.content.Announce(issuer)

	second := f.wish(left, "late.jar", "late.jar", late)
	check(t, f.request(access.System, second))

	mandate := f.mandate(left)

	if len(mandate.Uploads) != 2 {
		t.Fatalf("wanted after a request = %+v", mandate.Uploads)
	}

	left.process.Demand([]protocol.Mandate{*mandate})
	f.version(f.settle(first, time.Minute))
	f.version(f.settle(second, time.Minute))
}
