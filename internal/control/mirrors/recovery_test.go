package mirrors_test

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func (estate *estate) recovery(t *testing.T, id uuid.UUID, state generated.MirrorRecoveryState) generated.MirrorRecovery {
	t.Helper()

	var found generated.MirrorRecovery

	eventually(t, func() string {
		return fmt.Sprintf("a recovery that is %s, got %s", state, encode(found))
	}, func() bool {
		found = controltest.Expect[generated.MirrorRecovery](
			t, estate.root, 200, get, estate.path+"-recoveries/"+id.String(), nil,
		)

		return found.State == state
	})

	return found
}

func (estate *estate) items(t *testing.T, id uuid.UUID, query string) []generated.MirrorRecoveryItem {
	t.Helper()

	return controltest.Expect[struct {
		Items []generated.MirrorRecoveryItem
	}](t, estate.root, 200, get, estate.path+"-recoveries/"+id.String()+"/items?limit=100"+query, nil).Items
}

func (estate *estate) plan(t *testing.T, body object) generated.MirrorRecovery {
	t.Helper()

	return controltest.Expect[generated.MirrorRecovery](t, estate.root, 201, post, estate.path+"-recoveries", body)
}

// resolved is the effective configuration without what names this installation: IDs, revisions, and digests over them.
func (estate *estate) resolved(t *testing.T, application uuid.UUID, environment uuid.UUID) string {
	t.Helper()

	query := "?environmentId=" + environment.String()
	path := estate.prefix + "/applications/" + application.String() + "/effective"
	effective := controltest.Expect[generated.Effective](t, estate.root, 200, get, path+query, nil)

	var lines []string

	for _, file := range effective.Files {
		line := fmt.Sprintf("%s %s %d %t %t", file.Path, file.Digest, file.Size, file.Executable, file.Template)

		for _, origin := range file.Provenance {
			line += " " + string(origin.Kind)
		}

		lines = append(lines, line)
	}

	for _, variable := range effective.Variables {
		line := "variable " + variable.Name

		if variable.Source.Literal != nil {
			line += " = " + *variable.Source.Literal
		}

		if variable.Source.Secret != nil {
			line += " from a secret"
		}

		lines = append(lines, line)
	}

	workload, err := json.Marshal(effective.Workload)

	if err != nil {
		t.Fatal(err)
	}

	identifiers := regexp.MustCompile(`[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}`)

	return strings.Join(append(lines, identifiers.ReplaceAllString(string(workload), "ID")), "\n")
}

func (estate *estate) find(t *testing.T, slug string) uuid.UUID {
	t.Helper()

	var id uuid.UUID

	err := estate.control.Pool.QueryRow(t.Context(), `
		SELECT id FROM scopes WHERE workspace_id = $1 AND slug = $2 AND deleted_at IS NULL`, estate.workspace.ID, slug,
	).Scan(&id)

	if err != nil {
		t.Fatalf("find %s: %v", slug, err)
	}

	return id
}

// Everything beneath the holder uses one asset, so one upload where it was held has to satisfy all of it.
func TestRecoveryExpectsAssetsWhereTheyWereHeld(t *testing.T) {
	host := serveGit(t)
	target := host.create(t, "main")
	source := open(t, host)
	asset := source.upload(t, source.network, "shared.jar", []byte("shared content"))

	source.publish(t, object{
		"scopeId": source.lobby, "kind": "asset", "path": "plugins/shared.jar",
		"asset": object{"id": asset.AssetID, "version": asset.Version},
	})
	source.connect(t, target)
	source.reach(t, generated.MirrorCurrent)

	fresh := vacant(t, host, target)
	plan := fresh.recovery(t, fresh.plan(t, object{}).ID, generated.MirrorRecoverySucceeded)
	missing := fresh.items(t, plan.ID, "&status=missing")

	if len(missing) != 1 || missing[0].ScopePath != "network" {
		t.Errorf("got the missing items %s", encode(missing))
	}
}

// vacant is a fresh installation with an empty workspace and a disabled mirror of the repository.
func vacant(t *testing.T, host *host, repository *repository) *estate {
	t.Helper()

	control := controltest.Start(t, host.trust)

	control.Seeds().Add(gitToken)

	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "recovered")
	estate := &estate{control: control, root: root, workspace: workspace, prefix: prefix, path: prefix + "/mirror"}

	controltest.Expect[any](t, root, 201, post, estate.path, object{
		"url": repository.web(), "credential": tokenCredential(gitToken),
	})

	return estate
}

func TestRecoveryRebuildsConfiguration(t *testing.T) {
	host := serveGit(t)
	target := host.create(t, "main")
	source := open(t, host)

	source.furnish(t)
	source.publish(t, file(source.lobby, "second.txt", "second\n"))
	source.connect(t, target)
	source.reach(t, generated.MirrorCurrent)

	expected := source.resolved(t, source.lobby, source.production)
	fresh := vacant(t, host, target)
	plan := fresh.recovery(t, fresh.plan(t, object{}).ID, generated.MirrorRecoverySucceeded)

	if !plan.DryRun || plan.Source == nil || plan.Source.WorkspaceID != source.workspace.ID || plan.Source.Revision != 2 {
		t.Errorf("got the plan %s", encode(plan))
	}

	if count := fresh.count(t, "SELECT count(*) FROM scopes"); count != 1 {
		t.Fatalf("a plan left %d scopes", count)
	}

	missing := fresh.items(t, plan.ID, "&status=missing")
	names := map[string]generated.MirrorRecoveryItem{}

	for _, item := range missing {
		names[item.Name] = item
	}

	if len(missing) != 3 || names["database"].Kind != "secret" || names["api.token"].Kind != "secret" ||
		names["plugin.jar"].Kind != "asset" || names["plugin.jar"].Digest == nil {
		t.Fatalf("got the missing items %s", encode(missing))
	}

	controltest.Expect[any](t, fresh.root, 200, post, fresh.path+"-recoveries/"+plan.ID.String()+"/execute", nil)

	waiting := fresh.recovery(t, plan.ID, generated.MirrorRecoveryWaiting)

	if waiting.Missing != 3 || waiting.DraftID != nil {
		t.Errorf("got %s", encode(waiting))
	}

	network, lobby := fresh.find(t, "network"), fresh.find(t, "lobby")

	fresh.secret(t, network, "database", secretValue)
	fresh.secret(t, lobby, "api.token", plantedValue+"-rotated")
	fresh.upload(t, network, "plugin.jar", []byte("binary content of a plugin"))
	controltest.Expect[any](t, fresh.root, 200, post, fresh.path+"-recoveries/"+plan.ID.String()+"/resume", object{})

	done := fresh.recovery(t, plan.ID, generated.MirrorRecoverySucceeded)

	if done.DraftID == nil || done.Missing != 0 || done.Failed != 0 {
		t.Fatalf("got %s with %s", encode(done), encode(fresh.items(t, plan.ID, "")))
	}

	if revision := fresh.count(t, "SELECT revision FROM workspaces"); revision != 0 {
		t.Fatalf("the recovery published revision %d without a review", revision)
	}

	controltest.Expect[generated.Revision](
		t, fresh.root, 201, post, fresh.prefix+"/drafts/"+done.DraftID.String()+"/publish", object{},
	)

	var production uuid.UUID

	if err := fresh.control.Pool.QueryRow(t.Context(), "SELECT id FROM environments").Scan(&production); err != nil {
		t.Fatal(err)
	}

	// The withheld literal became a reference to a secret, and everything else is equal.
	expected = strings.ReplaceAll(expected, "api.token = "+plantedValue, "api.token from a secret")

	if got := fresh.resolved(t, lobby, production); got != expected {
		t.Errorf("recovered\n%s\ninstead of\n%s", got, expected)
	}

	// The same branch continues after a person has accepted that another workspace writes to it.
	controltest.Expect[any](t, source.root, 200, patch, source.path, object{"enabled": false})
	controltest.Expect[any](t, fresh.root, 200, patch, fresh.path, object{"enabled": true})

	diverged := fresh.reach(t, generated.MirrorDiverged)

	if diverged.Divergence.Code != "other_workspace" || !diverged.Divergence.Acceptable {
		t.Fatalf("got %s", encode(diverged))
	}

	before := target.head(t)

	controltest.Expect[any](t, fresh.root, 200, post, fresh.path+"/accept", object{"commit": before})
	fresh.reach(t, generated.MirrorCurrent)

	if target.git(t, "merge-base", before, "main") != before {
		t.Error("the earlier history is gone")
	}

	target.git(t, "fsck", "--strict")

	if everything := target.everything(t); strings.Contains(everything, secretValue) || strings.Contains(everything, plantedValue) {
		t.Error("the repository holds a secret value")
	}
}

func TestRecoveryLeavesMissingEntriesOut(t *testing.T) {
	host := serveGit(t)
	target := host.create(t, "main")
	source := open(t, host)

	source.furnish(t)
	source.connect(t, target)
	source.reach(t, generated.MirrorCurrent)

	fresh := vacant(t, host, target)
	recovery := fresh.plan(t, object{"dryRun": false})

	fresh.recovery(t, recovery.ID, generated.MirrorRecoveryWaiting)
	controltest.Expect[any](t, fresh.root, 200, post, fresh.path+"-recoveries/"+recovery.ID.String()+"/resume",
		object{"skipMissing": true})

	done := fresh.recovery(t, recovery.ID, generated.MirrorRecoverySucceeded)
	skipped := fresh.items(t, recovery.ID, "&kind=entry&status=skipped")

	if done.DraftID == nil || len(skipped) != 3 {
		t.Errorf("got %s with the skipped entries %s", encode(done), encode(skipped))
	}
}

func TestRecoveryNeedsAnEmptyWorkspace(t *testing.T) {
	host := serveGit(t)
	target := host.create(t, "main")
	estate := open(t, host)

	estate.publish(t, file(estate.lobby, "a.txt", "a\n"))
	estate.connect(t, target)
	estate.reach(t, generated.MirrorCurrent)
	controltest.Refuse(t, estate.root, "mirror_enabled", post, estate.path+"-recoveries", object{})
	controltest.Expect[any](t, estate.root, 200, patch, estate.path, object{"enabled": false})

	response := estate.root.Send(t, post, estate.path+"-recoveries", object{})

	if response.Status != 409 {
		t.Errorf("a recovery over existing configuration got the status %d: %s", response.Status, response.Body)
	}
}

func TestEditedCommitIsNotRecovered(t *testing.T) {
	host := serveGit(t)
	target := host.create(t, "main")
	source := open(t, host)

	source.publish(t, file(source.lobby, "a.txt", "a\n"))
	source.connect(t, target)
	source.reach(t, generated.MirrorCurrent)
	controltest.Expect[any](t, source.root, 200, patch, source.path, object{"enabled": false})
	target.intrude(t, "scopes/children/network/children/lobby/general/files/a.txt", "forged\n")

	fresh := vacant(t, host, target)
	failed := fresh.recovery(t, fresh.plan(t, object{}).ID, generated.MirrorRecoveryFailed)

	if failed.Code == nil || *failed.Code != "mirror_invalid" || !strings.Contains(*failed.Message, "a.txt") {
		t.Errorf("got %s", encode(failed))
	}

	// The commit before it is intact and can still be chosen.
	good := target.git(t, "rev-parse", "main^")
	plan := fresh.recovery(t, fresh.plan(t, object{"commit": good}).ID, generated.MirrorRecoverySucceeded)

	if plan.Commit == nil || *plan.Commit != good {
		t.Errorf("got %s", encode(plan))
	}
}
