package settings_test

import (
	"strings"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/control/settings"
)

func TestUndoWindowHasBounds(t *testing.T) {
	values := baseSettings(write(t, strings.Repeat("A", 43)+"="))

	for text, want := range map[string]time.Duration{"": 168 * time.Hour, "48h": 48 * time.Hour, "59m": 0, "8761h": 0, "a week": 0} {
		values["RUNTIME_RESTORE_RETENTION"] = text

		loaded, err := settings.Load(func(name string) string { return values[name] })

		if want == 0 {
			if err == nil || !strings.Contains(err.Error(), "RUNTIME_RESTORE_RETENTION") {
				t.Errorf("%q was accepted: %v", text, err)
			}

			continue
		}

		if err != nil || loaded.UndoWindow != want {
			t.Errorf("%q = %v, %v", text, loaded, err)
		}
	}
}
