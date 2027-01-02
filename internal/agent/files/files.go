// Package files gives people access to one instance's live directory while its application runs. The application may
// change anything there at any moment, so no path is trusted between a check and its use: every folder is opened from the
// one above it, and later steps act on those open folders.
package files

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/vontask/runtime/internal/outbound"
	"github.com/vontask/runtime/internal/protection"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

const (
	// EntryLimit bounds one listing.
	EntryLimit = 5000

	// reserved begins the names of everything that Runtime writes beside live files and has yet to put in place.
	reserved = ".runtime-"

	// marker is the folder that shows whose live directory this is. Neither listings nor archives contain it.
	marker = ".runtime"
)

const (
	CodePath = "path_invalid"

	CodeMissing = "file_not_found"

	CodeLink = "path_linked"

	CodeSpecial = "path_special"

	CodeKind = "path_kind"

	CodeManaged = "path_managed"

	CodeSecret = "secret_protected"

	CodeProtected = "path_protected"

	CodeChanged = "file_changed"

	CodeExists = "file_exists"

	CodeSize = "file_too_large"

	CodeArchive = "archive_invalid"

	CodeSpace = "insufficient_space"

	CodeMode = "mode_invalid"

	CodeFilter = "filter_invalid"
)

// Refusal is an error that a person can be shown.
type Refusal struct {
	Code string

	Message string

	Details map[string]any
}

func (refusal *Refusal) Error() string {
	return refusal.Message
}

func refuse(code string, format string, arguments ...any) error {
	return &Refusal{Code: code, Message: fmt.Sprintf(format, arguments...)}
}

// Options says what a session may touch.
type Options struct {
	// Claims returns the paths Runtime owns now, and whether each may hold a secret. It is asked again whenever the
	// answer decides something.
	Claims func() (map[string]bool, error)

	// Drifted lists owned paths that were last seen with other content.
	Drifted []string

	// Reveal allows access to files that may hold a secret, and Managed allows changes to owned files.
	Reveal bool

	Managed bool

	// Entries limits the files and folders of one archive. Zero means 50,000.
	Entries int

	// Mark records an unfinished file before it exists, so that a later start can delete it. It returns what forgets it.
	Mark func(path string) (func(), error)

	// Fetcher reads a remote address for a fetch. Nil uses the guarded client that refuses internal addresses.
	Fetcher *outbound.Client

	// Volume names the live directory (empty) or the volume this tree was opened for.
	Volume string

	// Protected holds the rules that bind the caller. Nothing is protected without any.
	Protected []protection.Rule

	// Meter counts what long work has done. Nil counts nothing.
	Meter *Meter

	// Aside replaces Mark for an item that Withdraw is about to rename, so that it can be put back later.
	Aside func(item Withdrawn) error
}

// Tree is an open live directory.
type Tree struct {
	root    *os.Root
	options Options
	fetcher *outbound.Client
	guard   *protection.Set
	volume  string
}

// Open opens the directory, which must exist and must not be a link.
func Open(location string, options Options) (*Tree, error) {
	info, err := os.Lstat(location)

	if err != nil {
		return nil, fmt.Errorf("inspect live files: %w", err)
	}

	if !info.IsDir() {
		return nil, errors.New("the live files are not in a directory")
	}

	root, err := os.OpenRoot(location)

	if err != nil {
		return nil, fmt.Errorf("open live files: %w", err)
	}

	if options.Mark == nil {
		options.Mark = func(string) (func(), error) { return func() {}, nil }
	}

	fetcher := options.Fetcher
	if fetcher == nil {
		fetcher = outbound.NewClient(nil)
	}

	guard, err := protection.New(options.Protected)

	if err != nil {
		_ = root.Close()

		return nil, fmt.Errorf("compile protected paths: %w", err)
	}

	return &Tree{root: root, options: options, fetcher: fetcher, guard: guard, volume: options.Volume}, nil
}

// Root describes the open directory, which may have been moved since.
func (tree *Tree) Root() (fs.FileInfo, error) {
	return tree.root.Stat(".")
}

// Close releases the directory.
func (tree *Tree) Close() error {
	return tree.root.Close()
}

// folder is one open directory together with the path it was reached by.
type folder struct {
	root *os.Root
	path string
}

func (folder folder) close() {
	_ = folder.root.Close()
}

// checkOld accepts any name an application could have chosen. checkNew accepts only what every system can store.
func checkOld(name string) error {
	if !fs.ValidPath(name) || len(name) > 4096 || !utf8.ValidString(name) || strings.ContainsRune(name, 0) {
		return refuse(CodePath, "The path is not valid.")
	}

	for segment := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(strings.ToLower(segment), reserved) {
			return refuse(CodePath, "Names that begin with %s are reserved.", reserved)
		}
	}

	if first, _, _ := strings.Cut(name, "/"); strings.EqualFold(first, marker) {
		return refuse(CodePath, "The folder %s is reserved.", marker)
	}

	// A colon names a hidden stream of another file there, and a trailing dot or space is dropped.
	if runtime.GOOS == "windows" && name != "." {
		return checkNew(name)
	}

	return nil
}

func checkNew(name string) error {
	if release.CheckPath(name) != nil {
		return refuse(CodePath, "The path has a name that cannot be used on every system.")
	}

	for segment := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(strings.ToLower(segment), reserved) {
			return refuse(CodePath, "Names that begin with %s are reserved.", reserved)
		}
	}

	return nil
}

// enter opens a folder one name at a time and follows no link. With create, missing folders are made on the way.
func (tree *Tree) enter(name string, create bool) (folder, error) {
	if err := tree.blocked(name); err != nil {
		return folder{}, err
	}

	current, err := tree.root.OpenRoot(".")

	if err != nil {
		return folder{}, err
	}

	if name == "." || name == "" {
		return folder{root: current, path: "."}, nil
	}

	for segment := range strings.SplitSeq(name, "/") {
		next, err := descend(current, segment, create)

		_ = current.Close()

		if err != nil {
			return folder{}, err
		}

		current = next
	}

	return folder{root: current, path: name}, nil
}

// descend opens a direct child. The comparison afterwards refuses a folder that was replaced by a link in between.
func descend(parent *os.Root, name string, create bool) (*os.Root, error) {
	info, err := parent.Lstat(name)

	if create && errors.Is(err, fs.ErrNotExist) {
		if err := makeFolder(parent, name); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}

		info, err = parent.Lstat(name)
	}

	if err != nil {
		return nil, translate(err)
	}

	if !info.IsDir() {
		return nil, refuseKind(info, "folder")
	}

	// Opening the name itself would wait forever if it had just become a pipe. The dot makes it fail instead.
	child, err := parent.OpenRoot(name + "/.")

	if err != nil {
		return nil, translate(err)
	}

	opened, err := child.Stat(".")

	if err != nil || !os.SameFile(info, opened) {
		_ = child.Close()

		return nil, refuse(CodeChanged, "The folder was replaced while it was being opened.")
	}

	return child, nil
}

// makeFolder gives the new folder the owner and access of the one that contains it, because the application that uses
// one uses the other.
func makeFolder(parent *os.Root, name string) error {
	info, err := parent.Stat(".")

	if err != nil {
		return err
	}

	if err := parent.Mkdir(name, 0o700); err != nil {
		return err
	}

	if err := inherit(parent, name, info); err != nil {
		return err
	}

	return parent.Chmod(name, info.Mode().Perm())
}

func refuseKind(info fs.FileInfo, wanted string) error {
	mode := info.Mode()

	switch {
	case mode&fs.ModeSymlink != 0:
		return refuse(CodeLink, "The path contains a link, which Runtime does not follow.")
	case !mode.IsDir() && !mode.IsRegular():
		return refuse(CodeSpecial, "The path is a device, pipe, or socket.")
	default:
		return refuse(CodeKind, "The path is not a %s.", wanted)
	}
}

func translate(err error) error {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return refuse(CodeMissing, "The file or folder does not exist.")
	case errors.Is(err, fs.ErrExist):
		return refuse(CodeExists, "Something already exists at the path.")
	case errors.Is(err, syscall.ENOSPC):
		return refuse(CodeSpace, "The machine has no space left.")
	default:
		return err
	}
}

// openFile opens a regular file for reading without following a link or waiting for a pipe.
func openFile(parent *os.Root, name string) (*os.File, fs.FileInfo, error) {
	before, err := parent.Lstat(name)

	if err != nil {
		return nil, nil, translate(err)
	}

	if !before.Mode().IsRegular() {
		return nil, nil, refuseKind(before, "file")
	}

	file, err := parent.OpenFile(name, os.O_RDONLY|unblocked, 0)

	if err != nil {
		return nil, nil, translate(err)
	}

	info, err := file.Stat()

	if err != nil || !info.Mode().IsRegular() || !os.SameFile(before, info) {
		_ = file.Close()

		return nil, nil, refuse(CodeChanged, "The file was replaced while it was being opened.")
	}

	return file, info, nil
}

// claims answers questions about what Runtime owned at one moment.
type claims map[string]bool

func (tree *Tree) claims() (claims, error) {
	if tree.options.Claims == nil {
		return nil, nil
	}

	return tree.options.Claims()
}

func same(first string, second string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(first, second)
	}

	return first == second
}

// covers reports whether a path, or anything below it, is owned and whether it may hold a secret. A file above an owned
// path stands in its way, so that counts as well.
func (owned claims) covers(name string) (managed bool, secret bool) {
	for claimed, rendered := range owned {
		inside := name == "." || same(claimed, name) ||
			(len(claimed) > len(name) && claimed[len(name)] == '/' && same(claimed[:len(name)], name))

		if inside {
			managed = true
			secret = secret || rendered
		}
	}

	return managed, secret
}

// identifies reports whether an open file is one that may hold a secret under another name, such as a hard link or a
// short name.
func (tree *Tree) identifies(owned claims, info fs.FileInfo) bool {
	for name, rendered := range owned {
		if !rendered {
			continue
		}

		if found, err := tree.root.Lstat(name); err == nil && os.SameFile(found, info) {
			return true
		}
	}

	return false
}

// admit refuses a change to owned files unless the session allows one.
func (tree *Tree) admit(names ...string) error {
	for _, name := range names {
		if err := tree.blocked(name); err != nil {
			return err
		}
	}

	owned, err := tree.claims()

	if err != nil || tree.options.Managed {
		return err
	}

	for _, name := range names {
		managed, _ := owned.covers(name)

		if !managed && runtime.GOOS == "windows" {
			managed = tree.aliases(owned, name)
		}

		if managed {
			return refuse(CodeManaged,
				"The active release owns %q. Change it through a draft, or allow this change to differ from the configuration.", name)
		}
	}

	return nil
}

// aliases finds an owned file behind one of the short names that Windows accepts.
func (tree *Tree) aliases(owned claims, name string) bool {
	info, err := tree.root.Lstat(name)

	if err != nil {
		return false
	}

	for claimed := range owned {
		for current := claimed; current != "."; current = path.Dir(current) {
			if found, err := tree.root.Lstat(current); err == nil && os.SameFile(found, info) {
				return true
			}
		}
	}

	return false
}

func (tree *Tree) describe(info fs.FileInfo, name string, owned claims) protocol.FileEntry {
	mode := info.Mode()
	managed, secret := owned.covers(name)
	entry := protocol.FileEntry{
		Name: path.Base(name), Kind: "other", ModifiedAt: info.ModTime().UTC(), Mode: int(mode.Perm()),
		Managed: managed, Rendered: secret,
	}

	switch {
	case mode.IsRegular():
		entry.Kind = "file"
		entry.Size = info.Size()
		entry.Executable = mode&0o100 != 0
		entry.Mode = int(mode.Perm())
	case mode.IsDir():
		entry.Kind = "folder"
	case mode&fs.ModeSymlink != 0:
		entry.Kind = "link"
	}

	entry.Drifted = slices.ContainsFunc(tree.options.Drifted, func(changed string) bool {
		_, below := strings.CutPrefix(changed, name+"/")

		return changed == name || below
	})

	return entry
}

// List describes a folder's contents, folders first. The path is empty for the live directory itself.
func (tree *Tree) List(name string) ([]protocol.FileEntry, bool, error) {
	if name = path.Clean(name); name != "." {
		if err := checkOld(name); err != nil {
			return nil, false, err
		}
	}

	if err := tree.blocked(name); err != nil {
		return nil, false, err
	}

	opened, err := tree.enter(name, false)

	if err != nil {
		return nil, false, err
	}

	defer opened.close()

	names, truncated, err := readNames(opened.root, EntryLimit)

	if err != nil {
		return nil, false, err
	}

	owned, err := tree.claims()

	if err != nil {
		return nil, false, err
	}

	entries := make([]protocol.FileEntry, 0, len(names))

	for _, item := range names {
		if path.Join(name, item) == marker || tree.hidden(path.Join(name, item)) {
			continue
		}

		info, err := opened.root.Lstat(item)

		// It was deleted after the folder was read.
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			return nil, false, err
		}

		child := path.Join(name, item)

		entries = append(entries, tree.describe(info, child, owned))
	}

	slices.SortFunc(entries, func(first, second protocol.FileEntry) int {
		if (first.Kind == "folder") != (second.Kind == "folder") {
			if first.Kind == "folder" {
				return -1
			}

			return 1
		}

		return strings.Compare(first.Name, second.Name)
	})

	return entries, truncated, nil
}

// readNames leaves out unfinished files and names that no request could carry.
func readNames(directory *os.Root, limit int) ([]string, bool, error) {
	file, err := directory.Open(".")

	if err != nil {
		return nil, false, err
	}

	defer file.Close()

	var names []string

	for {
		entries, err := file.ReadDir(1024)

		for _, entry := range entries {
			name := entry.Name()

			if strings.HasPrefix(strings.ToLower(name), reserved) || !utf8.ValidString(name) {
				continue
			}

			if limit > 0 && len(names) == limit {
				return names, true, nil
			}

			names = append(names, name)
		}

		if errors.Is(err, io.EOF) {
			return names, false, nil
		}

		if err != nil {
			return nil, false, err
		}
	}
}

// Read opens a file. The caller reads at most the size in the entry, because the file may still grow, and closes it.
func (tree *Tree) Read(name string, limit int64) (io.ReadCloser, protocol.FileEntry, error) {
	if err := checkOld(name); err != nil {
		return nil, protocol.FileEntry{}, err
	}

	if err := tree.blocked(name); err != nil {
		return nil, protocol.FileEntry{}, err
	}

	parent, err := tree.enter(path.Dir(name), false)

	if err != nil {
		return nil, protocol.FileEntry{}, err
	}

	defer parent.close()

	file, info, err := openFile(parent.root, path.Base(name))

	if err != nil {
		return nil, protocol.FileEntry{}, err
	}

	entry, err := tree.vet(name, file, info)

	if err == nil && limit > 0 && info.Size() > limit {
		err = refuse(CodeSize, "The file has %d bytes and at most %d can be read here.", info.Size(), limit)
	}

	if err != nil {
		_ = file.Close()

		return nil, protocol.FileEntry{}, err
	}

	return file, entry, nil
}

// vet decides about a file that is already open. A promotion that began earlier is then known, and one that begins later
// cannot change what was opened.
func (tree *Tree) vet(name string, file *os.File, info fs.FileInfo) (protocol.FileEntry, error) {
	if err := tree.covered(name); err != nil {
		return protocol.FileEntry{}, err
	}

	if err := tree.checkLink(file, info); err != nil {
		return protocol.FileEntry{}, err
	}

	owned, err := tree.claims()

	if err != nil {
		return protocol.FileEntry{}, err
	}

	entry := tree.describe(info, name, owned)
	entry.Rendered = entry.Rendered || tree.identifies(owned, info)

	if entry.Rendered && !tree.options.Reveal {
		return protocol.FileEntry{}, refuse(
			CodeSecret, "The file may contain secrets, which need permission to reveal them.",
		)
	}

	return entry, nil
}

// contextual stops a copy when its session ends.
type contextual struct {
	ctx    context.Context
	source io.Reader
}

func (reader contextual) Read(target []byte) (int, error) {
	if err := reader.ctx.Err(); err != nil {
		return 0, err
	}

	return reader.source.Read(target)
}
