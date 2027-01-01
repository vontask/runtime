package files

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"slices"
	"strings"
)

// Copier is a complete copy beside its target that is not in place yet.
type Copier struct {
	tree   *Tree
	parent folder

	temporary string
	name      string
	forget    func()

	folder  bool
	entries int
	files   int
}

// Count returns how many files the copy holds.
func (copier *Copier) Count() int {
	return copier.files
}

// Discard deletes what was not put in place.
func (copier *Copier) Discard() {
	if copier.temporary != "" {
		_ = copier.parent.root.RemoveAll(copier.temporary)
	}

	copier.forget()
	copier.parent.close()
}

// Copy stages a file or folder beside its target. The caller must keep promotions away when Commit puts it in place.
func (tree *Tree) Copy(
	ctx context.Context,
	name string,
	target string,
	limit int64,
	entries int,
) (*Copier, error) {
	if err := checkOld(name); err != nil {
		return nil, err
	}

	if err := checkNew(target); err != nil {
		return nil, err
	}

	if name == "." || target == "." || same(name, target) || strings.HasPrefix(target+"/", name+"/") {
		return nil, refuse(CodePath, "Something cannot be copied into itself.")
	}

	if err := tree.admit(name, target); err != nil {
		return nil, err
	}

	if err := tree.overlaps(name); err != nil {
		return nil, err
	}

	if err := tree.overlaps(target); err != nil {
		return nil, err
	}

	owned, err := tree.claims()

	if err != nil {
		return nil, err
	}

	source, err := tree.enter(path.Dir(name), false)

	if err != nil {
		return nil, err
	}

	defer source.close()

	info, err := source.root.Lstat(path.Base(name))

	if err != nil {
		return nil, translate(err)
	}

	if !info.IsDir() && !info.Mode().IsRegular() {
		return nil, refuseKind(info, "file or folder")
	}

	if _, secret := owned.covers(name); secret && !tree.options.Reveal {
		return nil, refuse(CodeSecret, "The path may contain secrets, which need permission to reveal them.")
	}

	if info.Mode().IsRegular() && tree.identifies(owned, info) && !tree.options.Reveal {
		return nil, refuse(CodeSecret, "The path may contain secrets, which need permission to reveal them.")
	}

	destination, err := tree.enter(path.Dir(target), false)

	if err != nil {
		return nil, err
	}

	occupied, err := destination.root.Lstat(path.Base(target))

	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		destination.close()

		return nil, err
	}

	if err == nil && !replaceAllowed(occupied, info.IsDir()) {
		destination.close()

		return nil, refuse(CodeExists, "Something already exists at the destination.")
	}

	if entries <= 0 {
		entries = tree.entries()
	}

	if limit <= 0 {
		limit = math.MaxInt64
	}

	budget, err := tree.budget(limit)

	if err != nil {
		destination.close()

		return nil, err
	}

	copier := &Copier{
		tree: tree, parent: destination, name: path.Base(target), folder: info.IsDir(), temporary: temporaryName(),
	}

	forget, err := tree.options.Mark(path.Join(destination.path, copier.temporary))

	if err != nil {
		destination.close()

		return nil, err
	}

	copier.forget = forget

	scan := &copyScan{
		ctx: ctx, copier: copier, budget: budget, limit: entries, tree: tree, owned: owned,
	}

	if total, known := tree.Survey(ctx, []string{name}); known {
		tree.options.Meter.expect(total)
	}

	if info.IsDir() {
		err = scan.folder(source.root, path.Base(name), destination.root, copier.temporary, info, name)
	} else {
		err = scan.file(source.root, path.Base(name), destination.root, copier.temporary, info, name)
	}

	if err != nil {
		copier.Discard()

		return nil, translate(err)
	}

	return copier, nil
}

func replaceAllowed(occupant fs.FileInfo, folder bool) bool {
	return occupant.Mode().IsRegular() && !folder
}

// Commit puts the copy in place. The caller must keep promotions away meanwhile.
func (copier *Copier) Commit(replace bool) error {
	target := path.Join(copier.parent.path, copier.name)

	if err := copier.tree.admit(target); err != nil {
		return err
	}

	if err := copier.tree.confirm(copier.parent); err != nil {
		return err
	}

	parent := copier.parent.root
	info, err := parent.Lstat(copier.name)

	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	if err == nil && (!replace || !replaceAllowed(info, copier.folder)) {
		return refuse(CodeExists, "Something already exists at the destination.")
	}

	err = rename(copier.tree.root, copier.parent, copier.temporary, copier.parent, copier.name)

	if err != nil {
		return translate(err)
	}

	copier.temporary = ""

	return nil
}

// copyScan writes one copy into its temporary place.
type copyScan struct {
	ctx    context.Context
	copier *Copier
	budget *budget
	limit  int
	tree   *Tree
	owned  claims
}

func (scan *copyScan) counted(folder bool) error {
	if scan.copier.entries+1 > scan.limit {
		return refuse(CodeSize, "A copy can hold at most %d files and folders.", scan.limit)
	}

	scan.copier.entries++

	scan.tree.options.Meter.addItem()

	if !folder {
		scan.copier.files++
	}

	return nil
}

func (scan *copyScan) file(
	source *os.Root,
	name string,
	destination *os.Root,
	target string,
	info fs.FileInfo,
	location string,
) error {
	if err := scan.ctx.Err(); err != nil {
		return err
	}

	if err := scan.counted(false); err != nil {
		return err
	}

	opened, current, err := openFile(source, name)

	if err != nil {
		return err
	}

	defer opened.Close()

	if _, err := scan.tree.vet(location, opened, current); err != nil {
		return err
	}

	owner, err := destination.Stat(".")

	if err != nil {
		return err
	}

	out, err := destination.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)

	if err != nil {
		return err
	}

	scan.budget.writer = out

	content := io.NewSectionReader(opened, 0, current.Size())
	written, copyErr := io.Copy(scan.budget, contextual{scan.ctx, content})
	err = errors.Join(copyErr, out.Sync(), out.Close())

	if err != nil {
		return err
	}

	if written != current.Size() {
		return refuse(CodeChanged, "A file became shorter while it was being copied.")
	}

	if err := unchanged(source, name, current); err != nil {
		return err
	}

	if err := inherit(destination, target, owner); err != nil {
		return err
	}

	return destination.Chmod(target, current.Mode().Perm())
}

func unchanged(parent *os.Root, name string, before fs.FileInfo) error {
	after, err := parent.Lstat(name)

	if err != nil || !os.SameFile(before, after) || stamp(before) != stamp(after) {
		return refuse(CodeChanged, "The file changed while it was being copied.")
	}

	return nil
}

func (scan *copyScan) folder(
	source *os.Root,
	name string,
	destination *os.Root,
	target string,
	info fs.FileInfo,
	location string,
) error {
	if err := scan.counted(true); err != nil {
		return err
	}

	child, err := descend(source, name, false)

	if err != nil {
		return err
	}

	defer child.Close()

	owner, err := destination.Stat(".")

	if err != nil {
		return err
	}

	if err := destination.Mkdir(target, 0o700); err != nil {
		return err
	}

	if err := inherit(destination, target, owner); err != nil {
		return err
	}

	into, err := descend(destination, target, false)

	if err != nil {
		return err
	}

	err = scan.walk(child, into, location, target)
	_ = into.Close()

	if err != nil {
		return err
	}

	return destination.Chmod(target, info.Mode().Perm())
}

func (scan *copyScan) walk(source *os.Root, destination *os.Root, location string, target string) error {
	remaining := scan.limit - scan.copier.entries
	names, _, err := readNames(source, max(remaining, 0)+1)

	if err != nil {
		return err
	}

	slices.Sort(names)

	for _, name := range names {
		if err := scan.ctx.Err(); err != nil {
			return err
		}

		info, err := source.Lstat(name)

		if errors.Is(err, fs.ErrNotExist) {
			return refuse(CodeChanged, "A file changed while it was being copied.")
		}

		if err != nil {
			return translate(err)
		}

		if !info.IsDir() && !info.Mode().IsRegular() {
			return refuseKind(info, "file or folder")
		}

		child := path.Join(location, name)

		if info.IsDir() {
			err = scan.folder(source, name, destination, name, info, child)
		} else {
			err = scan.file(source, name, destination, name, info, child)
		}

		if err != nil {
			return err
		}
	}

	return nil
}
