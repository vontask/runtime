package server_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// insecure is for the test's own browser only. The server verifies the provider's certificate.
func insecure() *tls.Config {
	return &tls.Config{InsecureSkipVerify: true}
}

func TestProviderSignInProvisionsOnlyVerifiedPeople(t *testing.T) {
	provider := provide(t)
	control := connect(t, provider)
	root := control.Setup(t)
	registered, path := register(t, root, provider, false)
	person := open(t, control)

	if !registered.ClientSecretSet || registered.CallbackURL != control.URL+"/api/v1/sign-ins/callback" {
		t.Fatalf("unexpected provider %+v", registered)
	}

	if landed := person.arrive(t, registered.ID); landed != "/sign-in?error=account_not_linked" {
		t.Fatalf("a provider that may not create accounts led to %s", landed)
	}

	succeed(t, root, 200, patch, path, object{"provision": true})
	provider.set(func() { provider.person["email_verified"] = false })

	if landed := person.arrive(t, registered.ID); landed != "/sign-in?error=email_unverified" {
		t.Fatalf("an unverified address led to %s", landed)
	}

	provider.set(func() { provider.person["email_verified"] = true })

	if landed := person.arrive(t, registered.ID); landed != "/sign-in" {
		t.Fatalf("landed at %s", landed)
	}

	principal := expect[generated.Principal](t, person, 200, get, "/me", nil)

	if principal.User.Email != "ada@example.com" || principal.User.Administrator || len(principal.Workspaces) != 0 {
		t.Fatalf("unexpected account: %s, %+v", describe(principal), principal.User)
	}

	// A changed address at the provider still means the same person.
	provider.set(func() { provider.person["email"] = "ada.lovelace@example.com" })

	again := open(t, control)
	again.arrive(t, registered.ID)

	if second := expect[generated.Principal](t, again, 200, get, "/me", nil); second.ID != principal.ID {
		t.Fatal("the same subject became another account")
	}

	ended := expect[generated.SessionEnded](t, again, 200, remove, "/sessions/current", nil)

	if !strings.HasPrefix(ended.SignOutURL, provider.URL+"/logout?") || !strings.Contains(ended.SignOutURL, clientID) {
		t.Fatalf("unexpected sign-out address %s", ended.SignOutURL)
	}

	again.refuse(t, "unauthenticated", get, "/me", nil)
	succeed(t, root, 200, patch, path, object{"enabled": false})
	person.refuse(t, "unauthenticated", get, "/me", nil)
	person.refuse(t, "not_found", post, "/sign-ins", object{"providerId": registered.ID})

	if options := read[generated.SignInMethods](t, control.Anonymous(), "/sign-in-methods"); len(options.Providers) != 0 {
		t.Fatal("a disabled provider is still offered")
	}
}

func TestAnEmailAddressNeverLinksAnAccount(t *testing.T) {
	provider := provide(t)
	control := connect(t, provider)
	root := control.Setup(t)
	registered, _ := register(t, root, provider, true)
	person := open(t, control)

	provider.set(func() { provider.person["email"] = "root@example.com" })

	if landed := person.arrive(t, registered.ID); landed != "/sign-in?error=account_link_required" {
		t.Fatalf("landed at %s", landed)
	}

	person.refuse(t, "unauthenticated", get, "/me", nil)

	if response := person.enter(t, "root@example.com"); response.Status != 201 {
		t.Fatalf("%d %s", response.Status, response.Body)
	}

	if landed := person.follow(t, "/me/identities", registered.ID); landed != "/-/account" {
		t.Fatalf("linking led to %s", landed)
	}

	security := expect[generated.AccountSecurity](t, person, 200, get, "/me/security", nil)

	if len(security.Identities) != 1 || security.Identities[0].ProviderName != "Directory" || !security.Password {
		t.Fatalf("unexpected account %+v", security)
	}

	if landed := person.follow(t, "/me/identities", registered.ID); landed != "/-/account?error=identity_linked" {
		t.Fatalf("linking twice led to %s", landed)
	}

	fresh := open(t, control)

	if landed := fresh.arrive(t, registered.ID); landed != "/sign-in" {
		t.Fatalf("landed at %s", landed)
	}

	if !expect[generated.Principal](t, fresh, 200, get, "/me", nil).User.Administrator {
		t.Fatal("the linked identity opened another account")
	}

	identity := "/me/identities/" + security.Identities[0].ID.String()

	execute(t, control, "UPDATE users SET password_hash = NULL")
	person.refuse(t, "last_sign_in_method", remove, identity, nil)
	person.refuse(t, "no_password", put, "/me/password", object{"currentPassword": "x", "newPassword": "a long password"})
	execute(t, control, "UPDATE users SET password_hash = 'x'")
	execute(t, control, "UPDATE sessions SET created_at = now() - interval '16 minutes' WHERE provider_id IS NULL")
	person.refuse(t, "fresh_sign_in_required", remove, identity, nil)
	person.refuse(t, "fresh_sign_in_required", post, "/me/identities", object{"providerId": registered.ID})
	expect[any](t, fresh, 204, remove, identity, nil)
}

func TestForgedAnswersAreRefused(t *testing.T) {
	provider := provide(t)
	control := connect(t, provider)
	registered, _ := register(t, control.Setup(t), provider, true)

	for name, alter := range map[string]func(object){
		"another nonce":        func(claims object) { claims["nonce"] = "other" },
		"no nonce":             func(claims object) { delete(claims, "nonce") },
		"another audience":     func(claims object) { claims["aud"] = "other" },
		"another issuer":       func(claims object) { claims["iss"] = "https://other.example.com" },
		"another party":        func(claims object) { claims["azp"] = "other" },
		"several audiences":    func(claims object) { claims["aud"] = []string{clientID, "other"} },
		"expired":              func(claims object) { claims["exp"] = 1 },
		"another access token": func(claims object) { claims["at_hash"] = "AAAAAAAAAAAAAAAAAAAAAA" },
		"no subject":           func(claims object) { delete(claims, "sub") },
	} {
		t.Run(name, func(t *testing.T) {
			provider.set(func() { provider.alter = alter })

			person := open(t, control)

			if landed := person.arrive(t, registered.ID); landed != "/sign-in?error=provider_rejected" {
				t.Fatalf("landed at %s", landed)
			}

			person.refuse(t, "unauthenticated", get, "/me", nil)
		})
	}

	provider.set(func() { provider.alter = nil })

	if count(t, control, "SELECT count(*) FROM users") != 1 {
		t.Fatal("a refused answer created an account")
	}

	const refusals = "SELECT count(*) FROM audits WHERE action = 'session.created' AND outcome = 'denied'"

	if count(t, control, refusals) == 0 {
		t.Fatal("refused sign-ins were not recorded")
	}

	// The token names a published key, but somebody else signed it.
	impostor, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)

	if err != nil {
		t.Fatal(err)
	}

	provider.set(func() { provider.impostor = impostor })

	if landed := open(t, control).arrive(t, registered.ID); landed != "/sign-in?error=provider_rejected" {
		t.Fatalf("a forged signature landed at %s", landed)
	}

	provider.set(func() { provider.impostor = nil })

	if landed := open(t, control).arrive(t, registered.ID); landed != "/sign-in" {
		t.Fatalf("an honest answer landed at %s", landed)
	}
}

func TestASignInFinishesOnceInTheBrowserThatBeganIt(t *testing.T) {
	provider := provide(t)
	control := connect(t, provider)
	registered, _ := register(t, control.Setup(t), provider, true)
	victim, attacker := open(t, control), open(t, control)
	begun := expect[generated.ProviderRedirect](t, attacker, 201, post, "/sign-ins", object{"providerId": registered.ID})

	address, _ := url.Parse(begun.URL)
	query := address.Query()

	if query.Get("code_challenge_method") != "S256" || query.Get("nonce") == "" || query.Get("state") == "" {
		t.Fatalf("the request lacks a protection: %s", begun.URL)
	}

	// Somebody lures the victim to a callback, which would sign them in as the attacker.
	if landed := victim.finish(t, begun.URL); landed != "/sign-in?error=sign_in_expired" {
		t.Fatalf("another browser landed at %s", landed)
	}

	expect[generated.ProviderRedirect](t, victim, 201, post, "/sign-ins", object{"providerId": registered.ID})

	if landed := victim.finish(t, begun.URL); landed != "/sign-in?error=sign_in_expired" {
		t.Fatalf("another browser with a flow of its own landed at %s", landed)
	}

	before := provider.exchanges
	callback := "/api/v1/sign-ins/callback?"
	state := url.Values{"state": {query.Get("state")}, "code": {"x"}}

	// The provider announces that it names itself, so an answer that does not is refused before the code is used.
	if landed := attacker.visit(t, control.URL+callback+state.Encode()); landed.Query().Get("error") != "provider_rejected" {
		t.Fatalf("an answer without an issuer landed at %s", landed)
	}

	if provider.exchanges != before {
		t.Fatal("the code was sent although the answer was refused")
	}

	if landed := attacker.visit(t, control.URL+callback+state.Encode()); landed.Query().Get("error") != "sign_in_expired" {
		t.Fatalf("a used state landed at %s", landed)
	}

	late := expect[generated.ProviderRedirect](t, attacker, 201, post, "/sign-ins", object{"providerId": registered.ID})
	execute(t, control, "UPDATE sign_in_flows SET expires_at = now()")

	if landed := attacker.finish(t, late.URL); landed != "/sign-in?error=sign_in_expired" {
		t.Fatalf("an expired flow landed at %s", landed)
	}
}

func TestSigningKeysMayRotate(t *testing.T) {
	provider := provide(t)
	control := connect(t, provider)
	registered, _ := register(t, control.Setup(t), provider, true)

	for range 3 {
		if landed := open(t, control).arrive(t, registered.ID); landed != "/sign-in" {
			t.Fatalf("landed at %s", landed)
		}

		provider.rotate(t)
	}
}

func TestGroupsGiveAndTakeAccess(t *testing.T) {
	provider := provide(t)
	control := connect(t, provider)
	root := control.Setup(t)
	registered, path := register(t, root, provider, true)
	workspace, prefix := controltest.Tenant(t, root, "main")
	application := addScope(t, root, prefix, workspace.RootScopeID, "application", "app")
	mappings := prefix + "/group-mappings"

	role := create[generated.RoleDefinition](t, root, prefix+"/roles",
		object{"name": "Reader", "permissions": []string{"config.read"}})
	first := create[generated.GroupMapping](t, root, mappings, object{
		"providerId": registered.ID, "group": "operators", "role": "operator", "scopeId": application.ID,
	})
	create[generated.GroupMapping](t, root, mappings, object{
		"providerId": registered.ID, "group": "readers", "role": "custom", "roleId": role.ID,
		"scopeId": workspace.RootScopeID,
	})
	refuse(t, root, "group_mapping_exists", post, mappings, object{
		"providerId": registered.ID, "group": "operators", "role": "operator", "scopeId": application.ID,
	})
	refuse(t, root, "provider_in_use", remove, path, nil)
	refuse(t, root, "role_in_use", remove, prefix+"/roles/"+role.ID.String(), nil)

	// Groups arrive only from the user information endpoint, as with many providers.
	groups := func(names ...string) *browser {
		provider.set(func() {
			provider.person["groups"] = names
			provider.aside = []string{"groups", "email", "email_verified"}
		})

		person := open(t, control)

		if landed := person.arrive(t, registered.ID); landed != "/sign-in" {
			t.Fatalf("landed at %s", landed)
		}

		return person
	}

	held := func(person *browser) []string {
		names := []string{}

		for _, space := range expect[generated.Principal](t, person, 200, get, "/me", nil).Workspaces {
			for _, granted := range space.Grants {
				names = append(names, string(granted.Role))
			}
		}

		slices.Sort(names)

		return names
	}

	person := groups("operators", "readers", "unmapped")

	if roles := held(person); !slices.Equal(roles, []string{"custom", "operator"}) {
		t.Fatalf("roles are %v", roles)
	}

	id := expect[generated.Principal](t, person, 200, get, "/me", nil).ID
	listed := read[generated.GrantPage](t, root, prefix+"/grants?subjectId="+id.String()).Items

	refuse(t, root, "grant_mapped", remove, prefix+"/grants/"+listed[0].ID.String(), nil)

	if roles := held(groups("readers")); !slices.Equal(roles, []string{"custom"}) {
		t.Fatalf("roles are %v after leaving a group", roles)
	}

	succeed(t, root, 201, post, prefix+"/grants", grant(id, "user", "viewer", application.ID, nil))

	if roles := held(groups()); !slices.Equal(roles, []string{"viewer"}) {
		t.Fatalf("a direct grant became %v", roles)
	}

	provider.set(func() {
		provider.person["sub"] = "subject-2"
		provider.person["email"] = "ben@example.com"
	})

	ben := groups("operators")
	benID := expect[generated.Principal](t, ben, 200, get, "/me", nil).ID

	expect[any](t, ben, 200, get, prefix, nil)
	expect[any](t, groups(), 404, get, prefix, nil)
	expect[any](t, ben, 404, get, prefix, nil)

	const membership = "SELECT count(*) FROM members WHERE user_id = $1"

	if count(t, control, membership, benID) != 0 {
		t.Fatal("a membership outlived the last group")
	}

	groups("operators")
	succeed(t, root, 204, remove, mappings+"/"+first.ID.String(), nil)

	if count(t, control, membership, benID) != 0 || count(t, control, membership, id) != 1 {
		t.Fatal("deleting the mapping removed the wrong members")
	}
}

func TestAnOutageLeavesPasswordsWorking(t *testing.T) {
	provider := provide(t)
	control := connect(t, provider)
	root := control.Setup(t)
	registered, _ := register(t, root, provider, true)
	person := open(t, control)

	person.arrive(t, registered.ID)

	begun := expect[generated.ProviderRedirect](t, person, 201, post, "/sign-ins", object{"providerId": registered.ID})
	callback := begun.URL

	provider.set(func() { provider.down = true })
	expect[any](t, person, 200, get, "/me", nil)

	address, _ := url.Parse(callback)
	query := url.Values{"state": {address.Query().Get("state")}, "code": {"x"}, "iss": {provider.URL}}
	landed := person.visit(t, control.URL+"/api/v1/sign-ins/callback?"+query.Encode())

	if code := landed.Query().Get("error"); code != "provider_unavailable" {
		t.Fatalf("landed at %s", landed)
	}

	refuse(t, root, "provider_unavailable", post, "/identity-providers", object{
		"name": "Second", "issuer": provider.URL, "clientId": "x",
	})

	control.Enter(t, "root@example.com")

	// Somebody who only ever used the provider gets in with a reset code.
	id := expect[generated.Principal](t, person, 200, get, "/me", nil).ID
	reset := create[generated.AccountReset](t, root, "/users/"+id.String()+"/reset", object{"clearSecondFactors": false})

	succeed(t, control.Anonymous(), 204, post, "/account-resets/complete", object{"code": reset.Code, "password": password})
	control.Enter(t, "ada@example.com")
	person.refuse(t, "unauthenticated", get, "/me", nil)
}

func TestProvidersNeedARecentInstallationAdministrator(t *testing.T) {
	provider := provide(t)
	control := connect(t, provider)
	root := control.Setup(t)
	_, path := register(t, root, provider, false)
	workspace, prefix := controltest.Tenant(t, root, "main")
	admin, adminID := addMember(t, control, root, prefix, "admin")

	succeed(t, root, 201, post, prefix+"/grants", grant(adminID, "user", "admin", workspace.RootScopeID, nil))

	created := create[generated.TokenCreated](t, root, prefix+"/tokens", object{"name": "ci"})
	succeed(t, root, 201, post, prefix+"/grants", grant(created.Token.ID, "token", "admin", workspace.RootScopeID, nil))

	for _, caller := range []*controltest.Caller{admin, control.Bearer(created.Value)} {
		refuse(t, caller, "forbidden", get, "/identity-providers", nil)
		refuse(t, caller, "forbidden", patch, path, object{"provision": true})
		refuse(t, caller, "forbidden", remove, path, nil)
		refuse(t, caller, "forbidden", get, "/users", nil)
		refuse(t, caller, "forbidden", post, "/users/"+uuid.NewString()+"/reset", object{"clearSecondFactors": true})
	}

	for _, address := range []string{"http://issuer.example.com", "https://a:b@issuer.example.com", "https://issuer.example.com?x"} {
		refuse(t, root, "invalid_request", post, "/identity-providers",
			object{"name": "Plain", "issuer": address, "clientId": "x"})
	}

	if response := root.Send(t, get, "/identity-providers", nil); strings.Contains(string(response.Body), clientSecret) {
		t.Fatal("the client secret was returned")
	}

	execute(t, control, "UPDATE sessions SET created_at = now() - interval '16 minutes'")
	refuse(t, root, "fresh_sign_in_required", patch, path, object{"provision": true})
	succeed(t, root, 200, get, "/identity-providers", nil)
	refuse(t, control.Anonymous(), "not_found", post, "/sign-ins", object{"providerId": uuid.New()})
}
