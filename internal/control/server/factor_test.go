package server_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fxamacker/cbor/v2"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/identity"
	"github.com/vontask/runtime/internal/control/settings"
)

// totp works out a code independently of the server, some steps away from now.
func totp(t *testing.T, secret string, steps int64) string {
	t.Helper()

	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)

	if err != nil {
		t.Fatal(err)
	}

	mac := hmac.New(sha1.New, key)
	_ = binary.Write(mac, binary.BigEndian, time.Now().Unix()/30+steps)
	sum := mac.Sum(nil)

	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[sum[19]&15:])&0x7fffffff)%1_000_000)
}

// protect adds an authenticator app and returns its key and the recovery codes.
func (browser *browser) protect(t *testing.T) (string, []string) {
	t.Helper()

	setup := expect[generated.SecondFactorSetup](t, browser, 201, post, "/me/second-factors",
		object{"kind": "totp", "name": "Phone"})
	path := "/me/second-factors/" + setup.ID.String() + "/confirm"

	browser.refuse(t, "code_rejected", post, path, object{"code": totp(t, *setup.Secret, 40)})

	// The step before the current one leaves the current code for the test.
	codes := expect[generated.RecoveryCodes](t, browser, 200, post, path, object{"code": totp(t, *setup.Secret, -1)})

	return *setup.Secret, codes.Codes
}

// challenged gives the password and expects to be asked for more.
func challenged(t *testing.T, control *controltest.Control, email string) *browser {
	t.Helper()

	person := open(t, control)

	if response := person.enter(t, email); response.Status != 202 {
		t.Fatalf("the password alone gave %d: %s", response.Status, response.Body)
	}

	person.refuse(t, "unauthenticated", get, "/me", nil)

	return person
}

func TestAuthenticatorCodesWorkOnce(t *testing.T) {
	control := controltest.Start(t)
	control.Setup(t)

	person, elsewhere := open(t, control), open(t, control)

	person.enter(t, "root@example.com")
	elsewhere.enter(t, "root@example.com")

	secret, codes := person.protect(t)

	if len(codes) != 10 {
		t.Fatalf("%d recovery codes", len(codes))
	}

	// Whoever was already signed in elsewhere never proved the new factor.
	elsewhere.refuse(t, "unauthenticated", get, "/me", nil)
	expect[any](t, person, 200, get, "/me", nil)

	first, second := challenged(t, control, "root@example.com"), challenged(t, control, "root@example.com")
	code := object{"code": totp(t, secret, 0)}

	var group sync.WaitGroup

	statuses := make([]int, 2)

	for index, candidate := range []*browser{first, second} {
		group.Go(func() {
			statuses[index] = candidate.send(t, post, "/sessions/challenge", code).Status
		})
	}

	group.Wait()

	if statuses[0]+statuses[1] != 201+401 {
		t.Fatalf("one code used twice at once gave %v", statuses)
	}

	replay := challenged(t, control, "root@example.com")

	replay.refuse(t, "code_rejected", post, "/sessions/challenge", code)
	replay.refuse(t, "code_rejected", post, "/sessions/challenge", object{"code": totp(t, secret, -1)})
	expect[any](t, replay, 201, post, "/sessions/challenge", object{"code": totp(t, secret, 1)})
	expect[any](t, replay, 200, get, "/me", nil)

	// The challenge is over, so its cookie opens nothing more.
	replay.refuse(t, "challenge_expired", post, "/sessions/challenge", object{"recoveryCode": codes[0]})
}

func TestChallengesEnd(t *testing.T) {
	control := controltest.Start(t)
	control.Setup(t)

	owner := open(t, control)
	owner.enter(t, "root@example.com")

	secret, codes := owner.protect(t)
	person := challenged(t, control, "root@example.com")
	offered := expect[generated.SignInChallenge](t, person, 200, get, "/sessions/challenge", nil)

	if len(offered.Methods) != 1 || offered.Methods[0] != generated.FactorTOTP || !offered.RecoveryCodes {
		t.Fatalf("unexpected challenge %+v", offered)
	}

	for range 5 {
		person.refuse(t, "code_rejected", post, "/sessions/challenge", object{"code": totp(t, secret, 50)})
	}

	person.refuse(t, "challenge_expired", post, "/sessions/challenge", object{"code": totp(t, secret, 0)})
	person.refuse(t, "challenge_expired", get, "/sessions/challenge", nil)

	late := challenged(t, control, "root@example.com")

	execute(t, control, "UPDATE sign_in_challenges SET expires_at = now()")
	late.refuse(t, "challenge_expired", post, "/sessions/challenge", object{"recoveryCode": codes[0]})
	open(t, control).refuse(t, "challenge_expired", post, "/sessions/challenge", object{"recoveryCode": codes[0]})

	// Guesses count across challenges. The owner still gets in with a recovery code and from a known browser.
	for range 5 {
		guess := challenged(t, control, "root@example.com")
		guess.send(t, post, "/sessions/challenge", object{"code": totp(t, secret, 50)})
	}

	limited := challenged(t, control, "root@example.com")
	limited.refuse(t, "rate_limited", post, "/sessions/challenge", object{"code": totp(t, secret, 0)})
	expect[any](t, limited, 201, post, "/sessions/challenge", object{"recoveryCode": strings.ToLower(codes[1])})

	if response := owner.enter(t, "root@example.com"); response.Status != 202 {
		t.Fatalf("%d %s", response.Status, response.Body)
	}

	expect[any](t, owner, 201, post, "/sessions/challenge", object{"code": totp(t, secret, 0)})
}

func TestRecoveryCodesWorkOnce(t *testing.T) {
	control := controltest.Start(t)
	control.Setup(t)

	owner := open(t, control)
	owner.enter(t, "root@example.com")

	_, codes := owner.protect(t)
	person := challenged(t, control, "root@example.com")

	expect[any](t, person, 201, post, "/sessions/challenge", object{"recoveryCode": codes[0]})
	challenged(t, control, "root@example.com").
		refuse(t, "code_rejected", post, "/sessions/challenge", object{"recoveryCode": codes[0]})

	if left := expect[generated.AccountSecurity](t, person, 200, get, "/me/security", nil).RecoveryCodes; left != 9 {
		t.Fatalf("%d codes are left", left)
	}

	replaced := expect[generated.RecoveryCodes](t, person, 201, post, "/me/recovery-codes", nil).Codes

	challenged(t, control, "root@example.com").
		refuse(t, "code_rejected", post, "/sessions/challenge", object{"recoveryCode": codes[1]})
	expect[any](t, challenged(t, control, "root@example.com"), 201, post, "/sessions/challenge",
		object{"recoveryCode": replaced[0]})
}

func TestProtectionCannotBeWeakenedQuietly(t *testing.T) {
	provider := provide(t)
	control := connect(t, provider)
	root := control.Setup(t)
	registered, _ := register(t, root, provider, true)
	workspace, prefix := controltest.Tenant(t, root, "main")
	owner := open(t, control)

	owner.enter(t, "root@example.com")

	if landed := owner.follow(t, "/me/identities", registered.ID); landed != "/-/account" {
		t.Fatalf("landed at %s", landed)
	}

	secret, _ := owner.protect(t)

	// The provider's word is one factor. It does not replace the second.
	through := open(t, control)

	if landed := through.arrive(t, registered.ID); landed != "/sign-in" {
		t.Fatalf("landed at %s", landed)
	}

	through.refuse(t, "unauthenticated", get, "/me", nil)
	expect[any](t, through, 201, post, "/sessions/challenge", object{"code": totp(t, secret, 0)})
	expect[any](t, through, 200, get, "/me", nil)

	factor := expect[generated.AccountSecurity](t, owner, 200, get, "/me/security", nil).SecondFactors[0]
	path := "/me/second-factors/" + factor.ID.String()

	created := expect[generated.TokenCreated](t, owner, 201, post, prefix+"/tokens", object{"name": "ci"})
	expect[any](t, owner, 201, post, prefix+"/grants",
		grant(created.Token.ID, "token", "admin", workspace.RootScopeID, nil))
	refuse(t, control.Bearer(created.Value), "forbidden", remove, path, nil)
	refuse(t, control.Bearer(created.Value), "forbidden", post, "/me/recovery-codes", nil)

	execute(t, control, "UPDATE sessions SET created_at = now() - interval '16 minutes'")
	owner.refuse(t, "fresh_sign_in_required", remove, path, nil)
	owner.refuse(t, "fresh_sign_in_required", post, "/me/recovery-codes", nil)
	owner.refuse(t, "fresh_sign_in_required", post, "/me/second-factors", object{"kind": "totp", "name": "Other"})

	// Changing the password keeps the factor.
	change := object{"currentPassword": password, "newPassword": password + "!"}
	expect[any](t, owner, 204, put, "/me/password", change)

	response := open(t, control).send(t, post, "/sessions", object{"email": "root@example.com", "password": password + "!"})

	if response.Status != 202 {
		t.Fatalf("the new password alone gave %d", response.Status)
	}

	execute(t, control, "UPDATE sessions SET created_at = now()")
	expect[any](t, owner, 204, remove, path, nil)

	if count(t, control, "SELECT count(*) FROM recovery_codes") != 0 {
		t.Fatal("recovery codes outlived the last factor")
	}

	owner.refuse(t, "no_second_factor", post, "/me/recovery-codes", nil)
}

func TestResetCodesRecoverAnAccount(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	_, prefix := controltest.Tenant(t, root, "main")
	_, id := addMember(t, control, root, prefix, "ada")
	path := "/users/" + id.String() + "/reset"
	ada := open(t, control)

	ada.enter(t, "ada@example.com")
	ada.protect(t)

	kept := create[generated.AccountReset](t, root, path, object{"clearSecondFactors": false})
	latest := create[generated.AccountReset](t, root, path, object{"clearSecondFactors": false})
	body := object{"code": kept.Code, "password": "a replacement password"}
	anonymous := control.Anonymous()

	refuse(t, anonymous, "code_rejected", post, "/account-resets/complete", body)
	expect[any](t, ada, 200, get, "/me", nil)

	body["code"] = latest.Code

	succeed(t, anonymous, 204, post, "/account-resets/complete", body)
	refuse(t, anonymous, "code_rejected", post, "/account-resets/complete", body)
	ada.refuse(t, "unauthenticated", get, "/me", nil)

	// The second factor stays unless the code was issued to clear it.
	entry := object{"email": "ada@example.com", "password": "a replacement password"}

	if response := ada.send(t, post, "/sessions", entry); response.Status != 202 {
		t.Fatalf("status %d", response.Status)
	}

	// Somebody with access to the server needs no account at all.
	issued, err := identity.ResetAccount(t.Context(), control.Pool, "Ada@example.com", true)

	if err != nil {
		t.Fatal(err)
	}

	control.Seeds().Add(issued.Code)
	succeed(t, anonymous, 204, post, "/account-resets/complete", object{"code": issued.Code, "password": password})
	control.Enter(t, "ada@example.com")

	expired := create[generated.AccountReset](t, root, path, object{"clearSecondFactors": true})

	execute(t, control, "UPDATE account_resets SET expires_at = now()")
	refuse(t, anonymous, "code_rejected", post, "/account-resets/complete",
		object{"code": expired.Code, "password": password})

	const audited = "SELECT count(*) FROM audits WHERE action = $1 AND outcome = 'succeeded' AND resource_id = $2"

	// Every reset is recorded once in the installation and once in the workspace.
	if issues, uses := count(t, control, audited, "account.reset_issued", id),
		count(t, control, audited, "account.recovered", id); issues != 8 || uses != 4 {
		t.Fatalf("%d issues and %d uses were recorded", issues, uses)
	}

	if len(read[generated.AuditPage](t, root, prefix+"/audit?action=account.reset_issued").Items) != 4 {
		t.Fatal("the workspace cannot see the resets")
	}

	if _, err := identity.ResetAccount(t.Context(), control.Pool, "nobody@example.com", false); err == nil {
		t.Fatal("an unknown account was reset")
	}
}

// passkey is a virtual authenticator that holds one credential.
type passkey struct {
	key *ecdsa.PrivateKey

	id []byte

	origin string

	uses uint32
}

func (passkey *passkey) data(flags byte) []byte {
	host, _ := url.Parse(passkey.origin)
	digest := sha256.Sum256([]byte(host.Hostname()))

	return binary.BigEndian.AppendUint32(append(digest[:], flags), passkey.uses)
}

func encode(content []byte) string {
	return base64.RawURLEncoding.EncodeToString(content)
}

func (passkey *passkey) client(kind string, options map[string]any) []byte {
	content, _ := json.Marshal(object{
		"type": kind, "challenge": options["challenge"], "origin": passkey.origin, "crossOrigin": false,
	})

	return content
}

func (passkey *passkey) create(t *testing.T, options map[string]any) object {
	t.Helper()

	public, err := passkey.key.PublicKey.ECDH()

	if err != nil {
		t.Fatal(err)
	}

	point := public.Bytes()
	key, _ := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: point[1:33], -3: point[33:]})
	data := append(passkey.data(0x45), make([]byte, 16)...)
	data = binary.BigEndian.AppendUint16(data, uint16(len(passkey.id)))
	data = append(append(data, passkey.id...), key...)
	attestation, _ := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": data})

	return object{"id": encode(passkey.id), "rawId": encode(passkey.id), "type": "public-key", "response": object{
		"clientDataJSON": encode(passkey.client("webauthn.create", options)), "attestationObject": encode(attestation),
	}}
}

func (passkey *passkey) get(t *testing.T, options map[string]any) object {
	t.Helper()

	passkey.uses++

	client, data := passkey.client("webauthn.get", options), passkey.data(0x05)
	digest := sha256.Sum256(client)
	signed := sha256.Sum256(append(append([]byte{}, data...), digest[:]...))
	signature, err := ecdsa.SignASN1(rand.Reader, passkey.key, signed[:])

	if err != nil {
		t.Fatal(err)
	}

	return object{"id": encode(passkey.id), "rawId": encode(passkey.id), "type": "public-key", "response": object{
		"clientDataJSON": encode(client), "authenticatorData": encode(data), "signature": encode(signature),
	}}
}

// local gives the control plane a host name, which passkeys need.
func local(t *testing.T) (*controltest.Control, *browser) {
	t.Helper()

	var origin string

	control := controltest.Start(t, func(configured *settings.Settings) {
		origin = "http://localhost:" + configured.Origin.Port()
		configured.Origin, _ = url.Parse(origin)
	})
	person := open(t, control)
	person.origin = origin

	expect[any](t, person, 201, post, "/setup", object{
		"token": controltest.SetupToken, "email": "root@example.com", "name": "Root", "password": password,
	})

	return control, person
}

func TestPasskeysAnswerOneChallenge(t *testing.T) {
	control, person := local(t)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)

	if err != nil {
		t.Fatal(err)
	}

	device := &passkey{key: key, id: []byte("credential-of-the-tests"), origin: person.origin}
	begin := object{"kind": "passkey", "name": "Key"}
	setup := expect[generated.SecondFactorSetup](t, person, 201, post, "/me/second-factors", begin)
	path := "/me/second-factors/" + setup.ID.String() + "/confirm"

	stranger := &passkey{key: key, id: device.id, origin: "https://evil.example"}
	person.refuse(t, "code_rejected", post, path, object{"passkey": stranger.create(t, *setup.Passkey)})

	created := device.create(t, *setup.Passkey)

	if codes := expect[generated.RecoveryCodes](t, person, 200, post, path, object{"passkey": created}); len(codes.Codes) != 10 {
		t.Fatal("the first factor gave no recovery codes")
	}

	person.refuse(t, "not_found", post, path, object{"passkey": created})

	ask := func() (*browser, map[string]any) {
		next := open(t, control)
		next.origin = person.origin
		owed := next.enter(t, "root@example.com")

		var challenge generated.SignInChallenge

		if err := json.Unmarshal(owed.Body, &challenge); err != nil || owed.Status != 202 || challenge.Passkey == nil {
			t.Fatalf("no passkey challenge: %d %s", owed.Status, owed.Body)
		}

		return next, *challenge.Passkey
	}

	first, options := ask()
	assertion := device.get(t, options)
	second, _ := ask()

	second.refuse(t, "code_rejected", post, "/sessions/challenge", object{"passkey": assertion})
	expect[any](t, first, 201, post, "/sessions/challenge", object{"passkey": assertion})
	expect[any](t, first, 200, get, "/me", nil)

	// A wrong answer uses up the ceremony, so the browser has to ask for another.
	third, options := ask()
	third.refuse(t, "code_rejected", post, "/sessions/challenge", object{"passkey": stranger.get(t, options)})
	third.refuse(t, "code_rejected", post, "/sessions/challenge", object{"passkey": device.get(t, options)})

	renewed := expect[generated.SignInChallenge](t, third, 200, get, "/sessions/challenge", nil)

	expect[any](t, third, 201, post, "/sessions/challenge", object{"passkey": device.get(t, *renewed.Passkey)})

	// A copy of the key lags behind the counter of the original.
	fourth, options := ask()
	device.uses = 0

	fourth.refuse(t, "code_rejected", post, "/sessions/challenge", object{"passkey": device.get(t, options)})
}

func TestPasskeysNeedAHostName(t *testing.T) {
	control := controltest.Start(t)
	control.Setup(t)

	person := open(t, control)
	person.enter(t, "root@example.com")

	if expect[generated.AccountSecurity](t, person, 200, get, "/me/security", nil).PasskeysAvailable {
		t.Fatal("passkeys are offered at an IP address")
	}

	person.refuse(t, "passkeys_unavailable", post, "/me/second-factors", object{"kind": "passkey", "name": "Key"})
}
