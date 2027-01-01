package agent

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/discovery"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// discovering rigs an agent whose policy can change while it runs.
func discovering(t *testing.T, wanted protocol.Discovery) (*rig, *atomic.Pointer[protocol.Mandate]) {
	t.Helper()
	policy := &atomic.Pointer[protocol.Mandate]{}
	policy.Store(&protocol.Mandate{Discovery: &wanted})
	r := newRig(t)
	r.mandate = func(string) *protocol.Mandate { return policy.Load() }

	return r, policy
}

func (r *rig) place(name string, content string) {
	r.t.Helper()
	target := filepath.Join(r.directory, "instances", "i1", "files", filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) inventories() []protocol.Inventory {
	var found []protocol.Inventory
	r.plane.with(func() { found = append(found, r.plane.inventories...) })

	return found
}

// idle lets time pass in steps that are longer than those of an operation.
func (r *rig) idle(duration time.Duration) {
	r.t.Helper()
	began := r.clock.Elapsed()
	r.step = max(5*time.Second, duration/2000)
	r.until(duration.String()+" have passed", func() bool { return r.clock.Elapsed()-began > duration })
	r.step = 0
}

// inventory waits for the next delivered search after the given number.
func (r *rig) inventory(after int) (protocol.Inventory, map[string]protocol.Candidate) {
	r.t.Helper()
	r.until("another inventory arrives", func() bool { return len(r.inventories()) > after })
	latest := r.inventories()[after]
	files := map[string]protocol.Candidate{}
	for _, candidate := range latest.Candidates {
		files[candidate.Path] = candidate
	}

	return latest, files
}

func TestSearchListsWhatNoReleaseOwns(t *testing.T) {
	r, _ := discovering(t, protocol.Discovery{Request: 7, Rules: []protocol.DiscoveryRule{
		{Pattern: "**", Content: true}, {Pattern: "cache/**", Exclude: true}, {Pattern: "names/**"},
	}})
	mandate := r.mandate
	r.mandate = nil
	stop := r.start()
	succeed(t, r.deploy("o1", r.release("r1", "one", "managed")))
	stop()

	r.place("plugins/a.yml", "greeting: hello\n")
	r.place("plugins/empty.txt", "")
	r.place("names/only.txt", "name")
	r.place("cache/x.txt", "x")
	r.place("logs/latest.log", "log")
	r.place("data/users.db", "SQLite format 3\x00")
	r.place("bin/tool", "a\x00b")
	r.place("world/level.dat", "level")
	r.place("world/region/r.0.0.mca", "region")
	r.place("large.txt", strings.Repeat("text\n", discovery.ContentLimit))

	r.mandate = mandate
	r.start()

	latest, files := r.inventory(0)
	if !latest.Complete || latest.Limit != "" || latest.Request != 7 ||
		latest.ReleaseID != "r1" || latest.Placement != 1 {
		t.Fatalf("%+v", latest)
	}
	reasons := map[string]discovery.Reason{
		"plugins/a.yml": "", "plugins/empty.txt": "", "names/only.txt": discovery.Off, "logs/latest.log": discovery.Log,
		"data/users.db": discovery.Database, "bin/tool": discovery.Binary, "world": discovery.World,
		"large.txt": discovery.TooLarge,
	}
	for name, reason := range reasons {
		candidate, exists := files[name]
		if !exists || candidate.Withheld != string(reason) {
			t.Errorf("%s: %+v", name, candidate)
		}
		if reason != "" && candidate.Content != nil {
			t.Errorf("%s was sent although it is %s", name, reason)
		}
	}
	if len(files) != len(reasons) {
		t.Errorf("%d files instead of %d: %v", len(files), len(reasons), files)
	}
	if string(files["plugins/a.yml"].Content) != "greeting: hello\n" ||
		files["plugins/a.yml"].Digest != release.HashContent([]byte("greeting: hello\n")) {
		t.Errorf("%+v", files["plugins/a.yml"])
	}
	if files["bin/tool"].Digest != release.HashContent([]byte("a\x00b")) {
		t.Errorf("%+v", files["bin/tool"])
	}
	if files["large.txt"].Digest != release.HashContent([]byte(strings.Repeat("text\n", discovery.ContentLimit))) {
		t.Errorf("%+v", files["large.txt"])
	}
}

func TestSearchNeverSendsCredentials(t *testing.T) {
	const password = "correct-horse-battery"

	r, _ := discovering(t, protocol.Discovery{Rules: []protocol.DiscoveryRule{{Pattern: "**", Content: true}}})
	content := "host: db\npassword: " + password + "\nmotd: ${player}\n"
	mandate := r.mandate
	r.mandate = nil
	stop := r.start()
	succeed(t, r.deploy("o1", r.release("r1", "one", "managed")))
	stop()

	r.place("database.yml", content)
	r.place(".env", "TOKEN="+password)
	// The release's own secret stands where no name points to it.
	r.place("notes.txt", "remember hunter2 for later")
	r.place("large.yml", "password: "+password+"\n"+strings.Repeat("a: b\n", discovery.ContentLimit))
	r.mandate = mandate
	r.start()

	latest, files := r.inventory(0)
	encoded, _ := json.Marshal(latest)
	for _, secret := range []string{password, "hunter2"} {
		if strings.Contains(string(encoded), secret) || strings.Contains(r.logs.String(), secret) {
			t.Fatalf("%q left the machine: %s", secret, encoded)
		}
		for _, candidate := range files {
			if strings.Contains(string(candidate.Content), secret) {
				t.Fatalf("%s holds %q", candidate.Path, secret)
			}
		}
	}

	masked := files["database.yml"]
	if len(masked.Findings) != 1 || !strings.Contains(string(masked.Content), "${"+masked.Findings[0].Reference+"}") ||
		!strings.Contains(string(masked.Content), "$${player}") {
		t.Errorf("%+v %s", masked, masked.Content)
	}
	if masked.Digest == "" || masked.Digest == release.HashContent([]byte(content)) {
		t.Errorf("the digest %q confirms a guess", masked.Digest)
	}
	for _, name := range []string{".env", "notes.txt", "large.yml"} {
		if file := files[name]; file.Withheld != string(discovery.Credentials) || file.Content != nil {
			t.Errorf("%s: %+v", name, file)
		}
	}
	if files[".env"].Digest != "" || files["large.yml"].Digest != "" {
		t.Error("a digest was sent for a file of credentials")
	}
	if files["notes.txt"].Digest == release.HashContent([]byte("remember hunter2 for later")) {
		t.Error("the digest of a text with a secret was not keyed")
	}

	// The key stays, so that an unchanged file is recognised after a restart.
	repeated := files["database.yml"].Digest
	r.place("another.yml", "a: b\n")
	r.clock.advance(rediscovery)
	if _, files = r.inventory(len(r.inventories())); files["database.yml"].Digest != repeated {
		t.Error("the digest of an unchanged file changed")
	}
}

func TestSearchRepeatsOnlyWithAReason(t *testing.T) {
	r, policy := discovering(t, protocol.Discovery{Rules: []protocol.DiscoveryRule{{Pattern: "*.txt"}}})
	stop := r.start()
	succeed(t, r.deploy("o1", r.release("r1", "one", "managed")))
	r.inventory(0)

	r.place("a.txt", "a")
	r.idle(time.Hour)
	if count := len(r.inventories()); count != 1 {
		t.Fatalf("%d searches without a reason", count)
	}

	// Reading the record would keep Windows from replacing it.
	recorded := func() time.Time {
		info, err := os.Stat(filepath.Join(r.directory, "discovery", "i1.json"))
		if err != nil {
			t.Fatal(err)
		}

		return info.ModTime()
	}
	first := recorded()

	// Somebody asks for another one.
	policy.Store(&protocol.Mandate{Discovery: &protocol.Discovery{
		Request: 1, Rules: []protocol.DiscoveryRule{{Pattern: "*.txt"}},
	}})
	if latest, files := r.inventory(1); latest.Request != 1 || len(files) != 1 {
		t.Fatalf("%+v", latest)
	}

	// A restart is no reason once the search was recorded, which happens after its delivery.
	r.until("the search is recorded", func() bool { return !recorded().Equal(first) })
	stop()
	stop = r.start()
	r.idle(time.Hour)
	if count := len(r.inventories()); count != 2 {
		t.Fatalf("%d searches after a restart", count)
	}

	// A new release is one, and so is an outage that swallowed the result.
	r.plane.with(func() { r.plane.refusing = http.StatusServiceUnavailable })
	succeed(t, r.deploy("o2", r.release("r2", "one", "changed")))
	r.until("the inventory is refused", func() bool {
		var refused int
		r.plane.with(func() {
			for _, kind := range r.plane.order {
				if kind == "inventories" {
					refused++
				}
			}
		})

		return refused > 2
	})
	r.plane.with(func() { r.plane.refusing = 0 })
	if latest, _ := r.inventory(2); latest.ReleaseID != "r2" {
		t.Fatalf("%+v", latest)
	}

	// Without a policy nothing is searched, whatever happens.
	policy.Store(nil)
	succeed(t, r.deploy("o3", r.release("r3", "one", "again")))
	r.idle(2 * rediscovery)
	if count := len(r.inventories()); count != 3 {
		t.Fatalf("%d searches without a policy", count)
	}
	stop()
}

func TestNewFilesForAdoptionCauseASearch(t *testing.T) {
	r, _ := discovering(t, protocol.Discovery{Rules: []protocol.DiscoveryRule{
		{Pattern: "**"}, {Pattern: "plugins/*.yml", Adopt: true},
	}})
	r.start()
	succeed(t, r.deploy("o1", r.release("r1", "one", "managed")))
	r.inventory(0)

	r.place("other/a.yml", "a: b\n")
	r.idle(10 * time.Minute)
	if count := len(r.inventories()); count != 1 {
		t.Fatalf("%d searches for a file that nothing adopts", count)
	}

	r.place("plugins/a.yml", "a: b\n")
	// The pause after a look grows with its length, which these steps shorten.
	r.step = 5 * time.Second
	if _, files := r.inventory(1); string(files["plugins/a.yml"].Content) != "a: b\n" {
		t.Fatalf("%+v", files)
	}
}

func TestInventoryStaysWithinItsBounds(t *testing.T) {
	r, _ := discovering(t, protocol.Discovery{Rules: []protocol.DiscoveryRule{{Pattern: "**", Content: true}}})
	mandate := r.mandate
	r.mandate = nil
	stop := r.start()
	succeed(t, r.deploy("o1", r.release("r1", "one", "managed")))
	stop()
	for index := range 60 {
		r.place("texts/"+strings.Repeat("a", index+1), strings.Repeat("ab c\n", discovery.ContentLimit/5))
	}
	r.mandate = mandate
	r.start()

	latest, files := r.inventory(0)
	encoded, _ := json.Marshal(latest)
	if len(encoded) > heaviest || len(files) != 60 || !latest.Complete || latest.Limit != discovery.LimitContent {
		t.Fatalf("%d bytes, %d files, limit %q", len(encoded), len(files), latest.Limit)
	}
	if len(latest.Folders) != 1 || latest.Folders[0].Path != "texts" || latest.Folders[0].Files != 60 {
		t.Errorf("%+v", latest.Folders)
	}
}
