package webhooks_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/databasetest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
)

type object = map[string]any

var loopback = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}

const testPollInterval = 50 * time.Millisecond

// letter is a request as an endpoint received it.
type letter struct {
	generated.WebhookMessage

	header http.Header

	content []byte
}

// receiver is an endpoint that keeps every request and answers with whatever the test chose.
type receiver struct {
	*httptest.Server

	mutex sync.Mutex

	status int

	accepted, refused []letter
}

func listen(t *testing.T) *receiver {
	t.Helper()

	receiver := &receiver{status: http.StatusOK}

	receiver.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received := letter{header: r.Header}
		received.content, _ = io.ReadAll(r.Body)

		if err := json.Unmarshal(received.content, &received.WebhookMessage); err != nil {
			t.Errorf("the message is not JSON: %v", err)
		}

		receiver.mutex.Lock()

		defer receiver.mutex.Unlock()

		if receiver.status == http.StatusOK {
			receiver.accepted = append(receiver.accepted, received)
		} else {
			receiver.refused = append(receiver.refused, received)
		}

		w.WriteHeader(receiver.status)
	}))

	receiver.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, slog.LevelError)

	t.Cleanup(receiver.Close)

	return receiver
}

func (receiver *receiver) answer(status int) {
	receiver.mutex.Lock()

	defer receiver.mutex.Unlock()

	receiver.status = status
}

func (receiver *receiver) letters() []letter {
	receiver.mutex.Lock()

	defer receiver.mutex.Unlock()

	return slices.Clone(receiver.accepted)
}

func (receiver *receiver) refusals() int {
	receiver.mutex.Lock()

	defer receiver.mutex.Unlock()

	return len(receiver.refused)
}

// drafts returns how often each draft was announced, and the order of their first announcements.
func (receiver *receiver) drafts() (map[string]int, []string) {
	seen := map[string]int{}

	var order []string

	for _, item := range receiver.letters() {
		if item.Type != "draft.created" {
			continue
		}

		id := item.ResourceID.String()

		if seen[id]++; seen[id] == 1 {
			order = append(order, id)
		}
	}

	return seen, order
}

type estate struct {
	control *controltest.Control

	root *controltest.Caller

	prefix string

	path string
}

func trusting(receivers ...*receiver) func(*settings.Settings) {
	pool := x509.NewCertPool()

	for _, item := range receivers {
		pool.AddCert(item.Certificate())
	}

	return func(configured *settings.Settings) {
		configured.Networks = loopback
		configured.Roots = pool
		configured.WebhooksPollInterval = testPollInterval
	}
}

func open(t *testing.T, receivers ...*receiver) *estate {
	t.Helper()

	control := controltest.Start(t, trusting(receivers...))
	root := control.Setup(t)
	_, prefix := controltest.Tenant(t, root, "main")

	return &estate{control: control, root: root, prefix: prefix, path: prefix + "/webhooks"}
}

// settle waits until no transaction that is still running can hold back an event that was committed. Until
// then a webhook that starts can receive that event too.
func (estate *estate) settle(t *testing.T) {
	t.Helper()

	eventually(t, "earlier events to settle", func() bool {
		return estate.count(t, `
			SELECT count(*) FROM events WHERE transaction >= `+database.Settled) == 0
	})
}

func (estate *estate) create(t *testing.T, name string, target *receiver, types ...string) generated.WebhookSecret {
	t.Helper()

	body := object{"name": name, "url": target.URL + "/token-in-path"}

	if len(types) > 0 {
		body["types"] = types
	}

	return controltest.Expect[generated.WebhookSecret](t, estate.root, 201, "POST", estate.path, body)
}

func (estate *estate) get(t *testing.T, webhook generated.Webhook) generated.Webhook {
	t.Helper()

	return controltest.Expect[generated.Webhook](
		t, estate.root, 200, "GET", estate.path+"/"+webhook.ID.String(), nil,
	)
}

func (estate *estate) draft(t *testing.T, title string) string {
	t.Helper()

	return controltest.Expect[generated.Draft](
		t, estate.root, 201, "POST", estate.prefix+"/drafts", object{"title": title},
	).ID.String()
}

func (estate *estate) execute(t *testing.T, statement string, arguments ...any) {
	t.Helper()

	if _, err := estate.control.Pool.Exec(t.Context(), statement, arguments...); err != nil {
		t.Fatal(err)
	}
}

func (estate *estate) count(t *testing.T, query string, arguments ...any) int {
	t.Helper()

	var number int

	if err := estate.control.Pool.QueryRow(t.Context(), query, arguments...).Scan(&number); err != nil {
		t.Fatal(err)
	}

	return number
}

func eventually(t *testing.T, what string, done func() bool) {
	t.Helper()

	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		if done() {
			return
		}
	}

	t.Fatal("timed out waiting for " + what)
}

// verify checks a letter the way a receiver would, without the code that signed it.
func verify(received letter, secret string) bool {
	key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, "whsec_"))

	if err != nil {
		return false
	}

	digest := hmac.New(sha256.New, key)

	fmt.Fprintf(digest, "%s.%s.%s", received.header.Get("webhook-id"), received.header.Get("webhook-timestamp"),
		received.content)

	return slices.Contains(
		strings.Fields(received.header.Get("webhook-signature")),
		"v1,"+base64.StdEncoding.EncodeToString(digest.Sum(nil)),
	)
}

func TestMessagesAreSignedAndNameWhatChanged(t *testing.T) {
	target := listen(t)
	estate := open(t, target)

	estate.settle(t)

	created := estate.create(t, "all", target)
	draft := estate.draft(t, "canary title that only the API returns")

	eventually(t, "the message about the draft", func() bool {
		seen, _ := target.drafts()

		return seen[draft] == 1
	})

	letters := target.letters()

	if letters[0].Type != "webhook.created" {
		t.Errorf("the first message was %s, not the webhook's own creation", letters[0].Type)
	}

	for _, received := range letters {
		seconds, err := strconv.ParseInt(received.header.Get("webhook-timestamp"), 10, 64)

		if err != nil || time.Since(time.Unix(seconds, 0)).Abs() > time.Minute {
			t.Errorf("the timestamp %q is not now", received.header.Get("webhook-timestamp"))
		}

		if !verify(received, created.Secret) || received.header.Get("webhook-id") != received.ID {
			t.Errorf("the signature of %s does not verify", received.content)
		}

		if strings.Contains(string(received.content), "canary title") {
			t.Errorf("the message holds content: %s", received.content)
		}

		if received.Type == "draft.created" && (received.State == nil || *received.State != "open") {
			t.Errorf("got the state %v, want open", received.State)
		}
	}

	if found := estate.get(t, created.Webhook); found.DeliveredAt == nil || found.Code != nil {
		t.Errorf("got %+v after a delivery", found)
	}
}

func TestReceiverRecoversWithoutLossAcrossReplicas(t *testing.T) {
	target := listen(t)
	estate := open(t, target)
	second := controltest.Join(t, estate.control, trusting(target))

	target.answer(http.StatusServiceUnavailable)

	created := controltest.Expect[generated.WebhookSecret](t, estate.root, 201, "POST", estate.path, object{
		"name": "drafts", "url": target.URL + "/token-in-path", "types": []string{"draft.*"}, "enabled": false,
	})

	var wanted []string

	for number := range 12 {
		wanted = append(wanted, estate.draft(t, fmt.Sprint("Draft ", number)))
	}

	estate.execute(t, "UPDATE webhooks SET enabled = true, next_at = now() WHERE id = $1", created.Webhook.ID)

	eventually(t, "a recorded failure", func() bool {
		// The delay between attempts is tested on its own.
		estate.execute(t, "UPDATE webhooks SET next_at = now() WHERE leased_until IS NULL")
		estate.execute(t, "UPDATE webhook_deliveries SET next_at = now()")

		return estate.count(t, "SELECT count(*) FROM audits WHERE action = 'webhook.failed'") >= 1
	})

	found := estate.get(t, created.Webhook)

	if found.State != generated.WebhookStateFailing || found.Status == nil || *found.Status != 503 ||
		found.PendingDeliveries != 12 {
		t.Errorf("got %+v while the endpoint is down", found)
	}

	target.answer(http.StatusOK)
	estate.execute(t, "UPDATE webhooks SET next_at = now()")

	eventually(t, "every message", func() bool {
		seen, _ := target.drafts()

		return len(seen) == len(wanted)
	})

	seen, order := target.drafts()

	for id, times := range seen {
		if times != 1 {
			t.Errorf("draft %s was announced %d times", id, times)
		}
	}

	slices.Sort(order)
	slices.Sort(wanted)

	if !slices.Equal(order, wanted) {
		t.Errorf("got the drafts %v, want %v", order, wanted)
	}

	eventually(t, "a recorded recovery", func() bool {
		return estate.count(t, "SELECT count(*) FROM audits WHERE action = 'webhook.recovered'") == 1 &&
			estate.get(t, created.Webhook).State == generated.WebhookStateCurrent
	})

	if strings.Contains(estate.control.Logs.String()+second.Logs.String(), "token-in-path") {
		t.Error("the log holds the path of the endpoint")
	}
}

func TestMessagesArriveInOrderOverTwoReplicas(t *testing.T) {
	target := listen(t)
	estate := open(t, target)

	controltest.Join(t, estate.control, trusting(target))
	estate.create(t, "drafts", target, "draft.*")

	var wanted []string

	for number := range 20 {
		wanted = append(wanted, estate.draft(t, fmt.Sprint("Draft ", number)))
	}

	eventually(t, "every message", func() bool {
		seen, _ := target.drafts()

		return len(seen) == len(wanted)
	})

	if _, order := target.drafts(); !slices.Equal(order, wanted) {
		t.Errorf("got the order %v, want %v", order, wanted)
	}
}

func TestOnlyChangesOfThisDatabaseHoldBackMessages(t *testing.T) {
	target := listen(t)
	estate := open(t, target)
	other := databasetest.Open(t)

	created := controltest.Expect[generated.WebhookSecret](t, estate.root, 201, "POST", estate.path, object{
		"name": "drafts", "url": target.URL + "/token-in-path", "types": []string{"draft.*"}, "enabled": false,
	})

	begin := func(pool *pgxpool.Pool) pgx.Tx {
		tx, err := pool.Begin(t.Context())

		if err == nil {
			_, err = tx.Exec(t.Context(), "SELECT pg_current_xact_id()")
		}

		if err != nil {
			t.Fatal(err)
		}

		return tx
	}

	foreign := begin(other)

	defer func() { _ = foreign.Rollback(t.Context()) }()

	first := estate.draft(t, "First")

	own := begin(estate.control.Pool)

	defer func() { _ = own.Rollback(t.Context()) }()

	second := estate.draft(t, "Second")
	estate.execute(t, "UPDATE webhooks SET enabled = true, next_at = now() WHERE id = $1", created.Webhook.ID)

	eventually(t, "the earlier message beside another database's transaction", func() bool {
		seen, _ := target.drafts()

		return seen[first] == 1
	})

	if seen, _ := target.drafts(); len(seen) != 1 || seen[second] != 0 {
		t.Fatal("a message was sent while an older change could still commit")
	}

	if err := own.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}

	eventually(t, "the message that was held back", func() bool {
		seen, _ := target.drafts()

		return len(seen) == 2 && seen[second] == 1
	})
}

func TestSlowReceiverDoesNotDelayOthers(t *testing.T) {
	slow, target := listen(t), listen(t)
	release := make(chan struct{})
	entered := make(chan struct{}, 8)

	slow.Config.Handler = http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		// The server notices a caller that gave up only after it has read the body.
		_, _ = io.Copy(io.Discard, r.Body)

		entered <- struct{}{}

		select {
		case <-release:
		case <-r.Context().Done():
		}
	})

	estate := open(t, slow, target)
	stuck := estate.create(t, "slow", slow)

	defer close(release)

	select {
	case <-entered:
	case <-time.After(20 * time.Second):
		t.Fatal("the slow endpoint was never called")
	}

	began := time.Now()

	estate.create(t, "fast", target)

	draft := estate.draft(t, "Quick")

	eventually(t, "the fast endpoint", func() bool {
		seen, _ := target.drafts()

		return seen[draft] == 1
	})

	if waited := time.Since(began); waited > 10*time.Second {
		t.Errorf("the fast endpoint waited %s for the slow one", waited)
	}

	eventually(t, "the timeout", func() bool {
		found := estate.get(t, stuck.Webhook)

		return found.Code != nil && *found.Code == "timed_out" && found.Status == nil
	})
}

func TestRotationOverlaps(t *testing.T) {
	target := listen(t)
	estate := open(t, target)
	created := estate.create(t, "drafts", target, "draft.*")
	path := estate.path + "/" + created.Webhook.ID.String() + "/secret"

	next := func() letter {
		t.Helper()

		draft := estate.draft(t, "Next")

		eventually(t, "the next message", func() bool {
			seen, _ := target.drafts()

			return seen[draft] == 1
		})

		letters := target.letters()

		return letters[len(letters)-1]
	}

	rotated := controltest.Expect[generated.WebhookSecret](
		t, estate.root, 200, "POST", path, object{"overlapMinutes": 60},
	)

	if rotated.Secret == created.Secret || rotated.Webhook.PreviousSecretExpiresAt == nil {
		t.Fatalf("got %+v after a rotation", rotated.Webhook)
	}

	if received := next(); !verify(received, created.Secret) || !verify(received, rotated.Secret) {
		t.Error("a message in the overlap must verify with both secrets")
	}

	controltest.Refuse(t, estate.root, "rotation_pending", "POST", path, object{})

	last := controltest.Expect[generated.WebhookSecret](
		t, estate.root, 200, "POST", path, object{"overlapMinutes": 0},
	)
	received := next()

	if !verify(received, last.Secret) || verify(received, created.Secret) || verify(received, rotated.Secret) {
		t.Error("only the newest secret may sign after a rotation without an overlap")
	}

	if number := estate.count(t, "SELECT count(*) FROM audits WHERE action = 'webhook.secret_rotated' AND outcome = 'succeeded'"); number != 2 {
		t.Errorf("%d rotations were audited, want 2", number)
	}
}

func TestSustainedFailureDisables(t *testing.T) {
	target := listen(t)
	estate := open(t, target)
	created := estate.create(t, "drafts", target, "draft.*")
	item := estate.path + "/" + created.Webhook.ID.String()

	target.answer(http.StatusGone)

	first := estate.draft(t, "Lost")

	eventually(t, "the first failure", func() bool {
		return estate.get(t, created.Webhook).State == generated.WebhookStateFailing
	})

	estate.execute(t, "UPDATE webhooks SET failing_since = now() - interval '73 hours', next_at = now()")
	estate.execute(t, "UPDATE webhook_deliveries SET expires_at = now() - interval '1 hour', next_at = now()")

	eventually(t, "the suspension", func() bool {
		return estate.get(t, created.Webhook).State == generated.WebhookStateSuspended
	})

	if estate.count(t, "SELECT count(*) FROM audits WHERE action = 'webhook.disabled'") != 1 {
		t.Error("the suspension was not audited")
	}

	history := controltest.Expect[generated.WebhookDeliveryPage](
		t, estate.root, 200, "GET", item+"/deliveries?state=failed", nil,
	)

	if len(history.Items) != 1 || history.Items[0].Message.ResourceID.String() != first ||
		*history.Items[0].Status != http.StatusGone {
		t.Fatalf("got the failed deliveries %+v", history.Items)
	}

	refused := target.refusals()
	retry := item + "/deliveries/" + history.Items[0].ID.String() + "/retry"

	estate.draft(t, "Unheard")
	controltest.Refuse(t, estate.root, "webhook_disabled", "POST", retry, nil)
	target.answer(http.StatusOK)
	estate.settle(t)

	resumed := controltest.Expect[generated.Webhook](t, estate.root, 200, "PATCH", item, object{"enabled": true})

	if !resumed.Enabled || resumed.SuspendedAt != nil || resumed.FailingSince != nil {
		t.Errorf("got %+v after enabling", resumed)
	}

	controltest.Expect[any](t, estate.root, 204, "POST", retry, nil)

	later := estate.draft(t, "Heard")

	eventually(t, "the messages after enabling", func() bool {
		seen, _ := target.drafts()

		return seen[first] == 1 && seen[later] == 1
	})

	if seen, _ := target.drafts(); len(seen) != 2 {
		t.Errorf("got %d drafts, but events while disabled must stay unsent", len(seen))
	}

	if target.refusals() != refused {
		t.Error("a disabled webhook was called")
	}
}

func TestWebhookManagement(t *testing.T) {
	target := listen(t)
	estate := open(t, target)
	created := estate.create(t, "first", target)
	item := estate.path + "/" + created.Webhook.ID.String()

	for _, url := range []string{"https://10.0.0.1/", "https://169.254.169.254/latest", "https://[fd00::1]/"} {
		controltest.Refuse(t, estate.root, "address_forbidden", "POST", estate.path, object{"name": "bad", "url": url})
	}

	for _, body := range []object{
		{"name": "bad", "url": "http://example.com/"},
		{"name": "bad", "url": "https://user:pass@example.com/"},
		{"name": "bad", "url": "https://example.com/?token=a"},
		{"name": "bad", "url": target.URL, "types": []string{"everything"}},
		{"name": "\u0007", "url": target.URL},
	} {
		controltest.Refuse(t, estate.root, "invalid_request", "POST", estate.path, body)
	}

	controltest.Refuse(t, estate.root, "webhook_exists", "POST", estate.path, object{"name": "First", "url": target.URL})

	for number := range 9 {
		body := object{"name": fmt.Sprint("more ", number), "url": target.URL, "enabled": false}

		controltest.Expect[any](t, estate.root, 201, "POST", estate.path, body)
	}

	controltest.Refuse(
		t, estate.root, "too_many_webhooks", "POST", estate.path, object{"name": "last", "url": target.URL},
	)

	member := controltest.Expect[generated.Member](t, estate.root, 201, "POST", estate.prefix+"/members", object{
		"email": "ada@example.com", "name": "Ada", "password": controltest.Password,
	})
	workspace := controltest.Expect[generated.Workspace](t, estate.root, 200, "GET", estate.prefix, nil)

	controltest.Expect[any](t, estate.root, 201, "POST", estate.prefix+"/grants", object{
		"subjectId": member.UserID, "subjectKind": "user", "role": "auditor", "scopeId": workspace.RootScopeID,
	})

	auditor := estate.control.Enter(t, "ada@example.com")

	controltest.Expect[any](t, auditor, 200, "GET", item, nil)
	controltest.Refuse(t, auditor, "forbidden", "PATCH", item, object{"enabled": false})
	controltest.Refuse(t, auditor, "forbidden", "POST", item+"/secret", object{})
	controltest.Refuse(t, auditor, "forbidden", "DELETE", item, nil)
	controltest.Expect[any](t, estate.root, 204, "DELETE", item, nil)
	controltest.Refuse(t, estate.root, "not_found", "GET", item, nil)

	if number := estate.count(t, "SELECT count(*) FROM webhook_secrets WHERE webhook_id = $1", created.Webhook.ID); number != 0 {
		t.Error("the secrets outlived the webhook")
	}
}

func TestPoliciesGovernWebhooks(t *testing.T) {
	target := listen(t)
	estate := open(t, target)
	created := estate.create(t, "drafts", target, "draft.*")
	item := estate.path + "/" + created.Webhook.ID.String()
	workspace := controltest.Expect[generated.Workspace](t, estate.root, 200, "GET", estate.prefix, nil)

	controltest.Expect[any](t, estate.root, 201, "POST", estate.prefix+"/policies", object{
		"kind": "administration", "scopeId": workspace.RootScopeID,
		"settings": object{"mandatory": false, "approvals": 1, "separateAuthors": true, "separatePublisher": false},
	})

	controltest.Refuse(t, estate.root, "approval_required", "PATCH", item, object{"enabled": false})
	controltest.Refuse(t, estate.root, "approval_required", "DELETE", item, nil)

	// A name and a new secret change nothing about what leaves Runtime.
	controltest.Expect[any](t, estate.root, 200, "PATCH", item, object{"name": "renamed"})
	controltest.Expect[any](t, estate.root, 200, "POST", item+"/secret", object{"overlapMinutes": 0})

	member := controltest.Expect[generated.Member](t, estate.root, 201, "POST", estate.prefix+"/members", object{
		"email": "ben@example.com", "name": "Ben", "password": controltest.Password,
	})

	// Only a proposal may change access while the policy exists, so the reviewer is granted directly.
	estate.execute(t, `INSERT INTO grants (id, workspace_id, user_id, role, scope_id)
		SELECT gen_random_uuid(), $1, $2, 'admin', $3`, workspace.ID, member.UserID, workspace.RootScopeID)

	proposal := controltest.Expect[generated.Proposal](t, estate.root, 201, "POST", estate.prefix+"/proposals", object{
		"reason": "Pause", "change": object{
			"action": "webhook.update", "resourceId": created.Webhook.ID, "webhook": object{"enabled": false},
		},
	})
	path := estate.prefix + "/proposals/" + proposal.ID.String()
	reviewer := estate.control.Enter(t, "ben@example.com")
	seen := controltest.Expect[generated.Proposal](t, reviewer, 200, "GET", path, nil)

	controltest.Expect[any](t, reviewer, 200, "POST", path+"/approve", object{
		"content": seen.Readiness.Content, "impact": seen.Readiness.Impact,
	})
	controltest.Expect[any](t, estate.root, 200, "POST", path+"/publish", object{})

	if found := estate.get(t, created.Webhook); found.Enabled || found.State != generated.WebhookStateDisabled {
		t.Errorf("got %+v after an approved change", found)
	}
}
