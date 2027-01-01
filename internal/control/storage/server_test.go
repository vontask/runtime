package storage_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/asset/assettest"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
)

const (
	get  = http.MethodGet
	post = http.MethodPost
	put  = http.MethodPut
)

type object = map[string]any

// site is a server with an application that can hold assets.
type site struct {
	*controltest.Control
	root   *controltest.Caller
	prefix string
	scope  uuid.UUID
}

func (site *site) join(t *testing.T, change func(*settings.Settings)) *site {
	t.Helper()

	other := *site
	other.Control = controltest.Join(t, site.Control, change)
	other.root = other.Enter(t, "root@example.com")

	return &other
}

func openSite(t *testing.T, change func(*settings.Settings)) *site {
	t.Helper()

	control := controltest.Start(t, change)
	site := &site{Control: control, root: control.Setup(t)}
	workspace, prefix := controltest.Tenant(t, site.root, "main")

	site.prefix = prefix
	site.scope = controltest.Expect[generated.Scope](t, site.root, 201, post, prefix+"/scopes", object{
		"parentId": workspace.RootScopeID, "kind": "application", "slug": "lobby", "name": "Lobby",
	}).ID

	return site
}

func (site *site) upload(t *testing.T, name string, content string) generated.AssetVersion {
	t.Helper()

	sum := sha256.Sum256([]byte(content))
	upload := controltest.Expect[generated.Upload](t, site.root, 201, post, site.prefix+"/uploads", object{
		"scopeId": site.scope, "name": name, "digest": hex.EncodeToString(sum[:]), "size": len(content),
	})
	path := site.prefix + "/uploads/" + upload.ID.String()
	request, err := http.NewRequestWithContext(
		t.Context(), put, site.URL+"/api/v1"+path+"/content?offset=0", strings.NewReader(content),
	)
	check(t, err)
	site.root.Authorise(request)
	request.Header.Set("Content-Type", "application/octet-stream")

	response, err := http.DefaultClient.Do(request)
	check(t, err)

	_ = response.Body.Close()

	if response.StatusCode != 200 {
		t.Fatalf("the part returned %d", response.StatusCode)
	}

	return controltest.Expect[generated.AssetVersion](t, site.root, 201, post, path+"/complete", nil)
}

func (site *site) path(version generated.AssetVersion) string {
	return fmt.Sprintf("%s/assets/%s/versions/%d/content", site.prefix, version.AssetID, version.Version)
}

func (site *site) reads(t *testing.T, version generated.AssetVersion, content string) {
	t.Helper()

	response := site.root.Send(t, get, site.path(version), nil)

	if response.Status != 200 || string(response.Body) != content {
		t.Fatalf("status %d: %s", response.Status, response.Body)
	}
}

func (site *site) ready(t *testing.T) int {
	t.Helper()

	response, err := http.Get(site.URL + "/readyz")
	check(t, err)

	_ = response.Body.Close()

	return response.StatusCode
}

func (site *site) keys(t *testing.T) []string {
	t.Helper()

	var keys []string

	check(t, site.Pool.QueryRow(t.Context(), "SELECT array_agg(key ORDER BY created_at) FROM asset_objects").Scan(&keys))

	return keys
}

func audited(t *testing.T, pool *pgxpool.Pool, action string) []string {
	t.Helper()

	var details []string

	const statement = `
		SELECT coalesce(array_agg(details::text), '{}') FROM audits WHERE action = $1 AND outcome = 'succeeded'`

	check(t, pool.QueryRow(t.Context(), statement, action).Scan(&details))

	return details
}

func assetsIn(access asset.Access) func(*settings.Settings) {
	return func(configured *settings.Settings) {
		configured.Assets = settings.Assets{Limit: 1 << 30}
		configured.Storage = settings.Storage{
			Profiles: map[string]settings.Profile{
				"files": {Remotes: remotes{asset.PurposeAssets: access}, Direct: true},
			},
			Purposes: assign("files", asset.PurposeAssets),
		}
	}
}

func transplant(t *testing.T, from asset.Access, to asset.Access) {
	t.Helper()

	source, target := asset.NewRemote(from), asset.NewRemote(to)

	check(t, source.Walk(t.Context(), "", func(keys []string) error {
		for _, key := range keys {
			body, err := source.Open(t.Context(), key, 0)

			if err != nil {
				return err
			}

			content, err := io.ReadAll(body)
			_ = body.Close()

			if err := errors.Join(err, target.Save(t.Context(), key, content)); err != nil {
				return err
			}
		}

		return nil
	}))
}

// The profile moves from one real server to another.
func TestMovedProfileIsUsedOnlyOnceAccepted(t *testing.T) {
	const accept = "/storage/profiles/files/accept"

	before := assettest.Start(t, "")
	garage := assettest.StartGarage(t)

	garage.Bucket(t, "moved")

	after := garage.Key(t, "moved", "read", "write")
	old := openSite(t, assetsIn(before))
	first := old.upload(t, "one.jar", "first")
	second := old.upload(t, "two.jar", "second")

	if old.ready(t) != 204 {
		t.Fatal("the first server is not ready")
	}

	controltest.Refuse(t, old.root, "storage_unmoved", post, accept, nil)

	moved := old.join(t, assetsIn(after))

	if moved.ready(t) != 503 {
		t.Error("a server with another location reports itself as ready")
	}

	controltest.Refuse(t, moved.root, "storage_moved", get, moved.path(first), nil)

	failure := controltest.Refuse(t, moved.root, "storage_incomplete", post, accept, nil)

	if details := *failure.Details; details["missing"] != float64(2) || details["objects"] != float64(2) {
		t.Errorf("details = %v", details)
	}

	listed := controltest.Expect[generated.StorageProfileList](t, moved.root, 200, get, "/storage", nil)

	if len(listed.Items) != 1 || listed.Items[0].State != generated.Moved ||
		*listed.Items[0].Recorded.Bucket != before.Bucket || *listed.Items[0].Location.Bucket != after.Bucket {
		t.Errorf("listed = %+v", listed.Items)
	}

	transplant(t, before, after)

	// An object with another size must not pass as the recorded one.
	damaged := asset.NewRemote(after)
	key := old.keys(t)[0]

	check(t, damaged.Discard(t.Context(), key))
	check(t, damaged.Save(t.Context(), key, []byte("damaged")))

	failure = controltest.Refuse(t, moved.root, "storage_incomplete", post, accept, nil)

	if details := *failure.Details; details["missing"] != float64(0) || details["different"] != float64(1) {
		t.Errorf("details = %v", details)
	}

	check(t, damaged.Discard(t.Context(), key))
	transplant(t, before, after)

	if len(audited(t, old.Pool, "storage.accepted")) != 0 {
		t.Error("a refused location was recorded")
	}

	controltest.Expect[any](t, moved.root, 204, post, accept, nil)

	if records := audited(t, old.Pool, "storage.accepted"); len(records) != 1 || strings.Contains(records[0], after.Secret) {
		t.Errorf("records = %v", records)
	}

	moved.reads(t, first, "first")
	moved.reads(t, second, "second")

	if moved.ready(t) != 204 || old.ready(t) != 503 {
		t.Error("readiness did not follow the accepted location")
	}

	controltest.Refuse(t, old.root, "storage_moved", get, old.path(first), nil)
}

func TestExistingSettingsKeepTheirKeys(t *testing.T) {
	access := (&assettest.Fake{}).Serve(t)
	access.Prefix = "production"

	directory := t.TempDir()

	for name, test := range map[string]struct {
		before settings.Assets
		after  settings.Profile
	}{
		"bucket": {
			before: settings.Assets{Remote: &access, Limit: 1 << 30},
			after:  settings.Profile{Remotes: remotes{asset.PurposeAssets: access}},
		},
		"directory": {
			before: settings.Assets{Directory: directory, Limit: 1 << 30},
			after:  settings.Profile{Directory: directory},
		},
	} {
		t.Run(name, func(t *testing.T) {
			old := openSite(t, func(configured *settings.Settings) {
				configured.Assets = test.before
			})
			first := old.upload(t, "one.jar", "first")

			if key := old.keys(t)[0]; uuid.Validate(strings.Split(key, "/")[0]) != nil || strings.Count(key, "/") != 3 {
				t.Fatalf("key = %s", key)
			}

			// The operator moves the definition into the file.
			filed := old.join(t, func(configured *settings.Settings) {
				configured.Assets = settings.Assets{Limit: 1 << 30}
				configured.Storage = settings.Storage{
					Profiles: map[string]settings.Profile{"assets": test.after},
					Purposes: assign("assets", asset.PurposeAssets),
				}
			})

			filed.reads(t, first, "first")

			second := filed.upload(t, "two.jar", "second")

			if key := filed.keys(t)[1]; !strings.HasPrefix(key, "assets/") {
				t.Errorf("new key = %s", key)
			}

			old.reads(t, second, "second")

			if filed.ready(t) != 204 || old.ready(t) != 204 {
				t.Error("the servers disagree about the location")
			}
		})
	}
}

// The documented permissions of these settings did not include listing the bucket.
func TestExistingKeysNeedNotListTheBucket(t *testing.T) {
	access := (&assettest.Fake{Denied: []string{"s3:ListBucket"}}).Serve(t)
	site := openSite(t, func(configured *settings.Settings) {
		configured.Assets = settings.Assets{Remote: &access, Limit: 1 << 30}
	})

	site.reads(t, site.upload(t, "one.jar", "first"), "first")

	if site.ready(t) != 204 {
		t.Error("the server is not ready")
	}
}

func TestInstallationWithoutStorageServesTheRest(t *testing.T) {
	site := openSite(t, func(configured *settings.Settings) {
		configured.Assets = settings.Assets{Limit: 1 << 30}
	})

	controltest.Refuse(t, site.root, "asset_storage_missing", post, site.prefix+"/uploads", object{
		"scopeId": site.scope, "name": "one.jar", "digest": strings.Repeat("0", 64), "size": 1,
	})

	listed := controltest.Expect[generated.StorageProfileList](t, site.root, 200, get, "/storage", nil)
	checked := controltest.Expect[generated.StorageCheckList](t, site.root, 200, post, "/storage/checks", object{})

	if len(listed.Items) != 0 || len(checked.Items) != 0 || site.ready(t) != 204 {
		t.Errorf("profiles %+v, checks %+v", listed.Items, checked.Items)
	}
}

func TestAdministratorSeesWhatIsWrong(t *testing.T) {
	fake := &assettest.Fake{Denied: []string{"s3:DeleteObject"}}
	access := fake.Serve(t)
	access.Secret, access.Identifier = "very-secret-key", "very-private-id"

	site := openSite(t, assetsIn(access))

	site.upload(t, "one.jar", "first")

	// Something that Runtime never stored, and something of another purpose, which the count leaves out.
	store := asset.NewRemote(access)

	check(t, store.Save(t.Context(), "assets/"+uuid.NewString()+"/stray", []byte("stray")))
	check(t, store.Save(t.Context(), "backups/"+uuid.NewString()+"/other", []byte("other")))

	response := site.root.Send(t, post, "/storage/checks", object{"profile": "files"})

	var checked generated.StorageCheckList

	check(t, json.Unmarshal(response.Body, &checked))

	if len(checked.Items) != 1 || checked.Items[0].Passed || !strings.Contains(string(response.Body), "s3:DeleteObject") {
		t.Fatalf("status %d: %s", response.Status, response.Body)
	}

	found := checked.Items[0]

	if found.UnknownObjects == nil || *found.UnknownObjects != 1 {
		t.Errorf("unknown objects = %v", found.UnknownObjects)
	}

	if found.CorsRule == nil || found.CorsRule.AllowedOrigins[0] != site.URL || found.CorsRule.AllowedMethods[0] != put {
		t.Errorf("rule = %+v", found.CorsRule)
	}

	listed := site.root.Send(t, get, "/storage", nil)
	records := audited(t, site.Pool, "storage.checked")

	if len(records) != 1 {
		t.Errorf("records = %v", records)
	}

	seen := bytes.Join([][]byte{
		response.Body, listed.Body, []byte(strings.Join(records, "\n")), []byte(site.Logs.String()),
	}, []byte("\n"))

	for _, secret := range []string{access.Secret, access.Identifier} {
		if bytes.Contains(seen, []byte(secret)) {
			t.Errorf("%s was shown or logged", secret)
		}
	}

	controltest.Refuse(t, site.root, "not_found", post, "/storage/checks", object{"profile": "elsewhere"})
	controltest.Refuse(t, site.root, "not_found", post, "/storage/profiles/elsewhere/accept", nil)
	controltest.Expect[any](t, site.root, 201, post, site.prefix+"/members", object{
		"email": "ada@example.com", "name": "Ada", "password": controltest.Password,
	})

	member := site.Enter(t, "ada@example.com")

	controltest.Refuse(t, member, "forbidden", get, "/storage", nil)
	controltest.Refuse(t, member, "forbidden", post, "/storage/checks", object{})
	controltest.Refuse(t, member, "forbidden", post, "/storage/profiles/files/accept", nil)
}
