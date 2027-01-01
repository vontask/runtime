package server_test

import (
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
)

func TestCustomRolesAllowExactlyTheirPermissions(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	roles := prefix + "/roles"
	ada, adaID := addMember(t, control, root, prefix, "ada")

	role := create[generated.RoleDefinition](t, root, roles,
		object{"name": "Editor", "permissions": []string{"config.read", "config.write"}})
	award := grant(adaID, "user", "custom", workspace.RootScopeID, nil)
	refuse(t, root, "invalid_request", post, prefix+"/grants", award)
	refuse(t, root, "role_exists", post, roles, object{"name": "editor", "permissions": []string{"config.read"}})
	refuse(t, root, "invalid_request", post, roles, object{"name": "Odd", "permissions": []string{"everything"}})

	award["roleId"] = role.ID
	granted := create[generated.Grant](t, root, prefix+"/grants", award)

	if granted.RoleName == nil || *granted.RoleName != "Editor" {
		t.Fatalf("unexpected grant %+v", granted)
	}

	if role.Warnings == nil || granted.Warnings == nil || !slices.Equal(*role.Warnings, *granted.Warnings) ||
		len(*role.Warnings) != 1 || (*role.Warnings)[0].Permission != access.ConfigWrite {
		t.Fatal("the role and grant must explain the risk of changing startup commands")
	}

	succeed(t, ada, 201, post, prefix+"/drafts", object{"title": "Draft"})
	refuse(t, ada, "forbidden", get, prefix+"/audit", nil)
	refuse(t, ada, "forbidden", get, roles, nil)
	refuse(t, ada, "forbidden", post, prefix+"/scopes",
		object{"parentId": workspace.RootScopeID, "kind": "group", "slug": "a", "name": "A"})

	principal := read[generated.Principal](t, ada, "/me")

	if held := principal.Workspaces[0].Grants[0]; len(held.Permissions) != 2 || *held.RoleID != *role.ID {
		t.Fatalf("unexpected access %+v", held)
	}

	// An edit reaches everybody who holds the role at once.
	path := roles + "/" + role.ID.String()
	narrowed := object{"version": 1, "permissions": []string{"config.read"}}

	succeed(t, root, 200, patch, path, narrowed)
	refuse(t, ada, "forbidden", post, prefix+"/drafts", object{"title": "Draft"})
	refuse(t, root, "role_changed", patch, path, narrowed)
	refuse(t, root, "role_in_use", remove, path, nil)
	succeed(t, root, 204, remove, prefix+"/grants/"+granted.ID.String(), nil)
	succeed(t, root, 204, remove, path, nil)
	refuse(t, root, "not_found", remove, path, nil)

	_, foreign := controltest.Tenant(t, root, "other")
	other := create[generated.RoleDefinition](t, root, foreign+"/roles",
		object{"name": "Foreign", "permissions": []string{"config.read"}})

	award["roleId"] = other.ID
	refuse(t, root, "not_found", post, prefix+"/grants", award)
	refuse(t, root, "not_found", patch, roles+"/"+other.ID.String(), narrowed)
}

func TestBuiltInRolesKeepTheirPermissions(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	_, prefix := controltest.Tenant(t, root, "main")
	listed := read[generated.RoleList](t, root, prefix+"/roles").Items

	if len(listed) != 5 {
		t.Fatalf("%d built-in roles", len(listed))
	}

	for _, role := range listed {
		if !slices.Equal(role.Permissions, access.Permissions(role.Name)) || role.ID != nil {
			t.Errorf("unexpected role %+v", role)
		}
	}
}

func TestNobodyDelegatesMoreThanTheyHold(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	application := addScope(t, root, prefix, workspace.RootScopeID, "application", "app")
	roles, grants := prefix+"/roles", prefix+"/grants"

	// This role may manage access and tokens and read, and nothing else.
	keeper := create[generated.RoleDefinition](t, root, roles,
		object{"name": "Keeper", "permissions": []string{"access.manage", "config.read", "token.manage"}})
	full := create[generated.RoleDefinition](t, root, roles,
		object{"name": "Full", "permissions": []string{"config.read", "secret.write"}})
	small := create[generated.RoleDefinition](t, root, roles,
		object{"name": "Small", "permissions": []string{"config.read"}})

	ada, adaID := addMember(t, control, root, prefix, "ada")
	held := grant(adaID, "user", "custom", workspace.RootScopeID, nil)
	held["roleId"] = keeper.ID
	succeed(t, root, 201, post, grants, held)

	created := create[generated.TokenCreated](t, ada, prefix+"/tokens", object{"name": "ci"})
	delegated := grant(created.Token.ID, "token", "custom", workspace.RootScopeID, nil)
	delegated["roleId"] = keeper.ID
	succeed(t, ada, 201, post, grants, delegated)

	for name, caller := range map[string]*controltest.Caller{"session": ada, "token": control.Bearer(created.Value)} {
		t.Run(name, func(t *testing.T) {
			award := grant(created.Token.ID, "token", "custom", workspace.RootScopeID, nil)
			award["roleId"] = full.ID

			refuse(t, caller, "forbidden", post, grants, award)
			refuse(t, caller, "forbidden", post, grants, grant(adaID, "user", "admin", application.ID, nil))
			refuse(t, caller, "forbidden", post, grants, grant(adaID, "user", "viewer", application.ID, nil))
			refuse(t, caller, "forbidden", post, roles,
				object{"name": "Rise", "permissions": []string{"config.read", "secret.write"}})
			refuse(t, caller, "forbidden", patch, roles+"/"+keeper.ID.String(),
				object{"version": 1, "permissions": []string{"access.manage", "secret.write"}})
			refuse(t, caller, "forbidden", patch, roles+"/"+full.ID.String(),
				object{"version": 1, "permissions": []string{"config.read", "secret.write", "release.create"}})
		})
	}

	small2 := grant(adaID, "user", "custom", application.ID, nil)
	small2["roleId"] = small.ID
	succeed(t, ada, 201, post, grants, small2)

	// An administrator of one application must not define a role that others hold elsewhere.
	limited, limitedID := addMember(t, control, root, prefix, "limited")
	succeed(t, root, 201, post, grants, grant(limitedID, "user", "admin", application.ID, nil))
	refuse(t, limited, "forbidden", post, roles, object{"name": "Local", "permissions": []string{"config.read"}})
	refuse(t, limited, "forbidden", patch, roles+"/"+small.ID.String(),
		object{"version": 1, "permissions": []string{"config.read", "config.write"}})
	refuse(t, limited, "forbidden", remove, roles+"/"+small.ID.String(), nil)
}

func TestMandatoryConfigurationHasItsOwnPermission(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	application := addScope(t, root, prefix, workspace.RootScopeID, "application", "app")
	ada, adaID := addMember(t, control, root, prefix, "ada")

	role := create[generated.RoleDefinition](t, root, prefix+"/roles",
		object{"name": "Editor", "permissions": []string{"config.read", "config.write", "config.publish"}})
	award := grant(adaID, "user", "custom", workspace.RootScopeID, nil)
	award["roleId"] = role.ID
	succeed(t, root, 201, post, prefix+"/grants", award)

	draft := func(caller *controltest.Caller) string {
		return prefix + "/drafts/" + create[generated.Draft](t, caller, prefix+"/drafts", object{"title": "x"}).ID.String()
	}

	file := func(path string, mandatory bool) object {
		return object{"scopeId": application.ID, "kind": "file", "path": path, "mandatory": mandatory,
			"file": object{"text": "a: 1\n"}}
	}

	own := draft(ada)
	succeed(t, ada, 200, put, own+"/changes", file("plain.yml", false))
	refuse(t, ada, "forbidden", put, own+"/changes", file("policy.yml", true))
	succeed(t, ada, 201, post, own+"/publish", object{})

	// A change prepared before the entry became mandatory is stopped when it is published.
	early, enforced := draft(ada), draft(root)
	succeed(t, ada, 200, put, early+"/changes", file("policy.yml", false))
	succeed(t, root, 200, put, enforced+"/changes", file("policy.yml", true))
	refuse(t, ada, "forbidden", post, enforced+"/publish", object{})
	succeed(t, root, 201, post, enforced+"/publish", object{})
	refuse(t, ada, "forbidden", post, early+"/publish", object{})
	refuse(t, ada, "forbidden", put, draft(ada)+"/changes", file("policy.yml", false))
}

func TestTokensWorkOnlyFromTheirNetworks(t *testing.T) {
	control := controltest.Start(t, func(configured *settings.Settings) {
		configured.Proxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("10.0.0.0/8")}
	})
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	tokens := prefix + "/tokens"

	for _, network := range []string{"", "everywhere", "10.0.0.0/33", "::ffff:10.0.0.0/104", "fe80::1%eth0"} {
		refuse(t, root, "invalid_request", post, tokens, object{"name": "x", "networks": []string{network}})
	}

	expiry := time.Now().Add(time.Hour).UTC()
	created := create[generated.TokenCreated](t, root, tokens, object{
		"name": "ci", "networks": []string{"203.0.113.9/24", "::ffff:198.51.100.7", "2001:db8::/32"}, "expiresAt": expiry,
	})

	if networks := *created.Token.Networks; !slices.Equal(networks, []string{"203.0.113.0/24", "198.51.100.7/32", "2001:db8::/32"}) {
		t.Fatalf("networks are %v", networks)
	}

	succeed(t, root, 201, post, prefix+"/grants", grant(created.Token.ID, "token", "admin", workspace.RootScopeID, nil))

	from := func(value string, forwarded string) int {
		request, _ := http.NewRequestWithContext(t.Context(), get, control.URL+"/api/v1"+prefix, nil)
		request.Header.Set("Authorization", "Bearer "+value)

		if forwarded != "" {
			request.Header.Set("X-Forwarded-For", forwarded)
		}

		response, err := http.DefaultClient.Do(request)

		if err != nil {
			t.Fatal(err)
		}

		_ = response.Body.Close()

		return response.StatusCode
	}

	for forwarded, status := range map[string]int{
		"":                           401,
		"203.0.113.77":               200,
		"198.51.100.7":               200,
		"198.51.100.8":               401,
		"2001:db8:1::5":              200,
		"203.0.113.77, 10.1.1.1":     200,
		"203.0.113.77, 192.0.2.1":    401,
		"203.0.113.77, nonsense":     401,
		"203.0.113.77, x, 10.1.1.1":  401,
		"192.0.2.1, 203.0.113.77":    200,
		"[2001:db8:1::5]:443":        401,
		"203.0.113.77, 10.1.1.1, 10": 401,
	} {
		if got := from(created.Value, forwarded); got != status {
			t.Errorf("forwarded for %q: %d, want %d", forwarded, got, status)
		}
	}

	refused := read[generated.AuditPage](t, root, prefix+"/audit?action=credential.rejected").Items

	if len(refused) == 0 || *refused[0].Code != "address_refused" || *refused[0].Actor.ID != created.Token.ID {
		t.Fatalf("unexpected records %+v", refused)
	}

	const located = `SELECT count(*) FROM audits WHERE action = 'credential.rejected' AND details->>'address' = '198.51.100.8'`

	if count(t, control, located) != 1 {
		t.Error("the refused address was not recorded")
	}

	// A limited token hands on its limits.
	child := func(body object) (int, generated.TokenCreated) {
		caller := control.Bearer(created.Value)
		response := forward(t, caller, "203.0.113.77", post, tokens, body)

		return response.status, response.token
	}

	if status, token := child(object{"name": "a"}); status != 201 || len(*token.Token.Networks) != 3 ||
		token.Token.ExpiresAt == nil || token.Token.ExpiresAt.After(expiry.Add(time.Second)) {
		t.Fatalf("%d %+v", status, token.Token)
	}

	for _, body := range []object{
		{"name": "b", "networks": []string{"203.0.0.0/8"}},
		{"name": "b", "networks": []string{"203.0.113.0/24", "0.0.0.0/0"}},
		{"name": "b", "expiresAt": expiry.Add(time.Hour)},
	} {
		if status, _ := child(body); status != 403 {
			t.Errorf("%v gave %d", body, status)
		}
	}

	if status, _ := child(object{"name": "c", "networks": []string{"203.0.113.64/26"}}); status != 201 {
		t.Errorf("a narrower network gave %d", status)
	}
}

func TestForwardedAddressesNeedATrustedProxy(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	_, prefix := controltest.Tenant(t, root, "main")
	created := create[generated.TokenCreated](t, root, prefix+"/tokens",
		object{"name": "ci", "networks": []string{"203.0.113.0/24"}})

	if response := forward(t, control.Bearer(created.Value), "203.0.113.77", get, "/me", nil); response.status != 401 {
		t.Fatalf("a caller chose its own address: %d", response.status)
	}

	local := create[generated.TokenCreated](t, root, prefix+"/tokens",
		object{"name": "local", "networks": []string{"127.0.0.1"}})

	if response := forward(t, control.Bearer(local.Value), "203.0.113.77", get, "/me", nil); response.status != 200 {
		t.Fatalf("the header changed the address: %d", response.status)
	}
}

func TestSignInLimitsHoldAcrossServersWithoutLockingOwnersOut(t *testing.T) {
	proxied := func(configured *settings.Settings) {
		configured.Proxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
	}
	control := controltest.Start(t, proxied)
	control.Setup(t)

	owner := open(t, control)
	owner.enter(t, "root@example.com")

	replica := controltest.Join(t, control, proxied)
	wrong := object{"email": "root@example.com", "password": "wrong"}
	right := object{"email": "root@example.com", "password": password}

	for index := range 10 {
		target := []*controltest.Control{control, replica}[index%2]

		if response := forward(t, target.Anonymous(), "192.0.2.1", post, "/sessions", wrong); response.status != 401 {
			t.Fatalf("guess %d gave %d", index, response.status)
		}
	}

	for _, target := range []*controltest.Control{control, replica} {
		response := forward(t, target.Anonymous(), "192.0.2.1", post, "/sessions", right)
		seconds, err := strconv.Atoi(response.header.Get("Retry-After"))

		if response.status != 429 || err != nil || seconds < 1 || seconds > 900 {
			t.Fatalf("%d after %q", response.status, response.header.Get("Retry-After"))
		}
	}

	// Somebody else at another address is not affected.
	if response := forward(t, control.Anonymous(), "192.0.2.2", post, "/sessions", right); response.status != 201 {
		t.Fatalf("another address gave %d", response.status)
	}

	// Many addresses use up what strangers may try. The browser that signed in before still gets in.
	for index := range 100 {
		forward(t, control.Anonymous(), "198.51.100."+strconv.Itoa(index), post, "/sessions",
			object{"email": "root@example.com", "password": "wrong"})
	}

	if response := forward(t, control.Anonymous(), "203.0.113.1", post, "/sessions", right); response.status != 429 {
		t.Fatalf("a new address gave %d after 100 guesses", response.status)
	}

	if response := owner.enter(t, "root@example.com"); response.Status != 201 {
		t.Fatalf("the owner was locked out: %d %s", response.Status, response.Body)
	}

	// Addresses of one IPv6 subscriber count as one.
	for index := range 10 {
		forward(t, control.Anonymous(), "2001:db8::"+strconv.Itoa(index+1), post, "/sessions",
			object{"email": "nobody@example.com", "password": "wrong"})
	}

	response := forward(t, control.Anonymous(), "2001:db8::ffff", post, "/sessions",
		object{"email": "nobody@example.com", "password": "wrong"})

	if response.status != 429 {
		t.Fatalf("a neighbouring address gave %d", response.status)
	}
}

func TestExpensiveRequestsAreLimitedPerCaller(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	replica := controltest.Join(t, control, func(configured *settings.Settings) {
		configured.Origin, _ = url.Parse(control.URL)
	})
	other := control.Enter(t, "root@example.com")
	_, prefix := controltest.Tenant(t, root, "main")
	ada, _ := addMember(t, control, root, prefix, "ada")
	body := object{"currentPassword": password, "newPassword": "short"}

	twin := *other
	twin.URL = replica.URL

	for index := range 120 {
		caller := []*controltest.Caller{root, &twin}[index%2]

		refuse(t, caller, "invalid_request", put, "/me/password", body)
	}

	refuse(t, root, "rate_limited", put, "/me/password", body)
	refuse(t, &twin, "rate_limited", put, "/me/password", body)
	refuse(t, ada, "invalid_request", put, "/me/password", body)
	succeed(t, root, 200, get, "/me", nil)
	execute(t, control, "UPDATE usage_windows SET ends_at = now()")
	refuse(t, root, "invalid_request", put, "/me/password", body)
}

func TestTrustedProxySettingsAreChecked(t *testing.T) {
	values := map[string]string{"RUNTIME_TRUSTED_PROXIES": "0.0.0.0/0"}

	if _, err := settings.Load(func(name string) string { return values[name] }); err == nil ||
		!strings.Contains(err.Error(), "RUNTIME_TRUSTED_PROXIES") {
		t.Fatalf("every address may be a proxy: %v", err)
	}

	values["RUNTIME_TRUSTED_PROXIES"] = ""

	if loaded, _ := settings.Load(func(name string) string { return values[name] }); len(loaded.Proxies) != 0 {
		t.Fatal("a proxy is trusted by default")
	}
}

type forwarded struct {
	status int

	header http.Header

	token generated.TokenCreated
}

// forward sends a request as a proxy would.
func forward(
	t *testing.T,
	caller *controltest.Caller,
	address string,
	method string,
	path string,
	body any,
) forwarded {
	t.Helper()

	proxied := *caller
	proxied.Header = http.Header{"X-Forwarded-For": {address}}

	response := proxied.Send(t, method, path, body)
	result := forwarded{status: response.Status, header: response.Header}

	if response.Status == 201 && strings.HasSuffix(path, "/tokens") {
		result.token = decode[generated.TokenCreated](t, response.Body)
	}

	return result
}
