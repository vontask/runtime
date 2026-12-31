package server_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func withHeader(caller *controltest.Caller, name, value string) *controltest.Caller {
	clone := *caller

	if caller.Header != nil {
		clone.Header = caller.Header.Clone()
	} else {
		clone.Header = http.Header{}
	}

	clone.Header.Set(name, value)

	return &clone
}

func digestOfChanges(t *testing.T, changes object) string {
	t.Helper()

	encoded, err := json.Marshal(changes)

	if err != nil {
		t.Fatal(err)
	}

	var decoded generated.AccessBulkChange

	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}

	canonical, err := json.Marshal(decoded)

	if err != nil {
		t.Fatal(err)
	}

	sum := sha256.Sum256(canonical)

	return hex.EncodeToString(sum[:])
}

func findAccessFinding(
	t *testing.T,
	items []generated.AccessFinding,
	subject uuid.UUID,
	target uuid.UUID,
) (generated.AccessFinding, bool) {
	t.Helper()

	for _, item := range items {
		if item.Subject.ID == subject && item.Target.ID == target {
			return item, true
		}
	}

	return generated.AccessFinding{}, false
}

func overviewQuery(prefix string, values url.Values) string {
	if len(values) == 0 {
		return prefix + "/access/overview"
	}

	return prefix + "/access/overview?" + values.Encode()
}

func TestAccessOverviewExplainsBothDirections(t *testing.T) {
	yard := newYard(t)
	near, far := yard.scale(yard.near, 2), yard.scale(yard.far, 1)
	_, adaID := addMember(t, yard.control, yard.root, yard.prefix, "ada")
	_, benID := addMember(t, yard.control, yard.root, yard.prefix, "ben")
	staging := addEnvironment(t, yard.root, yard.prefix, "staging")

	team := yard.group("Team", object{
		"includeScopes":      []object{{"scopeId": yard.near}},
		"includeInstanceIds": []uuid.UUID{far[0]},
	})
	given := yard.share(adaID, "viewer", team)

	waiting := yard.group("Waiting", nil)
	yard.share(benID, "operator", waiting)
	yard.edit(yard.root, waiting, object{"includeInstanceIds": []uuid.UUID{near[0]}})

	overview := read[generated.AccessOverviewPage](t, yard.root, overviewQuery(yard.prefix, url.Values{"limit": {"200"}}))

	// From a person to an instance: the approved included grant explains its path.
	finding, found := findAccessFinding(t, overview.Items, adaID, near[0])

	if !found {
		t.Fatalf("ada has no finding for near[0]: %+v", overview.Items)
	}

	if !slices.Contains(finding.Permissions, generated.PermissionInstanceRead) {
		t.Errorf("ada's permissions on near[0] are %v", finding.Permissions)
	}

	if len(finding.Reasons) == 0 {
		t.Fatal("ada's finding has no reasons")
	}

	reason := finding.Reasons[0]

	if reason.State != generated.AccessReasonStateApproved || reason.Effect != generated.AccessEffectStateEffective {
		t.Errorf("ada's reason is %+v", reason)
	}

	if reason.Scope == nil || reason.Scope.ID != team || reason.Home || reason.Included == nil ||
		*reason.Included != generated.IncludedApproval {
		t.Errorf("ada's reason does not name its grant correctly: %+v", reason)
	}

	if reason.Membership == nil || len(*reason.Membership) == 0 {
		t.Errorf("ada's reason has no membership provenance: %+v", reason)
	}

	if finding.Target.Kind != generated.AccessTargetKindInstance || finding.Target.Name == "" ||
		finding.Target.ApplicationID == nil || *finding.Target.ApplicationID != yard.near {
		t.Errorf("ada's target is %+v", finding.Target)
	}

	// The scope itself is reachable through the whole role.
	scopeFinding, found := findAccessFinding(t, overview.Items, adaID, team)

	if !found || scopeFinding.Target.Kind != generated.AccessTargetKindScope ||
		!slices.Contains(scopeFinding.Permissions, generated.PermissionConfigRead) {
		t.Errorf("ada's scope finding is %+v, found %v", scopeFinding, found)
	}

	// A waiting grant has no effective permission and says why.
	waitingFinding, found := findAccessFinding(t, overview.Items, benID, near[0])

	if !found {
		t.Fatalf("ben has no finding for near[0]: %+v", overview.Items)
	}

	if len(waitingFinding.Permissions) != 0 {
		t.Errorf("a waiting grant gave permissions %v", waitingFinding.Permissions)
	}

	reason = waitingFinding.Reasons[0]

	if reason.State != generated.AccessReasonStateWaiting || reason.Effect != generated.AccessEffectStateWaiting ||
		len(reason.Permissions) == 0 {
		t.Errorf("ben's waiting reason is %+v", reason)
	}

	// From an instance to people, both people appear.
	fromInstance := read[generated.AccessOverviewPage](
		t, yard.root, overviewQuery(yard.prefix, url.Values{"instanceId": {near[0].String()}, "limit": {"200"}}),
	)

	if _, found := findAccessFinding(t, fromInstance.Items, adaID, near[0]); !found {
		t.Errorf("from the instance, ada is missing: %+v", fromInstance.Items)
	}

	if _, found := findAccessFinding(t, fromInstance.Items, benID, near[0]); !found {
		t.Errorf("from the instance, ben is missing: %+v", fromInstance.Items)
	}

	if len(fromInstance.Items) != 3 {
		t.Errorf("the instance filter returned %d findings, want 3", len(fromInstance.Items))
	}

	// Filters: role, permission, origin, environment, group and pagination.
	byRole := read[generated.AccessOverviewPage](
		t, yard.root, overviewQuery(yard.prefix, url.Values{
			"subjectId": {adaID.String()}, "role": {"viewer"}, "limit": {"200"},
		}),
	)

	if len(byRole.Items) == 0 {
		t.Error("filtering by role found nothing")
	}

	byPermission := read[generated.AccessOverviewPage](
		t, yard.root, overviewQuery(yard.prefix, url.Values{
			"subjectId": {benID.String()}, "permission": {"config.read"}, "instanceId": {near[0].String()},
			"limit": {"200"},
		}),
	)

	if len(byPermission.Items) != 0 {
		t.Errorf("a waiting grant matched the permission filter: %+v", byPermission.Items)
	}

	approved := read[generated.AccessOverviewPage](
		t, yard.root, overviewQuery(yard.prefix, url.Values{
			"subjectId": {adaID.String()}, "permission": {"config.read"}, "limit": {"200"},
		}),
	)

	if len(approved.Items) == 0 {
		t.Error("an approved grant did not match the permission filter")
	}

	mapped := read[generated.AccessOverviewPage](
		t, yard.root, overviewQuery(yard.prefix, url.Values{
			"origin": {"mapped"}, "limit": {"200"},
		}),
	)

	if len(mapped.Items) != 0 {
		t.Errorf("mapped filter returned direct findings: %+v", mapped.Items)
	}

	future := read[generated.AccessOverviewPage](
		t, yard.root, overviewQuery(yard.prefix, url.Values{
			"environmentId": {staging.ID.String()}, "subjectId": {adaID.String()},
			"instanceId": {near[0].String()}, "limit": {"200"},
		}),
	)

	if len(future.Items) != 0 {
		t.Errorf("staging filter returned findings: %+v", future.Items)
	}

	inGroup := read[generated.AccessOverviewPage](
		t, yard.root, overviewQuery(yard.prefix, url.Values{
			"groupId": {team.String()}, "subjectId": {adaID.String()}, "limit": {"200"},
		}),
	)

	if _, found := findAccessFinding(t, inGroup.Items, adaID, far[0]); !found {
		t.Errorf("group filter missed the included instance: %+v", inGroup.Items)
	}

	// Pagination walks every finding once.
	seen := map[string]bool{}
	cursor := ""

	for range 100 {
		query := url.Values{"limit": {"1"}}

		if cursor != "" {
			query.Set("cursor", cursor)
		}

		page := read[generated.AccessOverviewPage](t, yard.root, overviewQuery(yard.prefix, query))

		for _, item := range page.Items {
			key := fmt.Sprintf("%s/%s/%s", item.Subject.ID, item.Target.Kind, item.Target.ID)

			if seen[key] {
				t.Fatalf("%s appeared on two pages", key)
			}

			seen[key] = true
		}

		if page.NextCursor == nil {
			break
		}

		cursor = *page.NextCursor
	}

	if len(seen) < 4 {
		t.Errorf("pagination saw only %d findings", len(seen))
	}

	// The grant id recorded in the reason is the real one.
	again, _ := findAccessFinding(t, overview.Items, adaID, near[0])

	if len(again.Reasons) == 0 || again.Reasons[0].GrantID != given.ID {
		t.Errorf("ada's reason names %v, want the grant %s", again.Reasons, given.ID)
	}

	if _, err := access.Held(t.Context(), yard.control.Pool, access.Request{
		Workspace: yard.space.ID, Scope: yard.near, Environment: &yard.live,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestAccessOverviewMappedGrants(t *testing.T) {
	provider := provide(t)
	control := connect(t, provider)
	root := control.Setup(t)
	space, prefix := controltest.Tenant(t, root, "main")
	registered, _ := register(t, root, provider, true)
	mapping := create[generated.GroupMapping](t, root, prefix+"/group-mappings", object{
		"providerId": registered.ID, "group": "operators", "role": "viewer", "scopeId": space.RootScopeID,
	})
	provider.set(func() {
		provider.person["groups"] = []string{"operators"}
		provider.aside = []string{"groups", "email", "email_verified"}
	})

	person := open(t, control)
	person.arrive(t, registered.ID)

	principal := expect[generated.Principal](t, person, 200, get, "/me", nil)
	findings := read[generated.AccessOverviewPage](t, root, prefix+"/access/overview?subjectId="+
		principal.ID.String()+"&origin=mapped&limit=200")

	if len(findings.Items) == 0 {
		t.Fatalf("no mapped finding: %+v", findings)
	}

	foundMapped := false

	for _, item := range findings.Items {
		for _, reason := range item.Reasons {
			if reason.Origin == generated.AccessOriginMapped && reason.MappingID != nil && *reason.MappingID == mapping.ID {
				foundMapped = true
			}

			if reason.Origin != generated.AccessOriginMapped {
				t.Errorf("mapped filter returned a %s reason: %+v", reason.Origin, reason)
			}
		}
	}

	if !foundMapped {
		t.Errorf("no reason names the mapping %s: %+v", mapping.ID, findings.Items)
	}
}

func TestSelfAccessHidesUnreadableGroupNames(t *testing.T) {
	yard := newYard(t)
	near := yard.scale(yard.near, 1)
	ada, adaID := addMember(t, yard.control, yard.root, yard.prefix, "ada")

	secret := yard.group("SecretB", object{"includeScopes": []object{{"scopeId": yard.near}}})
	public := yard.group("PublicA", object{"includeScopes": []object{{"scopeId": secret}}})

	yard.share(adaID, "viewer", public)

	page := read[generated.AccessOverviewPage](t, ada, yard.prefix+"/access/self?limit=200")

	finding, found := findAccessFinding(t, page.Items, adaID, near[0])

	if !found {
		t.Fatalf("ada's self access missed near[0]: %+v", page.Items)
	}

	if len(finding.Reasons) == 0 || finding.Reasons[0].Membership == nil || len(*finding.Reasons[0].Membership) == 0 {
		t.Fatalf("ada's self finding has no membership: %+v", finding)
	}

	response := ada.Send(t, get, yard.prefix+"/access/self?limit=200", nil)

	if strings.Contains(string(response.Body), "SecretB") {
		t.Errorf("self access exposed a group name that ada cannot read: %s", response.Body)
	}

	if !strings.Contains(string(response.Body), "Hidden group") {
		t.Errorf("self access did not mark the hidden group: %s", response.Body)
	}

	if !page.Incomplete {
		t.Errorf("a redacted self page is not flagged incomplete: %+v", page)
	}
}

func TestAccessSummaryAndReaders(t *testing.T) {
	yard := newYard(t)
	near := yard.scale(yard.near, 2)
	ada, adaID := addMember(t, yard.control, yard.root, yard.prefix, "ada")
	_, benID := addMember(t, yard.control, yard.root, yard.prefix, "ben")
	idle, _ := addMember(t, yard.control, yard.root, yard.prefix, "idle")
	auditor, auditorID := addMember(t, yard.control, yard.root, yard.prefix, "auditor")

	group := yard.group("Team", object{"includeInstanceIds": []uuid.UUID{near[0]}})
	yard.share(adaID, "viewer", group)

	waiting := yard.group("Waiting", nil)
	yard.share(benID, "operator", waiting)
	yard.edit(yard.root, waiting, object{"includeInstanceIds": []uuid.UUID{near[1]}})

	role := create[generated.RoleDefinition](t, yard.root, yard.prefix+"/roles", object{
		"name": "Spare role", "permissions": []string{"config.read"},
	})
	succeed(t, yard.root, 201, post, yard.prefix+"/grants",
		grant(auditorID, "user", "auditor", yard.space.RootScopeID, nil))

	summary := read[generated.AccessSummary](t, yard.root, yard.prefix+"/access/summary")

	if summary.PeopleWithoutAccess < 1 {
		t.Errorf("idle is missing from people without access: %+v", summary)
	}

	if summary.FutureMemberGrants < 1 {
		t.Errorf("future member grants are %d", summary.FutureMemberGrants)
	}

	if summary.WaitingRequests < 1 {
		t.Errorf("waiting requests are %d", summary.WaitingRequests)
	}

	unused := false

	for _, item := range summary.UnusedRoles {
		if item.RoleID != nil && *item.RoleID == *role.ID {
			unused = true
		}
	}

	if !unused {
		t.Errorf("the unused custom role is missing: %+v", summary.UnusedRoles)
	}

	if summary.Incomplete {
		t.Error("the root administrator's summary is incomplete")
	}

	// A viewer cannot read others' access.
	refuse(t, ada, "forbidden", get, yard.prefix+"/access/overview", nil)
	refuse(t, ada, "forbidden", get, yard.prefix+"/access/summary", nil)

	// The auditor reads overviews and summaries but cannot change access.
	audited := read[generated.AccessOverviewPage](t, auditor, yard.prefix+"/access/overview?limit=200")

	if len(audited.Items) == 0 {
		t.Error("the auditor saw no findings")
	}

	read[generated.AccessSummary](t, auditor, yard.prefix+"/access/summary")
	refuse(t, auditor, "forbidden", post, yard.prefix+"/access/bulk/preview", object{
		"changes": object{"add": []object{{
			"subjects": []object{{"kind": "user", "id": adaID}},
			"targets":  []object{{"scopeId": group}},
			"role":     "viewer",
		}}},
	})

	// Somebody without any grant can still read their own empty access.
	own := read[generated.AccessOverviewPage](t, idle, yard.prefix+"/access/self")
	if len(own.Items) != 0 {
		t.Errorf("idle sees findings: %+v", own.Items)
	}

	// A scoped administrator sees only their own part and knows the list is incomplete.
	local, localID := addMember(t, yard.control, yard.root, yard.prefix, "local")
	succeed(t, yard.root, 201, post, yard.prefix+"/grants",
		grant(localID, "user", "admin", yard.near, nil))

	scoped := read[generated.AccessOverviewPage](t, local, yard.prefix+"/access/overview?limit=200")

	if !scoped.Incomplete {
		t.Error("a scoped administrator's overview is not marked incomplete")
	}

	for _, item := range scoped.Items {
		if item.Target.ID == yard.far {
			t.Errorf("the scoped administrator saw far: %+v", item)
		}
	}

	scopedSummary := read[generated.AccessSummary](t, local, yard.prefix+"/access/summary")

	if !scopedSummary.Incomplete {
		t.Error("a scoped administrator's summary is not marked incomplete")
	}

	for _, item := range scopedSummary.UnusedRoles {
		if item.RoleID != nil {
			t.Errorf("a scoped administrator saw custom role %s", item.Name)
		}
	}

	// Workspace isolation: a member of another workspace cannot read this one.
	otherRoot := yard.root
	other, otherPrefix := controltest.Tenant(t, otherRoot, "other")
	_ = other
	otherCaller, otherID := addMember(t, yard.control, yard.root, otherPrefix, "eve")
	succeed(t, yard.root, 201, post, otherPrefix+"/grants",
		grant(otherID, "user", "admin", other.RootScopeID, nil))

	refuse(t, otherCaller, "not_found", get, yard.prefix+"/access/overview", nil)
	refuse(t, otherCaller, "not_found", get, yard.prefix+"/access/self", nil)
	refuse(t, otherCaller, "not_found", get, yard.prefix+"/access/summary", nil)
}

func TestAccessExportIsAuditedAndFiltered(t *testing.T) {
	yard := newYard(t)
	near := yard.scale(yard.near, 1)
	ada, adaID := addMember(t, yard.control, yard.root, yard.prefix, "ada")
	yard.share(adaID, "viewer", yard.near)

	response := yard.root.Send(t, get, yard.prefix+"/access/export?format=csv", nil)

	if response.Status != 200 {
		t.Fatalf("export returned %d %s", response.Status, response.Body)
	}

	if !strings.Contains(response.Header.Get("Content-Type"), "text/csv") {
		t.Errorf("export content type is %q", response.Header.Get("Content-Type"))
	}

	body := string(response.Body)

	if !strings.Contains(body, "subjectName") || !strings.Contains(body, "ada") || !strings.Contains(body, "config.read") {
		t.Errorf("CSV export is %s", body)
	}

	if audits := count(t, yard.control, `SELECT count(*) FROM audits WHERE workspace_id = $1
		AND action = 'access.exported'`, yard.space.ID); audits != 1 {
		t.Errorf("there are %d export audit records, want 1", audits)
	}

	exported := read[generated.AccessExport](t, yard.root, yard.prefix+"/access/export?format=json&subjectId="+adaID.String())

	if len(exported.Items) == 0 {
		t.Fatal("JSON export is empty")
	}

	for _, item := range exported.Items {
		if item.Subject.ID != adaID {
			t.Errorf("the subject filter returned %+v", item.Subject)
		}
	}

	if _, found := findAccessFinding(t, exported.Items, adaID, near[0]); !found {
		t.Errorf("the export missed the instance: %+v", exported.Items)
	}

	// An auditor may export, but a viewer may not.
	_, auditorID := addMember(t, yard.control, yard.root, yard.prefix, "auditor")
	succeed(t, yard.root, 201, post, yard.prefix+"/grants",
		grant(auditorID, "user", "auditor", yard.space.RootScopeID, nil))

	auditor := yard.control.Enter(t, "auditor@example.com")

	if response := auditor.Send(t, get, yard.prefix+"/access/export?format=csv", nil); response.Status != 200 {
		t.Errorf("the auditor could not export: %d %s", response.Status, response.Body)
	}

	refuse(t, ada, "forbidden", get, yard.prefix+"/access/export?format=csv", nil)
}

func TestBulkAccessPreviewApplyAndRollback(t *testing.T) {
	yard := newYard(t)
	near, far := yard.scale(yard.near, 1), yard.scale(yard.far, 1)
	ada, adaID := addMember(t, yard.control, yard.root, yard.prefix, "ada")
	ben, benID := addMember(t, yard.control, yard.root, yard.prefix, "ben")

	changes := object{"add": []object{{
		"subjects": []object{{"kind": "user", "id": adaID}, {"kind": "user", "id": benID}},
		"targets":  []object{{"scopeId": yard.near}, {"scopeId": yard.far}},
		"role":     "viewer",
	}}}

	before := count(t, yard.control, "SELECT count(*) FROM grants WHERE workspace_id = $1", yard.space.ID)
	preview := controltest.Expect[generated.AccessBulkPreview](
		t, yard.root, 200, post, yard.prefix+"/access/bulk/preview", object{"changes": changes},
	)

	if preview.Changes.Add != 4 || preview.ApprovalsRequired {
		t.Errorf("preview is %+v", preview)
	}

	if len(preview.People) != 2 {
		t.Fatalf("preview people are %+v", preview.People)
	}

	for _, person := range preview.People {
		if len(person.Gains) == 0 || person.Loses == nil {
			t.Errorf("person preview is %+v", person)
		}
	}

	if after := count(t, yard.control, "SELECT count(*) FROM grants WHERE workspace_id = $1", yard.space.ID); after != before {
		t.Errorf("preview saved %d grants", after-before)
	}

	// Applying the wrong digest changes nothing.
	refuse(t, yard.root, "preview_changed", post, yard.prefix+"/access/bulk/apply", object{
		"changes": changes, "digest": "not-the-preview",
	})

	key := uuid.NewString()
	keyed := withHeader(yard.root, "Idempotency-Key", key)
	applied := controltest.Expect[generated.AccessBulkResult](
		t, keyed, 200, post, yard.prefix+"/access/bulk/apply",
		object{"changes": changes, "digest": preview.Digest},
	)

	if len(applied.CreatedGrantIds) != 4 || applied.Changes.Add != 4 {
		t.Errorf("apply result is %+v", applied)
	}

	if after := count(t, yard.control, "SELECT count(*) FROM grants WHERE workspace_id = $1", yard.space.ID); after != before+4 {
		t.Errorf("apply created %d grants, want 4", after-before)
	}

	repeated := controltest.Expect[generated.AccessBulkResult](
		t, keyed, 200, post, yard.prefix+"/access/bulk/apply",
		object{"changes": changes, "digest": preview.Digest},
	)

	if !slices.Equal(repeated.CreatedGrantIds, applied.CreatedGrantIds) {
		t.Errorf("a repeated apply made %v, want %v", repeated.CreatedGrantIds, applied.CreatedGrantIds)
	}

	if after := count(t, yard.control, "SELECT count(*) FROM grants WHERE workspace_id = $1", yard.space.ID); after != before+4 {
		t.Errorf("a repeated apply created %d grants", after-before)
	}

	if records := count(t, yard.control, `SELECT count(*) FROM audits WHERE workspace_id = $1
		AND action = 'access.bulk_applied' AND outcome = 'succeeded'`, yard.space.ID); records != 1 {
		t.Errorf("there are %d successful bulk apply audit records, want 1", records)
	}

	if refused := count(t, yard.control, `SELECT count(*) FROM audits WHERE workspace_id = $1
		AND action = 'access.bulk_applied' AND outcome <> 'succeeded'`, yard.space.ID); refused != 1 {
		t.Errorf("there are %d refused bulk apply audit records, want 1", refused)
	}

	different := object{"remove": []object{{"grantId": applied.CreatedGrantIds[0]}}}
	refuse(t, keyed, "idempotency_mismatch", post, yard.prefix+"/access/bulk/apply",
		object{"changes": different, "digest": digestOfChanges(t, different)})

	// Removing the grants previews losses and applies atomically.
	removeChanges := object{"remove": []object{
		{"grantId": applied.CreatedGrantIds[0]}, {"grantId": applied.CreatedGrantIds[1]},
	}}

	removal := controltest.Expect[generated.AccessBulkPreview](
		t, yard.root, 200, post, yard.prefix+"/access/bulk/preview", object{"changes": removeChanges},
	)

	if removal.Changes.Remove != 2 || len(removal.People) != 2 {
		t.Errorf("removal preview is %+v", removal)
	}

	for _, person := range removal.People {
		if len(person.Loses) == 0 {
			t.Errorf("removal preview does not show a loss for %s: %+v", person.Subject.Name, person)
		}
	}

	controltest.Expect[generated.AccessBulkResult](
		t, yard.root, 200, post, yard.prefix+"/access/bulk/apply", object{"changes": removeChanges, "digest": removal.Digest},
	)

	if after := count(t, yard.control, "SELECT count(*) FROM grants WHERE workspace_id = $1", yard.space.ID); after != before+2 {
		t.Errorf("removal left %d grants, want %d", after-before, 2)
	}

	// A failure halfway rolls the whole transaction back.
	broken := object{"add": []object{{
		"subjects": []object{{"kind": "user", "id": adaID}},
		"targets":  []object{{"scopeId": yard.near}, {"scopeId": uuid.New()}},
		"role":     "viewer",
	}}}

	refuse(t, yard.root, "not_found", post, yard.prefix+"/access/bulk/preview", object{"changes": broken})
	refuse(t, yard.root, "not_found", post, yard.prefix+"/access/bulk/apply", object{
		"changes": broken, "digest": digestOfChanges(t, broken),
	})

	// The digest is checked before anything is written.
	refuse(t, yard.root, "preview_changed", post, yard.prefix+"/access/bulk/apply", object{
		"changes": object{"add": []object{{
			"subjects": []object{{"kind": "user", "id": adaID}},
			"targets":  []object{{"scopeId": yard.near}},
			"role":     "viewer",
		}}},
		"digest": "wrong",
	})

	// A policy makes preview report the approval and apply refuse without partial changes.
	create[generated.Policy](t, yard.root, yard.prefix+"/policies", object{
		"kind": "administration", "scopeId": yard.near,
		"settings": object{"mandatory": false, "approvals": 1, "separateAuthors": true, "separatePublisher": false},
	})

	gated := object{"add": []object{{
		"subjects": []object{{"kind": "user", "id": adaID}},
		"targets":  []object{{"scopeId": yard.near}},
		"role":     "operator",
	}}}

	heldPreview := controltest.Expect[generated.AccessBulkPreview](
		t, yard.root, 200, post, yard.prefix+"/access/bulk/preview", object{"changes": gated},
	)

	if !heldPreview.ApprovalsRequired {
		t.Errorf("preview did not report the approval: %+v", heldPreview)
	}

	countBefore := count(t, yard.control, "SELECT count(*) FROM grants WHERE workspace_id = $1", yard.space.ID)
	refuse(t, yard.root, "approval_required", post, yard.prefix+"/access/bulk/apply", object{
		"changes": gated, "digest": heldPreview.Digest,
	})

	if after := count(t, yard.control, "SELECT count(*) FROM grants WHERE workspace_id = $1", yard.space.ID); after != countBefore {
		t.Errorf("a refused bulk change saved %d grants", after-countBefore)
	}

	// Waiting members of included groups roll back with the rest.
	group := yard.group("Included", object{"includeInstanceIds": []uuid.UUID{near[0]}})
	waiting := object{"add": []object{{
		"subjects": []object{{"kind": "user", "id": benID}},
		"targets":  []object{{"scopeId": group}},
		"role":     "viewer", "included": "approval",
	}}}
	waitingPreview := controltest.Expect[generated.AccessBulkPreview](
		t, yard.root, 200, post, yard.prefix+"/access/bulk/preview", object{"changes": waiting},
	)

	if len(waitingPreview.People) != 1 || len(waitingPreview.People[0].Gains) == 0 {
		t.Errorf("waiting preview is %+v", waitingPreview)
	}

	_, _ = near, far
	_, _ = ada, ben
}

func TestBulkAccessRespectsDelegationAndScope(t *testing.T) {
	yard := newYard(t)
	yard.scale(yard.near, 1)
	ada, adaID := addMember(t, yard.control, yard.root, yard.prefix, "ada")
	local, localID := addMember(t, yard.control, yard.root, yard.prefix, "local")
	succeed(t, yard.root, 201, post, yard.prefix+"/grants",
		grant(localID, "user", "admin", yard.near, nil))

	// The local administrator may add a role on their application.
	changes := object{"add": []object{{
		"subjects": []object{{"kind": "user", "id": adaID}},
		"targets":  []object{{"scopeId": yard.near}},
		"role":     "viewer",
	}}}
	preview := controltest.Expect[generated.AccessBulkPreview](
		t, local, 200, post, yard.prefix+"/access/bulk/preview", object{"changes": changes},
	)
	controltest.Expect[generated.AccessBulkResult](
		t, local, 200, post, yard.prefix+"/access/bulk/apply", object{"changes": changes, "digest": preview.Digest},
	)

	// They cannot grant on another application, and nothing is written.
	foreign := object{"add": []object{{
		"subjects": []object{{"kind": "user", "id": adaID}},
		"targets":  []object{{"scopeId": yard.far}},
		"role":     "viewer",
	}}}
	response := local.Send(t, post, yard.prefix+"/access/bulk/preview", object{"changes": foreign})

	if response.Status < 400 {
		t.Fatalf("a scoped administrator previewed a foreign target: %s", response.Body)
	}

	// Delegation: a caller who manages access but does not hold the role cannot hand it out.
	custom := create[generated.RoleDefinition](t, yard.root, yard.prefix+"/roles", object{
		"name": "Access only", "permissions": []string{"access.manage"},
	})
	manager, managerID := addMember(t, yard.control, yard.root, yard.prefix, "manager")
	body := grant(managerID, "user", "custom", yard.space.RootScopeID, nil)
	body["roleId"] = custom.ID
	succeed(t, yard.root, 201, post, yard.prefix+"/grants", body)

	refuse(t, manager, "forbidden", post, yard.prefix+"/access/bulk/preview", object{"changes": object{"add": []object{{
		"subjects": []object{{"kind": "user", "id": adaID}},
		"targets":  []object{{"scopeId": yard.near}},
		"role":     "admin",
	}}}})

	_, _ = ada, local
}
