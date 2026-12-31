package server_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/control/controltest"
)

// browser keeps cookies as a browser does and follows no redirect by itself.
type browser struct {
	control *controltest.Control

	origin string

	client *http.Client
}

func open(t *testing.T, control *controltest.Control) *browser {
	t.Helper()

	jar, err := cookiejar.New(nil)

	if err != nil {
		t.Fatal(err)
	}

	return &browser{control: control, origin: control.URL, client: &http.Client{
		Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
}

func (browser *browser) send(t *testing.T, method string, path string, body any) controltest.Response {
	t.Helper()

	var content io.Reader

	if body != nil {
		encoded, err := json.Marshal(body)

		if err != nil {
			t.Fatal(err)
		}

		content = bytes.NewReader(encoded)
	}

	request, err := http.NewRequestWithContext(t.Context(), method, browser.origin+"/api/v1"+path, content)

	if err != nil {
		t.Fatal(err)
	}

	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", browser.origin)

	response, err := browser.client.Do(request)

	if err != nil {
		t.Fatal(err)
	}

	defer response.Body.Close()

	received, err := io.ReadAll(response.Body)

	if err != nil {
		t.Fatal(err)
	}

	return controltest.Response{Status: response.StatusCode, Header: response.Header, Body: received}
}

// expect sends a request, fails the test unless it returns the status, and decodes the body.
func expect[Result any](t *testing.T, browser *browser, status int, method string, path string, body any) Result {
	t.Helper()

	response := browser.send(t, method, path, body)

	if response.Status != status {
		t.Fatalf("%s %s: status %d, want %d: %s", method, path, response.Status, status, response.Body)
	}

	var result Result

	if len(response.Body) > 0 {
		if err := json.Unmarshal(response.Body, &result); err != nil {
			t.Fatal(err)
		}
	}

	return result
}

func decode[Result any](t *testing.T, content []byte) Result {
	t.Helper()

	var result Result

	if err := json.Unmarshal(content, &result); err != nil {
		t.Fatal(err)
	}

	return result
}

func (browser *browser) refuse(t *testing.T, code string, method string, path string, body any) {
	t.Helper()

	if response := browser.send(t, method, path, body); !strings.Contains(string(response.Body), `"code":"`+code+`"`) {
		t.Fatalf("%s %s: want %s, got %d: %s", method, path, code, response.Status, response.Body)
	}
}

// visit opens an address and returns where it redirects.
func (browser *browser) visit(t *testing.T, address string) *url.URL {
	t.Helper()

	response, err := browser.client.Get(address)

	if err != nil {
		t.Fatal(err)
	}

	defer response.Body.Close()

	target, err := response.Location()

	if err != nil {
		content, _ := io.ReadAll(response.Body)

		t.Fatalf("%s did not redirect: %d %s", address, response.StatusCode, content)
	}

	return target
}

func (browser *browser) enter(t *testing.T, email string) controltest.Response {
	t.Helper()

	return browser.send(t, post, "/sessions", object{"email": email, "password": password})
}
