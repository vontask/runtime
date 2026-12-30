package server_test

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const (
	get    = http.MethodGet
	post   = http.MethodPost
	put    = http.MethodPut
	patch  = http.MethodPatch
	remove = http.MethodDelete

	password = controltest.Password
)

type object = map[string]any

func refuse(t *testing.T, caller *controltest.Caller, code, method, path string, body any) generated.ErrorDetail {
	t.Helper()

	return controltest.Refuse(t, caller, code, method, path, body)
}

func succeed(t *testing.T, caller *controltest.Caller, status int, method, path string, body any) {
	t.Helper()

	controltest.Expect[any](t, caller, status, method, path, body)
}

func read[Result any](t *testing.T, caller *controltest.Caller, path string) Result {
	t.Helper()

	return controltest.Expect[Result](t, caller, 200, get, path, nil)
}

func create[Result any](t *testing.T, caller *controltest.Caller, path string, body any) Result {
	t.Helper()

	return controltest.Expect[Result](t, caller, 201, post, path, body)
}

func addScope(
	t *testing.T,
	caller *controltest.Caller,
	prefix string,
	parent uuid.UUID,
	kind string,
	slug string,
) generated.Scope {
	t.Helper()

	return create[generated.Scope](t, caller, prefix+"/scopes", object{
		"parentId": parent, "kind": kind, "slug": slug, "name": slug,
	})
}

func addEnvironment(t *testing.T, caller *controltest.Caller, prefix string, slug string) generated.Environment {
	t.Helper()

	return create[generated.Environment](t, caller, prefix+"/environments", object{"slug": slug, "name": slug})
}

func addMember(
	t *testing.T,
	control *controltest.Control,
	caller *controltest.Caller,
	prefix string,
	name string,
) (*controltest.Caller, uuid.UUID) {
	t.Helper()

	email := name + "@example.com"
	member := create[generated.Member](t, caller, prefix+"/members", object{
		"email": email, "name": name, "password": password,
	})

	return control.Enter(t, email), member.UserID
}

func grant(subject uuid.UUID, kind, role string, scope uuid.UUID, environment *uuid.UUID) object {
	body := object{"subjectKind": kind, "subjectId": subject, "role": role, "scopeId": scope}

	if environment != nil {
		body["environmentId"] = environment
	}

	return body
}

func execute(t *testing.T, control *controltest.Control, statement string, arguments ...any) {
	t.Helper()

	if _, err := control.Pool.Exec(t.Context(), statement, arguments...); err != nil {
		t.Fatal(err)
	}
}

func TestSetupCreatesExactlyOneAdministrator(t *testing.T) {
	control := controltest.Start(t)
	anonymous := control.Anonymous()

	if !read[generated.Setup](t, anonymous, "/setup").Required {
		t.Fatal("a new installation does not require setup")
	}

	refuse(t, anonymous, "forbidden", post, "/setup",
		object{"token": "wrong", "email": "a@example.com", "name": "A", "password": password})

	var group sync.WaitGroup

	statuses := make([]int, 5)

	for index := range statuses {
		group.Go(func() {
			statuses[index] = anonymous.Send(t, post, "/setup", object{
				"token":    controltest.SetupToken,
				"email":    fmt.Sprintf("a%d@example.com", index),
				"name":     "A",
				"password": password,
			}).Status
		})
	}

	group.Wait()

	created := 0

	for _, status := range statuses {
		if status == 201 {
			created++
		} else if status != 409 {
			t.Errorf("unexpected status %d", status)
		}
	}

	if created != 1 {
		t.Fatalf("%d setups succeeded", created)
	}

	if read[generated.Setup](t, anonymous, "/setup").Required {
		t.Fatal("setup is still required")
	}
}

func TestSessionsCanBeRevoked(t *testing.T) {
	control := controltest.Start(t)
	first := control.Setup(t)
	second := control.Enter(t, "ROOT@example.com")

	principal := read[generated.Principal](t, second, "/me")

	if principal.User == nil || !principal.User.Administrator || principal.User.Email != "root@example.com" {
		t.Fatalf("unexpected principal %+v", principal)
	}

	if !first.Cookie.HttpOnly || first.Cookie.SameSite != http.SameSiteStrictMode {
		t.Fatal("the session cookie is readable by scripts or sent across sites")
	}

	succeed(t, second, 204, remove, "/sessions/current", nil)
	refuse(t, second, "unauthenticated", get, "/me", nil)
	succeed(t, first, 200, get, "/me", nil)

	third := control.Enter(t, "root@example.com")
	change := object{"currentPassword": "not the password", "newPassword": "another long password"}

	refuse(t, first, "credentials_rejected", put, "/me/password", change)

	change["currentPassword"] = password

	succeed(t, first, 204, put, "/me/password", change)
	succeed(t, first, 200, get, "/me", nil)
	refuse(t, third, "unauthenticated", get, "/me", nil)
	refuse(t, control.Anonymous(), "credentials_rejected", post, "/sessions",
		object{"email": "root@example.com", "password": password})

	execute(t, control, "UPDATE sessions SET expires_at = now()")
	refuse(t, first, "unauthenticated", get, "/me", nil)
}

func TestSignInHidesUnknownAccountsAndLimitsGuesses(t *testing.T) {
	control := controltest.Start(t)
	control.Setup(t)

	anonymous := control.Anonymous()
	unknown := refuse(t, anonymous, "credentials_rejected", post, "/sessions",
		object{"email": "nobody@example.com", "password": password})

	body := object{"email": "root@example.com", "password": "wrong"}
	known := refuse(t, anonymous, "credentials_rejected", post, "/sessions", body)

	if known.Message != unknown.Message {
		t.Fatal("the message reveals whether an account exists")
	}

	for range 9 {
		refuse(t, anonymous, "credentials_rejected", post, "/sessions", body)
	}

	body["password"] = password

	refuse(t, anonymous, "rate_limited", post, "/sessions", body)
}

func TestCookieRequestsNeedTheServerOrigin(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)

	for _, origin := range []string{"", "null", "https://evil.example", control.URL + ".evil.example"} {
		root.Origin = origin

		refuse(t, root, "origin_rejected", post, "/workspaces", object{"slug": "a", "name": "A"})
	}

	anonymous := control.Anonymous()
	anonymous.Origin = "https://evil.example"

	refuse(t, anonymous, "origin_rejected", post, "/sessions",
		object{"email": "root@example.com", "password": password})
}

func TestRequestsAreCheckedAgainstTheContract(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)

	for name, body := range map[string]object{
		"missing property": {"slug": "a"},
		"invalid slug":     {"slug": "Not A Slug", "name": "A"},
		"unknown property": {"slug": "a", "name": "A", "extra": true},
		"wrong type":       {"slug": "a", "name": 1},
	} {
		t.Run(name, func(t *testing.T) {
			refuse(t, root, "invalid_request", post, "/workspaces", body)
		})
	}

	refuse(t, root, "invalid_request", get, "/workspaces?limit=0", nil)
	refuse(t, root, "invalid_request", get, "/workspaces?limit=x", nil)
	refuse(t, root, "invalid_request", get, "/workspaces?cursor=x", nil)
	refuse(t, root, "invalid_request", get, "/workspaces/not-a-uuid", nil)
	refuse(t, root, "not_found", get, "/nothing", nil)
	refuse(t, root, "body_too_large", post, "/workspaces", object{"slug": "a", "name": strings.Repeat("a", 5<<20)})

	response := control.Anonymous().Send(t, post, "/setup",
		object{"token": "secret-token", "email": "a@example.com", "name": "A", "password": "hunter2"})

	if strings.Contains(string(response.Body), "hunter2") || strings.Contains(control.Logs.String(), "secret-token") {
		t.Fatal("a rejected request repeated a credential")
	}
}

func TestTokensHoldOnlyTheirGrantsAndStopWhenRevoked(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	created := create[generated.TokenCreated](t, root, prefix+"/tokens", object{"name": "ci"})
	token := control.Bearer(created.Value)
	path := prefix + "/tokens/" + created.Token.ID.String()
	award := grant(created.Token.ID, "token", "developer", workspace.RootScopeID, nil)

	refuse(t, token, "not_found", get, prefix, nil)
	succeed(t, root, 201, post, prefix+"/grants", award)
	succeed(t, token, 200, get, prefix, nil)
	refuse(t, token, "forbidden", post, prefix+"/tokens", object{"name": "x"})
	refuse(t, token, "forbidden", post, "/workspaces", object{"slug": "x", "name": "X"})
	refuse(t, token, "no_session", remove, "/sessions/current", nil)
	succeed(t, root, 204, remove, path, nil)
	refuse(t, token, "unauthenticated", get, prefix, nil)
	refuse(t, root, "not_found", remove, path, nil)
	refuse(t, root, "not_found", post, prefix+"/grants", award)

	expiring := create[generated.TokenCreated](t, root, prefix+"/tokens",
		object{"name": "brief", "expiresAt": time.Now().Add(time.Hour)})

	succeed(t, control.Bearer(expiring.Value), 200, get, "/me", nil)
	execute(t, control, "UPDATE tokens SET expires_at = now() WHERE id = $1", expiring.Token.ID)
	refuse(t, control.Bearer(expiring.Value), "unauthenticated", get, "/me", nil)
	refuse(t, control.Bearer("vtr_guess"), "unauthenticated", get, "/me", nil)

	// A bad bearer token must not fall back to a valid cookie.
	root.Token = "vtr_guess"

	refuse(t, root, "unauthenticated", get, "/me", nil)

	if strings.Contains(control.Logs.String(), created.Value) {
		t.Fatal("a token value was logged")
	}
}
