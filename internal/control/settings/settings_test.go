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
		"RUNTIME_REPLICA_URL":     "ws://10.0.0.2",
		"RUNTIME_MASTER_KEY_FILE": write(t, "too-short-key"),
	}

	_, err := settings.Load(func(name string) string { return values[name] })

	if err == nil {
		t.Fatal("invalid settings were accepted")
	}

	for _, name := range []string{
		"RUNTIME_DATABASE_URL", "RUNTIME_PUBLIC_URL", "RUNTIME_LOG_LEVEL", "RUNTIME_MASTER_KEY_FILE",
		"RUNTIME_REPLICA_URL",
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
	masters, err := loaded.Masters()

	if err != nil || len(masters) != 1 || len(masters[0]) != 32 {
		t.Fatalf("loaded %d master keys: %v", len(masters), err)
	}

	if loaded.Listen != "127.0.0.1:8080" || origin != "http://localhost:8080" || loaded.Stream != "" {
		t.Fatalf("unexpected defaults: listen %q, origin %q", loaded.Listen, loaded.Origin)
	}
}

func TestMasterKeysAreReadAgain(t *testing.T) {
	first := base64.StdEncoding.EncodeToString(make([]byte, 32))
	second := base64.StdEncoding.EncodeToString(append(make([]byte, 31), 1))
	path := write(t, first)
	values := map[string]string{
		"RUNTIME_DATABASE_URL":      "postgres://localhost/runtime",
		"RUNTIME_MASTER_KEY_FILE":   path,
		"RUNTIME_DELIVERY_NETWORKS": "10.1.2.3/8, fd00::/8",
	}

	loaded, err := settings.Load(func(name string) string { return values[name] })

	if err != nil {
		t.Fatal(err)
	}

	if len(loaded.Networks) != 2 || loaded.Networks[0].String() != "10.0.0.0/8" {
		t.Errorf("networks are %v", loaded.Networks)
	}

	if err := os.WriteFile(path, []byte(first+"\r\n\n"+second+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if masters, err := loaded.Masters(); err != nil || len(masters) != 2 || masters[1][31] != 1 {
		t.Fatalf("read %d master keys: %v", len(masters), err)
	}

	for _, content := range []string{"", first + "\nbroken-key-text"} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		if _, err := loaded.Masters(); err == nil || strings.Contains(err.Error(), "broken-key-text") {
			t.Errorf("reading %d bytes gave %v", len(content), err)
		}
	}

	values["RUNTIME_DELIVERY_NETWORKS"] = "internal"

	if _, err := settings.Load(func(name string) string { return values[name] }); err == nil ||
		!strings.Contains(err.Error(), "RUNTIME_DELIVERY_NETWORKS") {
		t.Errorf("an invalid network gave %v", err)
	}
}
