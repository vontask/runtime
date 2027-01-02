package assets_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/release"
)

func (f *fixture) files(t *testing.T, application uuid.UUID) []string {
	t.Helper()

	path := f.prefix + "/applications/" + application.String() + "/effective?environmentId=" + f.environment.String()
	effective := controltest.Expect[generated.Effective](t, f.root, 200, get, path, nil)

	var found []string

	for _, file := range effective.Files {
		found = append(found, fmt.Sprintf("%s %s", file.Path, file.Digest[:8]))
	}

	return found
}

func TestAssetEntriesInheritOverrideAndExclude(t *testing.T) {
	f := newFixture(t)

	f.publish(t, object{"scopeId": f.base, "kind": "variable", "path": "motd", "variable": object{"literal": "hello"}})

	plain := f.release(t, f.left)
	first := f.upload(t, f.base, "plugin.jar", []byte("first"))
	second := f.upload(t, f.base, "plugin.jar", []byte("second"))
	draft := f.draft(t, reference(f.base, "plugins/plugin.jar", first))

	preview := controltest.Expect[generated.Preview](t, f.root, 200, get, draft+"/preview", nil)

	if len(preview.Items) != 2 || preview.Items[0].AddedFiles != 1 {
		t.Fatalf("preview = %+v", preview)
	}

	controltest.Expect[any](t, f.root, 201, post, draft+"/publish", object{})

	f.publish(t,
		reference(f.left, "plugins/plugin.jar", second, object{"environmentId": f.environment}),
		object{"scopeId": f.right, "kind": "exclusion", "path": "plugins/plugin.jar"},
	)

	want := "plugins/plugin.jar " + digest([]byte("second"))[:8]

	if found := f.files(t, f.left); !slices.Equal(found, []string{want}) {
		t.Fatalf("left = %v", found)
	}

	if found := f.files(t, f.right); len(found) != 0 {
		t.Fatalf("right = %v", found)
	}

	built := f.release(t, f.left)
	path := f.prefix + "/releases/" + built.ID.String()
	response := f.root.Send(t, get, path+"/manifest", nil)

	if !contains(response.Body, digest([]byte("second"))) || !contains(response.Body, `"asset":true`) {
		t.Fatalf("manifest = %s", response.Body)
	}

	controltest.Refuse(t, f.root, "content_is_asset", get, path+"/content?path=plugins/plugin.jar", nil)

	// A release without assets keeps the format, and so the digest, it had before assets existed.
	if again := f.release(t, f.right); again.Digest == built.Digest {
		t.Fatal("the asset does not affect the release digest")
	}

	var format int

	check(t, f.control.Pool.QueryRow(t.Context(),
		"SELECT (convert_from(manifest, 'UTF8')::json->>'format')::int FROM releases WHERE id = $1", plain.ID).Scan(&format))

	if format != release.Format {
		t.Fatalf("format = %d", format)
	}

	controltest.Refuse(t, f.root, "asset_unavailable", put, f.draft(t)+"/changes",
		object{"scopeId": f.left, "kind": "asset", "path": "x.jar", "asset": object{"id": first.AssetID, "version": 99}})
}

// age moves every unreferenced version past its grace period.
func (f *fixture) age(t testing.TB) {
	t.Helper()

	f.execute(t, "UPDATE asset_versions SET unreferenced_at = now() - interval '1 year' WHERE unreferenced_at IS NOT NULL")
}

func (f *fixture) collect(t testing.TB) {
	t.Helper()

	check(t, f.handler.CollectAssets(t.Context()))
}

func (f *fixture) available(t testing.TB, version generated.AssetVersion) bool {
	t.Helper()

	status := f.root.Send(t, get, f.content(version), nil).Status

	if status != 200 && status != 404 {
		t.Fatalf("content returned %d", status)
	}

	return status == 200
}

func TestCollectionKeepsWhatAnythingReaches(t *testing.T) {
	f := newFixture(t)

	var versions []generated.AssetVersion

	for number := range 5 {
		versions = append(versions, f.upload(t, f.left, "plugin.jar", generate(byte(number), 100)))
	}

	// Version 1 is used by an old revision, 2 by a release, 3 by an open draft, 4 by nothing, and 5 is the newest.
	f.publish(t, reference(f.left, "a.jar", versions[0]))
	f.publish(t, reference(f.left, "a.jar", versions[1]))
	f.release(t, f.left)
	f.publish(t, object{"scopeId": f.left, "kind": "asset", "path": "a.jar", "delete": true})
	draft := f.draft(t, reference(f.left, "a.jar", versions[2]))

	expect := func(what string, want ...bool) {
		t.Helper()

		for index, version := range versions {
			if f.available(t, version) != want[index] {
				t.Errorf("%s: version %d available = %v", what, version.Version, !want[index])
			}
		}
	}

	f.collect(t)
	expect("within the grace period", true, true, true, true, true)

	f.age(t)
	f.collect(t)
	expect("after the grace period", true, true, true, false, true)

	if f.audited(t, "asset.collected") != 1 {
		t.Fatal("the deletion was not audited")
	}

	// The rule expires neither a release that is deployed nor one that a deployment could return to.
	controltest.Expect[any](t, f.root, 200, put, f.prefix+"/retention",
		object{"releaseCount": 1, "releaseDays": 1, "revisionCount": 1, "revisionDays": 1, "graceDays": 1})
	f.execute(t, "UPDATE releases SET created_at = now() - interval '1 year'")
	f.execute(t, "UPDATE revisions SET created_at = now() - interval '1 year'")

	f.collect(t)
	expect("with the newest release kept", true, true, true, false, true)

	f.age(t)
	f.collect(t)
	expect("after the old revision expired", false, true, true, false, true)

	built := controltest.Expect[generated.ReleasePage](t, f.root, 200, get, f.prefix+"/releases", nil).Items[0]
	f.release(t, f.left)
	controltest.Expect[any](t, f.root, 204, remove, draft, nil)

	f.collect(t)
	f.age(t)
	f.collect(t)
	expect("after the release expired", false, false, false, false, true)

	if f.audited(t, "release.expired") != 1 {
		t.Fatal("the expiry was not audited")
	}

	controltest.Expect[any](t, f.root, 200, put, f.prefix+"/applications/"+f.left.String()+"/targets/"+f.environment.String(),
		object{"replicas": 1, "provider": "files"})
	controltest.Refuse(t, f.root, "release_expired", post, f.prefix+"/deployments", object{"releaseId": built.ID})

	// The content can return, and an archived asset without references goes entirely.
	if restored := f.upload(t, f.left, "plugin.jar", generate(1, 100)); restored.Version != 6 || !f.available(t, restored) {
		t.Fatalf("restored = %+v", restored)
	}

	controltest.Expect[any](t, f.root, 204, remove, f.prefix+"/assets/"+versions[0].AssetID.String(), nil)

	f.collect(t)
	f.age(t)
	f.collect(t)

	if objects, _ := f.stored(t); objects != 0 {
		t.Fatalf("objects = %d", objects)
	}
}

func TestDeployedReleasesNeverExpire(t *testing.T) {
	f := newFixture(t)
	version := f.upload(t, f.left, "plugin.jar", []byte("deployed"))

	f.publish(t, reference(f.left, "a.jar", version))

	built := f.release(t, f.left)

	controltest.Expect[any](t, f.root, 200, put, f.prefix+"/applications/"+f.left.String()+"/targets/"+f.environment.String(),
		object{"replicas": 1, "provider": "files"})
	controltest.Expect[any](t, f.root, 201, post, f.prefix+"/deployments", object{"releaseId": built.ID})
	f.publish(t, object{"scopeId": f.left, "kind": "asset", "path": "a.jar", "delete": true})
	f.upload(t, f.left, "plugin.jar", []byte("newer"))

	for range 3 {
		f.release(t, f.left)
	}

	controltest.Expect[any](t, f.root, 200, put, f.prefix+"/retention",
		object{"releaseCount": 1, "revisionCount": 1, "graceDays": 1})

	f.collect(t)
	f.age(t)
	f.collect(t)

	if !f.available(t, version) || f.audited(t, "release.expired") != 0 {
		t.Fatal("collection removed what a deployment uses")
	}
}

func TestRestartsDoNotCountTowardsRetention(t *testing.T) {
	f := newFixture(t)
	version := f.upload(t, f.left, "plugin.jar", []byte("deployed"))

	f.publish(t, reference(f.left, "a.jar", version))

	built := f.release(t, f.left)

	controltest.Expect[any](t, f.root, 200, put, f.prefix+"/applications/"+f.left.String()+"/targets/"+f.environment.String(),
		object{"replicas": 1, "provider": "files"})
	controltest.Expect[any](t, f.root, 201, post, f.prefix+"/deployments", object{"releaseId": built.ID})
	f.publish(t, object{"scopeId": f.left, "kind": "asset", "path": "a.jar", "delete": true})
	f.upload(t, f.left, "plugin.jar", []byte("newer"))

	later := f.release(t, f.left)

	// Leave the deployment as the only thing that refers to the first release.
	f.execute(t, "UPDATE deployments SET state = 'succeeded', finished_at = now()")
	f.execute(t, "UPDATE targets SET active_release_id = '"+later.ID.String()+"'")
	f.execute(t, "UPDATE instances SET desired_release_id = '"+later.ID.String()+"'")

	record := func(kind string, prefix string) {
		f.execute(t, `INSERT INTO deployments (id, workspace_id, application_id, environment_id, release_id, release_digest,
				state, kind, author_kind, author_name, finished_at)
			SELECT ('ffffffff-ffff-7fff-bfff-`+prefix+`' || lpad(n::text, 4, '0'))::uuid, r.workspace_id, r.application_id,
				r.environment_id, r.id, r.digest, 'succeeded', '`+kind+`', 'system', 'test', now()
			FROM releases r, generate_series(1, 10) n WHERE r.id = '`+later.ID.String()+`'`)
	}

	controltest.Expect[any](t, f.root, 200, put, f.prefix+"/retention",
		object{"releaseCount": 1, "revisionCount": 1, "graceDays": 1})
	record("restart", "00000000")
	f.collect(t)

	if f.audited(t, "release.expired") != 0 {
		t.Fatal("ten restarts expired the release before them")
	}

	record("release", "00000001")
	f.collect(t)

	if f.audited(t, "release.expired") != 1 {
		t.Fatal("ten newer deployments did not expire the release before them")
	}
}

func TestRetentionNeedsPermission(t *testing.T) {
	f := newFixture(t)
	path := f.prefix + "/retention"
	rule := controltest.Expect[generated.ContentRetention](t, f.root, 200, get, path, nil)

	if rule.GraceDays != 14 || rule.ReleaseCount != nil || rule.RevisionCount != nil {
		t.Fatalf("rule = %+v", rule)
	}

	controltest.Expect[any](t, f.root, 200, put, path, object{"graceDays": 3, "releaseCount": 5})

	if saved := controltest.Expect[generated.ContentRetention](t, f.root, 200, get, path, nil); saved.GraceDays != 3 || *saved.ReleaseCount != 5 {
		t.Fatalf("saved = %+v", saved)
	}

	editor := f.member(t, "editor", "developer", f.base)

	if status := editor.Send(t, put, path, object{"graceDays": 1}).Status; status != 403 {
		t.Fatalf("an editor's change returned %d", status)
	}

	if status := f.root.Send(t, put, path, object{"graceDays": 0}).Status; status != 400 {
		t.Fatalf("no grace period returned %d", status)
	}

	if status := editor.Send(t, get, path+"/preview?graceDays=1", nil).Status; status != 200 {
		t.Fatalf("a preview returned %d", status)
	}

	if status := f.root.Send(t, get, path+"/preview?graceDays=0", nil).Status; status != 400 {
		t.Fatalf("a preview without a grace period returned %d", status)
	}

	if f.audited(t, "content_retention.updated") != 1 {
		t.Fatal("the change was not audited")
	}
}

// TestPreviewMatchesCollection predicts a rule's effect, applies the rule, and compares.
func TestPreviewMatchesCollection(t *testing.T) {
	f := newFixture(t)
	old, shared := generate(1, 1000), generate(2, 500)
	path := f.prefix + "/retention"

	expect := func(moment, query string, want generated.RetentionPreview) {
		t.Helper()

		if got := controltest.Expect[generated.RetentionPreview](t, f.root, 200, get, path+"/preview?"+query, nil); got != want {
			t.Fatalf("%s: preview = %+v, want %+v", moment, got, want)
		}
	}

	// The second asset still uses the shared content, so only the first version's bytes are ever freed.
	f.upload(t, f.right, "other.jar", shared)

	var versions []generated.AssetVersion

	for _, content := range [][]byte{old, shared, generate(3, 100)} {
		version := f.upload(t, f.left, "plugin.jar", content)
		versions = append(versions, version)

		f.publish(t, reference(f.left, "a.jar", version))
		f.release(t, f.left)
	}

	const strict = "releaseCount=1&revisionCount=1&graceDays=1"

	expect("without limits", "graceDays=1", generated.RetentionPreview{})
	expect("with old releases kept", "revisionCount=1&graceDays=1", generated.RetentionPreview{})
	expect("with old revisions kept", "releaseCount=1&graceDays=1", generated.RetentionPreview{Releases: 2})
	expect("with both limits", strict, generated.RetentionPreview{Releases: 2, Versions: 2, Size: 1000})

	if f.collect(t); f.audited(t, "release.expired") != 0 {
		t.Fatal("a preview changed the rule")
	}

	controltest.Expect[any](t, f.root, 200, put, path, object{"releaseCount": 1, "revisionCount": 1, "graceDays": 1})

	f.collect(t)
	expect("after the expiry", strict, generated.RetentionPreview{Versions: 2, Size: 1000})

	f.age(t)
	expect("after the grace period", strict, generated.RetentionPreview{Versions: 2, DueVersions: 2, Size: 1000})

	f.collect(t)
	expect("after the deletion", strict, generated.RetentionPreview{})

	if f.available(t, versions[0]) || f.available(t, versions[1]) || !f.available(t, versions[2]) {
		t.Fatal("the preview named other versions than collection deleted")
	}

	if released, expired := f.audited(t, "asset.collected"), f.audited(t, "release.expired"); released != 2 || expired != 2 {
		t.Fatalf("collected %d versions and %d releases", released, expired)
	}
}

// TestCollectionRacingPublication removes the grace period, so that nothing but locking protects a new reference.
func TestCollectionRacingPublication(t *testing.T) {
	f := newFixture(t)
	done := make(chan struct{})

	var collectors, writers sync.WaitGroup

	for range 3 {
		collectors.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
				}

				// Windows refuses to delete a file that another collector is deleting. The next round repeats it.
				if err := f.handler.CollectAssets(t.Context()); err != nil {
					t.Logf("collect: %v", err)
				}

				_, err := f.control.Pool.Exec(t.Context(), `
					WITH chosen AS (
						SELECT asset_id, version FROM asset_versions WHERE unreferenced_at > now() - interval '1 hour'
						ORDER BY asset_id, version FOR UPDATE SKIP LOCKED
					)
					UPDATE asset_versions v SET unreferenced_at = now() - interval '1 year'
					FROM chosen c WHERE v.asset_id = c.asset_id AND v.version = c.version`)

				if err != nil {
					t.Errorf("age: %v", err)

					return
				}

				// Without a pause, collectors on a busy machine win every round against the slower writers.
				time.Sleep(rand.N(50 * time.Millisecond))
			}
		})
	}

	var mutex sync.Mutex

	outcomes := map[string]int{}
	note := func(outcome string) {
		mutex.Lock()

		defer mutex.Unlock()

		outcomes[outcome]++
	}

	begun := time.Now()

	// Either side can win every round for a while, so the writers go on until both have won one.
	unfinished := func() bool {
		mutex.Lock()

		defer mutex.Unlock()

		passed := time.Since(begun)
		both := outcomes["published"] > 0 && outcomes["reference refused"] > 0

		return passed < 8*time.Second || (!both && passed < time.Minute)
	}

	for writer := range 4 {
		writers.Go(func() {
			scope := []uuid.UUID{f.left, f.right}[writer%2]
			name := fmt.Sprintf("plugin-%d.jar", writer)

			for round := 0; unfinished(); round++ {
				// A fast machine publishes more often here than one account may.
				f.execute(t, "DELETE FROM usage_windows")

				// Two writers share content, so an object is collected through one while it is published through the other.
				old := f.upload(t, scope, name, fmt.Appendf(nil, "content %d %d", writer/2, round))

				f.upload(t, scope, name, fmt.Appendf(nil, "newest %d %d", writer, round))

				draft := controltest.Expect[generated.Draft](t, f.root, 201, post, f.prefix+"/drafts", object{"title": "Race"})
				path := f.prefix + "/drafts/" + draft.ID.String()
				change := reference(scope, name, old)

				if response := f.root.Send(t, put, path+"/changes", change); response.Status != 200 {
					note("reference refused")

					continue
				}

				if response := f.root.Send(t, post, path+"/publish", object{}); response.Status != 201 {
					note(fmt.Sprintf("publication returned %d", response.Status))
					t.Errorf("publish: %s", response.Body)

					continue
				}

				if !f.available(t, old) {
					t.Errorf("writer %d round %d: a published version lost its content", writer, round)
				}

				built := f.root.Send(t, post, f.prefix+"/releases", object{"applicationId": scope, "environmentId": f.environment})

				if built.Status != 201 {
					t.Errorf("release: %s", built.Body)
				}

				note("published")
			}
		})
	}

	writers.Wait()
	close(done)
	collectors.Wait()
	f.collect(t)

	// An upload whose content was already stored leaves its own copy until the next cleaning.
	for f.count(t, "SELECT count(*) FROM transfers WHERE object_key IS NOT NULL OR finished_at IS NULL") > 0 {
		check(t, f.core.Clean(t.Context()))
	}

	lost := f.count(t, `
		SELECT count(*) FROM release_assets u JOIN asset_versions v ON v.asset_id = u.asset_id AND v.version = u.version
		LEFT JOIN asset_objects o ON o.id = v.object_id AND o.discarded_at IS NULL WHERE o.id IS NULL`)
	lost += f.count(t, `
		SELECT count(*) FROM entry_versions u JOIN asset_versions v ON v.asset_id = u.asset_id AND v.version = u.asset_version
		LEFT JOIN asset_objects o ON o.id = v.object_id AND o.discarded_at IS NULL WHERE o.id IS NULL`)

	if lost != 0 {
		t.Fatalf("%d references lost their content", lost)
	}

	live := f.count(t, "SELECT count(*) FROM asset_objects WHERE discarded_at IS NULL")

	if objects, _ := f.stored(t); objects != live {
		t.Fatalf("storage holds %d objects, the database %d", objects, live)
	}

	collected := f.audited(t, "asset.collected")

	if outcomes["published"] == 0 || outcomes["reference refused"] == 0 || collected == 0 {
		t.Fatalf("the race did not happen: %v, collected %d", outcomes, collected)
	}

	t.Logf("%v, collected %d", outcomes, collected)
}

// A backup of the control plane may have copied the database just before an asset was discarded.
func TestCollectionWaitsForABackupOfTheControlPlane(t *testing.T) {
	f := newFixture(t)
	version := f.upload(t, f.left, "plugin.jar", generate(1, 1000))

	_, err := f.control.Pool.Exec(t.Context(), `
		INSERT INTO recovery_runs (id, destination, cause, state, backup_id, lease_id, leased_until, author_kind, author_name)
		VALUES ($1, 'command', 'command', 'running', $1, $1, now() + interval '1 hour', 'system', 'test')`, version.AssetID)
	check(t, err)

	_, err = f.control.Pool.Exec(t.Context(), "TRUNCATE asset_uploads, asset_versions CASCADE")
	check(t, err)

	_, err = f.control.Pool.Exec(t.Context(), "UPDATE asset_objects SET discarded_at = now()")
	check(t, err)
	check(t, f.handler.CollectAssets(t.Context()))

	if objects := f.count(t, "SELECT count(*) FROM asset_objects"); objects != 1 {
		t.Fatal("an asset was deleted during a backup")
	}

	_, err = f.control.Pool.Exec(t.Context(), "UPDATE recovery_runs SET leased_until = now() - interval '1 second'")
	check(t, err)
	check(t, f.handler.CollectAssets(t.Context()))

	if objects := f.count(t, "SELECT count(*) FROM asset_objects"); objects != 0 {
		t.Fatal("an abandoned backup must not keep assets")
	}
}
