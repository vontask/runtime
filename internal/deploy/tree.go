package deploy

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/vontask/runtime/internal/release"
)

const (
	contentName = "root"

	manifestName = "tree.json"

	workloadName = "workload.json"

	readyName = "READY"

	completeName = "COMPLETE"
)

const (
	// renderer changes whenever the same inputs would produce different files, so older trees are not reused.
	renderer = 2

	// workers bounds concurrent downloads and writes while staging.
	workers = 4

	// reserved prefixes variables that only the agent may supply.
	reserved = "runtime."
)

// Package is a release together with the values that are only known on the agent.
type Package struct {
	// Digest is the manifest digest. An empty digest is not checked.
	Digest string

	Manifest release.Manifest

	// Secrets holds the value of every secret variable by name.
	Secrets map[string]string

	// Builtins holds the reserved variables that describe the instance.
	Builtins map[string]string
}

// Tree is a rendered release beside the live files.
type Tree struct {
	ID string `json:"id"`

	// Inputs identifies the manifest, every variable value, and the renderer that produced the tree.
	Inputs string `json:"inputs"`

	Files []Entry `json:"files"`

	// Workload is the digest of the rendered workload, which may contain secrets and is stored separately.
	Workload string `json:"workload"`

	// Reused is true when Prepare found an existing tree.
	Reused bool `json:"-"`
}

// Prepare downloads and renders a release without touching live files. It returns an existing tree when one was built
// from the same inputs and still verifies.
func (engine *Engine) Prepare(ctx context.Context, source Package) (Tree, error) {
	values, inputs, err := source.resolve()

	if err != nil {
		return Tree{}, err
	}

	names, err := engine.list(treesPath)

	if err != nil {
		return Tree{}, err
	}

	for _, name := range slices.Backward(names) {
		tree, err := engine.read(name)

		if err != nil || tree.Inputs != inputs || engine.verify(tree) != nil {
			continue
		}

		tree.Reused = true

		return tree, nil
	}

	id, err := engine.name()

	if err != nil {
		return Tree{}, err
	}

	tree, err := engine.build(ctx, id, inputs, source.Manifest, values)

	if err != nil {
		// Recovery also removes an unready tree, so a failure here loses nothing.
		_ = engine.state.erase(path.Join(treesPath, id))

		return Tree{}, fmt.Errorf("prepare release: %w", err)
	}

	return tree, nil
}

// Workload returns the tree's workload with its environment substituted. It may contain secrets.
func (engine *Engine) Workload(tree Tree) (release.Workload, error) {
	var workload release.Workload

	content, err := engine.state.root.ReadFile(path.Join(treesPath, tree.ID, workloadName))

	if err != nil {
		return workload, fmt.Errorf("%w: read workload: %w", ErrDamaged, err)
	}

	if release.HashContent(content) != tree.Workload {
		return workload, fmt.Errorf("%w: workload does not match its tree", ErrDamaged)
	}

	if err := json.Unmarshal(content, &workload); err != nil {
		return workload, fmt.Errorf("%w: decode workload: %w", ErrDamaged, err)
	}

	return workload, nil
}

func (engine *Engine) build(
	ctx context.Context,
	id string,
	inputs string,
	manifest release.Manifest,
	values map[string]string,
) (Tree, error) {
	directory := path.Join(treesPath, id)

	if err := engine.state.mkdir(path.Join(directory, contentName)); err != nil {
		return Tree{}, err
	}

	files, err := engine.stage(ctx, path.Join(directory, contentName), manifest.Files, values)

	if err != nil {
		return Tree{}, err
	}

	workload := manifest.Workload
	workload.Environment = maps.Clone(workload.Environment)

	for _, name := range slices.Sorted(maps.Keys(workload.Environment)) {
		content, err := engine.settings.Substitute([]byte(workload.Environment[name]), values)

		if err != nil {
			return Tree{}, fmt.Errorf("%w: environment variable %s: %w", ErrInvalid, name, err)
		}

		workload.Environment[name] = string(content)
	}

	tree := Tree{ID: id, Inputs: inputs, Files: files}
	tree.Workload, err = engine.state.encode(path.Join(directory, workloadName), workload)

	if err != nil {
		return Tree{}, err
	}

	digest, err := engine.state.encode(path.Join(directory, manifestName), tree)

	if err != nil {
		return Tree{}, err
	}

	_, err = engine.state.replace(path.Join(directory, readyName), strings.NewReader(digest), 0o600, "")

	return tree, err
}

func (engine *Engine) stage(
	ctx context.Context,
	directory string,
	files []release.File,
	values map[string]string,
) ([]Entry, error) {
	scope, cancel := context.WithCancel(ctx)

	defer cancel()

	entries := make([]Entry, len(files))
	failures := make([]error, len(files))
	indexes := make(chan int)

	var group sync.WaitGroup

	for range min(workers, len(files)) {
		group.Go(func() {
			for index := range indexes {
				entries[index], failures[index] = engine.render(scope, directory, files[index], values)

				if failures[index] != nil && !errors.Is(failures[index], ErrInvalid) {
					cancel()
				}
			}
		})
	}

	for index := range files {
		if scope.Err() != nil {
			break
		}

		indexes <- index
	}

	close(indexes)

	group.Wait()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// Invalid files do not stop the others, so one attempt names every template that needs fixing.
	failures = slices.DeleteFunc(failures, func(err error) bool { return errors.Is(err, context.Canceled) })

	return entries, errors.Join(failures...)
}

func (engine *Engine) render(
	ctx context.Context,
	directory string,
	file release.File,
	values map[string]string,
) (Entry, error) {
	target := path.Join(directory, file.Path)

	if err := engine.state.mkdir(path.Dir(target)); err != nil {
		return Entry{}, err
	}

	for attempt := 0; ; attempt++ {
		object, err := engine.settings.Objects.Open(ctx, file.Digest, file.Size)

		if err != nil {
			return Entry{}, fmt.Errorf("file %q: %w", file.Path, err)
		}

		entry := Entry{Path: file.Path, Digest: file.Digest, Size: file.Size, Executable: file.Executable}

		if file.Template {
			entry, err = engine.expand(object, target, file, values)
		} else {
			_, err = engine.state.replace(target, object, stateMode(file.Executable), file.Digest)
		}

		err = errors.Join(err, object.Close())

		// Cached content can rot after it was verified, so one mismatch earns a fresh download.
		if errors.Is(err, ErrDamaged) && attempt == 0 {
			engine.settings.Objects.Forget(file.Digest)

			continue
		}

		if err != nil {
			return Entry{}, fmt.Errorf("file %q: %w", file.Path, err)
		}

		return entry, nil
	}
}

func (engine *Engine) expand(
	source io.Reader,
	target string,
	file release.File,
	values map[string]string,
) (Entry, error) {
	content, err := io.ReadAll(source)

	if err != nil {
		return Entry{}, err
	}

	if release.HashContent(content) != file.Digest {
		return Entry{}, fmt.Errorf("%w: cached template does not match its digest", ErrDamaged)
	}

	content, err = engine.settings.Substitute(content, values)

	if err != nil {
		return Entry{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}

	digest, err := engine.state.replace(target, bytes.NewReader(content), stateMode(file.Executable), "")

	return Entry{
		Path:       file.Path,
		Digest:     digest,
		Size:       int64(len(content)),
		Executable: file.Executable,
		Rendered:   true,
	}, err
}

// load returns a tree only when its marker, manifest, workload, and every file still agree.
func (engine *Engine) load(id string) (Tree, error) {
	tree, err := engine.read(id)

	if err != nil {
		return Tree{}, err
	}

	return tree, engine.verify(tree)
}

// read returns a tree whose READY marker matches its manifest. It does not verify file content.
func (engine *Engine) read(id string) (Tree, error) {
	directory := path.Join(treesPath, id)
	ready, err := engine.state.root.ReadFile(path.Join(directory, readyName))

	if err != nil {
		return Tree{}, fmt.Errorf("%w: read marker of tree %s: %w", ErrDamaged, id, err)
	}

	content, err := engine.state.root.ReadFile(path.Join(directory, manifestName))

	if err != nil {
		return Tree{}, fmt.Errorf("%w: read manifest of tree %s: %w", ErrDamaged, id, err)
	}

	if release.HashContent(content) != string(ready) {
		return Tree{}, fmt.Errorf("%w: manifest of tree %s does not match its marker", ErrDamaged, id)
	}

	var tree Tree

	if err := json.Unmarshal(content, &tree); err != nil {
		return Tree{}, fmt.Errorf("%w: decode manifest of tree %s: %w", ErrDamaged, id, err)
	}

	return tree, nil
}

func (engine *Engine) verify(tree Tree) error {
	if _, err := engine.Workload(tree); err != nil {
		return err
	}

	for _, entry := range tree.Files {
		current, err := engine.state.examine(path.Join(treesPath, tree.ID, contentName, entry.Path))

		if err != nil {
			return fmt.Errorf("%w: read %q from tree %s: %w", ErrDamaged, entry.Path, tree.ID, err)
		}

		if !current.matches(entry) {
			return fmt.Errorf("%w: %q in tree %s changed", ErrDamaged, entry.Path, tree.ID)
		}
	}

	return nil
}

// sweep removes trees that were never finished.
func (engine *Engine) sweep() error {
	names, err := engine.list(treesPath)

	if err != nil {
		return err
	}

	for _, name := range names {
		_, err := engine.state.root.Lstat(path.Join(treesPath, name, readyName))

		if err == nil {
			continue
		}

		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}

		if err := engine.state.erase(path.Join(treesPath, name)); err != nil {
			return fmt.Errorf("remove unfinished tree: %w", err)
		}
	}

	return nil
}

// name returns an identifier that sorts by creation time.
func (engine *Engine) name() (string, error) {
	suffix := make([]byte, 4)

	if _, err := rand.Read(suffix); err != nil {
		return "", err
	}

	return fmt.Sprintf("%020d-%s", engine.settings.Now().UnixNano(), hex.EncodeToString(suffix)), nil
}

// resolve validates the package and returns its variable values with a digest of everything that affects rendering.
func (source Package) resolve() (map[string]string, string, error) {
	manifest := source.Manifest

	if manifest.Format != release.Format {
		return nil, "", fmt.Errorf("%w: unsupported manifest format %d", ErrInvalid, manifest.Format)
	}

	_, digest, err := release.EncodeManifest(manifest)

	if err != nil {
		return nil, "", err
	}

	if source.Digest != "" && source.Digest != digest {
		return nil, "", fmt.Errorf("%w: manifest does not match its digest", ErrInvalid)
	}

	if err := checkFiles(manifest.Files); err != nil {
		return nil, "", err
	}

	values := make(map[string]string, len(manifest.Variables)+len(source.Builtins))

	for _, variable := range manifest.Variables {
		if strings.HasPrefix(variable.Name, reserved) {
			return nil, "", fmt.Errorf("%w: variable %s uses a reserved name", ErrInvalid, variable.Name)
		}

		value, exists := source.Secrets[variable.Name]

		if variable.Literal != nil {
			value, exists = *variable.Literal, true
		}

		if !exists {
			return nil, "", fmt.Errorf("%w: no value was supplied for secret variable %s", ErrInvalid, variable.Name)
		}

		values[variable.Name] = value
	}

	maps.Copy(values, source.Builtins)

	inputs, err := json.Marshal(struct {
		Renderer int
		Digest   string
		Values   map[string]string
	}{renderer, digest, values})

	if err != nil {
		return nil, "", err
	}

	return values, release.HashContent(inputs), nil
}

// checkFiles rejects trees that some supported filesystem could not represent.
func checkFiles(files []release.File) error {
	owned := make(map[string]bool, len(files))

	for _, file := range files {
		if err := release.CheckPath(file.Path); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalid, err)
		}

		folded := strings.ToLower(file.Path)

		if owned[folded] {
			return fmt.Errorf("%w: %q collides with another path", ErrInvalid, file.Path)
		}

		owned[folded] = true
	}

	for _, file := range files {
		for parent := path.Dir(strings.ToLower(file.Path)); parent != "."; parent = path.Dir(parent) {
			if owned[parent] {
				return fmt.Errorf("%w: a parent of %q is also a file", ErrInvalid, file.Path)
			}
		}
	}

	return nil
}

func (current finding) matches(entry Entry) bool {
	if current.kind != regular || current.digest != entry.Digest {
		return false
	}

	// Windows has no executable permission to compare.
	return runtime.GOOS == "windows" || current.executable == entry.Executable
}

func stateMode(executable bool) fs.FileMode {
	if executable {
		return 0o700
	}

	return 0o600
}

func liveMode(executable bool) fs.FileMode {
	if executable {
		return 0o777
	}

	return 0o666
}
