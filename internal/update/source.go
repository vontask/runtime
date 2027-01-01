package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// listings is how many pages of releases are read. Older releases are of no use to an update.
	listings = 5

	// attempts is how often a download is tried before it fails.
	attempts = 3

	// answering bounds a request for a list or a small file.
	answering = 30 * time.Second
)

// ErrUnavailable marks a release or list of releases that could not be read. Trying again can help.
var ErrUnavailable = errors.New("the releases could not be read")

// ErrMissing means that the source answered and the release lacks the file. It is also an ErrUnavailable.
var ErrMissing = fmt.Errorf("%w: the file does not exist", ErrUnavailable)

// Published is a release as its publisher lists it. Nothing in it has been verified.
type Published struct {
	Version string

	PublishedAt time.Time

	NotesURL string
}

// Source provides the files of releases. What it returns is trusted only after verification.
type Source interface {
	// List returns the published releases in no particular order.
	List(ctx context.Context) ([]Published, error)

	// Open returns a file of a release. The caller closes it.
	Open(ctx context.Context, version string, name string) (io.ReadCloser, error)
}

// Remote reads the releases of the official repository on GitHub, without an account.
type Remote struct {
	client *http.Client
}

// NewRemote uses the proxy that the environment names.
func NewRemote() *Remote {
	return &Remote{client: &http.Client{
		CheckRedirect: func(request *http.Request, previous []*http.Request) error {
			if request.URL.Scheme != "https" {
				return errors.New("a release was redirected to an address without encryption")
			}

			if len(previous) >= 5 {
				return errors.New("a release was redirected too often")
			}

			return nil
		},
	}}
}

// List leaves out drafts and tags that are not versions of Runtime.
func (remote *Remote) List(ctx context.Context) ([]Published, error) {
	const size = 100

	found := []Published{}

	for page := 1; page <= listings; page++ {
		items, count, err := remote.turn(ctx, page, size)

		if err != nil {
			return nil, err
		}

		found = append(found, items...)

		if count < size {
			break
		}
	}

	return found, nil
}

func (remote *Remote) turn(ctx context.Context, page int, size int) ([]Published, int, error) {
	limited, cancel := context.WithTimeout(ctx, answering)

	defer cancel()

	address := "https://api.github.com/repos/" + Repository + "/releases?per_page=" + strconv.Itoa(size) +
		"&page=" + strconv.Itoa(page)

	body, err := remote.request(limited, address, "application/vnd.github+json")

	if err != nil {
		return nil, 0, err
	}

	defer body.Close()

	var listed []struct {
		Tag string `json:"tag_name"`

		Draft bool `json:"draft"`

		PublishedAt time.Time `json:"published_at"`
	}

	if err := json.NewDecoder(io.LimitReader(body, 8*manifestLimit)).Decode(&listed); err != nil {
		return nil, 0, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}

	items := make([]Published, 0, len(listed))

	for _, item := range listed {
		version, err := ParseVersion(strings.TrimPrefix(item.Tag, "v"))

		if item.Draft || err != nil || item.Tag != "v"+version.String() {
			continue
		}

		items = append(items, Published{
			Version: version.String(), PublishedAt: item.PublishedAt,
			NotesURL: "https://github.com/" + Repository + "/releases/tag/" + item.Tag,
		})
	}

	return items, len(listed), nil
}

// Open downloads a file that the release workflow attached to a release.
func (remote *Remote) Open(ctx context.Context, version string, name string) (io.ReadCloser, error) {
	address := "https://github.com/" + Repository + "/releases/download/v" + version + "/" + name

	return remote.request(ctx, address, "application/octet-stream")
}

func (remote *Remote) request(ctx context.Context, address string, accepted string) (io.ReadCloser, error) {
	var failure error

	for attempt := range attempts {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, fmt.Errorf("%w: %w", ErrUnavailable, ctx.Err())
			case <-time.After(time.Duration(attempt) * 2 * time.Second):
			}
		}

		request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, http.NoBody)

		if err != nil {
			return nil, fmt.Errorf("prepare request: %w", err)
		}

		request.Header.Set("Accept", accepted)
		request.Header.Set("User-Agent", "vontask-runtime")

		response, err := remote.client.Do(request)

		if err != nil {
			failure = err

			continue
		}

		if response.StatusCode == http.StatusOK {
			return response.Body, nil
		}

		_ = response.Body.Close()

		if response.StatusCode == http.StatusNotFound {
			return nil, ErrMissing
		}

		failure = fmt.Errorf("GitHub answered %s", response.Status)

		if response.StatusCode < http.StatusInternalServerError {
			break
		}
	}

	return nil, fmt.Errorf("%w: %w", ErrUnavailable, failure)
}

// Folder provides releases that the operator of a machine put there, one directory for each version.
type Folder string

// List returns every version whose directory has a manifest.
func (folder Folder) List(_ context.Context) ([]Published, error) {
	entries, err := os.ReadDir(string(folder))

	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}

	found := []Published{}

	for _, entry := range entries {
		version, err := ParseVersion(entry.Name())

		if err != nil {
			continue
		}

		info, err := os.Stat(filepath.Join(string(folder), entry.Name(), ManifestName))

		if err != nil {
			continue
		}

		found = append(found, Published{Version: version.String(), PublishedAt: info.ModTime().UTC()})
	}

	return found, nil
}

// Open reads a file from the directory of the version.
func (folder Folder) Open(_ context.Context, version string, name string) (io.ReadCloser, error) {
	if path.Base(name) != name {
		return nil, fmt.Errorf("%q is not the name of a release file", name)
	}

	file, err := os.Open(filepath.Join(string(folder), version, name))

	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrMissing
	}

	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}

	return file, nil
}

// Sources asks each source in turn. Files that an operator provided come first, so an isolated machine needs no network.
type Sources []Source

// List combines the releases of every source. It fails when one does, because a shorter list would hide the failure.
func (sources Sources) List(ctx context.Context) ([]Published, error) {
	found := []Published{}

	for _, source := range sources {
		items, err := source.List(ctx)

		if err != nil {
			return nil, err
		}

		for _, item := range items {
			if !slices.ContainsFunc(found, func(known Published) bool { return known.Version == item.Version }) {
				found = append(found, item)
			}
		}
	}

	return found, nil
}

// Open returns the file from the first source that has it.
func (sources Sources) Open(ctx context.Context, version string, name string) (io.ReadCloser, error) {
	failure := ErrUnavailable

	for _, source := range sources {
		file, err := source.Open(ctx, version, name)

		if err == nil {
			return file, nil
		}

		failure = err
	}

	return nil, failure
}
