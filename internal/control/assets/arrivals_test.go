package assets_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/assets"
)

func TestArrivalReusesOnlyConfirmedObjects(t *testing.T) {
	f := newFixture(t)
	content := []byte("an unverified upload")
	digest := digest(content)
	orphan := uuid.New()

	f.execute(t, `INSERT INTO asset_objects (id, workspace_id, digest, size, profile, key)
		VALUES ($1, $2, $3, $4, $5, $6)`, orphan, f.workspace.ID, digest, len(content), "assets", "objects/"+orphan.String())

	arrival := assets.Arrival{
		Workspace: f.workspace.ID, Scope: f.left, Name: "orphan.jar", Size: int64(len(content)),
		Path: "orphan.jar", Source: "test",
	}
	tx, err := f.control.Pool.Begin(t.Context())
	check(t, err)

	defer func() { _ = tx.Rollback(t.Context()) }()

	if _, held, err := f.handler.ReuseArrival(t.Context(), tx, arrival, digest); err != nil || held {
		t.Fatalf("held = %v, err = %v", held, err)
	}

	check(t, tx.Rollback(t.Context()))

	// A confirmed version does share its content, and does not create another object for it.
	f.execute(t, "DELETE FROM asset_objects WHERE id = $1", orphan)

	f.upload(t, f.left, "confirmed.jar", content)
	tx, err = f.control.Pool.Begin(t.Context())
	check(t, err)

	defer func() { _ = tx.Rollback(t.Context()) }()

	reused := arrival
	reused.Name = "copy.jar"

	published, held, err := f.handler.ReuseArrival(t.Context(), tx, reused, digest)
	check(t, err)

	if !held || published.Version != 1 {
		t.Fatalf("held = %v, published = %+v", held, published)
	}

	check(t, tx.Commit(t.Context()))

	if objects := f.count(t, "SELECT count(*) FROM asset_objects WHERE workspace_id = $1 AND digest = $2 AND discarded_at IS NULL",
		f.workspace.ID, digest); objects != 1 {
		t.Fatalf("objects = %d", objects)
	}
}
