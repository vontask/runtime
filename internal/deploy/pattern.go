package deploy

import (
	"errors"
	"io/fs"
	"slices"
	"strings"

	"github.com/vontask/runtime/internal/release"
)

// matches returns the existing regular files a bounded wildcard setting path matches, sorted in byte order. It never
// follows symbolic links and skips names that Runtime could not own.
func (store *volume) matches(pattern string) ([]string, error) {
	if err := release.CheckSettingPath(pattern); err != nil {
		return nil, err
	}

	found, err := store.collectMatches(strings.Split(pattern, "/"), 0, "")

	if err != nil {
		return nil, err
	}

	slices.Sort(found)

	return found, nil
}

func (store *volume) collectMatches(segments []string, index int, parent string) ([]string, error) {
	segment := segments[index]
	last := index == len(segments)-1

	if release.IsGlobPath(segment) {
		return store.matchSegment(segments, index, parent, last)
	}

	target := segment

	if parent != "" {
		target = parent + "/" + segment
	}

	info, err := store.root.Lstat(target)

	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	if last {
		if info.Mode().IsRegular() && release.CheckPath(target) == nil {
			return []string{target}, nil
		}

		return nil, nil
	}

	if !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
		return nil, nil
	}

	return store.collectMatches(segments, index+1, target)
}

func (store *volume) matchSegment(segments []string, index int, parent string, last bool) ([]string, error) {
	directory := parent

	if directory == "" {
		directory = "."
	}

	entries, err := fs.ReadDir(store.root.FS(), directory)

	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	segment := segments[index]

	names := make([]string, 0, len(entries))

	for _, entry := range entries {
		if release.MatchSettingPath(segment, entry.Name()) {
			names = append(names, entry.Name())
		}
	}

	slices.Sort(names)

	var found []string

	for _, name := range names {
		target := name

		if parent != "" {
			target = parent + "/" + name
		}

		info, err := store.root.Lstat(target)

		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			return nil, err
		}

		if last {
			if info.Mode().IsRegular() && release.CheckPath(target) == nil {
				found = append(found, target)
			}

			continue
		}

		if !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
			continue
		}

		nested, err := store.collectMatches(segments, index+1, target)

		if err != nil {
			return nil, err
		}

		found = append(found, nested...)
	}

	return found, nil
}
