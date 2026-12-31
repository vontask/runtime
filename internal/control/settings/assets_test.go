package settings_test

import (
	"encoding/base64"
	"maps"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/control/settings"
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
