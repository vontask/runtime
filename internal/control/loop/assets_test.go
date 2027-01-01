package loop_test

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/loop"
	"github.com/vontask/runtime/internal/protocol"
)

func digest(content string) string {
	sum := sha256.Sum256([]byte(content))

	return hex.EncodeToString(sum[:])
}

func binaries(added *policy) {
	added.settings.Assets = new(true)
}

// swap reports that an instance holds another binary at a managed path.
func (f *fixture) swap(t *testing.T, instance int, path, content string) generated.LoopChange {
	t.Helper()

	return f.spot(t, instance, protocol.Change{
		Path: path, Form: protocol.FormAsset, Digest: digest(content), Size: int64(len(content)),
	})
}

// succeed reports that a managed binary is gone and that another version lies beside it.
func (f *fixture) succeed(t *testing.T, instance int, former, latter, content string) generated.LoopChange {
	t.Helper()

	return f.spot(t, instance, protocol.Change{
		Path: former, Form: protocol.FormMissing,
		Successor: &protocol.Successor{Path: latter, Digest: digest(content), Size: int64(len(content))},
	})
}

func (f *fixture) spot(t *testing.T, instance int, change protocol.Change) generated.LoopChange {
	t.Helper()

	change.Count, change.Origin = 1, protocol.Origin{Kind: "unknown"}
	change.First, change.Latest = time.Now(), time.Now()

	observed := f.observation(t, f.instances[instance], nil)
	observed.Changes = []protocol.Change{change}

	if receipt := f.report(t, observed); len(receipt.Accepted) != 1 {
		t.Fatalf("receipt %+v", receipt)
	}

	f.pass(t)

	return f.latest(t, instance, change.Path)
}

func (f *fixture) requests(t *testing.T, state string) int {
	t.Helper()

	return query[int](t, f, "SELECT count(*) FROM asset_requests WHERE holder = 'loop' AND state = $1", state)
}

// pinned returns the digest of the binary that the application's own entry in the environment refers to.
func (f *fixture) pinned(t *testing.T, path string) string {
	t.Helper()

	return query[string](t, f, `SELECT coalesce((
		SELECT v.digest FROM entries e JOIN entry_versions x ON x.entry_id = e.id AND x.revision = e.revision
		JOIN asset_versions v ON v.asset_id = x.asset_id AND v.version = x.asset_version
		WHERE e.scope_id = $1 AND e.environment_id = $2 AND e.path = $3 AND NOT x.deleted), '')`, f.app, f.preview, path)
}

func TestBinaryBecomesAnAssetOnceItHasArrived(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopDirect, binaries)
	f.manage(t, "mods/tool.jar", "released")

	first, second := f.swap(t, 0, "mods/tool.jar", "changed"), f.swap(t, 1, "mods/tool.jar", "changed")

	for _, change := range []generated.LoopChange{first, second} {
		held := f.reach(t, change.ID, generated.LoopHeld, "upload_pending")

		if held.Digest == nil || *held.Digest != digest("changed") {
			t.Errorf("change %+v", held)
		}
	}

	f.settled(t)

	if shown := f.change(t, first.ID).Upload; shown == nil || shown.State != generated.LoopUploadWanted {
		t.Errorf("upload %+v", shown)
	}

	if count := f.requests(t, "wanted"); count != 2 {
		t.Errorf("%d requests", count)
	}

	// The same content arrives in another way, which satisfies both instances.
	f.store(t, f.app, "tool.jar", "changed")

	f.reach(t, first.ID, generated.LoopPublished, "")
	f.reach(t, second.ID, generated.LoopPublished, "")

	if f.pinned(t, "mods/tool.jar") != digest("changed") || f.revisions(t) != 1 {
		t.Errorf("entry %q after %d revisions", f.pinned(t, "mods/tool.jar"), f.revisions(t))
	}

	if count := query[int](t, f, "SELECT count(*) FROM asset_versions"); count != 2 {
		t.Errorf("%d versions", count)
	}

	// Editing the file again before a deployment is no conflict with the source that the first edit led to.
	f.store(t, f.app, "tool.jar", "again")
	f.reach(t, f.swap(t, 0, "mods/tool.jar", "again").ID, generated.LoopPublished, "")
}

func TestBinariesNeedTheirOwnPermission(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopDirect)
	f.manage(t, "mods/tool.jar", "released")

	change := f.swap(t, 0, "mods/tool.jar", "changed")

	f.settled(t)
	f.reach(t, change.ID, generated.LoopObserved, "")

	// Permission that is withdrawn while an upload waits ends the request.
	f.policy(t, generated.LoopDirect, binaries)
	f.reach(t, change.ID, generated.LoopHeld, "upload_pending")
	f.settled(t)

	if count := f.requests(t, "wanted"); count != 1 {
		t.Fatalf("%d requests", count)
	}

	f.policy(t, generated.LoopDirect)
	f.reach(t, change.ID, generated.LoopObserved, "")
	f.settled(t)

	if wanted, withdrawn := f.requests(t, "wanted"), f.requests(t, "withdrawn"); wanted != 0 || withdrawn != 1 {
		t.Errorf("%d requests are open and %d withdrawn", wanted, withdrawn)
	}
}

func TestFailedUploadHoldsBackOnlyItsOwnFile(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopDirect, binaries)
	f.manage(t, "mods/tool.jar", "released")

	change := f.swap(t, 0, "mods/tool.jar", "changed")

	f.reach(t, change.ID, generated.LoopHeld, "upload_pending")
	f.settled(t)
	f.execute(t, "UPDATE asset_requests SET state = 'failed', code = 'source_changed', finished_at = now()")

	err := database.Transact(t.Context(), f.control.Pool, func(tx pgx.Tx) error {
		return loop.NewHandler(f.control.Pool, loop.Options{}).ResumeAssets(t.Context(), tx, f.space, digest("changed"))
	})

	if err != nil {
		t.Fatal(err)
	}

	failed := f.reach(t, change.ID, generated.LoopHeld, "upload_failed")

	if failed.Upload == nil || failed.Upload.State != generated.LoopUploadFailed || failed.Upload.Code == nil {
		t.Errorf("upload %+v", failed.Upload)
	}

	f.reach(t, f.edit(t, 0, "notes.txt", "one\ntwo\n3\nfour\nfive\n").ID, generated.LoopPublished, "")
	f.settled(t)

	if f.requests(t, "wanted") != 0 {
		t.Error("the upload was requested again without a reason")
	}

	f.decide(t, f.root, "retry", change.ID)
	f.pass(t)
	f.reach(t, change.ID, generated.LoopHeld, "upload_pending")
	f.settled(t)

	if f.requests(t, "wanted") != 1 {
		t.Error("the upload was not requested again")
	}
}

func TestDivergentBinariesAreNotUploaded(t *testing.T) {
	f := newFixture(t)

	f.manage(t, "mods/tool.jar", "released")

	first, second := f.swap(t, 0, "mods/tool.jar", "one"), f.swap(t, 1, "mods/tool.jar", "two")

	f.policy(t, generated.LoopDirect, binaries)
	f.reach(t, first.ID, generated.LoopConflict, "instances_diverge")
	f.reach(t, second.ID, generated.LoopConflict, "instances_diverge")
	f.settled(t)

	if count := f.requests(t, "wanted"); count != 0 {
		t.Errorf("%d requests", count)
	}

	// A person chooses one of them, whose bytes are only requested then.
	verdict := f.decide(t, f.root, "publish", first.ID)[0]

	if verdict.Accepted || verdict.Code == nil || *verdict.Code != "upload_pending" {
		t.Fatalf("verdict %+v", verdict)
	}

	f.settled(t)

	if count := f.requests(t, "wanted"); count != 1 {
		t.Errorf("%d requests", count)
	}

	f.store(t, f.app, "tool.jar", "one")

	for range 200 {
		if f.requests(t, "stored") == 1 {
			break
		}

		time.Sleep(50 * time.Millisecond)
	}

	if verdict = f.decide(t, f.root, "publish", first.ID)[0]; !verdict.Accepted {
		t.Fatalf("verdict %+v", verdict)
	}

	if f.pinned(t, "mods/tool.jar") != digest("one") {
		t.Errorf("entry %q", f.pinned(t, "mods/tool.jar"))
	}
}

// Credentials that somebody has to decide about keep an uploaded binary out of configuration, and a decision resumes it.
func TestUploadedBinaryWithCredentials(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopDirect, binaries)
	f.manage(t, "mods/tool.jar", "released")

	stored := f.store(t, f.app, "tool.jar", "changed")

	f.execute(t, `UPDATE asset_versions SET examination = 'held', findings = $3 WHERE asset_id = $1 AND version = $2`,
		stored.AssetID, stored.Version,
		`[{"id":"a1","path":"tool.yml","kind":"name","confidence":"likely","key":["password"],"extractable":false,"whole":false}]`)

	change := f.swap(t, 0, "mods/tool.jar", "changed")
	held := f.reach(t, change.ID, generated.LoopHeld, "credentials_detected")

	if held.Upload == nil || held.Upload.State != generated.LoopUploadHeld {
		t.Errorf("upload %+v", held.Upload)
	}

	expect[any](t, f.root, 200, put, f.prefix+"/assets/"+stored.AssetID.String()+"/versions/"+
		strconv.Itoa(stored.Version)+"/credentials", object{"all": "allow"})
	f.reach(t, change.ID, generated.LoopPublished, "")
}

func TestRenamedVersionIsOneProposal(t *testing.T) {
	for name, inherits := range map[string]bool{"own": false, "inherited": true} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)

			f.policy(t, generated.LoopDirect, binaries)

			const former, latter = "mods/tool-1.0.jar", "mods/tool-1.1.jar"

			if inherits {
				stored := f.store(t, f.group, "tool.jar", "released")

				f.publish(t, f.root, object{
					"scopeId": f.group, "kind": "asset", "path": former,
					"asset": object{"id": stored.AssetID, "version": stored.Version},
				})
				f.build(t)
			} else {
				f.manage(t, former, "released")
			}

			f.store(t, f.app, "tool.jar", "changed")

			change := f.succeed(t, 0, former, latter, "changed")
			proposed := f.reach(t, change.ID, generated.LoopProposed, "")

			if proposed.Successor == nil || proposed.Successor.Path != latter || proposed.ProposalID == nil {
				t.Fatalf("change %+v", proposed)
			}

			expect[any](t, f.root, 200, post, f.proposal(proposed)+"/publish", nil)
			f.reach(t, change.ID, generated.LoopPublished, "")

			files := f.build(t)
			manifest := query[string](t, f, "SELECT convert_from(manifest, 'UTF8') FROM releases WHERE id = $1", f.release)

			if !strings.Contains(manifest, latter) || strings.Contains(manifest, former) || f.pinned(t, latter) != digest("changed") {
				t.Errorf("files %v and %s", files, manifest)
			}
		})
	}
}

func TestRenamedVersionNeedsPermissionForBothNames(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopDirect, binaries)
	f.except(t, generated.LoopObserve, binaries, func(added *policy) { added.pattern = "mods/tool-1.1.jar" })
	f.manage(t, "mods/tool-1.0.jar", "released")

	change := f.succeed(t, 0, "mods/tool-1.0.jar", "mods/tool-1.1.jar", "changed")

	f.settled(t)
	f.reach(t, change.ID, generated.LoopObserved, "")

	// A name that is no other version of the same file says nothing about the missing one.
	other := f.succeed(t, 1, "mods/tool-1.0.jar", "mods/thing-1.1.jar", "changed")

	if other.Successor != nil {
		t.Errorf("successor %+v", other.Successor)
	}
}
