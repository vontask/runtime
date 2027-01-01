package workspace

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/databasetest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func TestPluginListsOnlyItsActivationWorkspace(t *testing.T) {
	pool := databasetest.Open(t)
	first, second := uuid.New(), uuid.New()
	firstRoot, secondRoot := uuid.New(), uuid.New()
	person, activation := uuid.New(), uuid.New()
	packageID := "acme/status"

	if _, err := pool.Exec(t.Context(), `INSERT INTO users (id, email, name, password_hash)
		VALUES ($1, 'admin@example.com', 'Admin', 'hash')`, person); err != nil {
		t.Fatal(err)
	}

	for index, item := range []struct {
		workspace, root uuid.UUID
		slug            string
	}{{first, firstRoot, "first"}, {second, secondRoot, "second"}} {
		if _, err := pool.Exec(t.Context(), `WITH space AS (INSERT INTO workspaces (id, slug, name, root_scope_id)
			VALUES ($1, $3, $3, $2))
			INSERT INTO scopes (id, workspace_id, kind, slug, name, lineage)
			VALUES ($2, $1, 'root', '', $3, ARRAY[$2::uuid])`, item.workspace, item.root, item.slug); err != nil {
			t.Fatal(err)
		}

		if _, err := pool.Exec(t.Context(), `INSERT INTO members (workspace_id, user_id) VALUES ($1, $2)`,
			item.workspace, person); err != nil {
			t.Fatal(err)
		}

		if _, err := pool.Exec(t.Context(), `INSERT INTO grants (id, workspace_id, user_id, role, scope_id)
			VALUES ($1, $2, $3, 'admin', $4)`, uuid.New(), item.workspace, person, item.root); err != nil {
			t.Fatal(err)
		}

		_ = index
	}

	if _, err := pool.Exec(t.Context(), `INSERT INTO extension_packages (id, publisher, name, kind)
		VALUES ($1, 'acme', 'status', 'plugin')`, packageID); err != nil {
		t.Fatal(err)
	}

	version := uuid.New()

	if _, err := pool.Exec(t.Context(), `INSERT INTO extension_package_versions (id, package_id, version, digest, manifest,
		size_bytes, expanded_bytes, file_count, author_kind, author_name)
		VALUES ($1, $2, '1.0.0', $3, '{}', 10, 10, 1, 'user', 'Admin')`,
		version, packageID, strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}

	if _, err := pool.Exec(t.Context(), `INSERT INTO extension_activations (id, workspace_id, scope_id, package_id,
		version_id, state, created_by_kind, created_by_name)
		VALUES ($1, $2, $3, $4, $5, 'active', 'user', 'Admin')`,
		activation, first, firstRoot, packageID, version); err != nil {
		t.Fatal(err)
	}

	caller := access.Principal{Kind: access.KindUser, ID: person, Name: "Admin", Administrator: true}
	principal := access.NewPluginPrincipal(activation, packageID, "1.0.0", first, caller)
	request := httptest.NewRequest(http.MethodGet, "/api/v1/workspaces", nil)
	request = request.WithContext(access.Attach(request.Context(), principal))
	response := httptest.NewRecorder()
	handler := &Handler{pool: pool}

	handler.ListWorkspaces(response, request, generated.ListWorkspacesParams{})

	if response.Code != http.StatusOK {
		t.Fatalf("status %d: %s", response.Code, response.Body.String())
	}

	var page generated.WorkspacePage

	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}

	if len(page.Items) != 1 || page.Items[0].ID != first {
		t.Fatalf("a plugin listed workspaces %+v, want only its activation workspace", page.Items)
	}
}
