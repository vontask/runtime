package backups

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"io/fs"
	"net/http"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/vontask/runtime/internal/control/fault"
)

type archiveLimits struct {
	Entries int

	Bytes int64
}

type manifestEntry struct {
	Path string `json:"path"`

	Size int64 `json:"size"`

	Mode fs.FileMode `json:"mode"`

	ModifiedAt time.Time `json:"modifiedAt"`

	Digest string `json:"digest"`
}

type archiveScan struct {
	Digest string

	Size int64

	Manifest []byte

	ManifestDigest string

	ManifestSize int64

	ChecksumVerified bool
}

type countingReader struct {
	reader io.Reader

	count int64
}

func (counter *countingReader) Read(target []byte) (int, error) {
	count, err := counter.reader.Read(target)
	counter.count += int64(count)

	return count, err
}

// parsePanelChecksum reads the checksum recorded by a panel. It accepts the sha1: and sha256: prefixes that Pterodactyl
// and Pelican use, and returns an empty kind when the panel recorded none.
func parsePanelChecksum(recorded string) (string, string, error) {
	trimmed := strings.TrimSpace(recorded)

	if trimmed == "" {
		return "", "", nil
	}

	algorithm, value, found := strings.Cut(trimmed, ":")

	if !found {
		return "", "", fault.Invalid("The checksum must begin with sha1: or sha256:.").
			Detailed(map[string]any{"field": "checksum"})
	}

	algorithm = strings.ToLower(strings.TrimSpace(algorithm))
	value = strings.ToLower(strings.TrimSpace(value))

	length := 0

	switch algorithm {
	case "sha1":
		length = 40
	case "sha256":
		length = 64
	default:
		return "", "", fault.Invalid("The checksum must begin with sha1: or sha256:.").
			Detailed(map[string]any{"field": "checksum"})
	}

	if len(value) != length {
		return "", "", fault.Invalid("The checksum does not have the right length.").
			Detailed(map[string]any{"field": "checksum"})
	}

	if _, err := hex.DecodeString(value); err != nil {
		return "", "", fault.Invalid("The checksum is not hexadecimal.").
			Detailed(map[string]any{"field": "checksum"})
	}

	return algorithm, value, nil
}

func archiveInvalid(message string) error {
	return fault.Unprocessable("archive_invalid", message)
}

func archiveLimited() error {
	return fault.New(
		http.StatusRequestEntityTooLarge, "archive_limit",
		"The archive exceeds the installation's archive limits and cannot be verified.",
	)
}

func safeArchiveName(name string) bool {
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, "/") ||
		strings.Contains(name, "\\") {
		return false
	}

	for _, segment := range strings.Split(name, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}

	return true
}

// scanPanelArchive reads an archive once, verifying its whole digest, the panel checksum and size, and building the
// Runtime file list from the regular files it contains. Links, special files, and paths that leave the archive are
// refused, because a restore cannot verify or unpack them.
func scanPanelArchive(
	ctx context.Context,
	content io.Reader,
	recordedChecksum string,
	limits archiveLimits,
) (*archiveScan, error) {
	algorithm, expected, err := parsePanelChecksum(recordedChecksum)

	if err != nil {
		return nil, err
	}

	whole := sha256.New()
	writers := []io.Writer{whole}

	var checked hash.Hash

	switch algorithm {
	case "sha1":
		checked = sha1.New()
		writers = append(writers, checked)
	case "sha256":
		checked = sha256.New()
		writers = append(writers, checked)
	}

	counter := &countingReader{reader: content}
	raw := io.TeeReader(counter, io.MultiWriter(writers...))

	compressed, err := gzip.NewReader(raw)

	if err != nil {
		return nil, archiveInvalid("The archive is not a valid compressed tar file.")
	}

	reader := tar.NewReader(compressed)
	entries := map[string]manifestEntry{}
	headers := 0
	var total int64

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		header, err := reader.Next()

		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return nil, archiveInvalid("The archive is damaged or is not a tar archive.")
		}

		headers++

		if headers > limits.Entries {
			return nil, archiveLimited()
		}

		name := path.Clean(strings.TrimSuffix(header.Name, "/"))

		if name == ".pelicanconfig" && header.Typeflag == tar.TypeReg {
			continue
		}

		if header.Typeflag == tar.TypeDir {
			if name == "." {
				continue
			}

			if !safeArchiveName(name) {
				return nil, archiveInvalid("The archive holds a path that cannot be used.")
			}

			continue
		}

		if header.Typeflag != tar.TypeReg {
			return nil, archiveInvalid("The archive holds a link or a special file that cannot be verified.")
		}

		if !safeArchiveName(name) {
			return nil, archiveInvalid("The archive holds a path that cannot be used.")
		}

		if header.Size < 0 || header.Size > limits.Bytes-total {
			return nil, archiveLimited()
		}

		if _, exists := entries[name]; exists {
			return nil, archiveInvalid("The archive holds the same path more than once.")
		}

		sum := sha256.New()
		written, err := io.Copy(sum, reader)

		if err != nil {
			return nil, archiveInvalid("The archive is damaged.")
		}

		if written != header.Size {
			return nil, archiveInvalid("The archive is truncated.")
		}

		total += written
		entries[name] = manifestEntry{
			Path: name, Size: written, Mode: fs.FileMode(header.Mode).Perm(),
			ModifiedAt: header.ModTime.UTC(), Digest: hex.EncodeToString(sum.Sum(nil)),
		}
	}

	if _, err := io.Copy(io.Discard, compressed); err != nil {
		return nil, archiveInvalid("The compressed archive is damaged.")
	}

	_ = compressed.Close()

	if _, err := io.Copy(io.Discard, raw); err != nil {
		return nil, archiveInvalid("The archive is damaged.")
	}

	scan := &archiveScan{Digest: hex.EncodeToString(whole.Sum(nil)), Size: counter.count}

	if checked != nil && hex.EncodeToString(checked.Sum(nil)) != expected {
		return nil, fault.Unprocessable("digest_mismatch", "The archive does not match the panel's recorded checksum.")
	}

	scan.ChecksumVerified = checked != nil

	names := make([]string, 0, len(entries))

	for name := range entries {
		names = append(names, name)
	}

	sort.Strings(names)

	var manifest bytes.Buffer

	for _, name := range names {
		encoded, err := json.Marshal(entries[name])

		if err != nil {
			return nil, err
		}

		manifest.Write(encoded)
		manifest.WriteByte('\n')
	}

	scan.Manifest = manifest.Bytes()
	scan.ManifestSize = int64(len(scan.Manifest))

	sum := sha256.Sum256(scan.Manifest)
	scan.ManifestDigest = hex.EncodeToString(sum[:])

	return scan, nil
}
