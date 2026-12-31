package transfers_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func TestFileTransfersRefuseProtectedPaths(t *testing.T) {
	f := newFixture(t)
	node := f.place("node", f.control.URL, 0, 0)
	operator, _ := f.member("olive", "operator", node.scope)

	check(t, os.MkdirAll(filepath.Join(filepath.Dir(node.path("x")), "folder"), 0o755))
	check(t, os.WriteFile(node.path("protected.txt"), []byte("PROTECTED-CONTENT"), 0o600))
	check(t, os.WriteFile(node.path("notes.txt"), []byte("notes"), 0o600))
	check(t, os.WriteFile(node.path("folder/secret.txt"), []byte("FOLDER-SECRET"), 0o600))
	check(t, os.WriteFile(node.path("pending.txt"), []byte("pending"), 0o600))

	controltest.Expect[generated.ProtectedPath](t, f.root, 201, post, f.prefix+"/protected-paths",
		object{"instanceId": node.instance, "path": "protected.txt", "note": "transfer protected"})
	controltest.Expect[generated.ProtectedPath](t, f.root, 201, post, f.prefix+"/protected-paths",
		object{"instanceId": node.instance, "path": "folder/secret.txt"})

	address := f.prefix + "/instances/" + node.instance.String() + "/files/transfers"

	for _, body := range []object{
		{"direction": "download", "path": "protected.txt"},
		{"direction": "download", "path": "folder", "archive": true},
		{"direction": "upload", "path": "protected.txt", "size": 4, "replace": true},
		{"direction": "upload", "path": "folder/secret.txt", "size": 4},
	} {
		failure := controltest.Refuse(t, operator, "path_protected", post, address, body)

		if failure.Details == nil {
			t.Errorf("%v: no details", body)

			continue
		}

		if source, _ := (*failure.Details)["source"].(string); !strings.Contains(source, "administrator") {
			t.Errorf("%v: source = %q", body, source)
		}
	}

	// An ordinary transfer still begins for the same caller.
	allowed := f.open(operator, node, 201, object{"direction": "download", "path": "notes.txt"})

	if allowed.ID == node.instance {
		t.Error("unexpected transfer")
	}

	// Protection added after a transfer began is applied when its author is re-authorised.
	pending := f.open(operator, node, 201, object{"direction": "download", "path": "pending.txt"})
	controltest.Expect[generated.ProtectedPath](t, f.root, 201, post, f.prefix+"/protected-paths",
		object{"instanceId": node.instance, "path": "pending.txt"})

	response, err := f.read(t.Context(), f.control.URL, operator, pending.ID, nil)
	check(t, err)
	status, code := answer(response, nil)

	if status != 403 || code != "path_protected" {
		t.Errorf("changed transfer answered %d %s", status, code)
	}

	for _, id := range []string{allowed.ID.String(), pending.ID.String()} {
		response := operator.Send(t, remove, f.prefix+"/transfers/"+id, nil)

		if response.Status != 204 && response.Status != 409 {
			t.Errorf("cancelling transfer %s returned %d: %s", id, response.Status, response.Body)
		}
	}

	f.vacant(node)
}
