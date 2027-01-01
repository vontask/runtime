// Package tree packs the files and volumes of an instance into one verifiable stream and unpacks it again.
//
// The format is bounded: one manifest and one run of file content. Each file is verified against the digest in the
// manifest, and the transfer that carries the stream verifies its whole digest. Links are recreated without being
// followed, modes and modification times are restored, and special files are left out.
package tree

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

const (
	// Format names the stream layout.
	Format = "vontask-tree-1"

	// MaxManifest bounds the manifest that is read into memory.
	MaxManifest = 64 << 20

	// MaxEntries bounds one tree.
	MaxEntries = 2_000_000
)

var (
	// ErrChanged means that the source changed while it was packed or that unpacked content differs from its manifest.
	ErrChanged = errors.New("the tree changed while it was being moved")

	// ErrInvalid means that a manifest or a path in it cannot be trusted.
	ErrInvalid = errors.New("the tree manifest is not valid")
)

// Root is one directory that becomes a prefix in the tree. For example, files is the live files directory.
type Root struct {
	Prefix string

	Directory string
}

// Entry describes one directory, regular file, or symbolic link.
type Entry struct {
	Path string `json:"path"`

	Kind string `json:"kind"`

	Size int64 `json:"size,omitempty"`

	Digest string `json:"digest,omitempty"`

	Mode uint32 `json:"mode"`

	ModTime int64 `json:"mtime"`

	Link string `json:"link,omitempty"`

	// Owner is the numeric user and group as "user:group". It is empty when the source system has none.
	Owner string `json:"owner,omitempty"`

	// Reuse says that a later pass did not carry this file's content because the destination already holds the same
	// digest from an earlier verified pass. It is transport state and is not part of the list digest.
	Reuse bool `json:"reuse,omitempty"`
}

// Header is the manifest at the start of a stream.
type Header struct {
	Format string `json:"format"`

	Entries []Entry `json:"entries"`

	ContentBytes int64 `json:"contentBytes"`

	ListDigest string `json:"listDigest"`
}

// Total returns the size of the complete stream for a header whose JSON encoding has the given length.
func (header Header) Total(headerBytes int) int64 {
	return int64(4) + int64(headerBytes) + header.ContentBytes
}

func digestList(entries []Entry) string {
	hash := sha256.New()

	for _, entry := range entries {
		fmt.Fprintf(hash, "%s\x00%s\x00%d\x00%s\x00%s\x00%d\x00%d\x00%s\n",
			entry.Path, entry.Kind, entry.Size, entry.Digest, entry.Link, entry.Mode, entry.ModTime, entry.Owner)
	}

	return hex.EncodeToString(hash.Sum(nil))
}

// SafePath reports whether a path is a clean relative path below one of the allowed prefixes.
func SafePath(name string) bool {
	if name == "" || strings.ContainsRune(name, 0) || strings.Contains(name, "\\") {
		return false
	}

	if path.IsAbs(name) || path.Clean(name) != name {
		return false
	}

	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}

	if name == "files" || strings.HasPrefix(name, "files/") {
		return true
	}

	if rest, found := strings.CutPrefix(name, "volumes/"); found {
		volume, _, _ := strings.Cut(rest, "/")

		return volume != "" && !strings.HasPrefix(volume, ".")
	}

	return false
}

func validate(header Header) error {
	if header.Format != Format || len(header.Entries) > MaxEntries || header.ContentBytes < 0 {
		return ErrInvalid
	}

	for index, entry := range header.Entries {
		if !SafePath(entry.Path) {
			return fmt.Errorf("%w: unsafe path", ErrInvalid)
		}

		if index > 0 && header.Entries[index-1].Path >= entry.Path {
			return fmt.Errorf("%w: entries are not sorted", ErrInvalid)
		}

		switch entry.Kind {
		case "file":
			if entry.Size < 0 || len(entry.Digest) != 64 {
				return fmt.Errorf("%w: invalid file entry", ErrInvalid)
			}
		case "dir":
			if entry.Size != 0 || entry.Digest != "" || entry.Link != "" || entry.Reuse {
				return fmt.Errorf("%w: invalid directory entry", ErrInvalid)
			}
		case "symlink":
			if entry.Link == "" || entry.Size != 0 || entry.Digest != "" || entry.Reuse {
				return fmt.Errorf("%w: invalid link entry", ErrInvalid)
			}
		default:
			return fmt.Errorf("%w: unknown entry kind", ErrInvalid)
		}
	}

	if digestList(header.Entries) != header.ListDigest {
		return fmt.Errorf("%w: the list digest differs", ErrInvalid)
	}

	return nil
}

type sourceFile struct {
	entry Entry

	name string
}

// Spool surveys the roots and writes a complete stream to target. Files are hashed during the survey and again while
// they are copied, so a change between the two fails with ErrChanged. The target appears only once it is complete.
func Spool(ctx context.Context, roots []Root, target string) (Header, error) {
	return SpoolPass(ctx, roots, nil, target)
}

// SpoolPass surveys the roots for another pass. Files whose path, size, and digest match a file of the previous
// manifest are listed without their content, so that only changed or new files are carried. The full manifest is still
// written, and the destination verifies every listed file against it. A nil previous writes a complete pass.
func SpoolPass(ctx context.Context, roots []Root, previous []Entry, target string) (Header, error) {
	var entries []Entry
	var sources []sourceFile

	for _, root := range roots {
		if !SafePath(root.Prefix) {
			return Header{}, fmt.Errorf("%w: bad root prefix", ErrInvalid)
		}

		info, err := os.Lstat(root.Directory)

		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			return Header{}, err
		}

		if !info.IsDir() {
			return Header{}, fmt.Errorf("%w: root is not a directory", ErrInvalid)
		}

		err = filepath.WalkDir(root.Directory, func(name string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}

			if err := ctx.Err(); err != nil {
				return err
			}

			relative, err := filepath.Rel(root.Directory, name)

			if err != nil {
				return err
			}

			// The root itself is listed too, because an application may own it or depend on its mode.
			prefixed := path.Join(root.Prefix, filepath.ToSlash(relative))
			info, err := entry.Info()

			if err != nil {
				return err
			}

			listed := Entry{
				Path: prefixed, Mode: uint32(info.Mode().Perm()), ModTime: info.ModTime().UnixNano(), Owner: Owner(info),
			}

			switch {
			case entry.Type()&os.ModeSymlink != 0:
				link, err := os.Readlink(name)

				if err != nil {
					return err
				}

				listed.Kind, listed.Link = "symlink", link
			case entry.IsDir():
				listed.Kind = "dir"
			case entry.Type().IsRegular():
				listed.Kind, listed.Size = "file", info.Size()

				digest, err := hashFile(ctx, name)

				if err != nil {
					return err
				}

				listed.Digest = digest
				sources = append(sources, sourceFile{entry: listed, name: name})
			default:
				return nil
			}

			entries = append(entries, listed)

			return nil
		})

		if err != nil {
			return Header{}, err
		}
	}

	slices.SortFunc(entries, func(first, second Entry) int { return strings.Compare(first.Path, second.Path) })

	for index := 1; index < len(entries); index++ {
		if entries[index].Path == entries[index-1].Path {
			return Header{}, fmt.Errorf("%w: two roots share a path", ErrInvalid)
		}
	}

	earlier := make(map[string]Entry, len(previous))

	for _, entry := range previous {
		if entry.Kind == "file" {
			earlier[entry.Path] = entry
		}
	}

	carried := make(map[string]bool, len(sources))

	for index := range entries {
		entry := &entries[index]

		if entry.Kind != "file" {
			continue
		}

		if prior, found := earlier[entry.Path]; found && prior.Kind == "file" && prior.Size == entry.Size &&
			prior.Digest == entry.Digest {
			entry.Reuse = true

			continue
		}

		carried[entry.Path] = true
	}

	sources = slices.DeleteFunc(sources, func(source sourceFile) bool {
		return !carried[source.entry.Path]
	})

	header := Header{Format: Format, Entries: entries, ListDigest: digestList(entries)}

	for _, entry := range entries {
		if !entry.Reuse {
			header.ContentBytes += entry.Size
		}
	}

	encoded, err := json.Marshal(header)

	if err != nil {
		return Header{}, fmt.Errorf("encode tree manifest: %w", err)
	}

	if len(encoded) > MaxManifest {
		return Header{}, fmt.Errorf("%w: the manifest is too large", ErrInvalid)
	}

	temporary := target + ".tmp"

	if err := os.RemoveAll(temporary); err != nil {
		return Header{}, err
	}

	file, err := os.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)

	if err != nil {
		return Header{}, err
	}

	writer := bufio.NewWriterSize(file, 256<<10)
	length := make([]byte, 4)
	binary.BigEndian.PutUint32(length, uint32(len(encoded)))

	_, err = writer.Write(length)

	if err == nil {
		_, err = writer.Write(encoded)
	}

	sorted := slices.Clone(sources)
	slices.SortFunc(sorted, func(first, second sourceFile) int { return strings.Compare(first.entry.Path, second.entry.Path) })

	for _, source := range sorted {
		if err != nil {
			break
		}

		err = copyChecked(ctx, writer, source)
	}

	if err == nil {
		err = writer.Flush()
	}

	if err == nil {
		err = file.Sync()
	}

	if closeErr := file.Close(); err == nil {
		err = closeErr
	}

	if err == nil {
		err = os.Rename(temporary, target)
	}

	if err != nil {
		_ = os.Remove(temporary)

		return Header{}, err
	}

	return header, nil
}

func hashFile(ctx context.Context, name string) (string, error) {
	file, err := os.Open(name)

	if err != nil {
		return "", err
	}

	defer file.Close()

	return hashReader(ctx, file)
}

func hashReader(ctx context.Context, reader io.Reader) (string, error) {
	hash := sha256.New()
	buffer := make([]byte, 256<<10)

	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}

		count, readErr := reader.Read(buffer)

		if count > 0 {
			hash.Write(buffer[:count])
		}

		if errors.Is(readErr, io.EOF) {
			return hex.EncodeToString(hash.Sum(nil)), nil
		}

		if readErr != nil {
			return "", readErr
		}
	}
}

func copyChecked(ctx context.Context, writer io.Writer, source sourceFile) error {
	file, err := os.Open(source.name)

	if err != nil {
		return err
	}

	defer file.Close()

	hash := sha256.New()
	buffer := make([]byte, 256<<10)
	remaining := source.entry.Size

	for remaining > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}

		limited := buffer[:min(int64(len(buffer)), remaining)]
		count, readErr := file.Read(limited)

		if count > 0 {
			if _, err := writer.Write(limited[:count]); err != nil {
				return err
			}

			hash.Write(limited[:count])
			remaining -= int64(count)
		}

		if errors.Is(readErr, io.EOF) {
			break
		}

		if readErr != nil {
			return readErr
		}
	}

	if remaining != 0 {
		return ErrChanged
	}

	extra := make([]byte, 1)
	count, readErr := file.Read(extra)

	if count > 0 || (readErr != nil && !errors.Is(readErr, io.EOF)) {
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return readErr
		}

		return ErrChanged
	}

	if hex.EncodeToString(hash.Sum(nil)) != source.entry.Digest {
		return ErrChanged
	}

	return nil
}

// ReadHeader returns the manifest of a stream without unpacking its content.
func ReadHeader(spool string) (Header, error) {
	file, err := os.Open(spool)

	if err != nil {
		return Header{}, err
	}

	defer file.Close()

	header, _, err := readHeader(bufio.NewReaderSize(file, 64<<10))

	return header, err
}

func readHeader(reader *bufio.Reader) (Header, int, error) {
	length := make([]byte, 4)

	if _, err := io.ReadFull(reader, length); err != nil {
		return Header{}, 0, fmt.Errorf("%w: missing manifest", ErrInvalid)
	}

	size := int(binary.BigEndian.Uint32(length))

	if size <= 0 || size > MaxManifest {
		return Header{}, 0, fmt.Errorf("%w: manifest size", ErrInvalid)
	}

	encoded := make([]byte, size)

	if _, err := io.ReadFull(reader, encoded); err != nil {
		return Header{}, 0, fmt.Errorf("%w: short manifest", ErrInvalid)
	}

	var header Header

	if err := json.Unmarshal(encoded, &header); err != nil {
		return Header{}, 0, fmt.Errorf("%w: manifest JSON", ErrInvalid)
	}

	if err := validate(header); err != nil {
		return Header{}, 0, err
	}

	return header, size, nil
}

// Unpack writes a complete stream below the destination root, which must be empty or absent. Nothing above the
// destination is touched, and every file is checked against the manifest before it is left in place.
func Unpack(ctx context.Context, spool string, destination string) (Header, error) {
	return UnpackPass(ctx, spool, destination, false)
}

// UnpackPass unpacks a stream. With incremental true the destination holds the verified result of an earlier pass:
// removed entries are deleted, changed and new files replace their old ones, reused files are read back and checked,
// and the complete tree is verified against the header before returning.
func UnpackPass(ctx context.Context, spool string, destination string, incremental bool) (Header, error) {
	file, err := os.Open(spool)

	if err != nil {
		return Header{}, err
	}

	defer file.Close()

	reader := bufio.NewReaderSize(file, 256<<10)
	header, _, err := readHeader(reader)

	if err != nil {
		return Header{}, err
	}

	if err := validateLayout(header); err != nil {
		return Header{}, err
	}

	if err := os.MkdirAll(destination, 0o700); err != nil {
		return Header{}, err
	}

	desired := make(map[string]Entry, len(header.Entries))

	for _, entry := range header.Entries {
		if entry.Reuse && !incremental {
			return Header{}, fmt.Errorf("%w: reused file in a complete pass", ErrInvalid)
		}

		desired[entry.Path] = entry
	}

	if incremental {
		if err := removeUnwanted(ctx, destination, desired, implicitDirectories(header)); err != nil {
			return Header{}, err
		}
	}

	var directories []Entry

	for _, entry := range header.Entries {
		if err := ctx.Err(); err != nil {
			return Header{}, err
		}

		target := filepath.Join(destination, filepath.FromSlash(entry.Path))

		switch entry.Kind {
		case "dir":
			if err := ensureDirectory(target, entry.Mode); err != nil {
				return Header{}, err
			}

			directories = append(directories, entry)
		case "symlink":
			if err := placeLink(target, entry); err != nil {
				return Header{}, err
			}
		case "file":
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				return Header{}, err
			}

			if entry.Reuse {
				if err := verifyExistingFile(ctx, target, entry); err != nil {
					return Header{}, err
				}
			} else if err := unpackFile(ctx, reader, target, entry); err != nil {
				return Header{}, err
			}

			if err := settleEntry(target, entry); err != nil {
				return Header{}, err
			}
		default:
			return Header{}, ErrInvalid
		}
	}

	extra := make([]byte, 1)
	count, readErr := reader.Read(extra)

	if count > 0 || (readErr != nil && !errors.Is(readErr, io.EOF)) {
		return Header{}, fmt.Errorf("%w: extra content", ErrInvalid)
	}

	if err := settleDirectories(destination, directories); err != nil {
		return Header{}, err
	}

	if err := verifyTree(ctx, destination, header, nil); err != nil {
		return Header{}, err
	}

	return header, nil
}

func placeLink(target string, entry Entry) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}

	if err := removeExisting(target); err != nil {
		return err
	}

	if err := os.Symlink(entry.Link, target); err != nil {
		return err
	}

	return Assign(target, entry.Owner)
}

// settleEntry gives a file or directory its owner, mode, and time, in the order in which none undoes another.
func settleEntry(target string, entry Entry) error {
	if err := Assign(target, entry.Owner); err != nil {
		return err
	}

	if err := os.Chmod(target, fs.FileMode(entry.Mode)); err != nil {
		return err
	}

	when := time.Unix(0, entry.ModTime)

	return os.Chtimes(target, when, when)
}

// settleDirectories runs last, because writing an entry changes the time of the directory above it and a mode may
// forbid writing. The innermost come first.
func settleDirectories(destination string, directories []Entry) error {
	for _, entry := range slices.Backward(directories) {
		if err := settleEntry(filepath.Join(destination, filepath.FromSlash(entry.Path)), entry); err != nil {
			return err
		}
	}

	return nil
}

func validateLayout(header Header) error {
	types := make(map[string]string, len(header.Entries))

	for _, entry := range header.Entries {
		for parent := path.Dir(entry.Path); parent != "." && parent != "/"; parent = path.Dir(parent) {
			if kind, exists := types[parent]; exists && kind != "dir" {
				return fmt.Errorf("%w: a parent is not a directory", ErrInvalid)
			}
		}

		types[entry.Path] = entry.Kind
	}

	return nil
}

func removeExisting(target string) error {
	info, err := os.Lstat(target)

	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}

	if info.IsDir() {
		return os.RemoveAll(target)
	}

	return os.Remove(target)
}

func ensureDirectory(target string, mode uint32) error {
	info, err := os.Lstat(target)

	if err == nil && !info.IsDir() {
		if err := os.RemoveAll(target); err != nil {
			return err
		}
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	return os.MkdirAll(target, fs.FileMode(mode|0o700))
}

// removeUnwanted deletes entries of the earlier pass that the new manifest no longer contains. It never leaves the
// destination root and never follows symbolic links.
func implicitDirectories(header Header) map[string]bool {
	implicit := map[string]bool{}

	for _, entry := range header.Entries {
		for parent := path.Dir(entry.Path); parent != "." && parent != "/"; parent = path.Dir(parent) {
			if !strings.HasPrefix(parent, "files") && !strings.HasPrefix(parent, "volumes") {
				break
			}

			implicit[parent] = true
		}
	}

	return implicit
}

func removeUnwanted(
	ctx context.Context,
	destination string,
	desired map[string]Entry,
	implicit map[string]bool,
) error {
	var removal []string

	err := filepath.WalkDir(destination, func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}

		if err := ctx.Err(); err != nil {
			return err
		}

		relative, err := filepath.Rel(destination, name)

		if err != nil || relative == "." {
			return err
		}

		prefixed := filepath.ToSlash(relative)

		wanted, exists := desired[prefixed]

		if !exists {
			if entry.IsDir() && implicit[prefixed] {
				return nil
			}

			removal = append(removal, name)

			if entry.IsDir() {
				return filepath.SkipDir
			}

			return nil
		}

		if entry.IsDir() != (wanted.Kind == "dir") {
			removal = append(removal, name)

			if entry.IsDir() {
				return filepath.SkipDir
			}
		}

		return nil
	})

	if err != nil {
		return err
	}

	for _, name := range removal {
		if err := os.RemoveAll(name); err != nil {
			return err
		}
	}

	return nil
}

func verifyExistingFile(ctx context.Context, target string, entry Entry) error {
	info, err := os.Lstat(target)

	if err != nil || !info.Mode().IsRegular() || info.Size() != entry.Size {
		return ErrChanged
	}

	digest, err := hashFile(ctx, target)

	if err != nil {
		return err
	}

	if digest != entry.Digest {
		return ErrChanged
	}

	return nil
}

// verifyTree lists the destination again, hashes every file, and compares the result with the manifest. Files in proven
// were already read back and compared during the same pass, so only their description is checked.
func verifyTree(ctx context.Context, destination string, header Header, proven map[string]bool) error {
	expected := make(map[string]Entry, len(header.Entries))

	for _, entry := range header.Entries {
		expected[entry.Path] = entry
	}

	implicit := implicitDirectories(header)
	seen := 0

	err := filepath.WalkDir(destination, func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}

		if err := ctx.Err(); err != nil {
			return err
		}

		relative, err := filepath.Rel(destination, name)

		if err != nil || relative == "." {
			return err
		}

		entryPath := filepath.ToSlash(relative)
		wanted, exists := expected[entryPath]

		if !exists {
			if entry.IsDir() && implicit[entryPath] {
				return nil
			}

			return fmt.Errorf("%w: unexpected entry %s", ErrChanged, entryPath)
		}

		info, err := entry.Info()

		if err != nil {
			return err
		}

		if !owned(info, wanted.Owner) {
			return fmt.Errorf("%w: owner differs for %s", ErrChanged, entryPath)
		}

		switch wanted.Kind {
		case "dir":
			if !entry.IsDir() {
				return fmt.Errorf("%w: %s is not a directory", ErrChanged, entryPath)
			}

			if runtime.GOOS != "windows" && uint32(info.Mode().Perm()) != wanted.Mode {
				return fmt.Errorf("%w: mode differs for %s", ErrChanged, entryPath)
			}
		case "symlink":
			if entry.Type()&os.ModeSymlink == 0 {
				return fmt.Errorf("%w: %s is not a symbolic link", ErrChanged, entryPath)
			}

			link, err := os.Readlink(name)

			if err != nil || link != wanted.Link {
				return fmt.Errorf("%w: link differs for %s", ErrChanged, entryPath)
			}
		case "file":
			if !entry.Type().IsRegular() || info.Size() != wanted.Size {
				return fmt.Errorf("%w: file differs for %s", ErrChanged, entryPath)
			}

			if !proven[entryPath] {
				digest, err := hashFile(ctx, name)

				if err != nil {
					return err
				}

				if digest != wanted.Digest {
					return fmt.Errorf("%w: digest differs for %s", ErrChanged, entryPath)
				}
			}

			if runtime.GOOS != "windows" && uint32(info.Mode().Perm()) != wanted.Mode {
				return fmt.Errorf("%w: mode differs for %s", ErrChanged, entryPath)
			}
		default:
			return ErrInvalid
		}

		seen++

		return nil
	})

	if err != nil {
		return err
	}

	if seen != len(header.Entries) {
		return fmt.Errorf("%w: %d entries, want %d", ErrChanged, seen, len(header.Entries))
	}

	return nil
}

func unpackFile(ctx context.Context, reader io.Reader, target string, entry Entry) error {
	return storeFile(ctx, reader, target, entry, true, func(digest string) error {
		if digest != entry.Digest {
			return ErrChanged
		}

		return nil
	})
}

// storeFile writes the next bytes of the reader beside the target and renames them into place once accept agrees with
// their digest. A durable file has reached the disk before it gets its name.
func storeFile(
	ctx context.Context,
	reader io.Reader,
	target string,
	entry Entry,
	durable bool,
	accept func(digest string) error,
) error {
	temporary, err := os.CreateTemp(filepath.Dir(target), ".tree-*")

	if err != nil {
		return err
	}

	name := temporary.Name()
	file := temporary
	cleanup := func() {
		_ = file.Close()
		_ = os.Remove(name)
	}

	hash := sha256.New()
	buffer := make([]byte, 256<<10)
	remaining := entry.Size

	for remaining > 0 {
		if err := ctx.Err(); err != nil {
			cleanup()

			return err
		}

		limited := buffer[:min(int64(len(buffer)), remaining)]
		count, readErr := io.ReadFull(reader, limited)

		if count > 0 {
			if _, err := file.Write(limited[:count]); err != nil {
				cleanup()

				return err
			}

			hash.Write(limited[:count])
			remaining -= int64(count)
		}

		if readErr != nil {
			cleanup()

			if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
				return ErrChanged
			}

			return readErr
		}
	}

	if err := accept(hex.EncodeToString(hash.Sum(nil))); err != nil {
		cleanup()

		return err
	}

	if durable {
		if err := file.Sync(); err != nil {
			cleanup()

			return err
		}
	}

	if err := file.Close(); err != nil {
		_ = os.Remove(name)

		return err
	}

	if err := os.Chmod(name, fs.FileMode(entry.Mode)); err != nil {
		_ = os.Remove(name)

		return err
	}

	if err := removeExisting(target); err != nil {
		_ = os.Remove(name)

		return err
	}

	if err := os.Rename(name, target); err != nil {
		_ = os.Remove(name)

		return err
	}

	return nil
}
