package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"runtime"
	"time"

	"github.com/vontask/runtime/internal/deploy"
	"github.com/vontask/runtime/internal/discovery"
	"github.com/vontask/runtime/internal/protocol"
)

// heir is the unmanaged file that may have taken the place of a missing asset.
type heir struct {
	path  string
	stamp string

	// reading is when the file was first seen in this state. The digest is empty until the file was read.
	reading time.Duration
	digest  string
}

// inherit returns the other version of a missing asset, or nil when nothing took its place. It returns errUnsteady while
// a possible one may still be changing.
func (view *view) inherit(missing deploy.Finding, rule *protocol.LoopRule) (*protocol.Successor, error) {
	heirs := view.watch.heirs

	if !rule.Assets {
		return nil, nil
	}

	binary, err := view.binary(missing.Path)

	if err != nil || !binary {
		return nil, err
	}

	root, err := os.OpenRoot(view.engine.Location())

	if err != nil {
		return nil, err
	}

	defer root.Close()

	found, err := view.search(root, missing.Path)

	if err != nil || found == "" {
		delete(heirs, missing.Path)

		return nil, err
	}

	file, err := root.Open(found)

	if err != nil {
		return nil, errUnsteady
	}

	defer file.Close()

	info, err := file.Stat()

	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return nil, errUnsteady
	}

	stamp := fmt.Sprint(info.Size(), " ", info.ModTime().UnixNano())
	known, exists := heirs[missing.Path]

	if !exists || known.path != found || known.stamp != stamp {
		heirs[missing.Path] = heir{path: found, stamp: stamp, reading: view.reading}

		return nil, errUnsteady
	}

	if view.reading-known.reading < time.Duration(rule.SettleSeconds)*time.Second {
		return nil, errUnsteady
	}

	if known.digest == "" {
		hash := sha256.New()

		if size, err := io.Copy(hash, file); err != nil || size != info.Size() {
			return nil, errUnsteady
		}

		known.digest = hex.EncodeToString(hash.Sum(nil))
		heirs[missing.Path] = known
	}

	executable := info.Mode()&0o100 != 0

	if runtime.GOOS == "windows" {
		executable = missing.Entry.Executable
	}

	return &protocol.Successor{
		Path: found, Digest: known.digest, Size: info.Size(), Executable: executable,
	}, nil
}

// search returns the only unmanaged file whose name differs from the missing one in nothing but its version. It returns
// an empty path when there is none, and when several could be the one.
func (view *view) search(root *os.Root, missing string) (string, error) {
	parent := path.Dir(missing)
	folder, err := root.Open(parent)

	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}

	if err != nil {
		return "", err
	}

	defer folder.Close()

	entries, err := folder.ReadDir(-1)

	if err != nil {
		return "", err
	}

	found := ""

	for _, entry := range entries {
		name := path.Join(parent, entry.Name())

		if !entry.Type().IsRegular() || view.owned[name] || !discovery.SucceedsName(missing, name) {
			continue
		}

		rule := view.mandate.rule(name)
		_, protected := view.mandate.detector.Name(name)

		if rule == nil || !rule.Assets || protected || discovery.JudgeName(name) != "" {
			continue
		}

		if found != "" {
			return "", nil
		}

		found = name
	}

	return found, nil
}

// replaced reports whether a captured change no longer names what took the place of a missing asset.
func (view *view) replaced(found deploy.Finding, track *track, rule *protocol.LoopRule) (bool, error) {
	if !found.Missing {
		return false, nil
	}

	successor, err := view.inherit(found, rule)

	if errors.Is(err, errUnsteady) {
		return false, nil
	}

	return err == nil && !sameSuccessor(successor, track.Change.Successor), err
}

func sameSuccessor(first *protocol.Successor, second *protocol.Successor) bool {
	if first == nil || second == nil {
		return first == second
	}

	return *first == *second
}
