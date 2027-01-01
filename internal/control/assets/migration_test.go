package assets_test

import (
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/databasetest"
)

// Uploads that began before they were transfers continue where they stopped, and survive a downgrade as well.
func TestUploadsMoveBetweenVersionsOfTheDatabase(t *testing.T) {
	const before = 140

	f := newFixture(t)
	content := generate(3, partSize+1000)
	upload := f.begin(t, f.root, f.left, "world.zip", content)
	published := f.begin(t, f.root, f.left, "plugin.jar", content[:1000])
	expired := f.begin(t, f.root, f.left, "old.jar", content[:2000])

	if status, _, failure := f.write(t, f.root, upload.ID, 0, content[:partSize]); status != 200 {
		t.Fatalf("status = %d: %+v", status, failure)
	}

	if status, _, failure := f.write(t, f.root, published.ID, 0, content[:1000]); status != 200 {
		t.Fatalf("status = %d: %+v", status, failure)
	}

	version := f.complete(t, f.root, published.ID)

	f.control.Stop()

	move := databasetest.Migrations(t, f.control.Pool, goose.MaxVersion)

	move(before, false)

	const old = "SELECT count(*) FROM asset_uploads WHERE id = $1 AND received = $2 AND cardinality(tags) = 1 AND progress IS NOT NULL"

	if f.count(t, old, upload.ID, partSize) != 1 {
		t.Fatal("the downgrade lost what the upload had received")
	}

	f.execute(t, "UPDATE asset_uploads SET expires_at = now() - interval '1 minute' WHERE id = $1", expired.ID)

	move(goose.MaxVersion, true)

	f.control = controltest.Join(t, f.control)
	f.root = f.control.Adopt(f.root)

	if f.count(t, "SELECT count(*) FROM transfers WHERE id = $1 AND state = 'expired'", expired.ID) != 1 {
		t.Fatal("an expired upload came back")
	}

	if again := f.complete(t, f.root, published.ID); again.AssetID != version.AssetID || again.Version != version.Version {
		t.Fatalf("the finished upload became %+v", again)
	}

	if status, _, failure := f.write(t, f.root, upload.ID, partSize, content[partSize:]); status != 200 {
		t.Fatalf("status = %d: %+v", status, failure)
	}

	response := f.root.Send(t, get, f.content(f.complete(t, f.root, upload.ID)), nil)

	if digest(response.Body) != digest(content) {
		t.Fatal("the content differs after the upgrade")
	}

	check(t, f.core.Clean(t.Context()))

	if objects, staged := f.stored(t); objects != 2 || staged != 0 {
		t.Fatalf("storage holds %d objects and %d staged files", objects, staged)
	}
}
