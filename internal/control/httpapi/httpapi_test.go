package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFailSeparatesDisconnectionFromServerFailure(t *testing.T) {
	cancelled, cancel := context.WithCancel(t.Context())

	cancel()

	for name, test := range map[string]struct {
		ctx    context.Context
		status int
	}{
		"client disconnected": {cancelled, statusClientClosed},
		"server failed":       {t.Context(), http.StatusInternalServerError},
	} {
		t.Run(name, func(t *testing.T) {
			response := httptest.NewRecorder()

			Fail(response, httptest.NewRequestWithContext(test.ctx, http.MethodGet, "/", nil), errors.New("query failed"))

			if response.Code != test.status {
				t.Errorf("status is %d, want %d", response.Code, test.status)
			}
		})
	}
}
