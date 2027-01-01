package fleet_test

import (
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/credential"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// TestWholeControlPlane publishes, releases, and deploys through the real server with a real secret.
func TestWholeControlPlane(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	application := controltest.Expect[generated.Scope](t, root, 201, http.MethodPost, prefix+"/scopes",
		object{"parentId": workspace.RootScopeID, "kind": "application", "slug": "app", "name": "App"})
	environment := controltest.Expect[generated.Environment](t, root, 201, http.MethodPost, prefix+"/environments",
		object{"slug": "live", "name": "Live"})
	target := prefix + "/applications/" + application.ID.String() + "/targets/" + environment.ID.String()
	controltest.Expect[generated.Target](t, root, 200, http.MethodPut, target, object{"replicas": 1, "provider": "docker"})
	created := controltest.Expect[generated.EnrolmentCreated](t, root, 201, http.MethodPost, prefix+"/enrolments", object{"name": "one"})

	value, digest := credential.Generate(credential.PrefixAgent)
	status, content := transmit(t, http.MethodPost, control.URL+protocol.PathEnrol,
		protocol.Enrolment{Token: created.Token, Credential: hex.EncodeToString(digest)}, http.Header{})
	var identity protocol.Identity
	if err := json.Unmarshal(content, &identity); err != nil || status != 201 {
		t.Fatalf("enrol: %d %s", status, content)
	}
	header := http.Header{"Authorization": {"Bearer " + value}, protocol.HeaderVersion: {strconv.Itoa(protocol.Version)}}
	report := protocol.Report{Sequence: 1, Capacity: release.Resources{MemoryBytes: 1 << 30}, Providers: docker()}
	if status, content := transmit(t, http.MethodPost, control.URL+protocol.PathReports, report, header); status != 200 {
		t.Fatalf("report: %d %s", status, content)
	}

	secret := controltest.Expect[generated.Secret](t, root, 201, http.MethodPost, prefix+"/secrets",
		object{"scopeId": application.ID, "name": "token", "value": secretValue})
	draft := controltest.Expect[generated.Draft](t, root, 201, http.MethodPost, prefix+"/drafts", object{"title": "Draft"})
	path := prefix + "/drafts/" + draft.ID.String()
	for _, change := range []object{
		{"scopeId": application.ID, "kind": "file", "path": "a.txt", "file": object{"text": "${token}", "template": true}},
		{"scopeId": application.ID, "kind": "variable", "path": "token", "variable": object{"secret": object{"id": secret.ID}}},
		{"scopeId": application.ID, "kind": "workload", "path": "workload", "workload": object{"image": "app:1"}},
	} {
		controltest.Expect[any](t, root, 200, http.MethodPut, path+"/changes", change)
	}
	controltest.Expect[any](t, root, 201, http.MethodPost, path+"/publish", object{})
	built := root.Send(t, http.MethodPost, prefix+"/releases", object{"applicationId": application.ID, "environmentId": environment.ID})
	if built.Status != 201 {
		t.Fatalf("release: %d %s", built.Status, built.Body)
	}
	var made generated.Release
	if err := json.Unmarshal(built.Body, &made); err != nil {
		t.Fatal(err)
	}
	deployment := controltest.Expect[generated.Deployment](t, root, 201, http.MethodPost, prefix+"/deployments", object{"releaseId": made.ID})

	status, content = transmit(t, http.MethodPost, control.URL+protocol.PathClaims, protocol.Claim{WaitSeconds: 5}, header)
	var operation protocol.Operation
	if err := json.Unmarshal(content, &operation); err != nil || status != 200 {
		t.Fatalf("claim: %d %s", status, content)
	}
	if operation.Release.Secrets["token"] != secretValue {
		t.Fatal("the agent did not receive the secret")
	}
	blob := protocol.PathBlobs + "/" + operation.Release.Manifest.Files[0].Digest
	if status, content := transmit(t, http.MethodGet, control.URL+blob, nil, header); status != 200 || string(content) != "${token}" {
		t.Fatalf("blob: %d %s", status, content)
	}
	result := protocol.Result{Attempt: 1, Placement: 1, Status: protocol.StatusSucceeded, Instance: &protocol.Instance{
		ID: operation.InstanceID, State: protocol.StateRunning, Ready: true, ReleaseID: operation.Release.ID,
	}}
	if status, content := transmit(t, http.MethodPost, control.URL+protocol.PathOperations+"/"+operation.ID+"/results", result, header); status != 204 {
		t.Fatalf("result: %d %s", status, content)
	}
	found := controltest.Expect[generated.Deployment](t, root, 200, http.MethodGet, prefix+"/deployments/"+deployment.ID.String(), nil)
	if found.State != generated.DeploymentStateSucceeded {
		t.Fatalf("the deployment is %s", found.State)
	}
	time.Sleep(50 * time.Millisecond)
	for _, value := range []string{value, created.Token, secretValue} {
		if strings.Contains(control.Logs.String(), value) {
			t.Fatal("a credential or secret was logged")
		}
	}
}
