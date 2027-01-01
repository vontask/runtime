package files

import (
	"errors"
	"io/fs"
	"os"
	"path"
)

// SetMode changes the permission bits of one file or folder, without following links. The caller must keep promotions
// away meanwhile.
func (tree *Tree) SetMode(name string, mode int) error {
	if mode < 0 || mode > 0o777 {
		return refuse(CodeMode, "The mode must be between 000 and 777.")
	}

	if name == "" || name == "." {
		return refuse(CodePath, "The live directory itself cannot be changed.")
	}

	if err := checkOld(name); err != nil {
		return err
	}

	if err := tree.admit(name); err != nil {
		return err
	}

	if err := tree.overlaps(name); err != nil {
		return err
	}

	owned, err := tree.claims()

	if err != nil {
		return err
	}

	parent, err := tree.enter(path.Dir(name), false)

	if err != nil {
		return err
	}

	defer parent.close()

	before, err := parent.root.Lstat(path.Base(name))

	if err != nil {
		return translate(err)
	}

	if !before.IsDir() && !before.Mode().IsRegular() {
		return refuseKind(before, "file or folder")
	}

	if _, secret := owned.covers(name); (secret || tree.identifies(owned, before)) && !tree.options.Reveal {
		return refuse(CodeSecret, "The path may contain secrets, which need permission to reveal them.")
	}

	file, err := parent.root.OpenFile(path.Base(name), os.O_RDONLY|unblocked, 0)

	if errors.Is(err, fs.ErrNotExist) {
		return translate(err)
	}

	if err != nil {
		return err
	}

	defer file.Close()

	opened, err := file.Stat()

	if err != nil {
		return err
	}

	if !os.SameFile(before, opened) {
		return refuse(CodeChanged, "The file was replaced while its mode was being changed.")
	}

	if opened.Mode().IsRegular() {
		if err := tree.checkLink(file, opened); err != nil {
			return err
		}
	}

	return translate(applyMode(parent.root, path.Base(name), file, fs.FileMode(mode)))
}
