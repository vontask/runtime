package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

type transport func(request *http.Request) *http.Response

func (t transport) RoundTrip(request *http.Request) (*http.Response, error) {
	return t(request), nil
}

// Signing in sets a session cookie and a browser cookie, and the session must survive the second one.
func TestBootstrapKeepsEveryCookie(t *testing.T) {
	original := http.DefaultTransport

	t.Cleanup(func() { http.DefaultTransport = original })

	http.DefaultTransport = transport(func(request *http.Request) *http.Response {
		response := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Request: request}
		body := `{"items":[]}`

		switch {
		case strings.HasSuffix(request.URL.Path, "/setup") && request.Method == http.MethodGet:
			body = `{"required":true}`
		case strings.HasSuffix(request.URL.Path, "/setup"):
			response.Header.Add("Set-Cookie", "session=one; Path=/api/; HttpOnly")
			response.Header.Add("Set-Cookie", "browser=two; Path=/api/; HttpOnly")
		case request.Method == http.MethodPost:
			body = `{"id":"1","token":"enrolment"}`
		}

		if !strings.HasSuffix(request.URL.Path, "/setup") {
			if _, err := request.Cookie("session"); err != nil {
				response.StatusCode = http.StatusUnauthorized
			}
		}

		response.Body = io.NopCloser(strings.NewReader(body))

		return response
	})

	token, err := bootstrap(t.Context(), account{setup: "setup", password: "password"}, false)

	if err != nil || token != "enrolment" {
		t.Fatalf("bootstrap returned %q, %v", token, err)
	}
}
