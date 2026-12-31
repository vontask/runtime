package agent

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

func (r *rig) volume(instance, name string) string {
	return filepath.Join(r.directory, "volumes", instance, name)
}

func (r *rig) keep(instance, volume, content string) {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.volume(instance, volume), "level.dat"), []byte(content), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) kept(instance, volume string) string {
	content, _ := os.ReadFile(filepath.Join(r.volume(instance, volume), "level.dat"))
	return string(content)
}

// bereave leaves the volume of a removed instance beside a stopped one that has its own.
func (r *rig) bereave() {
	r.t.Helper()
	volumes := func(workload *release.Workload) {
		workload.Volumes = []release.Volume{{Name: "world", Mount: "/data/world"}}
	}
	first := protocol.Operation{ID: "a1", InstanceID: "old", Kind: protocol.KindDeploy, Release: r.native("r1", "x", volumes)}
	r.push(first)
	succeed(r.t, r.result("a1"))
	r.keep("old", "world", "old world")
	r.push(protocol.Operation{ID: "a2", InstanceID: "old", Kind: protocol.KindRemove})
	succeed(r.t, r.result("a2"))
	succeed(r.t, r.deploy("a3", r.native("r1", "x", volumes)))
	r.keep("i1", "world", "new world")
}

func take(id string, replace bool) protocol.Operation {
	return protocol.Operation{ID: id, Kind: protocol.KindTakeover, Takeover: &protocol.Takeover{
		InstanceID: "old", Volume: "world", Name: "world", Replace: replace,
	}}
}

func TestTakeoverExchangesVolumes(t *testing.T) {
	r := newRig(t)
	newGuarded(r)
	r.start()
	r.bereave()
	r.push(take("b1", true))
	if result := r.result("b1"); result.Code != codeRunning {
		t.Fatalf("a running instance took a volume over: %+v", result)
	}
	r.push(protocol.Operation{ID: "b2", Kind: protocol.KindStop})
	succeed(t, r.result("b2"))
	r.push(take("b3", false))
	if result := r.result("b3"); result.Code != codeOccupied || r.kept("i1", "world") != "new world" {
		t.Fatalf("data was replaced without permission: %+v", result)
	}
	r.push(take("b4", true))
	succeed(t, r.result("b4"))
	if r.kept("i1", "world") != "old world" || r.kept("old", "world") != "new world" {
		t.Fatalf("after the exchange: %q and %q", r.kept("i1", "world"), r.kept("old", "world"))
	}
	// An empty volume of its own is not worth keeping, and then nothing is left of the removed instance's.
	if err := os.Remove(filepath.Join(r.volume("i1", "world"), "level.dat")); err != nil {
		t.Fatal(err)
	}
	r.push(take("b5", false))
	succeed(t, r.result("b5"))
	if _, err := os.Stat(r.volume("old", "")); !errors.Is(err, os.ErrNotExist) || r.kept("i1", "world") != "new world" {
		t.Fatalf("an empty directory was retained: %v", err)
	}
	r.push(take("b6", true))
	if result := r.result("b6"); result.Code != codeAbsent || r.kept("i1", "world") != "new world" {
		t.Fatalf("a missing volume was taken over: %+v", result)
	}
}

func TestTakeoverEvidenceNamesSourceAndVerification(t *testing.T) {
	r := newRig(t)
	newGuarded(r)
	r.start()
	r.bereave()
	r.push(protocol.Operation{ID: "b1", Kind: protocol.KindStop})
	succeed(t, r.result("b1"))
	source := &protocol.TakeoverSource{
		InstanceName: "old-world", ApplicationID: "11111111-1111-1111-1111-111111111111",
		EnvironmentID: "22222222-2222-2222-2222-222222222222", AgentID: identity, Placement: 4,
		Provider: "docker", CapturedAt: time.Unix(1_800_000_000, 0).UTC(),
	}
	r.push(protocol.Operation{ID: "b2", Kind: protocol.KindTakeover, Takeover: &protocol.Takeover{
		InstanceID: "old", Volume: "world", Name: "world", Replace: true, Source: source,
	}})
	succeed(t, r.result("b2"))
	r.until("the exchange evidence ends", func() bool {
		ended := false
		r.plane.with(func() {
			for _, record := range r.plane.auditor.records {
				if record.Action == protocol.ActionExchange && record.Phase == protocol.PhaseEnded {
					ended = true
				}
			}
		})

		return ended
	})
	var records []protocol.Record
	r.plane.with(func() { records = append(records, r.plane.auditor.records...) })
	announced, ended := false, false
	for _, record := range records {
		if record.Action != protocol.ActionExchange || record.OperationID != "b2" {
			continue
		}
		if record.Exchange == nil {
			t.Fatalf("exchange evidence has no provenance: %+v", record)
		}
		exchange := record.Exchange
		if exchange.Volume != "world" || exchange.SourceInstanceID != "old" || exchange.SourceVolume != "world" ||
			!reflect.DeepEqual(exchange.Source, source) {
			t.Fatalf("exchange provenance = %+v", exchange)
		}
		switch record.Phase {
		case protocol.PhaseAnnounced:
			announced = true
			if exchange.Verification != protocol.VerificationPending || record.Outcome != "" {
				t.Fatalf("announced exchange = %+v, %+v", record, exchange)
			}
		case protocol.PhaseEnded:
			ended = true
			if exchange.Verification != protocol.VerificationVerified || record.Outcome != protocol.StatusSucceeded {
				t.Fatalf("ended exchange = %+v, %+v", record, exchange)
			}
		}
	}
	if !announced || !ended {
		t.Fatalf("announced = %v, ended = %v, records = %+v", announced, ended, records)
	}
}

// Whatever step is interrupted, a restarted agent finishes the exchange, and neither volume is lost.
func TestInterruptedTakeoverIsFinished(t *testing.T) {
	for _, step := range []string{"volume:claim", "volume:retain", "volume:place"} {
		t.Run(step, func(t *testing.T) {
			r := newRig(t)
			newGuarded(r)
			var broken atomic.Bool
			r.fault = func(current string) error {
				if current == step && broken.Load() {
					return errors.New("the power failed")
				}
				return nil
			}
			stop := r.start()
			r.bereave()
			r.push(protocol.Operation{ID: "b1", Kind: protocol.KindStop})
			succeed(t, r.result("b1"))
			broken.Store(true)
			r.push(take("b2", true))
			if result := r.result("b2"); result.Status != protocol.StatusFailed {
				t.Fatalf("result = %+v", result)
			}
			// Nothing may start on a volume between two owners.
			r.push(protocol.Operation{ID: "b3", Kind: protocol.KindStart})
			if result := r.result("b3"); result.Status != protocol.StatusFailed {
				t.Fatalf("result = %+v", result)
			}
			stop()
			broken.Store(false)
			r.start()
			r.push(protocol.Operation{ID: "b4", Kind: protocol.KindStart})
			succeed(t, r.result("b4"))
			if r.kept("i1", "world") != "old world" || r.kept("old", "world") != "new world" {
				t.Fatalf("after the exchange: %q and %q", r.kept("i1", "world"), r.kept("old", "world"))
			}
		})
	}
}

func TestSessionFilesInVolumes(t *testing.T) {
	h := newHost(t)
	h.start()
	succeed(t, h.deploy("o1", h.release("r1", "a", "live")))
	h.connected()
	if err := os.MkdirAll(h.volume("i1", "world"), 0o700); err != nil {
		t.Fatal(err)
	}
	// The name belongs to the release in the live directory and to nobody in the volume.
	write := protocol.FileRequest{Action: protocol.FileWrite, Volume: "world", Path: "app.yml"}
	if _, _, err := h.file(write, "saved", nil); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(h.volume("i1", "world"), "app.yml"))
	if err != nil || string(content) != "saved" || h.live("i1", "app.yml") != "live" {
		t.Fatalf("content = %q, %v", content, err)
	}
	reply, _, err := h.file(protocol.FileRequest{Action: protocol.FileList, Volume: "world"}, "", nil)
	if err != nil || len(reply.Entries) != 1 || reply.Entries[0].Managed {
		t.Errorf("reply = %+v, %v", reply, err)
	}
	for volume, code := range map[string]string{"absent": codeAbsent, "../i1": codeInvalid} {
		_, _, err = h.file(protocol.FileRequest{Action: protocol.FileList, Volume: volume}, "", nil)
		refused(t, code, err)
	}
	_, _, err = h.file(protocol.FileRequest{Action: protocol.FileRead, Volume: "world", Path: "../../../identity.json"}, "", nil)
	if err == nil {
		t.Error("a volume session left its volume")
	}
	h.empty()
}
