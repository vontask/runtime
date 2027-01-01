package datastores_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/datastores"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
)

const driverSecret = "driver-signing-secret-91"

func loopbackNetworks() []netip.Prefix {
	return []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}
}

func newDriverFixture(t *testing.T, drivers ...settings.Driver) *fixture {
	t.Helper()

	configured := map[string]settings.Driver{}

	for _, driver := range drivers {
		configured[driver.Name] = driver
	}

	control := controltest.Start(t, func(target *settings.Settings) {
		target.Drivers = configured
	})
	control.Seeds().Add(driverSecret)

	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")

	return &fixture{control: control, root: root, workspace: workspace, prefix: prefix, base: workspace.RootScopeID}
}

func driverService(name, endpoint string, networks []netip.Prefix) settings.Driver {
	return settings.Driver{
		Name: name, Endpoint: endpoint, Secret: []byte(driverSecret), Timeout: 2 * time.Second,
		Attempts: 3, AllowHTTP: true, Networks: networks,
	}
}

type driverCall struct {
	Path      string
	Header    http.Header
	Body      map[string]any
	Raw       []byte
	RequestID string
}

type driverRecorder struct {
	mutex sync.Mutex

	secret string

	calls []driverCall

	responder func(ctx context.Context, call driverCall, index int) (int, string)

	location string

	redirects int
}

func newDriverRecorder(secret string) *driverRecorder {
	return &driverRecorder{secret: secret}
}

func (recorder *driverRecorder) start(t *testing.T) *httptest.Server {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirected" {
			recorder.mutex.Lock()
			recorder.redirects++

			recorder.mutex.Unlock()

			w.WriteHeader(http.StatusOK)

			return
		}

		body, err := io.ReadAll(r.Body)

		if err != nil || r.URL.Path != "/v1/operations" || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)

			return
		}

		requestID := r.Header.Get("X-Vontask-Request-Id")
		timestamp := r.Header.Get("X-Vontask-Timestamp")
		signature := r.Header.Get("X-Vontask-Signature")
		decoded := map[string]any{}

		if json.Unmarshal(body, &decoded) != nil {
			w.WriteHeader(http.StatusBadRequest)

			return
		}

		call := driverCall{
			Path: r.URL.Path, Header: r.Header.Clone(), Body: decoded, Raw: body, RequestID: requestID,
		}

		recorder.mutex.Lock()
		recorder.calls = append(recorder.calls, call)
		index := len(recorder.calls)
		responder := recorder.responder
		location := recorder.location

		recorder.mutex.Unlock()

		expected := "v1=" + signDriver(recorder.secret, timestamp, requestID, body)

		if signature != expected || !validTimestamp(timestamp) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":"unauthorized","message":"invalid signature"}}`))

			return
		}

		if responder == nil {
			responder = defaultDriverAnswer
		}

		status, answer := responder(r.Context(), call, index)

		if status >= 300 && status < 400 && location != "" {
			w.Header().Set("Location", location)
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))

	t.Cleanup(server.Close)

	return server
}

func (recorder *driverRecorder) setResponder(
	responder func(ctx context.Context, call driverCall, index int) (int, string),
) {
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()

	recorder.responder = responder
}

func (recorder *driverRecorder) setLocation(location string) {
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()

	recorder.location = location
}

func (recorder *driverRecorder) snapshot() []driverCall {
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()

	return append([]driverCall(nil), recorder.calls...)
}

func (recorder *driverRecorder) redirectCount() int {
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()

	return recorder.redirects
}

func signDriver(secret, timestamp, requestID string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "\n" + requestID + "\n"))
	mac.Write(body)

	return hex.EncodeToString(mac.Sum(nil))
}

func validTimestamp(text string) bool {
	seconds, err := strconv.ParseInt(text, 10, 64)

	if err != nil {
		return false
	}

	delta := time.Since(time.Unix(seconds, 0))

	return delta > -time.Minute && delta < time.Minute
}

func defaultDriverAnswer(_ context.Context, call driverCall, _ int) (int, string) {
	states := map[string]string{
		"create": "created", "adopt": "adopted", "archive": "archived", "remove": "removed",
		"rotate_credential": "rotated", "retire_credential": "retired",
	}

	operation, _ := call.Body["operation"].(string)
	state, known := states[operation]

	if !known {
		return http.StatusBadRequest, `{"error":{"code":"unknown_operation","message":"unknown operation"}}`
	}

	encoded, err := json.Marshal(object{
		"database": call.Body["database"], "account": call.Body["account"], "state": state,
		"details": object{"engine": call.Body["engine"]},
	})

	if err != nil {
		return http.StatusInternalServerError, `{"error":{"code":"encode_failed","message":"could not encode"}}`
	}

	return http.StatusOK, string(encoded)
}

func TestExternalHTTPDriverLifecycleAndValidation(t *testing.T) {
	recorder := newDriverRecorder(driverSecret)
	server := recorder.start(t)
	f := newDriverFixture(t, driverService("acme", server.URL, loopbackNetworks()))
	otherWorkspace, otherPrefix := controltest.Tenant(t, f.root, "other")
	_ = otherWorkspace

	created := f.datastore(t, f.root, object{
		"scopeId": f.base, "name": "http-db", "engine": "postgres", "driver": "acme",
		"endpoint": object{
			"host": "db.internal", "port": 5432, "database": "catalog", "options": object{"sslmode": "require"},
		},
	})

	path := f.prefix + "/datastores/" + created.ID.String()
	operationsPath := path + "/operations"

	f.control.Seeds().Add(secretValue)
	f.control.Seeds().Add(rotatedValue)

	for _, action := range []string{"create", "adopt", "archive", "remove"} {
		operation := controltest.Expect[generated.DatastoreOperation](t, f.root, 201, "POST", operationsPath, object{
			"action": action, "database": "appdb", "account": "appuser", "password": "not-for-this-operation-91",
		})

		if string(operation.Action) != action || operation.State != generated.DatastoreOperationStateSucceeded ||
			operation.Result == nil {
			t.Fatalf("operation %+v", operation)
		}
	}

	rotated := controltest.Expect[generated.DatastoreOperation](t, f.root, 201, "POST", operationsPath, object{
		"action": "rotate_credential", "database": "appdb", "account": "appuser", "password": secretValue,
	})

	if rotated.Action != generated.DatastoreOperationActionRotateCredential ||
		rotated.State != generated.DatastoreOperationStateSucceeded {
		t.Fatalf("rotated credential operation %+v", rotated)
	}

	retired := controltest.Expect[generated.DatastoreOperation](t, f.root, 201, "POST", operationsPath, object{
		"action": "retire_credential", "database": "appdb", "account": "appuser",
	})

	if retired.Action != generated.DatastoreOperationActionRetireCredential ||
		retired.State != generated.DatastoreOperationStateSucceeded {
		t.Fatalf("retired credential operation %+v", retired)
	}

	calls := recorder.snapshot()

	if len(calls) != 6 {
		t.Fatalf("driver received %d calls, want 6", len(calls))
	}

	requestIDs := map[string]bool{}
	actions := []string{"create", "adopt", "archive", "remove", "rotate_credential", "retire_credential"}

	for index, call := range calls {
		if requestIDs[call.RequestID] {
			t.Errorf("request ID %q was reused for two operations", call.RequestID)
		}

		requestIDs[call.RequestID] = true

		if _, err := uuid.Parse(call.RequestID); err != nil {
			t.Errorf("request ID %q is not a UUID", call.RequestID)
		}

		body := call.Body

		if body["requestId"] != call.RequestID || body["operation"] != actions[index] ||
			body["workspaceId"] != f.workspace.ID.String() || body["datastoreId"] != created.ID.String() ||
			body["engine"] != "postgres" || body["database"] != "appdb" || body["account"] != "appuser" {
			t.Errorf("wire request %d: %+v", index, body)
		}

		endpoint, ok := body["endpoint"].(map[string]any)
		if !ok || endpoint["host"] != "db.internal" || endpoint["port"] != float64(5432) ||
			endpoint["database"] != "catalog" {
			t.Errorf("wire endpoint %d: %+v", index, body["endpoint"])
		}

		options, ok := endpoint["options"].(map[string]any)
		if !ok || options["sslmode"] != "require" {
			t.Errorf("wire options %d: %+v", index, endpoint["options"])
		}

		if index == 4 {
			if body["password"] != secretValue {
				t.Error("rotation did not send the new password")
			}
		} else if _, present := body["password"]; present {
			t.Errorf("operation %s sent a password", actions[index])
		}
	}

	page := controltest.Expect[generated.DatastoreOperationPage](t, f.root, 200, "GET", operationsPath, nil)

	if len(page.Items) != 6 {
		t.Fatalf("listed %d operations, want 6", len(page.Items))
	}

	// Operator lacks datastore.create and datastore.destroy; another tenant cannot even see the datastore.
	operator := f.member(t, "operator", "operator", f.base)
	controltest.Refuse(t, operator, "forbidden", "POST", operationsPath, object{
		"action": "rotate_credential", "database": "appdb", "account": "appuser", "password": rotatedValue,
	})
	controltest.Refuse(t, operator, "forbidden", "POST", operationsPath, object{
		"action": "retire_credential", "database": "appdb", "account": "appuser",
	})
	controltest.Refuse(t, f.root, "not_found", "POST",
		otherPrefix+"/datastores/"+created.ID.String()+"/operations", object{
			"action": "rotate_credential", "database": "appdb", "account": "appuser", "password": rotatedValue,
		})
	controltest.Refuse(t, f.root, "not_found", "GET",
		otherPrefix+"/datastores/"+created.ID.String()+"/operations", nil)

	// A valid non-2xx driver error becomes driver_failed without copying the endpoint message verbatim.
	recorder.setResponder(func(_ context.Context, call driverCall, _ int) (int, string) {
		return http.StatusBadRequest, `{"error":{"code":"database_exists","message":"the database already exists"}}`
	})

	failure := controltest.Refuse(t, f.root, "driver_failed", "POST", operationsPath, object{
		"action": "create", "database": "otherdb",
	})
	if !strings.Contains(failure.Message, "database_exists") ||
		strings.Contains(failure.Message, "already exists") {
		t.Errorf("driver failure message %q", failure.Message)
	}

	// Malformed answers are rejected.
	recorder.setResponder(func(_ context.Context, call driverCall, _ int) (int, string) {
		return http.StatusOK, `{"database":`
	})
	controltest.Refuse(t, f.root, "driver_invalid_response", "POST", operationsPath, object{
		"action": "create", "database": "otherdb",
	})

	recorder.setResponder(func(_ context.Context, call driverCall, _ int) (int, string) {
		return http.StatusOK, `{"database":"otherdb","account":"","state":"removed","details":{}}`
	})
	controltest.Refuse(t, f.root, "driver_invalid_response", "POST", operationsPath, object{
		"action": "create", "database": "otherdb",
	})

	// A response that repeats a password or names a credential field is rejected and never stored.
	recorder.setResponder(func(_ context.Context, call driverCall, _ int) (int, string) {
		encoded, _ := json.Marshal(object{
			"database": "appdb", "account": "appuser", "state": "rotated",
			"details": object{"password": rotatedValue},
		})

		return http.StatusOK, string(encoded)
	})
	controltest.Refuse(t, f.root, "driver_invalid_response", "POST", operationsPath, object{
		"action": "rotate_credential", "database": "appdb", "account": "appuser", "password": rotatedValue,
	})

	recorder.setResponder(func(_ context.Context, call driverCall, _ int) (int, string) {
		return http.StatusBadRequest,
			`{"error":{"code":"bad_request","message":"password ` + rotatedValue + ` was rejected"}}`
	})
	controltest.Refuse(t, f.root, "driver_invalid_response", "POST", operationsPath, object{
		"action": "rotate_credential", "database": "appdb", "account": "appuser", "password": rotatedValue,
	})

	stored := controltest.Expect[generated.DatastoreOperationPage](t, f.root, 200, "GET", operationsPath, nil)
	encoded, err := json.Marshal(stored)

	if err != nil {
		t.Fatal(err)
	}

	for _, secret := range []string{secretValue, rotatedValue, driverSecret} {
		if strings.Contains(string(encoded), secret) {
			t.Errorf("operations listed secret %q", secret)
		}
	}

	audit := controltest.Expect[generated.AuditPage](t, f.root, 200, "GET",
		f.prefix+"/audit?action=datastore.operation_failed", nil)

	if len(audit.Items) == 0 {
		t.Error("failed driver operations were not audited")
	}

	for _, record := range audit.Items {
		details, err := json.Marshal(record.Details)

		if err != nil {
			t.Fatal(err)
		}

		for _, secret := range []string{secretValue, rotatedValue, driverSecret} {
			if strings.Contains(string(details), secret) {
				t.Errorf("audit record holds secret %q", secret)
			}
		}
	}

	// Older sign-ins cannot run credential actions.
	if _, err := f.control.Pool.Exec(t.Context(),
		"UPDATE sessions SET created_at = now() - interval '20 minutes'"); err != nil {
		t.Fatal(err)
	}

	controltest.Refuse(t, f.root, "fresh_sign_in_required", "POST", operationsPath, object{
		"action": "rotate_credential", "database": "appdb", "account": "appuser", "password": rotatedValue,
	})
	controltest.Refuse(t, f.root, "fresh_sign_in_required", "POST", operationsPath, object{
		"action": "retire_credential", "database": "appdb", "account": "appuser",
	})
}

func TestExternalHTTPDriverRetriesTimeoutsAndRedirects(t *testing.T) {
	recorder := newDriverRecorder(driverSecret)
	server := recorder.start(t)
	f := newDriverFixture(t, driverService("acme", server.URL, loopbackNetworks()))

	created := f.datastore(t, f.root, httpDatastoreBody(f.base, "retry-db"))
	path := f.prefix + "/datastores/" + created.ID.String() + "/operations"

	recorder.setResponder(func(ctx context.Context, call driverCall, index int) (int, string) {
		if index == 1 {
			return http.StatusServiceUnavailable, `{"error":{"code":"unavailable","message":"try later"}}`
		}

		return defaultDriverAnswer(ctx, call, index)
	})

	operation := controltest.Expect[generated.DatastoreOperation](t, f.root, 201, "POST", path, object{
		"action": "create", "database": "appdb", "account": "appuser",
	})

	if operation.State != generated.DatastoreOperationStateSucceeded {
		t.Fatalf("retried operation %+v", operation)
	}

	calls := recorder.snapshot()

	if len(calls) != 2 || calls[0].RequestID != calls[1].RequestID {
		t.Fatalf("retry calls %d with ids %v", len(calls), calls)
	}

	// A permanent timeout is reported as driver_timeout and recorded as failed.
	slowRecorder := newDriverRecorder(driverSecret)
	slowServer := slowRecorder.start(t)
	slowRecorder.setResponder(func(ctx context.Context, call driverCall, _ int) (int, string) {
		select {
		case <-time.After(250 * time.Millisecond):
		case <-ctx.Done():
		}

		return defaultDriverAnswer(ctx, call, 0)
	})

	slow := driverService("slow", slowServer.URL, loopbackNetworks())
	slow.Timeout = 100 * time.Millisecond
	slow.Attempts = 1
	slowFixture := newDriverFixture(t, slow)
	slowDatastore := slowFixture.datastore(t, slowFixture.root, object{
		"scopeId": slowFixture.base, "name": "slow-db", "engine": "postgres", "driver": "slow",
		"endpoint": object{"host": "db.internal"},
	})
	slowPath := slowFixture.prefix + "/datastores/" + slowDatastore.ID.String() + "/operations"

	failure := controltest.Refuse(t, slowFixture.root, "driver_timeout", "POST", slowPath, object{
		"action": "create", "database": "appdb",
	})
	if failure.Message == "" {
		t.Error("timeout error has no message")
	}

	failedPage := controltest.Expect[generated.DatastoreOperationPage](t, slowFixture.root, 200, "GET", slowPath, nil)

	if len(failedPage.Items) != 1 || failedPage.Items[0].State != generated.DatastoreOperationStateFailed ||
		failedPage.Items[0].FailureCode == nil || *failedPage.Items[0].FailureCode != "driver_timeout" {
		t.Fatalf("timed out operation %+v", failedPage.Items)
	}

	// Redirects are refused and the target is never contacted.
	recorder.setResponder(func(_ context.Context, call driverCall, _ int) (int, string) {
		return http.StatusFound, ``
	})
	recorder.setLocation(server.URL + "/redirected")
	controltest.Refuse(t, f.root, "driver_redirected", "POST", path, object{
		"action": "create", "database": "redirected-db",
	})

	if recorder.redirectCount() != 0 {
		t.Error("the driver client followed a redirect")
	}

	// Redirecting endpoint is never contacted.
	slowRecorder.setResponder(func(ctx context.Context, call driverCall, _ int) (int, string) {
		select {
		case <-time.After(250 * time.Millisecond):
		case <-ctx.Done():
		}

		return defaultDriverAnswer(ctx, call, 0)
	})
}

func TestExternalHTTPDriverRefusesUnsafeAddresses(t *testing.T) {
	recorder := newDriverRecorder(driverSecret)
	server := recorder.start(t)

	if _, err := datastores.NewHTTPDriver(datastores.HTTPOptions{
		Name: "acme", Endpoint: server.URL, Secret: []byte(driverSecret), AllowHTTP: true,
	}); err == nil || !strings.Contains(err.Error(), "private or reserved") {
		t.Fatalf("literal loopback endpoint was accepted: %v", err)
	}

	localhostURL := strings.Replace(server.URL, "127.0.0.1", "localhost", 1)
	f := newDriverFixture(t, driverService("acme", localhostURL, nil))
	created := f.datastore(t, f.root, httpDatastoreBody(f.base, "internal-db"))
	path := f.prefix + "/datastores/" + created.ID.String() + "/operations"

	controltest.Refuse(t, f.root, "driver_address_forbidden", "POST", path, object{
		"action": "create", "database": "appdb",
	})

	if len(recorder.snapshot()) != 0 {
		t.Error("a forbidden address was contacted")
	}
}

func TestExternalHTTPDriverConcurrentServers(t *testing.T) {
	recorder := newDriverRecorder(driverSecret)
	server := recorder.start(t)
	configured := driverService("acme", server.URL, loopbackNetworks())
	option := func(target *settings.Settings) {
		target.Drivers = map[string]settings.Driver{"acme": configured}
	}

	control := controltest.Start(t, option)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	fixture := &fixture{control: control, root: root, workspace: workspace, prefix: prefix, base: workspace.RootScopeID}
	created := fixture.datastore(t, root, httpDatastoreBody(fixture.base, "shared-db"))
	joined := controltest.Join(t, control, option)
	second := joined.Enter(t, "root@example.com")
	path := prefix + "/datastores/" + created.ID.String() + "/operations"

	var tasks sync.WaitGroup
	results := make([]generated.DatastoreOperation, 2)
	failures := make([]string, 2)

	callers := []*controltest.Caller{root, second}
	names := []string{"first-db", "second-db"}

	for index := range callers {
		tasks.Go(func() {
			response := callers[index].Send(t, "POST", path, object{"action": "create", "database": names[index]})

			if response.Status != 201 {
				failures[index] = fmt.Sprintf("status %d: %s", response.Status, response.Body)

				return
			}

			if err := json.Unmarshal(response.Body, &results[index]); err != nil {
				failures[index] = err.Error()
			}
		})
	}

	tasks.Wait()

	for index, failure := range failures {
		if failure != "" {
			t.Fatalf("server %d: %s", index, failure)
		}
	}

	for _, result := range results {
		if result.State != generated.DatastoreOperationStateSucceeded {
			t.Fatalf("operation %+v", result)
		}
	}

	calls := recorder.snapshot()

	if len(calls) != 2 || calls[0].RequestID == calls[1].RequestID {
		t.Fatalf("calls %+v", calls)
	}

	page := controltest.Expect[generated.DatastoreOperationPage](t, root, 200, "GET", path, nil)

	if len(page.Items) != 2 {
		t.Fatalf("list from the other replica returned %d operations", len(page.Items))
	}
}

func TestExternalHTTPDriverCredentialRotationKeepsOldVersions(t *testing.T) {
	recorder := newDriverRecorder(driverSecret)
	server := recorder.start(t)
	f := newDriverFixture(t, driverService("acme", server.URL, loopbackNetworks()))
	app := f.scope(t, f.base, "application", "app")
	environment := f.environment(t, "preview")
	effectivePath := f.prefix + "/applications/" + app.String() + "/effective?environmentId=" + environment.String()

	created := f.datastore(t, f.root, httpDatastoreBody(f.base, "rotating-db"))
	path := f.prefix + "/datastores/" + created.ID.String()

	f.control.Seeds().Add(secretValue)
	f.control.Seeds().Add(rotatedValue)

	f.putOutput(t, f.root, created.ID, "password", true, secretValue)
	binding := controltest.Expect[generated.DatastoreBinding](t, f.root, 201, "POST", path+"/bindings", object{
		"scopeId": app,
		"items":   []object{{"output": "password", "kind": "variable", "path": "db.password"}},
	})

	rotated := controltest.Expect[generated.DatastoreOutput](t, f.root, 200, "POST", path+"/outputs/password/rotate",
		object{"value": rotatedValue})

	if rotated.LatestVersion != 2 {
		t.Fatalf("rotated output %+v", rotated)
	}

	calls := recorder.snapshot()

	if len(calls) != 1 || calls[0].Body["operation"] != "rotate_credential" ||
		calls[0].Body["password"] != rotatedValue {
		t.Fatalf("rotation calls %+v", calls)
	}

	effective := controltest.Expect[generated.Effective](t, f.root, 200, "GET", effectivePath, nil)

	foundOld := false

	for _, variable := range effective.Variables {
		if variable.Name == "db.password" && variable.Source.Secret != nil && variable.Source.Secret.Version != nil {
			foundOld = *variable.Source.Secret.Version == 1
		}
	}

	if !foundOld {
		t.Errorf("existing binding did not keep version 1: %+v", effective.Variables)
	}

	operations := controltest.Expect[generated.DatastoreOperationPage](t, f.root, 200, "GET", path+"/operations", nil)

	if len(operations.Items) != 1 ||
		operations.Items[0].Action != generated.DatastoreOperationActionRotateCredential {
		t.Fatalf("rotation operations %+v", operations.Items)
	}

	retired := controltest.Expect[generated.DatastoreOperation](t, f.root, 201, "POST", path+"/operations", object{
		"action": "retire_credential", "database": "app", "account": "appuser",
	})

	if retired.State != generated.DatastoreOperationStateSucceeded {
		t.Fatalf("retire operation %+v", retired)
	}

	calls = recorder.snapshot()

	if len(calls) != 2 || calls[1].Body["operation"] != "retire_credential" {
		t.Fatalf("retire calls %+v", calls)
	}

	if _, present := calls[1].Body["password"]; present {
		t.Error("retire sent a password")
	}

	// Retiring the credential at the driver never deletes historical secret versions or rewrites bindings.
	var secretVersions int

	if err := f.control.Pool.QueryRow(t.Context(), `
		SELECT count(*) FROM secret_versions sv
		JOIN datastore_outputs o ON o.secret_id = sv.secret_id
		WHERE o.workspace_id = $1 AND o.datastore_id = $2 AND o.name = 'password'`,
		f.workspace.ID, created.ID).Scan(&secretVersions); err != nil {
		t.Fatal(err)
	}

	if secretVersions != 2 {
		t.Errorf("stored %d secret versions, want 2", secretVersions)
	}

	effective = controltest.Expect[generated.Effective](t, f.root, 200, "GET", effectivePath, nil)

	for _, variable := range effective.Variables {
		if variable.Name == "db.password" && (variable.Source.Secret == nil ||
			variable.Source.Secret.Version == nil || *variable.Source.Secret.Version != 1) {
			t.Errorf("binding changed after retirement: %+v", variable)
		}
	}

	_ = binding
}
func httpDatastoreBody(scope uuid.UUID, name string) object {
	return object{
		"scopeId": scope, "name": name, "engine": "postgres", "driver": "acme",
		"endpoint": object{"host": "db.internal", "port": 5432, "database": "catalog"},
	}
}
