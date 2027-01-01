package settings_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
)

const (
	allowedWorkspace = "0190a5c8-7f3e-7cc1-9d2b-3f1a5b6c7d8e"

	otherWorkspace = "0190a5c8-7f3e-7cc1-9d2b-3f1a5b6c7d8f"
)

func TestStorageFileLimitsImportsToWorkspaces(t *testing.T) {
	key := write(t, "secret\n")
	loaded, err := loadWith(t, map[string]string{"RUNTIME_STORAGE_FILE": write(t, `
profiles:
  limited:
    kind: s3
    bucket: example-panel
    workspaces: [`+allowedWorkspace+`, `+otherWorkspace+`]
    credentials:
      imports: {access_key_id: one, secret_key_file: '`+key+`'}
  open:
    kind: s3
    bucket: example-shared
    credentials:
      imports: {access_key_id: one, secret_key_file: '`+key+`'}
`)})

	if err != nil {
		t.Fatal(err)
	}

	want := []uuid.UUID{uuid.MustParse(allowedWorkspace), uuid.MustParse(otherWorkspace)}

	if found := loaded.Storage.Profiles["limited"].Workspaces; !slices.Equal(found, want) {
		t.Errorf("workspaces = %v", found)
	}

	if found := loaded.Storage.Profiles["open"].Workspaces; found != nil {
		t.Errorf("a profile without the setting is limited to %v", found)
	}
}

func TestStorageFileRefusesAnUnclearImportLimit(t *testing.T) {
	for name, test := range map[string]struct {
		setting string
		purpose string
		problem string
	}{
		"empty list":     {"workspaces: []", "imports", "at least one workspace"},
		"no value":       {"workspaces:", "imports", "at least one workspace"},
		"slug":           {"workspaces: [studio]", "imports", "only IDs of workspaces"},
		"single ID":      {"workspaces: " + allowedWorkspace, "imports", "workspaces"},
		"without import": {"workspaces: [" + allowedWorkspace + "]", "assets", "needs credentials for imports"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadWith(t, map[string]string{"RUNTIME_STORAGE_FILE": write(t,
				"profiles:\n  one:\n    kind: s3\n    bucket: b\n    "+test.setting+"\n    credentials:\n      "+test.purpose+
					": {access_key_id: one, secret_key_file: '"+write(t, "secret\n")+"'}\n")})

			if err == nil || !strings.Contains(err.Error(), test.problem) {
				t.Fatalf("the error was %v", err)
			}
		})
	}

	_, err := loadWith(t, map[string]string{"RUNTIME_STORAGE_FILE": write(t,
		"profiles: {one: {kind: local, directory: /a, workspaces: ["+allowedWorkspace+"]}}")})

	if err == nil || !strings.Contains(err.Error(), "only a directory") {
		t.Fatalf("a local profile was accepted: %v", err)
	}
}
