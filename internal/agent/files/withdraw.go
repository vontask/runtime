package files

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
)

// scrubBatch is how many entries of a folder are read at once while it is erased.
const scrubBatch = 1024

// Withdrawn is an item that waits under a hidden name to be erased or put back.
type Withdrawn struct {
	Path string `json:"path"`

	// Temporary is the path that the item has meanwhile, in the same folder.
	Temporary string `json:"temporary"`
}

// Withdraw takes files and folders out of place like Delete, and leaves it to the caller to erase them or to put them
// back. Every item is announced to Options.Aside before it moves. After a failure, the caller puts back what was
// announced. The caller must keep promotions away meanwhile.
func (tree *Tree) Withdraw(names []string) error {
	if err := tree.releasable(names); err != nil {
		return err
	}

	for _, name := range names {
		if err := tree.setAside(name); err != nil {
			return err
		}
	}

	return nil
}

func (tree *Tree) setAside(name string) error {
	parent, err := tree.enter(path.Dir(name), false)

	if err != nil {
		return err
	}

	defer parent.close()

	// A missing item must not be announced, because its name could be taken for that of an erased one.
	if _, err := parent.root.Lstat(path.Base(name)); err != nil {
		return translate(err)
	}

	item := Withdrawn{Path: name, Temporary: path.Join(parent.path, temporaryName())}

	if err := tree.options.Aside(item); err != nil {
		return err
	}

	// A link is renamed and deleted itself. What it points to stays.
	return translate(parent.root.Rename(path.Base(name), path.Base(item.Temporary)))
}

// Remains reports whether something has the hidden name of an item.
func (tree *Tree) Remains(temporary string) (bool, error) {
	parent, err := tree.shelter(temporary)

	if err != nil {
		if missing(err) {
			return false, nil
		}

		return false, err
	}

	defer parent.close()

	_, err = parent.root.Lstat(path.Base(temporary))

	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	return err == nil, err
}

// shelter opens the folder of an item that Withdraw renamed. It refuses every other path, because nothing else protects
// what has one.
func (tree *Tree) shelter(temporary string) (folder, error) {
	if !strings.HasPrefix(path.Base(temporary), reserved+"session-") || !fs.ValidPath(temporary) {
		return folder{}, errors.New("the path is not an unfinished file")
	}

	return tree.enter(path.Dir(temporary), false)
}

func missing(err error) bool {
	var refusal *Refusal

	return errors.Is(err, fs.ErrNotExist) || (errors.As(err, &refusal) && refusal.Code == CodeMissing)
}

// Erase deletes a withdrawn item for good. It stops when the context ends, and can be repeated.
func (tree *Tree) Erase(ctx context.Context, item Withdrawn) error {
	parent, err := tree.shelter(item.Temporary)

	if err != nil {
		if missing(err) {
			return nil
		}

		return err
	}

	defer parent.close()

	return tree.scrub(ctx, parent.root, path.Base(item.Temporary))
}

// scrub deletes an entry and everything beneath it. It never follows a link.
func (tree *Tree) scrub(ctx context.Context, parent *os.Root, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	info, err := parent.Lstat(name)

	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}

	if info.IsDir() {
		if err := tree.empty(ctx, parent, name); err != nil {
			return err
		}
	}

	if err := parent.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	tree.options.Meter.addItem()
	tree.options.Meter.addBytes(size(info))

	return nil
}

func (tree *Tree) empty(ctx context.Context, parent *os.Root, name string) error {
	child, err := descend(parent, name, false)

	if err != nil {
		if missing(err) {
			return nil
		}

		return err
	}

	defer child.Close()

	// Deleting while a folder is being read can hide entries, so it is read again until it is empty.
	for {
		names, err := readAll(child)

		if err != nil || len(names) == 0 {
			return err
		}

		for _, name := range names {
			if err := tree.scrub(ctx, child, name); err != nil {
				return err
			}
		}
	}
}

// readAll returns the next names of a folder, including those that no listing shows.
func readAll(directory *os.Root) ([]string, error) {
	file, err := directory.Open(".")

	if err != nil {
		return nil, err
	}

	defer file.Close()

	names, err := file.Readdirnames(scrubBatch)

	if errors.Is(err, io.EOF) {
		err = nil
	}

	return names, err
}

// Restore puts a withdrawn item back, or what is left of it. It returns the path that the item has now, which differs
// from the original one when something else took that place, and is empty when nothing was left. The caller must keep
// promotions away meanwhile.
func (tree *Tree) Restore(item Withdrawn) (string, error) {
	parent, err := tree.shelter(item.Temporary)

	if err != nil {
		if missing(err) {
			return "", nil
		}

		return "", err
	}

	defer parent.close()

	if _, err := parent.root.Lstat(path.Base(item.Temporary)); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}

		return "", err
	}

	original := path.Base(item.Path)

	for attempt := range 100 {
		name := original

		if attempt > 0 {
			name = fmt.Sprintf("%s.restored-%d", original, attempt)
		}

		if _, err := parent.root.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
			if err != nil {
				return "", err
			}

			continue
		}

		if err := parent.root.Rename(path.Base(item.Temporary), name); err != nil {
			return "", translate(err)
		}

		return path.Join(parent.path, name), nil
	}

	return "", refuse(CodeExists, "Something already exists at %q.", item.Path)
}

// SurveyWithdrawn counts what Erase has to delete.
func (tree *Tree) SurveyWithdrawn(ctx context.Context, items []Withdrawn) {
	names := make([]string, len(items))

	for index, item := range items {
		names[index] = item.Temporary
	}

	if total, known := tree.Survey(ctx, names); known {
		tree.options.Meter.expect(total)
	}
}
