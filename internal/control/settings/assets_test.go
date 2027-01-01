package settings_test

import (
	"encoding/base64"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/control/settings"
	"github.com/vontask/runtime/internal/control/transfers"
)

func loadWith(t *testing.T, change map[string]string) (settings.Settings, error) {
	t.Helper()

	values := map[string]string{
		"RUNTIME_DATABASE_URL":    "postgres://localhost/runtime",
		"RUNTIME_MASTER_KEY_FILE": write(t, base64.StdEncoding.EncodeToString(make([]byte, 32))),
	}

	maps.Copy(values, change)

	return settings.Load(func(name string) string { return values[name] })
}

func TestAssetStorageIsOptional(t *testing.T) {
	loaded, err := loadWith(t, nil)

	if err != nil || loaded.Assets.Directory != "" || loaded.Assets.Remote != nil || loaded.Assets.Limit != 20<<30 {
		t.Fatalf("unexpected defaults: %+v, %v", loaded.Assets, err)
	}
}

func TestRemoteAssetStorage(t *testing.T) {
	loaded, err := loadWith(t, map[string]string{
		"RUNTIME_ASSET_S3_BUCKET":          "assets",
		"RUNTIME_ASSET_S3_ENDPOINT":        "http://storage:7070",
		"RUNTIME_ASSET_S3_PUBLIC_ENDPOINT": "https://storage.example",
		"RUNTIME_ASSET_S3_PREFIX":          "/runtime/",
		"RUNTIME_ASSET_S3_PATH_STYLE":      "true",
		"RUNTIME_ASSET_S3_ACCESS_KEY_ID":   "key",
		"RUNTIME_ASSET_S3_SECRET_KEY_FILE": write(t, "s3cret\n"),
		"RUNTIME_ASSET_LIMIT_BYTES":        "1024",
	})

	if err != nil {
		t.Fatal(err)
	}

	remote := loaded.Assets.Remote

	if remote == nil || remote.Secret != "s3cret" || remote.Prefix != "runtime" || !remote.Path ||
		remote.Region != "us-east-1" || remote.Public != "https://storage.example" || loaded.Assets.Limit != 1024 {
		t.Fatal("the storage settings were not read as written")
	}
}

func TestAssetStorageMistakesAreReportedTogether(t *testing.T) {
	_, err := loadWith(t, map[string]string{
		"RUNTIME_ASSET_DIRECTORY":          "/var/lib/runtime/assets",
		"RUNTIME_ASSET_S3_BUCKET":          "assets",
		"RUNTIME_ASSET_S3_ENDPOINT":        "https://user:hunter2@storage.example",
		"RUNTIME_ASSET_S3_PATH_STYLE":      "perhaps",
		"RUNTIME_ASSET_S3_SECRET_KEY_FILE": write(t, " \n"),
		"RUNTIME_ASSET_LIMIT_BYTES":        "0",
	})

	if err == nil {
		t.Fatal("invalid settings were accepted")
	}

	for _, name := range []string{
		"RUNTIME_ASSET_DIRECTORY", "S3_ENDPOINT", "PATH_STYLE", "ACCESS_KEY_ID", "SECRET_KEY_FILE", "LIMIT_BYTES",
	} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("the error does not mention %s: %v", name, err)
		}
	}

	if strings.Contains(err.Error(), "hunter2") {
		t.Error("the error repeats a credential")
	}
}

func TestTransferLimits(t *testing.T) {
	loaded, err := loadWith(t, nil)

	if err != nil || loaded.Transfers != transfers.Defaults() || loaded.Archives.Entries != 50_000 || loaded.Archives.Bytes != 16<<30 {
		t.Fatalf("unexpected defaults: %+v, %+v, %v", loaded.Transfers, loaded.Archives, err)
	}

	loaded, err = loadWith(t, map[string]string{
		"RUNTIME_TRANSFER_LIMIT_BYTES": "1099511627776", "RUNTIME_TRANSFER_RATE_BYTES": "1048576",
		"RUNTIME_TRANSFER_PARTS": "8", "RUNTIME_TRANSFER_SLOTS": "64", "RUNTIME_TRANSFER_WORKSPACE": "5",
		"RUNTIME_TRANSFER_EXPIRY": "48h", "RUNTIME_TRANSFER_PART_BYTES": "8388608",
		"RUNTIME_TRANSFER_REQUEST_BYTES": "100000000", "RUNTIME_ARCHIVE_ENTRIES": "7", "RUNTIME_ARCHIVE_BYTES": "9",
	})

	want := transfers.Limits{
		Direct: true, Storage: true, Size: 1 << 40, Rate: 1 << 20, Parts: 8, Slots: 64,
		Part: 8 << 20, Request: 100_000_000, Workspace: 5, Expiry: 48 * time.Hour,
	}

	if err != nil || loaded.Transfers != want || loaded.Archives.Entries != 7 || loaded.Archives.Bytes != 9 {
		t.Fatalf("loaded %+v, %+v, %v", loaded.Transfers, loaded.Archives, err)
	}

	for routes, want := range map[string][2]bool{
		"direct,storage,relay": {true, true}, "storage, relay": {false, true}, "relay": {false, false},
	} {
		loaded, err = loadWith(t, map[string]string{"RUNTIME_TRANSFER_ROUTES": routes})

		if err != nil || [2]bool{loaded.Transfers.Direct, loaded.Transfers.Storage} != want {
			t.Errorf("%q loaded %+v, %v", routes, loaded.Transfers, err)
		}
	}

	if _, err := loadWith(t, map[string]string{"RUNTIME_TRANSFER_ROUTES": "relay,pigeon"}); err == nil {
		t.Error("an unknown route was accepted")
	}

	mistakes := map[string]string{
		"RUNTIME_TRANSFER_RATE_BYTES": "-1", "RUNTIME_TRANSFER_PARTS": "0", "RUNTIME_TRANSFER_SLOTS": "many",
		"RUNTIME_TRANSFER_EXPIRY": "9m", "RUNTIME_TRANSFER_PART_BYTES": "1024",
		"RUNTIME_TRANSFER_REQUEST_BYTES": "1024", "RUNTIME_ARCHIVE_ENTRIES": "0",
	}
	_, err = loadWith(t, mistakes)

	for name := range mistakes {
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("the error does not mention %s: %v", name, err)
		}
	}
}
