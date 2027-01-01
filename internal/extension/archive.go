package extension

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"
)

const (
	// MaxArchiveBytes is the largest .vrpkg archive accepted, compressed or on disk.
	MaxArchiveBytes = 32 << 20
	// MaxExpandedBytes is the largest total uncompressed file size accepted.
	MaxExpandedBytes = 96 << 20
	// MaxArchiveFiles is the largest number of entries accepted.
	MaxArchiveFiles = 2_000
)

var archiveTime = time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)

// File is one regular file in a package archive.
type File struct {
	Path string `json:"path"`
	Data []byte `json:"-"`
}

// Archive is a verified package archive in memory.
type Archive struct {
	Digest    string
	SizeBytes int
	Manifest  *Manifest
	Files     []File
	Signature *Signature
}

// File returns the bytes of one package file.
func (archive *Archive) File(path string) ([]byte, bool) {
	for _, file := range archive.Files {
		if file.Path == path {
			return slices.Clone(file.Data), true
		}
	}

	return nil, false
}

// ArchiveDigest returns the lowercase SHA-256 digest of archive bytes.
func ArchiveDigest(data []byte) string {
	sum := sha256.Sum256(data)

	return hex.EncodeToString(sum[:])
}

// ReadArchive reads a bounded .vrpkg archive, checks its structure and manifest, and verifies its signature.
func ReadArchive(reader io.Reader) (*Archive, error) {
	if reader == nil {
		return nil, errors.New("archive reader is required")
	}

	limited := io.LimitReader(reader, MaxArchiveBytes+1)
	data, err := io.ReadAll(limited)

	if err != nil {
		return nil, fmt.Errorf("read archive: %w", err)
	}

	if len(data) > MaxArchiveBytes {
		return nil, fmt.Errorf("archive is larger than %d MiB", MaxArchiveBytes>>20)
	}

	return readArchiveBytes(data)
}

// OpenArchive reads and verifies a .vrpkg archive from memory.
func OpenArchive(data []byte) (*Archive, error) {
	if len(data) > MaxArchiveBytes {
		return nil, fmt.Errorf("archive is larger than %d MiB", MaxArchiveBytes>>20)
	}

	return readArchiveBytes(data)
}

func readArchiveBytes(data []byte) (*Archive, error) {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))

	if err != nil {
		return nil, fmt.Errorf("open archive: %w", err)
	}

	if len(reader.File) > MaxArchiveFiles {
		return nil, fmt.Errorf("archive has more than %d files", MaxArchiveFiles)
	}

	files := make([]File, 0, len(reader.File))
	exactNames := map[string]bool{}
	foldedNames := map[string]string{}
	expanded := int64(0)

	for _, entry := range reader.File {
		name := entry.Name

		if entry.FileInfo().IsDir() || strings.HasSuffix(name, "/") {
			return nil, fmt.Errorf("archive entry %q is a directory; only files are allowed", name)
		}

		if entry.Flags&0x1 != 0 {
			return nil, fmt.Errorf("archive entry %q is encrypted", name)
		}

		mode := entry.Mode()

		if mode&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("archive entry %q is a link", name)
		}

		if mode&os.ModeType != 0 {
			return nil, fmt.Errorf("archive entry %q is not a regular file", name)
		}

		if entry.Method != zip.Store && entry.Method != zip.Deflate {
			return nil, fmt.Errorf("archive entry %q uses an unsupported compression method", name)
		}

		if err := ValidatePackagePath(name); err != nil {
			return nil, fmt.Errorf("archive entry %q: %w", name, err)
		}

		if exactNames[name] {
			return nil, fmt.Errorf("archive contains duplicate entry %q", name)
		}

		folded := strings.ToLower(name)

		if previous, exists := foldedNames[folded]; exists {
			return nil, fmt.Errorf("archive entries %q and %q collide when case is ignored", previous, name)
		}

		exactNames[name] = true
		foldedNames[folded] = name

		if entry.UncompressedSize64 > uint64(MaxExpandedBytes) {
			return nil, fmt.Errorf("archive entry %q expands beyond %d MiB", name, MaxExpandedBytes>>20)
		}

		remaining := int64(MaxExpandedBytes) - expanded

		if remaining < 0 || int64(entry.UncompressedSize64) > remaining {
			return nil, fmt.Errorf("archive expands beyond %d MiB", MaxExpandedBytes>>20)
		}

		stream, err := entry.Open()

		if err != nil {
			return nil, fmt.Errorf("open archive entry %q: %w", name, err)
		}

		content, readErr := io.ReadAll(io.LimitReader(stream, remaining+1))
		closeErr := stream.Close()

		if readErr != nil {
			return nil, fmt.Errorf("read archive entry %q: %w", name, readErr)
		}

		if closeErr != nil {
			return nil, fmt.Errorf("close archive entry %q: %w", name, closeErr)
		}

		if int64(len(content)) > remaining {
			return nil, fmt.Errorf("archive expands beyond %d MiB", MaxExpandedBytes>>20)
		}

		expanded += int64(len(content))
		files = append(files, File{Path: name, Data: content})
	}

	slices.SortFunc(files, func(left, right File) int {
		return strings.Compare(left.Path, right.Path)
	})

	archive := &Archive{
		Digest:    ArchiveDigest(data),
		SizeBytes: len(data),
		Files:     files,
	}

	if err := inspectFiles(archive); err != nil {
		return nil, err
	}

	return archive, nil
}

// inspectFiles decodes and validates the manifest, references, signature, and theme CSS of a file set.
func inspectFiles(archive *Archive) error {
	index := make(map[string][]byte, len(archive.Files))

	for _, file := range archive.Files {
		index[file.Path] = file.Data
	}

	manifestData, ok := index[ManifestPath]

	if !ok {
		return &ValidationError{Problems: []Problem{{Path: "/manifest.json", Message: "is required at the archive root"}}}
	}

	manifest, err := DecodeManifest(manifestData)

	if err != nil {
		return err
	}

	archive.Manifest = manifest

	if signatureData, ok := index[SignaturePath]; ok {
		signature, err := parseSignature(signatureData)

		if err != nil {
			return err
		}

		if err := VerifySignature(archive.Files, *signature); err != nil {
			return err
		}

		archive.Signature = signature
	}

	var problems []Problem

	add := func(path, message string) {
		problems = append(problems, Problem{Path: path, Message: message})
	}

	requireFile := func(path, manifestPath string) {
		if _, exists := index[path]; !exists {
			add(manifestPath, "file "+path+" is not in the archive")
		}
	}

	paths := make([]string, 0, len(index))

	for path := range index {
		paths = append(paths, path)
	}

	slices.Sort(paths)

	if manifest.Kind == KindTheme && manifest.Theme != nil {
		if manifest.Theme.CSS != "" {
			if _, exists := index[manifest.Theme.CSS]; exists {
				_, cssProblems := ValidateCSS(index[manifest.Theme.CSS], paths, "/")

				for _, problem := range cssProblems {
					add("/theme/css", "line "+fmt.Sprint(problem.Line)+": "+problem.Message)
				}
			} else {
				requireFile(manifest.Theme.CSS, "/theme/css")
			}
		}

		if manifest.Theme.Preview != "" {
			requireFile(manifest.Theme.Preview, "/theme/preview")
		}
	}

	if manifest.Kind == KindPlugin {
		if manifest.Backend != "" {
			requireFile(manifest.Backend, "/backend")
		}

		if dashboard := manifest.Dashboard; dashboard != nil {
			if dashboard.Entry != "" {
				requireFile(dashboard.Entry, "/dashboard/entry")
			}

			for index, point := range dashboard.ExtensionPoints {
				requireFile(point.Entry, "/dashboard/extensionPoints/"+fmt.Sprint(index)+"/entry")
			}
		}
	}

	if len(problems) > 0 {
		return &ValidationError{Problems: problems}
	}

	return nil
}

// BuildArchive validates files and returns a deterministic .vrpkg archive.
func BuildArchive(files []File) ([]byte, error) {
	sorted, err := validateFileSet(files)

	if err != nil {
		return nil, err
	}

	return encodeArchive(sorted)
}

func encodeArchive(files []File) ([]byte, error) {
	var buffer bytes.Buffer

	writer := zip.NewWriter(&buffer)

	for _, file := range files {
		header := &zip.FileHeader{Name: file.Path, Method: zip.Deflate}
		header.Modified = archiveTime
		header.SetMode(0o644)

		entry, err := writer.CreateHeader(header)

		if err != nil {
			_ = writer.Close()

			return nil, fmt.Errorf("write archive entry %q: %w", file.Path, err)
		}

		if _, err := entry.Write(file.Data); err != nil {
			_ = writer.Close()

			return nil, fmt.Errorf("write archive entry %q: %w", file.Path, err)
		}
	}

	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("finish archive: %w", err)
	}

	if buffer.Len() > MaxArchiveBytes {
		return nil, fmt.Errorf("archive is larger than %d MiB", MaxArchiveBytes>>20)
	}

	return buffer.Bytes(), nil
}

// WriteArchive writes a deterministic .vrpkg archive to writer.
func WriteArchive(writer io.Writer, files []File) error {
	if writer == nil {
		return errors.New("archive writer is required")
	}

	content, err := BuildArchive(files)

	if err != nil {
		return err
	}

	if _, err := writer.Write(content); err != nil {
		return fmt.Errorf("write archive: %w", err)
	}

	return nil
}

// validateFileSet checks the paths, limits, manifest, references, and signature before writing.
func validateFileSet(files []File) ([]File, error) {
	if len(files) > MaxArchiveFiles {
		return nil, fmt.Errorf("package has more than %d files", MaxArchiveFiles)
	}

	sorted := make([]File, len(files))

	for index, file := range files {
		sorted[index] = File{Path: file.Path, Data: slices.Clone(file.Data)}
	}

	slices.SortFunc(sorted, func(left, right File) int {
		return strings.Compare(left.Path, right.Path)
	})

	exactNames := map[string]bool{}
	foldedNames := map[string]string{}
	expanded := int64(0)

	for _, file := range sorted {
		if err := ValidatePackagePath(file.Path); err != nil {
			return nil, fmt.Errorf("package path %q: %w", file.Path, err)
		}

		if exactNames[file.Path] {
			return nil, fmt.Errorf("package contains duplicate path %q", file.Path)
		}

		folded := strings.ToLower(file.Path)

		if previous, exists := foldedNames[folded]; exists {
			return nil, fmt.Errorf("package paths %q and %q collide when case is ignored", previous, file.Path)
		}

		exactNames[file.Path] = true
		foldedNames[folded] = file.Path

		expanded += int64(len(file.Data))

		if expanded > MaxExpandedBytes {
			return nil, fmt.Errorf("package expands beyond %d MiB", MaxExpandedBytes>>20)
		}
	}

	archive := &Archive{Files: sorted}

	if err := inspectFiles(archive); err != nil {
		return nil, err
	}

	return sorted, nil
}
