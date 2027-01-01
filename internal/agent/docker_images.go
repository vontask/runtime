package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/containerd/errdefs"
	access "github.com/moby/moby/api/types/registry"
	"github.com/moby/moby/client"

	"github.com/vontask/runtime/internal/protocol"
)

// Curator is implemented by a provider that pulls images and can remove those again.
type Curator interface {
	// Catalogue names the file that remembers which images the provider pulled. The agent calls it before any other
	// method that takes a context.
	Catalogue(path string)

	// Curate removes the images that the provider pulled, that nothing on the machine uses, that needed does not name,
	// and that were last asked for before limit. It returns their references.
	Curate(ctx context.Context, needed map[string]bool, limit time.Time) ([]string, error)
}

// shelf remembers the images that this agent pulled, by reference. An image that was already present is never on it.
type shelf struct {
	path string

	// mutex is held while an image is acquired or removed, except during the pull itself.
	mutex sync.Mutex
}

type pulled struct {
	// Image is the engine's ID. A reference that points to another image now was changed by somebody else.
	Image string `json:"image"`

	Used time.Time `json:"used"`
}

// Catalogue names the record of pulled images.
func (docker *Docker) Catalogue(path string) {
	docker.shelf.path = path
}

// Identify returns the user that the image names for its processes, which may be a name that only the image can resolve.
func (docker *Docker) Identify(ctx context.Context, image string) (string, error) {
	found, err := docker.engine.ImageInspect(ctx, image)

	if err != nil {
		return "", fmt.Errorf("inspect image %s: %w", image, err)
	}

	if found.Config == nil {
		return "", nil
	}

	return found.Config.User, nil
}

// acquire pulls the image when it is absent. The record is written after the pull, so an interruption in between leaves
// an image that is never removed instead of one that might not be Runtime's.
func (docker *Docker) acquire(ctx context.Context, spec Spec, image string) error {
	present, err := docker.touch(ctx, image)

	if err != nil || present {
		return err
	}

	options := client.ImagePullOptions{}

	if entry := spec.access(image); entry != nil {
		options.RegistryAuth, err = encodeAccess(*entry)

		if err != nil {
			return err
		}
	}

	response, err := docker.engine.ImagePull(ctx, image, options)

	if err != nil {
		return fmt.Errorf("pull image %s: %w", image, err)
	}

	defer response.Close()

	if err := response.Wait(ctx); err != nil {
		return fmt.Errorf("pull image %s: %w", image, err)
	}

	return docker.enter(ctx, image)
}

// touch reports whether the image is present, and postpones its removal.
func (docker *Docker) touch(ctx context.Context, image string) (bool, error) {
	docker.shelf.mutex.Lock()

	defer docker.shelf.mutex.Unlock()

	_, err := docker.engine.ImageInspect(ctx, image)

	if errdefs.IsNotFound(err) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("inspect image %s: %w", image, err)
	}

	held, err := docker.shelf.read()

	if err != nil {
		return false, err
	}

	if entry, exists := held[image]; exists {
		entry.Used = time.Now().UTC()
		held[image] = entry

		return true, docker.shelf.write(held)
	}

	return true, nil
}

func (docker *Docker) enter(ctx context.Context, image string) error {
	docker.shelf.mutex.Lock()

	defer docker.shelf.mutex.Unlock()

	found, err := docker.engine.ImageInspect(ctx, image)

	if err != nil {
		return fmt.Errorf("inspect image %s: %w", image, err)
	}

	held, err := docker.shelf.read()

	if err != nil {
		return err
	}

	held[image] = pulled{Image: found.ID, Used: time.Now().UTC()}

	return docker.shelf.write(held)
}

// Curate removes references and never forces. The engine therefore keeps an image that a container uses, and every other
// reference to it.
func (docker *Docker) Curate(ctx context.Context, needed map[string]bool, limit time.Time) ([]string, error) {
	docker.shelf.mutex.Lock()

	defer docker.shelf.mutex.Unlock()

	held, err := docker.shelf.read()

	if err != nil || len(held) == 0 {
		return nil, err
	}

	containers, err := docker.find(ctx, client.Filters{})

	if err != nil {
		return nil, err
	}

	used := make(map[string]bool, len(containers))

	for _, item := range containers {
		used[item.ImageID] = true
		used[item.Image] = true
	}

	var removed []string
	var failures []error

	for _, image := range slices.Sorted(maps.Keys(held)) {
		entry := held[image]

		if needed[image] || used[image] || used[entry.Image] || entry.Used.After(limit) {
			continue
		}

		found, err := docker.engine.ImageInspect(ctx, image)

		if err == nil && found.ID == entry.Image {
			_, err = docker.engine.ImageRemove(ctx, image, client.ImageRemoveOptions{PruneChildren: true})

			if err == nil {
				removed = append(removed, image)
			}
		}

		// Somebody began to use it, or uses it in a way that the listing does not show.
		if errdefs.IsConflict(err) {
			continue
		}

		if err != nil && !errdefs.IsNotFound(err) {
			failures = append(failures, fmt.Errorf("remove image %s: %w", image, err))

			continue
		}

		delete(held, image)
	}

	return removed, errors.Join(append(failures, docker.shelf.write(held))...)
}

// read requires the caller to hold mutex. Without a readable record, nothing is known to be Runtime's.
func (shelf *shelf) read() (map[string]pulled, error) {
	held := make(map[string]pulled)

	if shelf.path == "" {
		return held, nil
	}

	err := readRecord(shelf.path, &held)

	if errors.Is(err, fs.ErrNotExist) {
		return held, nil
	}

	if errors.Is(err, errCorrupt) {
		return make(map[string]pulled), quarantine(shelf.path, shelf.path)
	}

	if err != nil {
		return nil, fmt.Errorf("read the record of images: %w", err)
	}

	return held, nil
}

func (shelf *shelf) write(held map[string]pulled) error {
	if shelf.path == "" {
		return nil
	}

	if err := writeRecord(shelf.path, held); err != nil {
		return fmt.Errorf("record images: %w", err)
	}

	return nil
}

func encodeAccess(entry protocol.Registry) (string, error) {
	address := entry.Host

	// The oldest registry is known to engines by an address of its own.
	if strings.EqualFold(address, "docker.io") {
		address = "https://index.docker.io/v1/"
	}

	content, err := json.Marshal(access.AuthConfig{
		Username: entry.Username, Password: entry.Password, ServerAddress: address,
	})

	return base64.URLEncoding.EncodeToString(content), err
}
