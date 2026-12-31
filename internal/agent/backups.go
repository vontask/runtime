package agent

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/vontask/runtime/internal/agent/files"
	"github.com/vontask/runtime/internal/agent/transfer"
	"github.com/vontask/runtime/internal/deploy"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	purposeBackup  = "backups"
	purposeRestore = "restore"
)

// backupEnds reads a backup archive and its file list on the agent. The archive is packed while it is sent; the list
// is read from the archive's kept bundle afterwards.
type backupEnds struct {
	fileEnds
}

func (ends *backupEnds) Source(ctx context.Context, current protocol.Transfer) (transfer.Source, error) {
	if current.File.ManifestOf != "" {
		location := filepath.Join(ends.agent.settings.Directory, "transfers", current.File.ManifestOf+kindArchive, "list.jsonl")

		file, err := os.Open(location)

		if err != nil {
			return nil, &transfer.Fault{Code: "backup_missing", Cause: err}
		}

		info, err := file.Stat()

		if err != nil {
			_ = file.Close()

			return nil, err
		}

		return &localSource{File: file, size: info.Size()}, nil
	}

	tree, _, err := ends.enter(current)

	if err != nil {
		return nil, err
	}

	limit := ends.agent.settings.Archive.Bytes

	if current.File.Bytes > 0 {
		limit = min(limit, current.File.Bytes)
	}

	packing, err := tree.Pack(ctx, current.File.Path, files.Bundle{
		Directory: ends.kept(current, kindArchive), Records: files.Records{Read: readRecord, Write: writeRecord},
		Bytes: limit, SkipManaged: true, Exclude: current.File.Exclude,
	})

	if err != nil {
		return nil, errors.Join(altered(err), tree.Close())
	}

	return &packSource{Packing: packing, tree: tree}, nil
}

func (ends *backupEnds) Discard(current protocol.Transfer) error {
	if current.File.ManifestOf == "" {
		// The archive bundle stays until its list has been sent, or the agent's routine tidy deletes it.
		return nil
	}

	return os.RemoveAll(filepath.Join(
		ends.agent.settings.Directory, "transfers", current.File.ManifestOf+kindArchive,
	))
}

// localSource reads a file kept beside a transfer.
type localSource struct {
	*os.File

	size int64
}

func (source *localSource) Size() int64 { return source.size }

func (source *localSource) Stamp() string { return "local" }

func (source *localSource) Check() error { return nil }

// restoreEnds receives an archive or list onto an agent for a queued restore operation.
type restoreEnds struct {
	agent *Agent
}

func (ends *restoreEnds) path(current protocol.Transfer, suffix string) string {
	kind := current.File.Path

	if kind != "manifest" {
		kind = "archive"
	}

	return filepath.Join(
		ends.agent.settings.Directory, "instances", current.File.InstanceID, "restores",
		current.ID+"."+kind+suffix,
	)
}

func (ends *restoreEnds) session(current protocol.Transfer) protocol.Session {
	return protocol.Session{
		ID: current.ID, AgentID: ends.agent.id, InstanceID: current.File.InstanceID,
		Placement: current.File.Placement, Managed: true, ExpiresAt: ends.agent.clock.Now().Add(time.Hour),
		File: &protocol.FileRequest{Action: protocol.FileWrite, Path: current.File.Path},
	}
}

func (ends *restoreEnds) enter(current protocol.Transfer) (*instance, error) {
	item, err := ends.agent.recognise(ends.session(current))

	if err != nil {
		return nil, interpret(err)
	}

	return item, nil
}

func (ends *restoreEnds) Source(context.Context, protocol.Transfer) (transfer.Source, error) {
	return nil, &transfer.Fault{Code: "transfer_unsupported", Cause: errors.New("a restore only receives content")}
}

func (ends *restoreEnds) Target(ctx context.Context, current protocol.Transfer) (transfer.Target, error) {
	return ends.open(current, true)
}

func (ends *restoreEnds) Begin(ctx context.Context, current protocol.Transfer, _ int64) (transfer.Target, error) {
	return ends.open(current, false)
}

func (ends *restoreEnds) open(current protocol.Transfer, resume bool) (transfer.Target, error) {
	if current.Size == nil {
		return nil, &transfer.Fault{Code: "transfer_unsupported", Cause: errors.New("the restore has no size")}
	}

	if _, err := ends.enter(current); err != nil {
		return nil, err
	}

	final := ends.path(current, "")
	partial := ends.path(current, ".part")

	if err := os.MkdirAll(filepath.Dir(final), 0o700); err != nil {
		return nil, err
	}

	if resume {
		info, err := os.Stat(partial)

		if err != nil || !info.Mode().IsRegular() || info.Size() != *current.Size {
			return nil, transfer.ErrAbsent
		}
	} else {
		_ = os.Remove(partial)
	}

	file, err := os.OpenFile(partial, os.O_CREATE|os.O_RDWR, 0o600)

	if err != nil {
		return nil, err
	}

	if !resume {
		if err := file.Truncate(*current.Size); err != nil {
			_ = file.Close()

			return nil, interpret(err)
		}
	}

	return &restoreTarget{file: file, final: final, partial: partial, size: *current.Size}, nil
}

func (ends *restoreEnds) Placed(_ context.Context, current protocol.Transfer, digest string) (bool, error) {
	found, err := digestFile(ends.path(current, ""))

	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}

		return false, err
	}

	return found == digest, nil
}

func (ends *restoreEnds) Discard(current protocol.Transfer) error {
	return os.Remove(ends.path(current, ".part"))
}

type restoreTarget struct {
	file    *os.File
	final   string
	partial string
	size    int64
}

func (target *restoreTarget) ReadAt(content []byte, offset int64) (int, error) {
	return target.file.ReadAt(content, offset)
}

func (target *restoreTarget) WriteAt(content []byte, offset int64) (int, error) {
	count, err := target.file.WriteAt(content, offset)

	if err != nil {
		if errors.Is(err, syscall.ENOSPC) {
			return count, fmt.Errorf("%w: %w", transfer.ErrSpace, err)
		}

		if errors.Is(err, fs.ErrPermission) {
			return count, fmt.Errorf("%w: %w", transfer.ErrSpace, err)
		}
	}

	return count, err
}

func (target *restoreTarget) Sync() error {
	return target.file.Sync()
}

func (target *restoreTarget) Close() error {
	if target.file == nil {
		return nil
	}

	err := target.file.Close()
	target.file = nil

	return err
}

func (target *restoreTarget) Place(ctx context.Context, permit func(context.Context) error) error {
	if err := permit(ctx); err != nil {
		return err
	}

	if err := target.file.Sync(); err != nil {
		return err
	}

	if err := target.Close(); err != nil {
		return err
	}

	return os.Rename(target.partial, target.final)
}

func digestFile(location string) (string, error) {
	file, err := os.Open(location)

	if err != nil {
		return "", err
	}

	defer file.Close()

	whole := sha256.New()

	if _, err := io.Copy(whole, file); err != nil {
		return "", err
	}

	return hex.EncodeToString(whole.Sum(nil)), nil
}

// restoreBackup carries out KindRestore on the agent. It stages and verifies the archive before stopping anything, then
// swaps the complete tree in one rename and keeps the replaced tree until acceptance.
func (task *errand) restoreBackup() error {
	payload := task.operation.Restore

	if payload == nil {
		return fail(codeInvalid, errors.New("the restore operation has no payload"))
	}

	item := task.item
	restores := filepath.Join(item.directory, "restores")

	if payload.Accept {
		location, err := task.agent.location(item, "")

		if err != nil {
			return fail(codeProvider, err)
		}

		replaced := location + ".replaced-" + payload.RestoreID

		if err := os.RemoveAll(replaced); err != nil {
			return fail(codeInternal, err)
		}

		_ = os.Remove(filepath.Join(restores, payload.RestoreID+".done"))
		_ = os.Remove(filepath.Join(restores, payload.ArchiveTransferID+".archive"))
		_ = os.Remove(filepath.Join(restores, payload.ManifestTransferID+".manifest"))

		task.journey.record("restore", "Accepted the restored data and removed the replaced copy.")

		return nil
	}

	marker := filepath.Join(restores, payload.RestoreID+".done")

	if _, err := os.Stat(marker); err == nil {
		task.journey.record("restore", "The restore had already been swapped.")

		return nil
	}

	archive := filepath.Join(restores, payload.ArchiveTransferID+".archive")
	manifest := filepath.Join(restores, payload.ManifestTransferID+".manifest")

	if err := verifyStaged(archive, payload.ArchiveDigest, payload.ArchiveSize); err != nil {
		return fail("digest_mismatch", err)
	}

	if err := verifyStaged(manifest, payload.ManifestDigest, payload.ManifestSize); err != nil {
		return fail("digest_mismatch", err)
	}

	entries, err := readManifest(manifest)

	if err != nil {
		return fail("archive_invalid", err)
	}

	location, err := task.agent.location(item, "")

	if err != nil {
		return fail(codeProvider, err)
	}

	staging := location + ".restore-" + payload.RestoreID

	if err := os.RemoveAll(staging); err != nil {
		return fail(codeInternal, err)
	}

	if err := extractBackup(archive, staging, entries); err != nil {
		_ = os.RemoveAll(staging)

		return fail("archive_invalid", err)
	}

	if err := preserveManaged(item.directory, location, staging); err != nil {
		_ = os.RemoveAll(staging)

		return fail(codeInternal, err)
	}

	if controlled := task.controlled(); controlled {
		observation, err := task.provider.Observe(task.hard, item.id)

		if err == nil && observation.running() {
			if err := item.rest(); err != nil {
				_ = os.RemoveAll(staging)

				return fail(codeInternal, err)
			}

			task.journey.record("restore", "Stopping the application before replacing its data.")

			if err := task.provider.Stop(task.hard, item.id); err != nil {
				_ = os.RemoveAll(staging)

				return fail(codeProvider, err)
			}
		}
	}

	replaced := location + ".replaced-" + payload.RestoreID

	if err := os.RemoveAll(replaced); err != nil {
		_ = os.RemoveAll(staging)

		return fail(codeInternal, err)
	}

	if err := os.Rename(location, replaced); err != nil {
		_ = os.RemoveAll(staging)

		return fail(codeInternal, err)
	}

	if err := os.Rename(staging, location); err != nil {
		_ = os.Rename(replaced, location)
		_ = os.RemoveAll(staging)

		return fail(codeInternal, err)
	}

	if err := os.WriteFile(marker, []byte(time.Now().UTC().Format(time.RFC3339Nano)), 0o600); err != nil {
		return fail(codeInternal, err)
	}

	_ = os.Remove(archive)
	_ = os.Remove(manifest)

	if task.operation.Running && task.controlled() {
		engine, err := task.agent.open(item)

		if err != nil {
			return fail(codeInternal, err)
		}

		err = task.start(engine, false)
		_ = engine.Close()

		if err != nil {
			return err
		}
	}

	task.journey.record("restore", "Replaced the live data with the verified backup.")

	return nil
}

func verifyStaged(location string, digest string, size int64) error {
	info, err := os.Stat(location)

	if err != nil {
		return err
	}

	if size > 0 && info.Size() != size {
		return fmt.Errorf("staged file has %d bytes, expected %d", info.Size(), size)
	}

	found, err := digestFile(location)

	if err != nil {
		return err
	}

	if digest != "" && found != digest {
		return fmt.Errorf("staged file digest differs")
	}

	return nil
}

func readManifest(location string) (map[string]files.PackedFile, error) {
	file, err := os.Open(location)

	if err != nil {
		return nil, err
	}

	defer file.Close()

	entries := map[string]files.PackedFile{}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64<<10), 4<<20)

	for scanner.Scan() {
		var entry files.PackedFile

		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			return nil, err
		}

		name := path.Clean(entry.Path)

		if !safeName(name) {
			return nil, fmt.Errorf("the list names an unsafe path")
		}

		entries[name] = entry
	}

	return entries, scanner.Err()
}

func safeName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.HasPrefix(name, "/") &&
		!strings.Contains(name, "\\") && !strings.HasPrefix(name, "../") && safeSegments(name)
}

func safeSegments(name string) bool {
	for _, segment := range strings.Split(name, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}

	return true
}

func extractBackup(archive string, staging string, entries map[string]files.PackedFile) error {
	file, err := os.Open(archive)

	if err != nil {
		return err
	}

	defer file.Close()

	compressed, err := gzip.NewReader(file)

	if err != nil {
		return err
	}

	defer compressed.Close()

	if err := os.MkdirAll(staging, 0o700); err != nil {
		return err
	}

	reader := tar.NewReader(compressed)
	seen := map[string]bool{}

	for {
		header, err := reader.Next()

		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return err
		}

		name := path.Clean(strings.TrimSuffix(header.Name, "/"))

		if name == ".pelicanconfig" {
			continue
		}

		if !safeName(name) {
			return fmt.Errorf("the archive names an unsafe path")
		}

		destination := filepath.Join(staging, filepath.FromSlash(name))

		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(destination, 0o700); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
				return err
			}

			entry, listed := entries[name]

			if !listed || entry.Rendered {
				return fmt.Errorf("the archive holds a file that is not in its list")
			}

			target, err := os.OpenFile(destination, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, fs.FileMode(header.Mode).Perm())

			if err != nil {
				return err
			}

			whole := sha256.New()
			written, copyErr := io.Copy(io.MultiWriter(target, whole), reader)

			closeErr := target.Close()

			if copyErr != nil {
				return copyErr
			}

			if closeErr != nil {
				return closeErr
			}

			if written != entry.Size || hex.EncodeToString(whole.Sum(nil)) != entry.Digest {
				return fmt.Errorf("a restored file differs from its list")
			}

			seen[name] = true
		default:
			return fmt.Errorf("the archive holds a link or special file")
		}
	}

	for name, entry := range entries {
		if entry.Rendered {
			continue
		}

		if !seen[name] {
			return fmt.Errorf("the archive is missing %q from its list", name)
		}
	}

	return nil
}

func preserveManaged(directory string, location string, staging string) error {
	claims, err := deploy.Claims(directory)

	if err != nil || len(claims) == 0 {
		return err
	}

	for name := range claims {
		source := filepath.Join(location, filepath.FromSlash(name))
		info, err := os.Lstat(source)

		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			return err
		}

		if !info.Mode().IsRegular() {
			continue
		}

		destination := filepath.Join(staging, filepath.FromSlash(name))

		if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
			return err
		}

		if err := copyFile(source, destination, info.Mode().Perm()); err != nil {
			return err
		}
	}

	return nil
}

func copyFile(source string, destination string, mode fs.FileMode) error {
	input, err := os.Open(source)

	if err != nil {
		return err
	}

	defer input.Close()

	output, err := os.OpenFile(destination, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)

	if err != nil {
		return err
	}

	_, copyErr := io.Copy(output, input)
	closeErr := output.Close()

	return errors.Join(copyErr, closeErr)
}
