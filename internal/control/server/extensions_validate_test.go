package server_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func TestExtensionThemeValidation(t *testing.T) {
	control := extensionTestStart(t)
	root := control.Setup(t)

	invalid := root.Send(t, http.MethodPost, "/extensions/themes/validate", object{
		"css": "@import url(\"https://evil.example/theme.css\");\nbody { color: #fff; }\n",
	})

	if invalid.Status != http.StatusOK {
		t.Fatalf("invalid validation: %d %s", invalid.Status, invalid.Body)
	}

	var invalidResult generated.ExtensionThemeValidation

	if err := json.Unmarshal(invalid.Body, &invalidResult); err != nil {
		t.Fatal(err)
	}

	if invalidResult.Valid || len(invalidResult.Problems) == 0 || invalidResult.Problems[0].Line != 1 ||
		invalidResult.CSS != nil {
		t.Fatalf("invalid validation result: %+v", invalidResult)
	}

	valid := root.Send(t, http.MethodPost, "/extensions/themes/validate", object{
		"css": "body { background: url(data:image/gif;base64,AAAA); }\n",
	})

	if valid.Status != http.StatusOK {
		t.Fatalf("valid validation: %d %s", valid.Status, valid.Body)
	}

	var validResult generated.ExtensionThemeValidation

	if err := json.Unmarshal(valid.Body, &validResult); err != nil {
		t.Fatal(err)
	}

	if !validResult.Valid || len(validResult.Problems) != 0 || validResult.CSS == nil ||
		!strings.Contains(*validResult.CSS, "data:image/gif;base64,AAAA") {
		t.Fatalf("valid validation result: %+v", validResult)
	}

	// Nothing was saved and each validation is audited with its outcome, never the stylesheet text.
	if count := extensionCount(t, control, "SELECT count(*) FROM extension_package_versions"); count != 0 {
		t.Fatalf("validation stored %d versions", count)
	}

	if count := extensionCount(t, control, "SELECT count(*) FROM audits WHERE action = 'theme.validation_requested'"); count != 2 {
		t.Fatalf("validation audit count = %d", count)
	}

	if count := extensionCount(t, control,
		"SELECT count(*) FROM audits WHERE action = 'theme.validation_requested' AND details::text LIKE '%evil.example%'"); count != 0 {
		t.Fatalf("validation audit recorded stylesheet text in %d rows", count)
	}

	if count := extensionCount(t, control,
		"SELECT count(*) FROM audits WHERE action = 'theme.validation_requested' AND details->>'valid' = 'false' AND details->>'problemCount' <> '0'"); count != 1 {
		t.Fatalf("invalid validation audit count = %d", count)
	}
}
