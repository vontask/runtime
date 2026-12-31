package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vontask/runtime/internal/agent/transfer"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/tree"
)

// Purposes of transfers that move the data of an instance between machines.
const (
	purposeRelocate = "relocate"

	purposeClone = "clone"
)

// treeEnds reads an instance's files and volumes into a verifiable stream, or unpacks one into the data of another
// instance. It never needs an inbound connection: the ordinary transfer routes carry the stream.
type treeEnds struct {
	agent *Agent
}

func (ends *treeEnds) spool(id string) string {
	return filepath.Join(ends.agent.settings.Directory, "transfers", id+".tree")
}

func (ends *treeEnds) input(id string) string {
	return filepath.Join(ends.agent.settings.Directory, "transfers", id+".tree.in")
}

func (ends *treeEnds) staging(id string) string {
	return filepath.Join(ends.agent.settings.Directory, "transfers", id+".tree.incoming")
}

func (ends *treeEnds) marker(id string) string {
	return filepath.Join(ends.agent.settings.Directory, "transfers", id+".tree.placed")
}

// roots lists the data of an instance: its live files and each of its volumes.
func (ends *treeEnds) roots(id string) []tree.Root {
	roots := []tree.Root{{
		Prefix: "files", Directory: filepath.Join(ends.agent.settings.Directory, "instances", id, "files"),
	}}

	storage := filepath.Join(ends.agent.settings.Directory, "volumes", id)
	entries, err := os.ReadDir(storage)

	if err == nil {
		for _, entry := range entries {
			if entry.IsDir() && release.ValidVolume(entry.Name()) {
				roots = append(roots, tree.Root{
					Prefix: "volumes/" + entry.Name(), Directory: filepath.Join(storage, entry.Name()),
				})
			}
		}
	}

	return roots
}

func (ends *treeEnds) Source(ctx context.Context, current protocol.Transfer) (transfer.Source, error) {
	if !identifier.MatchString(current.File.InstanceID) {
		return nil, &transfer.Fault{Code: "path_invalid", Cause: errors.New("the instance is not valid")}
	}

	path := ends.spool(current.ID)

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}

	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		if _, err := tree.Spool(ctx, ends.roots(current.File.InstanceID), path); err != nil {
			if errors.Is(err, tree.ErrChanged) {
				return nil, &transfer.Fault{Code: transfer.CodeChanged, Cause: err}
			}

			return nil, err
		}
	} else if err != nil {
		return nil, err
	}

	file, err := os.Open(path)

	if err != nil {
		return nil, err
	}

	info, err := file.Stat()

	if err != nil {
		return nil, errors.Join(err, file.Close())
	}

	return &spoolSource{File: file, path: path, size: info.Size(), stamp: spoolStamp(info)}, nil
}

func spoolStamp(info fs.FileInfo) string {
	return fmt.Sprintf("%d %d", info.Size(), info.ModTime().UnixNano())
}

type spoolSource struct {
	*os.File

	path string

	size int64

	stamp string
}

func (source *spoolSource) Size() int64 {
	return source.size
}

func (source *spoolSource) Stamp() string {
	return source.stamp
}

func (source *spoolSource) Check() error {
	info, err := os.Stat(source.path)

	if err != nil || spoolStamp(info) != source.stamp {
		return &transfer.Fault{Code: transfer.CodeChanged, Cause: errors.New("the packed tree changed")}
	}

	return nil
}

func (ends *treeEnds) Target(_ context.Context, current protocol.Transfer) (transfer.Target, error) {
	file, err := os.OpenFile(ends.input(current.ID), os.O_RDWR, 0o600)

	if errors.Is(err, fs.ErrNotExist) {
		return nil, transfer.ErrAbsent
	}

	if err != nil {
		return nil, err
	}

	return &treeTarget{ends: ends, transfer: current, file: file}, nil
}

func (ends *treeEnds) Begin(_ context.Context, current protocol.Transfer, needed int64) (transfer.Target, error) {
	if err := os.MkdirAll(filepath.Dir(ends.input(current.ID)), 0o700); err != nil {
		return nil, err
	}

	file, err := os.OpenFile(ends.input(current.ID), os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o600)

	if err != nil {
		return nil, err
	}

	if current.Size != nil {
		if err := file.Truncate(*current.Size); err != nil {
			return nil, errors.Join(err, file.Close())
		}
	}

	return &treeTarget{ends: ends, transfer: current, file: file}, nil
}

type treeTarget struct {
	ends *treeEnds

	transfer protocol.Transfer

	file *os.File
}

func (target *treeTarget) ReadAt(content []byte, offset int64) (int, error) {
	return target.file.ReadAt(content, offset)
}

func (target *treeTarget) WriteAt(content []byte, offset int64) (int, error) {
	return target.file.WriteAt(content, offset)
}

func (target *treeTarget) Sync() error {
	return target.file.Sync()
}

func (target *treeTarget) Close() error {
	return target.file.Close()
}

func (target *treeTarget) Place(ctx context.Context, permit func(ctx context.Context) error) error {
	instance := target.transfer.File.InstanceID

	if !identifier.MatchString(instance) {
		return &transfer.Fault{Code: "path_invalid", Cause: errors.New("the instance is not valid")}
	}

	staging := target.ends.staging(target.transfer.ID)

	if err := os.RemoveAll(staging); err != nil {
		return err
	}

	if _, err := tree.Unpack(ctx, target.ends.input(target.transfer.ID), staging); err != nil {
		if errors.Is(err, tree.ErrChanged) || errors.Is(err, tree.ErrInvalid) {
			return &transfer.Fault{Code: "tree_invalid", Cause: err}
		}

		return err
	}

	digest, err := hashFile(ctx, target.ends.input(target.transfer.ID))

	if err != nil {
		return err
	}

	if err := permit(ctx); err != nil {
		return err
	}

	return target.commit(ctx, instance, staging, digest)
}

func hashFile(ctx context.Context, name string) (string, error) {
	file, err := os.Open(name)

	if err != nil {
		return "", err
	}

	defer file.Close()

	hash := sha256.New()
	buffer := make([]byte, 256<<10)

	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}

		count, readErr := file.Read(buffer)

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

func (target *treeTarget) commit(ctx context.Context, instance string, staging string, digest string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	instanceDir := filepath.Join(target.ends.agent.settings.Directory, "instances", instance)
	files := filepath.Join(instanceDir, "files")

	if _, err := os.Stat(files); err == nil {
		return &transfer.Fault{Code: "destination_exists", Cause: errors.New("the destination already holds files")}
	}

	stagedFiles := filepath.Join(staging, "files")

	if _, err := os.Stat(stagedFiles); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(stagedFiles, 0o700); err != nil {
			return err
		}
	}

	if err := os.MkdirAll(instanceDir, 0o700); err != nil {
		return err
	}

	if err := os.Rename(stagedFiles, files); err != nil {
		return err
	}

	stagedVolumes := filepath.Join(staging, "volumes")

	if entries, err := os.ReadDir(stagedVolumes); err == nil {
		parent := filepath.Join(target.ends.agent.settings.Directory, "volumes", instance)

		if err := os.MkdirAll(parent, 0o700); err != nil {
			return err
		}

		for _, entry := range entries {
			if !entry.IsDir() || !release.ValidVolume(entry.Name()) {
				continue
			}

			destination := filepath.Join(parent, entry.Name())

			if _, err := os.Stat(destination); err == nil {
				return &transfer.Fault{Code: "destination_exists", Cause: errors.New("the destination already holds a volume")}
			}

			if err := os.Rename(filepath.Join(stagedVolumes, entry.Name()), destination); err != nil {
				return err
			}
		}
	}

	marker := target.ends.marker(target.transfer.ID)

	if err := os.WriteFile(marker+".tmp", []byte(digest), 0o600); err != nil {
		return err
	}

	if err := os.Rename(marker+".tmp", marker); err != nil {
		return err
	}

	return os.RemoveAll(staging)
}

func (ends *treeEnds) Placed(_ context.Context, current protocol.Transfer, digest string) (bool, error) {
	content, err := os.ReadFile(ends.marker(current.ID))

	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	if err != nil {
		return false, err
	}

	return strings.TrimSpace(string(content)) == digest, nil
}

func (ends *treeEnds) Discard(current protocol.Transfer) error {
	names := []string{
		ends.input(current.ID), ends.staging(current.ID), ends.marker(current.ID),
		ends.marker(current.ID) + ".tmp",
	}

	if current.Side == protocol.TransferSource {
		names = append(names, ends.spool(current.ID), ends.spool(current.ID)+".tmp")
	}

	var failures []error

	for _, name := range slices.Clone(names) {
		if err := os.RemoveAll(name); err != nil {
			failures = append(failures, err)
		}
	}

	return errors.Join(failures...)
}
