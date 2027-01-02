package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/settings"
)

const (
	// markerName is the object that says which installation owns a prefix.
	markerName = "installation"

	checkName = "checks"
)

var (
	errForeign = errors.New("the key belongs to another purpose")

	errReadonly = errors.New("imports can only be read")
)

// Place is a profile as one purpose sees it. It refuses keys of other purposes, and imports refuse every change.
type Place struct {
	asset.Store

	Profile string

	// Direct says that clients may upload parts themselves. The operator allows it and the self-test proved it safe.
	Direct bool

	// segment starts every new key, or is empty for a profile that the asset settings define.
	segment string
}

// Key returns the key of a new object. The last part must be unique, because keys are never reused.
func (place Place) Key(workspace uuid.UUID, parts ...string) string {
	return path.Join(append([]string{place.segment, workspace.String()}, parts...)...)
}

// place is the only holder of a purpose's credentials for a profile.
type place struct {
	depot *Depot

	profile *profile

	purpose asset.Purpose

	backend asset.Backend

	plain bool

	// mutex protects the fields below.
	mutex sync.Mutex

	// claimed says that the marker was seen to name this installation.
	claimed bool

	report *asset.Report

	// trial allows one self-test at a time, since they share their keys.
	trial sync.Mutex
}

func (place *place) segment() string {
	if place.plain || place.purpose == asset.PurposeImports {
		return ""
	}

	return string(place.purpose)
}

// owns reports whether a key belongs to the purpose. Assets stored before profiles existed begin with the workspace.
func (place *place) owns(key string) bool {
	if key == "" || path.Clean(key) != key || strings.HasPrefix(key, "/") || strings.HasPrefix(key, "..") {
		return false
	}

	if place.purpose == asset.PurposeImports {
		return true
	}

	first, rest, _ := strings.Cut(key, "/")

	if place.purpose == asset.PurposeAssets && place.profile.name == settings.ProfileAssets && uuid.Validate(first) == nil {
		return rest != ""
	}

	second, rest, _ := strings.Cut(rest, "/")

	return first == string(place.purpose) && uuid.Validate(second) == nil && rest != ""
}

// Marker returns the key of the object that says which installation owns a place.
func Marker(segment string) string {
	return path.Join(segment, markerName)
}

// open admits the caller once the profile is where the database expects it and belongs to this installation.
func (place *place) open(ctx context.Context) (Place, error) {
	if err := place.admit(ctx); err != nil {
		return Place{}, err
	}

	place.mutex.Lock()

	defer place.mutex.Unlock()

	return Place{
		Store: fence{place: place}, Profile: place.profile.name, segment: place.segment(),
		Direct: place.profile.direct && proves(place.report),
	}, nil
}

// proves reports whether clients could upload parts to the store without the server seeing them.
func proves(report *asset.Report) bool {
	return report != nil && report.Holds(asset.StepMultipart, asset.StepAbort, asset.StepDigest)
}

// claim compares the marker with this installation, and writes a missing one if it may.
func (place *place) claim(ctx context.Context, write bool) error {
	const limit = 100

	const identify = "SELECT id FROM installation"

	if place.purpose == asset.PurposeImports {
		return place.reach(ctx)
	}

	var id uuid.UUID

	if err := place.depot.pool.QueryRow(ctx, identify).Scan(&id); err != nil {
		return err
	}

	key := Marker(place.segment())

	read := func() ([]byte, error) {
		body, err := place.backend.Open(ctx, key, 0)

		if err != nil {
			return nil, err
		}

		defer body.Close()

		return io.ReadAll(io.LimitReader(body, limit))
	}

	content, err := read()

	if errors.Is(err, asset.ErrMissing) || (place.plain && forbidden(err)) {
		if !write {
			return nil
		}

		if err := place.backend.Save(ctx, key, []byte(id.String())); err != nil {
			return err
		}

		// Another installation may have written its own at the same moment.
		content, err = read()
	}

	if err != nil {
		return err
	}

	if !bytes.Equal(bytes.TrimSpace(content), []byte(id.String())) {
		return fault.New(
			http.StatusServiceUnavailable, "storage_foreign",
			"The prefix of the storage profile "+place.profile.name+" belongs to another installation.",
		)
	}

	return nil
}

// forbidden recognises the answer of Amazon S3 for a missing object when the key cannot list. The settings for assets
// never asked for that permission, so an existing installation may lack it.
func forbidden(err error) bool {
	if err == nil {
		return false
	}

	code, _ := asset.Explain(err, "")

	return code == "forbidden"
}

// reach asks for one listing, because an import has nothing to write and its bucket may have any content.
func (place *place) reach(ctx context.Context) error {
	enough := errors.New("the bucket answered")

	err := place.backend.Walk(ctx, "", func([]string) error {
		return enough
	})

	if errors.Is(err, enough) {
		return nil
	}

	return err
}

// fence passes on only what the purpose may do.
type fence struct {
	place *place
}

func (fence fence) permit(key string, change bool) error {
	if change && fence.place.purpose == asset.PurposeImports {
		return errReadonly
	}

	if !fence.place.owns(key) {
		return errForeign
	}

	return nil
}

func (fence fence) Begin(ctx context.Context, key string) (string, error) {
	if err := fence.permit(key, true); err != nil {
		return "", err
	}

	return fence.place.backend.Begin(ctx, key)
}

func (fence fence) Write(ctx context.Context, part asset.Part, content []byte) (string, error) {
	if err := fence.permit(part.Key, true); err != nil {
		return "", err
	}

	return fence.place.backend.Write(ctx, part, content)
}

func (fence fence) Finish(ctx context.Context, whole asset.Whole) error {
	if err := fence.permit(whole.Key, true); err != nil {
		return err
	}

	return fence.place.backend.Finish(ctx, whole)
}

func (fence fence) Open(ctx context.Context, key string, offset int64) (io.ReadCloser, error) {
	if err := fence.permit(key, false); err != nil {
		return nil, err
	}

	return fence.place.backend.Open(ctx, key, offset)
}

func (fence fence) Measure(ctx context.Context, key string) (int64, error) {
	if err := fence.permit(key, false); err != nil {
		return 0, err
	}

	return fence.place.backend.Measure(ctx, key)
}

func (fence fence) Locate(ctx context.Context, key string, name string) (string, error) {
	if err := fence.permit(key, false); err != nil {
		return "", err
	}

	return fence.place.backend.Locate(ctx, key, name)
}

func (fence fence) Discard(ctx context.Context, key string) error {
	if err := fence.permit(key, true); err != nil {
		return err
	}

	return fence.place.backend.Discard(ctx, key)
}

func (fence fence) Stream(
	ctx context.Context,
	part asset.Part,
	size int64,
	digest string,
	source io.Reader,
) (string, error) {
	if err := fence.permit(part.Key, true); err != nil {
		return "", err
	}

	return fence.place.backend.Stream(ctx, part, size, digest, source)
}

func (fence fence) Sign(ctx context.Context, part asset.Part, size int64, digest string) (asset.Address, error) {
	if err := fence.permit(part.Key, true); err != nil {
		return asset.Address{}, err
	}

	return fence.place.backend.Sign(ctx, part, size, digest)
}

func (fence fence) Survey(ctx context.Context, key string, session string) ([]asset.Stored, error) {
	if err := fence.permit(key, false); err != nil {
		return nil, err
	}

	return fence.place.backend.Survey(ctx, key, session)
}

// Sweep stays below the purpose's own segment, because its credentials may not list anything else.
func (fence fence) Sweep(
	ctx context.Context,
	prefix string,
	before time.Time,
	owned func(ctx context.Context, name string) (bool, error),
) (int, error) {
	if fence.place.purpose == asset.PurposeImports {
		return 0, errReadonly
	}

	return fence.place.backend.Sweep(ctx, path.Join(fence.place.segment(), prefix), before, owned)
}
