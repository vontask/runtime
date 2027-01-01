package files

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
)

// Original is a file that stays open while a transfer reads it. The application may change it meanwhile.
type Original struct {
	*os.File

	tree     *Tree
	name     string
	info     fs.FileInfo
	stamp    string
	rendered bool
}

// Original opens a file for reading in parts.
func (tree *Tree) Original(name string) (*Original, error) {
	if err := checkOld(name); err != nil {
		return nil, err
	}

	parent, err := tree.enter(path.Dir(name), false)

	if err != nil {
		return nil, err
	}

	defer parent.close()

	file, info, err := openFile(parent.root, path.Base(name))

	if err != nil {
		return nil, err
	}

	entry, err := tree.vet(name, file, info)

	if err != nil {
		_ = file.Close()

		return nil, err
	}

	original := &Original{File: file, tree: tree, name: name, info: info, stamp: stamp(info), rendered: entry.Rendered}

	return original, nil
}

// Rendered reports whether the file may hold a secret.
func (original *Original) Rendered() bool {
	return original.rendered
}

// Snapshot copies the file as it is now to a path outside the live files. The path exists only once the copy is
// complete.
func (original *Original) Snapshot(ctx context.Context, target string) error {
	free, err := freeSpace(filepath.Dir(target))

	if err != nil {
		return err
	}

	if free-headroom < original.Size() {
		return refuse(CodeSpace, "The machine does not have enough free space to copy the file.")
	}

	temporary := target + ".tmp"
	file, err := os.OpenFile(temporary, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)

	if err != nil {
		return err
	}

	content := io.NewSectionReader(original.File, 0, original.Size())

	_, err = io.CopyBuffer(struct{ io.Writer }{file}, contextual{ctx, content}, make([]byte, 256<<10))

	if err == nil {
		err = file.Sync()
	}

	if err = errors.Join(err, file.Close()); err == nil {
		err = os.Rename(temporary, target)
	}

	if err != nil {
		_ = os.Remove(temporary)

		return translate(err)
	}

	return nil
}

// Size returns how large the file was when it was opened.
func (original *Original) Size() int64 {
	return original.info.Size()
}

// Stamp describes the file and its content well enough to notice a change after a restart.
func (original *Original) Stamp() string {
	return original.stamp
}

// Check refuses a file that is not what it was when it was opened, or that no longer has its path.
func (original *Original) Check() error {
	changed := refuse(CodeChanged, "The file changed while it was being read.")
	info, err := original.Stat()

	if err != nil || stamp(info) != original.stamp {
		return changed
	}

	parent, err := original.tree.enter(path.Dir(original.name), false)

	if err != nil {
		return changed
	}

	defer parent.close()

	current, err := parent.root.Lstat(path.Base(original.name))

	if err != nil || !os.SameFile(current, original.info) {
		return changed
	}

	return nil
}

func stamp(info fs.FileInfo) string {
	return fmt.Sprintf("%d %d %s", info.Size(), info.ModTime().UnixNano(), identity(info))
}

// Partial is new content that arrives in parts and in any order. It has a name of its own beside its destination, which
// survives a restart.
type Partial struct {
	*Staged

	file *os.File
}

// Partial opens the content that a transfer received earlier, or replaces it with an empty file. Without earlier
// content, resuming fails with fs.ErrNotExist.
func (tree *Tree) Partial(name string, key string, size int64, resume bool) (*Partial, error) {
	if err := checkNew(name); err != nil {
		return nil, err
	}

	if err := tree.admit(name); err != nil {
		return nil, err
	}

	parent, err := tree.enter(path.Dir(name), false)

	if err != nil {
		return nil, err
	}

	temporary := PartialName(key)
	staged := &Staged{tree: tree, parent: parent, name: path.Base(name), temporary: temporary, forget: func() {}}
	info, err := parent.root.Lstat(temporary)
	found := err == nil && info.Mode().IsRegular() && info.Size() == size

	if resume && err == nil && !found {
		err = fs.ErrNotExist
	}

	if !resume && err == nil {
		err = parent.root.RemoveAll(temporary)
	}

	if err != nil && (resume || !errors.Is(err, fs.ErrNotExist)) {
		parent.close()

		return nil, err
	}

	flags := os.O_RDWR | unblocked

	if !resume {
		flags |= os.O_CREATE | os.O_EXCL
	}

	file, err := parent.root.OpenFile(temporary, flags, 0o600)

	if err == nil && !resume {
		err = file.Truncate(size)
	}

	if err != nil {
		if file != nil {
			_ = file.Close()
		}

		parent.close()

		return nil, translate(err)
	}

	return &Partial{Staged: staged, file: file}, nil
}

// Vacant refuses a name that is taken, so that nobody sends a large file for nothing. Commit has the last word.
func (tree *Tree) Vacant(name string) error {
	parent, err := tree.enter(path.Dir(name), false)

	if err != nil {
		return err
	}

	defer parent.close()

	info, err := parent.root.Lstat(path.Base(name))

	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return translate(err)
	case !info.Mode().IsRegular():
		return refuseKind(info, "file")
	default:
		return refuse(CodeExists, "The file already exists.")
	}
}

// PartialName is the name under which the content of a transfer waits.
func PartialName(key string) string {
	return reserved + "transfer-" + key + ".tmp"
}

func (partial *Partial) ReadAt(target []byte, offset int64) (int, error) {
	return partial.file.ReadAt(target, offset)
}

func (partial *Partial) WriteAt(content []byte, offset int64) (int, error) {
	count, err := partial.file.WriteAt(content, offset)

	return count, translate(err)
}

// Sync makes everything written so far durable.
func (partial *Partial) Sync() error {
	return partial.file.Sync()
}

// Commit puts the content in place. The caller must keep promotions away meanwhile.
func (partial *Partial) Commit(replace bool, expected *string) error {
	// Windows does not rename an open file.
	if err := partial.release(); err != nil {
		return err
	}

	return partial.Staged.Commit(replace, expected)
}

// Discard deletes the content unless it is in place.
func (partial *Partial) Discard() {
	_ = partial.release()

	partial.Staged.Discard()
}

// Close leaves the content where it is.
func (partial *Partial) Close() error {
	err := partial.release()

	partial.parent.close()

	return err
}

func (partial *Partial) release() error {
	if partial.file == nil {
		return nil
	}

	err := partial.file.Close()
	partial.file = nil

	return err
}

// Matches reports whether a file has exactly the content that a digest describes.
func (tree *Tree) Matches(name string, digest string) (bool, error) {
	parent, err := tree.enter(path.Dir(name), false)

	if err != nil {
		return false, err
	}

	defer parent.close()

	err = tree.compare(parent.root, name, digest)

	var refusal *Refusal

	if errors.As(err, &refusal) {
		return false, nil
	}

	return err == nil, err
}

// Available returns how much may be written without using up what the application needs.
func (tree *Tree) Available() (int64, error) {
	return Spare(tree.root.Name())
}

// Spare does the same for any directory.
func Spare(directory string) (int64, error) {
	free, err := freeSpace(directory)

	return max(free-headroom, 0), err
}
