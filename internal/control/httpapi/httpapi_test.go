package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/vontask/runtime/internal/control/fault"
)

func unavailable(cause error) error {
	return fault.Unavailable("policy_unavailable", "Try again.", fmt.Errorf("read entries: %w", cause))
}

func TestFailSeparatesDisconnectionFromServerFailure(t *testing.T) {
	cancelled, cancel := context.WithCancel(t.Context())

	cancel()

	for name, test := range map[string]struct {
		ctx    context.Context
		err    error
		status int
	}{
		"client disconnected":      {cancelled, errors.New("query failed"), statusClientClosed},
		"server failed":            {t.Context(), errors.New("query failed"), http.StatusInternalServerError},
		"disconnection as a cause": {cancelled, unavailable(context.Canceled), statusClientClosed},
		"another cause":            {cancelled, unavailable(errors.New("query failed")), http.StatusServiceUnavailable},
		"refusal":                  {cancelled, fault.Forbidden("No."), http.StatusForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			response := httptest.NewRecorder()

			Fail(response, httptest.NewRequestWithContext(test.ctx, http.MethodGet, "/", nil), test.err)

			if response.Code != test.status {
				t.Errorf("status is %d, want %d", response.Code, test.status)
			}
		})
	}
}
