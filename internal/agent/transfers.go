package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"time"

	"github.com/vontask/runtime/internal/agent/files"
	"github.com/vontask/runtime/internal/agent/transfer"
	"github.com/vontask/runtime/internal/protocol"
)

// Purposes of transfers with files of instances at one end or both.
const (
	purposeCopy = "copy"

	purposeUpload = "upload"

	purposeDownload = "download"
)

// exchange takes part in transfers of large files until the context ends.
func (agent *Agent) exchange(ctx context.Context) {
	runner := transfer.New(transfer.Settings{
		Directory: filepath.Join(agent.settings.Directory, "transfers"),
		Store:     transfer.Store{Read: readRecord, Write: writeRecord},
		Plane:     &conveyor{client: agent.client},
		Active:    agent.settings.Transfers,
		Rate:      agent.settings.Pace,
		Logger:    agent.logger,
	})

	for _, purpose := range []string{purposeCopy, purposeUpload, purposeDownload} {
		runner.Register(purpose, &fileEnds{agent: agent})
	}

	runner.Register(protocol.PurposeAsset, &assetEnds{files: &fileEnds{agent: agent}})

	for _, purpose := range []string{purposeRelocate, purposeClone} {
		runner.Register(purpose, &treeEnds{agent: agent})
	}

	runner.Register(purposeBackup, &backupEnds{fileEnds{agent: agent}})
	runner.Register(purposeRestore, &restoreEnds{agent: agent})

	go func() {
		ticker := time.NewTicker(time.Hour)

		defer ticker.Stop()

		cleanTreeJobs(filepath.Join(agent.settings.Directory, "transfers"), time.Now().Add(-7*24*time.Hour))

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				cleanTreeJobs(filepath.Join(agent.settings.Directory, "transfers"), time.Now().Add(-7*24*time.Hour))
			}
		}
	}()

	runner.Run(ctx)
}

// conveyor adapts the client to what transfers need.
type conveyor struct {
	client *Client
}

func transferPath(id, action string) string {
	return protocol.PathTransfers + "/" + url.PathEscape(id) + "/" + action
}

func partPath(id string, attempt, offset int64) string {
	return transferPath(id, "parts/"+strconv.FormatInt(offset, 10)) + "?attempt=" + strconv.FormatInt(attempt, 10)
}

// convey lets the core of transfers recognise answers of the control plane.
func convey(err error) error {
	var failure *Failure

	if errors.As(err, &failure) && failure.Code != "" {
		return &transfer.Refusal{Code: failure.Code, Cause: err}
	}

	return err
}

func (conveyor *conveyor) Claim(ctx context.Context, query protocol.TransferQuery) (protocol.TransferOffer, error) {
	var offer protocol.TransferOffer

	limit := time.Duration(query.WaitSeconds)*time.Second + patience
	_, err := conveyor.client.exchange(ctx, limit, protocol.PathTransfers+"/claims", query, &offer)

	return offer, convey(err)
}

func (conveyor *conveyor) Renew(
	ctx context.Context,
	id string,
	renewal protocol.TransferRenewal,
) (protocol.TransferDirective, error) {
	var directive protocol.TransferDirective

	_, err := conveyor.client.exchange(ctx, urgent, transferPath(id, "renewals"), renewal, &directive)

	return directive, convey(err)
}

func (conveyor *conveyor) Finish(ctx context.Context, id string, result protocol.TransferResult) error {
	_, err := conveyor.client.exchange(ctx, patience, transferPath(id, "results"), result, nil)

	return convey(err)
}

func (conveyor *conveyor) Wanted(ctx context.Context, id string, wanted protocol.TransferWanted) ([]int64, error) {
	var answer protocol.TransferOffsets

	limit := time.Duration(wanted.WaitSeconds)*time.Second + patience
	_, err := conveyor.client.exchange(ctx, limit, transferPath(id, "wanted"), wanted, &answer)

	return answer.Offsets, convey(err)
}

func (conveyor *conveyor) Send(
	ctx context.Context,
	id string,
	attempt int64,
	part transfer.Part,
	content io.Reader,
) error {
	address := conveyor.client.address + partPath(id, attempt, part.Offset)
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, address, content)

	if err != nil {
		return err
	}

	request.ContentLength = part.Size

	request.Header.Set("Content-Type", "application/octet-stream")
	request.Header.Set(protocol.HeaderDigest, protocol.FormatDigest(part.Digest))

	response, err := conveyor.client.perform(ctx, request)

	if err != nil {
		return convey(err)
	}

	return response.Body.Close()
}

func (conveyor *conveyor) Fetch(ctx context.Context, id string, attempt, offset int64) (*transfer.Arrival, error) {
	//nolint:bodyclose // The caller closes it through the arrival.
	response, err := conveyor.client.send(ctx, http.MethodGet, partPath(id, attempt, offset), nil)

	if err != nil {
		return nil, convey(err)
	}

	if response.StatusCode == http.StatusNoContent {
		return nil, response.Body.Close()
	}

	digest, err := protocol.ParseDigest(response.Header.Get(protocol.HeaderDigest))

	if err != nil {
		return nil, errors.Join(err, response.Body.Close())
	}

	return &transfer.Arrival{ReadCloser: response.Body, Digest: digest}, nil
}

// fileEnds reads and writes files of instances.
type fileEnds struct {
	agent *Agent
}

// interpret decides whether trying again could help after a failure.
func interpret(err error) error {
	var refusal *files.Refusal

	if !errors.As(err, &refusal) {
		return err
	}

	switch refusal.Code {
	case files.CodeSpace:
		return fmt.Errorf("%w: %w", transfer.ErrSpace, err)
	case codeBusy:
		return fmt.Errorf("%w: %w", transfer.ErrBusy, err)
	case codeEnded:
		return &transfer.Fault{Code: "instance_moved", Cause: err}
	default:
		return &transfer.Fault{Code: refusal.Code, Cause: err}
	}
}

// altered is interpret for content that is only read, of which a transfer says that its source has changed.
func altered(err error) error {
	var refusal *files.Refusal

	if errors.As(err, &refusal) && refusal.Code == files.CodeChanged {
		return &transfer.Fault{Code: transfer.CodeChanged, Cause: err}
	}

	return interpret(err)
}

func (ends *fileEnds) session(current protocol.Transfer) protocol.Session {
	file := current.File

	return protocol.Session{
		ID: current.ID, AgentID: ends.agent.id, InstanceID: file.InstanceID, Placement: file.Placement,
		Reveal: file.Reveal, Managed: file.Managed, ExpiresAt: ends.agent.clock.Now().Add(time.Hour),
		Protected: file.Protected,
		File: &protocol.FileRequest{
			Action: protocol.FileWrite, Path: file.Path, Volume: file.Volume, Entries: file.Entries,
		},
	}
}

func (ends *fileEnds) enter(current protocol.Transfer) (*files.Tree, *instance, error) {
	session := ends.session(current)
	item, err := ends.agent.recognise(session)

	if err != nil {
		return nil, nil, interpret(err)
	}

	tree, err := ends.agent.inside(item, session, files.Options{})

	return tree, item, interpret(err)
}

// kept returns where an end keeps something of its own that is not a record.
func (ends *fileEnds) kept(current protocol.Transfer, kind string) string {
	return filepath.Join(ends.agent.settings.Directory, "transfers", current.ID+kind)
}

func (ends *fileEnds) Source(ctx context.Context, current protocol.Transfer) (transfer.Source, error) {
	if current.File.Snapshot {
		copied, err := ends.reopen(current)

		if err != nil || copied != nil {
			return copied, err
		}
	}

	tree, _, err := ends.enter(current)

	if err != nil {
		return nil, err
	}

	if current.File.Archive {
		return ends.pack(ctx, current, tree)
	}

	original, err := tree.Original(current.File.Path)

	if err != nil {
		return nil, errors.Join(interpret(err), tree.Close())
	}

	source := &fileSource{Original: original, tree: tree}

	if !current.File.Snapshot {
		return source, nil
	}

	defer source.Close()

	kind := kindCopy

	if original.Rendered() {
		kind = kindSecret
	}

	if err := original.Snapshot(ctx, ends.kept(current, kind)); err != nil {
		return nil, interpret(err)
	}

	return ends.reopen(current)
}

// The name of a copy says whether the original may have held a secret, because that has to survive a restart.
const (
	kindCopy = ".copy"

	kindSecret = ".secret"

	kindArchive = ".archive"
)

// reopen returns the copy that an earlier attempt completed, or nothing.
func (ends *fileEnds) reopen(current protocol.Transfer) (transfer.Source, error) {
	for _, kind := range []string{kindSecret, kindCopy} {
		file, err := os.Open(ends.kept(current, kind))

		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			return nil, err
		}

		info, err := file.Stat()

		if err != nil {
			return nil, errors.Join(err, file.Close())
		}

		return &copySource{File: file, size: info.Size(), rendered: kind == kindSecret}, nil
	}

	return nil, nil
}

func (ends *fileEnds) pack(
	ctx context.Context,
	current protocol.Transfer,
	tree *files.Tree,
) (transfer.Source, error) {
	limit := ends.agent.settings.Archive.Bytes

	if current.File.Bytes > 0 {
		limit = min(limit, current.File.Bytes)
	}

	packing, err := tree.Pack(ctx, current.File.Path, files.Bundle{
		Directory: ends.kept(current, kindArchive), Records: files.Records{Read: readRecord, Write: writeRecord},
		Bytes: limit,
	})

	if err != nil {
		return nil, errors.Join(altered(err), tree.Close())
	}

	return &packSource{Packing: packing, tree: tree}, nil
}

func (ends *fileEnds) Target(_ context.Context, current protocol.Transfer) (transfer.Target, error) {
	return ends.open(current, 0, true)
}

func (ends *fileEnds) Begin(_ context.Context, current protocol.Transfer, needed int64) (transfer.Target, error) {
	return ends.open(current, needed, false)
}

func (ends *fileEnds) open(current protocol.Transfer, needed int64, resume bool) (transfer.Target, error) {
	tree, item, err := ends.enter(current)

	if err != nil {
		return nil, err
	}

	target := &fileTarget{ends: ends, transfer: current, item: item, tree: tree}

	target.place, err = tree.Root()

	if err == nil && !resume && !current.File.Replace && current.File.Expected == nil {
		err = tree.Vacant(current.File.Path)
	}

	if err == nil && needed > 0 {
		var available int64

		available, err = tree.Available()

		if err == nil && available < needed {
			err = transfer.ErrSpace
		}
	}

	if err == nil {
		target.partial, err = tree.Partial(current.File.Path, current.ID, *current.Size, resume)
	}

	if resume && errors.Is(err, fs.ErrNotExist) {
		err = transfer.ErrAbsent
	}

	if err != nil {
		return nil, errors.Join(interpret(err), tree.Close())
	}

	return target, nil
}

func (ends *fileEnds) Placed(_ context.Context, current protocol.Transfer, digest string) (bool, error) {
	tree, _, err := ends.enter(current)

	if err != nil {
		return false, err
	}

	defer tree.Close()

	same, err := tree.Matches(current.File.Path, digest)

	return same, interpret(err)
}

func (ends *fileEnds) Discard(current protocol.Transfer) error {
	if current.Side == protocol.TransferSource {
		var failures []error

		for _, kind := range []string{kindCopy, kindSecret, kindCopy + ".tmp", kindSecret + ".tmp", kindArchive} {
			failures = append(failures, os.RemoveAll(ends.kept(current, kind)))
		}

		return errors.Join(failures...)
	}

	file := current.File
	name := path.Join(path.Dir(file.Path), files.PartialName(current.ID))

	return ends.agent.abandon(attempted{Instance: file.InstanceID, Path: name, Volume: file.Volume})
}

type fileSource struct {
	*files.Original

	tree *files.Tree
}

func (source *fileSource) Check() error {
	if source.Original.Check() == nil {
		return nil
	}

	return &transfer.Fault{Code: transfer.CodeChanged, Cause: errors.New("the source changed while it was being read")}
}

func (source *fileSource) Close() error {
	return errors.Join(source.Original.Close(), source.tree.Close())
}

// copySource is a copy of a file as it was when the transfer began.
type copySource struct {
	*os.File

	size int64

	rendered bool
}

func (source *copySource) Size() int64 {
	return source.size
}

func (source *copySource) Stamp() string {
	return "copy"
}

func (source *copySource) Check() error {
	return nil
}

func (source *copySource) Rendered() bool {
	return source.rendered
}

// packSource is an archive of a folder that is written while it is sent.
type packSource struct {
	*files.Packing

	tree *files.Tree
}

func (source *packSource) Fill(ctx context.Context, ahead int64) error {
	return altered(source.Packing.Fill(ctx, ahead))
}

func (source *packSource) Await(ctx context.Context, offset int64, size int64) (int64, error) {
	count, err := source.Packing.Await(ctx, offset, size)

	return count, altered(err)
}

func (source *packSource) Size() int64 {
	size, _, _ := source.Result()

	return size
}

func (source *packSource) Stamp() string {
	return ""
}

func (source *packSource) Check() error {
	return nil
}

func (source *packSource) Close() error {
	return errors.Join(source.Stop(), source.tree.Close())
}

type fileTarget struct {
	ends *fileEnds

	transfer protocol.Transfer

	item *instance

	tree *files.Tree

	place fs.FileInfo

	partial *files.Partial
}

func (target *fileTarget) ReadAt(content []byte, offset int64) (int, error) {
	return target.partial.ReadAt(content, offset)
}

func (target *fileTarget) WriteAt(content []byte, offset int64) (int, error) {
	count, err := target.partial.WriteAt(content, offset)

	return count, interpret(err)
}

func (target *fileTarget) Sync() error {
	return interpret(target.partial.Sync())
}

func (target *fileTarget) Close() error {
	return errors.Join(target.partial.Close(), target.tree.Close())
}

func (target *fileTarget) Place(ctx context.Context, permit func(ctx context.Context) error) error {
	file := target.transfer.File
	session := target.ends.session(target.transfer)

	change := &change{
		tree: target.tree, request: *session.File, touched: []string{file.Path},
		permit: func() error { return permit(ctx) },
		commit: func() error { return target.partial.Commit(file.Replace, file.Expected) },
	}

	if file.Volume != "" {
		change.place = target.place
	}

	return interpret(target.ends.agent.occupy(ctx, target.item, session, change))
}
