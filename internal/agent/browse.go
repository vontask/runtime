package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/agent/files"
	"github.com/vontask/runtime/internal/deploy"
	"github.com/vontask/runtime/internal/filesearch"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/protocol/channel"
	"github.com/vontask/runtime/internal/release"
)

var errCrowded = &files.Refusal{Code: codeInvalid, Message: "The request must name between 1 and 100 paths."}

// attempted names an unfinished file, so that it can be deleted after an interruption.
type attempted struct {
	Instance string `json:"instance"`

	Path string `json:"path"`

	Volume string `json:"volume,omitempty"`
}

// change is one request in progress. Content is prepared first, without holding the instance. Only commit excludes
// deployments, which is quick.
type change struct {
	tree    *files.Tree
	request protocol.FileRequest
	reply   protocol.FileReply

	// heaviest limits an archive and what comes out of one.
	heaviest int64

	// place identifies the volume the tree was opened in, which another one can replace.
	place os.FileInfo

	// touched lists the paths that evidence names.
	touched []string

	// permit runs once nothing but the commit is left, before evidence of it is written.
	permit func() error

	commit func() error

	// clean runs afterwards, whether or not the change succeeded.
	clean func()

	// destination is the path that a folder fetch resolved to.
	destination string
}

// location returns the directory of the live files or of a volume. It changes nothing, unlike opening an engine.
func (agent *Agent) location(item *instance, volume string) (string, error) {
	if volume != "" {
		if !release.ValidVolume(volume) {
			return "", &files.Refusal{Code: codeInvalid, Message: "The volume's name is invalid."}
		}

		return filepath.Join(agent.storage(item.id), volume), nil
	}

	supplied, err := agent.house(item)

	if err != nil || supplied != "" {
		return supplied, err
	}

	return filepath.Join(item.directory, deploy.FilesDirectory), nil
}

// inside opens the live files or a volume for a session. Options may bring a meter and another way to remember what is
// unfinished.
func (agent *Agent) inside(item *instance, session protocol.Session, options files.Options) (*files.Tree, error) {
	volume := session.File.Volume
	location, err := agent.location(item, volume)

	if err == nil {
		_, err = os.Stat(location)
	}

	if volume != "" && errors.Is(err, os.ErrNotExist) {
		return nil, &files.Refusal{Code: codeAbsent, Message: "The instance has no such volume yet."}
	}

	if errors.Is(err, ErrAbsent) || errors.Is(err, os.ErrNotExist) {
		return nil, &files.Refusal{Code: codeMissing, Message: "The instance has no files yet."}
	}

	if err != nil {
		return nil, err
	}

	if options.Mark == nil {
		options.Mark = func(path string) (func(), error) { return agent.remember(item.id, volume, path) }
	}

	options.Protected = session.Protected
	options.Reveal = session.Reveal
	options.Entries = agent.entries(session.File)
	options.Fetcher = agent.settings.fetch

	// No release owns anything in a volume.
	if volume != "" {
		options.Claims = func() (map[string]bool, error) { return nil, nil }
		options.Volume = volume

		return files.Open(location, options)
	}

	options.Claims = func() (map[string]bool, error) { return deploy.Claims(item.directory) }
	options.Managed = session.Managed

	item.mutex.Lock()

	options.Drifted = item.drifted

	item.mutex.Unlock()

	return files.Open(location, options)
}

// entries returns the lower of the two limits that the control plane and this machine's operator have set.
func (agent *Agent) entries(request *protocol.FileRequest) int {
	if request.Entries > 0 {
		return min(request.Entries, agent.settings.Archive.Entries)
	}

	return agent.settings.Archive.Entries
}

// remember records an unfinished file until the returned function forgets it.
func (agent *Agent) remember(instance, volume, path string) (func(), error) {
	target := filepath.Join(agent.settings.Directory, "sessions", uuid.NewString()+".json")

	if err := writeRecord(target, attempted{Instance: instance, Path: path, Volume: volume}); err != nil {
		return nil, err
	}

	return func() { _ = os.Remove(target) }, nil
}

// tidy deletes files that sessions had not finished when the agent stopped.
func (agent *Agent) tidy() {
	directory := filepath.Join(agent.settings.Directory, "sessions")

	if err := os.MkdirAll(directory, 0o700); err != nil {
		agent.logger.Error("Preparing for sessions failed.", "error", err)

		return
	}

	entries, err := os.ReadDir(directory)

	if err != nil {
		agent.logger.Error("Looking for unfinished files failed.", "error", err)

		return
	}

	for _, entry := range entries {
		var record attempted

		target := filepath.Join(directory, entry.Name())

		// A record that cannot be read was interrupted itself, before its file existed.
		if readRecord(target, &record) == nil {
			if err := agent.abandon(record); err != nil {
				agent.logger.Error("Deleting an unfinished file failed.", "instance", record.Instance, "error", err)

				continue
			}
		}

		_ = os.Remove(target)
	}
}

func (agent *Agent) abandon(record attempted) error {
	agent.mutex.Lock()

	item := agent.instances[record.Instance]

	agent.mutex.Unlock()

	if item == nil {
		return nil
	}

	location, err := agent.location(item, record.Volume)

	if errors.Is(err, ErrAbsent) {
		return nil
	}

	if err != nil {
		return err
	}

	return files.Sweep(location, record.Path)
}

// browse lists a folder or sends a file. It waits for nothing that a deployment holds.
func (agent *Agent) browse(
	ctx context.Context,
	stream *channel.Stream,
	item *instance,
	session protocol.Session,
) error {
	tree, err := agent.inside(item, session, files.Options{})

	if err != nil {
		return err
	}

	defer tree.Close()

	request := *session.File

	switch request.Action {
	case protocol.FileList:
		entries, truncated, err := tree.List(request.Path)

		if err != nil {
			return err
		}

		if err := channel.WriteMessage(stream, trimReply(entries, truncated)); err != nil {
			return err
		}
	case protocol.FileRead:
		if err := sendFile(stream, tree, request); err != nil {
			return err
		}
	case protocol.FileSearch:
		if request.Filter == nil {
			return &files.Refusal{Code: files.CodeFilter, Message: "A search needs at least one filter."}
		}

		result, err := tree.Search(ctx, request.Path, *request.Filter)

		if err != nil {
			return err
		}

		reply := protocol.FileReply{
			Matches: result.Matches, Truncated: len(result.Report.LimitedBy) > 0, Skipped: result.Report.Skips.Total(),
			Scanned: result.Scanned, Search: &result.Report,
		}

		if err := channel.WriteMessage(stream, trimSearch(reply)); err != nil {
			return err
		}
	default:
		return &files.Refusal{Code: codeInvalid, Message: "The session cannot do this."}
	}

	return stream.Finish()
}

func sendFile(stream *channel.Stream, tree *files.Tree, request protocol.FileRequest) error {
	content, entry, err := tree.Read(request.Path, request.Limit)

	if err != nil {
		return err
	}

	defer content.Close()

	if err := channel.WriteMessage(stream, protocol.FileReply{Entry: &entry}); err != nil {
		return err
	}

	count, err := io.Copy(stream, io.LimitReader(content, entry.Size))

	if err != nil {
		return err
	}

	if count < entry.Size {
		return &files.Refusal{Code: files.CodeChanged, Message: "The file became shorter while it was being read."}
	}

	return nil
}

// trimReply keeps a folder with very long names within one message.
func trimReply(entries []protocol.FileEntry, truncated bool) protocol.FileReply {
	for {
		reply := protocol.FileReply{Entries: entries, Truncated: truncated}
		content, err := json.Marshal(reply)

		if err != nil || len(content) <= channel.MessageLimit {
			return reply
		}

		entries = entries[:len(entries)/2]
		truncated = true
	}
}

// trimSearch keeps results within one message, dropping the last matches when names and lines are unusually long.
func trimSearch(reply protocol.FileReply) protocol.FileReply {
	for {
		content, err := json.Marshal(reply)

		if err != nil || len(content) <= channel.MessageLimit {
			return reply
		}

		if len(reply.Matches) == 0 {
			reply.Matches = nil

			return reply
		}

		reply.Matches = reply.Matches[:len(reply.Matches)/2]
		reply.Truncated = true

		if report := reply.Search; report != nil && !slices.Contains(report.LimitedBy, filesearch.LimitResponse) {
			report.LimitedBy = append(report.LimitedBy, filesearch.LimitResponse)
		}
	}
}

// alter carries out one change.
func (agent *Agent) alter(
	ctx context.Context,
	stream *channel.Stream,
	item *instance,
	session protocol.Session,
) error {
	tree, err := agent.inside(item, session, files.Options{})

	if err != nil {
		return err
	}

	defer tree.Close()

	change := &change{
		tree: tree, request: *session.File, heaviest: agent.settings.Archive.Bytes, clean: func() {},
	}

	if session.File.Volume != "" {
		change.place, err = tree.Root()

		if err != nil {
			return err
		}
	}

	if err := change.prepare(ctx, stream); err != nil {
		return err
	}

	defer func() { change.clean() }()

	if err := agent.occupy(ctx, item, session, change); err != nil {
		return err
	}

	name := change.request.Path

	if change.request.Target != "" {
		name = change.request.Target
	}

	if change.destination != "" {
		name = change.destination
	}

	if name != "" && change.request.Action != protocol.FileDelete {
		if entry, err := tree.Entry(name); err == nil {
			change.reply.Entry = &entry
		}
	}

	if err := channel.WriteMessage(stream, change.reply); err != nil {
		return err
	}

	return stream.Finish()
}

// prepare checks the request and does everything that needs no protection from deployments.
func (change *change) prepare(ctx context.Context, stream *channel.Stream) error {
	tree := change.tree
	request := change.request
	reply := &change.reply
	limit := int64(math.MaxInt64)

	if request.Action == protocol.FileCompress || request.Action == protocol.FileExtract ||
		request.Action == protocol.FileCopy {
		limit = change.heaviest
	}

	if request.Limit > 0 {
		limit = min(limit, request.Limit)
	}

	change.touched = []string{request.Path}

	switch request.Action {
	case protocol.FileWrite:
		staged, err := tree.Stage(ctx, request.Path, stream, limit, request.Digest)

		if err != nil {
			return err
		}

		reply.Digest = staged.Digest
		reply.Changed = 1

		change.clean = staged.Discard
		change.commit = func() error { return staged.Commit(request.Replace, request.Expected) }
	case protocol.FileFolder:
		change.commit = func() error { return tree.Create(request.Path) }
	case protocol.FileMove:
		reply.Changed = 1

		change.touched = []string{request.Path, request.Target}
		change.commit = func() error { return tree.Move(request.Path, request.Target, request.Replace) }
	case protocol.FileDelete:
		if len(request.Paths) == 0 || len(request.Paths) > files.BatchLimit {
			return errCrowded
		}

		change.touched = request.Paths
		change.commit = func() error {
			count, erase, err := tree.Delete(request.Paths)

			reply.Changed = count

			// What was taken out of place must go even when the deletion stopped halfway. Anything that cannot be
			// erased is no longer reachable by its name.
			change.clean = func() { _ = erase() }

			return err
		}
	case protocol.FileCompress:
		if len(request.Paths) == 0 || len(request.Paths) > files.BatchLimit {
			return errCrowded
		}

		staged, skipped, err := tree.Compress(ctx, request.Paths, request.Target, limit)

		if err != nil {
			return err
		}

		reply.Skipped = skipped
		reply.Changed = 1

		change.touched = []string{request.Target}
		change.clean = staged.Discard
		change.commit = func() error { return staged.Commit(request.Replace, nil) }
	case protocol.FileExtract:
		extraction, err := tree.Extract(ctx, request.Path, request.Target, limit)

		if err != nil {
			return err
		}

		change.touched = []string{request.Target}
		change.clean = extraction.Discard
		change.commit = func() error {
			count, err := extraction.Commit(request.Replace)

			reply.Changed = count

			return err
		}
	case protocol.FileCopy:
		copied, err := tree.Copy(ctx, request.Path, request.Target, limit, request.Entries)

		if err != nil {
			return err
		}

		change.touched = []string{request.Path, request.Target}
		reply.Changed = copied.Count()
		change.clean = copied.Discard
		change.commit = func() error { return copied.Commit(request.Replace) }
	case protocol.FileFetch:
		staged, err := tree.Fetch(ctx, request.URL, request.Path, request.Digest, limit)

		if err != nil {
			return err
		}

		reply.Digest = staged.Digest
		reply.Changed = 1

		change.destination = staged.Path()
		change.touched = []string{change.destination}
		change.clean = staged.Discard
		change.commit = func() error { return staged.Commit(request.Replace, nil) }
	case protocol.FileMode:
		if request.Mode == nil {
			return &files.Refusal{Code: files.CodeMode, Message: "The mode must be between 000 and 777."}
		}

		reply.Changed = 1
		mode := *request.Mode
		change.commit = func() error { return tree.SetMode(request.Path, mode) }
	default:
		return &files.Refusal{Code: codeInvalid, Message: "The session cannot do this."}
	}

	return nil
}

// occupy keeps deployments away while a change is put in place, and records the change as evidence.
func (agent *Agent) occupy(ctx context.Context, item *instance, session protocol.Session, change *change) error {
	limited, cancel := context.WithTimeout(ctx, lenience)

	defer cancel()

	busy := &files.Refusal{
		Code: codeBusy, Message: "A deployment or another change is using the instance. Try again soon.",
	}

	if err := item.acquire(limited); err != nil {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}

		return busy
	}

	defer item.free()

	// The instance may have been removed or placed elsewhere while the content arrived.
	current, err := agent.recognise(session)

	if err != nil {
		return err
	}

	item.mutex.Lock()
	sound := item.recovered
	held := item.settled.Held
	importing := item.settled.Importing != ""
	item.mutex.Unlock()

	if held {
		return &files.Refusal{
			Code: codeMoving, Message: "The instance is moving between machines. Try again after the move.",
		}
	}

	if importing {
		return &files.Refusal{
			Code: codeImporting, Message: "Data is being imported into the instance. Finish or cancel the import first.",
		}
	}

	if !sound || current != item {
		return busy
	}

	if !agent.unmoved(item, change) {
		return &files.Refusal{Code: files.CodeChanged, Message: "The volume was replaced meanwhile. Try again."}
	}

	if change.permit != nil {
		if err := change.permit(); err != nil {
			return err
		}
	}

	record := protocol.Record{
		Action: protocol.ActionFile, InstanceID: item.id, ReleaseID: item.active(), SessionID: session.ID,
		Paths: change.touched,
	}

	// The same path in the live directory may belong to the release.
	if volume := change.request.Volume; volume != "" {
		record.Paths = make([]string, len(change.touched))

		for index, path := range change.touched {
			record.Paths[index] = "volume:" + volume + "/" + path
		}
	}

	owned := session.Managed && change.request.Volume == ""
	attribute := func() {}

	if owned {
		attribute = agent.attribute(item, session.ID, change.touched)
	}

	err = agent.witness(record, "file_change_failed", change.commit)

	attribute()

	if owned {
		agent.compare(item)
	}

	return err
}

// unmoved reports whether the change still concerns the volume that the instance has now. The caller must hold busy.
func (agent *Agent) unmoved(item *instance, change *change) bool {
	if change.place == nil {
		return true
	}

	location, err := agent.location(item, change.request.Volume)

	if err != nil {
		return false
	}

	info, err := os.Lstat(location)

	return err == nil && os.SameFile(change.place, info)
}

// compare reports a change to an owned file as drift at once. The caller must hold busy.
func (agent *Agent) compare(item *instance) {
	engine, err := agent.open(item)

	if err == nil {
		err = errors.Join(agent.refresh(item, engine), engine.Close())
	}

	if err != nil {
		agent.logger.Error("Checking for differences from the configuration failed.", "instance", item.id, "error", err)

		return
	}

	notify(agent.changed)
}
