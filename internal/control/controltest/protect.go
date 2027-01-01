package controltest

import (
	"maps"
	"net/http"
	"testing"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// Protect creates a protected policy. The place names a scope and a path, and may name an instance or a volume.
func Protect(t *testing.T, caller *Caller, prefix string, place map[string]any) generated.Policy {
	t.Helper()

	return Expect[generated.Policy](t, caller, 201, http.MethodPost, prefix+"/policies", Protected(place))
}

// Protected returns the request that creates a protected policy.
func Protected(place map[string]any) map[string]any {
	body := maps.Clone(place)

	body["kind"] = "protected"
	body["settings"] = map[string]any{
		"mandatory": true, "approvals": 0, "separateAuthors": false, "separatePublisher": false,
	}

	return body
}
