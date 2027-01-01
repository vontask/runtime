package extension_test

import (
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/extension"
)

func TestDecodeManifestRefusesDeeplyNestedOrHugeJSON(t *testing.T) {
	deep := strings.Repeat("[", 200) + strings.Repeat("]", 200)

	if _, err := extension.DecodeManifest([]byte(deep)); err == nil || !strings.Contains(err.Error(), "nested") {
		t.Errorf("deeply nested JSON: %v", err)
	}

	huge := "[" + strings.Repeat("0,", 200_000) + "0]"

	if _, err := extension.DecodeManifest([]byte(huge)); err == nil || !strings.Contains(err.Error(), "values") {
		t.Errorf("huge JSON: %v", err)
	}
}
