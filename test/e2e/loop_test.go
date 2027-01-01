//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/patch"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// TestLoopDashboard writes a policy in the browser, reports a live change as the agent, and decides about it in the
// browser.
func TestLoopDashboard(t *testing.T) {
	stack := newStack(t, true)

	stack.web("playwright", "test", "--config", "playwright.live.config.ts", "first-run")

	stack.must(password+"\n", "login", "--email", email, "--workspace", "tidewater")

	stack.token = stack.issue("automation", "admin")

	app := &journey{stack: stack, workspace: "/workspaces/" + stack.must("", "workspace", "get").text("id")}

	app.configure()
	app.enrol()
	app.launch()

	stack.web("playwright", "test", "--config", "playwright.live.config.ts", "loop-policy")

	app.observe("settings.yaml", "title: Storefront\nlimits:\n  players: 50\n", "title: Harbour\nlimits:\n  players: 20\n")

	stack.web("playwright", "test", "--config", "playwright.live.config.ts", "loop-decision")

	changes := app.get(app.workspace + "/loop/changes?state=published").list("items")

	if len(changes) != 1 || changes[0].text("path") != "settings.yaml" {
		t.Fatalf("the published changes are %v", changes)
	}

	app.search()
}

// observe sends what an agent reports about one edited file of the instance. The agent does not detect changes yet.
func (app *journey) observe(path, before, after string) {
	t := app.t

	t.Helper()

	var identity struct {
		Credential string `json:"credential"`
	}

	stored, err := os.ReadFile(filepath.Join(app.stack.directory, "agent", "identity.json"))

	if err != nil {
		t.Fatal(err)
	}

	if err := json.Unmarshal(stored, &identity); err != nil {
		t.Fatal(err)
	}

	format, err := patch.DetectFormat(path)

	if err != nil {
		t.Fatal(err)
	}

	difference, err := patch.DerivePatch(format, []byte(before), []byte(after))

	if err != nil {
		t.Fatal(err)
	}

	operations, err := json.Marshal(difference)

	if err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	instance := app.get(app.workspace + "/instances/" + app.instance)

	encoded, err := json.Marshal(protocol.ObservationBatch{PolicyVersion: 1, Observations: []protocol.Observation{{
		InstanceID: app.instance, Placement: 1, ReleaseID: instance.object("observed").text("releaseId"), At: now,
		Managed: 2, Changes: []protocol.Change{{
			Path: path, Digest: release.HashContent([]byte(after)), Baseline: release.HashContent([]byte(before)),
			Size: int64(len(after)), Form: protocol.FormPatch, Patch: operations, First: now, Latest: now, Count: 1,
			Origin: protocol.Origin{Kind: "unknown"},
		}},
	}}})

	if err != nil {
		t.Fatal(err)
	}

	request, err := http.NewRequestWithContext(
		app.ctx, http.MethodPost, app.address+protocol.PathObservations, bytes.NewReader(encoded),
	)

	if err != nil {
		t.Fatal(err)
	}

	request.Header.Set(protocol.HeaderVersion, strconv.Itoa(protocol.Version))
	request.Header.Set("Authorization", "Bearer "+identity.Credential)
	request.Header.Set("Content-Type", "application/json")

	response, err := http.DefaultClient.Do(request)

	if err != nil {
		t.Fatal(err)
	}

	defer response.Body.Close()

	var receipt protocol.ObservationReceipt

	if err := json.NewDecoder(response.Body).Decode(&receipt); err != nil {
		t.Fatal(err)
	}

	if response.StatusCode != http.StatusOK || len(receipt.Accepted) != 1 {
		t.Fatalf("the report returned %d and accepted %v", response.StatusCode, receipt.Accepted)
	}
}
