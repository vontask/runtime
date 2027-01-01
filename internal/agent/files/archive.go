package files

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"cmp"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"time"
)

const (
	// memberLimit bounds the files and folders of one archive unless the options say otherwise.
	memberLimit = 50_000

	// indexLimit bounds what the index of a ZIP file with that many entries may make this process read, which has to
	// stay in memory. More entries raise it in proportion.
	indexLimit = 32 << 20
)

// entries returns how many files and folders one archive may hold.
func (tree *Tree) entries() int {
	return cmp.Or(tree.options.Entries, memberLimit)
}

// packer writes one archive format.
type packer interface {
	add(name string, info fs.FileInfo, content io.Reader, file PackedFile) error

	Close() error
}

type zipPacker struct {
	*zip.Writer
}

func (packer zipPacker) add(name string, info fs.FileInfo, content io.Reader, _ PackedFile) error {
	header := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: info.ModTime()}

	header.SetMode(info.Mode().Perm())

	if info.IsDir() {
		header.Name += "/"
		header.Method = zip.Store
		header.SetMode(fs.ModeDir | info.Mode().Perm())
	}

	writer, err := packer.CreateHeader(header)

	if err != nil || info.IsDir() {
		return err
	}

	_, err = io.Copy(writer, content)

	return err
}

type tarPacker struct {
	*tar.Writer

	compressor *gzip.Writer
}

func (packer tarPacker) add(name string, info fs.FileInfo, content io.Reader, _ PackedFile) error {
	header := &tar.Header{
		Name: name, Mode: int64(info.Mode().Perm()), ModTime: info.ModTime().Truncate(time.Second),
		Typeflag: tar.TypeReg, Size: info.Size(),
	}

	if info.IsDir() {
		header.Name += "/"
		header.Typeflag = tar.TypeDir
		header.Size = 0
	}

	if err := packer.WriteHeader(header); err != nil || info.IsDir() {
		return err
	}

	count, err := io.Copy(packer.Writer, content)

	if err == nil && count < info.Size() {
		return refuse(CodeChanged, "A file became shorter while it was being compressed.")
	}

	return err
}

func (packer tarPacker) Close() error {
	return errors.Join(packer.Writer.Close(), packer.compressor.Close())
}

// resumer is a packer that continues an archive after an interruption.
type resumer interface {
	// resume returns false for an entry that the archive holds already.
	resume(volume string, name string) bool
}

// excerpt is content that a resumer can skip instead of reading it.
type excerpt struct {
	contextual

	io.Seeker

	file interface{ Stat() (fs.FileInfo, error) }
}

// altered reports whether the file no longer matches what was listed of it.
func (subject excerpt) altered(listed PackedFile) bool {
	info, err := subject.file.Stat()

	return err != nil || info.Size() != listed.Size || !info.ModTime().Equal(listed.ModifiedAt)
}

func newPacker(name string, writer io.Writer) (packer, error) {
	switch lower := strings.ToLower(name); {
	case strings.HasSuffix(lower, ".zip"):
		return zipPacker{zip.NewWriter(writer)}, nil
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		compressor := gzip.NewWriter(writer)

		return tarPacker{tar.NewWriter(compressor), compressor}, nil
	default:
		return nil, refuse(CodeArchive, "The archive's name must end with .zip, .tar.gz, or .tgz.")
	}
}

// collection gathers files into one archive.
type collection struct {
	ctx     context.Context
	tree    *Tree
	owned   claims
	packer  packer
	limit   int64
	members int
	skipped int

	// rendered is true once something was included that may hold a secret.
	rendered bool

	// skipManaged leaves out all files a release owns.
	skipManaged bool

	exclude []string

	// prefix names the archive directory of the current volume, and volume names the volume in list entries.
	prefix string

	volume string

	// note records an entry that was left out, such as a rendered path of a backup.
	note func(PackedFile) error
}

// Compress stages an archive of files and folders. It returns how many entries were left out: links, special files, and
// files with secrets that the session may not reveal.
func (tree *Tree) Compress(ctx context.Context, names []string, target string, limit int64) (*Staged, int, error) {
	for _, name := range names {
		if err := checkOld(name); err != nil {
			return nil, 0, err
		}

		if err := tree.blocked(name); err != nil {
			return nil, 0, err
		}

		if err := tree.overlaps(name); err != nil {
			return nil, 0, err
		}
	}

	owned, err := tree.claims()

	if err != nil {
		return nil, 0, err
	}

	staged, err := tree.prepare(target)

	if err != nil {
		return nil, 0, err
	}

	if total, known := tree.Survey(ctx, names); known {
		tree.options.Meter.expect(total)
	}

	current := &collection{ctx: ctx, tree: tree, owned: owned, limit: limit}

	err = staged.fill(func(file io.Writer) error {
		budget, err := tree.budget(limit)

		if err != nil {
			return err
		}

		budget.writer = file

		// What was read says more about the progress than the size of the archive.
		budget.meter = nil

		buffered := bufio.NewWriterSize(budget, 64<<10)
		current.packer, err = newPacker(target, buffered)

		if err != nil {
			return err
		}

		for _, name := range names {
			if err := current.start(name); err != nil {
				return err
			}
		}

		if err := errors.Join(current.packer.Close(), buffered.Flush()); err != nil {
			return err
		}

		staged.Size = budget.written

		return nil
	})

	if err != nil {
		staged.Discard()

		return nil, 0, translate(err)
	}

	return staged, current.skipped, nil
}

func (collection *collection) start(name string) error {
	parent, err := collection.tree.enter(path.Dir(name), false)

	if err != nil {
		return err
	}

	defer parent.close()

	if name == "." {
		return collection.walk(parent.root, "", ".")
	}

	return collection.include(parent.root, path.Base(name), path.Base(name), name)
}

// include adds one entry. Label is its name in the archive and location its path among the live files.
func (collection *collection) include(parent *os.Root, name string, label string, location string) error {
	if err := collection.tree.covered(location); err != nil {
		return err
	}

	if err := collection.ctx.Err(); err != nil {
		return err
	}

	if strings.HasPrefix(strings.ToLower(name), reserved) {
		collection.skipped++

		return nil
	}

	info, err := parent.Lstat(name)

	if err != nil {
		return translate(err)
	}

	if !info.IsDir() && !info.Mode().IsRegular() {
		collection.skipped++

		return nil
	}

	if collection.excluded(location) {
		collection.skipped++

		return nil
	}

	if collection.members++; collection.members > collection.tree.entries() {
		return refuse(CodeArchive, "An archive can hold at most %d files and folders.", collection.tree.entries())
	}

	collection.tree.options.Meter.addItem()

	resumed, able := collection.packer.(resumer)
	wanted := !able || resumed.resume(collection.volume, location)
	archiveName := path.Join(collection.prefix, label)
	listed := PackedFile{Path: location, Volume: collection.volume}

	if info.IsDir() {
		child, err := descend(parent, name, false)

		if err != nil {
			return err
		}

		defer child.Close()

		if wanted {
			if err := collection.packer.add(archiveName, info, nil, listed); err != nil {
				return err
			}
		}

		return collection.walk(child, label, location)
	}

	file, info, err := openFile(parent, name)

	if err != nil {
		return err
	}

	defer file.Close()

	if err := collection.tree.checkLink(file, info); err != nil {
		return err
	}

	managed, secret := collection.owned.covers(location)

	if secret || collection.tree.identifies(collection.owned, info) {
		if !collection.tree.options.Reveal {
			if wanted && collection.skipManaged && collection.note != nil {
				listed.Size, listed.Mode, listed.ModifiedAt, listed.Rendered =
					info.Size(), info.Mode().Perm(), info.ModTime().UTC(), true

				if err := collection.note(listed); err != nil {
					return err
				}
			}

			collection.skipped++

			return nil
		}

		collection.rendered = true
	}

	if collection.skipManaged && managed {
		collection.skipped++

		return nil
	}

	// Reading more than the output may hold would let sparse files keep the machine busy for hours.
	if collection.limit -= info.Size(); collection.limit < 0 {
		return refuse(CodeSize, "The files are too large for one archive.")
	}

	if !wanted {
		return nil
	}

	content := io.NewSectionReader(file, 0, info.Size())

	source := excerpt{
		contextual: contextual{collection.ctx, metered{content, collection.tree.options.Meter}}, Seeker: content, file: file,
	}

	return collection.packer.add(archiveName, info, source, listed)
}

// excluded reports whether a path matches one of the collection's patterns. A pattern naming a folder excludes
// everything below it. Patterns that begin with volume:<name>/ apply only inside that volume; all others apply to
// the live directory.
func (collection *collection) excluded(location string) bool {
	for _, pattern := range collection.exclude {
		if collection.volume == "" {
			if strings.HasPrefix(pattern, "volume:") {
				continue
			}

			if matchesPattern(pattern, location) {
				return true
			}

			continue
		}

		prefix := "volume:" + collection.volume

		switch {
		case pattern == prefix || pattern == prefix+"/":
			return true
		case strings.HasPrefix(pattern, prefix+"/"):
			if matchesPattern(strings.TrimPrefix(pattern, prefix+"/"), location) {
				return true
			}
		}
	}

	return false
}

func matchesPattern(pattern string, location string) bool {
	if matchPath(pattern, location) || matchPath(strings.TrimSuffix(pattern, "/")+"/**", location) {
		return true
	}

	if strings.HasSuffix(pattern, "/") && (location == strings.TrimSuffix(pattern, "/") ||
		strings.HasPrefix(location, pattern)) {
		return true
	}

	return !strings.ContainsAny(pattern, "*?[") && (location == pattern || strings.HasPrefix(location, pattern+"/"))
}

// matchPath matches a glob against a slash-separated path. * stays in one segment and ** spans any number of them.
func matchPath(pattern, name string) bool {
	patternParts := strings.Split(pattern, "/")
	nameParts := strings.Split(name, "/")

	var match func(int, int) bool

	match = func(pi, ni int) bool {
		if pi == len(patternParts) {
			return ni == len(nameParts)
		}

		if patternParts[pi] == "**" {
			for skip := ni; skip <= len(nameParts); skip++ {
				if match(pi+1, skip) {
					return true
				}
			}

			return false
		}

		if ni == len(nameParts) {
			return false
		}

		ok, err := path.Match(patternParts[pi], nameParts[ni])

		if err != nil || !ok {
			return false
		}

		return match(pi+1, ni+1)
	}

	return match(0, 0)
}

func (collection *collection) walk(directory *os.Root, label string, location string) error {
	limit := collection.tree.entries()
	names, truncated, err := readNames(directory, limit)

	if err != nil {
		return err
	}

	if truncated {
		return refuse(CodeArchive, "An archive can hold at most %d files and folders.", limit)
	}

	slices.Sort(names)

	for _, name := range names {
		if path.Join(location, name) == marker {
			continue
		}

		err := collection.include(directory, name, path.Join(label, name), path.Join(location, name))

		var refusal *Refusal

		// The application may delete its own files at any time.
		if errors.As(err, &refusal) && refusal.Code == CodeMissing {
			continue
		}

		if err != nil {
			return err
		}
	}

	return nil
}

// member is one entry of an archive that is being extracted.
type member struct {
	name   string
	folder bool
	mode   fs.FileMode
}

// Extraction is an archive whose contents are complete but not in place.
type Extraction struct {
	staged  *Staged
	target  string
	source  *os.Root
	members []member
}

// Discard deletes what was not put in place.
func (extraction *Extraction) Discard() {
	_ = extraction.source.Close()

	extraction.staged.Discard()
}

// Extract unpacks an archive beside its destination, a folder that is created when it is missing. An archive that holds
// a link, a special file, or a path outside itself is refused as a whole.
func (tree *Tree) Extract(ctx context.Context, name string, target string, limit int64) (*Extraction, error) {
	if err := checkOld(name); err != nil {
		return nil, err
	}

	if err := tree.blocked(name); err != nil {
		return nil, err
	}

	if target = path.Clean(target); target != "." {
		if err := tree.blocked(target); err != nil {
			return nil, err
		}

		if err := tree.Create(target); err != nil {
			return nil, err
		}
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

	defer file.Close()

	if _, err := tree.vet(name, file, info); err != nil {
		return nil, err
	}

	// The placeholder only chooses the folder. Nothing gets that name.
	staged, err := tree.prepareInside(target)

	if err != nil {
		return nil, err
	}

	if err := staged.parent.root.Mkdir(staged.temporary, 0o700); err != nil {
		staged.Discard()

		return nil, err
	}

	source, err := staged.parent.root.OpenRoot(staged.temporary)

	if err != nil {
		staged.Discard()

		return nil, err
	}

	extraction := &Extraction{staged: staged, target: target, source: source}
	budget, err := tree.budget(limit)

	if err == nil {
		err = extraction.unpack(ctx, file, info.Size(), budget)
	}

	if err != nil {
		extraction.Discard()

		return nil, translate(err)
	}

	return extraction, nil
}

func (tree *Tree) prepareInside(name string) (*Staged, error) {
	parent, err := tree.enter(name, false)

	if err != nil {
		return nil, err
	}

	temporary := temporaryName()
	forget, err := tree.options.Mark(path.Join(parent.path, temporary))

	if err != nil {
		parent.close()

		return nil, err
	}

	return &Staged{tree: tree, parent: parent, temporary: temporary, forget: forget}, nil
}

func (extraction *Extraction) unpack(ctx context.Context, file *os.File, size int64, budget *budget) error {
	var magic [4]byte

	count, err := file.ReadAt(magic[:], 0)

	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}

	switch {
	case count == 4 && magic[0] == 'P' && magic[1] == 'K':
		return extraction.unpackZip(ctx, file, size, budget)
	case count >= 2 && magic[0] == 0x1f && magic[1] == 0x8b:
		return extraction.unpackTar(ctx, file, budget)
	default:
		return refuse(CodeArchive, "The file is not a ZIP or a compressed tar archive.")
	}
}

// frugal stops an archive whose index alone would fill the memory.
type frugal struct {
	source    io.ReaderAt
	remaining int64
}

func (reader *frugal) ReadAt(target []byte, offset int64) (int, error) {
	if reader.remaining -= int64(len(target)); reader.remaining < 0 {
		return 0, refuse(CodeArchive, "The archive's index is too large.")
	}

	return reader.source.ReadAt(target, offset)
}

func (extraction *Extraction) unpackZip(ctx context.Context, file *os.File, size int64, budget *budget) error {
	allowance := max(int64(extraction.staged.tree.entries())*indexLimit/memberLimit, indexLimit)
	bounded := &frugal{source: file, remaining: allowance}
	reader, err := zip.NewReader(bounded, size)

	var refusal *Refusal

	if errors.As(err, &refusal) {
		return refusal
	}

	if err != nil {
		return refuse(CodeArchive, "The ZIP file is damaged.")
	}

	bounded.remaining = 1 << 62

	total := Total{Items: int64(len(reader.File))}

	for _, item := range reader.File {
		// The sizes in the index are only claims, and a hostile one must not overflow the sum.
		total.Bytes += int64(min(item.UncompressedSize64, 1<<40))
	}

	extraction.staged.tree.options.Meter.expect(total)

	for _, item := range reader.File {
		const encrypted = 1

		if item.Flags&encrypted != 0 {
			return refuse(CodeArchive, "The ZIP file is encrypted.")
		}

		mode := item.Mode()

		// Archives made on Windows mark folders only by their names.
		if strings.HasSuffix(item.Name, "/") {
			mode |= fs.ModeDir
		}

		content, err := item.Open()

		if err != nil {
			return refuse(CodeArchive, "The ZIP file uses an unknown compression method or is damaged.")
		}

		err = extraction.store(ctx, item.Name, mode, content, budget)

		_ = content.Close()

		if err != nil {
			return err
		}
	}

	return nil
}

func (extraction *Extraction) unpackTar(ctx context.Context, file *os.File, budget *budget) error {
	decompressor, err := gzip.NewReader(contextual{ctx, file})

	if err != nil {
		return refuse(CodeArchive, "The compressed archive is damaged.")
	}

	defer decompressor.Close()

	reader := tar.NewReader(decompressor)

	for {
		header, err := reader.Next()

		if errors.Is(err, io.EOF) {
			return nil
		}

		if ctx.Err() != nil {
			return ctx.Err()
		}

		if err != nil {
			return refuse(CodeArchive, "The compressed archive is damaged.")
		}

		mode := header.FileInfo().Mode()

		switch header.Typeflag {
		case tar.TypeReg, tar.TypeDir:
		case tar.TypeXGlobalHeader:
			continue
		default:
			// A hard link has the mode of an ordinary file.
			mode |= fs.ModeIrregular
		}

		if err := extraction.store(ctx, header.Name, mode, reader, budget); err != nil {
			return err
		}
	}
}

// store writes one member into the private folder. The names in an archive are chosen by whoever made it.
func (extraction *Extraction) store(
	ctx context.Context,
	name string,
	mode fs.FileMode,
	content io.Reader,
	budget *budget,
) error {
	name = strings.TrimSuffix(strings.TrimPrefix(name, "./"), "/")

	if name == "" || name == "." {
		return nil
	}

	if err := checkNew(name); err != nil {
		return refuse(CodeArchive, "The archive holds a path that cannot be used here.")
	}

	if err := extraction.staged.tree.blocked(path.Join(extraction.target, name)); err != nil {
		return err
	}

	if !mode.IsDir() && !mode.IsRegular() {
		return refuse(CodeArchive, "The archive holds a link or a special file at %q.", name)
	}

	if limit := extraction.staged.tree.entries(); len(extraction.members) == limit {
		return refuse(CodeArchive, "The archive holds more than %d files and folders.", limit)
	}

	extraction.staged.tree.options.Meter.addItem()

	extraction.members = append(extraction.members, member{name: name, folder: mode.IsDir(), mode: mode.Perm()})

	if mode.IsDir() {
		if err := extraction.source.MkdirAll(name, 0o700); err != nil {
			return refuse(CodeArchive, "The archive holds a file and a folder with the same path.")
		}

		return ctx.Err()
	}

	if err := extraction.source.MkdirAll(path.Dir(name), 0o700); err != nil {
		return refuse(CodeArchive, "The archive holds a file and a folder with the same path.")
	}

	file, err := extraction.source.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)

	if errors.Is(err, fs.ErrExist) {
		return refuse(CodeArchive, "The archive holds %q more than once.", name)
	}

	if err != nil {
		return err
	}

	budget.writer = file

	_, err = io.Copy(budget, contextual{ctx, content})
	err = errors.Join(err, file.Close())

	var refusal *Refusal
	var failure *fs.PathError

	if err == nil || errors.As(err, &refusal) || errors.As(err, &failure) || ctx.Err() != nil {
		return err
	}

	return refuse(CodeArchive, "The archive is damaged at %q.", name)
}

// Commit moves the contents into place and returns how many files it wrote. Everything is checked before anything is
// moved. The caller must keep promotions away meanwhile.
func (extraction *Extraction) Commit(replace bool) (int, error) {
	tree := extraction.staged.tree

	if err := tree.confirm(extraction.staged.parent); err != nil {
		return 0, err
	}

	for _, item := range extraction.members {
		location := path.Join(extraction.target, item.name)

		if item.folder {
			if err := tree.obstruct(location); err != nil {
				return 0, err
			}

			continue
		}

		if err := tree.admit(location); err != nil {
			return 0, err
		}

		if err := tree.vacancy(location, replace); err != nil {
			return 0, err
		}
	}

	written := 0

	for _, item := range extraction.members {
		if err := extraction.settle(item, replace); err != nil {
			return written, err
		}

		if !item.folder {
			written++
		}
	}

	return written, nil
}

// vacancy refuses a file that would replace anything it must not.
func (tree *Tree) vacancy(name string, replace bool) error {
	parent, err := tree.enter(path.Dir(name), false)

	var refusal *Refusal

	if errors.As(err, &refusal) && refusal.Code == CodeMissing {
		return nil
	}

	if err != nil {
		return err
	}

	defer parent.close()

	info, err := parent.root.Lstat(path.Base(name))

	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case !info.Mode().IsRegular():
		return refuseKind(info, "file")
	case !replace:
		return refuse(CodeExists, "%q already exists.", name)
	default:
		return nil
	}
}

func (extraction *Extraction) settle(item member, replace bool) error {
	tree := extraction.staged.tree
	location := path.Join(extraction.target, item.name)
	directory := path.Dir(location)

	if item.folder {
		directory = location
	}

	opened, err := tree.enter(directory, true)

	if err != nil || item.folder {
		if err == nil {
			opened.close()
		}

		return err
	}

	defer opened.close()

	info, err := opened.root.Stat(".")

	if err != nil {
		return err
	}

	mode := 0o666 & info.Mode().Perm()

	if item.mode&0o100 != 0 {
		mode = info.Mode().Perm()
	}

	if err := inherit(extraction.source, item.name, info); err != nil {
		return err
	}

	if err := extraction.source.Chmod(item.name, mode); err != nil {
		return err
	}

	if err := tree.vacancy(location, replace); err != nil {
		return err
	}

	origin, err := extraction.source.OpenRoot(path.Dir(item.name) + "/.")

	if err != nil {
		return err
	}

	from := folder{root: origin, path: path.Join(extraction.target, extraction.staged.temporary, path.Dir(item.name))}

	defer from.close()

	return translate(rename(tree.root, from, path.Base(item.name), opened, path.Base(location)))
}
