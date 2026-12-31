//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/governance"
	"github.com/vontask/runtime/internal/control/releases"
	"github.com/vontask/runtime/internal/release"
)

// everywhere applies every file of every application in one workspace, as a loop policy at its root would.
type everywhere struct{ workspace uuid.UUID }

func (everywhere everywhere) List(context.Context, database.Source) ([]uuid.UUID, error) {
	return []uuid.UUID{everywhere.workspace}, nil
}

func (everywhere) Select(
	_ context.Context, _ database.Source, _ uuid.UUID, places []fleet.Place,
) (map[fleet.Place]fleet.Selector, error) {
	selected := map[fleet.Place]fleet.Selector{}

	for _, place := range places {
		selected[place] = func(string) bool { return true }
	}

	return selected, nil
}

// follower is another server's live application on the installation's database. It brings its own answer to where
// policy asks for it, and leaves everything after that to the installation.
func (app *journey) follower() (*fleet.Handler, *pgxpool.Pool) {
	t := app.t

	t.Helper()

	location, err := app.database.ConnectionString(app.ctx, "sslmode=disable")

	if err != nil {
		t.Fatal(err)
	}

	pool, err := pgxpool.New(app.ctx, location)

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(pool.Close)

	load := func(
		ctx context.Context, source database.Source, workspace uuid.UUID, id uuid.UUID,
	) (release.Manifest, string, error) {
		stored, err := releases.LoadManifest(ctx, source, workspace, id)

		return stored.Manifest, stored.Digest, err
	}

	workspace := uuid.MustParse(strings.TrimPrefix(app.workspace, "/workspaces/"))

	return fleet.NewHandler(pool, fleet.Options{
		Loader: load, Reader: configuration.ReadBlob, Gate: governance.Gate{}, Subscriptions: everywhere{workspace},
	}), pool
}

func (app *journey) process() string {
	return app.docker(
		"inspect", "--format", "{{.Id}} {{.State.Pid}} {{.State.StartedAt}} {{.RestartCount}}",
		app.container(app.instance),
	)
}

// TestLiveApplication changes files of a running application, and leaves a change of its definition to people.
func TestLiveApplication(t *testing.T) {
	stack := newStack(t, false)

	stack.administer()

	app := &journey{stack: stack, workspace: "/workspaces/" + stack.must("", "workspace", "get").text("id")}

	app.configure()
	app.enrol()
	app.launch()

	follower, pool := app.follower()
	before := app.process()

	active := func() string {
		return app.must("", "target", "get", application, "--env", environment).text("activeReleaseId")
	}

	first := active()

	app.must("changed\n", "apply", application, "index.txt", "-f", "-")

	app.wait("the revision to be applied", func() (bool, error) {
		return active() != first, follower.ApplyRevisions(app.ctx)
	})

	second := active()

	app.settled(second)
	app.expect("changed\n")

	if after := app.process(); after != before || app.starts() != 1 {
		t.Fatalf("the process was %q and is %q after %d starts", before, after, app.starts())
	}

	// The most recent deployment says what it was and who asked for it.
	deployment := app.must("", "deployment", "list").list("items")[0]

	if deployment["live"] != true || deployment.object("author").text("name") != "Runtime Loop" {
		t.Errorf("the deployment is %v", deployment)
	}

	// This revision changes the same file and what the container runs, so neither part of it arrives.
	definition, err := json.Marshal(workload(1))

	if err != nil {
		t.Fatal(err)
	}

	app.must("", "draft", "create", "Slower")
	app.must(string(definition), "draft", "set", "workload", "Slower", application, "-f", "-")
	app.must("refused\n", "draft", "set", "file", "Slower", application, "index.txt", "-f", "-")
	app.must("", "draft", "publish", "Slower")

	app.wait("the revision to be refused", func() (bool, error) {
		const statement = "SELECT count(*) FROM audits WHERE action = 'target.live_blocked' AND code = 'restart_required'"

		if err := follower.ApplyRevisions(app.ctx); err != nil {
			return false, err
		}

		var refusals int

		err := pool.QueryRow(app.ctx, statement).Scan(&refusals)

		return refusals > 0, err
	})

	app.expect("changed\n")

	if after := app.process(); after != before || active() != second {
		t.Fatalf("the process was %q and is %q, with release %s", before, after, active())
	}

	// A person deploys it, which restarts the application as always.
	if _, result := app.deploy("deploy", application); result.code != 0 {
		t.Fatalf("the ordinary deployment exited %d: %s", result.code, result.errors)
	}

	app.expect("refused\n")

	if app.process() == before {
		t.Error("the ordinary deployment did not replace the container")
	}

	app.search()
}
