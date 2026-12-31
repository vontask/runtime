package governance_test

import (
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
)

// announced returns how many events of the type name the resource at a path.
func (f *fixture) announced(t *testing.T, kind string, path string) int {
	t.Helper()

	return f.count(
		t, "SELECT count(*) FROM events WHERE type = $1 AND resource_id = $2", kind, path[strings.LastIndex(path, "/")+1:],
	)
}

func TestProposalsAnnounceThatApprovalIsNeeded(t *testing.T) {
	f := newFixture(t)

	free := f.submit(t, f.ada, file(f.app, "free.txt", "a"))

	if f.announced(t, "proposal.approval_required", free) != 0 {
		t.Error("a proposal that needs no approval was announced")
	}

	f.policy(t, "publication", f.left, asks(1))

	covered := f.submit(t, f.ada, file(f.app, "covered.txt", "a"))
	outside := f.submit(t, f.ada, file(f.far, "outside.txt", "a"))

	if f.announced(t, "proposal.approval_required", covered) != 1 {
		t.Error("a proposal that needs approval was not announced")
	}

	if f.announced(t, "proposal.approval_required", outside) != 0 {
		t.Error("a proposal outside the policy was announced")
	}

	f.policy(t, "administration", f.base, asks(1))

	change := f.request(t, f.root, object{"action": "scope.move", "resourceId": f.app, "parentId": f.right})

	if f.announced(t, "proposal.approval_required", change) != 1 {
		t.Error("an administrative change that needs approval was not announced")
	}
}

func TestExternalReviewerFollowsEveryRule(t *testing.T) {
	f := newFixture(t)

	f.policy(t, "publication", f.left, asks(1))

	proposal := f.submit(t, f.ada, file(f.app, "a.txt", "one"))
	own := f.token(t, f.ada, "developer")
	external := f.token(t, f.ben, "developer")
	stale := digests(read(t, external, proposal).Readiness)

	refuse(t, own, "approval_not_counted", post, proposal+"/approve", stale)

	// Everything the policy covers is part of the impact, so another publication ends the approval.
	approve(t, external, proposal)
	f.execute(t, "DELETE FROM events")

	publisher := f.submit(t, f.cat, file(f.app, "b.txt", "two"))
	approve(t, f.ben, publisher)
	expect[any](t, f.root, 200, post, publisher+"/publish", object{})

	if f.announced(t, "proposal.approvals_changed", proposal) != 1 {
		t.Error("nobody was told that the approval may have ended")
	}

	if f.announced(t, "proposal.approvals_changed", publisher) != 0 {
		t.Error("the published proposal was announced as waiting")
	}

	tighter := f.policy(t, "publication", f.app, asks(2))

	if f.announced(t, "proposal.approvals_changed", proposal) != 2 {
		t.Error("nobody was told that a policy changed")
	}

	if f.count(t, "SELECT count(*) FROM policies WHERE id = $1", tighter.ID) != 1 {
		t.Fatal("the policy is missing")
	}

	refuse(t, f.root, "approval_required", post, proposal+"/publish", object{})
	expect[any](t, f.root, 204, remove, f.prefix+"/tokens/"+external.id.String(), nil)

	response := external.Send(t, get, proposal, nil)

	if response.Status != http.StatusUnauthorized {
		t.Errorf("a revoked token got %d", response.Status)
	}
}

func TestWaitingDeploymentsHearThatApprovalsChanged(t *testing.T) {
	f := newFixture(t)

	f.agent(t)
	f.policy(t, "deployment", f.left, asks(1))

	deployment := f.deploy(t, f.root)

	if f.announced(t, "deployment.held", deployment) != 1 {
		t.Error("nobody was told that the deployment waits")
	}

	f.policy(t, "deployment", f.app, asks(1))

	if f.announced(t, "deployment.approvals_changed", deployment) != 0 {
		t.Error("a deployment without approvals was announced")
	}

	f.allow(t, f.ben, deployment)
	expect[any](t, f.root, 204, remove, f.prefix+"/grants/"+f.ben.grant.String(), nil)

	if f.announced(t, "deployment.approvals_changed", deployment) != 1 {
		t.Error("nobody was told that the reviewer lost access")
	}

	refuse(t, f.root, "approval_required", post, deployment+"/start", nil)
}

func TestWebhookAnswerNeverApproves(t *testing.T) {
	var answered atomic.Int32

	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"decision":"approve","approved":true,"action":"approved"}`))

		answered.Add(1)
	}))

	t.Cleanup(target.Close)

	roots := x509.NewCertPool()

	roots.AddCert(target.Certificate())

	f := buildFixture(t, func(configured *settings.Settings) {
		configured.Networks = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
		configured.Roots = roots
	})

	f.agent(t)
	f.policy(t, "deployment", f.left, asks(1))

	expect[any](t, f.root, 201, post, f.prefix+"/webhooks", object{
		"name": "approver", "url": target.URL, "types": []string{"deployment.held"},
	})

	deployment := f.deploy(t, f.root)

	for deadline := time.Now().Add(20 * time.Second); f.delivered(t) == 0; time.Sleep(25 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the endpoint was not told")
		}
	}

	if answered.Load() != 1 || state(t, f.root, deployment) != "awaiting_approval" {
		t.Error("the answer of an endpoint changed the deployment")
	}

	if f.count(t, "SELECT count(*) FROM decisions") != 0 {
		t.Error("the answer of an endpoint was recorded as a decision")
	}

	approval := expect[generated.DeploymentApproval](t, f.root, 200, get, deployment+"/approval", nil)

	if approval.Readiness.Ready {
		t.Error("the deployment counts as approved")
	}
}

func (f *fixture) delivered(t *testing.T) int {
	t.Helper()

	return f.count(t, "SELECT count(*) FROM webhook_deliveries WHERE state = 'delivered'")
}
