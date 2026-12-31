package imports_test

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/asset/assettest"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
)

const (
	get  = http.MethodGet
	post = http.MethodPost

	partSize = 16 << 20
)

type object = map[string]any

type remotes = map[asset.Purpose]asset.Access

// cache is the storage of a DVC remote, written as DVC does.
type cache struct {
	*testing.T
	store *asset.Remote
}

func fill(t *testing.T, access asset.Access) *cache {
	return &cache{T: t, store: asset.NewRemote(access)}
}

func sum(content []byte) string {
	digest := md5.Sum(content)

	return hex.EncodeToString(digest[:])
}

func (cache *cache) save(digest string, legacy bool, content []byte) {
	cache.Helper()

	key := digest[:2] + "/" + digest[2:]

	if !legacy {
		key = "files/md5/" + key
	}

	if err := cache.store.Save(cache.Context(), key, content); err != nil {
		cache.Fatal(err)
	}
}

// add stores a file and returns what its pointer says. DVC 2 hashed text with other line endings than it stored.
func (cache *cache) add(content []byte, legacy bool, text bool) string {
	cache.Helper()

	digest := sum(content)

	if text {
		digest = sum(bytes.ReplaceAll(content, []byte("\r\n"), []byte("\n")))
	}

	cache.save(digest, legacy, content)

	return digest
}

// directory stores a list of files that are stored already, given as pairs of a path and a digest.
func (cache *cache) directory(legacy bool, pairs ...string) string {
	cache.Helper()

	var list []map[string]string

	for index := 0; index < len(pairs); index += 2 {
		list = append(list, map[string]string{"relpath": pairs[index], "md5": pairs[index+1]})
	}

	content, _ := json.Marshal(list)
	digest := sum(content)

	cache.save(digest+".dir", legacy, content)

	return digest + ".dir"
}

func (cache *cache) keys() []string {
	cache.Helper()

	var keys []string

	err := cache.store.Walk(cache.Context(), "", func(found []string) error {
		keys = append(keys, found...)

		return nil
	})

	if err != nil {
		cache.Fatal(err)
	}

	slices.Sort(keys)

	return keys
}

type site struct {
	*controltest.Control
	root   *controltest.Caller
	prefix string
	lobby  uuid.UUID
	arena  uuid.UUID
}

func stored(source asset.Access, rate int64) func(*settings.Settings) {
	return func(configured *settings.Settings) {
		if configured.Assets.Directory == "" {
			panic("assets need a directory")
		}

		configured.Storage = settings.Storage{Profiles: map[string]settings.Profile{
			"dvc": {Remotes: remotes{asset.PurposeImports: source}},
		}}
		configured.Transfers.Rate = rate
	}
}

func start(t *testing.T, change func(*settings.Settings)) *site {
	t.Helper()

	control := controltest.Start(t, change)
	site := &site{Control: control, root: control.Setup(t)}
	workspace, prefix := controltest.Tenant(t, site.root, "main")

	site.prefix = prefix

	scope := func(slug string) uuid.UUID {
		return controltest.Expect[generated.Scope](t, site.root, 201, post, prefix+"/scopes", object{
			"parentId": workspace.RootScopeID, "kind": "application", "slug": slug, "name": slug,
		}).ID
	}

	site.lobby, site.arena = scope("lobby"), scope("arena")

	return site
}

func (site *site) member(t *testing.T, name string, role string, scope uuid.UUID) (*controltest.Caller, uuid.UUID) {
	t.Helper()

	email := name + "@example.com"
	created := controltest.Expect[generated.Member](t, site.root, 201, post, site.prefix+"/members",
		object{"email": email, "name": name, "password": controltest.Password})
	grant := controltest.Expect[generated.Grant](t, site.root, 201, post, site.prefix+"/grants",
		object{"subjectId": created.UserID, "subjectKind": "user", "role": role, "scopeId": scope})

	return site.Enter(t, email), grant.ID
}

func request(trial bool, pointers ...object) object {
	return object{
		"profile": "dvc", "commit": strings.Repeat("a", 40), "label": "aaaa", "dryRun": trial, "pointers": pointers,
	}
}

func (site *site) begin(t *testing.T, caller *controltest.Caller, body object) generated.AssetImport {
	t.Helper()

	return controltest.Expect[generated.AssetImport](t, caller, 201, post, site.prefix+"/asset-imports", body)
}

func (site *site) read(t *testing.T, id uuid.UUID) generated.AssetImport {
	t.Helper()

	return controltest.Expect[generated.AssetImport](t, site.root, 200, get, site.path(id), nil)
}

func (site *site) path(id uuid.UUID) string {
	return site.prefix + "/asset-imports/" + id.String()
}

func (site *site) until(t *testing.T, id uuid.UUID, reached func(generated.AssetImport) bool) generated.AssetImport {
	t.Helper()

	deadline := time.Now().Add(time.Minute)

	for {
		found := site.read(t, id)

		if reached(found) {
			return found
		}

		if time.Now().After(deadline) {
			t.Fatalf("the import stays at %+v: %s", found, site.Logs.String())
		}

		time.Sleep(50 * time.Millisecond)
	}
}

func over(found generated.AssetImport) bool {
	return found.FinishedAt != nil
}

// finish waits for an import and returns its entries by path.
func (site *site) finish(
	t *testing.T,
	id uuid.UUID,
	state generated.AssetImportState,
) (generated.AssetImport, map[string]generated.AssetImportEntry) {
	t.Helper()

	found := site.until(t, id, over)
	entries := map[string]generated.AssetImportEntry{}
	cursor := ""

	for {
		page := controltest.Expect[generated.AssetImportEntryPage](
			t, site.root, 200, get, site.path(id)+"/entries?limit=3"+cursor, nil,
		)

		for _, item := range page.Items {
			entries[item.Path] = item
		}

		if page.NextCursor == nil {
			break
		}

		cursor = "&cursor=" + *page.NextCursor
	}

	if found.State != state {
		t.Fatalf("the import ended as %+v with %+v", found, entries)
	}

	return found, entries
}

func (site *site) holds(t *testing.T, entry generated.AssetImportEntry, content []byte) {
	t.Helper()

	if entry.State != generated.EntryPublished || entry.AssetID == nil || entry.Version == nil {
		t.Errorf("%s is %+v", entry.Path, entry)

		return
	}

	path := fmt.Sprintf("%s/assets/%s/versions/%d/content", site.prefix, *entry.AssetID, *entry.Version)
	response := site.root.Send(t, get, path, nil)

	if response.Status != 200 || !bytes.Equal(response.Body, content) {
		t.Errorf("%s: status %d with %d bytes", entry.Path, response.Status, len(response.Body))
	}
}

func (site *site) count(t *testing.T, statement string) int {
	t.Helper()

	var count int

	if err := site.Pool.QueryRow(t.Context(), statement).Scan(&count); err != nil {
		t.Fatal(err)
	}

	return count
}

const (
	versions = "SELECT count(*) FROM asset_versions"

	moved = "SELECT count(*) FROM transfers"
)

func noise(size int, seed uint64) []byte {
	random := rand.New(rand.NewPCG(seed, 0))
	content := make([]byte, size)

	for index := range content {
		content[index] = byte(random.Uint32())
	}

	return content
}

func TestImportPublishesWhatIsVerified(t *testing.T) {
	source := assettest.Start(t, "")
	source.Prefix = "team/dvc"

	files := fill(t, source)
	text := []byte("one\r\ntwo\r\n")
	large := noise(2*partSize+5, 1)
	plugin, readme, second := []byte("plugin"), []byte("readme"), []byte("second")

	files.save(strings.Repeat("d", 32), false, []byte("something else"))

	list := files.directory(false, "config/a.txt", files.add(readme, false, false), "b.jar", files.add(plugin, false, false))
	old := files.directory(true, "x.txt", files.add(text, true, true))
	gone := files.directory(false, "lost.txt", strings.Repeat("e", 32))

	pointers := []object{
		{"scopeId": nil, "path": "plugins/New.jar", "md5": files.add(plugin, false, false), "size": len(plugin)},
		{"scopeId": nil, "path": "plugins/Old.jar", "md5": files.add(second, true, false), "legacy": true, "size": len(second)},
		{"scopeId": nil, "path": "notes/crlf.txt", "md5": files.add(text, true, true), "legacy": true, "size": len(text)},
		{"scopeId": nil, "path": "maps/large.bin", "md5": files.add(large, false, false), "size": len(large), "name": "map.bin"},
		{"scopeId": nil, "path": "new", "md5": list, "size": 12}, {"scopeId": nil, "path": "old", "md5": old, "legacy": true},
		{"scopeId": nil, "path": "gone", "md5": gone},
		{"scopeId": nil, "path": "bad/missing.jar", "md5": strings.Repeat("f", 32), "size": 4},
		{"scopeId": nil, "path": "bad/damaged.jar", "md5": strings.Repeat("d", 32), "size": 14},
		{"scopeId": nil, "path": "bad/shorter.jar", "md5": sum(readme), "size": 7},
		// DVC 3 converts nothing, so the same difference is damage there.
		{"scopeId": nil, "path": "bad/strict.txt", "md5": sum([]byte("one\ntwo\n")), "size": len(text)},
		{"scopeId": nil, "path": "bad/versioned.jar", "problem": "cloud_versioned"},
		{"scopeId": nil, "path": "bad/nowhere", "md5": strings.Repeat("9", 32) + ".dir"},
		{"scopeId": nil, "path": "one/same.jar", "md5": sum(plugin)},
		{"scopeId": nil, "path": "two/same.jar", "md5": sum(readme)},
	}

	files.save(sum([]byte("one\ntwo\n")), false, text)

	site := start(t, stored(source, 0))

	for _, pointer := range pointers {
		pointer["scopeId"] = site.lobby
	}

	// The same content belongs to another application as well.
	pointers = append(pointers, object{"scopeId": site.arena, "path": "arena/New.jar", "md5": sum(plugin)})
	before := files.keys()

	trial, planned := site.finish(t, site.begin(t, site.root, request(true, pointers...)).ID, generated.ImportIncomplete)

	if trial.Published != 0 || site.count(t, versions) != 0 || site.count(t, moved) != 0 {
		t.Errorf("a dry run published something: %+v", trial)
	}

	// A dry run cannot see that content differs, only that an object is missing or has another size.
	if planned["plugins/New.jar"].State != generated.EntryReady || planned["gone/lost.txt"].State != generated.EntryBlocked ||
		planned["bad/damaged.jar"].State != generated.EntryReady || trial.Blocked != 7 || trial.Files != 17 {
		t.Errorf("planned %+v, %+v", trial, planned)
	}

	result, entries := site.finish(t, site.begin(t, site.root, request(false, pointers...)).ID, generated.ImportIncomplete)

	for path, content := range map[string][]byte{
		"plugins/New.jar": plugin, "plugins/Old.jar": second, "notes/crlf.txt": text, "maps/large.bin": large,
		"new/config/a.txt": readme, "new/b.jar": plugin, "old/x.txt": text, "arena/New.jar": plugin,
	} {
		site.holds(t, entries[path], content)

		if entries[path].Converted != bytes.Equal(content, text) {
			t.Errorf("%s: converted = %t", path, entries[path].Converted)
		}
	}

	if entries["new/config/a.txt"].Name != "new-config-a.txt" || entries["maps/large.bin"].Name != "map.bin" {
		t.Errorf("names: %+v", entries)
	}

	for path, code := range map[string]string{
		"gone/lost.txt": "object_missing", "bad/missing.jar": "object_missing", "bad/damaged.jar": "object_mismatch",
		"bad/shorter.jar": "object_mismatch", "bad/strict.txt": "object_mismatch", "bad/versioned.jar": "cloud_versioned",
		"bad/nowhere": "object_missing", "one/same.jar": "name_conflict", "two/same.jar": "name_conflict",
	} {
		if entry := entries[path]; entry.State != generated.EntryBlocked || entry.Code == nil || *entry.Code != code ||
			entry.AssetID != nil {
			t.Errorf("%s is %+v, want %s", path, entry, code)
		}
	}

	if result.Published != 8 || result.Blocked != 9 || result.Files != 17 || result.Received != result.Size {
		t.Errorf("result = %+v", result)
	}

	listed := controltest.Expect[generated.TransferPage](t, site.root, 200, get, site.prefix+"/transfers?finished=true", nil)

	if !slices.ContainsFunc(listed.Items, func(item generated.Transfer) bool {
		return item.Purpose == "asset" && item.State == generated.TransferStateSucceeded && item.Digest != nil &&
			*item.Source.Path == "maps/large.bin" && *item.Target.Path == "map.bin"
	}) {
		t.Errorf("transfers = %+v", listed.Items)
	}

	// Repeating reads no object again and publishes nothing twice.
	present, transfers := site.count(t, versions), site.count(t, "SELECT count(*) FROM transfers WHERE state = 'succeeded'")
	again, repeated := site.finish(t, site.begin(t, site.root, request(false, pointers...)).ID, generated.ImportIncomplete)

	if again.Published != 8 || site.count(t, versions) != present ||
		site.count(t, "SELECT count(*) FROM transfers WHERE state = 'succeeded'") != transfers {
		t.Errorf("repeating changed something: %+v", again)
	}

	for path, entry := range repeated {
		if entry.State == generated.EntryPublished && (!entry.Stored || entry.TransferID != nil ||
			*entry.Version != *entries[path].Version || entry.Converted != entries[path].Converted) {
			t.Errorf("%s became %+v", path, entry)
		}
	}

	if !slices.Equal(before, files.keys()) {
		t.Error("the storage of DVC was changed")
	}

	if site.count(t, "SELECT count(*) FROM audits WHERE action = 'asset.published' AND actor_name = 'Root'") < 8 ||
		site.count(t, "SELECT count(*) FROM audits WHERE action = 'import.created'") != 3 ||
		site.count(t, "SELECT count(*) FROM audits WHERE action = 'import.completed' AND outcome = 'failed'") != 3 {
		t.Error("audit records are missing")
	}
}

func TestImportNeedsOnlyAReadingKey(t *testing.T) {
	garage := assettest.StartGarage(t)

	garage.Bucket(t, "dvc")

	files := fill(t, garage.Key(t, "dvc", "read", "write"))
	large := noise(partSize+1, 2)
	digest := files.directory(false, "a/large.bin", files.add(large, false, false))
	site := start(t, stored(garage.Key(t, "dvc", "read"), 0))

	_, entries := site.finish(t, site.begin(t, site.root, request(false,
		object{"scopeId": site.lobby, "path": "maps", "md5": digest},
	)).ID, generated.ImportSucceeded)

	site.holds(t, entries["maps/a/large.bin"], large)
}

func TestUnsafePathsFailTheImport(t *testing.T) {
	source := (&assettest.Fake{}).Serve(t)
	files := fill(t, source)
	good := files.add([]byte("good"), false, false)
	site := start(t, stored(source, 0))

	for _, path := range []string{"../../etc/passwd", "/etc/passwd", `..\evil`, "C:/evil"} {
		found, entries := site.finish(t, site.begin(t, site.root, request(false,
			object{"scopeId": site.lobby, "path": "good.txt", "md5": good},
			object{"scopeId": site.lobby, "path": "data", "md5": files.directory(false, "fine", good, path, good)},
		)).ID, generated.ImportFailed)

		if *found.Code != "path_unsafe" || *entries["data"].Code != "path_unsafe" || site.count(t, versions) != 0 {
			t.Errorf("%s: %+v, %+v", path, found, entries)
		}

		controltest.Refuse(t, site.root, "invalid_request", post, site.prefix+"/asset-imports", request(false,
			object{"scopeId": site.lobby, "path": path, "md5": good}))
	}

	damaged := strings.Repeat("c", 32)

	files.save(damaged+".dir", false, []byte(`[{"md5":"`+good+`","relpath":"a"}]`))

	_, entries := site.finish(t, site.begin(t, site.root, request(false,
		object{"scopeId": site.lobby, "path": "data", "md5": damaged + ".dir"},
	)).ID, generated.ImportIncomplete)

	if len(entries) != 1 || *entries["data"].Code != "object_mismatch" {
		t.Errorf("a damaged list was used: %+v", entries)
	}
}

// watched counts the requests to a store, which can also be made to fail.
type watched struct {
	next http.Handler

	mutex sync.Mutex

	changes int

	broken bool
}

func (store *watched) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	store.mutex.Lock()

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		store.changes++
	}

	broken := store.broken

	store.mutex.Unlock()

	if broken {
		w.WriteHeader(http.StatusInternalServerError)

		return
	}

	store.next.ServeHTTP(w, r)
}

func (store *watched) fail(broken bool) {
	store.mutex.Lock()

	defer store.mutex.Unlock()

	store.broken = broken
}

func observe(t *testing.T, fake *assettest.Fake) (*watched, asset.Access) {
	store := &watched{next: fake}
	server := httptest.NewServer(store)

	t.Cleanup(server.Close)

	access := fake.Serve(t)
	access.Endpoint = server.URL

	return store, access
}

func TestImportContinuesOnAnotherServer(t *testing.T) {
	fake := &assettest.Fake{}
	store, source := observe(t, fake)
	direct := source
	content := noise(3*partSize+7, 3)
	digest := fill(t, direct).add(content, false, false)
	store.changes = 0

	// This server has no access to the storage of DVC, so it can never finish the import.
	site := start(t, func(*settings.Settings) {})

	var id uuid.UUID
	var received int64

	t.Run("first", func(t *testing.T) {
		first := *site
		first.Control = controltest.Join(t, site.Control, stored(source, 12<<20))
		first.root = first.Enter(t, "root@example.com")
		id = first.begin(t, first.root, request(false, object{"scopeId": site.lobby, "path": "map.bin", "md5": digest})).ID
		received = first.until(t, id, func(found generated.AssetImport) bool { return found.Received >= partSize }).Received
	})

	if found := site.read(t, id); found.FinishedAt != nil || found.Received < received {
		t.Fatalf("the import was not interrupted: %+v", found)
	}

	t.Run("second", func(t *testing.T) {
		second := *site
		second.Control = controltest.Join(t, site.Control, stored(source, 0))
		second.root = second.Enter(t, "root@example.com")

		second.until(t, id, func(found generated.AssetImport) bool {
			if found.Received < received {
				t.Fatalf("received fell from %d to %d", received, found.Received)
			}

			return over(found)
		})

		_, entries := second.finish(t, id, generated.ImportSucceeded)

		second.holds(t, entries["map.bin"], content)
	})

	if site.count(t, moved) != 1 || store.changes != 0 {
		t.Errorf("%d transfers, %d changes of the storage of DVC", site.count(t, moved), store.changes)
	}
}

func TestImportWaitsForStorage(t *testing.T) {
	store, source := observe(t, &assettest.Fake{})
	digest := fill(t, source).add([]byte("content"), false, false)
	site := start(t, stored(source, 0))
	body := request(false, object{"scopeId": site.lobby, "path": "a.txt", "md5": digest})

	store.fail(true)

	created := site.begin(t, site.root, body)
	waiting := site.until(t, created.ID, func(found generated.AssetImport) bool { return found.Reason != nil })

	if waiting.State != generated.ImportSurveying || waiting.Blocked != 0 {
		t.Errorf("waiting = %+v", waiting)
	}

	if repeated := site.begin(t, site.root, body); repeated.ID != created.ID {
		t.Error("repeating the request began another import")
	}

	store.fail(false)

	site.finish(t, created.ID, generated.ImportSucceeded)
}

func TestImportEndsWithItsPermission(t *testing.T) {
	source := (&assettest.Fake{}).Serve(t)
	digest := fill(t, source).add(noise(2*partSize, 4), false, false)
	site := start(t, stored(source, 1<<20))
	pointer := object{"scopeId": site.lobby, "path": "map.bin", "md5": digest}
	elsewhere := object{"scopeId": site.arena, "path": "map.bin", "md5": digest}

	author, grant := site.member(t, "ada", "operator", site.lobby)
	stranger, _ := site.member(t, "bob", "operator", site.arena)
	viewer, _ := site.member(t, "cy", "viewer", site.lobby)

	path := site.prefix + "/asset-imports"

	controltest.Refuse(t, viewer, "forbidden", post, path, request(false, pointer))
	controltest.Refuse(t, author, "not_found", post, path, request(false, pointer, elsewhere))
	controltest.Refuse(t, author, "storage_missing", post, path, object{
		"profile": "other", "commit": strings.Repeat("a", 40), "pointers": []object{pointer},
	})
	controltest.Refuse(t, author, "invalid_request", post, path, request(false, object{"scopeId": site.lobby, "path": "a"}))

	running := func(found generated.AssetImport) bool { return found.State == generated.ImportRunning }

	cancelled := site.begin(t, author, request(false, pointer)).ID

	controltest.Refuse(t, stranger, "not_found", get, site.path(cancelled), nil)
	controltest.Refuse(t, stranger, "not_found", get, site.path(cancelled)+"/entries", nil)
	controltest.Refuse(t, stranger, "not_found", http.MethodDelete, site.path(cancelled), nil)

	if page := controltest.Expect[generated.AssetImportPage](t, stranger, 200, get, path, nil); len(page.Items) != 0 {
		t.Errorf("a stranger sees %+v", page.Items)
	}

	if page := controltest.Expect[generated.AssetImportPage](t, author, 200, get, path, nil); len(page.Items) != 1 {
		t.Errorf("the author sees %+v", page.Items)
	}

	site.until(t, cancelled, running)

	for site.count(t, moved) == 0 {
		time.Sleep(20 * time.Millisecond)
	}

	controltest.Expect[any](t, author, 204, http.MethodDelete, site.path(cancelled), nil)
	controltest.Refuse(t, author, "import_ended", http.MethodDelete, site.path(cancelled), nil)

	if _, entries := site.finish(t, cancelled, generated.ImportCancelled); entries["map.bin"].State != generated.EntryCancelled {
		t.Errorf("entries = %+v", entries)
	}

	revoked := site.begin(t, author, request(false, pointer)).ID

	site.until(t, revoked, running)
	controltest.Expect[any](t, site.root, 204, http.MethodDelete, site.prefix+"/grants/"+grant.String(), nil)

	if found, _ := site.finish(t, revoked, generated.ImportCancelled); found.Code == nil || *found.Code != "forbidden" {
		t.Errorf("revoked = %+v", found)
	}

	if site.count(t, versions) != 0 || site.count(t, "SELECT count(*) FROM transfers WHERE finished_at IS NULL") != 0 {
		t.Error("something was published or still runs")
	}
}
