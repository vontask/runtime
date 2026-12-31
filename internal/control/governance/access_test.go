package governance_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func (f *fixture) role(t *testing.T, name string, permissions ...string) generated.RoleDefinition {
	t.Helper()

	return expect[generated.RoleDefinition](t, f.root, 201, post, f.prefix+"/roles",
		object{"name": name, "permissions": permissions})
}

// directory adds an identity provider without contacting one.
func (f *fixture) directory(t *testing.T) uuid.UUID {
	t.Helper()

	id := uuid.New()

	f.execute(t, `INSERT INTO identity_providers (id, name, issuer, client_id, groups_claim)
		VALUES ($1, 'Directory', 'https://id.example.com', 'runtime', 'groups')`, id)

	return id
}

func TestRolesAndMappingsNeedApproval(t *testing.T) {
	f := newFixture(t)
	reader := f.role(t, "Reader", "config.read")
	spare := f.role(t, "Spare", "config.read")
	provider := f.directory(t)
	mapping := func(group string) object {
		return object{"providerId": provider, "group": group, "role": "viewer", "scopeId": f.app}
	}

	held := grantBody(f.cat.id, "custom", f.app, nil)
	held["roleId"] = reader.ID

	expect[any](t, f.root, 201, post, f.prefix+"/grants", held)

	existing := expect[generated.GroupMapping](t, f.root, 201, post, f.prefix+"/group-mappings", mapping("staff"))
	mappings := f.prefix + "/group-mappings"
	path := f.prefix + "/roles/" + reader.ID.String()
	wider := object{"version": 1, "permissions": []string{"config.read", "config.write"}}

	f.policy(t, "administration", f.app, asks(1))

	refuse(t, f.root, "approval_required", patch, path, wider)
	refuse(t, f.root, "approval_required", post, mappings, mapping("others"))
	refuse(t, f.root, "approval_required", remove, mappings+"/"+existing.ID.String(), nil)

	// Nobody holds the other role, and a description gives nobody anything.
	expect[any](t, f.root, 200, patch, f.prefix+"/roles/"+spare.ID.String(), wider)

	for _, change := range []object{
		{"action": "role.update", "resourceId": reader.ID, "role": wider},
		{"action": "group_mapping.create", "mapping": mapping("others")},
		{"action": "group_mapping.delete", "resourceId": existing.ID},
	} {
		proposal := f.request(t, f.root, change)

		refuse(t, f.root, "approval_required", post, proposal+"/publish", nil)
		approve(t, f.ben, proposal)

		if response := f.ben.Send(t, post, proposal+"/publish", nil); response.Status != 403 && response.Status != 404 {
			t.Fatalf("%s: a developer got %d: %s", change["action"], response.Status, response.Body)
		}

		expect[any](t, f.root, 200, post, proposal+"/publish", nil)
	}

	if f.count(t, "SELECT count(*) FROM grants WHERE role_id = $1 AND 'config.write' = ANY (authority)", reader.ID) != 1 {
		t.Fatal("the grant did not follow its role")
	}

	if f.count(t, "SELECT count(*) FROM group_mappings WHERE group_name = 'others'") != 1 ||
		f.count(t, "SELECT count(*) FROM group_mappings") != 1 {
		t.Fatal("the mappings did not change as approved")
	}

	expect[any](t, f.root, 200, patch, path, object{"version": 2, "description": "Reads and edits"})
}

// An approval never replaces the permission that the change needs, and an approved role is the version reviewed.
func TestProposalsCannotExceedTheirAuthor(t *testing.T) {
	f := newFixture(t)
	keeper := f.role(t, "Keeper", "access.manage", "config.read")
	provider := f.directory(t)

	f.execute(t, "DELETE FROM grants WHERE user_id = $1", f.ada.id)

	body := grantBody(f.ada.id, "custom", f.base, nil)
	body["roleId"] = keeper.ID

	expect[any](t, f.root, 201, post, f.prefix+"/grants", body)

	for _, change := range []object{
		{"action": "role.update", "resourceId": keeper.ID, "role": object{
			"version": 1, "permissions": []string{"access.manage", "config.read", "secret.reveal"},
		}},
		{"action": "grant.create", "grant": grantBody(f.ada.id, "developer", f.base, nil)},
		{"action": "group_mapping.create", "mapping": object{
			"providerId": provider, "group": "staff", "role": "admin", "scopeId": f.base,
		}},
	} {
		refuse(t, f.ada, "forbidden", post, f.prefix+"/proposals", object{"reason": "Because", "change": change})
	}

	f.policy(t, "administration", f.base, asks(1))

	proposal := f.request(t, f.root, object{"action": "role.update", "resourceId": keeper.ID, "role": object{
		"version": 1, "permissions": []string{"access.manage"},
	}})
	approve(t, f.ben, proposal)
	expect[any](t, f.root, 200, patch, f.prefix+"/roles/"+keeper.ID.String(), object{"version": 1, "name": "Warden"})
	refuse(t, f.root, "role_changed", post, proposal+"/publish", nil)
}
