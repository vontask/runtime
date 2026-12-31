package settings_test

import (
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/asset"
)

func TestStorageFileDefinesProfilesAndPurposes(t *testing.T) {
	first, second := write(t, "first-secret\n"), write(t, "second-secret\n")
	loaded, err := loadWith(t, map[string]string{"RUNTIME_STORAGE_FILE": write(t, `
profiles:
  versioned:
    kind: s3
    endpoint: https://objects.example.net/
    public_endpoint: https://downloads.example.net
    region: auto
    bucket: example-runtime
    prefix: /production/
    path_style: true
    direct_uploads: true
    credentials:
      assets: {access_key_id: one, secret_key_file: '`+first+`'}
      imports: {access_key_id: two, secret_key_file: '`+second+`'}
  local:
    kind: local
    directory: /var/lib/runtime/storage
purposes:
  assets: versioned
  backups: local
`)})

	if err != nil {
		t.Fatal(err)
	}

	profile := loaded.Storage.Profiles["versioned"]
	assets, imports := profile.Remotes[asset.PurposeAssets], profile.Remotes[asset.PurposeImports]

	if assets.Secret != "first-secret" || imports.Secret != "second-secret" || assets.Identifier != "one" ||
		imports.Identifier != "two" || assets.File != first {
		t.Fatal("the credentials were not read as written")
	}

	if assets.Endpoint != "https://objects.example.net" || assets.Prefix != "production" || assets.Region != "auto" ||
		!assets.Path || !profile.Direct || assets.Public != "https://downloads.example.net" {
		t.Fatal("the profile was not read as written")
	}

	purposes := loaded.Storage.Purposes

	if len(purposes) != 2 || purposes[asset.PurposeAssets] != "versioned" || purposes[asset.PurposeBackups] != "local" {
		t.Fatalf("purposes = %v", purposes)
	}
}

func TestStorageFileMistakesAreReportedWithoutSecrets(t *testing.T) {
	const secret = "hunter2"

	for name, test := range map[string]struct {
		content string
		problem string
	}{
		"unknown field": {"profiles:\n  one:\n    kind: s3\n    vendor: hunter2\n", "field vendor not found"},
		"secret in place of a mapping": {
			"profiles:\n  one:\n    kind: s3\n    credentials: {assets: hunter2}\n", "line 4",
		},
		"secret in place of its file": {
			"profiles:\n  one:\n    kind: s3\n    bucket: b\n    credentials:\n" +
				"      assets: {access_key_id: a, secret_key_file: hunter2}\n",
			"secret_key_file for assets",
		},
		"the bucket in the endpoint": {
			"profiles:\n  one: {kind: s3, bucket: files, endpoint: 'https://example.net/files/'}\n", "name of the bucket",
		},
		"credentials in the endpoint": {
			"profiles:\n  one: {kind: s3, bucket: b, endpoint: 'https://user:hunter2@example.net'}\n", "endpoint must be",
		},
		"not YAML":      {"profiles: [hunter2", "RUNTIME_STORAGE_FILE"},
		"unknown kind":  {"profiles: {one: {kind: hunter2}}", "kind must be local or s3"},
		"mixed kinds":   {"profiles: {one: {kind: local, directory: /a, bucket: hunter2}}", "only a directory"},
		"profile name":  {"profiles: {'Hunter 2': {kind: local, directory: /a}}", "lowercase letters"},
		"undefined":     {"purposes: {backups: elsewhere}", "not defined"},
		"imports":       {"profiles: {one: {kind: local, directory: /a}}\npurposes: {imports: one}", "can only assign"},
		"two documents": {"profiles: {}\n---\nprofiles: {}\n", "single YAML document"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadWith(t, map[string]string{"RUNTIME_STORAGE_FILE": write(t, test.content)})

			if err == nil || !strings.Contains(err.Error(), test.problem) {
				t.Fatalf("err = %v", err)
			}

			if strings.Contains(err.Error(), secret) {
				t.Errorf("the error repeats what was written: %v", err)
			}
		})
	}
}

func TestPurposeNeedsCredentialsOfItsOwn(t *testing.T) {
	_, err := loadWith(t, map[string]string{"RUNTIME_STORAGE_FILE": write(t, `
profiles:
  shared:
    kind: s3
    bucket: example
    credentials:
      assets: {access_key_id: one, secret_key_file: '`+write(t, "secret")+`'}
purposes: {assets: shared, backups: shared}
`)})

	if err == nil || !strings.Contains(err.Error(), "storage profile shared has no credentials for backups") {
		t.Fatalf("err = %v", err)
	}
}

func TestAssetSettingsAndStorageFileCanBeCombined(t *testing.T) {
	const local = "profiles: {local: {kind: local, directory: /files}}\n"

	for name, test := range map[string]struct {
		content string
		problem string
	}{
		"other purposes":      {local + "purposes: {transfers: local, backups: local}", ""},
		"assets twice":        {local + "purposes: {assets: local}", "remove RUNTIME_ASSET_DIRECTORY"},
		"profile named twice": {"profiles: {assets: {kind: local, directory: /files}}", "already define"},
	} {
		t.Run(name, func(t *testing.T) {
			loaded, err := loadWith(t, map[string]string{
				"RUNTIME_ASSET_DIRECTORY": "/assets", "RUNTIME_STORAGE_FILE": write(t, test.content),
			})

			if test.problem != "" {
				if err == nil || !strings.Contains(err.Error(), test.problem) {
					t.Fatalf("err = %v", err)
				}

				return
			}

			if err != nil || loaded.Assets.Directory != "/assets" || len(loaded.Storage.Purposes) != 2 {
				t.Fatalf("settings = %+v, %v", loaded.Storage.Purposes, err)
			}
		})
	}

	if loaded, err := loadWith(t, nil); err != nil || loaded.Storage.Profiles != nil {
		t.Fatalf("storage without a file = %+v, %v", loaded.Storage.Purposes, err)
	}
}
