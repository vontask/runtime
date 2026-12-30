package server_test

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func TestEveryProtectedEndpointHidesOtherWorkspaces(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	first, firstPrefix := controltest.Tenant(t, root, "first")
	second, secondPrefix := controltest.Tenant(t, root, "second")

	group := addScope(t, root, firstPrefix, first.RootScopeID, "group", "group")
	environment := addEnvironment(t, root, firstPrefix, "live")
	outsider, outsiderID := addMember(t, control, root, secondPrefix, "outsider")

	succeed(t, root, 201, post, secondPrefix+"/grants", grant(outsiderID, "user", "admin", second.RootScopeID, nil))

	token := create[generated.TokenCreated](t, root, firstPrefix+"/tokens", object{"name": "ci"}).Token
	granted := read[generated.GrantPage](t, root, firstPrefix+"/grants").Items[0]

	for _, request := range []struct {
		method string
		path   string
		body   any
	}{
		{get, "", nil},
		{patch, "", object{"name": "stolen"}},
		{get, "/members", nil},
		{post, "/members", object{"email": "outsider@example.com"}},
		{remove, "/members/" + outsiderID.String(), nil},
		{get, "/grants", nil},
		{post, "/grants", grant(outsiderID, "user", "admin", first.RootScopeID, nil)},
		{remove, "/grants/" + granted.ID.String(), nil},
		{get, "/tokens", nil},
		{post, "/tokens", object{"name": "stolen"}},
		{remove, "/tokens/" + token.ID.String(), nil},
		{get, "/environments", nil},
		{post, "/environments", object{"slug": "a", "name": "A"}},
		{patch, "/environments/" + environment.ID.String(), object{"name": "stolen"}},
		{get, "/scopes", nil},
		{post, "/scopes", object{"parentId": group.ID, "kind": "group", "slug": "a", "name": "A"}},
		{get, "/scopes/" + group.ID.String(), nil},
		{patch, "/scopes/" + group.ID.String(), object{"name": "stolen"}},
		{get, "/audit", nil},
		{get, "/events", nil},
	} {
		t.Run(request.method+request.path, func(t *testing.T) {
			refuse(t, outsider, "not_found", request.method, firstPrefix+request.path, request.body)
			refuse(t, control.Anonymous(), "unauthenticated", request.method, firstPrefix+request.path, request.body)
		})
	}

	// The caller administers the second workspace, so only the identifiers are foreign.
	for _, request := range []struct {
		method string
		path   string
		body   any
	}{
		{get, "/scopes/" + group.ID.String(), nil},
		{patch, "/scopes/" + group.ID.String(), object{"name": "stolen"}},
		{post, "/scopes", object{"parentId": group.ID, "kind": "group", "slug": "a", "name": "A"}},
		{patch, "/environments/" + environment.ID.String(), object{"name": "stolen"}},
		{remove, "/tokens/" + token.ID.String(), nil},
		{remove, "/grants/" + granted.ID.String(), nil},
		{post, "/grants", grant(token.ID, "token", "viewer", second.RootScopeID, nil)},
		{post, "/grants", grant(outsiderID, "user", "viewer", second.RootScopeID, &environment.ID)},
	} {
		t.Run("foreign "+request.method+request.path, func(t *testing.T) {
			refuse(t, outsider, "not_found", request.method, secondPrefix+request.path, request.body)
		})
	}

	listed := read[generated.WorkspacePage](t, outsider, "/workspaces")

	if len(listed.Items) != 1 || listed.Items[0].Slug != "second" {
		t.Fatalf("outsider sees %+v", listed.Items)
	}
}

func TestSchemaRejectsCrossWorkspaceReferences(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	first, firstPrefix := controltest.Tenant(t, root, "first")
	second, secondPrefix := controltest.Tenant(t, root, "second")
	environment := addEnvironment(t, root, firstPrefix, "live")
	group := addScope(t, root, firstPrefix, first.RootScopeID, "group", "group")
	application := addScope(t, root, secondPrefix, second.RootScopeID, "application", "app")

	const target = `INSERT INTO targets (id, workspace_id, application_id, environment_id, replicas, provider)
		VALUES (gen_random_uuid(), $1, $2, $3, 1, 'docker')`

	const secret = "INSERT INTO secrets (id, workspace_id, scope_id, name) VALUES (gen_random_uuid(), $1, $2, 'x')"

	const scope = `INSERT INTO scopes (id, workspace_id, parent_id, kind, slug, name, lineage)
		VALUES ($3, $1, $2, 'group', 'x', 'x', ARRAY[$2, $3]::uuid[])`

	for _, check := range []struct {
		name      string
		statement string
		arguments []any
	}{
		{"foreign parent", scope, []any{second.ID, first.RootScopeID, uuid.New()}},
		{"application as parent", scope, []any{second.ID, application.ID, uuid.New()}},
		{"foreign environment", target, []any{second.ID, application.ID, environment.ID}},
		{"group as application", target, []any{first.ID, group.ID, environment.ID}},
		{"foreign secret scope", secret, []any{first.ID, application.ID}},
	} {
		_, err := control.Pool.Exec(t.Context(), check.statement, check.arguments...)

		if err == nil || !strings.Contains(err.Error(), "23503") {
			t.Errorf("%s: got %v, want a foreign key violation", check.name, err)
		}
	}
}

func TestGrantsAreLimitedByScopeAndEnvironment(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	left := addScope(t, root, prefix, workspace.RootScopeID, "group", "left")
	right := addScope(t, root, prefix, workspace.RootScopeID, "group", "right")
	application := addScope(t, root, prefix, left.ID, "application", "app")
	preview := addEnvironment(t, root, prefix, "preview")
	production := addEnvironment(t, root, prefix, "production")
	member, memberID := addMember(t, control, root, prefix, "member")

	refuse(t, member, "not_found", get, prefix, nil)
	succeed(t, root, 201, post, prefix+"/grants", grant(memberID, "user", "operator", application.ID, &preview.ID))

	ctx := access.Attach(t.Context(), access.Principal{Kind: access.KindUser, ID: memberID})
	unknown := uuid.New()

	for _, check := range []struct {
		name        string
		permission  access.Permission
		scope       uuid.UUID
		environment *uuid.UUID
		code        string
	}{
		{"granted environment", access.DeploymentCreate, application.ID, &preview.ID, ""},
		{"included role", access.ConfigRead, application.ID, &preview.ID, ""},
		{"higher role", access.SecretReveal, application.ID, &preview.ID, "forbidden"},
		{"other environment", access.DeploymentCreate, application.ID, &production.ID, "forbidden"},
		{"every environment", access.ConfigPublish, application.ID, nil, "forbidden"},
		{"ancestor", access.ConfigRead, left.ID, &preview.ID, "forbidden"},
		{"root", access.ConfigRead, uuid.Nil, &preview.ID, "forbidden"},
		{"sibling", access.ConfigRead, right.ID, &preview.ID, "not_found"},
		{"unknown environment", access.ConfigRead, application.ID, &unknown, "not_found"},
	} {
		err := access.Require(ctx, control.Pool, access.Request{
			Workspace: workspace.ID, Permission: check.permission, Scope: check.scope, Environment: check.environment,
		})

		if (check.code == "") != (err == nil) || (err != nil && !strings.HasPrefix(err.Error(), check.code)) {
			t.Errorf("%s: got %v, want %q", check.name, err, check.code)
		}
	}

	var paths []string

	for _, scope := range read[generated.ScopePage](t, member, prefix+"/scopes").Items {
		paths = append(paths, scope.Path)
	}

	if strings.Join(paths, ",") != ",left,left/app" {
		t.Fatalf("member sees scopes %q", paths)
	}

	refuse(t, member, "not_found", get, prefix+"/scopes/"+right.ID.String(), nil)

	statement := `
		SELECT count(*) FROM (VALUES ($1::uuid, $2::uuid), ($1, $3), ($1, NULL), ($4, $2)) AS item (scope, environment)
		WHERE ` + access.Clause("item.scope", "item.environment", 5)

	var count int

	err := control.Pool.QueryRow(
		t.Context(), statement,
		application.ID, preview.ID, production.ID, right.ID, memberID, access.Roles(access.InstanceRead),
	).Scan(&count)

	if err != nil || count != 1 {
		t.Fatalf("the list filter kept %d rows: %v", count, err)
	}

	principal := read[generated.Principal](t, member, "/me")

	if len(principal.Workspaces) != 1 || *principal.Workspaces[0].Grants[0].EnvironmentID != preview.ID {
		t.Fatalf("unexpected effective permissions %+v", principal.Workspaces)
	}
}

func TestGrantsCannotEscalate(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	application := addScope(t, root, prefix, workspace.RootScopeID, "application", "app")
	preview := addEnvironment(t, root, prefix, "preview")
	operator, operatorID := addMember(t, control, root, prefix, "operator")
	limited, limitedID := addMember(t, control, root, prefix, "limited")
	grants := prefix + "/grants"

	succeed(t, root, 201, post, grants, grant(operatorID, "user", "operator", workspace.RootScopeID, nil))
	succeed(t, root, 201, post, grants, grant(limitedID, "user", "admin", application.ID, &preview.ID))

	refuse(t, operator, "forbidden", post, grants, grant(operatorID, "user", "admin", application.ID, nil))
	refuse(t, operator, "forbidden", post, grants, grant(operatorID, "user", "viewer", application.ID, nil))
	refuse(t, operator, "forbidden", post, prefix+"/tokens", object{"name": "x"})
	refuse(t, operator, "forbidden", get, grants, nil)
	refuse(t, operator, "forbidden", post, "/workspaces", object{"slug": "x", "name": "X"})

	refuse(t, limited, "forbidden", post, grants, grant(limitedID, "user", "admin", application.ID, nil))
	refuse(t, limited, "forbidden", post, grants,
		grant(limitedID, "user", "viewer", workspace.RootScopeID, &preview.ID))
	refuse(t, limited, "forbidden", post, prefix+"/members", object{"email": "root@example.com"})
	refuse(t, limited, "forbidden", patch, prefix+"/scopes/"+application.ID.String(), object{"name": "x"})
	succeed(t, limited, 201, post, grants, grant(operatorID, "user", "admin", application.ID, &preview.ID))
	refuse(t, limited, "grant_exists", post, grants, grant(operatorID, "user", "admin", application.ID, &preview.ID))

	if visible := read[generated.GrantPage](t, limited, grants); len(visible.Items) != 2 {
		t.Fatalf("a limited administrator sees %d grants", len(visible.Items))
	}

	for _, held := range read[generated.GrantPage](t, root, grants+"?subjectId="+operatorID.String()).Items {
		if held.ScopeID == workspace.RootScopeID {
			refuse(t, limited, "forbidden", remove, grants+"/"+held.ID.String(), nil)
		}
	}
}

func TestWorkspaceKeepsAnAdministrator(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	rootPath := prefix + "/members/" + read[generated.Principal](t, root, "/me").ID.String()
	grantPath := prefix + "/grants/" + read[generated.GrantPage](t, root, prefix+"/grants").Items[0].ID.String()

	refuse(t, root, "last_administrator", remove, grantPath, nil)
	refuse(t, root, "last_administrator", remove, rootPath, nil)

	other, otherID := addMember(t, control, root, prefix, "other")

	succeed(t, root, 201, post, prefix+"/grants", grant(otherID, "user", "admin", workspace.RootScopeID, nil))

	var group sync.WaitGroup

	statuses := make([]int, 2)

	group.Go(func() {
		statuses[0] = root.Send(t, remove, prefix+"/members/"+otherID.String(), nil).Status
	})
	group.Go(func() {
		statuses[1] = other.Send(t, remove, rootPath, nil).Status
	})
	group.Wait()

	if (statuses[0] == 204) == (statuses[1] == 204) {
		t.Fatalf("concurrent removals returned %v", statuses)
	}
}

func TestMovingAScopeMovesItsSubtree(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	left := addScope(t, root, prefix, workspace.RootScopeID, "group", "left")
	right := addScope(t, root, prefix, workspace.RootScopeID, "group", "right")
	inner := addScope(t, root, prefix, left.ID, "group", "inner")
	application := addScope(t, root, prefix, inner.ID, "application", "app")
	member, memberID := addMember(t, control, root, prefix, "member")
	path := prefix + "/scopes/"

	succeed(t, root, 201, post, prefix+"/grants", grant(memberID, "user", "admin", right.ID, nil))
	refuse(t, member, "not_found", get, path+application.ID.String(), nil)
	refuse(t, member, "not_found", patch, path+inner.ID.String(), object{"parentId": right.ID})

	refuse(t, root, "scope_cycle", patch, path+left.ID.String(), object{"parentId": inner.ID})
	refuse(t, root, "scope_cycle", patch, path+left.ID.String(), object{"parentId": left.ID})
	refuse(t, root, "invalid_parent", patch, path+left.ID.String(), object{"parentId": application.ID})
	refuse(t, root, "root_scope", patch, path+workspace.RootScopeID.String(), object{"name": "x"})
	refuse(t, root, "slug_taken", post, prefix+"/scopes",
		object{"parentId": left.ID, "kind": "group", "slug": "inner", "name": "x"})

	succeed(t, root, 200, patch, path+inner.ID.String(), object{"parentId": right.ID, "slug": "moved"})

	moved := read[generated.Scope](t, member, path+application.ID.String())

	if moved.Path != "right/moved/app" || *moved.ParentID != inner.ID {
		t.Fatalf("unexpected scope %+v", moved)
	}

	// The member administers the current parent but not the destination.
	refuse(t, member, "not_found", patch, path+inner.ID.String(), object{"parentId": left.ID})
}

func TestScopeListPagesWithoutGapsOrRepeats(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	parent := workspace.RootScopeID

	for index := range 7 {
		scope := addScope(t, root, prefix, parent, "group", fmt.Sprintf("scope-%d", index))

		if index%2 == 0 {
			parent = scope.ID
		}
	}

	seen := map[uuid.UUID]bool{}
	cursor := ""

	for {
		page := read[generated.ScopePage](t, root, prefix+"/scopes?limit=3&cursor="+cursor)

		for _, scope := range page.Items {
			if seen[scope.ID] || (scope.ParentID != nil && !seen[*scope.ParentID]) {
				t.Fatalf("scope %q was repeated or preceded its parent", scope.Path)
			}

			seen[scope.ID] = true
		}

		if page.NextCursor == nil {
			break
		}

		cursor = *page.NextCursor
	}

	if len(seen) != 8 {
		t.Fatalf("listed %d scopes", len(seen))
	}
}
