package assets

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/intake"
	"github.com/vontask/runtime/internal/sensitive"
)

const (
	// textLimit bounds one text file in bytes that is examined.
	textLimit = 4 << 20

	// expandLimit bounds what is unpacked from one archive in bytes.
	expandLimit = 1 << 30

	memberLimit = 100_000

	// headSize is how much of a file tells text from everything else.
	headSize = 1 << 10

	windowSize = 1 << 20
)

var (
	// programs are archives whose settings are defaults that everybody receives with the program.
	programs = []string{".jar", ".war", ".ear"}

	errExhausted = errors.New("the archive is larger than what is examined")
)

// inspector examines the text in one stored object.
type inspector struct {
	store asset.Store

	key string

	size int64

	name string

	detector *sensitive.Detector

	// only limits the inspection to these paths. Nil means all of them.
	only map[string]bool

	places []intake.Place

	// partial is true once something was left out.
	partial bool

	expanded int64

	members int
}

// inspect reads the object. An archive that is damaged or too large counts as partly examined. An error means that the
// storage failed, so another attempt may succeed.
func (inspector *inspector) inspect(ctx context.Context) error {
	source := &window{ctx: ctx, store: inspector.store, key: inspector.key, size: inspector.size}

	defer source.close()

	head := make([]byte, min(headSize, inspector.size))

	if _, err := source.ReadAt(head, 0); err != nil {
		return fmt.Errorf("read asset: %w", err)
	}

	var err error

	reader := io.NewSectionReader(source, 0, inspector.size)

	switch {
	case bytes.HasPrefix(head, []byte("PK\x03\x04")) || bytes.HasPrefix(head, []byte("PK\x05\x06")):
		err = inspector.readZip(source)
	case bytes.HasPrefix(head, []byte{0x1f, 0x8b}):
		err = inspector.readPacked(reader)
	case len(head) >= 262 && string(head[257:262]) == "ustar":
		err = inspector.readTar(reader)
	default:
		err = inspector.readMember(inspector.name, inspector.size, reader)
	}

	if source.failure != nil {
		return fmt.Errorf("read asset: %w", source.failure)
	}

	inspector.partial = inspector.partial || err != nil

	return nil
}

func (inspector *inspector) readZip(source io.ReaderAt) error {
	archive, err := zip.NewReader(source, inspector.size)

	if err != nil {
		return err
	}

	for _, member := range archive.File {
		if member.FileInfo().IsDir() {
			continue
		}

		if err := inspector.count(); err != nil {
			return err
		}

		if !inspector.wants(member.Name) {
			continue
		}

		content, err := member.Open()

		if err != nil {
			inspector.partial = true

			continue
		}

		err = inspector.readMember(member.Name, int64(min(member.UncompressedSize64, 1<<62)), content)

		_ = content.Close()

		if errors.Is(err, errExhausted) {
			return err
		}

		inspector.partial = inspector.partial || err != nil
	}

	return nil
}

// readPacked reads a compressed archive, or a single compressed file.
func (inspector *inspector) readPacked(source io.Reader) error {
	unpacked, err := gzip.NewReader(bufio.NewReader(source))

	if err != nil {
		return err
	}

	content := bufio.NewReaderSize(&meter{inspector: inspector, source: unpacked}, headSize)
	head, err := content.Peek(262)

	if len(head) == 262 && string(head[257:]) == "ustar" {
		return inspector.readTar(content)
	}

	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}

	return inspector.readMember(strings.TrimSuffix(inspector.name, path.Ext(inspector.name)), -1, content)
}

func (inspector *inspector) readTar(source io.Reader) error {
	archive := tar.NewReader(source)

	for {
		header, err := archive.Next()

		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			return err
		}

		if header.Typeflag != tar.TypeReg {
			continue
		}

		if err := inspector.count(); err != nil {
			return err
		}

		if !inspector.wants(header.Name) {
			continue
		}

		if err := inspector.readMember(header.Name, header.Size, archive); err != nil {
			return err
		}
	}
}

func (inspector *inspector) count() error {
	inspector.members++

	if inspector.members > memberLimit {
		return errExhausted
	}

	return nil
}

func (inspector *inspector) wants(name string) bool {
	return inspector.only == nil || inspector.only[clean(name)]
}

// readMember examines one file if it is text. The size is negative when only reading tells it.
func (inspector *inspector) readMember(name string, size int64, source io.Reader) error {
	head := make([]byte, headSize)
	count, err := io.ReadFull(source, head)

	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return err
	}

	head = head[:count]

	if !readable(head, count == headSize) {
		return nil
	}

	if size > textLimit {
		inspector.partial = true

		return nil
	}

	rest, err := io.ReadAll(io.LimitReader(source, textLimit-int64(count)+1))

	if err != nil {
		return err
	}

	inspector.expanded += int64(count + len(rest))

	if inspector.expanded > expandLimit {
		return errExhausted
	}

	content := slices.Concat(head, rest)

	if len(content) > textLimit {
		inspector.partial = true

		return nil
	}

	if !readable(content, false) {
		return nil
	}

	subject := intake.Subject{Kind: intake.KindFile, Path: clean(name), Content: content}

	program := slices.Contains(programs, strings.ToLower(path.Ext(inspector.name)))

	for _, place := range subject.Examine(inspector.detector) {
		// An asset is delivered exactly as it was uploaded.
		place.Extractable = false

		if place.Confidence == sensitive.Likely && program {
			place.Confidence = sensitive.Possible
		}

		inspector.places = append(inspector.places, place)
	}

	return nil
}

// readable reports whether the content is text. A beginning may end within a character.
func readable(content []byte, cut bool) bool {
	if bytes.IndexByte(content, 0) >= 0 {
		return false
	}

	for removed := 0; cut && removed < utf8.UTFMax && !utf8.Valid(content) && len(content) > 0; removed++ {
		content = content[:len(content)-1]
	}

	return utf8.Valid(content)
}

func clean(name string) string {
	return strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(name, `\`, "/")), "/")
}

// meter stops an archive that unpacks to far more than its size suggests.
type meter struct {
	inspector *inspector

	source io.Reader
}

func (meter *meter) Read(buffer []byte) (int, error) {
	count, err := meter.source.Read(buffer)
	meter.inspector.expanded += int64(count)

	if meter.inspector.expanded > expandLimit {
		return count, errExhausted
	}

	return count, err
}

// window reads an object at any offset. It keeps one stretch in memory and one connection open, because archives are
// mostly read in order.
type window struct {
	ctx context.Context

	store asset.Store

	key string

	size int64

	body io.ReadCloser

	// next is the offset that the open connection continues at.
	next int64

	start int64

	held []byte

	// failure tells a storage that failed from an archive that is damaged.
	failure error
}

func (window *window) ReadAt(target []byte, offset int64) (int, error) {
	count := 0

	for count < len(target) {
		position := offset + int64(count)

		if position >= window.size {
			return count, io.EOF
		}

		if position < window.start || position >= window.start+int64(len(window.held)) {
			if err := window.fetch(position); err != nil {
				return count, err
			}
		}

		count += copy(target[count:], window.held[position-window.start:])
	}

	return count, nil
}

func (window *window) fetch(position int64) error {
	if window.body == nil || window.next != position {
		window.close()

		body, err := window.store.Open(window.ctx, window.key, position)

		if err != nil {
			window.failure = err

			return err
		}

		window.body, window.next = body, position
	}

	if window.held == nil {
		window.held = make([]byte, 0, windowSize)
	}

	window.held = window.held[:min(windowSize, window.size-position)]
	window.start = position

	if _, err := io.ReadFull(window.body, window.held); err != nil {
		window.failure, window.held = err, window.held[:0]

		return err
	}

	window.next += int64(len(window.held))

	return nil
}

func (window *window) close() {
	if window.body != nil {
		_ = window.body.Close()
	}

	window.body = nil
}
