package files

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/vontask/runtime/internal/protocol"
)

const (
	// BatchLimit bounds the paths of one request.
	BatchLimit = 100

	// headroom is the free space that no change may use, because the application needs some to keep running.
	headroom = 256 << 20
)

// Staged is new content that is complete but not in place. Nothing else can see it by a name it would look for.
type Staged struct {
	tree   *Tree
	parent folder
	name   string
	forget func()

	// temporary is empty once the content is in place.
	temporary string

	// Digest and Size describe the content of a file.
	Digest string
	Size   int64
}

// Path returns the destination path of the staged content.
func (staged *Staged) Path() string {
	return path.Join(staged.parent.path, staged.name)
}

// Discard deletes what was not put in place.
func (staged *Staged) Discard() {
	if staged.temporary != "" {
		_ = staged.parent.root.RemoveAll(staged.temporary)
	}

	staged.forget()
	staged.parent.close()
}

func temporaryName() string {
	return reserved + "session-" + strings.ToLower(rand.Text()[:16]) + ".tmp"
}

// prepare opens the destination's folder and reserves an unfinished name in it.
func (tree *Tree) prepare(name string) (*Staged, error) {
	if err := checkNew(name); err != nil {
		return nil, err
	}

	// Answering before anything is transferred saves a large upload that could never be put in place.
	if err := tree.admit(name); err != nil {
		return nil, err
	}

	parent, err := tree.enter(path.Dir(name), false)

	if err != nil {
		return nil, err
	}

	temporary := temporaryName()
	forget, err := tree.options.Mark(path.Join(parent.path, temporary))

	if err != nil {
		parent.close()

		return nil, err
	}

	return &Staged{tree: tree, parent: parent, name: path.Base(name), temporary: temporary, forget: forget}, nil
}

// Stage writes content beside its destination. Digest is checked when it is not empty.
func (tree *Tree) Stage(
	ctx context.Context,
	name string,
	source io.Reader,
	limit int64,
	digest string,
) (*Staged, error) {
	staged, err := tree.prepare(name)

	if err != nil {
		return nil, err
	}

	err = staged.fill(func(file io.Writer) error {
		hash := sha256.New()
		budget, err := tree.budget(limit)

		if err != nil {
			return err
		}

		budget.writer = io.MultiWriter(file, hash)

		if _, err := io.Copy(budget, contextual{ctx, source}); err != nil {
			return err
		}

		staged.Digest = hex.EncodeToString(hash.Sum(nil))
		staged.Size = budget.written

		if digest != "" && digest != staged.Digest {
			return refuse(CodeChanged, "The content does not match its digest.")
		}

		return nil
	})

	if err != nil {
		staged.Discard()

		return nil, translate(err)
	}

	return staged, nil
}

func (staged *Staged) fill(write func(file io.Writer) error) error {
	file, err := staged.parent.root.OpenFile(staged.temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)

	if err != nil {
		return err
	}

	err = write(file)

	if err == nil {
		err = file.Sync()
	}

	return errors.Join(err, file.Close())
}

// budget counts what one change writes and stops it at a limit.
type budget struct {
	writer  io.Writer
	written int64
	limit   int64
	reason  error
	meter   *Meter
}

func (tree *Tree) budget(limit int64) (*budget, error) {
	free, err := freeSpace(tree.root.Name())

	if err != nil {
		return nil, err
	}

	if available := max(free-headroom, 0); available < limit {
		return &budget{
			limit: available, meter: tree.options.Meter,
			reason: refuse(CodeSpace, "The machine does not have enough free space for this change."),
		}, nil
	}

	return &budget{
		limit: limit, meter: tree.options.Meter, reason: refuse(CodeSize, "The content is larger than %d bytes.", limit),
	}, nil
}

func (budget *budget) Write(content []byte) (int, error) {
	if budget.written+int64(len(content)) > budget.limit {
		return 0, budget.reason
	}

	count, err := budget.writer.Write(content)

	budget.written += int64(count)

	budget.meter.addBytes(int64(count))

	return count, err
}

// Commit puts a file in place. The caller must keep promotions away meanwhile.
func (staged *Staged) Commit(replace bool, expected *string) error {
	tree := staged.tree
	target := path.Join(staged.parent.path, staged.name)

	if err := tree.admit(target); err != nil {
		return err
	}

	if err := tree.confirm(staged.parent); err != nil {
		return err
	}

	parent := staged.parent.root
	folder, err := parent.Stat(".")

	if err != nil {
		return err
	}

	mode := 0o666 & folder.Mode().Perm()
	owner := folder
	info, err := parent.Lstat(staged.name)

	switch {
	case err == nil && !info.Mode().IsRegular():
		return refuseKind(info, "file")
	case err == nil && !replace && expected == nil:
		return refuse(CodeExists, "The file already exists.")
	case err == nil:
		mode = info.Mode().Perm()
		owner = info
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}

	if expected != nil {
		if err := tree.compare(parent, target, *expected); err != nil {
			return err
		}
	}

	if err := inherit(parent, staged.temporary, owner); err != nil {
		return err
	}

	if err := parent.Chmod(staged.temporary, mode); err != nil {
		return err
	}

	if err := parent.Rename(staged.temporary, staged.name); err != nil {
		return translate(err)
	}

	staged.temporary = ""

	return nil
}

func (tree *Tree) compare(parent *os.Root, name string, expected string) error {
	file, info, err := openFile(parent, path.Base(name))

	if err != nil {
		return err
	}

	defer file.Close()

	if _, err := tree.vet(name, file, info); err != nil {
		return err
	}

	hash := sha256.New()

	if _, err := io.Copy(hash, file); err != nil {
		return err
	}

	if hex.EncodeToString(hash.Sum(nil)) != expected {
		return refuse(CodeChanged, "The file has changed since it was read.")
	}

	return nil
}

// confirm refuses a folder that no longer has the path it was opened by.
func (tree *Tree) confirm(opened folder) error {
	current, err := tree.enter(opened.path, false)

	if err != nil {
		return err
	}

	defer current.close()

	first, err := opened.root.Stat(".")

	if err != nil {
		return err
	}

	second, err := current.root.Stat(".")

	if err != nil {
		return err
	}

	if !os.SameFile(first, second) {
		return refuse(CodeChanged, "The folder was replaced meanwhile.")
	}

	return nil
}

// Create makes a folder and those above it.
func (tree *Tree) Create(name string) error {
	if err := checkNew(name); err != nil {
		return err
	}

	if err := tree.blocked(name); err != nil {
		return err
	}

	if err := tree.obstruct(name); err != nil {
		return err
	}

	opened, err := tree.enter(name, true)

	if err != nil {
		return err
	}

	opened.close()

	return nil
}

// obstruct refuses a folder at the path of an owned file, which the next deployment could not replace.
func (tree *Tree) obstruct(name string) error {
	if err := tree.blocked(name); err != nil {
		return err
	}

	owned, err := tree.claims()

	if err != nil {
		return err
	}

	for current := name; current != "."; current = path.Dir(current) {
		for claimed := range owned {
			if same(claimed, current) {
				return refuse(CodeManaged, "The active release owns a file at %q.", current)
			}
		}
	}

	return nil
}

// Move renames a file or folder. The caller must keep promotions away meanwhile.
func (tree *Tree) Move(name string, target string, replace bool) error {
	if err := checkOld(name); err != nil {
		return err
	}

	if err := checkNew(target); err != nil {
		return err
	}

	if name == "." || same(name, target) || strings.HasPrefix(target+"/", name+"/") {
		return refuse(CodePath, "Something cannot be moved into itself.")
	}

	if err := tree.admit(name, target); err != nil {
		return err
	}

	if err := tree.overlaps(name); err != nil {
		return err
	}

	if err := tree.overlaps(target); err != nil {
		return err
	}

	owned, err := tree.claims()

	if err != nil {
		return err
	}

	source, err := tree.enter(path.Dir(name), false)

	if err != nil {
		return err
	}

	defer source.close()

	info, err := source.root.Lstat(path.Base(name))

	if err != nil {
		return translate(err)
	}

	if !info.IsDir() && !info.Mode().IsRegular() {
		return refuseKind(info, "file or folder")
	}

	// Under another name it would no longer be known to hold a secret.
	if _, secret := owned.covers(name); (secret || tree.identifies(owned, info)) && !tree.options.Reveal {
		return refuse(CodeSecret, "The path may contain secrets, which need permission to reveal them.")
	}

	destination, err := tree.enter(path.Dir(target), false)

	if err != nil {
		return err
	}

	defer destination.close()

	occupant, err := destination.root.Lstat(path.Base(target))

	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	if err == nil && (!replace || !occupant.Mode().IsRegular() || info.IsDir()) {
		return refuse(CodeExists, "Something already exists at the destination.")
	}

	return translate(rename(tree.root, source, path.Base(name), destination, path.Base(target)))
}

// Delete takes files and folders out of place and returns what erases them, which may take long and needs no protection
// from promotions. The caller must keep promotions away until Delete returns. It stops at the first failure.
func (tree *Tree) Delete(names []string) (int, func() error, error) {
	var removed []*Staged

	erase := func() error {
		var failures []error

		for _, staged := range removed {
			failures = append(failures, staged.parent.root.RemoveAll(staged.temporary))

			staged.forget()
			staged.parent.close()
		}

		return errors.Join(failures...)
	}

	if err := tree.releasable(names); err != nil {
		return 0, erase, err
	}

	for _, name := range names {
		staged, err := tree.withdraw(name)

		if err != nil {
			return len(removed), erase, err
		}

		removed = append(removed, staged)
	}

	return len(removed), erase, nil
}

// releasable refuses names that must not be deleted.
func (tree *Tree) releasable(names []string) error {
	for _, name := range names {
		if err := checkOld(name); err != nil {
			return err
		}

		if name == "." {
			return refuse(CodePath, "The live directory itself cannot be deleted.")
		}
	}

	if err := tree.admit(names...); err != nil {
		return err
	}

	for _, name := range names {
		if err := tree.overlaps(name); err != nil {
			return err
		}
	}

	return nil
}

func (tree *Tree) withdraw(name string) (*Staged, error) {
	parent, err := tree.enter(path.Dir(name), false)

	if err != nil {
		return nil, err
	}

	temporary := temporaryName()
	forget, err := tree.options.Mark(path.Join(parent.path, temporary))

	if err == nil {
		// A link is renamed and deleted itself. What it points to stays.
		if err = parent.root.Rename(path.Base(name), temporary); err != nil {
			forget()
		}
	}

	if err != nil {
		parent.close()

		return nil, translate(err)
	}

	return &Staged{tree: tree, parent: parent, temporary: temporary, forget: forget}, nil
}

// Sweep deletes an unfinished file that an interruption left behind.
func Sweep(location string, name string) error {
	base := path.Base(name)
	unfinished := strings.HasPrefix(base, reserved+"session-") || strings.HasPrefix(base, reserved+"transfer-")

	if !unfinished || !fs.ValidPath(name) {
		return errors.New("the path is not an unfinished file")
	}

	root, err := os.OpenRoot(location)

	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}

	defer root.Close()

	return root.RemoveAll(name)
}

// Entry describes a path as it is now.
func (tree *Tree) Entry(name string) (protocol.FileEntry, error) {
	if err := tree.blocked(name); err != nil {
		return protocol.FileEntry{}, err
	}

	parent, err := tree.enter(path.Dir(name), false)

	if err != nil {
		return protocol.FileEntry{}, err
	}

	defer parent.close()

	info, err := parent.root.Lstat(path.Base(name))

	if err != nil {
		return protocol.FileEntry{}, translate(err)
	}

	owned, err := tree.claims()

	return tree.describe(info, name, owned), err
}
