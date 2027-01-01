//go:build e2e

package e2e

import (
	"net/http"
	"path/filepath"
	"testing"
)

// TestExtensionsDashboard proves that the maintenance-notes page opens in a sandboxed frame on the real server and
// saves and lists a note through the message bridge.
func TestExtensionsDashboard(t *testing.T) {
	parallel(t)

	stack := newStack(t, true)

	stack.administer()

	workspace := stack.must("", "workspace", "get").text("id")
	session := stack.extensionSession()
	dist := buildExamples(t, stack.root)
	aurora := session.installFile(t, filepath.Join(dist, "aurora.vrpkg"))
	session.installFile(t, filepath.Join(dist, "maintenance-notes.vrpkg"))
	notesID, _ := session.activate(t, workspace, "examples/maintenance-notes")
	state := session.must(http.MethodGet, "/extensions/state", nil, http.StatusOK)
	session.must(http.MethodPost, "/extensions/themes/"+aurora.text("versionId")+"/activate",
		map[string]any{"revision": state.number("revision")}, http.StatusOK)

	stack.web("playwright", "test", "--config", live, "extensions")

	status, reply, body := session.callBackend(t, workspace, notesID, "GET /notes", nil)

	if status != http.StatusOK {
		t.Fatalf("notes after browser save: %d %s", status, body)
	}

	listStatus, listed := backendBody(t, reply)

	if listStatus != http.StatusOK || listed.number("count") != 1 {
		t.Fatalf("notes after browser save: %d %v", listStatus, listed)
	}

	stored := listed.list("items")

	if len(stored) != 1 || stored[0].text("title") != "Bridge note" ||
		stored[0].text("body") != "Saved through the message bridge." {
		t.Fatalf("browser-saved note: %v", stored)
	}
}
