package assets_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/assets"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/governance"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
	"github.com/vontask/runtime/internal/control/storage"
	"github.com/vontask/runtime/internal/control/transfers"
)

const (
	get    = http.MethodGet
	post   = http.MethodPost
	put    = http.MethodPut
	remove = http.MethodDelete

	limit = 64 << 20

	partSize = 16 << 20
)

type object = map[string]any

// shelf is the store of the server that the test runs, without the checks that the server makes.
type shelf struct {
	asset.Store
}

func (shelf shelf) Assigned() bool {
	return true
}

func (shelf shelf) Assign(ctx context.Context) (storage.Place, error) {
	return shelf.Find(ctx, settings.ProfileAssets)
}

func (shelf shelf) Find(_ context.Context, profile string) (storage.Place, error) {
	return storage.Place{Store: shelf.Store, Profile: profile}, nil
}

// fixture is a workspace with applications left and right and one environment.
type fixture struct {
	control   *controltest.Control
	root      *controltest.Caller
	directory string
	// handler shares the server's database and storage, so that a test decides when collection runs.
	handler     *assets.Handler
	core        *transfers.Handler
	workspace   generated.Workspace
	prefix      string
	base        uuid.UUID
	left, right uuid.UUID
	environment uuid.UUID
}

func newFixture(t *testing.T) *fixture {
	t.Helper()

	directory := t.TempDir()
	control := controltest.Start(t, func(configured *settings.Settings) {
		configured.Assets = settings.Assets{Directory: directory, Limit: limit}
	})
	store, err := asset.NewLocal(directory)
	check(t, err)

	f := &fixture{control: control, root: control.Setup(t), directory: directory}
	f.handler, f.core = share(control, shelf{store}, limit)

	return f.tenant(t, "main")
}

// share returns handlers that use the server's database and storage.
func share(control *controltest.Control, shelf assets.Shelf, limit int64) (*assets.Handler, *transfers.Handler) {
	logger := slog.New(slog.DiscardHandler)
	core := transfers.NewHandler(control.Pool, transfers.Options{
		Limits: transfers.Defaults(), Logger: logger,
		Masters: func() ([][]byte, error) { return [][]byte{make([]byte, 32)}, nil },
	})

	return assets.NewHandler(control.Pool, shelf, limit, governance.Gate{}, core, nil, logger), core
}

func (f *fixture) tenant(t *testing.T, slug string) *fixture {
	t.Helper()

	other := *f
	other.workspace, other.prefix = controltest.Tenant(t, f.root, slug)
	other.base = other.workspace.RootScopeID
	other.left = other.scope(t, "left")
	other.right = other.scope(t, "right")
	other.environment = controltest.Expect[generated.Environment](
		t, f.root, 201, post, other.prefix+"/environments", object{"slug": "live", "name": "Live"},
	).ID

	return &other
}

func (f *fixture) scope(t *testing.T, slug string) uuid.UUID {
	t.Helper()

	body := object{"parentId": f.base, "kind": "application", "slug": slug, "name": slug}

	return controltest.Expect[generated.Scope](t, f.root, 201, post, f.prefix+"/scopes", body).ID
}

func (f *fixture) member(t *testing.T, name string, role string, scope uuid.UUID) *controltest.Caller {
	t.Helper()

	email := name + "@example.com"
	created := controltest.Expect[generated.Member](t, f.root, 201, post, f.prefix+"/members",
		object{"email": email, "name": name, "password": controltest.Password})

	controltest.Expect[any](t, f.root, 201, post, f.prefix+"/grants",
		object{"subjectId": created.UserID, "subjectKind": "user", "role": role, "scopeId": scope})

	return f.control.Enter(t, email)
}

func check(t testing.TB, err error) {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}
}

func generate(seed byte, size int) []byte {
	content := make([]byte, size)
	_, _ = rand.NewChaCha8([32]byte{seed}).Read(content)

	return content
}

func digest(content []byte) string {
	sum := sha256.Sum256(content)

	return hex.EncodeToString(sum[:])
}

// begin starts an upload of the content under a name.
func (f *fixture) begin(t testing.TB, caller *controltest.Caller, scope uuid.UUID, name string, content []byte) generated.Upload {
	t.Helper()

	return controltest.Expect[generated.Upload](t, caller, 201, post, f.prefix+"/uploads",
		object{"scopeId": scope, "name": name, "digest": digest(content), "size": len(content)})
}

// write sends one part and returns the status, the upload, and the error code.
func (f *fixture) write(
	t testing.TB, caller *controltest.Caller, id uuid.UUID, offset int64, content []byte,
) (int, generated.Upload, generated.ErrorDetail) {
	t.Helper()

	address := fmt.Sprintf("%s/api/v1%s/uploads/%s/content?offset=%d", f.control.URL, f.prefix, id, offset)
	request, err := http.NewRequestWithContext(t.Context(), put, address, bytes.NewReader(content))
	check(t, err)
	caller.Authorise(request)
	request.Header.Set("Content-Type", "application/octet-stream")
	response, err := http.DefaultClient.Do(request)
	check(t, err)

	defer response.Body.Close()

	received, err := io.ReadAll(response.Body)
	check(t, err)

	var upload generated.Upload
	var failure generated.ErrorBody

	_ = json.Unmarshal(received, &upload)
	_ = json.Unmarshal(received, &failure)

	return response.StatusCode, upload, failure.Error
}

func (f *fixture) complete(t testing.TB, caller *controltest.Caller, id uuid.UUID) generated.AssetVersion {
	t.Helper()

	return controltest.Expect[generated.AssetVersion](
		t, caller, 201, post, f.prefix+"/uploads/"+id.String()+"/complete", nil,
	)
}

func (f *fixture) upload(t testing.TB, scope uuid.UUID, name string, content []byte) generated.AssetVersion {
	t.Helper()

	upload := f.begin(t, f.root, scope, name, content)

	for upload.Received < upload.Size {
		status, next, failure := f.write(
			t, f.root, upload.ID, upload.Received, content[upload.Received:min(upload.Size, upload.Received+upload.PartSize)],
		)

		if status != 200 {
			t.Fatalf("part at %d: status %d: %+v", upload.Received, status, failure)
		}

		upload = next
	}

	return f.complete(t, f.root, upload.ID)
}

func (f *fixture) draft(t testing.TB, changes ...object) string {
	t.Helper()

	draft := controltest.Expect[generated.Draft](t, f.root, 201, post, f.prefix+"/drafts", object{"title": "Draft"})
	path := f.prefix + "/drafts/" + draft.ID.String()

	for _, change := range changes {
		controltest.Expect[generated.Change](t, f.root, 200, put, path+"/changes", change)
	}

	return path
}

func (f *fixture) publish(t testing.TB, changes ...object) {
	t.Helper()

	controltest.Expect[any](t, f.root, 201, post, f.draft(t, changes...)+"/publish", object{})
}

func (f *fixture) release(t testing.TB, application uuid.UUID) generated.Release {
	t.Helper()

	return controltest.Expect[generated.Release](t, f.root, 201, post, f.prefix+"/releases",
		object{"applicationId": application, "environmentId": f.environment})
}

func reference(scope uuid.UUID, path string, version generated.AssetVersion, options ...object) object {
	change := object{
		"scopeId": scope, "kind": "asset", "path": path,
		"asset": object{"id": version.AssetID, "version": version.Version},
	}

	for _, option := range options {
		for name, value := range option {
			change[name] = value
		}
	}

	return change
}

func (f *fixture) content(version generated.AssetVersion) string {
	return fmt.Sprintf("%s/assets/%s/versions/%d/content", f.prefix, version.AssetID, version.Version)
}

func (f *fixture) execute(t testing.TB, statement string, arguments ...any) {
	t.Helper()

	_, err := f.control.Pool.Exec(t.Context(), statement, arguments...)
	check(t, err)
}

func (f *fixture) count(t testing.TB, statement string, arguments ...any) int {
	t.Helper()

	var count int

	check(t, f.control.Pool.QueryRow(t.Context(), statement, arguments...).Scan(&count))

	return count
}

// stored returns how many finished and staged files storage holds.
func (f *fixture) stored(t testing.TB) (int, int) {
	t.Helper()

	objects, err := filepath.Glob(filepath.Join(f.directory, "objects", "*", "*", "*", "*"))
	check(t, err)
	staged, err := filepath.Glob(filepath.Join(f.directory, "staging", "*"))
	check(t, err)

	return len(objects), len(staged)
}

func (f *fixture) audited(t testing.TB, action string) int {
	t.Helper()

	return f.count(t, "SELECT count(*) FROM audits WHERE action = $1 AND outcome = 'succeeded'", action)
}

func contains(content []byte, text string) bool {
	return strings.Contains(string(content), text)
}
