package storage_test

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/asset/assettest"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
	"github.com/vontask/runtime/internal/ledger"
)

const tenantSecret = "tenant-secret-key-for-tests"

var loopback = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}

// tenancy is an installation with two workspaces that one person administers.
type tenancy struct {
	*controltest.Control

	root *controltest.Caller

	first string

	second string

	owner generated.Workspace
}

func openTenancy(t *testing.T, options ...func(*settings.Settings)) *tenancy {
	t.Helper()

	control := controltest.Start(t, options...)
	root := control.Setup(t)
	owner, first := controltest.Tenant(t, root, "first")
	_, second := controltest.Tenant(t, root, "second")

	control.Seeds().Add(tenantSecret)

	return &tenancy{Control: control, root: root, first: first, second: second, owner: owner}
}

func admitLoopback(configured *settings.Settings) {
	configured.Networks = loopback
}

func describe(name string, access asset.Access) object {
	return object{
		"name": name, "endpoint": access.Endpoint, "region": access.Region, "bucket": access.Bucket,
		"prefix": access.Prefix, "pathStyle": access.Path, "accessKeyId": access.Identifier,
		"secretAccessKey": access.Secret,
	}
}

func remote(name string) object {
	return object{
		"name": name, "endpoint": "https://storage.example.com", "bucket": "example", "accessKeyId": "tenant",
		"secretAccessKey": tenantSecret,
	}
}

func (tenancy *tenancy) add(t *testing.T, prefix string, body object) generated.ImportProfile {
	t.Helper()

	return controltest.Expect[generated.ImportProfile](t, tenancy.root, 201, post, prefix+"/import-profiles", body)
}

func (tenancy *tenancy) try(t *testing.T, profile generated.ImportProfile) generated.ImportProfileTest {
	t.Helper()

	return controltest.Expect[generated.ImportProfileTest](
		t, tenancy.root, 200, post, tenancy.first+"/import-profiles/"+profile.ID.String()+"/test", nil,
	)
}

func (tenancy *tenancy) sources(t *testing.T, caller *controltest.Caller, prefix string) []string {
	t.Helper()

	var found []string

	list := controltest.Expect[generated.ImportSourceList](t, caller, 200, get, prefix+"/import-sources", nil)

	for _, item := range list.Items {
		found = append(found, string(item.Origin)+"/"+item.Name)
	}

	return found
}

func TestImportProfileIsManagedWithoutShowingItsCredentials(t *testing.T) {
	tenancy := openTenancy(t)
	created := tenancy.add(t, tenancy.first, remote("dvc"))
	path := tenancy.first + "/import-profiles/" + created.ID.String()

	if created.Reference != "workspace:"+created.ID.String() || created.Region != "us-east-1" ||
		created.TestedAt != nil || created.Passed != nil {
		t.Fatalf("created %+v", created)
	}

	controltest.Refuse(t, tenancy.root, "import_profile_exists", post, tenancy.first+"/import-profiles", remote("dvc"))

	// Another workspace may use the same name.
	tenancy.add(t, tenancy.second, remote("dvc"))

	renamed := controltest.Expect[generated.ImportProfile](
		t, tenancy.root, 200, "PATCH", path, object{"name": "models"},
	)

	if renamed.Name != "models" || renamed.Reference != created.Reference {
		t.Fatalf("renamed %+v", renamed)
	}

	// The stored credentials must never reach a place that they were not given for.
	for name, body := range map[string]object{
		"endpoint":    {"endpoint": "https://elsewhere.example.com"},
		"bucket":      {"bucket": "elsewhere"},
		"prefix":      {"prefix": "elsewhere"},
		"path style":  {"pathStyle": true},
		"half a pair": {"endpoint": "https://elsewhere.example.com", "accessKeyId": "tenant"},
	} {
		t.Run(name, func(t *testing.T) {
			controltest.Refuse(t, tenancy.root, "invalid_request", "PATCH", path, body)
		})
	}

	moved := controltest.Expect[generated.ImportProfile](t, tenancy.root, 200, "PATCH", path, object{
		"prefix": "/games/", "accessKeyId": "tenant", "secretAccessKey": tenantSecret,
	})

	if moved.Prefix != "games" {
		t.Fatalf("moved %+v", moved)
	}

	controltest.Expect[generated.ImportProfileList](t, tenancy.root, 200, get, tenancy.first+"/import-profiles", nil)

	response := tenancy.root.Send(t, get, path, nil)

	if strings.Contains(string(response.Body), "accessKey") || strings.Contains(string(response.Body), "secret") {
		t.Errorf("the profile is shown as %s", response.Body)
	}

	if response := tenancy.root.Send(t, "DELETE", path, nil); response.Status != 204 {
		t.Fatalf("deletion returned %d: %s", response.Status, response.Body)
	}

	controltest.Refuse(t, tenancy.root, "not_found", get, path, nil)

	var actions string

	check(t, tenancy.Pool.QueryRow(t.Context(), `
		SELECT string_agg(action, ' ' ORDER BY at, id) FROM audits
		WHERE resource_id = $1 AND outcome = 'succeeded'`, created.ID).Scan(&actions))

	if actions != "import_profile.created import_profile.updated import_profile.updated import_profile.deleted" {
		t.Errorf("the audit log holds %q", actions)
	}
}

func TestImportProfileRefusesUnsafeSettings(t *testing.T) {
	tenancy := openTenancy(t)

	for name, test := range map[string]struct {
		field string
		value any
		code  string
	}{
		"loopback":          {"endpoint", "http://127.0.0.1:9000", "address_forbidden"},
		"IPv6 loopback":     {"endpoint", "http://[::1]:9000", "address_forbidden"},
		"mapped loopback":   {"endpoint", "http://[::ffff:127.0.0.1]:9000", "address_forbidden"},
		"private":           {"endpoint", "https://10.0.0.5", "address_forbidden"},
		"metadata":          {"endpoint", "http://169.254.169.254", "address_forbidden"},
		"other scheme":      {"endpoint", "file:///etc", "invalid_request"},
		"user":              {"endpoint", "https://user@storage.example.com", "invalid_request"},
		"query":             {"endpoint", "https://storage.example.com?a=b", "invalid_request"},
		"bucket in address": {"endpoint", "https://storage.example.com/example", "invalid_request"},
		"region as host":    {"region", "x.example.com/", "invalid_request"},
		"bucket as path":    {"bucket", "a/b", "invalid_request"},
		"bucket as ARN":     {"bucket", "arn:aws:s3:::example", "invalid_request"},
		"climbing prefix":   {"prefix", "games/../other", "invalid_request"},
		"name":              {"name", "Panel Backups", "invalid_request"},
		"name like an ID":   {"name", uuid.NewString(), "invalid_request"},
		"name with a colon": {"name", "workspace:dvc", "invalid_request"},
		"no secret":         {"secretAccessKey", "", "invalid_request"},
		"two lines":         {"accessKeyId", "a\nb", "invalid_request"},
	} {
		t.Run(name, func(t *testing.T) {
			body := remote("dvc")

			body[test.field] = test.value

			controltest.Refuse(t, tenancy.root, test.code, post, tenancy.first+"/import-profiles", body)
		})
	}
}

func TestImportProfileStopsAtAPrivateAddressBehindItsName(t *testing.T) {
	var asked atomic.Int32

	hidden := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
	}))

	t.Cleanup(hidden.Close)

	tenancy := openTenancy(t)
	body := remote("dvc")

	// The name passes the check of the settings and resolves to a private address when Runtime connects.
	body["endpoint"] = strings.Replace(hidden.URL, "127.0.0.1", "localhost", 1)
	body["pathStyle"] = true

	profile := tenancy.add(t, tenancy.first, body)
	result := tenancy.try(t, profile)

	if result.Passed || result.Steps[0].Code == nil || *result.Steps[0].Code != "address_forbidden" {
		t.Errorf("the test returned %+v", result)
	}

	if count := asked.Load(); count != 0 {
		t.Errorf("the private address received %d requests", count)
	}

	shown := controltest.Expect[generated.ImportProfile](
		t, tenancy.root, 200, get, tenancy.first+"/import-profiles/"+profile.ID.String(), nil,
	)

	if shown.Passed == nil || *shown.Passed || shown.TestedAt == nil {
		t.Errorf("the result was not kept: %+v", shown)
	}
}

func TestImportProfileHidesWhatItsStorageAnswers(t *testing.T) {
	var asked atomic.Int32

	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked.Add(1) }))
	answer := func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { answer(w, r) }))

	t.Cleanup(other.Close)
	t.Cleanup(storage.Close)

	tenancy := openTenancy(t, admitLoopback)
	body := remote("dvc")

	body["endpoint"], body["pathStyle"] = storage.URL, true

	profile := tenancy.add(t, tenancy.first, body)

	if result := tenancy.try(t, profile); result.Passed || asked.Load() != 0 {
		t.Errorf("the redirect led to %+v and %d requests", result, asked.Load())
	}

	// Storage that repeats the credentials must not get them into a response or a log.
	answer = func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)

		_, _ = fmt.Fprintf(w, "<Error><Code>%s</Code><Message>%s</Message></Error>", tenantSecret, tenantSecret)
	}

	if result := tenancy.try(t, profile); result.Passed {
		t.Errorf("the refusal led to %+v", result)
	}
}

func TestImportProfileBelongsToItsWorkspace(t *testing.T) {
	tenancy := openTenancy(t)
	profile := tenancy.add(t, tenancy.first, remote("dvc"))
	foreign := "/import-profiles/" + profile.ID.String()
	unknown := "/import-profiles/" + uuid.NewString()

	for _, test := range []struct {
		method string
		suffix string
		body   any
	}{{get, "", nil}, {"PATCH", "", object{"name": "taken"}}, {"DELETE", "", nil}, {post, "/test", nil}} {
		found := controltest.Refuse(t, tenancy.root, "not_found", test.method, tenancy.second+foreign+test.suffix, test.body)
		missing := controltest.Refuse(
			t, tenancy.root, "not_found", test.method, tenancy.second+unknown+test.suffix, test.body,
		)

		if found.Message != missing.Message {
			t.Errorf("%s%s tells %q from %q", test.method, test.suffix, found.Message, missing.Message)
		}
	}

	if found := tenancy.sources(t, tenancy.root, tenancy.second); len(found) != 0 {
		t.Errorf("the other workspace sees %v", found)
	}

	scope := controltest.Expect[generated.Workspace](t, tenancy.root, 200, get, tenancy.second, nil).RootScopeID
	pointers := []object{{"scopeId": scope, "path": "a.bin", "md5": strings.Repeat("b", 32)}}

	refuse := func(reference string) generated.ErrorDetail {
		return controltest.Refuse(t, tenancy.root, "not_found", post, tenancy.second+"/asset-imports", object{
			"profile": reference, "commit": strings.Repeat("a", 40), "pointers": pointers,
		})
	}

	if found, missing := refuse(profile.Reference), refuse("workspace:"+uuid.NewString()); found.Message != missing.Message {
		t.Errorf("an import tells %q from %q", found.Message, missing.Message)
	}

	// Only one spelling names a profile, because uses are counted by it.
	refuse("workspace:" + strings.ToUpper(profile.ID.String()))
	refuse("workspace:dvc")
}

func TestImportProfilesNeedPermission(t *testing.T) {
	tenancy := openTenancy(t)
	profile := tenancy.add(t, tenancy.first, remote("dvc"))

	join := func(name string, role string) *controltest.Caller {
		email := name + "@example.com"
		member := controltest.Expect[generated.Member](t, tenancy.root, 201, post, tenancy.first+"/members",
			object{"email": email, "name": name, "password": controltest.Password})

		controltest.Expect[generated.Grant](t, tenancy.root, 201, post, tenancy.first+"/grants", object{
			"subjectId": member.UserID, "subjectKind": "user", "role": role, "scopeId": tenancy.owner.RootScopeID,
		})

		return tenancy.Enter(t, email)
	}

	developer, viewer := join("developer", "developer"), join("viewer", "viewer")
	path := tenancy.first + "/import-profiles"

	for _, caller := range []*controltest.Caller{developer, viewer} {
		controltest.Refuse(t, caller, "forbidden", get, path, nil)
		controltest.Refuse(t, caller, "forbidden", post, path, remote("other"))
		controltest.Refuse(t, caller, "forbidden", post, path+"/"+profile.ID.String()+"/test", nil)
	}

	controltest.Refuse(t, viewer, "forbidden", get, tenancy.first+"/import-sources", nil)

	response := developer.Send(t, get, tenancy.first+"/import-sources", nil)

	if response.Status != 200 || bytes.Contains(response.Body, []byte("storage.example.com")) ||
		!bytes.Contains(response.Body, []byte(profile.Reference)) {
		t.Errorf("a developer sees %d %s", response.Status, response.Body)
	}
}

func TestOperatorLimitsAProfileToWorkspaces(t *testing.T) {
	fake := &assettest.Fake{}
	access := fake.Serve(t)
	imports := map[asset.Purpose]asset.Access{asset.PurposeImports: access}

	control := openTenancy(t, func(configured *settings.Settings) {
		configured.Storage = settings.Storage{Profiles: map[string]settings.Profile{
			"shared":  {Remotes: imports},
			"limited": {Remotes: imports, Workspaces: []uuid.UUID{uuid.New()}},
		}}
	})

	if found := control.sources(t, control.root, control.first); fmt.Sprint(found) != "[installation/shared]" {
		t.Errorf("the workspace sees %v", found)
	}

	refuse := func(caller *controltest.Caller, name string) generated.ErrorDetail {
		return controltest.Refuse(t, caller, "storage_missing", post, control.first+"/asset-imports", object{
			"profile": name, "commit": strings.Repeat("a", 40),
			"pointers": []object{{"scopeId": control.owner.RootScopeID, "path": "a", "md5": strings.Repeat("b", 32)}},
		})
	}

	limited := strings.ReplaceAll(refuse(control.root, "limited").Message, "limited", "absent")

	if missing := refuse(control.root, "absent").Message; limited != missing {
		t.Errorf("the refusal tells %q from %q", limited, missing)
	}

	// The list takes effect with the next start, and then admits exactly the workspaces that it names.
	joined := controltest.Join(t, control.Control, func(configured *settings.Settings) {
		configured.Storage = settings.Storage{Profiles: map[string]settings.Profile{
			"limited": {Remotes: imports, Workspaces: []uuid.UUID{control.owner.ID}},
		}}
	})
	root := joined.Enter(t, "root@example.com")

	if found := control.sources(t, root, control.first); fmt.Sprint(found) != "[installation/limited]" {
		t.Errorf("the named workspace sees %v", found)
	}

	if found := control.sources(t, root, control.second); len(found) != 0 {
		t.Errorf("the other workspace sees %v", found)
	}

	list := controltest.Expect[generated.StorageProfileList](t, root, 200, get, "/storage", nil)

	for _, item := range list.Items {
		shown := item.ImportWorkspaces
		limited := shown != nil && len(*shown) == 1 && (*shown)[0] == control.owner.ID

		if limited != (item.Name == "limited") {
			t.Errorf("the operator sees %s with the workspaces %v", item.Name, shown)
		}
	}
}

func TestImportCredentialsFollowTheMasterKey(t *testing.T) {
	fake := &assettest.Fake{}
	access := fake.Serve(t)
	tenancy := openTenancy(t, admitLoopback, func(configured *settings.Settings) {
		configured.Masters = func() ([][]byte, error) {
			return [][]byte{bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)}, nil
		}
	})

	tenancy.Seeds().Add(access.Secret)

	profile := tenancy.add(t, tenancy.first, describe("dvc", access))
	signer, err := ledger.NewSigner(bytes.Repeat([]byte{2}, 32))
	check(t, err)

	next := signer.Key().ID

	controltest.Expect[any](t, tenancy.root, 200, post, "/master-keys/"+next+"/activation", object{"reason": "Yearly"})

	deadline := time.Now().Add(time.Minute)

	for current := ""; current != next; {
		check(t, tenancy.Pool.QueryRow(t.Context(), "SELECT key_id FROM import_profiles").Scan(&current))

		if time.Now().After(deadline) {
			t.Fatalf("the credentials stay with key %s", current)
		}

		time.Sleep(20 * time.Millisecond)
	}

	if result := tenancy.try(t, profile); !result.Passed {
		t.Errorf("the credentials no longer work: %+v", result)
	}

	for _, key := range controltest.Expect[generated.MasterKeyList](t, tenancy.root, 200, get, "/master-keys", nil).Items {
		if want := key.KeyID == next; (key.Usage.Credentials == 1) != want {
			t.Errorf("key %s protects %d credentials", key.KeyID, key.Usage.Credentials)
		}
	}
}

func TestWorkspaceHasAtMostFiftyImportProfiles(t *testing.T) {
	tenancy := openTenancy(t)

	for index := range 50 {
		tenancy.add(t, tenancy.first, remote(fmt.Sprintf("profile-%d", index)))
	}

	controltest.Refuse(t, tenancy.root, "import_profile_limit", post, tenancy.first+"/import-profiles", remote("more"))
	tenancy.add(t, tenancy.second, remote("other"))
}
