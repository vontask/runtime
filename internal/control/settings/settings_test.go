package settings_test

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/control/settings"
)

func write(t *testing.T, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "master.key")

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

func TestLoadReportsEveryProblemWithoutQuotingTheKey(t *testing.T) {
	values := map[string]string{
		"RUNTIME_PUBLIC_URL":      "runtime.example",
		"RUNTIME_LOG_LEVEL":       "loud",
		"RUNTIME_MASTER_KEY_FILE": write(t, "too-short-key"),
	}

	_, err := settings.Load(func(name string) string { return values[name] })

	if err == nil {
		t.Fatal("invalid settings were accepted")
	}

	for _, name := range []string{
		"RUNTIME_DATABASE_URL", "RUNTIME_PUBLIC_URL", "RUNTIME_LOG_LEVEL", "RUNTIME_MASTER_KEY_FILE",
	} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("the error does not mention %s: %v", name, err)
		}
	}

	if strings.Contains(err.Error(), "too-short-key") {
		t.Error("the error repeats the master key")
	}
}

func TestLoadAppliesDefaults(t *testing.T) {
	values := map[string]string{
		"RUNTIME_DATABASE_URL":    "postgres://localhost/runtime",
		"RUNTIME_MASTER_KEY_FILE": write(t, base64.StdEncoding.EncodeToString(make([]byte, 32))+"\n"),
	}

	loaded, err := settings.Load(func(name string) string { return values[name] })

	if err != nil {
		t.Fatal(err)
	}

	origin := loaded.Origin.String()

	if loaded.Listen != "127.0.0.1:8080" || origin != "http://localhost:8080" || len(loaded.Master) != 32 {
		t.Fatalf("unexpected defaults: listen %q, origin %q", loaded.Listen, loaded.Origin)
	}
}
