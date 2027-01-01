package deploy

import (
	"bytes"
	"cmp"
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

	"github.com/vontask/runtime/internal/capture"
	"github.com/vontask/runtime/internal/release"
)

const (
	contentName = "root"

	manifestName = "tree.json"

	workloadName = "workload.json"

	// originsName records where substituted values stand, and templatesName keeps the templates as they were.
	originsName = "origins.json"

	templatesName = "templates"

	readyName = "READY"

	completeName = "COMPLETE"
)

const (
	// renderer changes whenever the same inputs would produce different files, so older trees are not reused.
	renderer = 3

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

	// Ports holds a host port by name for workload ports that leave the choice to the agent.
	Ports map[string]int
}

// valueSet holds the values for one tree and remembers which of the agent's own it used.
type valueSet struct {
	values   map[string]string
	builtins map[string]string

	// secrets names the variables whose values are secret.
	secrets map[string]bool

	mutex sync.Mutex
	used  map[string]string

	// origins describes the files whose content is more than a copy of a release object.
	origins map[string]origin
}

// Tree is a rendered release beside the live files.
type Tree struct {
	ID string `json:"id"`

	// Inputs identifies the manifest, every declared variable's value, the host ports, and the renderer that produced
	// the tree.
	Inputs string `json:"inputs"`

	// Builtins holds the agent's own values that the content refers to. A change in any other needs no new tree.
	Builtins map[string]string `json:"builtins,omitempty"`

	Files []Entry `json:"files"`

	// Workload is the digest of the rendered workload, which may contain secrets and is stored separately.
	Workload string `json:"workload"`

	// Origins is the digest of the record that leads from rendered files back to their templates. It is empty for a
	// tree that was made before this was recorded. Such a tree stays valid, because its files would not change.
	Origins string `json:"origins,omitempty"`

	// Reused is true when Prepare found an existing tree.
	Reused bool `json:"-"`
}

// Prepare downloads and renders a release without touching live files. It returns an existing tree when one was built
// from the same inputs and still verifies.
func (engine *Engine) Prepare(ctx context.Context, source Package) (Tree, error) {
	known, inputs, err := source.resolve()

	if err != nil {
		return Tree{}, err
	}

	names, err := engine.list(treesPath)

	if err != nil {
		return Tree{}, err
	}

	for _, name := range slices.Backward(names) {
		tree, err := engine.read(name)

		if err != nil || tree.Inputs != inputs || !known.covers(tree.Builtins) || engine.verify(tree) != nil ||
			engine.confirmOrigins(tree) != nil {
			continue
		}

		tree.Reused = true

		return tree, nil
	}

	if err := engine.checkSpace(source.Manifest.Files); err != nil {
		return Tree{}, err
	}

	id, err := engine.name()

	if err != nil {
		return Tree{}, err
	}

	tree, err := engine.build(ctx, id, inputs, source, known)

	if err != nil {
		// Recovery also removes an unready tree, so a failure here loses nothing.
		_ = engine.state.erase(path.Join(treesPath, id))

		return Tree{}, fmt.Errorf("prepare release: %w", err)
	}

	return tree, nil
}

// rendition is a rendered workload as it is stored beside the tree's files.
type rendition struct {
	release.Workload

	// Masks holds the release's secret values, so that output of a hook or of the application can be redacted later, when
	// nobody sends them again. Every one is already in the tree, because a release only names variables it uses. It is nil
	// in trees written before this was recorded for every release.
	Masks []string `json:"masks"`
}

// Workload returns the tree's workload with its variables substituted. It may contain secrets.
func (engine *Engine) Workload(tree Tree) (release.Workload, error) {
	stored, err := engine.rendition(tree)

	return stored.Workload, err
}

// Masks returns the secret values a hook or the application of this tree could print. They must not be logged. The result
// is nil when nobody recorded them, and empty when there are none.
func (engine *Engine) Masks(tree Tree) ([]string, error) {
	stored, err := engine.rendition(tree)

	return stored.Masks, err
}

func (engine *Engine) rendition(tree Tree) (rendition, error) {
	var workload rendition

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
	source Package,
	known *valueSet,
) (Tree, error) {
	directory := path.Join(treesPath, id)

	if err := engine.state.mkdir(path.Join(directory, contentName)); err != nil {
		return Tree{}, err
	}

	files, err := engine.stage(ctx, path.Join(directory, contentName), source.Manifest.Files, known)

	if err != nil {
		return Tree{}, err
	}

	workload := source.Manifest.Workload
	workload.Environment = maps.Clone(workload.Environment)
	workload.Ports = slices.Clone(workload.Ports)

	for index := range workload.Ports {
		port := &workload.Ports[index]
		port.Host = cmp.Or(port.Host, source.Ports[port.Name])
	}

	if err := engine.fill(workload.Environment, known); err != nil {
		return Tree{}, err
	}

	for _, slot := range []**release.Procedure{&workload.Install, &workload.Upgrade} {
		if *slot == nil {
			continue
		}

		procedure := **slot
		procedure.Environment = maps.Clone(procedure.Environment)

		if err := engine.fill(procedure.Environment, known); err != nil {
			return Tree{}, err
		}

		*slot = &procedure
	}

	workload.Settings = slices.Clone(workload.Settings)

	for index, setting := range workload.Settings {
		workload.Settings[index], err = setting.Expand(func(text string) (string, error) {
			content, err := engine.settings.Substitute(known.mix([]byte(text)))

			return string(content), err
		})

		if err != nil {
			return Tree{}, fmt.Errorf("%w: setting for %q: %w", ErrInvalid, setting.Path, err)
		}
	}

	stored := rendition{Workload: workload, Masks: slices.AppendSeq([]string{}, maps.Values(source.Secrets))}

	slices.Sort(stored.Masks)

	if workload.Hooks != (release.Hooks{}) {
		stored.Hooks, err = workload.Hooks.ExpandText(func(place string, text string) (string, error) {
			content, err := engine.settings.Substitute(known.mix([]byte(text)))

			if err != nil {
				return "", fmt.Errorf("%w: %s: %w", ErrInvalid, place, err)
			}

			return string(content), nil
		})

		if err != nil {
			return Tree{}, err
		}
	}

	tree := Tree{ID: id, Inputs: inputs, Builtins: known.used, Files: files}
	tree.Workload, err = engine.state.encode(path.Join(directory, workloadName), stored)

	if err != nil {
		return Tree{}, err
	}

	tree.Origins, err = engine.state.encode(path.Join(directory, originsName), known.origins)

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

// fill substitutes variables in the values of an environment.
func (engine *Engine) fill(environment map[string]string, known *valueSet) error {
	for _, name := range slices.Sorted(maps.Keys(environment)) {
		content, err := engine.settings.Substitute(known.mix([]byte(environment[name])))

		if err != nil {
			return fmt.Errorf("%w: environment variable %s: %w", ErrInvalid, name, err)
		}

		environment[name] = string(content)
	}

	return nil
}

func (engine *Engine) stage(
	ctx context.Context,
	directory string,
	files []release.File,
	known *valueSet,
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
				entries[index], failures[index] = engine.render(scope, directory, files[index], known)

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
	known *valueSet,
) (Entry, error) {
	target := path.Join(directory, file.Path)

	if err := engine.state.mkdir(path.Dir(target)); err != nil {
		return Entry{}, err
	}

	open := engine.settings.Objects.Open

	if file.Asset {
		open = engine.settings.Objects.OpenAsset

		known.record(file.Path, origin{Withheld: capture.Asset})
	}

	for attempt := 0; ; attempt++ {
		object, err := open(ctx, file.Digest, file.Size)

		if err != nil {
			return Entry{}, fmt.Errorf("file %q: %w", file.Path, err)
		}

		entry := Entry{Path: file.Path, Digest: file.Digest, Size: file.Size, Executable: file.Executable}

		if file.Template {
			entry, err = engine.expand(object, directory, file, known)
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
	directory string,
	file release.File,
	known *valueSet,
) (Entry, error) {
	template, err := io.ReadAll(source)

	if err != nil {
		return Entry{}, err
	}

	if release.HashContent(template) != file.Digest {
		return Entry{}, fmt.Errorf("%w: cached template does not match its digest", ErrDamaged)
	}

	content, err := engine.settings.Substitute(known.mix(template))

	if err != nil {
		return Entry{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}

	if err := engine.trace(path.Dir(directory), file, template, content, known); err != nil {
		return Entry{}, err
	}

	target := path.Join(directory, file.Path)
	digest, err := engine.state.replace(target, bytes.NewReader(content), stateMode(file.Executable), "")

	return Entry{
		Path:       file.Path,
		Digest:     digest,
		Size:       int64(len(content)),
		Executable: file.Executable,
		Rendered:   true,
	}, err
}

// mix returns the arguments of Substitute and notes which builtins the content names. Noting an escaped one too only
// means that a tree is rendered again without need.
func (known *valueSet) mix(content []byte) ([]byte, map[string]string) {
	known.mutex.Lock()

	defer known.mutex.Unlock()

	for name, value := range known.builtins {
		if bytes.Contains(content, []byte("${"+name+"}")) {
			known.used[name] = value
		}
	}

	return content, known.values
}

// covers reports whether a tree that used these builtins would look the same now.
func (known *valueSet) covers(used map[string]string) bool {
	for name, value := range used {
		if current, exists := known.builtins[name]; !exists || current != value {
			return false
		}
	}

	return true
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

// sweep removes trees and installations that were never finished.
func (engine *Engine) sweep() error {
	for _, directory := range []string{treesPath, installsPath} {
		names, err := engine.list(directory)

		if err != nil {
			return err
		}

		for _, name := range names {
			_, err := engine.state.root.Lstat(path.Join(directory, name, readyName))

			if err == nil {
				continue
			}

			if !errors.Is(err, fs.ErrNotExist) {
				return err
			}

			if err := engine.state.erase(path.Join(directory, name)); err != nil {
				return fmt.Errorf("remove unfinished %s: %w", directory, err)
			}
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

// resolve validates the package and returns its variable values with a digest of everything that affects rendering
// except builtins.
func (source Package) resolve() (*valueSet, string, error) {
	manifest := source.Manifest

	// Format 6 belongs to file patterns, which this version does not know.
	if manifest.Format < release.Format || manifest.Format > release.FormatChanges || manifest.Format == 6 {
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
	secrets := make(map[string]bool)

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
		secrets[variable.Name] = variable.Literal == nil
	}

	inputs, err := json.Marshal(struct {
		Renderer int
		Digest   string
		Values   map[string]string
		Ports    map[string]int
	}{renderer, digest, values, source.Ports})

	if err != nil {
		return nil, "", err
	}

	maps.Copy(values, source.Builtins)

	known := &valueSet{
		values:   values,
		builtins: source.Builtins,
		secrets:  secrets,
		used:     make(map[string]string),
		origins:  make(map[string]origin),
	}

	return known, release.HashContent(inputs), nil
}

// checkFiles rejects trees that some supported filesystem could not represent.
func checkFiles(files []release.File) error {
	owned := make(map[string]bool, len(files))

	for _, file := range files {
		if err := release.CheckPath(file.Path); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalid, err)
		}

		if file.Asset && file.Template {
			return fmt.Errorf("%w: asset %q cannot be a template", ErrInvalid, file.Path)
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
	if entry.Link != "" {
		return current.kind == link && current.digest == entry.Digest
	}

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
