package sdk_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	contract "github.com/vontask/runtime/api"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/sdk"
	"github.com/vontask/runtime/sdk/api"
)

type object = map[string]any

// relay passes requests to the real server and can lose the answer to one, as a restarting proxy does.
type relay struct {
	*httptest.Server

	target string
	lose   atomic.Bool
	sent   atomic.Int64
}

func newRelay(test *testing.T, target string) *relay {
	stub := &relay{target: target}

	stub.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stub.sent.Add(1)

		request, err := http.NewRequestWithContext(r.Context(), r.Method, target+r.URL.RequestURI(), r.Body)

		if err != nil {
			test.Error(err)

			return
		}

		request.Header = r.Header.Clone()
		response, err := http.DefaultTransport.RoundTrip(request)

		if err != nil {
			test.Error(err)

			return
		}

		defer response.Body.Close()

		if stub.lose.Swap(false) {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, "<h1>Bad gateway</h1>")

			return
		}

		w.Header().Set("Content-Type", response.Header.Get("Content-Type"))
		w.WriteHeader(response.StatusCode)
		_, _ = io.Copy(w, response.Body)
	}))

	test.Cleanup(stub.Close)

	return stub
}

func connect(test *testing.T, address string, options sdk.Options) *sdk.Client {
	test.Helper()

	client, err := sdk.New(address, options)

	if err != nil {
		test.Fatal(err)
	}

	return client
}

func TestClientWorksWithTheServer(test *testing.T) {
	control := controltest.Start(test)
	root := control.Setup(test)
	workspace, prefix := controltest.Tenant(test, root, "main")
	token := controltest.Expect[generated.TokenCreated](test, root, 201, "POST", prefix+"/tokens", object{"name": "sdk"})

	controltest.Expect[generated.Grant](test, root, 201, "POST", prefix+"/grants",
		object{"subjectId": token.Token.ID, "subjectKind": "token", "scopeId": workspace.RootScopeID, "role": "admin"})

	ctx := test.Context()
	proxy := newRelay(test, control.URL)
	client := connect(test, proxy.URL, sdk.Options{Token: token.Value})

	application, err := client.CreateScopeWithResponse(ctx, workspace.ID, api.ScopeCreate{
		ParentID: workspace.RootScopeID, Kind: "application", Slug: "lobby", Name: "Lobby",
	})

	if err != nil {
		test.Fatal(err)
	}

	environment, err := client.CreateEnvironmentWithResponse(ctx, workspace.ID, api.EnvironmentCreate{
		Slug: "production", Name: "Production",
	})

	if err != nil {
		test.Fatal(err)
	}

	test.Run("lists follow every page", func(test *testing.T) {
		limit := 1
		var slugs []string

		scopes := sdk.Paginate(func(cursor *string) ([]api.Scope, *string, error) {
			page, err := client.ListScopesWithResponse(ctx, workspace.ID, &api.ListScopesParams{Limit: &limit, Cursor: cursor})

			if err != nil {
				return nil, nil, err
			}

			return page.JSON200.Items, page.JSON200.NextCursor, nil
		})

		for scope, err := range scopes {
			if err != nil {
				test.Fatal(err)
			}

			slugs = append(slugs, scope.Slug)
		}

		if len(slugs) != 2 || slugs[1] != "lobby" {
			test.Errorf("listed %q", slugs)
		}
	})

	test.Run("refusals are structured errors", func(test *testing.T) {
		_, err := client.GetReleaseWithResponse(ctx, workspace.ID, uuid.New())

		var failure *sdk.Error

		if !errors.As(err, &failure) || failure.Status != 404 || failure.Code != "not_found" || failure.RequestID == "" {
			test.Errorf("a missing release gives %#v", err)
		}

		_, err = client.CreateEnvironmentWithResponse(ctx, workspace.ID, api.EnvironmentCreate{Slug: "Not A Slug", Name: "x"})

		if !errors.As(err, &failure) || failure.Details["field"] != "slug" {
			test.Errorf("a wrong value gives %#v", err)
		}

		stranger := connect(test, proxy.URL, sdk.Options{Token: "wrong-token-value"})
		_, err = stranger.GetPrincipalWithResponse(ctx)

		if sdk.Code(err) != "unauthenticated" || strings.Contains(err.Error(), "wrong-token-value") {
			test.Errorf("a wrong token gives %v", err)
		}
	})

	test.Run("a lost answer to a keyed request has one effect", func(test *testing.T) {
		draft, err := client.CreateDraftWithResponse(ctx, workspace.ID, api.DraftCreate{Title: "First"})

		if err != nil {
			test.Fatal(err)
		}

		text := "hello"

		if _, err := client.PutChangeWithResponse(ctx, workspace.ID, draft.JSON201.ID, api.ChangePut{
			ScopeID: application.JSON201.ID, Kind: "file", Path: "motd.txt", File: &api.FileInput{Text: &text},
		}); err != nil {
			test.Fatal(err)
		}

		if _, err := client.PublishDraftWithResponse(ctx, workspace.ID, draft.JSON201.ID, api.DraftPublish{}); err != nil {
			test.Fatal(err)
		}

		create := func(key *string) error {
			proxy.sent.Store(0)
			proxy.lose.Store(true)

			_, err := client.CreateReleaseWithResponse(ctx, workspace.ID, &api.CreateReleaseParams{IdempotencyKey: key},
				api.ReleaseCreate{ApplicationID: application.JSON201.ID, EnvironmentID: environment.JSON201.ID})

			return err
		}

		count := func() int {
			page, err := client.ListReleasesWithResponse(ctx, workspace.ID, nil)

			if err != nil {
				test.Fatal(err)
			}

			return len(page.JSON200.Items)
		}

		if err := create(sdk.Key()); err != nil || proxy.sent.Load() != 2 {
			test.Errorf("sent %d times: %v", proxy.sent.Load(), err)
		}

		if found := count(); found != 1 {
			test.Errorf("%d releases exist", found)
		}

		// Without a key the client cannot know whether the release exists, so the caller has to decide.
		if err := create(nil); sdk.Code(err) != sdk.CodeUnexpected || proxy.sent.Load() != 1 {
			test.Errorf("sent %d times: %v", proxy.sent.Load(), err)
		}
	})

	test.Run("a read is repeated", func(test *testing.T) {
		proxy.lose.Store(true)

		if found, err := client.GetPrincipalWithResponse(ctx); err != nil || found.JSON200.Name != "sdk" {
			test.Errorf("got %v", err)
		}
	})

	test.Run("the server returns its contract", func(test *testing.T) {
		public := connect(test, control.URL, sdk.Options{})
		response, err := public.GetContractWithResponse(ctx)

		if err != nil {
			test.Fatal(err)
		}

		if string(response.Body) != string(contract.Document) {
			test.Error("the document differs")
		}

		tag := response.HTTPResponse.Header.Get("ETag")

		again, err := public.GetContractWithResponse(ctx, func(_ context.Context, request *http.Request) error {
			request.Header.Set("If-None-Match", tag)

			return nil
		})

		if err != nil || tag == "" || again.StatusCode() != http.StatusNotModified || len(again.Body) > 0 {
			test.Errorf("a known document is sent again: %v", err)
		}
	})
}

func TestAddressIsChecked(test *testing.T) {
	for address, options := range map[string]sdk.Options{
		"runtime.example.com": {}, "ftp://runtime.example.com": {}, "http://runtime.example.com": {},
		"https://ada:pass-word@runtime.example.com": {}, "https://runtime.example.com?x=1": {}, "https://": {},
		"https://runtime.example.com": {Attempts: -1},
	} {
		if _, err := sdk.New(address, options); err == nil || strings.Contains(err.Error(), "pass-word") {
			test.Errorf("%s gives %v", address, err)
		}
	}

	for _, address := range []string{"https://runtime.example.com/", "http://127.0.0.1:8080", "http://localhost"} {
		connect(test, address, sdk.Options{})
	}

	connect(test, "http://runtime.example.com", sdk.Options{Insecure: true})
}

func TestTokenIsNeverRedirected(test *testing.T) {
	var reached atomic.Int64

	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }))

	defer other.Close()

	server := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusFound))

	defer server.Close()

	client := connect(test, server.URL, sdk.Options{Token: "secret", Client: &http.Client{}})

	if _, err := client.GetPrincipalWithResponse(test.Context()); sdk.Code(err) != sdk.CodeUnexpected || reached.Load() != 0 {
		test.Errorf("followed %d times: %v", reached.Load(), err)
	}
}

func TestRepeatingFollowsTheServerAndTheContext(test *testing.T) {
	var sent atomic.Int64
	var tokens []string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokens = append(tokens, r.Header.Get("Authorization"))

		w.Header().Set("Content-Type", "application/json")

		if sent.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"code":"rate_limited","message":"Wait.","requestId":"r"}}`)

			return
		}

		_, _ = io.WriteString(w, `{"version":"1"}`)
	}))

	defer server.Close()

	number := 0

	client := connect(test, server.URL, sdk.Options{Source: func(context.Context) (string, error) {
		number++

		return strings.Repeat("x", number), nil
	}})

	started := time.Now()

	if _, err := client.GetBuildWithResponse(test.Context()); err != nil || time.Since(started) < time.Second {
		test.Errorf("repeated after %s: %v", time.Since(started), err)
	}

	if strings.Join(tokens, ",") != "Bearer x,Bearer xx" {
		test.Errorf("sent %q", tokens)
	}

	sent.Store(0)

	ctx, cancel := context.WithTimeout(test.Context(), 100*time.Millisecond)

	defer cancel()

	// The reason of the refusal says more than the end of the context.
	if _, err := client.GetBuildWithResponse(ctx); sdk.Code(err) != "rate_limited" || sent.Load() != 1 {
		test.Errorf("sent %d times: %v", sent.Load(), err)
	}

	failure := errors.New("no token")

	refuse := func(context.Context) (string, error) { return "", failure }
	broken := connect(test, server.URL, sdk.Options{Source: refuse})

	if _, err := broken.GetBuildWithResponse(test.Context()); !errors.Is(err, failure) || sent.Load() != 1 {
		test.Errorf("sent %d times: %v", sent.Load(), err)
	}
}

func TestPaginateStops(test *testing.T) {
	next := "next"
	calls := 0

	endless := func(*string) ([]int, *string, error) {
		calls++

		return []int{calls}, &next, nil
	}

	var last error

	for _, err := range sdk.Paginate(endless) {
		last = err
	}

	if !errors.Is(last, sdk.ErrCursor) || calls != 2 {
		test.Errorf("%d calls end with %v", calls, last)
	}

	calls = 0

	for item, err := range sdk.Paginate(endless) {
		if err != nil || item != 1 {
			test.Errorf("got %d and %v", item, err)
		}

		break
	}

	if calls != 1 {
		test.Errorf("a loop that ended fetched %d pages", calls)
	}
}
