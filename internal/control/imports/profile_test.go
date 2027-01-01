package imports_test

import (
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/asset/assettest"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
)

func admitLoopback(configured *settings.Settings) {
	configured.Networks = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}
}

// own gives the workspace a profile for the storage.
func (site *site) own(t *testing.T, access asset.Access) generated.ImportProfile {
	t.Helper()

	return controltest.Expect[generated.ImportProfile](t, site.root, 201, post, site.prefix+"/import-profiles", object{
		"name": "dvc", "endpoint": access.Endpoint, "region": access.Region, "bucket": access.Bucket,
		"prefix": access.Prefix, "pathStyle": access.Path, "accessKeyId": access.Identifier,
		"secretAccessKey": access.Secret,
	})
}

func TestImportReadsAProfileOfItsWorkspace(t *testing.T) {
	access := assettest.Start(t, "")
	cache := fill(t, access)
	plain, world := []byte("plugin"), noise(partSize+1000, 7)
	plugin, tree := cache.add(plain, false, false), cache.directory(false, "level.dat", cache.add(world, false, false))
	before := cache.keys()
	site := start(t, admitLoopback)

	site.Seeds().Add(access.Secret)

	profile := site.own(t, access)
	path := site.prefix + "/import-profiles/" + profile.ID.String()
	tested := controltest.Expect[generated.ImportProfileTest](t, site.root, 200, post, path+"/test", nil)

	if !tested.Passed {
		t.Fatalf("the test returned %+v", tested)
	}

	body := request(false,
		object{"scopeId": site.lobby, "path": "plugins/a.jar", "md5": plugin},
		object{"scopeId": site.lobby, "path": "world", "md5": tree},
	)

	body["profile"] = profile.Reference

	begun := site.begin(t, site.root, body)

	// The stored reference survives a new name.
	controltest.Expect[generated.ImportProfile](t, site.root, 200, "PATCH", path, object{"name": "models"})

	found, entries := site.finish(t, begun.ID, generated.ImportSucceeded)

	if found.Profile != profile.Reference {
		t.Errorf("the import names %q", found.Profile)
	}

	site.holds(t, entries["plugins/a.jar"], plain)

	if after := cache.keys(); !slices.Equal(before, after) {
		t.Errorf("the import changed the storage from %v to %v", before, after)
	}

	if response := site.root.Send(t, "DELETE", path, nil); response.Status != 204 {
		t.Errorf("an unused profile could not be deleted: %d %s", response.Status, response.Body)
	}

	// What an import learned about the objects goes with the profile.
	if count := site.count(t, "SELECT count(*) FROM asset_origins"); count != 0 {
		t.Errorf("%d origins remain", count)
	}
}

func TestProfileStaysWhileAnImportIsUnfinished(t *testing.T) {
	fake := &assettest.Fake{}
	access := fake.Serve(t)
	digest := fill(t, access).add([]byte("plugin"), false, false)
	site := start(t, admitLoopback)
	profile := site.own(t, access)
	path := site.prefix + "/import-profiles/" + profile.ID.String()

	// Storage that refuses for now leaves the import waiting.
	fake.Denied = []string{"s3:GetObject"}

	body := request(false, object{"scopeId": site.lobby, "path": "a.jar", "md5": digest})

	body["profile"] = profile.Reference

	begun := site.begin(t, site.root, body)
	refusal := controltest.Refuse(t, site.root, "import_profile_in_use", "DELETE", path, nil)

	if refusal.Details == nil || (*refusal.Details)["imports"] != float64(1) {
		t.Errorf("the refusal is %+v", refusal)
	}

	if response := site.root.Send(t, "DELETE", site.path(begun.ID), nil); response.Status >= 300 {
		t.Fatalf("cancellation returned %d: %s", response.Status, response.Body)
	}

	site.until(t, begun.ID, over)

	if response := site.root.Send(t, "DELETE", path, nil); response.Status != 204 {
		t.Errorf("deletion returned %d: %s", response.Status, response.Body)
	}
}

func TestImportNeverReachesAPrivateAddress(t *testing.T) {
	fake := &assettest.Fake{}
	access := fake.Serve(t)
	digest := fill(t, access).add([]byte("plugin"), false, false)
	site := start(t, func(*settings.Settings) {})

	access.Endpoint = strings.Replace(access.Endpoint, "127.0.0.1", "localhost", 1)

	body := request(true, object{"scopeId": site.lobby, "path": "a.jar", "md5": digest})

	body["profile"] = site.own(t, access).Reference

	begun := site.begin(t, site.root, body)

	site.until(t, begun.ID, func(found generated.AssetImport) bool {
		if found.State == generated.ImportSucceeded {
			t.Fatalf("the import read a private address: %+v", found)
		}

		return found.Reason != nil && *found.Reason == "address_forbidden"
	})
}
