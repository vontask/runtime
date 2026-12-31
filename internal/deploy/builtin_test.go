package deploy

import (
	"maps"
	"testing"

	"github.com/vontask/runtime/internal/release"
)

func TestTreeDependsOnlyOnBuiltinsItUses(t *testing.T) {
	w := newWorld(t)
	engine := w.open(nil)
	defer engine.Close()
	source := w.pack(map[string]string{"app.yml": "port ${runtime.port.web}", "note.txt": "agent ${runtime.agent.name}"})
	source.Manifest.Files[1].Template = false
	source.Manifest.Workload.Ports = []release.Port{{Name: "web", Container: 80}, {Name: "admin", Container: 81, Host: 9000}}
	source.Digest = ""
	_, before, err := release.EncodeManifest(source.Manifest)
	check(t, err)
	source.Ports = map[string]int{"web": 20001, "admin": 20002}
	source.Builtins = map[string]string{"runtime.port.web": "20001", "runtime.agent.name": "one"}
	first, err := engine.Prepare(t.Context(), source)
	check(t, err)
	workload, err := engine.Workload(first)
	check(t, err)
	if workload.Ports[0].Host != 20001 || workload.Ports[1].Host != 9000 || !maps.Equal(first.Builtins, map[string]string{"runtime.port.web": "20001"}) {
		t.Fatalf("ports = %+v, builtins = %v", workload.Ports, first.Builtins)
	}
	if _, after, _ := release.EncodeManifest(source.Manifest); after != before {
		t.Error("allocating a port changed the manifest")
	}
	source.Builtins = map[string]string{"runtime.port.web": "20001", "runtime.agent.name": "two"}
	if second, err := engine.Prepare(t.Context(), source); err != nil || second.ID != first.ID {
		t.Errorf("an unused value caused another tree: %v", err)
	}
	source.Builtins["runtime.port.web"] = "20005"
	if third, err := engine.Prepare(t.Context(), source); err != nil || third.ID == first.ID {
		t.Errorf("a changed value was ignored: %v", err)
	}
}
