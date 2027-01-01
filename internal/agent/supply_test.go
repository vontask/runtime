package agent

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

func (r *rig) serving(id, content string, names ...string) *protocol.Release {
	r.t.Helper()
	source := r.release(id, id, content)
	for index, name := range names {
		source.Manifest.Workload.Ports = append(source.Manifest.Workload.Ports, release.Port{Name: name, Container: 8080 + index})
	}
	var err error
	if _, source.Digest, err = release.EncodeManifest(source.Manifest); err != nil {
		r.t.Fatal(err)
	}

	return source
}

func TestAgentSuppliesInstanceValues(t *testing.T) {
	r := newRig(t)
	r.location = "203.0.113.7"
	stop := r.start()
	const text = "${runtime.instance.ordinal} ${runtime.agent.id} ${runtime.agent.name} ${runtime.machine.address} ${runtime.port.web}"
	push := func(id string, source *protocol.Release) protocol.Result {
		t.Helper()
		r.push(protocol.Operation{ID: id, Kind: protocol.KindDeploy, Ordinal: 2, Running: true, Release: source})

		return r.result(id)
	}
	succeed(t, push("o1", r.serving("r1", text, "web")))
	fields := strings.Fields(r.live("i1", "app.yml"))
	if len(fields) != 5 || fields[0] != "2" || fields[1] != identity || fields[3] != "203.0.113.7" {
		t.Fatalf("rendered = %q", fields)
	}
	number, err := strconv.Atoi(fields[4])
	if err != nil || number < 20000 || number > 29999 {
		t.Fatalf("port = %q", fields[4])
	}
	// A release without the port, a restart of the agent, and a return to the port keep the number.
	succeed(t, push("o2", r.serving("r2", "none")))
	stop()
	r.start()
	succeed(t, push("o3", r.serving("r3", "again ${runtime.port.web}", "web", "admin")))
	if got := r.live("i1", "app.yml"); got != "again "+fields[4] {
		t.Fatalf("rendered = %q, want port %s", got, fields[4])
	}
	settled := settlement{}
	if err := readRecord(filepath.Join(r.directory, "instances", "i1", "instance.json"), &settled); err != nil || settled.Ports["admin"] == number || len(settled.Ports) != 2 {
		t.Fatalf("ports = %v, %v", settled.Ports, err)
	}
	result := push("o4", r.serving("r4", "${runtime.port.other}", "web"))
	if result.Status != protocol.StatusFailed || result.Code != codeUndefined || r.live("i1", "app.yml") != "again "+fields[4] {
		t.Fatalf("result = %+v", result)
	}
}

func TestPortsAreAllocatedOnceAndExhaust(t *testing.T) {
	busy := map[int]bool{101: true}
	ports := &registry{limits: Range{100, 104}, held: map[string]map[string]int{}, fixed: map[string][]release.Port{}, taken: func(port release.Port) bool { return busy[port.Host] }}
	web, fixed := release.Port{Name: "web"}, release.Port{Name: "fixed", Host: 103}
	first, err := ports.assign("a", []release.Port{web, fixed}, nil)
	if err != nil || len(first) != 1 || first["web"] == 101 || first["web"] == 103 {
		t.Fatalf("first = %v, %v", first, err)
	}
	second, err := ports.assign("b", []release.Port{web}, nil)
	if err != nil || second["web"] == first["web"] || second["web"] == 101 {
		t.Fatalf("second = %v, %v", second, err)
	}
	// Its own application is what uses the port, unless it is not running.
	busy[first["web"]] = true
	web.Host = first["web"]
	if again, err := ports.assign("a", []release.Port{{Name: "web"}}, []release.Port{web}); err != nil || again["web"] != first["web"] {
		t.Fatalf("again = %v, %v", again, err)
	}
	moved, err := ports.assign("a", []release.Port{{Name: "web"}}, nil)
	if err != nil || moved["web"] == first["web"] {
		t.Fatalf("moved = %v, %v", moved, err)
	}
	for number := 100; number <= 104; number++ {
		busy[number] = true
	}
	if _, err := ports.assign("c", []release.Port{{Name: "web"}}, nil); !errors.Is(err, errPorts) {
		t.Fatalf("err = %v", err)
	}
}

func TestOccupiedPortIsRecognised(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := release.Port{Name: "web", Host: listener.Addr().(*net.TCPAddr).Port}
	if !occupied(port) {
		t.Error("a used tcp port counts as free")
	}
	_ = listener.Close()
	if occupied(port) {
		t.Error("a free tcp port counts as used")
	}
	packets, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer packets.Close()
	if !occupied(release.Port{Protocol: "udp", Host: packets.LocalAddr().(*net.UDPAddr).Port}) {
		t.Error("a used udp port counts as free")
	}
}

func TestDamagedRecordKeepsItsPorts(t *testing.T) {
	r := newRig(t)
	stop := r.start()
	succeed(t, r.deploy("o1", r.serving("r1", "${runtime.port.web}", "web")))
	before := r.live("i1", "app.yml")
	stop()
	if err := os.WriteFile(filepath.Join(r.directory, "instances", "i1", "instance.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.start()
	succeed(t, r.deploy("o2", r.serving("r2", "now ${runtime.port.web}", "web")))
	if got := r.live("i1", "app.yml"); got != "now "+before {
		t.Fatalf("rendered = %q, want %s", got, before)
	}
}

// The engine can hold a port for a moment after the container that used it has stopped.
func TestInstanceWaitsForItsOwnPort(t *testing.T) {
	looks := 0
	ports := newRegistry(Range{100, 104})
	ports.taken = func(port release.Port) bool { looks++; return port.Host == 101 && looks < 4 }
	ports.held["a"] = map[string]int{"web": 101}
	ports.fixed["a"] = []release.Port{{Name: "voice", Host: 300}}
	clock := &fakeClock{now: time.Unix(1_800_000_000, 0)}
	agent := &Agent{clock: clock, ports: ports}
	wait := func(limit time.Duration, wanted, published []release.Port) {
		t.Helper()
		done := make(chan struct{})
		go func() { defer close(done); agent.vacate(context.Background(), "a", wanted, published) }()
		for {
			select {
			case <-done:
				return
			case <-time.After(time.Millisecond):
				clock.advance(glancing)
			}
			if clock.Elapsed() > limit {
				t.Fatal("the wait has no end")
			}
		}
	}
	web := []release.Port{{Name: "web"}, {Name: "new", Host: 102}}
	wait(time.Minute, web, nil)
	if held, err := ports.assign("a", web[:1], nil); err != nil || held["web"] != 101 {
		t.Fatalf("held = %v, %v", held, err)
	}

	// Nobody waits for a port that the container publishes, or for one that never was the instance's own.
	ports.taken = func(release.Port) bool { t.Error("looked at a port of no concern"); return false }
	wait(time.Minute, web, []release.Port{{Name: "web", Host: 101}})

	// Something else keeps it, so the instance moves on.
	ports.taken = func(port release.Port) bool { return port.Host == 101 }
	wait(time.Hour, web, nil)
	if held, err := ports.assign("a", web[:1], nil); err != nil || held["web"] == 101 {
		t.Fatalf("held = %v, %v", held, err)
	}
}

func TestPortWithAnAddressLeavesTheOthersFree(t *testing.T) {
	first, second := release.Port{Name: "game", Host: 100, Address: "203.0.113.7"}, release.Port{Name: "game", Host: 100, Address: "203.0.113.8"}
	every, packets := release.Port{Name: "game", Host: 100}, release.Port{Name: "game", Host: 100, Address: "203.0.113.7", Protocol: "udp"}
	for name, item := range map[string]struct {
		one, two release.Port
		clash    bool
	}{
		"same": {first, first, true}, "apart": {first, second, false}, "every address": {first, every, true},
		"from every address": {every, first, true}, "protocol": {first, packets, false},
	} {
		ports := &registry{limits: Range{200, 204}, held: map[string]map[string]int{}, fixed: map[string][]release.Port{}, taken: func(release.Port) bool { return false }}
		if _, err := ports.assign("a", []release.Port{item.one}, nil); err != nil {
			t.Fatal(name, err)
		}
		if _, err := ports.assign("b", []release.Port{item.two}, nil); errors.Is(err, errConflict) != item.clash {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestOccupiedLooksOnlyAtThePortsAddress(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	number := listener.Addr().(*net.TCPAddr).Port
	if !occupied(release.Port{Host: number, Address: "127.0.0.1"}) {
		t.Error("a port in use on its own address counts as free")
	}
	// No network here has this address, so only the engine could tell.
	if occupied(release.Port{Host: number, Address: "203.0.113.7"}) {
		t.Error("a port in use on another address counts as used")
	}
	if !attached("127.0.0.1") || attached("203.0.113.7") || attached("") {
		t.Error("attached does not follow the interfaces")
	}
}
