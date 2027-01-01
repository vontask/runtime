package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/protocol"
)

func TestErasingMovedDataWaitsUntilItWasSetAside(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "instance")

	if err := os.MkdirAll(filepath.Join(directory, "files"), 0o700); err != nil {
		t.Fatal(err)
	}

	task := &errand{
		item:      &instance{id: uuid.NewString(), directory: directory, settled: settlement{Placement: 1}},
		operation: protocol.Operation{Kind: protocol.KindErase, Erase: &protocol.Erase{Placement: 1}},
	}

	var problem *trouble

	if err := task.eraseMoved(); !errors.As(err, &problem) || problem.code != codeUnsettled {
		t.Fatalf("erasing the data of an unfenced placement returned %v", err)
	}
}

func TestLedgerAdmitsErasureOfFormerPlacement(t *testing.T) {
	ledger, err := openLedger(t.TempDir(), func(string) error { return nil })

	if err != nil {
		t.Fatal(err)
	}

	id := uuid.NewString()
	operation := func(kind protocol.Kind, placement int64) protocol.Operation {
		return protocol.Operation{
			ID: uuid.Must(uuid.NewV7()).String(), InstanceID: id, Kind: kind, Attempt: 1, Placement: placement,
		}
	}

	if _, err := ledger.enter(operation(protocol.KindStop, 3)); err != nil {
		t.Fatal(err)
	}

	erase := operation(protocol.KindErase, 1)
	erase.Erase = &protocol.Erase{Placement: 1}

	if _, err := ledger.enter(erase); err != nil {
		t.Fatalf("erasure of a former placement: %v", err)
	}

	if _, err := ledger.enter(operation(protocol.KindStop, 1)); !errors.Is(err, errFenced) {
		t.Fatalf("stop of a former placement returned %v", err)
	}
}

func TestTreeReplacesDataOfAbandonedMoveOnly(t *testing.T) {
	directory := t.TempDir()
	ends := &treeEnds{agent: &Agent{settings: Settings{Directory: directory}}}
	id := uuid.NewString()
	live := filepath.Join(directory, "instances", id)

	commit := func(content string) error {
		job := uuid.NewString()
		staging := ends.staging(job)

		for name, location := range map[string]string{"level": "files", "rows": filepath.Join("volumes", "data")} {
			if err := os.MkdirAll(filepath.Join(staging, location), 0o700); err != nil {
				t.Fatal(err)
			}

			if err := os.WriteFile(filepath.Join(staging, location, name), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}

		target := &treeTarget{ends: ends, transfer: protocol.Transfer{ID: uuid.NewString()}}

		return target.commit(context.Background(), id, job, staging, "digest")
	}

	check := func(want string) {
		t.Helper()

		for _, name := range []string{
			filepath.Join(live, "files", "level"), filepath.Join(directory, "volumes", id, "data", "rows"),
		} {
			if content, err := os.ReadFile(name); err != nil || string(content) != want {
				t.Fatalf("%s holds %q, %v, want %q", name, content, err, want)
			}
		}
	}

	for _, content := range []string{"abandoned", "second"} {
		if err := commit(content); err != nil {
			t.Fatal(err)
		}

		check(content)
	}

	// An accepted operation makes the data the instance's own.
	if err := os.Remove(arrivalPath(live)); err != nil {
		t.Fatal(err)
	}

	if err := commit("third"); err == nil {
		t.Fatal("a transfer replaced live data")
	}

	check("second")
}
