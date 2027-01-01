//go:build e2e

package e2e

import (
	"net/http"
	"strings"
	"testing"
)

const plantedSecret = "e2e-planted-secret-value-b6e1"

// TestLoopImport finds files that somebody left on a machine, and follows them through a draft and a release until the
// application owns them.
func TestLoopImport(t *testing.T) {
	parallel(t)

	fleet := newFleet(t, 1)
	yard := fleet.open("quay", nil, map[string]string{"base.txt": "base\n"})
	pier := *yard

	pier.path = "quay/pier"
	pier.application = fleet.must("", "scope", "create", pier.path, "--kind", "application").text("id")

	fleet.must("pier\n", "apply", pier.path, "base.txt", "-f", "-")
	yard.place("files", 1)
	pier.place("files", 1)

	files := map[string]string{
		"notes.txt":         "first berth\nwelcome ${captain}, costs $5\n",
		"extras/lamps.yml":  "lamps: 4\ncolour: amber\n",
		"login.yml":         "host: quay\npassword: " + plantedSecret + "\n",
		"plugins/crane.jar": "PK\x03\x04" + strings.Repeat("\x00\x01\x02\xfd\xfe\xff", 20_000),
		"ships.db":          "SQLite format 3\x00" + strings.Repeat("\x00\x01", 500),
		"scratch.txt":       "nothing of value\n",
	}

	for path, content := range files {
		yard.write(0, path, content)
	}

	yard.post(http.StatusCreated, "/policies", object{
		"kind": "loop", "scopeId": yard.group, "settings": synchronise(object{
			"discovery": object{"rules": []object{{"pattern": "**", "content": true}}},
		}),
	})

	found := yard.discovers(map[string]string{
		"notes.txt": "candidate", "extras/lamps.yml": "candidate", "login.yml": "candidate",
		"plugins/crane.jar": "candidate", "ships.db": "candidate", "scratch.txt": "candidate",
	})

	for path, reason := range map[string]string{
		"notes.txt": "", "extras/lamps.yml": "", "login.yml": "", "scratch.txt": "", "plugins/crane.jar": "binary",
		"ships.db": "database",
	} {
		if withheld := found[path].text("withheld"); withheld != reason {
			t.Errorf("the content of %s is withheld as %q, want %q", path, withheld, reason)
		}
	}

	preview := yard.get(yard.workspace + "/discovery/files/" + found["login.yml"].text("id") + "/content")
	findings := preview.list("findings")

	if len(findings) != 1 ||
		preview.text("content") != "host: quay\npassword: ${"+findings[0].text("reference")+"}\n" {
		t.Errorf("the preview of a file with a credential is %v", preview)
	}

	for path, code := range map[string]string{"login.yml": "credentials_detected", "ships.db": "content_withheld"} {
		status, answer := yard.call(http.MethodPost, yard.workspace+"/discovery/imports", object{
			"fileIds": []string{found[path].text("id")}, "template": false,
		})

		items := answer.object("error").object("details").list("items")

		if status != http.StatusConflict || len(items) != 1 || items[0].text("code") != code {
			t.Errorf("importing %s returned %d: %v", path, status, answer)
		}
	}

	yard.post(http.StatusOK, "/discovery/dismissals", object{
		"fileIds": []string{found["scratch.txt"].text("id")}, "dismissed": true, "reason": "Somebody's scratch file",
	})

	// The binary has to be uploaded first, which does not keep the text from entering the draft.
	draft := yard.imports(map[string]string{"notes.txt": "", "plugins/crane.jar": "needs_upload"}, found, object{
		"title": "Files from the quay",
	}).text("draftId")

	shared := yard.imports(map[string]string{"extras/lamps.yml": ""}, found, object{
		"draftId": draft, "scopeId": yard.group,
	})

	if others := shared.list("items")[0].number("otherApplications"); others != 1 {
		t.Errorf("the import to the group names %d other applications, want 1", others)
	}

	yard.wait("the agent to upload the binary", func() (bool, error) {
		return yard.found()["plugins/crane.jar"].object("upload").text("state") == "stored", nil
	})
	yard.imports(map[string]string{"plugins/crane.jar": ""}, found, object{"draftId": draft})
	yard.discovers(map[string]string{
		"notes.txt": "imported", "extras/lamps.yml": "imported", "plugins/crane.jar": "imported",
		"login.yml": "candidate", "ships.db": "candidate", "scratch.txt": "dismissed",
	})
	yard.wait("the server to verify the upload", func() (bool, error) {
		return len(yard.get(yard.workspace+"/drafts/"+draft+"/preview").list("pendingAssets")) == 0, nil
	})
	yard.post(http.StatusCreated, "/drafts/"+draft+"/publish", object{})

	release := yard.roll().text("releaseId")
	manifest := map[string]string{}

	for _, file := range yard.get(yard.workspace + "/releases/" + release + "/manifest").list("files") {
		manifest[file.text("path")] = file.text("digest")
	}

	// Text that only looks like a reference is escaped in the release, so that the live file stays as it was found.
	for path, source := range map[string]string{
		"notes.txt":         strings.ReplaceAll(files["notes.txt"], "${", "$${"),
		"extras/lamps.yml":  files["extras/lamps.yml"],
		"plugins/crane.jar": files["plugins/crane.jar"],
	} {
		if manifest[path] != digest(source) {
			t.Errorf("the release holds other content for %s", path)
		}
	}

	if len(manifest) != 4 {
		t.Errorf("the release holds %v", manifest)
	}

	for path, content := range files {
		yard.becomes(0, path, content)
	}

	// The files belong to the release, so another search does not report them.
	yard.post(http.StatusAccepted, "/discovery/searches", object{"instanceIds": yard.instances})
	yard.wait("the requested search", func() (bool, error) {
		items := yard.get(yard.workspace + "/discovery/inventories?instanceId=" + yard.instances[0]).list("items")

		return len(items) == 1 && items[0].text("requestedAt") == "" && items[0].number("files") == 3, nil
	})
	yard.discovers(map[string]string{
		"notes.txt": "managed", "extras/lamps.yml": "managed", "plugins/crane.jar": "managed",
		"login.yml": "candidate", "ships.db": "candidate", "scratch.txt": "dismissed",
	})

	// The group's other application receives what was imported there, and nothing else.
	pier.roll()
	pier.becomes(0, "extras/lamps.yml", files["extras/lamps.yml"])

	if pier.read(0, "notes.txt") != "" || pier.read(0, "plugins/crane.jar") != "" {
		t.Error("the other application received files that were imported for one")
	}

	// An imported file is watched like any other managed file.
	yard.write(0, "notes.txt", "first berth\nclosed\n")
	yard.reaches(0, "notes.txt", "observed", "")

	fleet.examine(map[string]string{"planted secret": plantedSecret})
}

// found returns the discovered files of the application by path.
func (outlet *outlet) found() map[string]document {
	outlet.t.Helper()

	files := map[string]document{}

	for _, file := range outlet.get(outlet.workspace + "/discovery/files?scopeId=" + outlet.application).list("items") {
		files[file.text("path")] = file
	}

	return files
}

// discovers waits until discovery lists exactly these files in these states.
func (outlet *outlet) discovers(wanted map[string]string) map[string]document {
	outlet.t.Helper()

	var files map[string]document

	err := eventually(outlet.ctx, patience, func() (bool, error) {
		files = outlet.found()

		for path, state := range wanted {
			if files[path].text("state") != state {
				return false, nil
			}
		}

		return len(files) == len(wanted), nil
	})

	if err != nil {
		outlet.t.Fatalf("discovery lists %v, want %v: %v", files, wanted, err)
	}

	return files
}

// imports puts discovered files into a draft and requires these answers, which are empty for an accepted file.
func (outlet *outlet) imports(wanted map[string]string, found map[string]document, request object) document {
	outlet.t.Helper()

	paths := map[string]string{}
	ids := []string{}

	for path := range wanted {
		id := found[path].text("id")
		ids = append(ids, id)
		paths[id] = path
	}

	request["fileIds"], request["template"] = ids, false

	result := outlet.post(http.StatusCreated, "/discovery/imports", request)

	for _, item := range result.list("items") {
		path := paths[item.text("fileId")]

		if code := item.text("code"); code != wanted[path] || (code == "") != (item["accepted"] == true) {
			outlet.t.Fatalf("the import of %s was answered with %v, want %q", path, item, wanted[path])
		}
	}

	return result
}
