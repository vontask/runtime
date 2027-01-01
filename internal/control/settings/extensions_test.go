package settings_test

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/control/settings"
)

func TestExtensionsSwitch(t *testing.T) {
	base := map[string]string{
		"RUNTIME_DATABASE_URL":    "postgres://localhost/runtime",
		"RUNTIME_MASTER_KEY_FILE": write(t, base64.StdEncoding.EncodeToString(make([]byte, 32))+"\n"),
	}

	loaded, err := settings.Load(func(name string) string { return base[name] })

	if err != nil || loaded.ExtensionsDisabled {
		t.Fatalf("default extensions disabled = %v, %v", loaded.ExtensionsDisabled, err)
	}

	base["RUNTIME_EXTENSIONS"] = "off"
	loaded, err = settings.Load(func(name string) string { return base[name] })

	if err != nil || !loaded.ExtensionsDisabled {
		t.Fatalf("off extensions disabled = %v, %v", loaded.ExtensionsDisabled, err)
	}

	base["RUNTIME_EXTENSIONS"] = "maybe"
	if _, err := settings.Load(func(name string) string { return base[name] }); err == nil ||
		!strings.Contains(err.Error(), "RUNTIME_EXTENSIONS") {
		t.Fatalf("invalid value: %v", err)
	}
}
