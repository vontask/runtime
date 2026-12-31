package imports

import (
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // DVC names its objects by MD5.
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/transfers"
)

const (
	pathLimit = 1024

	nameLimit = 100

	// listLimit bounds the list of a directory, which is held in memory.
	listLimit = 64 << 20

	directorySuffix = ".dir"
)

var (
	digestPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

	drivePattern = regexp.MustCompile(`^[A-Za-z]:`)

	unsuitable = regexp.MustCompile(`[^A-Za-z0-9._-]`)

	errCrowded = errors.New("the directory has too many files")

	errUnsafe = errors.New("a path is absolute or leaves the directory")
)

// member is one file in the list of a directory.
type member struct {
	Digest string `json:"md5"`

	Path string `json:"relpath"`
}

// locate returns the key of an object below the address of the remote.
func locate(digest string, directory bool, legacy bool) string {
	key := digest[:2] + "/" + digest[2:]

	if directory {
		key += directorySuffix
	}

	if legacy {
		return key
	}

	return "files/md5/" + key
}

// contained reports whether a path from outside stays below the directory that it is relative to, on any system.
func contained(name string) bool {
	if name == "" || len(name) > pathLimit || !utf8.ValidString(name) || drivePattern.MatchString(name) ||
		strings.ContainsRune(name, '\\') || strings.ContainsFunc(name, unicode.IsControl) {
		return false
	}

	for part := range strings.SplitSeq(name, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}

	return true
}

// title makes the name of an asset from a path. Distinct marks the name with the path, because another one is alike.
func title(name string, distinct bool) string {
	clean := strings.TrimLeft(unsuitable.ReplaceAllString(strings.ReplaceAll(name, "/", "-"), "-"), "._-")

	if !distinct && clean == strings.ReplaceAll(name, "/", "-") && len(clean) <= nameLimit {
		return clean
	}

	sum := sha256.Sum256([]byte(name))
	mark := "-" + hex.EncodeToString(sum[:4])
	ending := path.Ext(clean)

	if len(ending) > 10 || ending == clean {
		ending = ""
	}

	stem := strings.TrimSuffix(clean, ending)

	if stem == "" {
		stem = "file"
	}

	return stem[:min(len(stem), nameLimit-len(mark)-len(ending))] + mark + ending
}

// unfold reads the list of a directory. Nothing in it is used before the whole list has the expected digest.
func unfold(ctx context.Context, store asset.Store, digest string, legacy bool, limit int) ([]member, error) {
	body, err := store.Open(ctx, locate(digest, true, legacy), 0)

	if errors.Is(err, asset.ErrMissing) {
		return nil, transfers.CodeMissing
	}

	if err != nil {
		return nil, fmt.Errorf("open directory: %w", err)
	}

	defer body.Close()

	content, err := io.ReadAll(io.LimitReader(body, listLimit+1))

	if err != nil {
		return nil, fmt.Errorf("read directory: %w", err)
	}

	if len(content) > listLimit {
		return nil, errCrowded
	}

	sum := md5.Sum(content) //nolint:gosec // See the import.

	if hex.EncodeToString(sum[:]) != digest {
		return nil, transfers.CodeMismatch
	}

	return parse(content, limit)
}

func parse(content []byte, limit int) ([]member, error) {
	decoder := json.NewDecoder(bytes.NewReader(content))

	if token, err := decoder.Token(); err != nil || token != json.Delim('[') {
		return nil, codeDirectory
	}

	var members []member

	seen := map[string]bool{}

	for decoder.More() {
		var next member

		if err := decoder.Decode(&next); err != nil || !digestPattern.MatchString(next.Digest) || seen[next.Path] {
			return nil, codeDirectory
		}

		if !contained(next.Path) {
			return nil, errUnsafe
		}

		if len(members) == limit {
			return nil, errCrowded
		}

		seen[next.Path] = true
		members = append(members, next)
	}

	if _, err := decoder.Token(); err != nil {
		return nil, codeDirectory
	}

	return members, nil
}
