package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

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

// Passes of a tree transfer.
const (
	treePassInitial = "initial"

	treePassFinal = "final"

	treePassCopy = "copy"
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

func (ends *treeEnds) marker(id string) string {
	return filepath.Join(ends.agent.settings.Directory, "transfers", id+".tree.placed")
}

func treeID(current protocol.Transfer) string {
	if current.File.TreeID != "" {
		return current.File.TreeID
	}

	return current.ID
}

func (ends *treeEnds) job(id string) string {
	return filepath.Join(ends.agent.settings.Directory, "transfers", id+".job")
}

func (ends *treeEnds) manifest(id string) string {
	return filepath.Join(ends.job(id), "manifest.json")
}

func (ends *treeEnds) staging(id string) string {
	return filepath.Join(ends.job(id), "staging")
}

func (ends *treeEnds) commits(current protocol.Transfer) bool {
	if current.File.TreePass == treePassInitial {
		return false
	}

	return current.File.TreeCommit || current.File.TreePass == "" || current.File.TreePass == treePassCopy ||
		current.File.TreePass == treePassFinal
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

	job := treeID(current)
	path := ends.spool(current.ID)

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}

	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		var previous []tree.Entry

		if current.File.TreePass == treePassFinal {
			if header, err := ends.readManifest(job); err == nil {
				previous = header.Entries
			}
		}

		header, err := tree.SpoolPass(ctx, ends.roots(current.File.InstanceID), previous, path)

		if err != nil {
			if errors.Is(err, tree.ErrChanged) {
				return nil, &transfer.Fault{Code: transfer.CodeChanged, Cause: err}
			}

			return nil, fmt.Errorf("spool %s: %w", path, err)
		}

		if err := ends.writeManifest(job, header); err != nil {
			return nil, fmt.Errorf("store tree manifest: %w", err)
		}
	} else if err != nil {
		return nil, err
	}

	file, err := os.Open(path)

	if err != nil {
		return nil, fmt.Errorf("open spool %s: %w", path, err)
	}

	info, err := file.Stat()

	if err != nil {
		return nil, errors.Join(err, file.Close())
	}

	return &spoolSource{File: file, path: path, size: info.Size(), stamp: spoolStamp(info)}, nil
}

func (ends *treeEnds) readManifest(job string) (tree.Header, error) {
	content, err := os.ReadFile(ends.manifest(job))

	if err != nil {
		return tree.Header{}, err
	}

	var header tree.Header

	if err := json.Unmarshal(content, &header); err != nil {
		return tree.Header{}, err
	}

	if header.Format != tree.Format {
		return tree.Header{}, errors.New("the tree manifest has another format")
	}

	return header, nil
}

func (ends *treeEnds) writeManifest(job string, header tree.Header) error {
	directory := ends.job(job)

	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}

	content, err := json.Marshal(header)

	if err != nil {
		return err
	}

	name := ends.manifest(job) + ".tmp"

	if err := os.WriteFile(name, content, 0o600); err != nil {
		return err
	}

	return os.Rename(name, ends.manifest(job))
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

	listDigest string

	entries int64

	bytes int64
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

func (target *treeTarget) Summary() (string, int64, int64) {
	return target.listDigest, target.entries, target.bytes
}

type placedMarker struct {
	Digest string `json:"digest"`

	ListDigest string `json:"listDigest,omitempty"`

	Entries int64 `json:"entries,omitempty"`

	Bytes int64 `json:"bytes,omitempty"`
}

func (ends *treeEnds) readMarker(id string) (placedMarker, error) {
	content, err := os.ReadFile(ends.marker(id))

	if err != nil {
		return placedMarker{}, err
	}

	if !json.Valid(content) {
		return placedMarker{Digest: strings.TrimSpace(string(content))}, nil
	}

	var marker placedMarker

	if err := json.Unmarshal(content, &marker); err != nil {
		return placedMarker{}, err
	}

	return marker, nil
}

func (target *treeTarget) Place(ctx context.Context, permit func(ctx context.Context) error) error {
	instance := target.transfer.File.InstanceID

	if !identifier.MatchString(instance) {
		return &transfer.Fault{Code: "path_invalid", Cause: errors.New("the instance is not valid")}
	}

	if marker, err := target.ends.readMarker(target.transfer.ID); err == nil && marker.Digest != "" {
		target.listDigest, target.entries, target.bytes = marker.ListDigest, marker.Entries, marker.Bytes

		return nil
	}

	job := treeID(target.transfer)
	staging := target.ends.staging(job)
	incremental := target.transfer.File.TreePass == treePassFinal

	if !incremental {
		if err := os.RemoveAll(staging); err != nil {
			return err
		}
	}

	if err := os.MkdirAll(filepath.Dir(staging), 0o700); err != nil {
		return err
	}

	header, err := tree.UnpackPass(ctx, target.ends.input(target.transfer.ID), staging, incremental)

	if err != nil {
		if errors.Is(err, tree.ErrChanged) || errors.Is(err, tree.ErrInvalid) {
			return &transfer.Fault{Code: "tree_invalid", Cause: err}
		}

		return err
	}

	target.listDigest = header.ListDigest
	target.entries = int64(len(header.Entries))

	for _, entry := range header.Entries {
		target.bytes += entry.Size
	}

	digest, err := hashFile(ctx, target.ends.input(target.transfer.ID))

	if err != nil {
		return err
	}

	if err := permit(ctx); err != nil {
		return err
	}

	if !target.ends.commits(target.transfer) {
		return target.ends.writeMarker(target.transfer.ID, placedMarker{
			Digest: digest, ListDigest: target.listDigest, Entries: target.entries, Bytes: target.bytes,
		})
	}

	return target.commit(ctx, instance, job, staging, digest)
}

func (ends *treeEnds) writeMarker(id string, marker placedMarker) error {
	content, err := json.Marshal(marker)

	if err != nil {
		return err
	}

	name := ends.marker(id)

	if err := os.WriteFile(name+".tmp", content, 0o600); err != nil {
		return err
	}

	return os.Rename(name+".tmp", name)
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

// arrival names the directories a transfer placed for an instance that has not run here yet. An abandoned move leaves
// them behind, and the next one may then replace them.
type arrival struct {
	Tree string `json:"tree"`

	Volumes []string `json:"volumes,omitempty"`
}

func arrivalPath(instance string) string {
	return filepath.Join(instance, "arrival.json")
}

func (target *treeTarget) commit(ctx context.Context, instance string, job string, staging string, digest string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	instanceDir := filepath.Join(target.ends.agent.settings.Directory, "instances", instance)
	storage := filepath.Join(target.ends.agent.settings.Directory, "volumes", instance)
	files := filepath.Join(instanceDir, "files")
	stagedFiles := filepath.Join(staging, "files")
	stagedVolumes := filepath.Join(staging, "volumes")
	incoming := arrival{Tree: job}

	if entries, err := os.ReadDir(stagedVolumes); err == nil {
		for _, entry := range entries {
			if entry.IsDir() && release.ValidVolume(entry.Name()) {
				incoming.Volumes = append(incoming.Volumes, entry.Name())
			}
		}
	}

	var earlier arrival

	err := readRecord(arrivalPath(instanceDir), &earlier)
	resuming := err == nil && earlier.Tree == job

	switch {
	case resuming:
	case err == nil:
		leftovers := []string{files}

		for _, name := range earlier.Volumes {
			if release.ValidVolume(name) {
				leftovers = append(leftovers, filepath.Join(storage, name))
			}
		}

		for _, location := range leftovers {
			if err := os.RemoveAll(location); err != nil {
				return err
			}
		}
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}

	if !resuming {
		if _, err := os.Stat(files); err == nil {
			return &transfer.Fault{Code: "destination_exists", Cause: errors.New("the destination already holds files")}
		}

		for _, name := range incoming.Volumes {
			if _, err := os.Stat(filepath.Join(storage, name)); err == nil {
				return &transfer.Fault{
					Code: "destination_exists", Cause: errors.New("the destination already holds a volume"),
				}
			}
		}

		if err := os.MkdirAll(instanceDir, 0o700); err != nil {
			return err
		}

		if err := os.MkdirAll(stagedFiles, 0o700); err != nil {
			return err
		}

		if err := writeRecord(arrivalPath(instanceDir), incoming); err != nil {
			return err
		}
	}

	// A resumed commit finds some directories in place and the others still staged.
	if _, err := os.Stat(stagedFiles); err == nil {
		if err := os.Rename(stagedFiles, files); err != nil {
			return err
		}
	}

	if len(incoming.Volumes) > 0 {
		if err := os.MkdirAll(storage, 0o700); err != nil {
			return err
		}
	}

	for _, name := range incoming.Volumes {
		if err := os.Rename(filepath.Join(stagedVolumes, name), filepath.Join(storage, name)); err != nil {
			return err
		}
	}

	if err := target.ends.writeMarker(target.transfer.ID, placedMarker{
		Digest: digest, ListDigest: target.listDigest, Entries: target.entries, Bytes: target.bytes,
	}); err != nil {
		return err
	}

	return os.RemoveAll(target.ends.job(job))
}

func (ends *treeEnds) Placed(_ context.Context, current protocol.Transfer, digest string) (bool, error) {
	marker, err := ends.readMarker(current.ID)

	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	if err != nil {
		return false, err
	}

	return marker.Digest == digest, nil
}

// cleanTreeJobs removes unfinished tree working directories that no transfer has touched for a week.
func cleanTreeJobs(directory string, cutoff time.Time) {
	entries, err := os.ReadDir(directory)

	if err != nil {
		return
	}

	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasSuffix(entry.Name(), ".job") {
			continue
		}

		info, err := entry.Info()

		if err == nil && info.ModTime().Before(cutoff) {
			_ = os.RemoveAll(filepath.Join(directory, entry.Name()))
		}
	}
}

func (ends *treeEnds) Discard(current protocol.Transfer) error {
	_, markerErr := os.Stat(ends.marker(current.ID))
	hadMarker := markerErr == nil

	names := []string{
		ends.input(current.ID), ends.marker(current.ID), ends.marker(current.ID) + ".tmp",
	}

	var failures []error
	job := treeID(current)

	if current.Side == protocol.TransferSource {
		names = append(names, ends.spool(current.ID), ends.spool(current.ID)+".tmp")
	}

	for _, name := range slices.Clone(names) {
		if err := os.RemoveAll(name); err != nil {
			failures = append(failures, err)
		}
	}

	removeJob := current.File.TreePass != treePassInitial

	if current.Side == protocol.TransferTarget && current.File.TreePass == treePassInitial {
		// A successful first pass has left its staging for the final pass. A failed one leaves nothing worth keeping.
		if hadMarker {
			removeJob = false
		}
	}

	if removeJob {
		if err := os.RemoveAll(ends.job(job)); err != nil {
			failures = append(failures, err)
		}
	}

	return errors.Join(failures...)
}
