package files

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"slices"
	"time"

	"github.com/vontask/runtime/internal/discovery"
	"github.com/vontask/runtime/internal/release"
)

const (
	// stint is how long a search works before it rests as long, so that it never takes more than half of one processor
	// or keeps a disk busy.
	stint = 40 * time.Millisecond

	// private is the folder that Runtime keeps for itself beside live files.
	private = ".runtime"
)

var errExpired = errors.New("the search took too long")

// Bounds limits one search.
type Bounds struct {
	// Entries counts everything that was looked at, whether or not a rule covers it.
	Entries int

	Folders int

	Depth int

	Time time.Duration
}

// Search visits files without following links. A search is used once.
type Search struct {
	Bounds Bounds

	// Enter decides about each folder before it is opened.
	Enter func(folder string) bool

	// Yield ends the search early when it returns an error.
	Yield func() error

	began  time.Time
	rested time.Time
}

// Found is one regular file, or a folder with a game world.
type Found struct {
	Path string

	// Info describes the file, or the file that makes the folder a world.
	Info fs.FileInfo

	World bool

	parent *os.Root
}

// Open opens the file, and only during the visit.
func (found Found) Open() (*os.File, fs.FileInfo, error) {
	return openFile(found.parent, path.Base(found.Path))
}

// Walk visits every file that the search reaches, the folders nearest to the top first. It returns the limit that kept
// it from seeing everything, or nothing.
func (tree *Tree) Walk(ctx context.Context, search *Search, visit func(found Found) error) (string, error) {
	search.began = time.Now()
	search.rested = search.began

	limit := ""
	remaining := search.Bounds.Entries

	mark := func(reason string) {
		if limit == "" {
			limit = reason
		}
	}

	type step struct {
		path string

		depth int
	}

	pending := []step{{path: "."}}

	for count := 0; len(pending) > 0; count++ {
		next := pending[0]
		pending = pending[1:]

		if count == search.Bounds.Folders {
			mark(discovery.LimitFolders)

			break
		}

		children, seen, err := tree.look(ctx, search, next.path, remaining, visit)

		switch {
		case errors.Is(err, errExpired):
			return discovery.LimitTime, nil
		case errors.Is(err, errUnreadable):
			mark(discovery.LimitUnreadable)
		case errors.Is(err, errCrowdedFolder):
			mark(discovery.LimitFiles)

			return limit, nil
		case err != nil:
			return limit, err
		}

		remaining -= seen

		for _, child := range children {
			if next.depth == search.Bounds.Depth {
				mark(discovery.LimitDepth)

				break
			}

			pending = append(pending, step{path: child, depth: next.depth + 1})
		}
	}

	return limit, nil
}

var (
	errUnreadable = errors.New("the folder cannot be read")

	errCrowdedFolder = errors.New("there are too many entries")
)

// look visits the files of one folder and returns the folders to continue with, and how many entries there were.
func (tree *Tree) look(
	ctx context.Context,
	search *Search,
	name string,
	limit int,
	visit func(found Found) error,
) ([]string, int, error) {
	if err := search.Rest(ctx); err != nil {
		return nil, 0, err
	}

	opened, err := tree.enter(name, false)

	var refusal *Refusal

	// The folder was deleted or replaced since its parent was read.
	if errors.As(err, &refusal) {
		return nil, 0, nil
	}

	if err != nil {
		return nil, 0, errUnreadable
	}

	defer opened.close()

	if limit <= 0 {
		return nil, 0, errCrowdedFolder
	}

	names, truncated, err := readNames(opened.root, limit)

	if err != nil {
		return nil, 0, errUnreadable
	}

	if world := findWorld(opened.root, name, names); world != nil {
		return nil, len(names), visit(Found{Path: name, Info: world, World: true})
	}

	slices.Sort(names)

	var folders []string

	for _, item := range names {
		if err := search.Rest(ctx); err != nil {
			return nil, len(names), err
		}

		full := path.Join(name, item)

		// Nothing else could be written by a release.
		if (name == "." && same(item, private)) || release.CheckPath(full) != nil {
			continue
		}

		info, err := opened.root.Lstat(item)

		if err != nil {
			continue
		}

		if info.IsDir() {
			if search.Enter(full) {
				folders = append(folders, full)
			}

			continue
		}

		if !info.Mode().IsRegular() {
			continue
		}

		if err := visit(Found{Path: full, Info: info, parent: opened.root}); err != nil {
			return nil, len(names), err
		}
	}

	if truncated {
		return folders, len(names), errCrowdedFolder
	}

	return folders, len(names), nil
}

// findWorld describes the file that makes a folder a game world. The live directory itself is never one entry.
func findWorld(directory *os.Root, name string, names []string) fs.FileInfo {
	if name == "." {
		return nil
	}

	index := slices.IndexFunc(names, func(item string) bool { return same(item, discovery.WorldFile) })

	if index < 0 {
		return nil
	}

	info, err := directory.Lstat(names[index])

	if err != nil || !info.Mode().IsRegular() {
		return nil
	}

	return info
}

// Rest keeps the search slow and within its time. Whoever reads a large file during a visit calls it as well.
func (search *Search) Rest(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	now := time.Now()

	if now.Sub(search.began) > search.Bounds.Time {
		return errExpired
	}

	if now.Sub(search.rested) < stint {
		return nil
	}

	if search.Yield != nil {
		if err := search.Yield(); err != nil {
			return err
		}
	}

	timer := time.NewTimer(stint)

	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
	}

	search.rested = time.Now()

	return nil
}
