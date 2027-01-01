package tree

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// ErrRefused means that the source holds something a mirror never copies, such as a link that leaves it.
var ErrRefused = errors.New("the source holds something that cannot be imported")

// Mirror copies one directory of this machine below a staging directory, one pass at a time, with the manifest and the
// verification of a tree that moves between machines. It needs no packed stream, and it never writes to the source.
//
// Every pass continues from what the earlier ones left. A pass that is not final may run while the source is in use. It
// trusts size and modification time and leaves out whatever changes under it. The final pass compares the content of
// every file, deletes what the source no longer holds, and fails if the source changes before it ends.
type Mirror struct {
	// Source confines every access. A link that an application creates meanwhile therefore cannot lead outside.
	Source *os.Root

	Destination string

	// Prefix is the place of the source in the tree, such as files.
	Prefix string

	// Owner replaces the owner of every entry. Empty leaves the entries to the agent.
	Owner string

	Final bool

	// Skip decides whether an entry is left out. It is given paths relative to the source and may refuse one.
	Skip func(name string, folder bool) (bool, error)

	// Admit sees the size of the whole tree, and of what has to be copied, before anything is written.
	Admit func(total int64, missing int64) error

	// Report is told how many bytes of files the pass has gone through.
	Report func(done int64, total int64)
}

// Tally is the outcome of a pass. Only the header of a final pass has digests.
type Tally struct {
	Header Header

	Bytes int64

	Copied int64

	// Unsettled counts the entries that a pass left to a later one because they changed.
	Unsettled int64
}

// inventory is one look at the source.
type inventory struct {
	entries []Entry

	// stamps tells whether an entry was touched between two looks, even if its size and time were put back.
	stamps map[string]string

	unsettled int64
}

// Run carries out one pass.
func (mirror *Mirror) Run(ctx context.Context) (Tally, error) {
	if !SafePath(mirror.Prefix) {
		return Tally{}, fmt.Errorf("%w: bad root prefix", ErrInvalid)
	}

	found, err := mirror.survey(ctx)

	if err != nil {
		return Tally{}, err
	}

	tally := Tally{Header: Header{Format: Format, Entries: found.entries}, Unsettled: found.unsettled}

	if err := mirror.plan(&tally); err != nil {
		return Tally{}, err
	}

	if err := os.MkdirAll(mirror.Destination, 0o700); err != nil {
		return Tally{}, err
	}

	desired := make(map[string]Entry, len(found.entries))

	for _, entry := range found.entries {
		desired[entry.Path] = entry
	}

	if err := removeUnwanted(ctx, mirror.Destination, desired, implicitDirectories(tally.Header)); err != nil {
		return Tally{}, err
	}

	proven, err := mirror.transcribe(ctx, &tally)

	if err != nil || !mirror.Final {
		return tally, err
	}

	tally.Header.ListDigest = digestList(tally.Header.Entries)

	if err := persistTree(mirror.Destination); err != nil {
		return Tally{}, fmt.Errorf("write the copy to disk: %w", err)
	}

	if err := verifyTree(ctx, mirror.Destination, tally.Header, proven); err != nil {
		// The source did nothing wrong. The copy differs from what was written, so a later pass has to replace it.
		return Tally{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}

	return tally, mirror.confirm(ctx, found)
}

// survey lists the source without following links, sorted by path.
func (mirror *Mirror) survey(ctx context.Context) (inventory, error) {
	found := inventory{stamps: map[string]string{}}
	info, err := mirror.Source.Stat(".")

	if err != nil {
		return inventory{}, err
	}

	mirror.enter(&found, ".", info, "dir", "")

	pending := []string{"."}

	for len(pending) > 0 {
		folder := pending[len(pending)-1]
		pending = pending[:len(pending)-1]

		names, err := mirror.list(folder)

		if mirror.tolerates(err) {
			found.unsettled++

			continue
		}

		if err != nil {
			return inventory{}, err
		}

		for _, item := range names {
			if err := ctx.Err(); err != nil {
				return inventory{}, err
			}

			name := path.Join(folder, item)
			nested, err := mirror.examine(&found, name)

			if mirror.tolerates(err) {
				found.unsettled++

				continue
			}

			if err != nil {
				return inventory{}, err
			}

			if nested {
				pending = append(pending, name)
			}

			if len(found.entries) > MaxEntries {
				return inventory{}, fmt.Errorf("%w: it has more than %d entries", ErrRefused, MaxEntries)
			}
		}
	}

	slices.SortFunc(found.entries, func(first, second Entry) int { return strings.Compare(first.Path, second.Path) })

	return found, nil
}

// tolerates reports whether a pass may leave an entry to a later one. A source in use loses files at any time.
func (mirror *Mirror) tolerates(err error) bool {
	return !mirror.Final && (errors.Is(err, ErrChanged) || errors.Is(err, fs.ErrNotExist))
}

// settle turns the disappearance of an entry into a change of the source.
func settle(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %w", ErrChanged, err)
	}

	return err
}

func (mirror *Mirror) list(folder string) ([]string, error) {
	file, err := mirror.Source.OpenFile(filepath.FromSlash(folder), os.O_RDONLY|unblocked, 0)

	if err != nil {
		return nil, settle(err)
	}

	defer file.Close()

	info, err := file.Stat()

	if err != nil {
		return nil, err
	}

	// Something may have taken the folder's place since its parent was read.
	if !info.IsDir() {
		return nil, fmt.Errorf("%w: %s is no longer a folder", ErrChanged, folder)
	}

	names, err := file.Readdirnames(-1)

	return names, settle(err)
}

// examine lists one entry and reports whether it is a folder to look into.
func (mirror *Mirror) examine(found *inventory, name string) (bool, error) {
	local := filepath.FromSlash(name)
	info, err := mirror.Source.Lstat(local)

	if err != nil {
		return false, settle(err)
	}

	skipped, err := mirror.Skip(name, info.IsDir())

	if err != nil || skipped {
		return false, err
	}

	if !SafePath(path.Join(mirror.Prefix, name)) {
		return false, fmt.Errorf("%w: the name of %q is not portable", ErrRefused, name)
	}

	mode := info.Mode()

	switch {
	case mode.IsDir():
		mirror.enter(found, name, info, "dir", "")

		return true, nil
	case mode.IsRegular():
		mirror.enter(found, name, info, "file", "")

		return false, nil
	case mode&fs.ModeSymlink == 0:
		return false, fmt.Errorf("%w: %q is a socket, pipe, or device", ErrRefused, name)
	}

	link, err := mirror.Source.Readlink(local)

	if err != nil {
		return false, settle(err)
	}

	if err := mirror.contain(name, link); err != nil {
		return false, err
	}

	mirror.enter(found, name, info, "symlink", link)

	return false, nil
}

// contain refuses a link that leaves the source. The text alone does not show that, because a link may lead through
// another one, so the target is resolved within the source as well. A link whose target is missing is harmless.
func (mirror *Mirror) contain(name string, link string) error {
	slashed := filepath.ToSlash(link)
	target := path.Join(path.Dir(name), slashed)
	outside := path.IsAbs(slashed) || filepath.IsAbs(link) || target == ".." || strings.HasPrefix(target, "../")

	if !outside {
		_, err := mirror.Source.Stat(filepath.FromSlash(name))

		outside = err != nil && !errors.Is(err, fs.ErrNotExist)
	}

	if outside {
		return fmt.Errorf("%w: the link %q leads outside it", ErrRefused, name)
	}

	return nil
}

func (mirror *Mirror) enter(found *inventory, name string, info fs.FileInfo, kind string, link string) {
	entry := Entry{
		Path: path.Join(mirror.Prefix, name), Kind: kind, Mode: uint32(info.Mode().Perm()),
		ModTime: info.ModTime().UnixNano(), Link: link, Owner: mirror.Owner,
	}

	if kind == "file" {
		entry.Size = info.Size()
	}

	found.entries = append(found.entries, entry)
	found.stamps[entry.Path] = stamp(info)
}

// plan marks the files that an earlier pass seems to have copied and asks whether the rest may be.
func (mirror *Mirror) plan(tally *Tally) error {
	entries := tally.Header.Entries
	missing := int64(0)

	for index := range entries {
		entry := &entries[index]

		if entry.Kind != "file" {
			continue
		}

		if entry.Size > math.MaxInt64-tally.Bytes {
			return fmt.Errorf("%w: its size cannot be counted", ErrRefused)
		}

		tally.Bytes += entry.Size

		info, err := os.Lstat(mirror.locate(*entry))

		entry.Reuse = err == nil && info.Mode().IsRegular() && info.Size() == entry.Size &&
			info.ModTime().UnixNano() == entry.ModTime

		if !entry.Reuse {
			missing += entry.Size
		}
	}

	return mirror.Admit(tally.Bytes, missing)
}

func (mirror *Mirror) locate(entry Entry) string {
	return filepath.Join(mirror.Destination, filepath.FromSlash(entry.Path))
}

// transcribe brings every entry to the destination. It returns the files whose copies it has read back.
func (mirror *Mirror) transcribe(ctx context.Context, tally *Tally) (map[string]bool, error) {
	entries := tally.Header.Entries
	proven := map[string]bool{}

	var directories []Entry
	var done int64

	for index := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		entry := &entries[index]
		target := mirror.locate(*entry)

		switch entry.Kind {
		case "dir":
			if err := ensureDirectory(target, entry.Mode); err != nil {
				return nil, err
			}

			directories = append(directories, *entry)
		case "symlink":
			if err := placeLink(target, *entry); err != nil {
				return nil, err
			}
		default:
			// The manifest keeps the size that was listed, and the copy may have another by now.
			size := entry.Size
			err := mirror.carry(ctx, entry, target, tally, proven)

			if mirror.tolerates(err) {
				tally.Unsettled++
			} else if err != nil {
				return nil, err
			}

			done += size

			mirror.Report(done, tally.Bytes)
		}
	}

	return proven, settleDirectories(mirror.Destination, directories)
}

// carry copies one file unless the destination already has it.
func (mirror *Mirror) carry(
	ctx context.Context,
	entry *Entry,
	target string,
	tally *Tally,
	proven map[string]bool,
) error {
	if entry.Reuse && mirror.Final {
		same, err := mirror.compare(ctx, entry, target)

		if err != nil {
			return err
		}

		entry.Reuse = same
		proven[entry.Path] = same
	}

	if !entry.Reuse {
		if err := mirror.copy(ctx, entry, target); err != nil {
			return fmt.Errorf("copy %q: %w", entry.Path, err)
		}

		tally.Copied += entry.Size
	}

	return settleEntry(target, *entry)
}

// compare reads both copies of a file. Size and time alone do not prove that they are the same.
func (mirror *Mirror) compare(ctx context.Context, entry *Entry, target string) (bool, error) {
	file, _, err := mirror.open(entry.Path)

	if err != nil {
		return false, err
	}

	defer file.Close()

	source, err := hashReader(ctx, file)

	if err != nil {
		return false, err
	}

	kept, err := hashFile(ctx, target)

	if err != nil {
		return false, err
	}

	entry.Digest = source

	return source == kept, nil
}

// copy writes the file as it is now and refuses it if it changed meanwhile.
func (mirror *Mirror) copy(ctx context.Context, entry *Entry, target string) error {
	file, before, err := mirror.open(entry.Path)

	if err != nil {
		return err
	}

	defer file.Close()

	if mirror.Final && (before.Size() != entry.Size || before.ModTime().UnixNano() != entry.ModTime) {
		return ErrChanged
	}

	entry.Size, entry.ModTime = before.Size(), before.ModTime().UnixNano()
	entry.Mode = uint32(before.Mode().Perm())

	return storeFile(ctx, file, target, *entry, filesDurable, func(digest string) error {
		after, err := file.Stat()

		if err != nil {
			return err
		}

		if stamp(after) != stamp(before) {
			return ErrChanged
		}

		entry.Digest = digest

		return nil
	})
}

// open opens a regular file of the source for reading and never waits for the other end of a pipe.
func (mirror *Mirror) open(name string) (*os.File, fs.FileInfo, error) {
	relative := strings.TrimPrefix(name, mirror.Prefix+"/")
	file, err := mirror.Source.OpenFile(filepath.FromSlash(relative), os.O_RDONLY|unblocked, 0)

	if err != nil {
		return nil, nil, settle(err)
	}

	info, err := file.Stat()

	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("%w: %s is no longer a file", ErrChanged, relative)
	}

	if err != nil {
		return nil, nil, errors.Join(err, file.Close())
	}

	return file, info, nil
}

// confirm looks at the source again. Anything touched since the first look means that it was still in use.
func (mirror *Mirror) confirm(ctx context.Context, earlier inventory) error {
	found, err := mirror.survey(ctx)

	if err != nil {
		return err
	}

	for name, seen := range found.stamps {
		if earlier.stamps[name] != seen {
			return fmt.Errorf("%w: %s was written to", ErrChanged, name)
		}
	}

	if len(found.stamps) != len(earlier.stamps) {
		return fmt.Errorf("%w: entries were deleted", ErrChanged)
	}

	return nil
}

// stamp describes an entry closely enough to notice a write.
func stamp(info fs.FileInfo) string {
	return fmt.Sprintf("%v %d %d %s", info.Mode(), info.Size(), info.ModTime().UnixNano(), lastChange(info))
}
