package relocation

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func (found *fixture) waitImport(id uuid.UUID, state generated.DataImportState) generated.DataImport {
	found.t.Helper()

	var current generated.DataImport

	await(found.t, "the import to be "+string(state), func() bool {
		current = controltest.Expect[generated.DataImport](
			found.t, found.root, 200, get, found.prefix+"/data-imports/"+id.String(), nil,
		)

		return current.State == state
	})

	return current
}

func (found *fixture) command(action string) {
	found.t.Helper()

	path := found.prefix + "/instances/" + found.instance.String() + "/commands"
	controltest.Expect[generated.Operation](found.t, found.root, 202, post, path, object{"action": action})
}

func TestImportThroughRealAgentReplacesDataOfHeldInstance(t *testing.T) {
	foreign := t.TempDir()
	source := filepath.Join(foreign, "server")
	writeFile(t, filepath.Join(source, "world", "level.dat"), []byte("first"))
	writeFile(t, filepath.Join(source, "world", "gone.dat"), []byte("gone"))

	found := newFixture(t)
	found.imports = []string{foreign}
	found.deployOnSource()
	found.seedData([]byte("generated"), []byte("rows"))

	hold := controltest.Expect[generated.Hold](t, found.root, 201, post, found.prefix+"/holds",
		object{"instanceId": found.instance, "reason": "Migration"})
	await(t, "the hold to stop the instance", func() bool { return !found.source.running(found.instance) })
	await(t, "the stop to end", func() bool {
		open, err := query[int](t, found.control,
			"SELECT count(*) FROM operations WHERE instance_id = $1 AND state IN ('queued', 'leased')", found.instance)

		return err == nil && open == 0
	})

	// Without permission to replace, the pass fails and nothing is lost. Cancelling then leaves a clean start.
	request := object{"instanceId": found.instance, "path": source}
	refused := controltest.Expect[generated.DataImport](t, found.root, 202, post, found.prefix+"/data-imports", request)

	if failed := found.waitImport(refused.ID, "waiting"); failed.Code == nil || *failed.Code != "data_occupied" {
		t.Fatalf("occupied import = %+v", failed)
	}

	controltest.Expect[generated.DataImport](t, found.root, 202, post, found.prefix+"/data-imports/"+refused.ID.String()+"/cancel", nil)
	found.waitImport(refused.ID, "cancelled")

	request["replace"] = true
	created := controltest.Expect[generated.DataImport](t, found.root, 202, post, found.prefix+"/data-imports", request)
	at := found.prefix + "/data-imports/" + created.ID.String()

	if first := found.waitImport(created.ID, "waiting"); first.Code != nil || first.Bytes == nil || *first.Bytes != 9 {
		t.Fatalf("first pass = %+v", first)
	}

	live := filepath.Join(found.sourceDir, "instances", found.instance.String(), "files", "world")
	assertFile(t, filepath.Join(live, "level.dat"), []byte("generated"))

	writeFile(t, filepath.Join(source, "world", "level.dat"), []byte("second"))

	if err := os.Remove(filepath.Join(source, "world", "gone.dat")); err != nil {
		t.Fatal(err)
	}

	controltest.Expect[generated.DataImport](t, found.root, 202, post, at+"/finish", object{"sourceStopped": true})

	if done := found.waitImport(created.ID, "completed"); done.ListDigest == nil || *done.Bytes != 6 {
		t.Fatalf("finished = %+v", done)
	}

	assertFile(t, filepath.Join(live, "level.dat"), []byte("second"))
	assertFile(t, filepath.Join(source, "world", "level.dat"), []byte("second"))

	if _, err := os.Stat(filepath.Join(live, "gone.dat")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a deleted file was imported: %v", err)
	}

	controltest.Expect[generated.Hold](t, found.root, 200, post, found.prefix+"/holds/"+hold.ID.String()+"/release", object{})
	found.command("start")
	await(t, "the instance to start", func() bool { return found.source.running(found.instance) })
}
