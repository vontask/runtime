package server_test

import (
	"encoding/base64"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/ledger"
)

// A running server seals what it records, and an export proves it with nothing but the public key.
func TestServerSealsAndExports(t *testing.T) {
	const canary = "canary-51c9-value"

	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")

	secret := create[generated.Secret](t, root, prefix+"/secrets", object{
		"name": "key", "scopeId": workspace.RootScopeID, "value": canary,
	})

	revealed := root.Send(t, post, prefix+"/secrets/"+secret.ID.String()+"/versions/1/reveal", nil)

	if !strings.Contains(string(revealed.Body), canary) {
		t.Fatalf("the secret was not revealed: %d %s", revealed.Status, revealed.Body)
	}

	for deadline := time.Now().Add(20 * time.Second); count(t, control, "SELECT count(*) FROM audit_queue") > 0; {
		if time.Now().After(deadline) {
			t.Fatal("nothing was sealed")
		}

		time.Sleep(50 * time.Millisecond)
	}

	public := read[generated.AuditKey](t, root, "/audit/key").PublicKey
	key, err := ledger.Parse(base64.StdEncoding.EncodeToString(public))

	if err != nil {
		t.Fatal(err)
	}

	for path, action := range map[string]string{prefix + "/audit": "secret.revealed", "/audit": "user.created"} {
		response := root.Send(t, post, path+"/export", nil)
		content := string(response.Body)

		report, err := ledger.Verify(strings.NewReader(content), key, nil)

		if err != nil || !report.Valid || !report.Complete || report.Records == 0 {
			t.Errorf("%s: got %+v, problem %+v, %v", path, report, report.Problem, err)
		}

		if !strings.Contains(content, action) {
			t.Errorf("%s: %s is missing: %s", path, action, content)
		}

		if strings.Contains(content, canary) {
			t.Errorf("%s: the export holds a secret value", path)
		}

		if result := read[generated.AuditVerification](t, root, path+"/verification"); !result.Valid {
			t.Errorf("%s: got %+v", path, result.Problem)
		}
	}

	if count(t, control, "SELECT count(*) FROM audits a WHERE a::text LIKE '%' || $1 || '%'", canary) != 0 {
		t.Error("a record holds a secret value")
	}

	if strings.Contains(control.Logs.String(), canary) {
		t.Error("the log holds a secret value")
	}

	// Less than the minimum could erase an attack before anyone looks.
	for _, days := range []int{0, 29} {
		refuse(t, root, "invalid_request", put, "/audit/retention", object{"days": days})
	}
}

func TestAuditHealthIsPublicWithoutReasons(t *testing.T) {
	control := controltest.Start(t)
	if status, body := health(t, control); status != 204 || body != "" {
		t.Errorf("a healthy server gave %d %q", status, body)
	}

	execute(t, control, "INSERT INTO audit_chains (id, fault, fault_sequence) VALUES (gen_random_uuid(), 'x', 1)")

	if status, body := health(t, control); status != 503 || body != "" {
		t.Errorf("a broken chain gave %d %q", status, body)
	}

	refuse(t, control.Anonymous(), "unauthenticated", get, "/audit/health", nil)
}

func health(t *testing.T, control *controltest.Control) (int, string) {
	t.Helper()

	response, err := http.Get(control.URL + "/healthz/audit")

	if err != nil {
		t.Fatal(err)
	}

	defer func() {
		_ = response.Body.Close()
	}()

	content, err := io.ReadAll(response.Body)

	if err != nil {
		t.Fatal(err)
	}

	return response.StatusCode, string(content)
}
