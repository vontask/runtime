package governance_test

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/credential"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// agent calls the agent API of the running control plane.
type agent struct {
	url    string
	header http.Header
}

func (f *fixture) agent(t *testing.T) *agent {
	t.Helper()

	created := expect[generated.EnrolmentCreated](t, f.root, 201, post, f.prefix+"/enrolments", object{"name": "one"})
	value, digest := credential.Generate(credential.PrefixAgent)
	caller := &agent{url: f.control.URL, header: http.Header{protocol.HeaderVersion: {strconv.Itoa(protocol.Version)}}}
	enrolment := protocol.Enrolment{Token: created.Token, Credential: hex.EncodeToString(digest)}

	var identity protocol.Identity

	if status := caller.send(t, protocol.PathEnrol, enrolment, &identity); status != 201 {
		t.Fatalf("enrol: %d", status)
	}

	caller.header.Set("Authorization", "Bearer "+value)

	report := protocol.Report{
		Sequence: 1, Capacity: release.Resources{MemoryBytes: 1 << 30},
		Providers: []protocol.Provider{{Name: "docker", Available: true, Capabilities: []protocol.Capability{
			protocol.CapabilityFiles, protocol.CapabilityLifecycle, protocol.CapabilityReadiness,
			protocol.CapabilityResources, protocol.CapabilityPorts,
		}}},
	}

	if status := caller.send(t, protocol.PathReports, report, nil); status != 200 {
		t.Fatalf("report: %d", status)
	}

	return caller
}

func (agent *agent) send(t *testing.T, path string, body any, result any) int {
	t.Helper()

	encoded, err := json.Marshal(body)

	if err != nil {
		t.Fatal(err)
	}

	request, err := http.NewRequestWithContext(t.Context(), post, agent.url+path, bytes.NewReader(encoded))

	if err != nil {
		t.Fatal(err)
	}

	request.Header = agent.header.Clone()
	request.Header.Set("Content-Type", "application/json")

	response, err := http.DefaultClient.Do(request)

	if err != nil {
		t.Fatal(err)
	}

	defer response.Body.Close()

	content, err := io.ReadAll(response.Body)

	if err != nil {
		t.Fatal(err)
	}

	if result != nil && len(content) > 0 {
		if err := json.Unmarshal(content, result); err != nil {
			t.Fatalf("%s: %d %s", path, response.StatusCode, content)
		}
	}

	return response.StatusCode
}

func (agent *agent) claim(t *testing.T) bool {
	t.Helper()

	return agent.send(t, protocol.PathClaims, protocol.Claim{WaitSeconds: 0}, nil) == 200
}

// open waits until the background loop has queued the deployment's operation, so that a claim exercises the recheck.
func (f *fixture) open(t *testing.T, deployment string) {
	t.Helper()

	id := deployment[strings.LastIndex(deployment, "/")+1:]

	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if f.count(t, "SELECT count(*) FROM operations WHERE deployment_id = $1 AND state = 'queued'", id) != 0 {
			return
		}
	}

	t.Fatal("no operation was queued")
}

func (f *fixture) target() string {
	return f.prefix + "/applications/" + f.app.String() + "/targets/" + f.production.String()
}

// deploy publishes, releases, and requests a rollout to production, returning the deployment's path.
func (f *fixture) deploy(t *testing.T, author *person) string {
	t.Helper()

	f.publish(t, f.root, file(f.app, "a.txt", uuid.NewString()),
		object{"scopeId": f.left, "kind": "workload", "path": "workload", "workload": object{"image": "app:1"}})
	expect[any](t, f.root, 200, put, f.target(), object{"replicas": 1, "provider": "docker"})
	built := expect[generated.Release](t, f.root, 201, post, f.prefix+"/releases",
		object{"applicationId": f.app, "environmentId": f.production})
	created := expect[generated.Deployment](t, author, 201, post, f.prefix+"/deployments", object{"releaseId": built.ID})

	return f.prefix + "/deployments/" + created.ID.String()
}

func (f *fixture) allow(t *testing.T, reviewer *person, deployment string) {
	t.Helper()

	found := expect[generated.DeploymentApproval](t, reviewer, 200, get, deployment+"/approval", nil)
	expect[any](t, reviewer, 200, post, deployment+"/approve", digests(&found.Readiness))
}

func state(t *testing.T, caller *person, deployment string) string {
	t.Helper()

	return string(expect[generated.Deployment](t, caller, 200, get, deployment, nil).State)
}

func TestDeploymentWithoutPoliciesStartsAtOnce(t *testing.T) {
	f := newFixture(t)
	agent := f.agent(t)
	deployment := f.deploy(t, f.root)

	if found := state(t, f.root, deployment); found == "awaiting_approval" {
		t.Fatal("the deployment waited")
	}

	f.open(t, deployment)

	if !agent.claim(t) {
		t.Fatal("no work was issued")
	}

	if f.count(t, "SELECT count(*) FROM audits WHERE action = 'deployment.started' AND policies = '[]'") != 1 {
		t.Fatal("the deployment was not audited")
	}
}

func TestDeploymentApproval(t *testing.T) {
	f := newFixture(t)
	agent := f.agent(t)

	// Publication approval never approves a rollout, and a policy elsewhere does not either.
	f.policy(t, "deployment", f.left, asks(1), only(f.production))
	deployment := f.deploy(t, f.root)

	if state(t, f.root, deployment) != "awaiting_approval" || agent.claim(t) {
		t.Fatal("an unapproved deployment started")
	}

	refuse(t, f.root, "approval_required", post, deployment+"/start", nil)
	approval := expect[generated.DeploymentApproval](t, f.root, 200, get, deployment+"/approval", nil)
	refuse(t, f.root, "approval_not_counted", post, deployment+"/approve", digests(&approval.Readiness))
	refuse(t, f.token(t, f.root, "admin"), "approval_not_counted", post, deployment+"/approve", digests(&approval.Readiness))
	refuse(t, f.ben, "proposal_changed", post, deployment+"/approve", object{"content": "x", "impact": "x"})
	f.allow(t, f.ben, deployment)

	if state(t, f.root, deployment) != "awaiting_approval" {
		t.Fatal("approving started the deployment")
	}

	refuse(t, f.ben, "forbidden", post, deployment+"/start", nil)
	expect[any](t, f.root, 202, post, deployment+"/start", nil)
	f.open(t, deployment)

	if !agent.claim(t) {
		t.Fatal("no work was issued")
	}

	refuse(t, f.ben, "deployment_started", post, deployment+"/approve", digests(&approval.Readiness))

	if f.count(t, "SELECT count(*) FROM audits WHERE action = 'deployment.started' AND jsonb_array_length(policies) = 1") != 1 {
		t.Fatal("the audit record does not name the policy")
	}

	// Another deployment of the same release needs its own approval.
	again := f.deploy(t, f.root)

	if state(t, f.root, again) != "awaiting_approval" {
		t.Fatal("an earlier approval carried over")
	}
}

func TestDeploymentApprovalIsRecheckedAtClaim(t *testing.T) {
	changes := map[string]func(t *testing.T, f *fixture){
		"reviewer permission": func(t *testing.T, f *fixture) {
			expect[any](t, f.root, 204, remove, f.prefix+"/grants/"+f.ben.grant.String(), nil)
		},
		"policy tightening": func(t *testing.T, f *fixture) {
			f.policy(t, "deployment", f.app, asks(2))
		},
	}

	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.policy(t, "deployment", f.base, asks(1))
			agent := f.agent(t)
			deployment := f.deploy(t, f.root)
			f.allow(t, f.ben, deployment)
			expect[any](t, f.root, 202, post, deployment+"/start", nil)
			f.open(t, deployment)
			change(t, f)

			if agent.claim(t) || state(t, f.root, deployment) != "awaiting_approval" {
				t.Fatal("an agent received work without a valid approval")
			}

			f.allow(t, f.ada, deployment)
			f.allow(t, f.cat, deployment)
			expect[any](t, f.root, 202, post, deployment+"/start", nil)
			f.open(t, deployment)

			if !agent.claim(t) {
				t.Fatal("the deployment did not continue")
			}
		})
	}
}

func TestDeploymentSettingsAreBound(t *testing.T) {
	f := newFixture(t)
	f.policy(t, "deployment", f.base, asks(1))
	deployment := f.deploy(t, f.root)
	f.allow(t, f.ben, deployment)

	expect[any](t, f.root, 200, put, f.target(), object{"replicas": 1, "provider": "docker", "maxUnavailable": 2})
	refuse(t, f.root, "deployment_outdated", post, deployment+"/start", nil)
}

func TestDeploymentRejection(t *testing.T) {
	f := newFixture(t)
	f.policy(t, "deployment", f.base, asks(1))
	deployment := f.deploy(t, f.root)
	viewer := f.member(t, "eve", "viewer", f.base, nil)

	refuse(t, viewer, "forbidden", post, deployment+"/reject", object{"comment": "No"})
	expect[any](t, f.ben, 200, post, deployment+"/reject", object{"comment": "Not today"})

	if state(t, f.root, deployment) != "cancelled" {
		t.Fatal("the deployment was not cancelled")
	}

	refuse(t, f.root, "deployment_started", post, deployment+"/start", nil)
}

func TestDeploymentOverride(t *testing.T) {
	f := newFixture(t)
	policy := f.policy(t, "deployment", f.base, asks(1))
	agent := f.agent(t)
	deployment := f.deploy(t, f.root)
	body := object{"reason": "The site is down", "requirements": []object{{"policyId": policy.ID, "version": 1}}}
	operator := f.member(t, "olga", "operator", f.base, nil)

	refuse(t, operator, "forbidden", post, deployment+"/override", body)
	refuse(t, f.root, "requirements_changed", post, deployment+"/override",
		object{"reason": "Hurry", "requirements": []object{{"policyId": policy.ID, "version": 2}}})
	expect[any](t, f.root, 200, post, deployment+"/override", body)
	f.open(t, deployment)

	if f.count(t, "SELECT count(*) FROM events WHERE type = 'attention.raised'") != 1 {
		t.Fatal("the override was not announced")
	}

	// It names one policy version, so a new version holds the deployment before the agent receives anything.
	expect[any](t, f.root, 200, put, f.prefix+"/policies/"+policy.ID.String(), object{"version": 1, "settings": asks(2)})

	if agent.claim(t) {
		t.Fatal("the override outlived the policy version it named")
	}

	body["requirements"] = []object{{"policyId": policy.ID, "version": 2}}
	expect[any](t, f.root, 200, post, deployment+"/override", body)
	f.open(t, deployment)

	if !agent.claim(t) {
		t.Fatal("the override did not reach the claim")
	}

	if state(t, f.root, f.deploy(t, f.root)) != "awaiting_approval" {
		t.Fatal("the override covered another deployment")
	}
}

func TestDeploymentRefusesUnreadablePolicy(t *testing.T) {
	f := newFixture(t)
	agent := f.agent(t)
	f.open(t, f.deploy(t, f.root))
	built := expect[generated.ReleasePage](t, f.root, 200, get, f.prefix+"/releases", nil).Items[0]

	f.execute(t, "ALTER TABLE policies RENAME TO lost")

	refuse(t, f.root, "policy_unavailable", post, f.prefix+"/deployments", object{"releaseId": built.ID})

	if agent.claim(t) {
		t.Fatal("an agent received work that could not be judged")
	}
}
