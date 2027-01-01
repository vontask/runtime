package files

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/tree"
)

const (
	// sectionSize is how large a section of an archive becomes before the next one starts, and stretch how much content
	// it holds at most. An interruption costs no more than that.
	sectionSize = 16 << 20

	stretch = 1 << 30

	// block is the unit of a tar archive, whose end is marked by two empty ones.
	block = 512

	// BackupVolumePrefix names the reserved archive directory that holds volume entries. Live files never use it
	// because their names may not begin with .runtime-.
	BackupVolumePrefix = ".runtime-backup/volumes/"

	// KindVolume marks a list entry that declares an archived volume, including an empty one.
	KindVolume = "volume"
)

// VolumeRoot is one persistent volume archived beside the live directory.
type VolumeRoot struct {
	// Name is the volume's name, which is also its identity in the list.
	Name string

	// Directory is the volume's directory on the machine. It must not be a link.
	Directory string
}

// Records reads and replaces small files durably.
type Records struct {
	Read func(path string, target any) error

	Write func(path string, value any) error
}

// Bundle says where an archive is kept while it is packed, and what it may hold.
type Bundle struct {
	// Directory belongs to the archive alone and lies outside the live files.
	Directory string

	Records Records

	// Bytes limits the content before compression. Zero means no limit.
	Bytes int64

	// SkipManaged leaves out every file a release owns, including rendered ones. A backup records the rendered paths
	// in its list instead.
	SkipManaged bool

	// Exclude lists path patterns left out of the archive. Patterns beginning with volume:<name>/ apply to that
	// volume's paths; other patterns apply to the live directory.
	Exclude []string

	// Volumes lists persistent volumes to archive beside the live directory.
	Volumes []VolumeRoot
}

// OwnerRecord is the header record with the numeric user and group of an archived entry. Archives of other programs lack
// it, and their owners mean nothing on this machine.
const OwnerRecord = "VONTASK.owner"

// PackedFile describes one file as an archive holds it.
type PackedFile struct {
	// Path is the path within the live directory, or within the volume that Volume names.
	Path string `json:"path,omitempty"`

	// Volume names the volume that Path belongs to. It is empty for a live file and for a volume marker.
	Volume string `json:"volume,omitempty"`

	// Kind is "volume" for a marker that names an archived volume, including an empty one, and empty for a file.
	Kind string `json:"kind,omitempty"`

	Size int64 `json:"size"`

	Mode fs.FileMode `json:"mode"`

	ModifiedAt time.Time `json:"modifiedAt"`

	// Digest is the SHA-256 digest of the bytes in the archive, whatever has become of the file since.
	Digest string `json:"digest"`

	// Rendered marks a path a release renders, which is left out of a backup and rendered again on restore.
	Rendered bool `json:"rendered,omitempty"`

	// Changed marks a file that changed while it was packed.
	Changed bool `json:"changed,omitempty"`
}

// section is a run of the compressed archive in a file of its own. Every one is complete in itself, and readers of gzip
// accept them one after the other as a single file.
type section struct {
	Offset int64 `json:"offset"`

	Size int64 `json:"size"`
}

// cursor is a position between two bytes of the archive.
type cursor struct {
	// Path is the last entry that was begun. It is empty at the beginning.
	Path string `json:"path,omitempty"`

	// Open means that content of the entry is still to come. File describes it as its header does, without a digest.
	Open bool `json:"open,omitempty"`

	File PackedFile `json:"file"`

	// Offset is how much of the content is in the archive, and State the digest of that much.
	Offset int64 `json:"offset,omitempty"`

	State []byte `json:"state,omitempty"`
}

// progress is what survives a restart. It always describes the end of a section.
type progress struct {
	// Bound and Rendered are what a look at the folder has shown.
	Bound int64 `json:"bound"`

	Rendered bool `json:"rendered"`

	Cursor cursor `json:"cursor"`

	// Written is how much of the archive is complete, and State its digest so far. Only Sections are still here.
	Written int64 `json:"written"`

	State []byte `json:"state,omitempty"`

	Sections []section `json:"sections,omitempty"`

	// Listed is how long the list of files was.
	Listed int64 `json:"listed"`

	Skipped int `json:"skipped"`

	// Digest is set once all of the archive is written.
	Digest string `json:"digest,omitempty"`
}

// Packing is a folder on its way into a compressed tar archive. One caller writes with Fill while others read what is
// complete, so the archive never has to exist as a whole.
type Packing struct {
	tree   *Tree
	name   string
	bundle Bundle

	mutex    sync.RWMutex
	progress progress
	open     map[int64]*os.File

	// wanted is the end of the content that somebody waits for. News is closed and replaced when anything changes.
	wanted int64
	news   chan struct{}

	// What follows belongs to Fill.
	ctx        context.Context
	ahead      int64
	cursor     cursor
	content    hash.Hash
	whole      hash.Hash
	list       *os.File
	listed     int64
	file       *os.File
	compressor *gzip.Writer
	compressed int64
	raw        int64
}

// Pack continues an archive of a file or folder, or begins one by looking at everything that will be in it. The rules
// for what is left out are those of Compress.
func (tree *Tree) Pack(ctx context.Context, name string, bundle Bundle) (*Packing, error) {
	if err := checkOld(name); err != nil {
		return nil, err
	}

	volumes := map[string]bool{}

	for _, volume := range bundle.Volumes {
		if !release.ValidVolume(volume.Name) || volume.Directory == "" {
			return nil, refuse(CodePath, "The volume name or location is invalid.")
		}

		if volumes[volume.Name] {
			return nil, refuse(CodePath, "A volume is named more than once.")
		}

		volumes[volume.Name] = true
	}

	packing := &Packing{
		tree: tree, name: name, bundle: bundle, open: map[int64]*os.File{}, news: make(chan struct{}),
	}

	if bundle.Records.Read(packing.path("progress.json"), &packing.progress) == nil {
		return packing, nil
	}

	packing.progress = progress{}

	if err := os.MkdirAll(bundle.Directory, 0o700); err != nil {
		return nil, fmt.Errorf("prepare archive: %w", err)
	}

	survey := &survey{}
	surveyed, err := packing.gather(ctx, survey)

	if err != nil {
		return nil, err
	}

	if survey.entries == 0 && surveyed.members > 0 {
		return nil, refuse(CodeSecret, "The file may contain secrets, which need permission to reveal them.")
	}

	if survey.entries == 0 && surveyed.skipped > 0 && path.Clean(name) != "." {
		return nil, refuse(CodeSpecial, "Only files and folders can be packed.")
	}

	// Files may grow until they are packed.
	packing.progress.Bound = survey.bytes + survey.bytes/10 + sectionSize
	packing.progress.Rendered = surveyed.rendered

	return packing, packing.save()
}

// Discard deletes everything that is kept of an archive.
func (bundle Bundle) Discard() error {
	return os.RemoveAll(bundle.Directory)
}

func (packing *Packing) path(name string) string {
	return filepath.Join(packing.bundle.Directory, name)
}

func (packing *Packing) place(offset int64) string {
	return packing.path(strconv.FormatInt(offset, 10) + ".gz")
}

func (packing *Packing) save() error {
	if err := packing.bundle.Records.Write(packing.path("progress.json"), packing.progress); err != nil {
		return fmt.Errorf("save progress of archive: %w", err)
	}

	return nil
}

// gather shows everything that belongs in the archive to a packer, always in the same order.
func (packing *Packing) gather(ctx context.Context, packer packer) (*collection, error) {
	owned, err := packing.tree.claims()

	if err != nil {
		return nil, err
	}

	limit := packing.bundle.Bytes

	if limit == 0 {
		limit = math.MaxInt64
	}

	current := &collection{
		ctx: ctx, tree: packing.tree, owned: owned, limit: limit, packer: packer,
		skipManaged: packing.bundle.SkipManaged, exclude: packing.bundle.Exclude, note: packing.noteSkipped,
	}

	if err := current.start(packing.name); err != nil {
		return nil, translate(err)
	}

	for _, volume := range packing.bundle.Volumes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		tree, err := Open(volume.Directory, Options{Entries: packing.tree.entries()})

		if err != nil {
			return nil, err
		}

		current.tree, current.owned, current.skipManaged = tree, nil, false
		current.prefix, current.volume = BackupVolumePrefix+volume.Name+"/", volume.Name

		err = current.start(".")
		_ = tree.Close()

		if err != nil {
			return nil, translate(err)
		}
	}

	return current, nil
}

// noteVolumes records every archived volume, including those without files.
func (packing *Packing) noteVolumes() error {
	for _, volume := range packing.bundle.Volumes {
		if err := packing.noteSkipped(PackedFile{Volume: volume.Name, Kind: KindVolume}); err != nil {
			return err
		}
	}

	return nil
}

// survey adds up what an archive will hold.
type survey struct {
	entries int

	bytes int64
}

func (survey *survey) add(name string, info fs.FileInfo, _ io.Reader, _ PackedFile) error {
	survey.entries++
	survey.bytes += 4*block + 2*int64(len(name))

	if !info.IsDir() {
		survey.bytes += info.Size()
	}

	return nil
}

func (survey *survey) Close() error {
	return nil
}

// Bound returns how large the archive is expected to become at most.
func (packing *Packing) Bound() int64 {
	packing.mutex.RLock()

	defer packing.mutex.RUnlock()

	return packing.progress.Bound
}

// Rendered reports whether the archive holds something that may be a secret.
func (packing *Packing) Rendered() bool {
	packing.mutex.RLock()

	defer packing.mutex.RUnlock()

	return packing.progress.Rendered
}

// Result returns the size and the digest of the archive, or false while it is not complete.
func (packing *Packing) Result() (int64, string, bool) {
	packing.mutex.RLock()

	defer packing.mutex.RUnlock()

	return packing.progress.Written, packing.progress.Digest, packing.progress.Digest != ""
}

// Skipped returns how many entries were left out of a complete archive.
func (packing *Packing) Skipped() int {
	packing.mutex.RLock()

	defer packing.mutex.RUnlock()

	return packing.progress.Skipped
}

// List returns the path of a file with one PackedFile in JSON on each line, which is complete when the archive is.
func (packing *Packing) List() string {
	return packing.path("list.jsonl")
}

// Fill writes the archive until it is complete, but never more than the given number of bytes ahead of what somebody
// has waited for. After an error, or once the context has ended, a new Packing continues with the last section.
func (packing *Packing) Fill(ctx context.Context, ahead int64) error {
	if _, _, complete := packing.Result(); complete {
		return nil
	}

	packing.ctx, packing.ahead, packing.cursor = ctx, ahead, packing.progress.Cursor

	var err error

	if packing.whole, err = continueDigest(packing.progress.State); err != nil {
		return err
	}

	if packing.content, err = continueDigest(packing.cursor.State); err != nil {
		return err
	}

	packing.list, err = os.OpenFile(packing.List(), os.O_CREATE|os.O_RDWR, 0o600)

	if err != nil {
		return err
	}

	defer func() {
		_ = packing.list.Close()

		if packing.file != nil {
			_ = packing.file.Close()
		}
	}()

	// What was listed after the last section will be listed again.
	packing.listed = packing.progress.Listed

	if err := packing.list.Truncate(packing.listed); err != nil {
		return err
	}

	if err := packing.wait(); err != nil {
		return err
	}

	gathered, err := packing.gather(ctx, packing)

	if err != nil {
		return err
	}

	if packing.cursor.Open {
		return vanished()
	}

	if err := packing.noteVolumes(); err != nil {
		return err
	}

	packing.conclude(gathered)

	return translate(packing.Close())
}

func vanished() error {
	return refuse(CodeChanged, "A file was removed or became shorter while it was being packed.")
}

func continueDigest(state []byte) (hash.Hash, error) {
	whole := sha256.New()

	if len(state) == 0 {
		return whole, nil
	}

	if err := whole.(encoding.BinaryUnmarshaler).UnmarshalBinary(state); err != nil {
		return nil, refuse(CodeChanged, "The archive was begun by another version of the agent. Start again.")
	}

	return whole, nil
}

func (packing *Packing) conclude(gathered *collection) {
	packing.mutex.Lock()

	defer packing.mutex.Unlock()

	packing.progress.Skipped = gathered.skipped
	packing.progress.Rendered = packing.progress.Rendered || gathered.rendered
}

// resume implements resumer. Live entries come first in path order, then volumes in name order and their paths in
// path order.
func (packing *Packing) resume(volume string, name string) bool {
	if packing.cursor.Path == "" {
		return true
	}

	held := packing.cursor.File

	if volume != held.Volume {
		if volume == "" || held.Volume == "" {
			return volume != ""
		}

		return volume > held.Volume
	}

	order := slices.Compare(strings.Split(name, "/"), strings.Split(held.Path, "/"))

	return order > 0 || (order == 0 && packing.cursor.Open)
}

// rejoin continues in the middle of a file. A file that was touched meanwhile must still begin with what the archive
// holds, or the entry would consist of two versions.
func (packing *Packing) rejoin(info fs.FileInfo, content io.Reader) error {
	held := packing.cursor

	if held.File.Size == info.Size() && held.File.ModifiedAt.Equal(info.ModTime()) {
		seeker, able := content.(io.Seeker)

		if !able {
			return errors.New("the content cannot be continued")
		}

		_, err := seeker.Seek(held.Offset, io.SeekStart)

		return err
	}

	prefix := sha256.New()

	if _, err := io.CopyN(prefix, content, held.Offset); errors.Is(err, io.EOF) {
		return vanished()
	} else if err != nil {
		return err
	}

	if !bytes.Equal(prefix.Sum(nil), packing.content.Sum(nil)) {
		return refuse(CodeChanged, "A file changed while it was being packed.")
	}

	return nil
}

// add implements packer. Sections end only where the cursor describes exactly what the archive holds.
func (packing *Packing) add(name string, info fs.FileInfo, content io.Reader, file PackedFile) error {
	if packing.cursor.Open && (packing.cursor.Path != name || info.IsDir()) {
		return vanished()
	}

	var err error

	if packing.cursor.Open {
		err = packing.rejoin(info, content)
	} else {
		err = packing.begin(name, info, file)
	}

	if err != nil {
		return err
	}

	if info.IsDir() {
		return packing.turn(false)
	}

	buffer := make([]byte, 256<<10)
	current := &packing.cursor

	for current.Offset < current.File.Size {
		count, err := io.ReadFull(content, buffer[:min(int64(len(buffer)), current.File.Size-current.Offset)])

		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return vanished()
		}

		if err != nil {
			return err
		}

		packing.content.Write(buffer[:count])

		if err := packing.write(buffer[:count]); err != nil {
			return err
		}

		current.Offset += int64(count)

		if current.Offset == current.File.Size {
			break
		}

		if err := packing.turn(false); err != nil {
			return err
		}
	}

	if source, ok := content.(excerpt); ok {
		current.File.Changed = source.altered(current.File)
	}

	if err := packing.finish(); err != nil {
		return err
	}

	return packing.turn(false)
}

// begin writes the header of an entry.
func (packing *Packing) begin(name string, info fs.FileInfo, file PackedFile) error {
	header := &tar.Header{
		Name: name, Mode: int64(info.Mode().Perm()), ModTime: info.ModTime().Truncate(time.Second),
		Typeflag: tar.TypeReg, Size: info.Size(),
	}

	if owner := tree.Owner(info); owner != "" {
		header.PAXRecords = map[string]string{OwnerRecord: owner}
	}

	if info.IsDir() {
		header.Name += "/"
		header.Typeflag = tar.TypeDir
		header.Size = 0
	}

	// The writer of the library keeps its state in memory, so it writes only headers here.
	var encoded bytes.Buffer

	if err := tar.NewWriter(&encoded).WriteHeader(header); err != nil {
		return err
	}

	packing.content = sha256.New()

	file.Size, file.Mode = header.Size, info.Mode().Perm()
	file.ModifiedAt = info.ModTime().UTC()
	packing.cursor = cursor{Path: name, Open: !info.IsDir(), File: file}

	return packing.write(encoded.Bytes())
}

// finish fills the last block of a file and lists it.
func (packing *Packing) finish() error {
	current := &packing.cursor

	if excess := current.File.Size % block; excess > 0 {
		if err := packing.write(make([]byte, block-excess)); err != nil {
			return err
		}
	}

	current.File.Digest = hex.EncodeToString(packing.content.Sum(nil))
	line, err := json.Marshal(current.File)

	if err != nil {
		return err
	}

	line = append(line, '\n')

	if _, err := packing.list.WriteAt(line, packing.listed); err != nil {
		return err
	}

	packing.listed += int64(len(line))
	packing.cursor = cursor{Path: current.Path}

	return nil
}

// noteSkipped records a path left out of a backup because Runtime renders it.
func (packing *Packing) noteSkipped(file PackedFile) error {
	if packing.list == nil {
		return nil
	}

	line, err := json.Marshal(file)

	if err != nil {
		return err
	}

	line = append(line, '\n')

	if _, err := packing.list.WriteAt(line, packing.listed); err != nil {
		return err
	}

	packing.listed += int64(len(line))

	return nil
}

// Close implements packer and ends the archive.
func (packing *Packing) Close() error {
	if err := packing.write(make([]byte, 2*block)); err != nil {
		return err
	}

	return packing.turn(true)
}

// write adds bytes of the tar archive to the present section.
func (packing *Packing) write(content []byte) error {
	if packing.file == nil {
		if err := packing.start(); err != nil {
			return err
		}
	}

	packing.raw += int64(len(content))

	_, err := packing.compressor.Write(content)

	return err
}

func (packing *Packing) start() error {
	free, err := freeSpace(packing.bundle.Directory)

	if err != nil {
		return err
	}

	if free-headroom < 2*sectionSize {
		return refuse(CodeSpace, "The machine does not have enough free space to pack the folder.")
	}

	packing.file, err = os.OpenFile(
		packing.place(packing.progress.Written), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600,
	)

	if err != nil {
		return err
	}

	packing.compressed, packing.raw = 0, 0
	packing.compressor = gzip.NewWriter(&tally{packing: packing})

	return nil
}

// tally counts and hashes what the compressor writes.
type tally struct {
	packing *Packing
}

func (tally *tally) Write(content []byte) (int, error) {
	count, err := tally.packing.file.Write(content)

	tally.packing.compressed += int64(count)

	tally.packing.whole.Write(content[:count])

	return count, err
}

// turn ends the present section once it is large enough. The section counts only after the disk has it and the record
// that describes it.
func (packing *Packing) turn(last bool) error {
	if !last && packing.compressed < sectionSize && packing.raw < stretch {
		return nil
	}

	if err := errors.Join(packing.compressor.Close(), packing.file.Sync(), packing.list.Sync()); err != nil {
		return err
	}

	err := packing.file.Close()
	packing.file = nil

	if err != nil {
		return err
	}

	if err := packing.settle(last); err != nil || last {
		return err
	}

	return packing.wait()
}

func (packing *Packing) settle(last bool) error {
	state, err := packing.whole.(encoding.BinaryMarshaler).MarshalBinary()

	if err != nil {
		return err
	}

	if packing.cursor.Open {
		if packing.cursor.State, err = packing.content.(encoding.BinaryMarshaler).MarshalBinary(); err != nil {
			return err
		}
	}

	packing.mutex.Lock()

	defer packing.mutex.Unlock()

	// Readers see a section only once it is certain to survive.
	before := packing.progress
	current := &packing.progress

	current.Sections = append(slices.Clone(current.Sections), section{Offset: current.Written, Size: packing.compressed})
	current.Written += packing.compressed
	current.State, current.Cursor, current.Listed = state, packing.cursor, packing.listed

	if last {
		current.Digest = hex.EncodeToString(packing.whole.Sum(nil))
	}

	if err := packing.save(); err != nil {
		packing.progress = before

		return err
	}

	packing.announce()

	return nil
}

// announce wakes everybody who waits. The caller holds the mutex.
func (packing *Packing) announce() {
	close(packing.news)

	packing.news = make(chan struct{})
}

// wait returns when more of the archive may be written.
func (packing *Packing) wait() error {
	for {
		packing.mutex.RLock()

		room := packing.progress.Written < packing.wanted+packing.ahead
		news := packing.news

		packing.mutex.RUnlock()

		if room {
			return nil
		}

		select {
		case <-packing.ctx.Done():
			return context.Cause(packing.ctx)
		case <-news:
		}
	}
}

// Await returns how much of a run of bytes can be read, once all of it can or the archive has turned out to be shorter.
func (packing *Packing) Await(ctx context.Context, offset int64, size int64) (int64, error) {
	for {
		packing.mutex.Lock()

		if packing.wanted < offset+size {
			packing.wanted = offset + size

			packing.announce()
		}

		current, news := packing.progress, packing.news

		packing.mutex.Unlock()

		if offset < current.Written && (len(current.Sections) == 0 || offset < current.Sections[0].Offset) {
			return 0, refuse(CodeChanged, "This part of the archive is no longer kept.")
		}

		if current.Written >= offset+size || current.Digest != "" {
			return min(max(current.Written-offset, 0), size), nil
		}

		select {
		case <-ctx.Done():
			return 0, context.Cause(ctx)
		case <-news:
		}
	}
}

// ReadAt reads what Await has promised.
func (packing *Packing) ReadAt(target []byte, offset int64) (int, error) {
	packing.mutex.Lock()

	defer packing.mutex.Unlock()

	total := 0

	for _, item := range packing.progress.Sections {
		if total == len(target) {
			break
		}

		position := offset + int64(total) - item.Offset

		if position < 0 || position >= item.Size {
			continue
		}

		file := packing.open[item.Offset]

		if file == nil {
			var err error

			if file, err = os.Open(packing.place(item.Offset)); err != nil {
				return total, err
			}

			packing.open[item.Offset] = file
		}

		count, err := file.ReadAt(target[total:min(int64(len(target)), int64(total)+item.Size-position)], position)
		total += count

		if err != nil && !errors.Is(err, io.EOF) {
			return total, err
		}
	}

	if total < len(target) {
		return total, io.EOF
	}

	return total, nil
}

// Release deletes the sections that end before a position, because nobody will ask for them again.
func (packing *Packing) Release(position int64) error {
	packing.mutex.Lock()

	defer packing.mutex.Unlock()

	kept := slices.IndexFunc(packing.progress.Sections, func(item section) bool {
		return item.Offset+item.Size > position
	})

	if kept < 0 {
		kept = len(packing.progress.Sections)
	}

	if kept == 0 {
		return nil
	}

	passed := packing.progress.Sections[:kept]
	packing.progress.Sections = slices.Clone(packing.progress.Sections[kept:])

	if err := packing.save(); err != nil {
		return err
	}

	var failures []error

	for _, item := range passed {
		if file := packing.open[item.Offset]; file != nil {
			failures = append(failures, file.Close())

			delete(packing.open, item.Offset)
		}

		failures = append(failures, os.Remove(packing.place(item.Offset)))
	}

	return errors.Join(failures...)
}

// Stop closes what reading has opened. The archive stays for a later Packing.
func (packing *Packing) Stop() error {
	packing.mutex.Lock()

	defer packing.mutex.Unlock()

	var failures []error

	for _, file := range packing.open {
		failures = append(failures, file.Close())
	}

	clear(packing.open)

	return errors.Join(failures...)
}
