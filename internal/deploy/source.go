package deploy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"

	"github.com/vontask/runtime/internal/capture"
	"github.com/vontask/runtime/internal/patch"
	"github.com/vontask/runtime/internal/release"
)

// origin leads from a file of a tree back to what it was rendered from. It never contains a value.
type origin struct {
	// Template is the digest of the template, whose content the tree keeps.
	Template string `json:"template,omitempty"`

	Spans []capture.Span `json:"spans,omitempty"`

	// Withheld is why changes to the file cannot be described.
	Withheld string `json:"withheld,omitempty"`
}

// Source returns the baseline of a file in the active release. It fails with ErrNoSource when the release was prepared
// before positions were recorded, because they cannot be found afterwards without the secrets.
func (engine *Engine) Source(name string) (capture.Source, error) {
	source := capture.Source{Path: name}
	tree, err := engine.Active()

	if err != nil {
		return source, err
	}

	index := slices.IndexFunc(tree.Files, func(entry Entry) bool { return entry.Path == name })

	if index < 0 {
		return source, fmt.Errorf("%w: %q is not part of it", ErrUnavailable, name)
	}

	entry := tree.Files[index]
	origins, err := engine.readOrigins(tree)

	if err != nil {
		return source, err
	}

	masks, err := engine.Masks(tree)

	if err != nil {
		return source, err
	}

	found, traced := origins[name]

	if masks == nil || (entry.Rendered && !traced) {
		return source, fmt.Errorf("%w: %q", ErrNoSource, name)
	}

	source.Expanded = entry.Rendered
	source.Withheld = found.Withheld

	if entry.Size > patch.MaxSize && source.Withheld == "" {
		source.Withheld = capture.TooLarge
	}

	if source.Withheld != "" {
		return source, nil
	}

	for _, mask := range masks {
		source.Secrets = append(source.Secrets, []byte(mask))
	}

	directory := path.Join(treesPath, tree.ID)
	source.Rendered, err = engine.recite(path.Join(directory, contentName, name), entry.Digest)

	if err != nil || !entry.Rendered {
		source.Template = source.Rendered

		return source, err
	}

	source.Spans = found.Spans
	source.Template, err = engine.recite(path.Join(directory, templatesName, name), found.Template)

	return source, err
}

// recite reads a file from the state directory that must still have its digest.
func (engine *Engine) recite(name, digest string) ([]byte, error) {
	content, err := engine.state.root.ReadFile(name)

	if err != nil {
		return nil, fmt.Errorf("%w: read %q: %w", ErrDamaged, name, err)
	}

	if release.HashContent(content) != digest {
		return nil, fmt.Errorf("%w: %q does not match its digest", ErrDamaged, name)
	}

	return content, nil
}

// trace keeps the template and records its positions. The object cache may evict a template that its tree still needs.
func (engine *Engine) trace(directory string, file release.File, template, content []byte, known *valueSet) error {
	if len(template) > patch.MaxSize || len(content) > patch.MaxSize {
		known.record(file.Path, origin{Withheld: capture.TooLarge})

		return nil
	}

	source := capture.Source{
		Path:     file.Path,
		Template: template,
		Rendered: content,
		Spans:    capture.Locate(template, known.values, known.secrets),
		Expanded: true,
	}

	if source.Check() != nil {
		return nil //nolint:nilerr // Without a record, changes are withheld instead of being described wrongly.
	}

	target := path.Join(directory, templatesName, file.Path)

	if err := engine.state.mkdir(path.Dir(target)); err != nil {
		return err
	}

	digest, err := engine.state.replace(target, bytes.NewReader(template), 0o600, file.Digest)

	if err == nil {
		known.record(file.Path, origin{Template: digest, Spans: source.Spans})
	}

	return err
}

func (known *valueSet) record(name string, found origin) {
	known.mutex.Lock()

	defer known.mutex.Unlock()

	known.origins[name] = found
}

// readOrigins returns nothing for a tree without a record.
func (engine *Engine) readOrigins(tree Tree) (map[string]origin, error) {
	if tree.Origins == "" {
		return nil, nil
	}

	content, err := engine.recite(path.Join(treesPath, tree.ID, originsName), tree.Origins)

	if err != nil {
		return nil, err
	}

	var origins map[string]origin

	if err := json.Unmarshal(content, &origins); err != nil {
		return nil, fmt.Errorf("%w: decode origins of tree %s: %w", ErrDamaged, tree.ID, err)
	}

	return origins, nil
}

// confirmOrigins checks the record and the kept templates of a tree that has them.
func (engine *Engine) confirmOrigins(tree Tree) error {
	origins, err := engine.readOrigins(tree)

	if err != nil {
		return err
	}

	for name, found := range origins {
		if found.Template == "" {
			continue
		}

		digest, _, err := engine.state.hash(path.Join(treesPath, tree.ID, templatesName, name))

		if err != nil || digest != found.Template {
			return errors.Join(fmt.Errorf("%w: template of %q changed", ErrDamaged, name), err)
		}
	}

	return nil
}
