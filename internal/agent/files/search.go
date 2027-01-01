package files

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vontask/runtime/internal/protocol"
)

const (
	// SearchEntryLimit bounds the entries that one search examines.
	SearchEntryLimit = 5000

	// SearchDefaultLimit and SearchMaxLimit bound the matches that one search returns.
	SearchDefaultLimit = 50

	SearchMaxLimit = 200

	// SearchFileBytes bounds the content that one file contributes to a content search.
	SearchFileBytes = 1 << 20

	// SearchTotalBytes bounds the content that one search reads together.
	SearchTotalBytes = 32 << 20

	// SearchTime bounds how long one search runs.
	SearchTime = 10 * time.Second

	searchLineLimit = 3
	searchLineWidth = 200
)

// SearchResult holds what a bounded search found and how much of the folder it examined.
type SearchResult struct {
	Matches   []protocol.FileMatch
	Truncated bool
	Skipped   int
	Scanned   int
}

// Empty reports whether a filter has no condition at all.
func Empty(filter protocol.FileFilter) bool {
	return filter.Name == "" && filter.Content == "" && filter.Kind == "" &&
		filter.MinSize == nil && filter.MaxSize == nil && filter.ModifiedAfter == nil &&
		filter.ModifiedBefore == nil && filter.Managed == nil && filter.Rendered == nil && filter.Drifted == nil
}

// Search walks a folder for entries that match each given filter. It never follows links and leaves out content that
// the session may not reveal.
func (tree *Tree) Search(ctx context.Context, name string, filter protocol.FileFilter) (SearchResult, error) {
	var result SearchResult

	if name == "" {
		name = "."
	}

	if name = path.Clean(name); name != "." {
		if err := checkOld(name); err != nil {
			return result, err
		}
	}

	if Empty(filter) {
		return result, refuse(CodeFilter, "A search needs at least one filter.")
	}

	if err := tree.blocked(name); err != nil {
		return result, err
	}

	if filter.Kind != "" && filter.Kind != "file" && filter.Kind != "folder" {
		return result, refuse(CodeFilter, "A search kind must be file or folder.")
	}

	if filter.MinSize != nil && *filter.MinSize < 0 || filter.MaxSize != nil && *filter.MaxSize < 0 {
		return result, refuse(CodeFilter, "A size bound cannot be negative.")
	}

	if filter.MinSize != nil && filter.MaxSize != nil && *filter.MinSize > *filter.MaxSize {
		return result, refuse(CodeFilter, "The smallest size is larger than the largest size.")
	}

	limit := filter.Limit

	if limit <= 0 {
		limit = SearchDefaultLimit
	}

	if limit > SearchMaxLimit {
		limit = SearchMaxLimit
	}

	opened, err := tree.enter(name, false)

	if err != nil {
		return result, err
	}

	defer opened.close()

	owned, err := tree.claims()

	if err != nil {
		return result, err
	}

	limited, cancel := context.WithTimeout(ctx, SearchTime)

	defer cancel()

	scan := &searchScan{
		ctx: limited, tree: tree, owned: owned, filter: filter, limit: limit, root: name,
		lowerName: strings.ToLower(filter.Name), lowerContent: strings.ToLower(filter.Content),
	}

	err = scan.walk(opened.root, name)

	switch {
	case err == nil:
	case errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil:
		scan.result.Truncated = true
	case ctx.Err() != nil:
		return SearchResult{}, ctx.Err()
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		scan.result.Truncated = true
	default:
		return result, translate(err)
	}

	return scan.result, nil
}

// searchScan carries the bounds and findings of one search.
type searchScan struct {
	ctx          context.Context
	tree         *Tree
	owned        claims
	filter       protocol.FileFilter
	lowerName    string
	lowerContent string
	limit        int
	root         string
	bytesRead    int64
	result       SearchResult
}

func (scan *searchScan) stop() bool {
	return scan.result.Truncated || len(scan.result.Matches) >= scan.limit || scan.ctx.Err() != nil
}

func (scan *searchScan) offers(entry protocol.FileEntry) bool {
	filter := scan.filter

	if filter.Kind != "" && entry.Kind != filter.Kind {
		return false
	}

	if filter.Name != "" && !strings.Contains(strings.ToLower(entry.Name), scan.lowerName) {
		return false
	}

	if filter.MinSize != nil && entry.Size < *filter.MinSize {
		return false
	}

	if filter.MaxSize != nil && entry.Size > *filter.MaxSize {
		return false
	}

	if filter.ModifiedAfter != nil && entry.ModifiedAt.Before(*filter.ModifiedAfter) {
		return false
	}

	if filter.ModifiedBefore != nil && entry.ModifiedAt.After(*filter.ModifiedBefore) {
		return false
	}

	if filter.Managed != nil && entry.Managed != *filter.Managed {
		return false
	}

	if filter.Rendered != nil && entry.Rendered != *filter.Rendered {
		return false
	}

	if filter.Drifted != nil && entry.Drifted != *filter.Drifted {
		return false
	}

	return true
}

func (scan *searchScan) add(entry protocol.FileEntry, location string, lines []protocol.FileLine) {
	shown := location

	if scan.root != "." {
		shown = strings.TrimPrefix(location, scan.root+"/")
	}

	scan.result.Matches = append(scan.result.Matches, protocol.FileMatch{Path: shown, Entry: entry, Lines: lines})

	if len(scan.result.Matches) >= scan.limit {
		scan.result.Truncated = true
	}
}

func (scan *searchScan) walk(directory *os.Root, location string) error {
	if err := scan.ctx.Err(); err != nil {
		return err
	}

	if scan.stop() {
		return nil
	}

	if scan.result.Scanned >= SearchEntryLimit {
		scan.result.Truncated = true

		return nil
	}

	remaining := SearchEntryLimit - scan.result.Scanned
	names, more, err := readNames(directory, max(remaining, 1))

	if err != nil {
		return err
	}

	slices.Sort(names)

	for _, name := range names {
		if err := scan.ctx.Err(); err != nil {
			return err
		}

		if scan.stop() {
			return nil
		}

		if scan.result.Scanned >= SearchEntryLimit {
			scan.result.Truncated = true

			return nil
		}

		child := path.Join(location, name)

		if scan.tree.hidden(child) {
			scan.result.Skipped++

			continue
		}

		scan.result.Scanned++

		info, err := directory.Lstat(name)

		if errors.Is(err, fs.ErrNotExist) {
			scan.result.Scanned--

			continue
		}

		if err != nil {
			return err
		}

		entry := scan.tree.describe(info, child, scan.owned)

		if info.IsDir() {
			if scan.filter.Content == "" && scan.offers(entry) {
				scan.add(entry, child, nil)
			}

			if scan.stop() {
				return nil
			}

			next, err := descend(directory, name, false)

			if err != nil {
				var refusal *Refusal

				// The entry vanished or became something that must not be followed.
				if errors.As(err, &refusal) && refusal.Code == CodeMissing {
					continue
				}

				if errors.As(err, &refusal) {
					scan.result.Skipped++

					continue
				}

				return err
			}

			err = scan.walk(next, child)
			_ = next.Close()

			if err != nil {
				return err
			}

			continue
		}

		if !info.Mode().IsRegular() {
			if scan.filter.Content != "" {
				scan.result.Skipped++
			}

			continue
		}

		if !scan.offers(entry) {
			continue
		}

		if scan.filter.Content == "" {
			scan.add(entry, child, nil)

			continue
		}

		protected := entry.Rendered || scan.tree.identifies(scan.owned, info)

		if protected && !scan.tree.options.Reveal {
			scan.result.Skipped++

			continue
		}

		lines, err := scan.lines(directory, name, info, child)

		if err != nil {
			return err
		}

		if len(lines) > 0 {
			scan.add(entry, child, lines)
		}
	}

	if more {
		scan.result.Truncated = true
	}

	return nil
}

func (scan *searchScan) lines(
	directory *os.Root,
	name string,
	info fs.FileInfo,
	child string,
) ([]protocol.FileLine, error) {
	remaining := SearchTotalBytes - scan.bytesRead

	if remaining <= 0 {
		scan.result.Truncated = true

		return nil, nil
	}

	file, current, err := openFile(directory, name)

	if err != nil {
		if scan.ctx.Err() != nil {
			return nil, scan.ctx.Err()
		}

		var refusal *Refusal

		if errors.As(err, &refusal) && refusal.Code == CodeSecret {
			scan.result.Skipped++
		}

		return nil, nil
	}

	defer file.Close()

	if _, err := scan.tree.vet(child, file, current); err != nil {
		var refusal *Refusal

		if scan.ctx.Err() != nil {
			return nil, scan.ctx.Err()
		}

		if errors.As(err, &refusal) && refusal.Code == CodeSecret {
			scan.result.Skipped++
		}

		return nil, nil
	}

	allowance := min(int64(SearchFileBytes), remaining)
	content, err := io.ReadAll(contextual{scan.ctx, io.LimitReader(file, allowance)})

	if err != nil {
		if scan.ctx.Err() != nil {
			return nil, scan.ctx.Err()
		}

		return nil, nil
	}

	scan.bytesRead += int64(len(content))

	if scan.bytesRead >= SearchTotalBytes {
		scan.result.Truncated = true
	}

	return matchingLines(string(content), scan.lowerContent), nil
}

func matchingLines(content string, lower string) []protocol.FileLine {
	var found []protocol.FileLine

	for index, line := range strings.Split(content, "\n") {
		line = strings.TrimSuffix(line, "\r")

		if !strings.Contains(strings.ToLower(line), lower) {
			continue
		}

		found = append(found, protocol.FileLine{Number: index + 1, Text: shortLine(line)})

		if len(found) == searchLineLimit {
			break
		}
	}

	return found
}

func shortLine(line string) string {
	if len(line) <= searchLineWidth {
		return line
	}

	line = line[:searchLineWidth]

	for !utf8.ValidString(line) && len(line) > 0 {
		line = line[:len(line)-1]
	}

	return line
}
