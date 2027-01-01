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
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/vontask/runtime/internal/agent/files"
	"github.com/vontask/runtime/internal/agent/transfer"
	"github.com/vontask/runtime/internal/deploy"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/tree"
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

	tree, item, err := ends.enter(current)

	if err != nil {
		return nil, err
	}

	limit := ends.agent.settings.Archive.Bytes

	if current.File.Bytes > 0 {
		limit = min(limit, current.File.Bytes)
	}

	roots, err := ends.volumes(current, item)

	if err != nil {
		return nil, errors.Join(err, tree.Close())
	}

	packing, err := tree.Pack(ctx, current.File.Path, files.Bundle{
		Directory: ends.kept(current, kindArchive), Records: files.Records{Read: readRecord, Write: writeRecord},
		Bytes: limit, SkipManaged: true, Exclude: current.File.Exclude, Volumes: roots,
	})

	if err != nil {
		return nil, errors.Join(altered(err), tree.Close())
	}

	return &packSource{Packing: packing, tree: tree}, nil
}

// volumes resolves the persistent volumes of the instance that this backup includes. An explicit selection must name
// real directories of the instance; an empty selection takes every valid volume directory it owns.
func (ends *backupEnds) volumes(current protocol.Transfer, item *instance) ([]files.VolumeRoot, error) {
	storage := ends.agent.storage(item.id)

	if len(current.File.Volumes) > 0 {
		roots := make([]files.VolumeRoot, 0, len(current.File.Volumes))
		seen := make(map[string]bool, len(current.File.Volumes))

		for _, name := range current.File.Volumes {
			if !release.ValidVolume(name) || seen[name] {
				return nil, &transfer.Fault{Code: "volume_invalid", Cause: fmt.Errorf("the volume %q is not valid", name)}
			}

			seen[name] = true
			location := filepath.Join(storage, name)
			info, err := os.Lstat(location)

			if err != nil || !info.IsDir() {
				return nil, &transfer.Fault{
					Code: "volume_invalid", Cause: fmt.Errorf("the instance owns no volume %q", name),
				}
			}

			roots = append(roots, files.VolumeRoot{Name: name, Directory: location})
		}

		slices.SortFunc(roots, func(first, second files.VolumeRoot) int {
			return strings.Compare(first.Name, second.Name)
		})

		return roots, nil
	}

	entries, err := os.ReadDir(storage)

	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	roots := make([]files.VolumeRoot, 0, len(entries))

	for _, entry := range entries {
		if !entry.IsDir() || !release.ValidVolume(entry.Name()) {
			continue
		}

		roots = append(roots, files.VolumeRoot{
			Name: entry.Name(), Directory: filepath.Join(storage, entry.Name()),
		})
	}

	slices.SortFunc(roots, func(first, second files.VolumeRoot) int {
		return strings.Compare(first.Name, second.Name)
	})

	return roots, nil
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
	if err := os.Remove(ends.path(current, ".part")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	return nil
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
		return task.acceptRestore(payload, item, restores)
	}

	marker := filepath.Join(restores, payload.RestoreID+".done")
	archive := filepath.Join(restores, payload.ArchiveTransferID+".archive")
	manifest := filepath.Join(restores, payload.ManifestTransferID+".manifest")
	journal := filepath.Join(restores, payload.RestoreID+".journal")

	if _, err := os.Stat(marker); err == nil {
		task.journey.record("restore", "The restore had already been swapped.")

		// The agent may have stopped between the swap and the start.
		return task.startRestored(item)
	}

	// Between its last copy and the switch, a relocated source must neither change nor run.
	if item.settlement().Held {
		return fail("instance_moving", errors.New("the instance is being moved to another machine"))
	}

	location, err := task.agent.location(item, "")

	if err != nil {
		return fail(codeProvider, err)
	}

	if _, err := os.Stat(journal); err == nil {
		var plan restorePlan

		if err := readRecord(journal, &plan); err != nil {
			return fail(codeInternal, err)
		}

		if plan.RestoreID != payload.RestoreID {
			return fail(codeInternal, errors.New("the restore journal belongs to another restore"))
		}

		if plan.Aborting {
			if err := rollbackRestore(plan); err != nil {
				return fail(codeInternal, err)
			}

			_ = os.Remove(journal)
			_ = os.Remove(archive)
			_ = os.Remove(manifest)

			return fail(codeInternal, errors.Join(
				errors.New("the interrupted restore was rolled back"), task.startRestored(item),
			))
		}

		if err := task.stopForRestore(item); err != nil {
			return err
		}

		if err := swapRestore(&plan, journal); err != nil {
			_ = os.Remove(archive)
			_ = os.Remove(manifest)

			return task.giveUpRestore(item, journal, err)
		}

		return task.finishRestore(item, marker, journal, archive, manifest)
	}

	if err := verifyStaged(archive, payload.ArchiveDigest, payload.ArchiveSize); err != nil {
		_ = os.Remove(archive)
		_ = os.Remove(manifest)

		return fail("digest_mismatch", err)
	}

	if err := verifyStaged(manifest, payload.ManifestDigest, payload.ManifestSize); err != nil {
		_ = os.Remove(archive)
		_ = os.Remove(manifest)

		return fail("digest_mismatch", err)
	}

	listed, err := readManifest(manifest, task.agent.settings.Archive, payload.Volumes)

	if err != nil {
		_ = os.Remove(archive)
		_ = os.Remove(manifest)

		return fail("archive_invalid", err)
	}

	volumeBase := task.agent.storage(item.id)
	staging := location + ".restore-" + payload.RestoreID
	volumeStaging := map[string]string{}
	cleanup := []string{staging}

	for _, name := range listed.Volumes {
		volumeStaging[name] = filepath.Join(volumeBase, name+".restore-"+payload.RestoreID)
		cleanup = append(cleanup, volumeStaging[name])
	}

	removeStaging := func() {
		for _, path := range cleanup {
			_ = os.RemoveAll(path)
		}
	}

	abandon := func() {
		removeStaging()
		_ = os.Remove(archive)
		_ = os.Remove(manifest)
	}

	removeStaging()

	if len(listed.Volumes) > 0 {
		if err := os.MkdirAll(volumeBase, 0o700); err != nil {
			return fail(codeInternal, err)
		}
	}

	original, err := extractBackup(archive, staging, volumeStaging, listed, task.agent.settings.Archive)

	if err != nil {
		abandon()

		return fail("archive_invalid", err)
	}

	if err := preserveManaged(item.directory, location, staging); err != nil {
		abandon()

		return fail(codeInternal, err)
	}

	err = settleAccess(staging, location, original[""])

	for _, name := range listed.Volumes {
		if err == nil {
			err = settleAccess(volumeStaging[name], filepath.Join(volumeBase, name), original[name])
		}
	}

	if err != nil {
		abandon()

		return fail(codeInternal, err)
	}

	if err := task.stopForRestore(item); err != nil {
		abandon()

		return err
	}

	entries := []swapEntry{{
		Target: location, Staging: staging, Replaced: location + ".replaced-" + payload.RestoreID,
	}}

	for _, name := range listed.Volumes {
		entries = append(entries, swapEntry{
			Target: filepath.Join(volumeBase, name), Staging: volumeStaging[name],
			Replaced: filepath.Join(volumeBase, name+".replaced-"+payload.RestoreID),
		})
	}

	for index := range entries {
		_, err := os.Lstat(entries[index].Target)

		switch {
		case err == nil:
			entries[index].HadTarget = true
		case errors.Is(err, fs.ErrNotExist):
		default:
			abandon()

			return fail(codeInternal, err)
		}
	}

	plan := restorePlan{RestoreID: payload.RestoreID, Entries: entries}

	if err := writeRecord(journal, plan); err != nil {
		abandon()

		return fail(codeInternal, err)
	}

	if err := swapRestore(&plan, journal); err != nil {
		_ = os.Remove(archive)
		_ = os.Remove(manifest)

		return task.giveUpRestore(item, journal, err)
	}

	return task.finishRestore(item, marker, journal, archive, manifest)
}

// stopForRestore stops a controlled application before its data is swapped.
func (task *errand) stopForRestore(item *instance) error {
	if !task.controlled() {
		return nil
	}

	observation, err := task.provider.Observe(task.hard, item.id)

	if err == nil && observation.running() {
		if err := item.rest(); err != nil {
			return fail(codeInternal, err)
		}

		task.journey.record("restore", "Stopping the application before replacing its data.")

		if err := task.provider.Stop(task.hard, item.id); err != nil {
			return fail(codeProvider, err)
		}
	}

	return nil
}

func (task *errand) finishRestore(
	item *instance,
	marker string,
	journal string,
	archive string,
	manifest string,
) error {
	if err := os.WriteFile(marker, []byte(time.Now().UTC().Format(time.RFC3339Nano)), 0o600); err != nil {
		return fail(codeInternal, err)
	}

	_ = os.Remove(journal)
	_ = os.Remove(archive)
	_ = os.Remove(manifest)

	task.journey.record("restore", "Replaced the live data with the verified backup.")

	return task.startRestored(item)
}

// startRestored starts the application that the restore stopped, when it should run.
func (task *errand) startRestored(item *instance) error {
	if !task.operation.Running || !task.controlled() {
		return nil
	}

	engine, err := task.agent.open(item)

	if err != nil {
		return fail(codeInternal, err)
	}

	defer engine.Close()

	return task.start(engine, false)
}

// giveUpRestore starts the application again with its original data. Data that could not be put back keeps its journal
// and the application stays stopped.
func (task *errand) giveUpRestore(item *instance, journal string, cause error) error {
	if _, err := os.Stat(journal); err == nil {
		return fail(codeInternal, cause)
	}

	return fail(codeInternal, errors.Join(cause, task.startRestored(item)))
}

// acceptRestore removes the replaced data and staging of an accepted restore, including replaced volumes.
func (task *errand) acceptRestore(payload *protocol.Restore, item *instance, restores string) error {
	// An unfinished journal means that the replaced data may be the only original.
	if _, err := os.Stat(filepath.Join(restores, payload.RestoreID+".journal")); err == nil {
		return fail("restore_unfinished", errors.New("the restore has not put its data in place or back"))
	}

	location, err := task.agent.location(item, "")

	if err != nil {
		return fail(codeProvider, err)
	}

	replaced := []string{
		location + ".replaced-" + payload.RestoreID, location + ".restore-" + payload.RestoreID,
	}
	volumeBase := task.agent.storage(item.id)
	entries, err := os.ReadDir(volumeBase)

	if err == nil {
		replacedSuffix := ".replaced-" + payload.RestoreID
		stagingSuffix := ".restore-" + payload.RestoreID

		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), replacedSuffix) || strings.HasSuffix(entry.Name(), stagingSuffix) {
				replaced = append(replaced, filepath.Join(volumeBase, entry.Name()))
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fail(codeInternal, err)
	}

	for _, path := range replaced {
		if err := os.RemoveAll(path); err != nil {
			return fail(codeInternal, err)
		}
	}

	_ = os.Remove(filepath.Join(restores, payload.RestoreID+".done"))
	_ = os.Remove(filepath.Join(restores, payload.ArchiveTransferID+".archive"))
	_ = os.Remove(filepath.Join(restores, payload.ManifestTransferID+".manifest"))

	task.journey.record("restore", "Accepted the restored data and removed the replaced copies.")

	return nil
}

// swapEntry is one directory that a restore replaces with a staged tree.
type swapEntry struct {
	Target string `json:"target"`

	Staging string `json:"staging"`

	Replaced string `json:"replaced"`

	HadTarget bool `json:"hadTarget"`
}

// restorePlan is journalled before any rename so that an interrupted swap is finished or rolled back.
type restorePlan struct {
	RestoreID string `json:"restoreId"`

	Aborting bool `json:"aborting,omitempty"`

	Entries []swapEntry `json:"entries"`
}

// swapRestore swaps every entry and journals an abort if anything fails.
func swapRestore(plan *restorePlan, journal string) error {
	for index := range plan.Entries {
		if err := placeEntry(plan.Entries[index]); err != nil {
			plan.Aborting = true
			_ = writeRecord(journal, *plan)

			if rolledBack := rollbackRestore(*plan); rolledBack != nil {
				return errors.Join(err, rolledBack)
			}

			_ = os.Remove(journal)

			return err
		}
	}

	return nil
}

func placeEntry(entry swapEntry) error {
	if _, err := os.Lstat(entry.Staging); errors.Is(err, fs.ErrNotExist) {
		if _, err := os.Lstat(entry.Target); err == nil {
			return nil
		}

		return fmt.Errorf("the staged data of %q is missing", filepath.Base(entry.Target))
	} else if err != nil {
		return err
	}

	target, err := pathExists(entry.Target)

	if err != nil {
		return err
	}

	replaced, err := pathExists(entry.Replaced)

	if err != nil {
		return err
	}

	switch {
	case target && replaced && entry.HadTarget:
		// The original was moved aside before an interruption. Whatever is at its place now was created afterwards.
		if err := os.RemoveAll(entry.Target); err != nil {
			return err
		}
	case target:
		if err := os.RemoveAll(entry.Replaced); err != nil {
			return err
		}

		if err := os.Rename(entry.Target, entry.Replaced); err != nil {
			return err
		}
	}

	return os.Rename(entry.Staging, entry.Target)
}

// rollbackRestore puts every original directory back and removes staged trees that were never placed.
func rollbackRestore(plan restorePlan) error {
	var failures []error

	for _, entry := range plan.Entries {
		if err := rollbackEntry(entry); err != nil {
			failures = append(failures, err)
		}
	}

	return errors.Join(failures...)
}

func rollbackEntry(entry swapEntry) error {
	staged, stagingErr := pathExists(entry.Staging)

	if stagingErr != nil {
		return stagingErr
	}

	target, targetErr := pathExists(entry.Target)

	if targetErr != nil {
		return targetErr
	}

	replaced, replacedErr := pathExists(entry.Replaced)

	if replacedErr != nil {
		return replacedErr
	}

	switch {
	case staged && target:
		// An original that was moved aside still wins over a directory created in its place since.
		if entry.HadTarget && replaced {
			if err := os.RemoveAll(entry.Target); err != nil {
				return err
			}

			if err := os.Rename(entry.Replaced, entry.Target); err != nil {
				return err
			}
		}

		return os.RemoveAll(entry.Staging)
	case staged && !target:
		if entry.HadTarget && replaced {
			if err := os.Rename(entry.Replaced, entry.Target); err != nil {
				return err
			}
		}

		return os.RemoveAll(entry.Staging)
	case !staged && target:
		if !entry.HadTarget {
			return os.RemoveAll(entry.Target)
		}

		if replaced {
			if err := os.RemoveAll(entry.Target); err != nil {
				return err
			}

			return os.Rename(entry.Replaced, entry.Target)
		}

		return nil
	default:
		if entry.HadTarget && replaced {
			return os.Rename(entry.Replaced, entry.Target)
		}

		return nil
	}
}

func pathExists(location string) (bool, error) {
	_, err := os.Lstat(location)

	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	default:
		return false, err
	}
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

type manifestKey struct {
	Volume string

	Path string
}

type backupManifest struct {
	Files map[manifestKey]files.PackedFile

	Volumes []string

	volumeSet map[string]bool
}

func (manifest *backupManifest) hasVolume(name string) bool {
	return manifest.volumeSet[name]
}

func readManifest(location string, limits Archive, selected []string) (*backupManifest, error) {
	file, err := os.Open(location)

	if err != nil {
		return nil, err
	}

	defer file.Close()

	manifest := &backupManifest{
		Files: map[manifestKey]files.PackedFile{}, volumeSet: map[string]bool{},
	}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64<<10), 4<<20)
	count := 0

	var total int64

	for scanner.Scan() {
		var entry files.PackedFile

		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			return nil, err
		}

		count++

		if limits.Entries > 0 && count > limits.Entries {
			return nil, fmt.Errorf("the list names more than %d entries", limits.Entries)
		}

		if entry.Kind == files.KindVolume {
			if entry.Path != "" || entry.Rendered || entry.Size != 0 || entry.Digest != "" ||
				!release.ValidVolume(entry.Volume) || manifest.volumeSet[entry.Volume] {
				return nil, fmt.Errorf("the list names an invalid or duplicate volume")
			}

			manifest.volumeSet[entry.Volume] = true
			manifest.Volumes = append(manifest.Volumes, entry.Volume)

			continue
		}

		if entry.Kind != "" {
			return nil, fmt.Errorf("the list names an unknown entry kind")
		}

		if entry.Volume != "" && !release.ValidVolume(entry.Volume) {
			return nil, fmt.Errorf("the list names an invalid volume")
		}

		if entry.Size < 0 {
			return nil, fmt.Errorf("the list names a negative size")
		}

		name := path.Clean(entry.Path)

		if entry.Path != name || !safeName(name) || reservedPath(name) {
			return nil, fmt.Errorf("the list names an unsafe path")
		}

		if entry.Rendered && entry.Volume != "" {
			return nil, fmt.Errorf("the list marks a volume file as rendered")
		}

		key := manifestKey{Volume: entry.Volume, Path: name}

		if _, exists := manifest.Files[key]; exists {
			return nil, fmt.Errorf("the list names %q more than once", name)
		}

		manifest.Files[key] = entry

		if !entry.Rendered {
			total += entry.Size

			if limits.Bytes > 0 && total > limits.Bytes {
				return nil, fmt.Errorf("the listed files are larger than %d bytes", limits.Bytes)
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	for key := range manifest.Files {
		if key.Volume != "" && !manifest.volumeSet[key.Volume] {
			return nil, fmt.Errorf("the list names files of an undeclared volume")
		}
	}

	for _, name := range selected {
		if !release.ValidVolume(name) || !manifest.volumeSet[name] {
			return nil, fmt.Errorf("the backup does not contain the selected volume %q", name)
		}
	}

	return manifest, nil
}

func reservedPath(name string) bool {
	for segment := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(strings.ToLower(segment), ".runtime-") {
			return true
		}
	}

	return false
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

// standing is who may use a restored entry. An empty owner means that the archive does not say.
type standing struct {
	mode fs.FileMode

	owner string
}

// extractBackup unpacks a verified archive and returns the access its entries had. Until that is settled, only the agent
// can open them.
func extractBackup(
	archive string,
	staging string,
	volumeStaging map[string]string,
	manifest *backupManifest,
	limits Archive,
) (map[string]map[string]standing, error) {
	file, err := os.Open(archive)

	if err != nil {
		return nil, err
	}

	defer file.Close()

	compressed, err := gzip.NewReader(file)

	if err != nil {
		return nil, err
	}

	defer compressed.Close()

	if err := os.MkdirAll(staging, 0o700); err != nil {
		return nil, err
	}

	for _, name := range manifest.Volumes {
		if err := os.MkdirAll(volumeStaging[name], 0o700); err != nil {
			return nil, err
		}
	}

	reader := tar.NewReader(compressed)
	seen := map[manifestKey]bool{}

	// The live files are under an empty volume name.
	original := map[string]map[string]standing{}
	count := 0

	var extracted int64

	for {
		header, err := reader.Next()

		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return nil, err
		}

		count++

		if limits.Entries > 0 && count > limits.Entries {
			return nil, fmt.Errorf("the archive holds more than %d entries", limits.Entries)
		}

		raw := strings.TrimSuffix(header.Name, "/")
		name := path.Clean(raw)

		if raw != name {
			return nil, fmt.Errorf("the archive names an unsafe path")
		}

		if name == ".pelicanconfig" {
			continue
		}

		if !safeName(name) {
			return nil, fmt.Errorf("the archive names an unsafe path")
		}

		var (
			destination string
			key         manifestKey
			volumeRoot  bool
		)

		if rest, found := strings.CutPrefix(name, files.BackupVolumePrefix); found {
			volumeName, relative, nested := strings.Cut(rest, "/")

			if !manifest.hasVolume(volumeName) {
				return nil, fmt.Errorf("the archive holds a volume that is not in its list")
			}

			destination = volumeStaging[volumeName]

			if !nested || relative == "" {
				volumeRoot = true
				key = manifestKey{Volume: volumeName}
			} else {
				if !safeName(relative) || reservedPath(relative) {
					return nil, fmt.Errorf("the archive names an unsafe path")
				}

				destination = filepath.Join(volumeStaging[volumeName], filepath.FromSlash(relative))
				key = manifestKey{Volume: volumeName, Path: relative}
			}
		} else {
			if reservedPath(name) {
				return nil, fmt.Errorf("the archive names an unsafe path")
			}

			destination = filepath.Join(staging, filepath.FromSlash(name))
			key = manifestKey{Path: name}
		}

		if original[key.Volume] == nil {
			original[key.Volume] = map[string]standing{}
		}

		original[key.Volume][key.Path] = standing{
			mode: fs.FileMode(header.Mode).Perm(), owner: header.PAXRecords[files.OwnerRecord],
		}

		if volumeRoot {
			if header.Typeflag != tar.TypeDir {
				return nil, fmt.Errorf("the archive holds a file at a volume root")
			}

			continue
		}

		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(destination, 0o700); err != nil {
				return nil, err
			}
		case tar.TypeReg:
			entry, listed := manifest.Files[key]

			if !listed || entry.Rendered || seen[key] {
				return nil, fmt.Errorf("the archive holds a file that is not in its list")
			}

			if header.Size < 0 || header.Size != entry.Size {
				return nil, fmt.Errorf("a restored file differs from its listed size")
			}

			extracted += header.Size

			if limits.Bytes > 0 && extracted > limits.Bytes {
				return nil, fmt.Errorf("the archive is larger than %d bytes", limits.Bytes)
			}

			if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
				return nil, err
			}

			target, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fs.FileMode(header.Mode).Perm())

			if err != nil {
				return nil, err
			}

			whole := sha256.New()
			written, copyErr := io.Copy(io.MultiWriter(target, whole), reader)

			closeErr := target.Close()

			if copyErr != nil {
				return nil, copyErr
			}

			if closeErr != nil {
				return nil, closeErr
			}

			if written != entry.Size || hex.EncodeToString(whole.Sum(nil)) != entry.Digest {
				return nil, fmt.Errorf("a restored file differs from its list")
			}

			seen[key] = true
		default:
			return nil, fmt.Errorf("the archive holds a link or special file")
		}
	}

	for key, entry := range manifest.Files {
		if entry.Rendered {
			continue
		}

		if !seen[key] {
			return nil, fmt.Errorf("the archive is missing %q from its list", key.Path)
		}
	}

	return original, nil
}

// openMode is the mode of a directory that an application of any user must be able to change.
const openMode fs.FileMode = 0o777

// settleAccess gives restored entries the access that the archive recorded. What it does not say comes from the live
// entry at the same path, and then from the live root, whose owner is the user of the application.
func settleAccess(staging string, location string, original map[string]standing) error {
	base := standing{mode: openMode}

	if info, err := os.Lstat(location); err == nil {
		base = standing{mode: info.Mode().Perm(), owner: tree.Owner(info)}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	return filepath.WalkDir(staging, func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}

		relative, err := filepath.Rel(staging, name)

		if err != nil {
			return err
		}

		wanted, known := original[filepath.ToSlash(relative)]

		if relative == "." {
			wanted, known = base, true
		}

		if !known {
			wanted = base

			info, err := os.Lstat(filepath.Join(location, relative))

			if err == nil && info.IsDir() == entry.IsDir() {
				wanted = standing{mode: info.Mode().Perm(), owner: tree.Owner(info)}
			} else if !entry.IsDir() {
				wanted.mode &^= 0o111
			}
		}

		if wanted.owner == "" {
			wanted.owner = base.owner
		}

		if err := tree.Assign(name, wanted.owner); err != nil {
			return err
		}

		return os.Chmod(name, wanted.mode)
	})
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
