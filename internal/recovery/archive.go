package recovery

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vontask/runtime/internal/asset"
)

// partInfix separates the name of an object from the number of its part. A tar file states sizes in advance, so objects
// of unknown size are divided into parts that fit in memory.
const partInfix = ".part-"

// Recorder writes one complete backup as a tar file, for tools that take a stream.
type Recorder struct {
	// mutex allows one object at a time, because a tar file is sequential.
	mutex sync.Mutex

	writer *tar.Writer
}

func NewRecorder(target io.Writer) *Recorder {
	return &Recorder{writer: tar.NewWriter(target)}
}

func (recorder *Recorder) Store(ctx context.Context, key string, _ int64, source io.Reader) (Object, error) {
	recorder.mutex.Lock()

	defer recorder.mutex.Unlock()

	meter := NewMeter(source)
	buffer := make([]byte, partSize)

	for number := 0; ; number++ {
		count, err := io.ReadFull(meter, buffer)

		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return Object{}, err
		}

		if count > 0 {
			if err := errors.Join(ctx.Err(), recorder.write(fmt.Sprintf("%s%s%05d", key, partInfix, number), buffer[:count])); err != nil {
				return Object{}, err
			}
		}

		if err != nil {
			return Object{Key: key, Size: meter.Size(), Digest: meter.Digest()}, nil
		}
	}
}

func (recorder *Recorder) Save(_ context.Context, key string, content []byte) error {
	recorder.mutex.Lock()

	defer recorder.mutex.Unlock()

	return recorder.write(key, content)
}

func (recorder *Recorder) write(name string, content []byte) error {
	err := recorder.writer.WriteHeader(&tar.Header{
		Typeflag: tar.TypeReg, Name: name, Mode: 0o600, Size: int64(len(content)), ModTime: time.Now().UTC(),
	})

	if err == nil {
		_, err = recorder.writer.Write(content)
	}

	if err != nil {
		return fmt.Errorf("write archive: %w", err)
	}

	return nil
}

// Close completes the file. Without it, the file is recognised as incomplete.
func (recorder *Recorder) Close() error {
	return recorder.writer.Close()
}

// Archive reads what a Recorder wrote.
type Archive struct {
	file *os.File

	sections map[string][]io.ReaderAt

	sizes map[string][]int64
}

// OpenArchive finds the objects of a tar file without reading them. The caller closes it.
func OpenArchive(name string) (*Archive, error) {
	file, err := os.Open(name)

	if err != nil {
		return nil, fmt.Errorf("open archive: %w", err)
	}

	archive := &Archive{file: file, sections: map[string][]io.ReaderAt{}, sizes: map[string][]int64{}}

	if err := archive.index(); err != nil {
		return nil, errors.Join(fmt.Errorf("read archive: %w", err), file.Close())
	}

	return archive, nil
}

func (archive *Archive) index() error {
	reader := tar.NewReader(archive.file)

	for {
		header, err := reader.Next()

		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			return err
		}

		// The reader does not buffer, so the position of the file is where the content begins.
		offset, err := archive.file.Seek(0, io.SeekCurrent)

		if err != nil {
			return err
		}

		key, number, divided := strings.Cut(header.Name, partInfix)

		if divided && number != fmt.Sprintf("%05d", len(archive.sections[key])) {
			return errors.New("a part is missing")
		}

		archive.sections[key] = append(archive.sections[key], io.NewSectionReader(archive.file, offset, header.Size))
		archive.sizes[key] = append(archive.sizes[key], header.Size)
	}
}

func (archive *Archive) Open(_ context.Context, key string, offset int64) (io.ReadCloser, error) {
	if len(archive.sections[key]) == 0 {
		return nil, asset.ErrMissing
	}

	if offset != 0 {
		return nil, errors.New("an archive is read from the start of an object")
	}

	parts := make([]io.Reader, len(archive.sections[key]))

	for index, section := range archive.sections[key] {
		parts[index] = io.NewSectionReader(section, 0, archive.sizes[key][index])
	}

	return io.NopCloser(io.MultiReader(parts...)), nil
}

func (archive *Archive) Walk(_ context.Context, prefix string, visit func([]string) error) error {
	var keys []string

	for key := range archive.sections {
		if prefix == "" || strings.HasPrefix(key, prefix+"/") {
			keys = append(keys, key)
		}
	}

	slices.Sort(keys)

	return visit(keys)
}

// Close closes the file.
func (archive *Archive) Close() error {
	return archive.file.Close()
}
