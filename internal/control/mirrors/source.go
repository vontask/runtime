package mirrors

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/storer"
	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/release"
)

const (
	// indexLimit bounds a file that lists objects, and documentLimit one that holds the content of an object.
	indexLimit    = 64 << 20
	documentLimit = 4 << 20

	// depthLimit bounds how deep groups can be nested in a commit.
	depthLimit = 64

	kindRoot = "root"

	nameLimit = 100
	slugLimit = 63
)

var slugPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// nameable applies the limits that a request for the same object would have.
func nameable(name string, slug string) bool {
	return name != "" && utf8.RuneCountInString(name) <= nameLimit && printable(name) && len(slug) <= slugLimit &&
		slugPattern.MatchString(slug)
}

// flaw is a file that does not have the content that a mirror would have. The repository is untrusted, so its text is
// never quoted beyond the path.
type flaw struct {
	path string
}

func (flaw *flaw) Error() string {
	return "the mirrored file " + flaw.path + " is not valid"
}

// source is a commit that was checked as a whole.
type source struct {
	tree *object.Tree

	origin header

	environments []environmentFile

	// scopes lists parents before their children.
	scopes []scopeSource

	secrets map[uuid.UUID]secretFile

	// holders names the scope that holds each asset.
	holders map[uuid.UUID]uuid.UUID

	datastores []datastoreFile

	templates []templateSource
}

type scopeSource struct {
	scopeFile

	parent *uuid.UUID

	// path names the slugs from the root, and is empty for it.
	path string

	layers []layerSource
}

type layerSource struct {
	environment *environmentFile

	entries []entrySource
}

// entrySource is an entry with its content, if the repository has it.
type entrySource struct {
	entryFile

	content []byte

	variable *variableFile
}

type templateSource struct {
	templateFile

	// definitions holds the content by version.
	definitions map[int][]byte
}

func readSource(objects storer.EncodedObjectStorer, commit plumbing.Hash) (*source, error) {
	found, origin, err := readOrigin(objects, commit)

	if err != nil {
		return nil, err
	}

	if origin == nil {
		return nil, &flaw{path: fileMirror}
	}

	tree, err := object.GetTree(objects, found.TreeHash)

	if err != nil {
		return nil, fmt.Errorf("read mirrored tree: %w", err)
	}

	read := &source{
		tree: tree, origin: *origin, secrets: map[uuid.UUID]secretFile{}, holders: map[uuid.UUID]uuid.UUID{},
	}

	var secrets []secretFile
	var assets []assetFile

	for name, target := range map[string]any{
		fileEnvironments: &read.environments, fileSecrets: &secrets, fileAssets: &assets,
		fileDatastores: &read.datastores,
	} {
		if err := read.decode(name, target); err != nil {
			return nil, err
		}
	}

	environments := map[string]environmentFile{}

	for _, environment := range read.environments {
		if _, repeated := environments[environment.Slug]; repeated || !nameable(environment.Name, environment.Slug) {
			return nil, &flaw{path: fileEnvironments}
		}

		environments[environment.Slug] = environment
	}

	for _, secret := range secrets {
		read.secrets[secret.ID] = secret
	}

	for _, asset := range assets {
		read.holders[asset.ID] = asset.Scope
	}

	if err := read.readTemplates(); err != nil {
		return nil, err
	}

	return read, read.readScope(folderScopes, nil, "", environments, map[uuid.UUID]bool{}, 0)
}

// holder names the scope in which a recovery expects an asset: the one that held it, so that everything which used the
// asset finds the one upload. An asset of a scope that is not recovered goes to the entry that needs it.
func (source *source) holder(asset uuid.UUID, fallback uuid.UUID) uuid.UUID {
	held := source.holders[asset]

	for _, scope := range source.scopes {
		if scope.ID == held && !scope.Archived {
			return held
		}
	}

	return fallback
}

// open returns the content of a file, which must be a plain file of a reasonable size.
func (source *source) open(name string, limit int64) ([]byte, error) {
	file, err := source.tree.File(name)

	if err != nil || !file.Mode.IsFile() || file.Size > limit {
		return nil, &flaw{path: name}
	}

	reader, err := file.Reader()

	if err != nil {
		return nil, &flaw{path: name}
	}

	defer reader.Close()

	content, err := io.ReadAll(io.LimitReader(reader, limit))

	if err != nil {
		return nil, &flaw{path: name}
	}

	return content, nil
}

func (source *source) decode(name string, target any) error {
	content, err := source.open(name, indexLimit)

	if err != nil {
		return err
	}

	if json.Unmarshal(content, target) != nil {
		return &flaw{path: name}
	}

	return nil
}

// list returns the directories within another, which may be missing.
func (source *source) list(name string) ([]string, error) {
	found, err := source.tree.Tree(name)

	if errors.Is(err, object.ErrDirectoryNotFound) {
		return nil, nil
	}

	if err != nil {
		return nil, &flaw{path: name}
	}

	var names []string

	for _, entry := range found.Entries {
		if !entry.Mode.IsFile() {
			names = append(names, entry.Name)
		}
	}

	return names, nil
}

func (source *source) readTemplates() error {
	names, err := source.list(folderTemplates)

	if err != nil {
		return err
	}

	for _, name := range names {
		home := folderTemplates + "/" + name
		found := templateSource{definitions: map[int][]byte{}}

		if err := source.decode(home+"/"+fileTemplate, &found.templateFile); err != nil {
			return err
		}

		latest := 0

		for _, version := range found.Versions {
			if version.Version <= latest {
				return &flaw{path: home + "/" + fileTemplate}
			}

			latest = version.Version

			if version.Withheld != "" {
				continue
			}

			file := home + "/" + strconv.Itoa(version.Version) + ".json"
			content, err := source.verify(file, version.Digest)

			if err != nil {
				return err
			}

			found.definitions[version.Version] = content
		}

		source.templates = append(source.templates, found)
	}

	return nil
}

// verify reads the content of an object and compares it with the digest that the index names.
func (source *source) verify(name string, digest string) ([]byte, error) {
	content, err := source.open(name, documentLimit)

	if err != nil {
		return nil, err
	}

	if release.HashContent(content) != digest {
		return nil, &flaw{path: name}
	}

	return content, nil
}

func (source *source) readScope(
	home string,
	parent *scopeSource,
	slug string,
	environments map[string]environmentFile,
	seen map[uuid.UUID]bool,
	depth int,
) error {
	var found scopeSource

	file := home + "/" + fileScope

	if err := source.decode(file, &found.scopeFile); err != nil {
		return err
	}

	// The root has a kind of its own, and nothing else may claim it.
	if found.ID == uuid.Nil || seen[found.ID] || depth > depthLimit || (found.Kind == kindRoot) != (parent == nil) {
		return &flaw{path: file}
	}

	seen[found.ID] = true

	if parent != nil {
		found.parent = &parent.ID
		found.path = strings.TrimPrefix(parent.path+"/"+slug, "/")

		if !nameable(found.Name, slug) || !generated.ScopeCreateKind(found.Kind).Valid() {
			return &flaw{path: file}
		}
	}

	if err := source.readLayer(&found, home+"/"+folderGeneral, nil); err != nil {
		return err
	}

	names, err := source.list(home + "/" + folderEnvironments)

	if err != nil {
		return err
	}

	for _, name := range names {
		environment, known := environments[name]

		if !known {
			return &flaw{path: home + "/" + folderEnvironments + "/" + name}
		}

		if err := source.readLayer(&found, home+"/"+folderEnvironments+"/"+name, &environment); err != nil {
			return err
		}
	}

	source.scopes = append(source.scopes, found)
	children, err := source.list(home + "/" + folderChildren)

	if err != nil {
		return err
	}

	for _, name := range children {
		err := source.readScope(home+"/"+folderChildren+"/"+name, &found, name, environments, seen, depth+1)

		if err != nil {
			return err
		}
	}

	return nil
}

func (source *source) readLayer(into *scopeSource, home string, environment *environmentFile) error {
	if _, err := source.tree.Tree(home); err != nil {
		return nil //nolint:nilerr // A scope without entries has no such directory.
	}

	var entries []entryFile

	index := home + "/" + fileEntries
	variables := map[string]variableFile{}

	if err := source.decode(index, &entries); err != nil {
		return err
	}

	if _, err := source.tree.FindEntry(home + "/" + fileVariables); err == nil {
		if err := source.decode(home+"/"+fileVariables, &variables); err != nil {
			return err
		}
	}

	found := layerSource{environment: environment}

	for _, entry := range entries {
		loaded := entrySource{entryFile: entry}

		switch generated.EntryKind(entry.Kind) {
		case generated.EntryKindExclusion:
		case generated.EntryKindAsset:
			if entry.Asset == nil {
				return &flaw{path: index}
			}
		case generated.EntryKindVariable:
			if entry.Withheld != "" {
				break
			}

			variable, known := variables[entry.Path]
			digested := variable.Literal == nil || release.HashContent([]byte(*variable.Literal)) == entry.Digest

			if !known || !digested || (variable.Literal == nil) == (variable.Secret == nil) {
				return &flaw{path: home + "/" + fileVariables}
			}

			loaded.variable = &variable
		case generated.EntryKindFile, generated.EntryKindPatch, generated.EntryKindWorkload:
			if entry.Withheld != "" {
				break
			}

			if entry.File == "" || path.Clean("/"+entry.File) != "/"+entry.File {
				return &flaw{path: index}
			}

			content, err := source.verify(home+"/"+entry.File, entry.Digest)

			if err != nil {
				return err
			}

			loaded.content = content
		default:
			return &flaw{path: index}
		}

		found.entries = append(found.entries, loaded)
	}

	into.layers = append(into.layers, found)

	return nil
}
