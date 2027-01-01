package sessions_test

import (
	"archive/zip"
	"bytes"
	"net/http"
	"net/url"
	"path"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func protectedFailure(t *testing.T, caller *controltest.Caller, method, address string, body any) generated.ErrorDetail {
	t.Helper()

	failure := controltest.Refuse(t, caller, "path_protected", method, address, body)

	if failure.Details == nil {
		t.Fatalf("%s %s: path_protected has no details: %+v", method, address, failure)
	}

	source, _ := (*failure.Details)["source"].(string)
	named, _ := (*failure.Details)["path"].(string)

	if source == "" || named == "" {
		t.Errorf("%s %s: details = %+v", method, address, failure.Details)
	}

	if !strings.Contains(failure.Message, "protected") || strings.Contains(failure.Message, "PEM-SECRET") ||
		strings.Contains(failure.Message, "PRIVATE-KEY") {
		t.Errorf("%s %s: message = %q", method, address, failure.Message)
	}

	return failure
}

func TestProtectedPathsEnforcedAcrossFileOperations(t *testing.T) {
	e := build(t, advertise)
	e.connected()
	operator := e.member("olive", "operator")
	files := e.instance + "/files"

	// People create their files before the rules apply.
	for _, folder := range []string{"private", "secret", "folder"} {
		controltest.Expect[any](t, operator, 200, post, files+"/folders", object{"path": folder})
	}

	for name, content := range map[string]string{
		"secret/private.pem": "PEM-SECRET",
		"secret/public.txt":  "public",
		"private/key.txt":    "PRIVATE-KEY",
		"instance-only.txt":  "instance",
		"notes.txt":          "notes",
		"folder/child.txt":   "child",
	} {
		controltest.Expect[any](t, operator, 200, put, files+"/text", object{"path": name, "content": content})
	}

	// A template protects its explicit paths and its settings paths.
	template := controltest.Expect[generated.Template](t, e.root, 201, post, e.prefix+"/templates", object{
		"scopeId": e.app, "name": "guarded",
		"definition": object{
			"workload": object{
				"image": "busybox:1.37.0",
				"settings": []object{{
					"path":  "server.properties",
					"patch": object{"operations": []object{{"op": "set", "path": []string{"motd"}, "value": "hi"}}},
				}},
			},
			"protected": []object{{"path": "secret/*.pem"}},
		},
	})

	draft := controltest.Expect[generated.Draft](t, e.root, 201, post, e.prefix+"/drafts",
		object{"title": "guard"}).ID.String()
	controltest.Expect[any](t, e.root, 200, put, e.prefix+"/drafts/"+draft+"/template",
		object{"scopeId": e.app, "templateId": template.ID})
	controltest.Expect[any](t, e.root, 201, post, e.prefix+"/drafts/"+draft+"/publish", object{})

	instanceID := path.Base(e.instance)
	adminDirectory := controltest.Protect(t, e.root, e.prefix,
		object{"scopeId": e.app, "path": "private", "note": "private data"})
	adminInstance := controltest.Protect(t, e.root, e.prefix,
		object{"scopeId": e.app, "instanceId": instanceID, "path": "instance-only.txt"})

	effective := controltest.Expect[generated.EffectiveProtectedPathList](t, operator, 200, get,
		e.instance+"/protected-paths", nil)

	var templateSource string
	for _, item := range effective.Items {
		if strings.HasPrefix(item.Source, "template "+template.ID.String()) {
			templateSource = item.Source
		}
	}

	if templateSource == "" {
		t.Fatalf("template protection is not effective: %+v", effective.Items)
	}

	// Listing hides protected entries from a delegated caller.
	listing := controltest.Expect[generated.FileListing](t, operator, 200, get, files, nil)
	names := map[string]generated.FileEntry{}
	for _, entry := range listing.Entries {
		names[entry.Name] = entry
	}

	if _, ok := names["private"]; ok {
		t.Error("private folder appeared for a delegated caller")
	}

	if _, ok := names["instance-only.txt"]; ok {
		t.Error("instance-protected file appeared for a delegated caller")
	}

	if _, ok := names["secret"]; !ok {
		t.Error("secret folder disappeared")
	}

	secretListing := controltest.Expect[generated.FileListing](t, operator, 200, get, files+"?path=secret", nil)

	if len(secretListing.Entries) != 1 || secretListing.Entries[0].Name != "public.txt" {
		t.Errorf("secret listing = %+v", secretListing.Entries)
	}

	// An exempt administrator sees protected entries marked.
	adminListing := controltest.Expect[generated.FileListing](t, e.root, 200, get, files, nil)

	adminNames := map[string]generated.FileEntry{}
	for _, entry := range adminListing.Entries {
		adminNames[entry.Name] = entry
	}

	if entry, ok := adminNames["instance-only.txt"]; !ok || entry.Protected == nil || !*entry.Protected {
		t.Errorf("admin listing of protected file = %+v", entry)
	}

	if entry, ok := adminNames["private"]; !ok || entry.Protected == nil || !*entry.Protected {
		t.Errorf("admin listing of protected folder = %+v", entry)
	}

	// Reads, including aliases and traversal attempts, name the rule source without content.
	readProtected := protectedFailure(t, operator, get, files+"/text?path=secret/private.pem", nil)
	if !strings.Contains(readProtected.Message, "template "+template.ID.String()) {
		t.Errorf("template source missing from error: %s", readProtected.Message)
	}

	if readProtected.Details != nil {
		if source, _ := (*readProtected.Details)["source"].(string); !strings.Contains(source, template.ID.String()) {
			t.Errorf("template source missing from details: %+v", *readProtected.Details)
		}
	}

	readPrivate := protectedFailure(t, operator, get, files+"/text?path=private/key.txt", nil)
	if !strings.Contains(readPrivate.Message, adminDirectory.ID.String()) {
		t.Errorf("policy source missing from error: %s", readPrivate.Message)
	}

	for _, alias := range []string{
		"SECRET/Private.PEM",
		"folder/../secret/private.pem",
		"secret\\private.pem",
		"private/key.txt",
		"instance-only.txt",
		"server.properties",
	} {
		protectedFailure(t, operator, get, files+"/text?path="+url.QueryEscape(alias), nil)
	}

	protectedFailure(t, operator, get, files+"?path=private", nil)
	controltest.Refuse(t, operator, "path_protected", get, files+"/content?path=secret/private.pem", nil)
	controltest.Refuse(t, operator, "path_protected", get, files+"/content?path=instance-only.txt", nil)

	if text := controltest.Expect[generated.FileText](t, operator, 200, get, files+"/text?path=notes.txt", nil); text.Content != "notes" {
		t.Errorf("ordinary read = %+v", text)
	}

	if text := controltest.Expect[generated.FileText](t, e.root, 200, get, files+"/text?path=secret/private.pem", nil); text.Content != "PEM-SECRET" {
		t.Errorf("exempt read = %+v", text)
	}

	// Writes and folder creation are refused.
	for _, body := range []object{
		{"path": "secret/private.pem", "content": "changed", "replace": true},
		{"path": "server.properties", "content": "changed"},
		{"path": "private/new.txt", "content": "new"},
		{"path": "instance-only.txt", "content": "changed", "replace": true},
	} {
		protectedFailure(t, operator, put, files+"/text", body)
	}

	controltest.Refuse(t, operator, "path_protected", post, files+"/folders", object{"path": "private/new"})
	controlled := controltest.Expect[generated.FileChange](t, operator, 200, put, files+"/text",
		object{"path": "notes.txt", "content": "notes changed", "replace": true})
	if controlled.Changed != 1 {
		t.Errorf("ordinary write = %+v", controlled)
	}

	// Moves, copies, modes, deletions, compression, extraction and search.
	for _, request := range []struct {
		path string
		body object
	}{
		{files + "/move", object{"path": "secret/private.pem", "target": "stolen.pem"}},
		{files + "/move", object{"path": "notes.txt", "target": "private/key.txt", "replace": true}},
		{files + "/move", object{"path": "secret", "target": "secret-moved"}},
		{files + "/copy", object{"path": "secret/private.pem", "target": "copied.pem"}},
		{files + "/copy", object{"path": "secret", "target": "copied-secret"}},
		{files + "/copy", object{"path": "notes.txt", "target": "private/copied.txt"}},
		{files + "/mode", object{"path": "secret/private.pem", "mode": 0o644}},
		{files + "/mode", object{"path": "secret", "mode": 0o700}},
		{files + "/delete", object{"paths": []string{"secret/private.pem"}}},
		{files + "/delete", object{"paths": []string{"secret"}}},
		{files + "/compress", object{"paths": []string{"secret/private.pem"}, "target": "protected.zip"}},
		{files + "/compress", object{"paths": []string{"secret"}, "target": "protected.zip"}},
		{files + "/compress", object{"paths": []string{"folder"}, "target": "private/archive.zip"}},
		{files + "/extract", object{"path": "notes.txt", "target": "private"}},
	} {
		protectedFailure(t, operator, post, request.path, request.body)
	}

	// Rules elsewhere on the instance leave unrelated files alone.
	for _, name := range []string{"plain.txt", "folder/plain.txt"} {
		controltest.Expect[any](t, operator, 200, put, files+"/text", object{"path": name, "content": "plain"})
	}

	controltest.Expect[any](t, operator, 200, post, files+"/compress",
		object{"paths": []string{"plain.txt", "folder"}, "target": "plain.zip"})
	controltest.Expect[any](t, operator, 200, post, files+"/delete",
		object{"paths": []string{"plain.txt", "folder/plain.txt", "plain.zip"}})

	// An archive holding a protected member is refused as a whole and leaves nothing behind.
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	member, _ := writer.Create("secret/private.pem")
	_, _ = member.Write([]byte("overwritten"))
	safe, _ := writer.Create("safe-extracted.txt")
	_, _ = safe.Write([]byte("safe"))
	_ = writer.Close()

	if status, _, body := e.raw(put, "/files/content?path=bad.zip", bytes.NewReader(archive.Bytes())); status != 200 {
		t.Fatalf("upload archive: %d %s", status, body)
	}

	protectedFailure(t, operator, post, files+"/extract", object{"path": "bad.zip"})
	controltest.Refuse(t, operator, "file_not_found", get, files+"/text?path=safe-extracted.txt", nil)

	found := controltest.Expect[generated.FileSearchResult](t, operator, 200, get, files+"/search?name=private", nil)
	if len(found.Matches) != 0 || found.Skipped == 0 {
		t.Errorf("name search = %+v", found)
	}

	found = controltest.Expect[generated.FileSearchResult](t, operator, 200, get, files+"/search?content=PEM-SECRET", nil)
	if len(found.Matches) != 0 || found.Skipped == 0 {
		t.Errorf("content search = %+v", found)
	}

	controltest.Refuse(t, operator, "path_protected", get, files+"/search?path=private&name=key", nil)

	// File transfers check the same rules when they begin.
	controltest.Refuse(t, operator, "path_protected", post, e.instance+"/files/transfers",
		object{"direction": "download", "path": "secret/private.pem"})
	controltest.Refuse(t, operator, "path_protected", post, e.instance+"/files/transfers",
		object{"direction": "upload", "path": "private/new.bin", "size": 4})

	// A policy can be added and removed after the session starts; the next request sees the change.
	extra := controltest.Protect(t, e.root, e.prefix,
		object{"scopeId": e.app, "instanceId": instanceID, "path": "notes.txt"})
	protectedFailure(t, operator, get, files+"/text?path=notes.txt", nil)
	controltest.Expect[any](t, e.root, 204, http.MethodDelete, e.prefix+"/policies/"+extra.ID.String(), nil)
	controltest.Expect[generated.FileText](t, operator, 200, get, files+"/text?path=notes.txt", nil)

	// The application continues to run and the instance is not held or damaged by protection checks.
	if container := e.container(); container == "" {
		t.Error("the instance container stopped")
	}

	if adminInstance.InstanceID == nil || adminInstance.InstanceID.String() != instanceID {
		t.Errorf("instance rule = %+v", adminInstance)
	}
}
