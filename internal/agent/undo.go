package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/vontask/runtime/internal/deploy"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/tree"
)

const (
	codeUnfinished = "restore_unfinished"

	codeDeleted = "restore_data_deleted"

	restoresDirectory = "restores"

	// The suffixes are followed by the restore's ID. What an undo puts aside never shares a name with what the restore
	// replaced, so that an interruption can tell them apart.
	suffixReplaced = ".replaced-"

	suffixStaging = ".restore-"

	suffixDisplaced = ".displaced-"
)

// errUnpermitted marks an answer of the control plane, as opposed to work that ended before one arrived.
var errUnpermitted = errors.New("the Runtime server did not permit the change")

// restorePaths names the records of one restore on the machine.
type restorePaths struct {
	// journal plans a swap that has not finished.
	journal string

	// marker says that the swap finished, and what it put aside.
	marker string

	// undo plans an undo that has not finished.
	undo string

	// undone says that the undo finished.
	undone string

	// halted says that the restore or its undo stopped the application.
	halted string
}

func locateRestore(restores string, id string) restorePaths {
	base := filepath.Join(restores, id)

	return restorePaths{
		journal: base + ".journal", marker: base + ".done", undo: base + ".undo", undone: base + ".undone",
		halted: base + ".halted",
	}
}

// restoreRecord is the marker of a finished swap. Markers of agents that could not undo a restore hold only a time.
type restoreRecord struct {
	RestoreID string `json:"restoreId"`

	SwappedAt time.Time `json:"swappedAt"`

	Entries []swapEntry `json:"entries"`

	// Managed lists the files in the replaced live directory that belonged to a release.
	Managed []string `json:"managed,omitempty"`
}

// undoEntry is one directory that an undo exchanges for what the restore replaced.
type undoEntry struct {
	Target string `json:"target"`

	Kept string `json:"kept"`

	Displaced string `json:"displaced"`

	// Vacant means that nothing was at the target before the restore.
	Vacant bool `json:"vacant,omitempty"`
}

// undoPlan is journalled before any rename so that an interrupted undo is finished or rolled back.
type undoPlan struct {
	RestoreID string `json:"restoreId"`

	Aborting bool `json:"aborting,omitempty"`

	Entries []undoEntry `json:"entries"`
}

// askPermit obtains the control plane's go-ahead immediately before the first step that an instance would notice. An
// unreachable control plane is asked again until the lease expires, so silence never counts as consent.
func (task *errand) askPermit() error {
	for task.soft.Err() == nil {
		sent := mark(task.agent.clock)
		directive, err := task.agent.client.Renew(task.soft, task.operation.ID, protocol.Renewal{
			Attempt: task.operation.Attempt, Placement: task.operation.Placement, Permit: true,
		})

		if hasCode(err, codeLost) {
			task.hold.revoke(errLost)

			return errLost
		}

		if err != nil {
			if !pause(task.soft, task.agent.clock, retrying) {
				break
			}

			continue
		}

		task.hold.extend(sent)

		if directive.Cancel {
			task.hold.revoke(errCancelled)

			return errCancelled
		}

		if directive.Permit == nil {
			return fail(codeUnsupported, fmt.Errorf("%w: it is too old to check the author again", errUnpermitted))
		}

		if !directive.Permit.Granted {
			return fail(directive.Permit.Code, errUnpermitted)
		}

		return nil
	}

	return context.Cause(task.soft)
}

// relinquish ends a restore or an undo. An application that it stopped starts again with its original data when the swap
// did not happen. A swap that is only half done keeps its journal, and recovery tries again before anything else happens
// to the instance.
func (task *errand) relinquish(paths restorePaths, finished string, cause error) error {
	if cause == nil {
		_ = os.Remove(paths.halted)

		return nil
	}

	var problem *trouble

	// Work that was given up continues in another attempt.
	if !errors.As(cause, &problem) || task.hard.Err() != nil {
		return cause
	}

	for _, journal := range []string{paths.journal, paths.undo} {
		if unfinished, err := pathExists(journal); err != nil || unfinished {
			task.item.update(func() { task.item.recovered = false })

			return cause
		}
	}

	if swapped, err := pathExists(finished); err != nil || swapped {
		return cause
	}

	if halted, err := pathExists(paths.halted); err != nil || !halted {
		return cause
	}

	if err := task.startRestored(task.item); err != nil {
		return fail(problem.code, fmt.Errorf("%w (starting the application again failed: %w)", cause, err))
	}

	_ = os.Remove(paths.halted)

	return cause
}

// undoRestore puts the data back that a restore replaced, and keeps what it displaces.
func (task *errand) undoRestore(item *instance, paths restorePaths) error {
	if undone, err := pathExists(paths.undone); err != nil {
		return fail(codeInternal, err)
	} else if undone {
		task.journey.record("restore", "The replaced data had already been put back.")

		return task.startRestored(item)
	}

	if item.settlement().Held {
		return fail("instance_moving", errors.New("the instance is being moved to another machine"))
	}

	if unfinished, err := pathExists(paths.journal); err != nil || unfinished {
		return fail(codeUnfinished, errors.Join(err, errors.New("the restore has not put its data in place or back")))
	}

	if interrupted, err := pathExists(paths.undo); err != nil {
		return fail(codeInternal, err)
	} else if interrupted {
		// Only a journal that could not be rolled back is still here, because recovery finishes every other one.
		return fail(codeUnfinished, errors.New("an earlier undo could neither be finished nor rolled back"))
	}

	record, err := task.agent.recollect(item, paths.marker)

	if err != nil {
		return err
	}

	location := record.Entries[0].Target

	if err := reconcileManaged(item.directory, location, paths.marker, record); err != nil {
		return err
	}

	if err := task.askPermit(); err != nil {
		return err
	}

	if err := task.begin(); err != nil {
		return err
	}

	if err := task.stopForRestore(item, paths.halted); err != nil {
		return err
	}

	plan := undoPlan{RestoreID: record.RestoreID}

	for _, entry := range record.Entries {
		plan.Entries = append(plan.Entries, undoEntry{
			Target: entry.Target, Kept: entry.Replaced, Vacant: !entry.HadTarget,
			Displaced: entry.Target + suffixDisplaced + record.RestoreID,
		})
	}

	if err := writeRecord(paths.undo, plan); err != nil {
		return fail(codeInternal, err)
	}

	if err := task.agent.reinstate(&plan, paths); err != nil {
		return fail(codeInternal, err)
	}

	task.journey.record("restore", "Put the replaced data back. What the restore brought is kept beside it.")

	return task.startRestored(item)
}

// recollect reads what a finished swap put aside and refuses data that is no longer complete.
func (agent *Agent) recollect(item *instance, marker string) (*restoreRecord, error) {
	record := &restoreRecord{}
	location, err := agent.location(item, "")

	if err != nil {
		return nil, fail(codeProvider, err)
	}

	if err := readRecord(marker, record); err != nil || len(record.Entries) == 0 {
		return nil, fail(codeDeleted, errors.New("the machine no longer has a usable record of the replaced data"))
	}

	if record.Entries[0].Target != location {
		return nil, fail(codeDeleted, errors.New("the files of the instance have moved since the restore"))
	}

	for _, entry := range record.Entries {
		if !entry.HadTarget {
			continue
		}

		if found, err := pathExists(entry.Replaced); err != nil {
			return nil, fail(codeInternal, err)
		} else if !found {
			return nil, fail(codeDeleted, fmt.Errorf("the replaced data of %q is gone", filepath.Base(entry.Target)))
		}
	}

	return record, nil
}

// reinstate carries out a journalled undo, or puts everything back when a step fails.
func (agent *Agent) reinstate(plan *undoPlan, paths restorePaths) error {
	if err := agent.trip("undo:journalled"); err != nil {
		return err
	}

	if !plan.Aborting {
		for _, entry := range plan.Entries {
			err := agent.displace(entry)

			if errors.Is(err, errTripped) {
				return err
			}

			if err == nil {
				continue
			}

			plan.Aborting = true

			if journalled := writeRecord(paths.undo, *plan); journalled != nil {
				return errors.Join(err, journalled)
			}

			if reverted := revertUndo(*plan); reverted != nil {
				return errors.Join(err, reverted)
			}

			return errors.Join(err, os.Remove(paths.undo))
		}

		if err := writeRecord(paths.undone, plan.RestoreID); err != nil {
			return err
		}

		if err := agent.trip("undo:marked"); err != nil {
			return err
		}

		return os.Remove(paths.undo)
	}

	if err := revertUndo(*plan); err != nil {
		return err
	}

	return os.Remove(paths.undo)
}

// errTripped distinguishes an injected interruption from a step that failed and has to be rolled back.
var errTripped = errors.New("the undo was interrupted")

// displace moves the current data of one directory aside and the kept data into its place. Each rename leaves a state
// from which the next call continues.
func (agent *Agent) displace(entry undoEntry) error {
	target, kept, displaced, err := surveyUndo(entry)

	if err != nil {
		return err
	}

	if !entry.Vacant && !kept {
		if target {
			return nil
		}

		return fmt.Errorf("the replaced data of %q is missing", filepath.Base(entry.Target))
	}

	if target && displaced {
		// The data was already moved aside, so only an empty directory can have appeared here since.
		if err := os.Remove(entry.Target); err != nil {
			return err
		}
	} else if target {
		if err := os.Rename(entry.Target, entry.Displaced); err != nil {
			return err
		}
	}

	if err := agent.trip("undo:displaced"); err != nil {
		return errors.Join(errTripped, err)
	}

	if entry.Vacant {
		return nil
	}

	if err := os.Rename(entry.Kept, entry.Target); err != nil {
		return err
	}

	if err := agent.trip("undo:placed"); err != nil {
		return errors.Join(errTripped, err)
	}

	return nil
}

// revertUndo moves the kept data aside again and returns the data that the undo displaced. It deletes nothing.
func revertUndo(plan undoPlan) error {
	var failures []error

	for _, entry := range slices.Backward(plan.Entries) {
		if err := revertEntry(entry); err != nil {
			failures = append(failures, err)
		}
	}

	return errors.Join(failures...)
}

func revertEntry(entry undoEntry) error {
	target, kept, displaced, err := surveyUndo(entry)

	if err != nil {
		return err
	}

	if target && !kept && !entry.Vacant {
		if err := os.Rename(entry.Target, entry.Kept); err != nil {
			return err
		}

		target = false
	}

	if !displaced {
		return nil
	}

	if target {
		if err := os.Remove(entry.Target); err != nil {
			return err
		}
	}

	return os.Rename(entry.Displaced, entry.Target)
}

func surveyUndo(entry undoEntry) (target bool, kept bool, displaced bool, err error) {
	target, err = pathExists(entry.Target)

	if err == nil {
		kept, err = pathExists(entry.Kept)
	}

	if err == nil {
		displaced, err = pathExists(entry.Displaced)
	}

	return target, kept, displaced, err
}

// conclude finishes swaps that the end of the agent's process interrupted. A swap that cannot be finished or rolled back
// keeps its journal, so that nobody deletes what may be the only original, and does not block a deployment.
func (agent *Agent) conclude(ctx context.Context, item *instance, provider Provider, controlled bool) error {
	restores := filepath.Join(item.directory, restoresDirectory)
	entries, err := os.ReadDir(restores)

	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}

	stopped := false

	for _, entry := range entries {
		id, kind, _ := strings.Cut(entry.Name(), ".")

		if kind != "journal" && kind != "undo" {
			continue
		}

		// The provider may have started the application on half of the data before this process ran.
		if controlled && !stopped {
			if err := quiesce(ctx, provider, item.id); err != nil {
				return err
			}

			stopped = true
		}

		if err := agent.complete(locateRestore(restores, id), kind); err != nil {
			agent.logger.Error("An interrupted restore could not be finished.",
				"instance", item.id, "restore", id, "error", err)

			continue
		}

		agent.logger.Info("Finished an interrupted restore.", "instance", item.id, "restore", id)
	}

	return nil
}

// complete carries one journal to its end.
func (agent *Agent) complete(paths restorePaths, kind string) error {
	if kind == "undo" {
		var plan undoPlan

		if err := readRecord(paths.undo, &plan); err != nil {
			return err
		}

		return agent.reinstate(&plan, paths)
	}

	var plan restorePlan

	if err := readRecord(paths.journal, &plan); err != nil {
		return err
	}

	if plan.Aborting {
		if err := rollbackRestore(plan); err != nil {
			return err
		}

		return os.Remove(paths.journal)
	}

	if err := swapRestore(&plan, paths.journal); err != nil {
		return err
	}

	return sealRestore(plan, paths)
}

// sealRestore records a finished swap before it forgets the plan.
func sealRestore(plan restorePlan, paths restorePaths) error {
	record := restoreRecord{
		RestoreID: plan.RestoreID, SwappedAt: time.Now().UTC(), Entries: plan.Entries, Managed: plan.Managed,
	}

	if err := writeRecord(paths.marker, record); err != nil {
		return err
	}

	return os.Remove(paths.journal)
}

// dispel deletes everything that restores put aside for an instance that is being removed. Data that an unfinished swap may
// still need stays with the retained files.
func (agent *Agent) dispel(ctx context.Context, item *instance, provider Provider, controlled bool) error {
	if err := agent.conclude(ctx, item, provider, controlled); err != nil {
		return err
	}

	if err := os.RemoveAll(filepath.Join(item.directory, importsDirectory)); err != nil {
		return err
	}

	entries, err := os.ReadDir(filepath.Join(item.directory, restoresDirectory))

	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	for _, entry := range entries {
		if extension := filepath.Ext(entry.Name()); extension == ".journal" || extension == ".undo" {
			return nil
		}
	}

	return agent.scrap(item, "")
}

// scrap deletes what restores put aside for one instance: of one restore, or of every restore when id is empty.
func (agent *Agent) scrap(item *instance, id string) error {
	location, err := agent.location(item, "")

	if err != nil && !errors.Is(err, ErrAbsent) {
		return err
	}

	var found []string

	if err == nil {
		beside, err := findAside(filepath.Dir(location), filepath.Base(location), id)

		if err != nil {
			return err
		}

		found = append(found, beside...)
	}

	volumes, err := findAside(agent.storage(item.id), "", id)

	if err != nil {
		return err
	}

	for _, name := range append(found, volumes...) {
		if err := os.RemoveAll(name); err != nil {
			return err
		}
	}

	return nil
}

// findAside lists the directories that restores put aside. An empty base matches every volume.
func findAside(directory string, base string, id string) ([]string, error) {
	entries, err := os.ReadDir(directory)

	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	var found []string

	for _, entry := range entries {
		for _, suffix := range []string{suffixReplaced, suffixStaging, suffixDisplaced} {
			name, owner, aside := strings.Cut(entry.Name(), suffix)

			if aside && (base == "" || name == base) && (id == "" || owner == id) && identifier.MatchString(owner) {
				found = append(found, filepath.Join(directory, entry.Name()))
			}
		}
	}

	return found, nil
}

// reconcileManaged makes the release-owned files of the kept data those of the release that is deployed now. A deployment
// since the restore therefore keeps its files, and the next one finds what it recorded. It runs before the application
// stops, because nothing else can write to the kept data.
func reconcileManaged(directory string, location string, marker string, record *restoreRecord) error {
	first := record.Entries[0]

	if !first.HadTarget {
		return nil
	}

	claims, err := deploy.Claims(directory)

	if err != nil {
		return fail(codeInternal, err)
	}

	names := slices.Clone(record.Managed)

	for name := range claims {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}

	slices.Sort(names)

	record.Managed = names

	// A later attempt must recognise every file that this one is about to write.
	if err := writeRecord(marker, *record); err != nil {
		return fail(codeInternal, err)
	}

	source, err := os.OpenRoot(location)

	if err != nil {
		return fail(codeInternal, err)
	}

	defer source.Close()

	target, err := os.OpenRoot(first.Replaced)

	if err != nil {
		return fail(codeInternal, err)
	}

	defer target.Close()

	for _, name := range names {
		if err := replaceManaged(source, target, filepath.FromSlash(name)); err != nil {
			return fail("path_obstructed", fmt.Errorf("prepare %q in the replaced data: %w", name, err))
		}
	}

	return nil
}

// replaceManaged copies one release-owned file, or removes it where the current release has none.
func replaceManaged(source *os.Root, target *os.Root, name string) error {
	info, err := source.Lstat(name)
	absent := errors.Is(err, fs.ErrNotExist) || (err == nil && !info.Mode().IsRegular())

	if err != nil && !absent {
		return err
	}

	clear, err := reachable(target, name)

	if err != nil {
		return err
	}

	if !clear {
		if absent {
			return nil
		}

		return errors.New("something other than a folder is above the path of a file")
	}

	previous, err := target.Lstat(name)

	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	if err == nil {
		if previous.IsDir() {
			if absent {
				return nil
			}

			return errors.New("a folder is at the path of a file")
		}

		if err := target.Remove(name); err != nil {
			return err
		}
	}

	if absent {
		return nil
	}

	if err := copyParents(source, target, name); err != nil {
		return err
	}

	input, err := source.Open(name)

	if err != nil {
		return err
	}

	defer input.Close()

	output, err := target.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)

	if err != nil {
		return err
	}

	_, err = io.Copy(output, input)

	if err := errors.Join(err, output.Close()); err != nil {
		return err
	}

	return copyAccess(target, name, info)
}

// listParents returns the folders above a file, beginning with the outermost.
func listParents(name string) []string {
	var folders []string

	for parent := filepath.Dir(name); parent != "."; parent = filepath.Dir(parent) {
		folders = append(folders, parent)
	}

	slices.Reverse(folders)

	return folders
}

// reachable reports whether only folders are above a file. A link could lead to a file that the restore kept elsewhere.
func reachable(target *os.Root, name string) (bool, error) {
	for _, folder := range listParents(name) {
		info, err := target.Lstat(folder)

		if errors.Is(err, fs.ErrNotExist) {
			return true, nil
		}

		if err != nil {
			return false, err
		}

		if !info.IsDir() {
			return false, nil
		}
	}

	return true, nil
}

// copyParents creates the missing folders above a file with the access that they have in the source.
func copyParents(source *os.Root, target *os.Root, name string) error {
	for _, folder := range listParents(name) {
		_, err := target.Lstat(folder)

		if err == nil {
			continue
		}

		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}

		if err := target.Mkdir(folder, 0o700); err != nil {
			return err
		}

		info, err := source.Lstat(folder)

		if err != nil {
			return err
		}

		if err := copyAccess(target, folder, info); err != nil {
			return err
		}
	}

	return nil
}

func copyAccess(target *os.Root, name string, info fs.FileInfo) error {
	// No application can reach the kept data, so the path cannot change between the check and the assignment.
	if err := tree.Assign(filepath.Join(target.Name(), name), tree.Owner(info)); err != nil {
		return err
	}

	return target.Chmod(name, info.Mode().Perm())
}
