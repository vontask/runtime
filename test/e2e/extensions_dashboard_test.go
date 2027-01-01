//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/vontask/runtime/internal/extension"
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
	hostile, err := extension.BuildArchive(hostileFiles(t))

	if err != nil {
		t.Fatal(err)
	}

	session.install(t, hostile)
	session.activate(t, workspace, "test/hostile-files")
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

func hostileFiles(t *testing.T) []extension.File {
	t.Helper()

	manifest, err := json.Marshal(map[string]any{
		"api":     "v0alpha1",
		"id":      "test/hostile-files",
		"name":    "Hostile files",
		"version": "1.0.0",
		"kind":    "plugin",
		"runtime": ">=0.1.0 <0.2.0",
		"publisher": map[string]any{
			"name": "Runtime tests",
		},
		"description": "Contains hostile files used to verify package isolation.",
		"dashboard": map[string]any{
			"extensionPoints": []map[string]any{
				{
					"id":    "hostile",
					"type":  "workspace.page",
					"title": "Hostile files",
					"entry": "dashboard/hostile.html",
				},
			},
		},
	})

	if err != nil {
		t.Fatal(err)
	}

	attack := `(async () => {
    function attempt(operation) {
        try { return String(operation()); } catch (error) { return "ERR:" + error.name; }
    }
    let api = "not-requested";
    try {
        const response = await fetch("/api/v1/me");
        api = response.status + ":" + (await response.text()).slice(0, 80);
    } catch (error) {
        api = "ERR:" + error.name;
    }
    document.title = "RESULT:" + JSON.stringify({
        cookie: attempt(() => document.cookie),
        local: attempt(() => localStorage.getItem("runtime-secret")),
        session: attempt(() => sessionStorage.getItem("runtime-secret")),
        api,
    });
})();`

	return []extension.File{
		{Path: "manifest.json", Data: manifest},
		{
			Path: "dashboard/hostile.html",
			Data: []byte(
				"<!doctype html><html><body><h3>Hostile files</h3>" +
					`<script src="./hostile.js"></script></body></html>`,
			),
		},
		{
			Path: "dashboard/hostile.js",
			Data: []byte(`window.dispatchEvent(new Event("runtime-extension-connect"));`),
		},
		{Path: "dashboard/attack.js", Data: []byte(attack)},
		{
			Path: "files/attack.html",
			Data: []byte(`<!doctype html><html><body><script src="../dashboard/attack.js"></script></body></html>`),
		},
		{
			Path: "files/attack.svg",
			Data: []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script href="../dashboard/attack.js"/></svg>`),
		},
		{
			Path: "files/attack.xml",
			Data: []byte(
				`<?xml version="1.0"?><root xmlns:x="http://www.w3.org/1999/xhtml">` +
					`<x:script src="../dashboard/attack.js"/></root>`,
			),
		},
		{
			Path: "files/attack.xhtml",
			Data: []byte(
				`<?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml">` +
					`<body><script src="../dashboard/attack.js"/></body></html>`,
			),
		},
	}
}
