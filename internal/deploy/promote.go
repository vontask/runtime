package deploy

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
)

// Journal describes an unfinished promotion completely, so recovery needs neither tree's manifest to know which files
// were already Runtime's.
type Journal struct {
	ID string `json:"id"`

	Incoming Pointer `json:"incoming"`

	Files []Entry `json:"files"`

	// Adopted lists unmanaged files at paths the incoming release introduces.
	Adopted []Adoption `json:"adopted,omitempty"`

	// Restored lists adopted files to put back where the incoming release has no file.
	Restored []Adoption `json:"restored,omitempty"`

	Before State `json:"before"`
}

// Promotion reports what changed in the live files.
type Promotion struct {
	Written int

	Removed int

	// Drifted lists paths whose live content neither release put there. Replaced content was backed up first.
	Drifted []string
}

// Recovery reports how an interrupted promotion ended.
type Recovery struct {
	// Interrupted is false when there was nothing to recover.
	Interrupted bool

	// Reverted is true when the previous release was restored instead of finishing the incoming one.
	Reverted bool

	Promotion Promotion
}

// transition moves the live files from one set of owned paths to another.
type transition struct {
	id string

	// tree supplies files and may be empty only when files is empty.
	tree string

	files []Entry

	restored []Adoption

	// kept holds every path that must exist afterwards, and parents every directory above one.
	kept map[string]bool

	parents map[string]bool

	// expected holds the digests either release may have left at a path.
	expected map[string][]string

	promotion Promotion
}

// Check reports whether tree could be promoted over the live files. It changes nothing.
func (engine *Engine) Check(tree Tree) error {
	before, _, err := engine.prior()

	if err != nil {
		return err
	}

	_, err = engine.survey("", tree.Files, before)

	return err
}

// Pending reports whether a promotion was interrupted and still needs Recover.
func (engine *Engine) Pending() (bool, error) {
	_, exists, err := engine.journal()

	return exists, err
}

// Promote makes tree the active release under the given release ID. A failure restores the previous release before
// returning. When that is impossible too, the journal remains for Recover or a later Promote and Pending reports it.
func (engine *Engine) Promote(tree Tree, label string) (Promotion, error) {
	return engine.shift(Pointer{Tree: tree.ID, Release: label}, false)
}

// Rollback promotes the last known good release and returns the files that later releases took over.
func (engine *Engine) Rollback() (Promotion, error) {
	state, err := engine.State()

	if err != nil {
		return Promotion{}, err
	}

	if state.Good.Tree == "" {
		return Promotion{}, fmt.Errorf("%w: no release has been confirmed", ErrUnavailable)
	}

	return engine.shift(state.Good, true)
}

// Recover finishes or reverts an interrupted promotion and removes unfinished trees. After a restart it must run before
// the application starts or another release is prepared.
func (engine *Engine) Recover() (Recovery, error) {
	journal, exists, err := engine.journal()

	if err != nil {
		return Recovery{Interrupted: true}, err
	}

	if !exists {
		return Recovery{}, engine.sweep()
	}

	if err := engine.scrub(journal); err != nil {
		return Recovery{Interrupted: true}, err
	}

	promotion, err := engine.finish(journal)

	if err == nil {
		return Recovery{Interrupted: true, Promotion: promotion}, engine.sweep()
	}

	promotion, failure := engine.revert(journal)

	if failure != nil {
		err = errors.Join(err, failure)

		return Recovery{Interrupted: true}, fmt.Errorf("%w: recover promotion: %w", ErrDamaged, err)
	}

	return Recovery{Interrupted: true, Reverted: true, Promotion: promotion}, engine.sweep()
}

func (engine *Engine) journal() (Journal, bool, error) {
	var journal Journal

	err := engine.state.decode(journalPath, &journal)

	if errors.Is(err, fs.ErrNotExist) {
		return Journal{}, false, nil
	}

	return journal, true, err
}

// prior returns the state a new promotion starts from and the files an unfinished one displaced.
func (engine *Engine) prior() (State, []Adoption, error) {
	journal, exists, err := engine.journal()

	if err != nil {
		return State{}, nil, err
	}

	if exists {
		return journal.combine(), journal.Adopted, nil
	}

	state, err := engine.State()

	return state, nil, err
}

func (engine *Engine) shift(incoming Pointer, rollback bool) (Promotion, error) {
	tree, err := engine.read(incoming.Tree)

	if err != nil {
		return Promotion{}, err
	}

	before, restored, err := engine.prior()

	if err != nil {
		return Promotion{}, err
	}

	if rollback {
		restored = before.Adopted
	}

	id, err := engine.name()

	if err != nil {
		return Promotion{}, err
	}

	adopted, err := engine.survey(id, tree.Files, before)

	if err != nil {
		return Promotion{}, err
	}

	// Checked here as well as in finish, because a tree that does not verify must not reach the journal.
	if err := engine.verify(tree); err != nil {
		return Promotion{}, err
	}

	journal := Journal{
		ID:       id,
		Incoming: incoming,
		Files:    tree.Files,
		Adopted:  adopted,
		Restored: restored,
		Before:   before,
	}

	if err := engine.scrub(journal); err != nil {
		return Promotion{}, err
	}

	if _, err := engine.state.encode(journalPath, journal); err != nil {
		return Promotion{}, fmt.Errorf("write journal: %w", err)
	}

	promotion, err := engine.finish(journal)

	if err == nil {
		return promotion, nil
	}

	if _, failure := engine.revert(journal); failure != nil {
		return Promotion{}, fmt.Errorf("%w: promote release: %w", ErrDamaged, errors.Join(err, failure))
	}

	return Promotion{}, fmt.Errorf("promote release: %w", err)
}

// combine treats everything an unfinished promotion may have written as owned, which lets a new release repair it.
func (journal Journal) combine() State {
	before := journal.Before
	before.Files = slices.Clone(before.Files)
	before.Adopted = slices.Concat(before.Adopted, journal.Adopted)

	known := make(map[string]bool, len(before.Files)+len(journal.Adopted))

	for _, entry := range before.Files {
		known[entry.Path] = true
	}

	for _, adoption := range journal.Adopted {
		known[adoption.Path] = true
	}

	for _, entry := range journal.Files {
		if !known[entry.Path] {
			before.Files = append(before.Files, entry)
		}
	}

	return before
}

// finish may run any number of times for one journal.
func (engine *Engine) finish(journal Journal) (Promotion, error) {
	tree, err := engine.load(journal.Incoming.Tree)

	if err != nil {
		return Promotion{}, err
	}

	change := newTransition(journal.ID, tree, journal.Before.Files, journal.Restored)

	if err := engine.apply(change, journal.Before.Files); err != nil {
		return Promotion{}, err
	}

	marker := path.Join(treesPath, tree.ID, completeName)

	if _, err := engine.state.replace(marker, strings.NewReader(journal.ID), 0o600, ""); err != nil {
		return Promotion{}, err
	}

	state := journal.Before
	state.Active = journal.Incoming
	state.Files = tree.Files
	state.Rendered = mergePaths(state.Rendered, renderedPaths(tree.Files))

	if journal.Before.Active.Tree != tree.ID {
		state.Previous = journal.Before.Active
	}

	state.Adopted = slices.DeleteFunc(slices.Concat(state.Adopted, journal.Adopted), func(adoption Adoption) bool {
		return slices.Contains(change.restored, adoption)
	})

	return change.promotion, engine.settle(state)
}

func (engine *Engine) revert(journal Journal) (Promotion, error) {
	var tree Tree

	before := journal.Before

	if before.Active.Tree != "" {
		var err error

		tree, err = engine.load(before.Active.Tree)

		if err != nil {
			return Promotion{}, err
		}
	}

	change := newTransition(journal.ID, tree, journal.Files, journal.Adopted)

	if err := engine.apply(change, journal.Files); err != nil {
		return Promotion{}, err
	}

	before.Files = tree.Files
	before.Rendered = mergePaths(before.Rendered, renderedPaths(journal.Files))

	return change.promotion, engine.settle(before)
}

// settle removes the journal last, because the journal is the only thing that makes recovery run.
func (engine *Engine) settle(state State) error {
	if _, err := engine.state.encode(statePath, state); err != nil {
		return err
	}

	if err := engine.state.remove(journalPath); err != nil {
		return err
	}

	return engine.state.flush(".")
}

// scrub removes partly written files that an interruption left beside their destinations.
func (engine *Engine) scrub(journal Journal) error {
	for _, entry := range slices.Concat(journal.Files, journal.Before.Files) {
		clear, err := engine.files.reachable(entry.Path)

		if err != nil {
			return err
		}

		if !clear {
			continue
		}

		if err := engine.files.remove(stagedName(entry.Path)); err != nil {
			return err
		}
	}

	return nil
}

// survey refuses a promotion that would have to follow a link or destroy unmanaged content, and records the unmanaged
// files it would replace.
func (engine *Engine) survey(id string, files []Entry, before State) ([]Adoption, error) {
	retired := make(map[string]bool, len(before.Files))
	parents := make(map[string]bool)

	for _, entry := range before.Files {
		retired[entry.Path] = true

		addParents(parents, entry.Path)
	}

	known := make(map[string]bool, len(before.Adopted))

	for _, adoption := range before.Adopted {
		known[adoption.Path] = true
	}

	var adopted []Adoption

	for _, entry := range files {
		replaced, err := engine.approach(entry.Path, retired)

		if err != nil {
			return nil, err
		}

		if replaced {
			continue
		}

		current, err := engine.files.examine(entry.Path)

		if err != nil {
			return nil, err
		}

		if current.kind == other {
			if err := engine.vacate(entry.Path, retired, parents); err != nil {
				return nil, err
			}

			continue
		}

		if current.kind == absent || retired[entry.Path] || known[entry.Path] {
			continue
		}

		if current.kind == link {
			return nil, fmt.Errorf("%w: %q is an unmanaged symbolic link", ErrObstructed, entry.Path)
		}

		adopted = append(adopted, Adoption{
			Path:       entry.Path,
			Promotion:  id,
			Digest:     current.digest,
			Executable: current.executable,
		})
	}

	return adopted, nil
}

// approach reports whether a parent of target is a managed file that will be deleted before target is written.
func (engine *Engine) approach(target string, retired map[string]bool) (bool, error) {
	parent := path.Dir(target)

	if parent == "." {
		return false, nil
	}

	replaced, err := engine.approach(parent, retired)

	if err != nil || replaced {
		return replaced, err
	}

	info, err := engine.files.root.Lstat(parent)

	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	if err != nil {
		return false, err
	}

	if info.IsDir() {
		return false, nil
	}

	if info.Mode().IsRegular() && retired[parent] {
		return true, nil
	}

	return false, fmt.Errorf("%w: %q is not a directory", ErrObstructed, parent)
}

// vacate checks that a directory in the way of a file holds only files that will be deleted first.
func (engine *Engine) vacate(target string, retired, parents map[string]bool) error {
	return fs.WalkDir(engine.files.root.FS(), target, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if (entry.IsDir() && parents[name]) || (!entry.IsDir() && retired[name]) {
			return nil
		}

		return fmt.Errorf("%w: directory %q contains unmanaged content", ErrObstructed, target)
	})
}

func newTransition(id string, tree Tree, retired []Entry, restored []Adoption) *transition {
	change := &transition{
		id:       id,
		tree:     tree.ID,
		files:    tree.Files,
		kept:     make(map[string]bool, len(tree.Files)+len(restored)),
		parents:  make(map[string]bool),
		expected: make(map[string][]string, len(tree.Files)+len(retired)),
	}

	for _, entry := range tree.Files {
		change.kept[entry.Path] = true

		addParents(change.parents, entry.Path)
	}

	for _, adoption := range restored {
		if change.kept[adoption.Path] {
			continue
		}

		change.kept[adoption.Path] = true
		change.restored = append(change.restored, adoption)

		addParents(change.parents, adoption.Path)
	}

	for _, entry := range slices.Concat(tree.Files, retired) {
		change.expected[entry.Path] = append(change.expected[entry.Path], entry.Digest)
	}

	return change
}

// superseded reports whether target gave way to a kept file above or below it, as it has when a promotion is repeated.
func (change *transition) superseded(target string) bool {
	if change.parents[target] {
		return true
	}

	for parent := path.Dir(target); parent != "."; parent = path.Dir(parent) {
		if change.kept[parent] {
			return true
		}
	}

	return false
}

func (change *transition) report(target string) {
	if !slices.Contains(change.promotion.Drifted, target) {
		change.promotion.Drifted = append(change.promotion.Drifted, target)
	}
}

func (engine *Engine) apply(change *transition, retired []Entry) error {
	for _, entry := range retired {
		if change.kept[entry.Path] {
			continue
		}

		if err := engine.retire(change, entry.Path); err != nil {
			return fmt.Errorf("remove %q: %w", entry.Path, err)
		}
	}

	for _, adoption := range change.restored {
		if err := engine.reinstate(change, adoption); err != nil {
			return fmt.Errorf("restore %q: %w", adoption.Path, err)
		}
	}

	for _, entry := range change.files {
		if err := engine.place(change, entry); err != nil {
			return fmt.Errorf("write %q: %w", entry.Path, err)
		}
	}

	return nil
}

func (engine *Engine) retire(change *transition, target string) error {
	clear, err := engine.files.reachable(target)

	if err != nil {
		return err
	}

	current := finding{kind: other}

	if clear {
		current, err = engine.files.examine(target)

		if err != nil {
			return err
		}
	}

	if current.kind == other {
		// The application replaced the file or a parent directory, so what is there now is not Runtime's to delete.
		if !change.superseded(target) {
			change.report(target)
		}

		return nil
	}

	if current.kind != absent {
		if err := engine.preserve(change, target, current); err != nil {
			return err
		}

		if err := engine.files.remove(target); err != nil {
			return err
		}

		change.promotion.Removed++
	}

	return engine.tidy(path.Dir(target))
}

// tidy removes directories that are empty after their managed files were deleted.
func (engine *Engine) tidy(directory string) error {
	for ; directory != "."; directory = path.Dir(directory) {
		entries, err := fs.ReadDir(engine.files.root.FS(), directory)

		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil || len(entries) > 0 {
			return err
		}

		if err := engine.files.remove(directory); err != nil {
			return err
		}
	}

	return nil
}

func (engine *Engine) reinstate(change *transition, adoption Adoption) error {
	target := adoption.Path
	clear, err := engine.files.reachable(target)

	if err != nil {
		return err
	}

	current := finding{kind: other}

	if clear {
		current, err = engine.files.examine(target)

		if err != nil {
			return err
		}
	}

	if current.kind == regular && current.digest == adoption.Digest {
		return nil
	}

	// A path that is no longer managed may hold something the application created since.
	if current.kind == other || (current.kind != absent && len(change.expected[target]) == 0) {
		change.report(target)

		return nil
	}

	backup, err := engine.state.root.Open(path.Join(backupsPath, adoption.Promotion, target))

	if errors.Is(err, fs.ErrNotExist) {
		change.report(target)

		return nil
	}

	if err != nil {
		return err
	}

	defer backup.Close()

	if err := engine.preserve(change, target, current); err != nil {
		return err
	}

	if err := engine.files.mkdir(path.Dir(target)); err != nil {
		return err
	}

	if _, err := engine.files.replace(target, backup, engine.files.permit(adoption.Executable), adoption.Digest); err != nil {
		return err
	}

	change.promotion.Written++

	return nil
}

func (engine *Engine) place(change *transition, entry Entry) error {
	target := entry.Path
	clear, err := engine.files.reachable(target)

	if err != nil {
		return err
	}

	if !clear {
		return fmt.Errorf("%w: a parent is not a directory", ErrObstructed)
	}

	current, err := engine.files.examine(target)

	if err != nil {
		return err
	}

	if current.matches(entry) {
		return nil
	}

	if current.kind == other {
		return fmt.Errorf("%w: a directory is in the way", ErrObstructed)
	}

	if err := engine.preserve(change, target, current); err != nil {
		return err
	}

	if err := engine.files.mkdir(path.Dir(target)); err != nil {
		return err
	}

	source, err := engine.state.root.Open(path.Join(treesPath, change.tree, contentName, target))

	if err != nil {
		return err
	}

	defer source.Close()

	if _, err := engine.files.replace(target, source, engine.files.permit(entry.Executable), entry.Digest); err != nil {
		return err
	}

	change.promotion.Written++

	return nil
}

// preserve copies live content that neither release put there before it is replaced or deleted.
func (engine *Engine) preserve(change *transition, target string, current finding) error {
	if current.kind == absent {
		return nil
	}

	if current.kind == regular && slices.Contains(change.expected[target], current.digest) {
		return nil
	}

	backup := path.Join(backupsPath, change.id, target)

	if err := engine.state.mkdir(path.Dir(backup)); err != nil {
		return err
	}

	change.report(target)

	if current.kind == link {
		destination, err := engine.files.root.Readlink(target)

		if err != nil {
			return err
		}

		_, err = engine.state.replace(backup+".link", strings.NewReader(destination), 0o600, "")

		return err
	}

	digest, _, err := engine.state.hash(backup)

	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	if digest == current.digest {
		return nil
	}

	if digest != "" {
		// Recovery can meet an edit made after the first backup. Both versions are kept.
		backup += "." + current.digest[:12]
	}

	source, err := engine.files.root.Open(target)

	if err != nil {
		return err
	}

	defer source.Close()

	_, err = engine.state.replace(backup, source, stateMode(current.executable), "")

	return err
}

func addParents(parents map[string]bool, target string) {
	for parent := path.Dir(target); parent != "."; parent = path.Dir(parent) {
		parents[parent] = true
	}
}
