package mirrors

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/storer"
	"github.com/go-git/go-git/v5/storage/memory"
	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/intake"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/sensitive"
)

const (
	committerName = "Vontask Runtime"

	addressSuffix = "@users.runtime.invalid"

	trailerWorkspace = "Runtime-Workspace: "
	trailerRevision  = "Runtime-Revision: "
	trailerCommit    = "Runtime-Commit: "

	// deltaWindow is how many similar objects are compared to make a push smaller.
	deltaWindow = 10

	// originLimit bounds mirror.json, which has a few lines.
	originLimit = 64 << 10
)

// builder turns snapshots into commits. It remembers what it examined and what the repository already has, so that a
// long history costs little more than its changes.
type builder struct {
	workspace uuid.UUID

	policies intake.Policies

	included bool

	// present holds what the repository has or is about to get.
	present map[plumbing.Hash]bool

	// fresh holds the objects of the next push.
	fresh *memory.Storage

	order []plumbing.Hash

	size int64

	rules map[intake.Location]intake.Policy

	detectors map[intake.Location]*sensitive.Detector

	// findings holds the places that need a decision, by what was examined.
	findings map[string][]string

	// contents holds the file of each content by its digest in Runtime, and of each version of a template.
	contents map[string]written
}

// written is a file that the repository has or is about to get.
type written struct {
	hash plumbing.Hash

	digest string
}

func newBuilder(workspace uuid.UUID, policies intake.Policies, included bool) *builder {
	return &builder{
		workspace: workspace, policies: policies, included: included, present: map[plumbing.Hash]bool{},
		fresh: memory.NewStorage(), rules: map[intake.Location]intake.Policy{},
		detectors: map[intake.Location]*sensitive.Detector{}, findings: map[string][]string{},
		contents: map[string]written{},
	}
}

// adopt notes the objects that the repository has.
func (builder *builder) adopt(objects storer.EncodedObjectStorer, tree plumbing.Hash) error {
	found, err := object.GetTree(objects, tree)

	if err != nil {
		return fmt.Errorf("read mirrored tree: %w", err)
	}

	builder.present[tree] = true

	for _, entry := range found.Entries {
		if builder.present[entry.Hash] {
			continue
		}

		if entry.Mode != filemode.Dir {
			builder.present[entry.Hash] = true

			continue
		}

		if err := builder.adopt(objects, entry.Hash); err != nil {
			return err
		}
	}

	return nil
}

// pack returns the objects for a push and starts the next one.
func (builder *builder) pack() ([]byte, error) {
	var output bytes.Buffer

	_, err := packfile.NewEncoder(&output, builder.fresh, false).Encode(builder.order, deltaWindow)

	if err != nil {
		return nil, fmt.Errorf("pack commits: %w", err)
	}

	builder.fresh = memory.NewStorage()
	builder.order = nil
	builder.size = 0

	return output.Bytes(), nil
}

func (builder *builder) store(content []byte) (written, error) {
	stored := &plumbing.MemoryObject{}

	stored.SetType(plumbing.BlobObject)

	if _, err := stored.Write(content); err != nil {
		return written{}, fmt.Errorf("create object: %w", err)
	}

	hash, err := builder.keep(stored)

	return written{hash: hash, digest: release.HashContent(content)}, err
}

func (builder *builder) keep(stored plumbing.EncodedObject) (plumbing.Hash, error) {
	hash := stored.Hash()

	if builder.present[hash] {
		return hash, nil
	}

	if _, err := builder.fresh.SetEncodedObject(stored); err != nil {
		return hash, fmt.Errorf("keep object: %w", err)
	}

	builder.present[hash] = true
	builder.order = append(builder.order, hash)
	builder.size += stored.Size()

	return hash, nil
}

// resolve returns the policies of every place in a snapshot, and reads those that it does not know yet.
func (builder *builder) resolve(
	ctx context.Context,
	source database.Source,
	loaded *snapshot,
) (map[intake.Location]intake.Policy, error) {
	locations := []intake.Location{{Scope: loaded.Scopes[0].ID}}

	for _, entry := range loaded.Entries {
		locations = append(locations, intake.Locate(entry.Scope, entry.Environment))
	}

	for _, found := range loaded.Templates {
		locations = append(locations, intake.Location{Scope: found.Scope})
	}

	var wanted []intake.Location

	for _, location := range locations {
		if _, known := builder.rules[location]; known {
			continue
		}

		builder.rules[location] = intake.Policy{}
		wanted = append(wanted, location)
	}

	found := map[intake.Location]intake.Policy{}

	if len(wanted) > 0 && builder.policies != nil {
		var err error

		found, err = builder.policies.ResolveIntake(ctx, source, builder.workspace, wanted)

		if err != nil {
			return nil, fmt.Errorf("resolve detection: %w", err)
		}
	}

	for _, location := range wanted {
		builder.rules[location] = found[location]
		builder.detectors[location] = sensitive.NewDetector(found[location].Rules)
	}

	current := map[intake.Location]intake.Policy{}

	for _, location := range locations {
		current[location] = builder.rules[location]
	}

	return current, nil
}

// judge returns why some content stays out of the repository, and whether it holds a credential that somebody allowed.
func (builder *builder) judge(findings []string, permitted []string) (string, bool) {
	if len(findings) == 0 {
		return "", false
	}

	for _, finding := range findings {
		if !slices.Contains(permitted, finding) {
			return string(generated.MirrorOmissionCredential), false
		}
	}

	if !builder.included {
		return string(generated.MirrorOmissionAllowed), false
	}

	return "", true
}

func (builder *builder) examine(location intake.Location, subject intake.Subject) []string {
	var pressing []string

	for _, place := range subject.Examine(builder.detectors[location]) {
		if place.Pressing() {
			pressing = append(pressing, place.ID)
		}
	}

	return pressing
}

// folder is a directory of the tree that is being built.
type folder struct {
	folders map[string]*folder

	files map[string]object.TreeEntry
}

func newFolder() *folder {
	return &folder{folders: map[string]*folder{}, files: map[string]object.TreeEntry{}}
}

func (parent *folder) enter(path ...string) *folder {
	current := parent

	for _, name := range path {
		next := current.folders[name]

		if next == nil {
			next = newFolder()
			current.folders[name] = next
		}

		current = next
	}

	return current
}

// admits reports whether a file can have the path, which must not lead through another file or end at a directory.
func (parent *folder) admits(path string) bool {
	segments := strings.Split(path, "/")
	current := parent

	for index, segment := range segments {
		_, occupied := current.files[segment]
		next := current.folders[segment]

		if occupied || (index == len(segments)-1 && next != nil) {
			return false
		}

		if next == nil {
			return true
		}

		current = next
	}

	return true
}

func (parent *folder) put(path string, hash plumbing.Hash, executable bool) {
	segments := strings.Split(path, "/")
	name := segments[len(segments)-1]
	mode := filemode.Regular

	if executable {
		mode = filemode.Executable
	}

	parent.enter(segments[:len(segments)-1]...).files[name] = object.TreeEntry{Name: name, Mode: mode, Hash: hash}
}

func (builder *builder) plant(from *folder) (plumbing.Hash, error) {
	var tree object.Tree

	for _, entry := range from.files {
		tree.Entries = append(tree.Entries, entry)
	}

	for name, next := range from.folders {
		hash, err := builder.plant(next)

		if err != nil {
			return hash, err
		}

		tree.Entries = append(tree.Entries, object.TreeEntry{Name: name, Mode: filemode.Dir, Hash: hash})
	}

	sort.Sort(object.TreeEntrySorter(tree.Entries))

	stored := &plumbing.MemoryObject{}

	if err := tree.Encode(stored); err != nil {
		return plumbing.ZeroHash, fmt.Errorf("encode tree: %w", err)
	}

	return builder.keep(stored)
}

// write stores a JSON file of Runtime's own.
func (builder *builder) write(into *folder, name string, value any) error {
	content, err := encode(value)

	if err != nil {
		return err
	}

	return builder.place(into, name, content)
}

func (builder *builder) place(into *folder, name string, content []byte) error {
	stored, err := builder.store(content)

	if err != nil {
		return err
	}

	into.put(name, stored.hash, false)

	return nil
}

// commit stores the commit of a tree. A revision keeps its author and time, so rebuilding the history gives the same
// commits as long as no name has changed. State marks a commit for changes that published no revision.
func (builder *builder) commit(
	loaded *snapshot,
	tree plumbing.Hash,
	parent plumbing.Hash,
	state bool,
) (plumbing.Hash, error) {
	edition := loaded.Header.Revision
	committer := object.Signature{Name: committerName, Email: "runtime" + addressSuffix, When: edition.PublishedAt}
	writer := committer
	message := loaded.Message
	kind := "revision"

	switch {
	case state:
		committer.When = time.Now().UTC()
		writer = committer
		kind = "state"

		if edition.Number > 0 {
			message = "Update names, environments, and references"
		}
	case edition.Author != nil:
		writer.Name = plainName(edition.Author.Name)

		if edition.Author.ID != nil {
			writer.Email = edition.Author.ID.String() + addressSuffix
		}
	}

	location := intake.Location{Scope: loaded.Scopes[0].ID}
	subject := intake.Subject{Kind: intake.KindFile, Path: "message", Content: []byte(message)}

	if len(builder.examine(location, subject)) > 0 {
		message = fmt.Sprintf(
			"Publish revision %d\n\nThe message is withheld because it seems to hold a credential.", edition.Number,
		)
	}

	made := object.Commit{
		Author: writer, Committer: committer, TreeHash: tree,
		Message: strings.TrimSpace(message) + "\n\n" +
			trailerWorkspace + builder.workspace.String() + "\n" +
			trailerRevision + strconv.FormatInt(edition.Number, 10) + "\n" +
			trailerCommit + kind + "\n",
	}

	if !parent.IsZero() {
		made.ParentHashes = []plumbing.Hash{parent}
	}

	stored := &plumbing.MemoryObject{}

	if err := made.Encode(stored); err != nil {
		return plumbing.ZeroHash, fmt.Errorf("encode commit: %w", err)
	}

	return builder.keep(stored)
}

// plainName removes what would end the name of an author in a commit.
func plainName(name string) string {
	plain := strings.TrimSpace(strings.Map(func(letter rune) rune {
		if letter < ' ' || letter == '<' || letter == '>' || letter == 0x7f {
			return -1
		}

		return letter
	}, name))

	if plain == "" {
		return committerName
	}

	return plain
}

var errFormat = errors.New("the mirror has another format")

// readOrigin returns what a commit says about itself, or nil when it is no mirror.
func readOrigin(objects storer.EncodedObjectStorer, commit plumbing.Hash) (*object.Commit, *header, error) {
	found, err := object.GetCommit(objects, commit)

	if err != nil {
		return nil, nil, fmt.Errorf("read commit: %w", err)
	}

	tree, err := object.GetTree(objects, found.TreeHash)

	if err != nil {
		return nil, nil, fmt.Errorf("read tree: %w", err)
	}

	file, err := tree.File(fileMirror)

	if err != nil || file.Size > originLimit {
		return found, nil, nil //nolint:nilerr // A commit without the file is no mirror.
	}

	content, err := file.Contents()

	if err != nil {
		return found, nil, nil //nolint:nilerr // The same is true for a file that cannot be read.
	}

	var origin header

	if json.Unmarshal([]byte(content), &origin) != nil || origin.Format < 1 || origin.Workspace.ID == uuid.Nil {
		return found, nil, nil //nolint:nilerr // Another program wrote this file.
	}

	if origin.Format != formatVersion {
		return found, &origin, errFormat
	}

	return found, &origin, nil
}
