package agent

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/protocol"
)

func TestTreeTransferResumesVerifiesAndPlacesData(t *testing.T) {
	directory := t.TempDir()
	ends := &treeEnds{agent: &Agent{settings: Settings{Directory: directory}}}
	sourceID, targetID, transferID := uuid.NewString(), uuid.NewString(), uuid.NewString()

	sourceDir := filepath.Join(directory, "instances", sourceID, "files")
	if err := os.MkdirAll(filepath.Join(sourceDir, "world"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(sourceDir, "world", "level.dat"), bytes.Repeat([]byte("block"), 1000), 0o640); err != nil {
		t.Fatal(err)
	}

	volumeDir := filepath.Join(directory, "volumes", sourceID, "data")
	if err := os.MkdirAll(volumeDir, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(volumeDir, "db"), []byte("rows"), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	spooled := protocol.Transfer{ID: transferID, Purpose: purposeRelocate, Side: protocol.TransferSource, File: protocol.TransferFile{
		InstanceID: sourceID, Placement: 1,
	}}
	source, err := ends.Source(ctx, spooled)

	if err != nil {
		t.Fatal(err)
	}

	size, stamp := source.Size(), source.Stamp()

	if err := source.Close(); err != nil {
		t.Fatal(err)
	}

	// After a restart the same packed stream is offered again, byte for byte.
	restarted := &treeEnds{agent: &Agent{settings: Settings{Directory: directory}}}
	again, err := restarted.Source(ctx, spooled)

	if err != nil {
		t.Fatal(err)
	}

	if again.Size() != size || again.Stamp() != stamp {
		t.Fatalf("spool changed across restart: %d/%s vs %d/%s", again.Size(), again.Stamp(), size, stamp)
	}

	if err := again.Check(); err != nil {
		t.Fatal(err)
	}

	spool := filepath.Join(directory, "transfers", transferID+".tree")
	content, err := os.ReadFile(spool)

	if err != nil {
		t.Fatal(err)
	}

	if err := again.Close(); err != nil {
		t.Fatal(err)
	}

	// Receiving is interrupted after the first half of the stream.
	received := protocol.Transfer{ID: transferID, Purpose: purposeRelocate, Side: protocol.TransferTarget, File: protocol.TransferFile{
		InstanceID: targetID, Placement: 2,
	}}
	half := int64(len(content) / 2)
	received.Size = &size

	target, err := restarted.Begin(ctx, received, size)

	if err != nil {
		t.Fatal(err)
	}

	if _, err := target.WriteAt(content[:half], 0); err != nil {
		t.Fatal(err)
	}

	if err := target.Sync(); err != nil {
		t.Fatal(err)
	}

	if err := target.Close(); err != nil {
		t.Fatal(err)
	}

	// A new attempt finds the received half and writes only the rest.
	resumed, err := restarted.Target(ctx, received)

	if err != nil {
		t.Fatal(err)
	}

	if _, err := resumed.WriteAt(content[half:], half); err != nil {
		t.Fatal(err)
	}

	if err := resumed.Sync(); err != nil {
		t.Fatal(err)
	}

	permitted := false

	if err := resumed.Place(ctx, func(context.Context) error {
		permitted = true

		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if !permitted {
		t.Fatal("placing did not ask for permission")
	}

	if err := resumed.Close(); err != nil {
		t.Fatal(err)
	}

	placed, err := restarted.Placed(ctx, received, fileHex(t, spool))

	if err != nil || !placed {
		t.Fatalf("placed: %v %v", placed, err)
	}

	got, err := os.ReadFile(filepath.Join(directory, "instances", targetID, "files", "world", "level.dat"))

	if err != nil || !bytes.Equal(got, bytes.Repeat([]byte("block"), 1000)) {
		t.Fatalf("file content: %d bytes, %v", len(got), err)
	}

	volume, err := os.ReadFile(filepath.Join(directory, "volumes", targetID, "data", "db"))

	if err != nil || string(volume) != "rows" {
		t.Fatalf("volume content: %q, %v", volume, err)
	}

	// Cleaning up a completed transfer removes its working files and never the placed data.
	if err := restarted.Discard(spooled); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(spool); !os.IsNotExist(err) {
		t.Fatal("the source spool was kept")
	}

	if _, err := os.Stat(filepath.Join(directory, "instances", targetID, "files", "world", "level.dat")); err != nil {
		t.Fatal("placed data was removed")
	}
}

func TestTreeRelocationInitialPassStagesAndFinalPassReusesUnchangedFiles(t *testing.T) {
	directory := t.TempDir()
	ends := &treeEnds{agent: &Agent{settings: Settings{Directory: directory}}}
	sourceID, targetID, jobID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	sourceDir := filepath.Join(directory, "instances", sourceID, "files")

	write := func(relative string, content []byte) {
		name := filepath.Join(sourceDir, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	large := bytes.Repeat([]byte("keep-"), 8192)
	write("large.bin", large)
	write("world/level.dat", []byte("initial-level"))
	write("removed.txt", []byte("remove-me"))

	ctx := context.Background()
	transfer := func(id, pass string, side protocol.TransferSide, instance string, commit bool) protocol.Transfer {
		return protocol.Transfer{
			ID: id, Purpose: purposeRelocate, Side: side, File: protocol.TransferFile{
				InstanceID: instance, TreeID: jobID, TreePass: pass, TreeCommit: commit,
			},
		}
	}
	spool := func(id, pass string) []byte {
		current := transfer(id, pass, protocol.TransferSource, sourceID, pass == treePassFinal)
		source, err := ends.Source(ctx, current)
		if err != nil {
			t.Fatal(err)
		}
		defer source.Close()
		content, err := os.ReadFile(filepath.Join(directory, "transfers", id+".tree"))
		if err != nil {
			t.Fatal(err)
		}
		return content
	}
	receive := func(id, pass string, commit bool, content []byte) {
		current := transfer(id, pass, protocol.TransferTarget, targetID, commit)
		target, err := ends.Begin(ctx, current, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := target.WriteAt(content, 0); err != nil {
			t.Fatal(err)
		}
		if err := target.Sync(); err != nil {
			t.Fatal(err)
		}
		if err := target.Close(); err != nil {
			t.Fatal(err)
		}
		if err := target.Place(ctx, func(context.Context) error { return nil }); err != nil {
			t.Fatal(err)
		}
	}

	initialID, finalID := uuid.NewString(), uuid.NewString()
	initial := spool(initialID, treePassInitial)
	receive(initialID, treePassInitial, false, initial)
	if _, err := os.Stat(filepath.Join(directory, "instances", targetID)); !os.IsNotExist(err) {
		t.Fatalf("the initial pass placed live files: %v", err)
	}
	staging := filepath.Join(directory, "transfers", jobID+".job", "staging", "files")
	if content, err := os.ReadFile(filepath.Join(staging, "large.bin")); err != nil || !bytes.Equal(content, large) {
		t.Fatalf("staged large file: %v", err)
	}

	write("world/level.dat", []byte("final-level"))
	write("new.txt", []byte("new-file"))
	if err := os.Remove(filepath.Join(sourceDir, "removed.txt")); err != nil {
		t.Fatal(err)
	}
	final := spool(finalID, treePassFinal)
	if len(final) >= len(initial)-len(large)/2 {
		t.Fatalf("final spool %d bytes is not smaller than initial %d bytes by the reused file", len(final), len(initial))
	}
	receive(finalID, treePassFinal, true, final)
	live := filepath.Join(directory, "instances", targetID, "files")
	if content, err := os.ReadFile(filepath.Join(live, "world", "level.dat")); err != nil || string(content) != "final-level" {
		t.Fatalf("final level: %q %v", content, err)
	}
	if content, err := os.ReadFile(filepath.Join(live, "new.txt")); err != nil || string(content) != "new-file" {
		t.Fatalf("new file: %q %v", content, err)
	}
	if content, err := os.ReadFile(filepath.Join(live, "large.bin")); err != nil || !bytes.Equal(content, large) {
		t.Fatalf("reused large file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(live, "removed.txt")); !os.IsNotExist(err) {
		t.Fatalf("removed file remains: %v", err)
	}
	if _, err := os.Stat(filepath.Join(directory, "transfers", jobID+".job")); !os.IsNotExist(err) {
		t.Fatalf("job directory remains after commit: %v", err)
	}
}

func fileHex(t *testing.T, name string) string {
	t.Helper()
	digest, err := hashFile(context.Background(), name)

	if err != nil {
		t.Fatal(err)
	}

	return digest
}
