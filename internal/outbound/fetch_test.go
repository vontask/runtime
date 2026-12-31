package outbound

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPermitRefusesInternalAndMappedAddresses(t *testing.T) {
	allowed := []string{"93.184.216.34", "8.8.8.8", "2606:2800:220:1:248:1893:25c8:1946"}
	for _, text := range allowed {
		if !Permit(netip.MustParseAddr(text)) {
			t.Errorf("%s should be allowed", text)
		}
	}

	refused := []string{
		"127.0.0.1", "10.0.0.1", "172.16.0.1", "192.168.1.1", "169.254.169.254", "100.64.0.1",
		"224.0.0.1", "0.0.0.0", "255.255.255.255", "198.51.100.1", "::1", "::", "fe80::1", "fc00::1",
		"ff02::1", "2001:db8::1", "::ffff:127.0.0.1", "::ffff:8.8.8.8", "64:ff9b::7f00:1",
		"fe80::1%eth0",
	}
	for _, text := range refused {
		if Permit(netip.MustParseAddr(text)) {
			t.Errorf("%s should be refused", text)
		}
	}

	if Permit(netip.Addr{}) {
		t.Error("the zero address should be refused")
	}
}

func TestCheckURLRefusesHostileAddresses(t *testing.T) {
	accepted := []string{
		"http://example.com/a/b?token=x", "https://example.com:8443/file.jar",
		"https://93.184.216.34/file", "https://[2606:2800:220:1:248:1893:25c8:1946]/file",
	}
	for _, text := range accepted {
		if _, err := CheckURL(text); err != nil {
			t.Errorf("%s: %v", text, err)
		}
	}

	cases := map[string]string{
		"file:///etc/passwd":                  CodeScheme,
		"data:text/plain,hello":               CodeScheme,
		"ftp://example.com/file":              CodeScheme,
		"javascript:alert(1)":                 CodeScheme,
		"http://user:pass@example.com/file":   CodeCredentials,
		"http://user@example.com/file":        CodeCredentials,
		"http:///no-host":                     CodeInvalid,
		"http://example.com:0/file":           CodeInvalid,
		"http://example.com:70000/file":       CodeInvalid,
		"http://127.0.0.1/file":               CodeForbidden,
		"http://10.0.0.1/file":                CodeForbidden,
		"http://169.254.169.254/latest":       CodeForbidden,
		"http://100.64.0.1/file":              CodeForbidden,
		"http://224.0.0.1/file":               CodeForbidden,
		"http://0.0.0.0/file":                 CodeForbidden,
		"http://[::1]/file":                   CodeForbidden,
		"http://[::ffff:127.0.0.1]/file":      CodeForbidden,
		"http://[fe80::1]/file":               CodeForbidden,
		"http://" + strings.Repeat("a", 5000): CodeInvalid,
		"":                                    CodeInvalid,
	}

	for text, code := range cases {
		_, err := CheckURL(text)
		var failure *Error

		if !errors.As(err, &failure) || failure.Code != code {
			t.Errorf("%q: err = %v, want %s", text, err, code)
		}
	}

	address, err := CheckURL("https://example.com/private/path?token=secret")
	if err != nil {
		t.Fatal(err)
	}

	described := Describe(address)
	if described != "https://example.com" {
		t.Errorf("description = %q", described)
	}
	if marked := Describe(&url.URL{Scheme: "https", Host: "example.com"}); marked != "https://example.com" {
		t.Errorf("direct description = %q", marked)
	}
}

type fixedResolver struct {
	answers map[string][]netip.Addr
	calls   atomic.Int32
}

func (resolver *fixedResolver) LookupNetIP(_ context.Context, _ string, host string) ([]netip.Addr, error) {
	resolver.calls.Add(1)

	return resolver.answers[host], nil
}

func fastLimits() limits {
	return limits{dial: 2 * time.Second, header: 200 * time.Millisecond, stall: 100 * time.Millisecond}
}

func TestResolvedInternalAddressIsRefusedAndPinned(t *testing.T) {
	resolver := &fixedResolver{answers: map[string][]netip.Addr{
		"internal.test": {netip.MustParseAddr("127.0.0.1")},
		"mixed.test":    {netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("127.0.0.1")},
	}}
	client := newClient(Permit, resolver, fastLimits())

	for _, host := range []string{"internal.test", "mixed.test"} {
		response, _, err := client.Get(context.Background(), "http://"+host+"/file")

		if response != nil {
			_ = response.Body.Close()
		}

		var failure *Error
		if !errors.As(err, &failure) || failure.Code != CodeForbidden {
			t.Errorf("%s: err = %v, want %s", host, err, CodeForbidden)
		}
	}

	if calls := resolver.calls.Load(); calls == 0 {
		t.Error("the resolver was never asked")
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "content")
	}))
	defer server.Close()
	literals := &fixedResolver{answers: map[string][]netip.Addr{
		"public.test": {netip.MustParseAddr("127.0.0.1")},
	}}
	allowed := func(address netip.Addr) bool { return address.IsLoopback() }
	permissive := newClient(allowed, literals, fastLimits())
	response, _, err := permissive.Get(context.Background(), "http://public.test:"+portOf(t, server.URL)+"/file")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil || string(body) != "content" {
		t.Fatalf("body = %q, %v", body, err)
	}
	if calls := literals.calls.Load(); calls != 1 {
		t.Errorf("resolver calls = %d, want 1", calls)
	}
}

func portOf(t *testing.T, address string) string {
	t.Helper()
	index := strings.LastIndex(address, ":")
	if index < 0 {
		t.Fatal("no port")
	}

	return address[index+1:]
}

func TestStrictClientRefusesLoopback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "secret")
	}))
	defer server.Close()
	response, _, err := NewClient(nil).Get(context.Background(), server.URL)

	if response != nil {
		_ = response.Body.Close()
	}

	var failure *Error
	if !errors.As(err, &failure) || failure.Code != CodeForbidden {
		t.Fatalf("err = %v, want %s", err, CodeForbidden)
	}
}

func TestRedirectsAreRevalidatedAndBounded(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/final":
			_, _ = io.WriteString(w, "done")
		case "/loop":
			http.Redirect(w, request, "/loop", http.StatusFound)
		case "/file":
			http.Redirect(w, request, "file:///etc/passwd", http.StatusFound)
		case "/credentials":
			http.Redirect(w, request, "http://user:pass@example.com/", http.StatusFound)
		case "/private":
			http.Redirect(w, request, "http://10.0.0.1/", http.StatusFound)
		default:
			http.Redirect(w, request, "/final", http.StatusFound)
		}
	}))
	defer server.Close()

	allowed := func(address netip.Addr) bool { return address.IsLoopback() }
	client := newClient(allowed, net.DefaultResolver, fastLimits())

	response, _, err := client.Get(context.Background(), server.URL+"/start")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if string(body) != "done" {
		t.Errorf("body = %q", body)
	}

	for path, code := range map[string]string{
		"/loop": CodeRedirect, "/file": CodeScheme, "/credentials": CodeCredentials, "/private": CodeForbidden,
	} {
		response, _, err := client.Get(context.Background(), server.URL+path)

		if response != nil {
			_ = response.Body.Close()
		}

		var failure *Error
		if !errors.As(err, &failure) || failure.Code != code {
			t.Errorf("%s: err = %v, want %s", path, err, code)
		}
	}
}

func TestTimeoutsAndProxyEnvironment(t *testing.T) {
	var proxied atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		proxied.Add(1)
		http.Error(w, "proxy", http.StatusBadGateway)
	}))
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("HTTPS_PROXY", proxy.URL)
	t.Setenv("NO_PROXY", "")

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "direct")
	}))
	defer target.Close()
	allowed := func(address netip.Addr) bool { return address.IsLoopback() }
	client := newClient(allowed, net.DefaultResolver, fastLimits())
	response, _, err := client.Get(context.Background(), target.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if string(body) != "direct" || proxied.Load() != 0 {
		t.Errorf("body = %q, proxy calls = %d", body, proxied.Load())
	}

	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(time.Second)
	}))
	defer slow.Close()
	response, _, err = client.Get(context.Background(), slow.URL)

	if response != nil {
		_ = response.Body.Close()
	}

	var failure *Error
	if !errors.As(err, &failure) || failure.Code != CodeTimeout {
		t.Errorf("slow header: err = %v, want %s", err, CodeTimeout)
	}

	stalled := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "10")
		_, _ = io.WriteString(w, "a")
		w.(http.Flusher).Flush()
		time.Sleep(time.Second)
	}))
	defer stalled.Close()
	response, _, err = client.Get(context.Background(), stalled.URL)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.ReadAll(response.Body)
	_ = response.Body.Close()
	var network interface{ Timeout() bool }

	timedOut := errors.Is(err, context.DeadlineExceeded) || errors.As(err, &network) && network.Timeout()
	if !timedOut {
		t.Errorf("stalled read: err = %v", err)
	}
}
