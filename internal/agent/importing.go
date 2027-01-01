package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vontask/runtime/internal/agent/files"
	"github.com/vontask/runtime/internal/deploy"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/tree"
)

const (
	codeImporting = "instance_importing"

	codeForbidden = "source_refused"

	codeVanished = "source_missing"

	codeAltered = "source_changed"

	codeMismatch = "tree_invalid"

	codeCrowded = "data_occupied"

	codeOwnerless = "owner_unknown"

	codeUnassignable = "owner_unassignable"

	codeReceived = "import_completed"

	// importsDirectory holds the copies of unfinished imports, beside the files of the instance.
	importsDirectory = "imports"

	// heralding is how often a long pass reports its progress.
	heralding = 30 * time.Second
)

// Identifier is a provider that knows the user an image names for its processes.
type Identifier interface {
	Identify(ctx context.Context, image string) (string, error)
}

// received is a finished import. A later attempt at its last operation returns the same result.
type received struct {
	ID string `json:"id,omitempty"`

	Result protocol.Imported `json:"result"`
}

// endures reports whether an operation may act on an instance whose import has not finished.
func endures(kind protocol.Kind) bool {
	switch kind {
	case protocol.KindImport, protocol.KindStop, protocol.KindRemove, protocol.KindErase:
		return true
	default:
		return false
	}
}

// checkImports refuses roots that are not plain absolute directories or that overlap with the agent's own data.
func checkImports(roots []string, directory string) error {
	for _, root := range roots {
		if !filepath.IsAbs(root) || filepath.Clean(root) != root {
			return fmt.Errorf("the import root %q must be an absolute path without . or .. in it", root)
		}

		if intersects(root, directory) {
			return fmt.Errorf("the import root %q overlaps with the agent's data directory", root)
		}
	}

	return nil
}

func intersects(first string, second string) bool {
	return first == second || beneath(first, second) != "" || beneath(second, first) != ""
}

// beneath returns the path of a directory relative to one above it, or nothing when it is not inside.
func beneath(root string, name string) string {
	relative, err := filepath.Rel(root, name)

	if err != nil || relative == "." || !filepath.IsLocal(relative) {
		return ""
	}

	return relative
}

// openSource opens a directory beneath one of the configured roots. The root confines the lookup, so a link on the way
// cannot lead outside it.
func (agent *Agent) openSource(name string) (*os.Root, error) {
	if !filepath.IsAbs(name) || filepath.Clean(name) != name {
		return nil, fail(codeForbidden, errors.New("the source must be an absolute path without . or .. in it"))
	}

	for _, permitted := range agent.settings.Imports {
		relative := beneath(permitted, name)

		if relative == "" {
			continue
		}

		// The data directory may have been reached through a link when the settings were checked.
		if err := agent.separate(permitted); err != nil {
			return nil, err
		}

		root, err := os.OpenRoot(permitted)

		if err != nil {
			return nil, fail(codeVanished, fmt.Errorf("open the import root: %w", err))
		}

		source, err := root.OpenRoot(relative)

		_ = root.Close()

		if errors.Is(err, fs.ErrNotExist) {
			return nil, fail(codeVanished, errors.New("the source does not exist"))
		}

		if err != nil {
			return nil, fail(codeForbidden, fmt.Errorf("open the source: %w", err))
		}

		return source, nil
	}

	return nil, fail(
		codeForbidden, errors.New("the source is not beneath a directory that this machine's administrator allows"),
	)
}

func (agent *Agent) separate(permitted string) error {
	root, err := filepath.EvalSymlinks(permitted)

	if err != nil {
		return fail(codeVanished, fmt.Errorf("resolve the import root: %w", err))
	}

	own, err := filepath.EvalSymlinks(agent.settings.Directory)

	if err != nil {
		return fail(codeInternal, err)
	}

	if intersects(root, own) {
		return fail(codeForbidden, errors.New("the import root overlaps with the agent's data directory"))
	}

	return nil
}

// importPaths names what an import keeps on the machine.
type importPaths struct {
	job string

	// staging holds the copy below the prefix that the tree gives it.
	staging string

	prefix string

	copy string

	// outcome describes a verified copy that is about to be put in place.
	outcome string

	swap restorePaths
}

func (item *instance) locateImport(request *protocol.Import) importPaths {
	job := filepath.Join(item.directory, importsDirectory, request.ID)
	found := importPaths{
		job: job, staging: filepath.Join(job, "staging"), prefix: "files", outcome: filepath.Join(job, "outcome.json"),
		swap: locateRestore(filepath.Join(item.directory, restoresDirectory), request.ID),
	}

	if request.Volume != "" {
		found.prefix = "volumes/" + request.Volume
	}

	found.copy = filepath.Join(found.staging, filepath.FromSlash(found.prefix))

	return found
}

// importData carries out one pass of an import.
func (task *errand) importData() error {
	request := task.operation.Import

	if request == nil || !identifier.MatchString(request.ID) || !release.ValidUser(request.Owner) ||
		(request.Volume != "" && !release.ValidVolume(request.Volume)) ||
		slices.ContainsFunc(request.Exclude, func(pattern string) bool { return !protocol.ValidPattern(pattern) }) {
		return fail(codeInvalid, errors.New("the operation does not describe an import"))
	}

	if !hasCapability(task.provider, protocol.CapabilityVolumes) ||
		hasCapability(task.provider, protocol.CapabilityDirectory) {
		return fail(codeUnsupported, errors.New("only instances whose files this agent keeps can receive an import"))
	}

	settled := task.item.settlement()
	paths := task.item.locateImport(request)

	if request.Pass == protocol.PassDiscard {
		return task.discardImport(request, paths)
	}

	if settled.Received.ID == request.ID {
		task.imported = &settled.Received.Result

		return nil
	}

	if settled.Held {
		return fail("instance_moving", errors.New("the instance is being moved to another machine"))
	}

	if settled.Importing != "" && settled.Importing != request.ID {
		return fail(codeImporting, errors.New("another import into the instance has not finished"))
	}

	// An earlier attempt was interrupted after the copy had taken its place.
	if placed, err := pathExists(paths.swap.marker); err != nil {
		return fail(codeInternal, err)
	} else if placed {
		return task.completeImport(request, paths)
	}

	switch request.Pass {
	case protocol.PassCopy, protocol.PassFinal:
		return task.receiveData(request, paths)
	default:
		return fail(codeInvalid, fmt.Errorf("unknown import pass %q", request.Pass))
	}
}

// receiveData copies the source beside the instance's data. The final pass then puts the copy in its place.
func (task *errand) receiveData(request *protocol.Import, paths importPaths) error {
	workload, err := task.inspectTarget(request)

	if err != nil {
		return err
	}

	location, err := task.agent.location(task.item, request.Volume)

	if err != nil {
		return fail(codeProvider, err)
	}

	claims, err := task.agent.claims(task.item, request.Volume)

	if err != nil {
		return fail(codeInternal, err)
	}

	if err := checkVacancy(location, claims, request.Replace); err != nil {
		return err
	}

	owner, err := task.identify(request, workload, location)

	if err != nil {
		return err
	}

	source, err := task.agent.openSource(request.Path)

	if err != nil {
		return err
	}

	defer source.Close()

	// The record comes before the copy, so that nothing can start the application from here on.
	settled := task.item.settlement()
	settled.Importing = request.ID
	settled.Running = false

	if err := task.item.persist(settled); err != nil {
		return fail(codeInternal, err)
	}

	if err := os.MkdirAll(paths.staging, 0o700); err != nil {
		return fail(codeInternal, err)
	}

	heralded := task.agent.clock.Elapsed()

	mirror := tree.Mirror{
		Source: source, Destination: paths.staging, Prefix: paths.prefix, Owner: owner,
		Final: request.Pass == protocol.PassFinal,
		Skip:  newSieve(request.Exclude, claims).skip,
		Admit: func(total int64, missing int64) error { return admitImport(workload, request, paths, total, missing) },
		Report: func(done int64, total int64) {
			if now := task.agent.clock.Elapsed(); now-heralded >= heralding {
				heralded = now

				task.journey.record("import", fmt.Sprintf("Went through %d of %d MiB.", done>>20, total>>20))
			}
		},
	}

	task.journey.record("import", "Listing the source.")

	tally, err := mirror.Run(task.soft)

	if err != nil {
		return task.explainImport(err)
	}

	task.imported = &protocol.Imported{
		Entries: int64(len(tally.Header.Entries)), Bytes: tally.Bytes, Copied: tally.Copied, Unsettled: tally.Unsettled,
		ListDigest: tally.Header.ListDigest,
	}

	task.journey.record("import", fmt.Sprintf(
		"The pass copied %d of %d bytes and left %d entries that changed meanwhile.", tally.Copied, tally.Bytes,
		tally.Unsettled,
	))

	if !mirror.Final {
		return task.begin()
	}

	if err := task.agent.trip("import:verified"); err != nil {
		return fail(codeInternal, err)
	}

	return task.placeImport(request, paths, location, claims)
}

// inspectTarget returns the workload of the stopped instance and refuses one that cannot receive the data.
func (task *errand) inspectTarget(request *protocol.Import) (release.Workload, error) {
	if err := task.healthy(); err != nil {
		return release.Workload{}, err
	}

	engine, err := task.agent.open(task.item)

	if err != nil {
		return release.Workload{}, task.interpret(codeInternal, err)
	}

	// The engine keeps the live directory open, which would prevent its replacement on some systems.
	defer engine.Close()

	current, err := engine.Active()

	if err != nil {
		return release.Workload{}, task.interpret(codeInternal, err)
	}

	workload, err := engine.Workload(current)

	if err != nil {
		return release.Workload{}, task.interpret(codeInternal, err)
	}

	if request.Volume != "" {
		if err := task.mounts(engine, request.Volume); err != nil {
			return release.Workload{}, err
		}
	}

	observation, err := task.provider.Observe(task.soft, task.item.id)

	if err != nil {
		return release.Workload{}, task.interpret(codeProvider, err)
	}

	if observation.running() || task.item.settlement().Running {
		return release.Workload{}, fail(codeRunning, errors.New("the instance has to be stopped to receive an import"))
	}

	return workload, nil
}

// claims lists the live files that belong to Runtime. Volumes have none.
func (agent *Agent) claims(item *instance, volume string) (map[string]bool, error) {
	if volume != "" {
		return nil, nil
	}

	return deploy.Claims(item.directory)
}

// checkVacancy refuses a place that holds anything but files of the release, unless the request allows to replace it.
func checkVacancy(location string, claims map[string]bool, replace bool) error {
	if replace {
		return nil
	}

	err := filepath.WalkDir(location, func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}

		relative, err := filepath.Rel(location, name)

		if err != nil || entry.IsDir() || claims[filepath.ToSlash(relative)] {
			return err
		}

		return fail(codeCrowded, fmt.Errorf(
			"the instance already has %q, and the request does not allow its data to be replaced", relative,
		))
	})

	var problem *trouble

	if err == nil || errors.Is(err, fs.ErrNotExist) || errors.As(err, &problem) {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}

		return err
	}

	return fail(codeInternal, err)
}

// identify returns the user that the application runs as, in the form that the tree expects. It is empty for an agent
// that cannot assign owners, which only accepts an application that can use the agent's own files.
func (task *errand) identify(request *protocol.Import, workload release.Workload, location string) (string, error) {
	self := os.Geteuid()

	// The user is negative on Windows, where files have no numeric owner.
	if self < 0 {
		return "", nil
	}

	user := request.Owner

	if user == "" {
		user = workload.User
	}

	if user == "" {
		identifier, able := task.provider.(Identifier)

		if able {
			named, err := identifier.Identify(task.soft, workload.Image)

			if err != nil {
				return "", fail(codeOwnerless, fmt.Errorf("the image's user is unknown, so name an owner: %w", err))
			}

			// An image that names nobody runs as root.
			user = named

			if user == "" {
				user = "0"
			}
		} else if info, err := os.Lstat(location); err == nil {
			user = tree.Owner(info)
		}
	}

	if user == "" || !release.ValidUser(user) {
		return "", fail(codeOwnerless, fmt.Errorf(
			"the image runs as %q, whose number only the image knows, so name an owner such as 1000:1000", user,
		))
	}

	if self > 0 {
		return "", checkOwner(user, request.Owner != "", self, os.Getegid())
	}

	// Docker runs a bare user number in the root group unless the image lists another one.
	if !strings.Contains(user, ":") {
		user += ":0"
	}

	return user, nil
}

// checkOwner refuses a copy whose application could not write to it, because an agent without root leaves every file to
// itself. A container that runs as root can use them too. An owner that the request names has to match exactly.
func checkOwner(user string, requested bool, self int, circle int) error {
	name, group, grouped := strings.Cut(user, ":")

	if !requested && isRoot(user) {
		return nil
	}

	if name == strconv.Itoa(self) && (!requested || !grouped || group == strconv.Itoa(circle)) {
		return nil
	}

	return fail(codeUnassignable, fmt.Errorf(
		"the agent runs as user %d and only root can give files to %s, so run the agent as root", self, user,
	))
}

// sieve decides which entries of the source stay behind.
type sieve struct {
	patterns []string

	claims map[string]bool

	// folders are above a file of the release, so nothing else may be at their paths.
	folders map[string]bool
}

func newSieve(patterns []string, claims map[string]bool) *sieve {
	folders := map[string]bool{}

	for name := range claims {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			folders[parent] = true
		}
	}

	return &sieve{patterns: patterns, claims: claims, folders: folders}
}

func (sieve *sieve) skip(name string, folder bool) (bool, error) {
	if slices.ContainsFunc(sieve.patterns, func(pattern string) bool { return protocol.MatchPath(pattern, name) }) {
		return true, nil
	}

	// Runtime keeps files of its own under such names while it replaces others.
	if reservedPath(name) {
		return true, nil
	}

	if _, owned := sieve.claims[name]; owned {
		if folder {
			return false, fail("path_obstructed", fmt.Errorf("%q is a folder in the source and a file in the release", name))
		}

		return true, nil
	}

	if sieve.folders[name] && !folder {
		return false, fail("path_obstructed", fmt.Errorf("%q is a file in the source and a folder in the release", name))
	}

	return false, nil
}

// admitImport refuses a copy that the instance may not store or that the machine has no space for.
func admitImport(workload release.Workload, request *protocol.Import, paths importPaths, total, missing int64) error {
	limit := workload.Limits.DiskBytes

	for _, volume := range workload.Volumes {
		if volume.Name == request.Volume && volume.SizeBytes > 0 && (limit == 0 || volume.SizeBytes < limit) {
			limit = volume.SizeBytes
		}
	}

	if limit > 0 && total > limit {
		return fail(codeExceeded, fmt.Errorf("the source holds %d bytes, and the instance may store %d", total, limit))
	}

	spare, err := files.Spare(paths.job)

	if err != nil {
		return fail(codeInternal, err)
	}

	if missing > spare {
		return fail(codeSpace, fmt.Errorf("the copy needs %d more bytes, and the machine can spare %d", missing, spare))
	}

	return nil
}

func (task *errand) explainImport(err error) error {
	var problem *trouble

	switch {
	case task.soft.Err() != nil:
		return context.Cause(task.soft)
	case errors.As(err, &problem):
		return err
	case errors.Is(err, tree.ErrInvalid):
		return fail(codeMismatch, err)
	case errors.Is(err, tree.ErrChanged):
		return fail(codeAltered, fmt.Errorf("the source is still in use: %w", err))
	case errors.Is(err, tree.ErrRefused):
		return fail(codeForbidden, err)
	default:
		return fail(codeInternal, err)
	}
}

// placeImport exchanges the instance's data for the verified copy. The exchange is journalled like that of a restore,
// so recovery finishes or reverts it.
func (task *errand) placeImport(
	request *protocol.Import,
	paths importPaths,
	location string,
	claims map[string]bool,
) error {
	if len(claims) > 0 {
		if err := carryClaims(location, paths.copy, claims); err != nil {
			return fail("path_obstructed", err)
		}
	}

	if err := writeRecord(paths.outcome, task.imported); err != nil {
		return fail(codeInternal, err)
	}

	existed, err := pathExists(location)

	if err != nil {
		return fail(codeInternal, err)
	}

	if err := os.MkdirAll(filepath.Dir(location), 0o700); err != nil {
		return fail(codeInternal, err)
	}

	if err := os.MkdirAll(filepath.Dir(paths.swap.journal), 0o700); err != nil {
		return fail(codeInternal, err)
	}

	if err := task.begin(); err != nil {
		return err
	}

	plan := restorePlan{RestoreID: request.ID, Entries: []swapEntry{{
		Target: location, Staging: paths.copy, Replaced: location + suffixReplaced + request.ID, HadTarget: existed,
	}}}

	if err := writeRecord(paths.swap.journal, plan); err != nil {
		return fail(codeInternal, err)
	}

	err = task.agent.trip("import:journalled")

	if err == nil {
		err = swapRestore(&plan, paths.swap.journal)
	}

	if err == nil {
		err = sealRestore(plan, paths.swap)
	}

	if err != nil {
		// A journal that is still here is finished by recovery before anything else happens to the instance.
		task.item.update(func() { task.item.recovered = false })

		return fail(codeInternal, err)
	}

	if err := task.agent.trip("import:placed"); err != nil {
		return fail(codeInternal, err)
	}

	return task.completeImport(request, paths)
}

// carryClaims puts the current files of the release into the copy. The source had no say in them.
func carryClaims(location string, staging string, claims map[string]bool) error {
	live, err := os.OpenRoot(location)

	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}

	defer live.Close()

	target, err := os.OpenRoot(staging)

	if err != nil {
		return err
	}

	defer target.Close()

	for name := range claims {
		if err := replaceManaged(live, target, filepath.FromSlash(name)); err != nil {
			return fmt.Errorf("keep %q of the release: %w", name, err)
		}
	}

	return nil
}

// completeImport frees the instance once the copy is in place, and deletes what it replaced.
func (task *errand) completeImport(request *protocol.Import, paths importPaths) error {
	var outcome protocol.Imported

	if err := readRecord(paths.outcome, &outcome); err != nil {
		return fail(codeInternal, err)
	}

	if !task.begun {
		if err := task.begin(); err != nil {
			return err
		}
	}

	// What was replaced goes first. The instance stays blocked until then, so nobody loses track of it.
	if err := task.agent.scrap(task.item, request.ID); err != nil {
		return fail(codeInternal, err)
	}

	settled := task.item.settlement()
	settled.Importing = ""
	settled.Received = received{ID: request.ID, Result: outcome}

	if err := task.item.persist(settled); err != nil {
		return fail(codeInternal, err)
	}

	if err := errors.Join(os.Remove(paths.swap.marker), os.RemoveAll(paths.job)); err != nil {
		task.agent.logger.Warn("Cleaning up after an import failed.", "instance", task.item.id, "error", err)
	}

	task.imported = &outcome
	task.journey.record("import", "The verified copy is in place.")

	return nil
}

// discardImport deletes the copy. An import whose copy is already in place finishes instead.
func (task *errand) discardImport(request *protocol.Import, paths importPaths) error {
	settled := task.item.settlement()

	if settled.Received.ID == request.ID {
		task.imported = &settled.Received.Result

		return fail(codeReceived, errors.New("the import had already finished, so there is nothing to discard"))
	}

	if unfinished, err := pathExists(paths.swap.journal); err != nil || unfinished {
		return fail(codeUnfinished, errors.Join(err, errors.New("the copy is neither in place nor back")))
	}

	placed, err := pathExists(paths.swap.marker)

	if err != nil {
		return fail(codeInternal, err)
	}

	// Once the replaced data may be partly deleted, only the verified copy is complete.
	if placed {
		return task.completeDiscard(request, paths)
	}

	if err := task.begin(); err != nil {
		return err
	}

	if err := os.RemoveAll(paths.job); err != nil {
		return fail(codeInternal, err)
	}

	if settled.Importing == request.ID {
		settled.Importing = ""

		if err := task.item.persist(settled); err != nil {
			return fail(codeInternal, err)
		}
	}

	task.journey.record("import", "Deleted the copy. The instance's own data is as it was.")

	return nil
}

// completeDiscard finishes an import that was interrupted after the exchange and reports that it can no longer be
// discarded.
func (task *errand) completeDiscard(request *protocol.Import, paths importPaths) error {
	if err := task.completeImport(request, paths); err != nil {
		return err
	}

	return fail(codeReceived, errors.New("the verified copy was already in place, so the import finished instead"))
}
