package update

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// unpackedLimit bounds the files of one release after decompression.
const unpackedLimit = 4 << 30

// Fetch downloads an archive and leaves it at a path only if its size and digest are those of the manifest.
func Fetch(ctx context.Context, source Source, version string, archive Archive, target string) (failure error) {
	limited, cancel := context.WithTimeout(ctx, 30*time.Minute)

	defer cancel()

	body, err := source.Open(limited, version, archive.Name)

	if err != nil {
		return err
	}

	defer body.Close()

	file, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)

	if err != nil {
		return fmt.Errorf("store %s: %w", archive.Name, err)
	}

	defer func() {
		failure = errors.Join(failure, file.Close())

		if failure != nil {
			_ = os.Remove(target)
		}
	}()

	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(body, archive.Size+1))

	if err != nil {
		return fmt.Errorf("%w: download %s: %w", ErrUnavailable, archive.Name, err)
	}

	if size != archive.Size {
		return fmt.Errorf("%w: %s does not have the size that the manifest gives", ErrUntrusted, archive.Name)
	}

	if hex.EncodeToString(hash.Sum(nil)) != archive.SHA256 {
		return fmt.Errorf("%w: %s does not have the digest that the manifest gives", ErrUntrusted, archive.Name)
	}

	return file.Sync()
}

// Unpack writes the files of a verified archive to an empty directory, without the directory that contains them all.
func Unpack(archive string, target string) error {
	root, err := os.OpenRoot(target)

	if err != nil {
		return fmt.Errorf("open directory for the release: %w", err)
	}

	defer root.Close()

	writer := &unpacker{root: root, left: unpackedLimit}

	if strings.HasSuffix(archive, ".zip") {
		return writer.unzip(archive)
	}

	return writer.untar(archive)
}

type unpacker struct {
	root *os.Root
	left int64
}

func (unpacker *unpacker) untar(archive string) error {
	file, err := os.Open(archive)

	if err != nil {
		return fmt.Errorf("open archive: %w", err)
	}

	defer file.Close()

	stream, err := gzip.NewReader(file)

	if err != nil {
		return fmt.Errorf("read archive: %w", err)
	}

	reader := tar.NewReader(stream)

	for {
		header, err := reader.Next()

		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			return fmt.Errorf("read archive: %w", err)
		}

		if err := unpacker.place(header.Name, header.FileInfo(), reader); err != nil {
			return err
		}
	}
}

func (unpacker *unpacker) unzip(archive string) error {
	reader, err := zip.OpenReader(archive)

	if err != nil {
		return fmt.Errorf("read archive: %w", err)
	}

	defer reader.Close()

	for _, item := range reader.File {
		body, err := item.Open()

		if err != nil {
			return fmt.Errorf("read archive: %w", err)
		}

		err = errors.Join(unpacker.place(item.Name, item.FileInfo(), body), body.Close())

		if err != nil {
			return err
		}
	}

	return nil
}

// place writes one entry. A release contains only directories and ordinary files.
func (unpacker *unpacker) place(name string, info fs.FileInfo, content io.Reader) (failure error) {
	_, relative, _ := strings.Cut(strings.TrimSuffix(name, "/"), "/")

	if relative == "" {
		if info.IsDir() {
			return nil
		}

		return fmt.Errorf("the archive holds %q outside its directory", name)
	}

	if !fs.ValidPath(relative) || strings.Contains(relative, `\`) {
		return fmt.Errorf("the archive holds an invalid path %q", name)
	}

	if info.IsDir() {
		return unpacker.root.MkdirAll(filepath.FromSlash(relative), 0o755)
	}

	if !info.Mode().IsRegular() {
		return fmt.Errorf("the archive holds %q, which is no ordinary file", name)
	}

	if err := unpacker.root.MkdirAll(filepath.FromSlash(path.Dir(relative)), 0o755); err != nil {
		return fmt.Errorf("create directory: %w", err)
	}

	mode := fs.FileMode(0o644)

	if info.Mode()&0o111 != 0 || strings.HasSuffix(relative, ".exe") {
		mode = 0o755
	}

	file, err := unpacker.root.OpenFile(filepath.FromSlash(relative), os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)

	if err != nil {
		return fmt.Errorf("write %s: %w", relative, err)
	}

	defer func() {
		failure = errors.Join(failure, file.Close())
	}()

	written, err := io.Copy(file, io.LimitReader(content, unpacker.left+1))

	if err != nil {
		return fmt.Errorf("write %s: %w", relative, err)
	}

	unpacker.left -= written

	if unpacker.left < 0 {
		return errors.New("the release is too large when it is unpacked")
	}

	return file.Sync()
}
