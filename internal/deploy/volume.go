package deploy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"runtime"

	"github.com/vontask/runtime/internal/release"
)

// Hook runs before every change to disk. An error stops the engine at that step, which lets a test interrupt it
// anywhere.
type Hook func(step string) error

// volume confines every operation to one directory. The confinement of os.Root still holds if a live application swaps
// a directory for a symbolic link between a check and its use.
type volume struct {
	root *os.Root
	name string
	hook Hook
	mode fs.FileMode

	volatile bool

	// owner is set when the directory belongs to somebody else, who then gets every new file.
	owner *tenant
}

type kind int

const (
	absent kind = iota
	regular
	link
	other
)

// finding is what currently occupies a path. Digest covers the target of a symbolic link.
type finding struct {
	kind       kind
	digest     string
	executable bool
}

type stepper struct {
	file *os.File
	step func() error
}

func (writer stepper) Write(chunk []byte) (int, error) {
	if err := writer.step(); err != nil {
		// Leave a torn file behind, as a real interruption would.
		count, _ := writer.file.Write(chunk[:len(chunk)/2])

		return count, err
	}

	return writer.file.Write(chunk)
}

func (store *volume) announce(action, target string) error {
	if store.hook == nil {
		return nil
	}

	return store.hook(store.name + ":" + action + ":" + target)
}

// replace writes content beside its destination and renames it into place. When digest is set, content that does not
// match it never reaches the destination.
func (store *volume) replace(target string, source io.Reader, mode fs.FileMode, digest string) (string, error) {
	return store.exchange(target, source, mode, digest, nil)
}

// exchange does the same, but asks guard immediately before the rename. An error from it leaves the destination alone.
func (store *volume) exchange(
	target string,
	source io.Reader,
	mode fs.FileMode,
	digest string,
	guard func() error,
) (string, error) {
	staged := stagedName(target)

	if err := store.remove(staged); err != nil {
		return "", err
	}

	if err := store.announce("create", target); err != nil {
		return "", err
	}

	file, err := store.root.OpenFile(staged, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)

	if err != nil {
		return "", err
	}

	actual, err := store.fill(file, target, source, mode)

	if err == nil && digest != "" && actual != digest {
		err = fmt.Errorf("%w: content for %q does not match its digest", ErrDamaged, target)
	}

	if err == nil {
		err = store.announce("rename", target)
	}

	if err == nil && guard != nil {
		err = guard()
	}

	if err == nil {
		err = store.root.Rename(staged, target)
	}

	if err != nil {
		_ = store.remove(staged)

		return "", err
	}

	return actual, store.flush(path.Dir(target))
}

func (store *volume) fill(file *os.File, target string, source io.Reader, mode fs.FileMode) (string, error) {
	hash := sha256.New()
	writer := stepper{file: file, step: func() error { return store.announce("write", target) }}
	_, err := io.Copy(io.MultiWriter(writer, hash), source)

	if err == nil {
		// The creation mode is reduced by the process umask, which must not decide what an application can read.
		err = file.Chmod(mode)
	}

	if err == nil && store.owner != nil && store.owner.user >= 0 {
		err = file.Chown(store.owner.user, store.owner.group)
	}

	if err == nil {
		err = store.announce("flush", target)
	}

	if err == nil && !store.volatile {
		err = file.Sync()
	}

	if closing := file.Close(); err == nil {
		err = closing
	}

	return hex.EncodeToString(hash.Sum(nil)), err
}

// flush makes a rename durable. Windows cannot flush a directory handle.
func (store *volume) flush(directory string) error {
	if store.volatile || runtime.GOOS == "windows" {
		return nil
	}

	file, err := store.root.Open(directory)

	if err != nil {
		return err
	}

	err = file.Sync()

	return errors.Join(err, file.Close())
}

func (store *volume) remove(target string) error {
	if _, err := store.root.Lstat(target); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}

		return err
	}

	if err := store.announce("remove", target); err != nil {
		return err
	}

	return store.root.Remove(target)
}

func (store *volume) erase(target string) error {
	if err := store.announce("erase", target); err != nil {
		return err
	}

	return store.root.RemoveAll(target)
}

func (store *volume) mkdir(target string) error {
	if target == "." {
		return nil
	}

	info, err := store.root.Lstat(target)

	if err == nil {
		if info.IsDir() {
			return nil
		}

		return fmt.Errorf("%w: %q is not a directory", ErrObstructed, target)
	}

	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	if err := store.mkdir(path.Dir(target)); err != nil {
		return err
	}

	if err := store.announce("mkdir", target); err != nil {
		return err
	}

	if err := store.root.Mkdir(target, store.mode); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}

	if err := store.root.Chmod(target, store.mode); err != nil || store.owner == nil || store.owner.user < 0 {
		return err
	}

	return store.root.Lchown(target, store.owner.user, store.owner.group)
}

// reachable reports whether every existing parent of target is a real directory. A symbolic link in the way would send
// a write somewhere the manifest never named.
func (store *volume) reachable(target string) (bool, error) {
	parent := path.Dir(target)

	if parent == "." {
		return true, nil
	}

	clear, err := store.reachable(parent)

	if err != nil || !clear {
		return clear, err
	}

	info, err := store.root.Lstat(parent)

	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}

	if err != nil {
		return false, err
	}

	return info.IsDir(), nil
}

func (store *volume) examine(target string) (finding, error) {
	info, err := store.root.Lstat(target)

	if errors.Is(err, fs.ErrNotExist) {
		return finding{kind: absent}, nil
	}

	if err != nil {
		return finding{}, err
	}

	mode := info.Mode()

	if mode&fs.ModeSymlink != 0 {
		destination, err := store.root.Readlink(target)

		return finding{kind: link, digest: hashLink(destination)}, err
	}

	if !mode.IsRegular() {
		return finding{kind: other}, nil
	}

	digest, _, err := store.hash(target)

	return finding{kind: regular, digest: digest, executable: mode&0o100 != 0}, err
}

// open returns a regular file and never waits for a pipe or follows a link that has just taken its place. Applications
// often replace a file by renaming another over it, so it tries again when that happens in between.
func (store *volume) open(target string) (*os.File, fs.FileInfo, error) {
	for range attempts {
		file, info, err := store.reach(target)

		if !errors.Is(err, ErrChanged) {
			return file, info, err
		}
	}

	return nil, nil, fmt.Errorf("%w: %q", ErrChanged, target)
}

func (store *volume) reach(target string) (*os.File, fs.FileInfo, error) {
	before, err := store.root.Lstat(target)

	if err != nil {
		return nil, nil, err
	}

	if !before.Mode().IsRegular() {
		return nil, nil, ErrChanged
	}

	file, err := store.root.OpenFile(target, os.O_RDONLY|unblocked, 0)

	if err != nil {
		return nil, nil, err
	}

	info, err := file.Stat()

	if err != nil || !info.Mode().IsRegular() || !os.SameFile(before, info) {
		_ = file.Close()

		return nil, nil, errors.Join(ErrChanged, err)
	}

	return file, info, nil
}

func hashLink(destination string) string {
	return release.HashContent([]byte("link:" + destination))
}

func (store *volume) hash(target string) (string, int64, error) {
	file, _, err := store.open(target)

	if err != nil {
		return "", 0, err
	}

	defer file.Close()

	hash := sha256.New()
	size, err := io.Copy(hash, file)

	return hex.EncodeToString(hash.Sum(nil)), size, err
}

func (store *volume) encode(target string, value any) (string, error) {
	content, err := json.Marshal(value)

	if err != nil {
		return "", err
	}

	return store.replace(target, bytes.NewReader(content), 0o600, "")
}

func (store *volume) decode(target string, value any) error {
	content, err := store.root.ReadFile(target)

	if err != nil {
		return err
	}

	if err := json.Unmarshal(content, value); err != nil {
		return fmt.Errorf("%w: read %q: %w", ErrDamaged, target, err)
	}

	return nil
}

// stagedName is derived from the target so that a later attempt overwrites what an interrupted one left behind.
func stagedName(target string) string {
	return path.Join(path.Dir(target), ".runtime-"+release.HashContent([]byte(target))[:16]+".tmp")
}
