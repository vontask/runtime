package assets_test

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/assets"
	"github.com/vontask/runtime/internal/control/governance"
)

// slowStore finishes an object only after its caller has gone.
type slowStore struct {
	asset.Store
	leave context.CancelFunc
	seen  error
}

func (store *slowStore) Finish(ctx context.Context, whole asset.Whole) error {
	store.leave()
	store.seen = ctx.Err()

	return store.Store.Finish(ctx, whole)
}

func TestCompletionOutlivesItsCaller(t *testing.T) {
	f := newFixture(t)
	content := generate(1, 1000)
	upload := f.begin(t, f.root, f.left, "plugin.jar", content)

	if status, _, _ := f.write(t, f.root, upload.ID, 0, content); status != 200 {
		t.Fatalf("the part returned %d", status)
	}

	var author uuid.UUID

	check(t, f.control.Pool.QueryRow(t.Context(), "SELECT author_id FROM asset_uploads WHERE id = $1", upload.ID).Scan(&author))

	local, err := asset.NewLocal(f.directory)
	check(t, err)

	ctx, leave := context.WithCancel(access.Attach(t.Context(), access.Principal{Kind: access.KindUser, ID: author, Name: "Owner"}))

	defer leave()

	store := &slowStore{Store: local, leave: leave}
	handler := assets.NewHandler(f.control.Pool, shelf{store}, limit, governance.Gate{}, slog.New(slog.DiscardHandler))

	handler.CompleteUpload(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, post, "/", nil), f.workspace.ID, upload.ID)

	if ctx.Err() == nil || store.seen != nil {
		t.Fatalf("the caller left: %v, storage saw %v", ctx.Err(), store.seen)
	}

	if version := f.complete(t, f.root, upload.ID); version.Version != 1 || !version.Available {
		t.Fatalf("the repeated request returned %+v", version)
	}
}
