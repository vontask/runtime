package delivery_test

import (
	"bytes"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/asset/assettest"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
)

func TestDestinationsThroughTheAPI(t *testing.T) {
	target := listen(t)
	control := controltest.Start(t, func(configured *settings.Settings) {
		configured.Networks = loopback
		configured.Roots = target.roots()
		configured.DeliveryPollInterval = 50 * time.Millisecond
	})
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	path := prefix + "/audit/destinations"

	for _, url := range []string{
		"http://collector.example.com/", "https://user:pass@collector.example.com/", "https://collector.example.com/?a=b",
		"https://collector.example.com/#a", "https:///", "ftp://collector.example.com/", "https://collector.example.com:0/",
	} {
		controltest.Refuse(t, root, "invalid_request", "POST", path, object{"name": "bad", "url": url})
	}

	for _, url := range []string{
		"https://10.0.0.1/", "https://169.254.169.254/latest", "https://[fd00::1]/", "https://[::ffff:10.0.0.1]/",
		"https://[64:ff9b::a00:1]/", "https://0.0.0.0/", "https://[2002:a00:1::]/",
	} {
		controltest.Refuse(t, root, "address_forbidden", "POST", path, object{"name": "bad", "url": url})
	}

	created := controltest.Expect[generated.Destination](t, root, 201, "POST", path, object{
		"name": "collector", "url": target.URL + "/token-in-path", "credential": credential,
	})

	if !created.Authenticated || !created.Enabled {
		t.Errorf("got %+v", created)
	}

	controltest.Refuse(t, root, "destination_exists", "POST", path, object{"name": "Collector", "url": target.URL})

	item := path + "/" + created.ID.String()
	deadline := time.Now().Add(30 * time.Second)

	var state generated.Destination

	for time.Now().Before(deadline) {
		state = controltest.Expect[generated.Destination](t, root, 200, "GET", item, nil)

		if state.State == generated.DestinationStateCurrent && state.DeliveredAt != nil {
			break
		}

		time.Sleep(200 * time.Millisecond)
	}

	if state.State != generated.DestinationStateCurrent {
		t.Fatalf("got %+v", state)
	}

	target.mutex.Lock()

	if target.headers.Get("Authorization") != "Bearer "+credential || len(target.lines) == 0 {
		t.Errorf("the endpoint got headers %v and %d lines", target.headers, len(target.lines))
	}

	for _, line := range target.lines {
		if line.Chain != workspace.ID.String() {
			t.Errorf("a record of %s was delivered", line.Chain)
		}
	}

	target.mutex.Unlock()

	controltest.Expect[generated.Destination](t, root, 200, "PATCH", item, object{"enabled": false})

	var stored []byte

	err := control.Pool.QueryRow(t.Context(), "SELECT ciphertext FROM audit_destinations").Scan(&stored)

	if err != nil || len(stored) == 0 || bytes.Contains(stored, []byte(credential)) {
		t.Errorf("the credential is stored as %q: %v", stored, err)
	}

	history := root.Send(t, "GET", prefix+"/audit?limit=100", nil)
	export := root.Send(t, "POST", prefix+"/audit/export", nil)

	for _, content := range []string{string(history.Body), string(export.Body), control.Logs.String()} {
		if strings.Contains(content, credential) || strings.Contains(content, "token-in-path") {
			t.Error("the credential or the path of the endpoint is visible")
		}
	}

	// An endpoint that refuses connections counts until it is disabled. A workspace cannot make the whole installation unhealthy.
	broken := controltest.Expect[generated.Destination](t, root, 201, "POST", path, object{
		"name": "broken", "url": "https://127.0.0.1:1/",
	})

	failing := func(want int64) {
		for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(200 * time.Millisecond) {
			health := controltest.Expect[generated.AuditHealth](t, root, 200, "GET", "/audit/health", nil)

			if health.FailingDestinations == want && health.Healthy {
				return
			}

			if time.Now().After(deadline) {
				t.Fatalf("got %+v, want %d failing destinations", health, want)
			}
		}
	}

	failing(1)
	controltest.Expect[any](t, root, 200, "PATCH", path+"/"+broken.ID.String(), object{"enabled": false})
	failing(0)

	response := root.Send(t, "DELETE", item, nil)

	if response.Status != http.StatusNoContent {
		t.Errorf("deleting returned %d: %s", response.Status, response.Body)
	}

	controltest.Refuse(t, root, "not_found", "GET", item, nil)

	// The installation has its own destinations, which only an administrator can manage.
	controltest.Expect[generated.Destination](t, root, 201, "POST", "/audit/destinations", object{
		"name": "collector", "url": target.URL, "enabled": false,
	})

	for index := range 9 {
		controltest.Expect[generated.Destination](t, root, 201, "POST", "/audit/destinations", object{
			"name": strings.Repeat("x", index+1), "url": target.URL, "enabled": false,
		})
	}

	controltest.Refuse(t, root, "too_many_destinations", "POST", "/audit/destinations", object{
		"name": "one more", "url": target.URL, "enabled": false,
	})
}

func TestBucketAndCollectorThroughTheAPI(t *testing.T) {
	access := assettest.Start(t, "")
	target := before(t, access)
	control := controltest.Start(t, func(configured *settings.Settings) {
		configured.Networks = loopback
		configured.Roots = target.roots()
		configured.DeliveryPollInterval = 50 * time.Millisecond
	})
	root := control.Setup(t)
	_, prefix := controltest.Tenant(t, root, "main")
	path := prefix + "/audit/destinations"
	storage := object{"bucket": access.Bucket, "region": access.Region, "accessKeyId": access.Identifier, "pathStyle": true}
	wrong := "canary-wrong-secret-77"

	for _, body := range []object{
		{"kind": "s3", "credential": wrong},
		{"kind": "s3", "storage": storage},
		{"kind": "s3", "storage": storage, "credential": wrong, "format": "ecs"},
		{"storage": storage},
		{"format": "splunk_hec"},
		{"format": "cef"},
		{"kind": "s3", "credential": wrong, "storage": object{
			"bucket": access.Bucket, "region": access.Region, "accessKeyId": "a", "prefix": "../other",
		}},
	} {
		body["name"], body["url"] = "bad", target.URL
		controltest.Refuse(t, root, "invalid_request", "POST", path, body)
	}

	controltest.Refuse(t, root, "address_forbidden", "POST", path, object{
		"name": "bad", "url": "https://169.254.169.254", "kind": "s3", "storage": storage, "credential": wrong,
	})

	created := controltest.Expect[generated.Destination](t, root, 201, "POST", path, object{
		"name": "archive", "url": target.URL, "kind": "s3", "storage": storage, "credential": wrong,
	})

	if created.Kind != generated.DestinationKindS3 || created.Storage == nil || !created.Authenticated {
		t.Errorf("got %+v", created)
	}

	item := path + "/" + created.ID.String()

	controltest.Refuse(t, root, "invalid_request", "PATCH", item, object{"credential": ""})

	await := func(done func(generated.Destination) bool) {
		var state generated.Destination

		for deadline := time.Now().Add(time.Minute); ; time.Sleep(200 * time.Millisecond) {
			state = controltest.Expect[generated.Destination](t, root, 200, "GET", item, nil)

			if done(state) {
				return
			}

			if time.Now().After(deadline) {
				t.Fatalf("got %+v", state)
			}
		}
	}

	await(func(state generated.Destination) bool {
		return state.Code != nil && *state.Code == "rejected" && state.Status != nil && *state.Status == 403
	})

	controltest.Expect[generated.Destination](t, root, 200, "PATCH", item, object{
		"accessKeyId": access.Identifier, "credential": access.Secret,
	})

	await(func(state generated.Destination) bool {
		return state.State == generated.DestinationStateCurrent && state.DeliveredAt != nil
	})

	if len(objects(t, access)) == 0 {
		t.Error("the bucket is empty")
	}

	history := root.Send(t, "GET", prefix+"/audit?limit=100", nil)

	for _, content := range []string{string(history.Body), control.Logs.String()} {
		if strings.Contains(content, access.Secret) || strings.Contains(content, wrong) {
			t.Error("a secret key is visible")
		}
	}
}
