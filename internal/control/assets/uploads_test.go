package assets_test

import (
	"bytes"
	"net/http"
	"sync"
	"testing"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func TestUploadResumesAndBecomesAVersion(t *testing.T) {
	f := newFixture(t)
	content := generate(1, partSize+1000)
	upload := f.begin(t, f.root, f.left, "plugin.jar", content)

	if upload.PartSize != partSize {
		t.Fatalf("part size = %d", upload.PartSize)
	}

	if status, _, failure := f.write(t, f.root, upload.ID, 0, content[:1000]); status != 422 || failure.Code != "upload_part_size" {
		t.Fatalf("a short part returned %d %s", status, failure.Code)
	}

	if status, _, failure := f.write(t, f.root, upload.ID, 0, content); status != 422 || failure.Code != "upload_part_size" {
		t.Fatalf("a long part returned %d %s", status, failure.Code)
	}

	if status, next, failure := f.write(t, f.root, upload.ID, 0, content[:partSize]); status != 200 || next.Received != partSize {
		t.Fatalf("status = %d, received = %d: %+v", status, next.Received, failure)
	}

	// The response was lost, so the client sends the same part again and learns where to continue.
	status, _, failure := f.write(t, f.root, upload.ID, 0, content[:partSize])

	if status != 409 || failure.Code != "upload_offset" || (*failure.Details)["received"] != float64(partSize) {
		t.Fatalf("status = %d: %+v", status, failure)
	}

	complete := f.prefix + "/uploads/" + upload.ID.String() + "/complete"

	controltest.Refuse(t, f.root, "upload_offset", post, complete, nil)

	// A client that lost everything finds its upload by describing the same file.
	if again := f.begin(t, f.root, f.left, "plugin.jar", content); again.ID != upload.ID || again.Received != partSize {
		t.Fatalf("resumed %+v", again)
	}

	if status, _, failure := f.write(t, f.root, upload.ID, partSize, content[partSize:]); status != 200 {
		t.Fatalf("status = %d: %+v", status, failure)
	}

	first := f.complete(t, f.root, upload.ID)

	if again := f.complete(t, f.root, upload.ID); first.Version != 1 || again.Version != 1 || again.AssetID != first.AssetID {
		t.Fatalf("versions = %+v and %+v", first, again)
	}

	response := f.root.Send(t, get, f.content(first), nil)

	if response.Status != 200 || !bytes.Equal(response.Body, content) {
		t.Fatalf("status = %d, length = %d", response.Status, len(response.Body))
	}

	if disposition := response.Header.Get("Content-Disposition"); disposition != "attachment; filename=plugin.jar" {
		t.Fatalf("disposition = %q", disposition)
	}

	// The same content under another name shares one object, and repeating the newest version adds nothing.
	second := f.upload(t, f.right, "copy.jar", content)

	if repeated := f.upload(t, f.right, "copy.jar", content); repeated.Version != 1 || repeated.AssetID != second.AssetID {
		t.Fatalf("repeated = %+v", repeated)
	}

	check(t, f.handler.CleanUploads(t.Context()))

	f.execute(t, "UPDATE asset_uploads SET expires_at = now()")

	check(t, f.handler.CleanUploads(t.Context()))

	if objects, staged := f.stored(t); objects != 1 || staged != 0 {
		t.Fatalf("objects = %d, staged = %d", objects, staged)
	}

	if next := f.upload(t, f.left, "plugin.jar", []byte("next")); next.Version != 2 || next.AssetID != first.AssetID {
		t.Fatalf("next = %+v", next)
	}

	if created, published := f.audited(t, "upload.created"), f.audited(t, "asset.published"); created != 4 || published != 4 {
		t.Fatalf("audited %d uploads and %d versions", created, published)
	}
}

func TestUploadRefusesWrongContentAndLimits(t *testing.T) {
	f := newFixture(t)
	content := []byte("declared")
	upload := f.begin(t, f.root, f.left, "a.jar", content)

	if status, _, _ := f.write(t, f.root, upload.ID, 0, []byte("tampered")); status != 200 {
		t.Fatalf("status = %d", status)
	}

	path := f.prefix + "/uploads/" + upload.ID.String()

	controltest.Refuse(t, f.root, "digest_mismatch", post, path+"/complete", nil)
	controltest.Refuse(t, f.root, "not_found", get, path, nil)

	check(t, f.handler.CleanUploads(t.Context()))

	if objects, staged := f.stored(t); objects != 0 || staged != 0 {
		t.Fatalf("objects = %d, staged = %d", objects, staged)
	}

	body := object{"scopeId": f.left, "name": "a.jar", "digest": digest(content), "size": limit + 1}

	controltest.Refuse(t, f.root, "asset_too_large", post, f.prefix+"/uploads", body)

	body["size"] = 1

	for _, name := range []string{"../a", "a/b", "", ".hidden"} {
		body["name"] = name

		if status := f.root.Send(t, post, f.prefix+"/uploads", body).Status; status != 400 {
			t.Errorf("name %q returned %d", name, status)
		}
	}

	f.execute(t, `
		INSERT INTO asset_uploads (id, workspace_id, scope_id, name, digest, size, part_size, author_kind, author_id,
			author_name, expires_at, profile, key)
		SELECT gen_random_uuid(), $1, $2, 'x', $3, 1, 1, 'user', gen_random_uuid(), 'x', now() + interval '1 hour',
			'assets', gen_random_uuid()::text
		FROM generate_series(1, 100)`, f.workspace.ID, f.left, digest(content))

	body["name"] = "a.jar"

	controltest.Refuse(t, f.root, "upload_limit", post, f.prefix+"/uploads", body)
}

func TestCancelledUploadLeavesNothing(t *testing.T) {
	f := newFixture(t)
	content := generate(1, partSize+1)
	upload := f.begin(t, f.root, f.left, "a.jar", content)

	f.write(t, f.root, upload.ID, 0, content[:partSize])

	if _, staged := f.stored(t); staged != 1 {
		t.Fatalf("staged = %d", staged)
	}

	path := f.prefix + "/uploads/" + upload.ID.String()

	controltest.Expect[any](t, f.root, 204, remove, path, nil)
	controltest.Refuse(t, f.root, "not_found", remove, path, nil)

	if status, _, _ := f.write(t, f.root, upload.ID, partSize, content[partSize:]); status != 404 {
		t.Fatalf("a cancelled upload accepted a part: %d", status)
	}

	check(t, f.handler.CleanUploads(t.Context()))

	if _, staged := f.stored(t); staged != 0 || f.count(t, "SELECT count(*) FROM asset_uploads") != 0 {
		t.Fatal("the cancelled upload was not removed")
	}

	if f.audited(t, "upload.cancelled") != 1 {
		t.Fatal("the cancellation was not audited")
	}
}

func TestConcurrentPartsAndCompletionsAgree(t *testing.T) {
	f := newFixture(t)
	content := generate(1, 1000)
	upload := f.begin(t, f.root, f.left, "a.jar", content)

	var group sync.WaitGroup

	statuses := make([]int, 8)

	for index := range statuses {
		group.Go(func() {
			statuses[index], _, _ = f.write(t, f.root, upload.ID, 0, content)
		})
	}

	group.Wait()

	accepted := 0

	for _, status := range statuses {
		if status == 200 {
			accepted++
		} else if status != 409 {
			t.Errorf("status = %d", status)
		}
	}

	if accepted != 1 {
		t.Fatalf("%d requests stored the same part", accepted)
	}

	for index := range statuses {
		group.Go(func() {
			statuses[index] = f.root.Send(t, post, f.prefix+"/uploads/"+upload.ID.String()+"/complete", nil).Status
		})
	}

	group.Wait()

	for _, status := range statuses {
		if status != 201 && status != 409 {
			t.Errorf("status = %d", status)
		}
	}

	if version := f.complete(t, f.root, upload.ID); version.Version != 1 {
		t.Fatalf("version = %d", version.Version)
	}

	if versions := f.count(t, "SELECT count(*) FROM asset_versions"); versions != 1 {
		t.Fatalf("versions = %d", versions)
	}
}

func TestAssetsNeedPermissionAndRevealNothingElsewhere(t *testing.T) {
	f := newFixture(t)
	other := f.tenant(t, "other")
	content := []byte("private plugin")
	version := f.upload(t, f.left, "plugin.jar", content)
	stranger := other.member(t, "stranger", "admin", other.base)
	reader := f.member(t, "reader", "viewer", f.right)
	path := f.prefix + "/assets/" + version.AssetID.String()

	for _, caller := range []*controltest.Caller{stranger, reader} {
		for _, address := range []string{path, path + "/versions", f.content(version)} {
			controltest.Refuse(t, caller, "not_found", get, address, nil)
		}

		controltest.Refuse(t, caller, "not_found", remove, path, nil)
	}

	controltest.Refuse(t, stranger, "not_found", get, other.prefix+"/assets/"+version.AssetID.String(), nil)

	// Uploading the same content elsewhere answers exactly as unknown content does.
	upload := other.begin(t, stranger, other.left, "guess.jar", content)

	if upload.Received != 0 {
		t.Fatal("another workspace's content shortened the upload")
	}

	if listed := controltest.Expect[generated.AssetPage](t, reader, 200, get, f.prefix+"/assets", nil); len(listed.Items) != 0 {
		t.Fatalf("listed %+v", listed.Items)
	}

	status := reader.Send(t, post, f.prefix+"/uploads",
		object{"scopeId": f.right, "name": "x.jar", "digest": digest(content), "size": len(content)}).Status

	if status != http.StatusForbidden {
		t.Fatalf("a viewer's upload returned %d", status)
	}

	editor := f.member(t, "editor", "developer", f.right)
	draft := controltest.Expect[generated.Draft](t, editor, 201, post, f.prefix+"/drafts", object{"title": "Mine"})

	controltest.Refuse(t, editor, "asset_unavailable", put, f.prefix+"/drafts/"+draft.ID.String()+"/changes",
		reference(f.right, "plugin.jar", version))

	// An upload belongs to whoever started it.
	mine := f.begin(t, f.root, f.right, "mine.jar", content)

	controltest.Refuse(t, editor, "not_found", get, f.prefix+"/uploads/"+mine.ID.String(), nil)

	if status, _, _ := f.write(t, editor, mine.ID, 0, content); status != 404 {
		t.Fatalf("someone else's upload returned %d", status)
	}

	// A reference grants reading that version and no other.
	f.publish(t, reference(f.right, "plugin.jar", version))

	newer := f.upload(t, f.left, "plugin.jar", []byte("unreleased plugin"))

	if response := reader.Send(t, get, f.content(version), nil); string(response.Body) != string(content) {
		t.Fatalf("a referenced version returned %d", response.Status)
	}

	controltest.Refuse(t, reader, "not_found", get, f.content(newer), nil)

	if found := controltest.Expect[generated.Asset](t, reader, 200, get, path, nil); found.Latest.Version != 1 {
		t.Fatalf("the reader saw version %d", found.Latest.Version)
	}

	// Reading one version through a reference does not reveal the scope that owns the asset.
	controltest.Refuse(t, reader, "not_found", remove, path, nil)
}
