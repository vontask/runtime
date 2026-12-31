package server_test

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
)

func TestSecretUseIsIndependentOfMetadata(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	application := addScope(t, root, prefix, workspace.RootScopeID, "application", "app")
	member, id := addMember(t, control, root, prefix, "ada")
	const value = "planted-credential-7281"

	control.Seeds().Add(value)

	secret := create[generated.Secret](t, root, prefix+"/secrets", object{
		"name": "shared", "scopeId": workspace.RootScopeID, "value": value,
	})

	item := prefix + "/secrets/" + secret.ID.String()
	base := []string{"config.read", "config.write", "config.publish"}
	role := create[generated.RoleDefinition](t, root, prefix+"/roles", object{
		"name": "Editor", "permissions": append(base, "secret.read", "secret.declassify"),
	})

	award := grant(id, "user", "custom", workspace.RootScopeID, nil)

	award["roleId"] = role.ID

	succeed(t, root, 201, post, prefix+"/grants", award)

	draft := create[generated.Draft](t, member, prefix+"/drafts", object{"title": "Reference"})
	path := prefix + "/drafts/" + draft.ID.String()
	change := object{
		"scopeId": application.ID, "kind": "variable", "path": "database",
		"variable": object{"secret": object{"id": secret.ID}},
	}

	succeed(t, member, 200, get, item, nil)
	refuse(t, member, "secret_unavailable", put, path+"/changes", change)
	refuse(t, member, "forbidden", post, item+"/versions", object{"value": value})
	refuse(t, member, "forbidden", post, item+"/versions/1/reveal", nil)

	edit := prefix + "/roles/" + role.ID.String()

	succeed(t, root, 200, patch, edit, object{"version": 1, "permissions": append(base, "secret.use")})
	refuse(t, member, "not_found", get, item, nil)
	refuse(t, member, "not_found", post, item+"/versions/1/reveal", nil)
	succeed(t, member, 200, put, path+"/changes", change)
	succeed(t, root, 200, patch, edit, object{"version": 2, "permissions": append(base, "secret.read")})
	refuse(t, member, "secret_unavailable", post, path+"/publish", object{})
}

// Every value here passes through as many places as a request can reach. The control plane itself scans responses,
// logs, and all tables, and this test adds the files that leave the server.
func TestSecretValuesStayInside(t *testing.T) {
	stream := filepath.Join(t.TempDir(), "audit.ndjson")
	control := controltest.Start(t, func(configured *settings.Settings) {
		configured.Stream = stream
	})
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	application := addScope(t, root, prefix, workspace.RootScopeID, "application", "app")
	environment := addEnvironment(t, root, prefix, "live")
	seeds := control.Seeds()

	for _, value := range []string{"seeded-first-3190", "seeded-second-3191", "seeded-wrong-3192", "seeded-odd-3193"} {
		seeds.Add(value)
	}

	secrets := prefix + "/secrets"
	secret := create[generated.Secret](t, root, secrets, object{
		"name": "database", "scopeId": application.ID, "value": "seeded-first-3190",
	})
	item := secrets + "/" + secret.ID.String()
	draft := create[generated.Draft](t, root, prefix+"/drafts", object{"title": "Draft"})
	changes := prefix + "/drafts/" + draft.ID.String()

	for _, change := range []object{
		{"scopeId": application.ID, "kind": "file", "path": "a.txt",
			"file": object{"text": "${database}", "template": true}},
		{"scopeId": application.ID, "kind": "variable", "path": "database",
			"variable": object{"secret": object{"id": secret.ID}}},
	} {
		succeed(t, root, 200, put, changes+"/changes", change)
	}

	preview := object{"applicationId": application.ID, "environmentId": environment.ID}

	root.Send(t, post, changes+"/preview", preview)
	root.Send(t, get, changes+"/diff", nil)
	succeed(t, root, 201, post, changes+"/publish", object{})

	release := create[generated.Release](t, root, prefix+"/releases", preview)

	succeed(t, root, 201, post, item+"/versions", object{"value": "seeded-second-3191"})
	succeed(t, root, 200, post, item+"/releases", nil)
	succeed(t, root, 200, get, prefix+"/releases/"+release.ID.String(), nil)
	succeed(t, root, 200, get, item+"/usage", nil)

	// Refused requests are where values most easily reach an error or a log.
	for _, body := range []any{
		object{"name": "database", "scopeId": application.ID, "value": "seeded-odd-3193"},
		object{"name": "", "scopeId": application.ID, "value": "seeded-odd-3193"},
		object{"name": "other", "scopeId": "seeded-odd-3193", "value": "seeded-odd-3193"},
		object{"name": "other", "scopeId": application.ID, "value": []string{"seeded-odd-3193"}},
		object{"name": "other", "scopeId": application.ID, "value": "seeded-odd-3193", "extra": "seeded-odd-3193"},
		[]string{"seeded-odd-3193"},
	} {
		if response := root.Send(t, post, secrets, body); response.Status < 400 {
			t.Errorf("%v was accepted: %s", body, response.Body)
		}
	}

	for _, content := range []string{`{"value": "seeded-odd-3193"`, `seeded-odd-3193`, `{"value": seeded-odd-3193}`} {
		request, _ := http.NewRequestWithContext(t.Context(), post, control.URL+"/api/v1"+secrets, strings.NewReader(content))
		root.Authorise(request)

		response, err := http.DefaultClient.Do(request)

		if err != nil {
			t.Fatal(err)
		}

		var body bytes.Buffer

		_, _ = body.ReadFrom(response.Body)
		_ = response.Body.Close()

		if value, found := seeds.Find(body.Bytes()); found || response.StatusCode != 400 {
			t.Errorf("%s gave %d with %q: %s", content, response.StatusCode, value, body.String())
		}
	}

	stranger := control.Anonymous()
	stranger.Send(t, post, "/sessions", object{"email": "root@example.com", "password": "seeded-wrong-3192"})
	control.Bearer("seeded-wrong-3192").Send(t, get, "/me", nil)
	stranger.Send(t, post, "/setup", object{
		"token": "seeded-wrong-3192", "email": "a@example.com", "name": "A", "password": "seeded-wrong-3192",
	})
	succeed(t, root, 201, post, prefix+"/audit/destinations", object{
		"name": "collector", "url": "https://collector.example.com/", "credential": "seeded-odd-3193", "enabled": false,
	})
	root.Send(t, post, item+"/versions/1/reveal", nil)

	for deadline := time.Now().Add(20 * time.Second); count(t, control, "SELECT count(*) FROM audit_queue") > 0; {
		if time.Now().After(deadline) {
			t.Fatal("nothing was sealed")
		}

		time.Sleep(50 * time.Millisecond)
	}

	succeed(t, root, 200, get, prefix+"/audit?limit=100", nil)
	succeed(t, root, 200, get, "/audit?limit=100", nil)
	root.Send(t, post, prefix+"/audit/export", nil)
	root.Send(t, post, "/audit/export", nil)

	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		content, _ := os.ReadFile(stream)

		if value, found := seeds.Find(content); found {
			t.Fatalf("the stream holds %q", value)
		}

		if bytes.Contains(content, []byte("secret.revealed")) {
			break
		}

		if time.Now().After(deadline) {
			t.Fatalf("the stream lacks the newest record: %d bytes", len(content))
		}
	}
}
