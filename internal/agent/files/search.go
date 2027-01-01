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

	"github.com/vontask/runtime/internal/filesearch"
	"github.com/vontask/runtime/internal/protocol"
)

// searchLineWidth bounds the text that is returned of one line.
const searchLineWidth = 200

// SearchResult holds what a bounded search found and how much of the folder it examined.
type SearchResult struct {
	Matches []protocol.FileMatch

	Scanned int

	Report protocol.SearchReport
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

	limits := protocol.SearchLimits{}

	// An older server sends only the number of results, of which it allows 200.
	if filter.Limits == nil {
		limits.Results = int64(min(max(filter.Limit, 0), 200))
	} else {
		limits = *filter.Limits
	}

	// A server may allow more than it asked for here, or may be wrong. The ceiling holds in either case.
	limits, _ = filesearch.Settle(limits, filesearch.Usual(), filesearch.Ceiling())

	scan := &searchScan{tree: tree, filter: filter, limits: limits, root: name}

	if err := scan.compile(); err != nil {
		return result, err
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

	limited, cancel := context.WithTimeout(ctx, time.Duration(limits.Seconds)*time.Second)

	defer cancel()

	scan.ctx, scan.owned = limited, owned

	err = scan.walk(opened.root, name)

	// Whoever cancelled the search receives nothing.
	if ctx.Err() != nil {
		return result, ctx.Err()
	}

	if limited.Err() != nil {
		scan.halt(filesearch.LimitSeconds)
	} else if err != nil {
		return result, translate(err)
	}

	scan.result.Report.Limits = limits

	return scan.result, nil
}

// searchScan carries the bounds and findings of one search.
type searchScan struct {
	ctx context.Context

	tree *Tree

	owned claims

	filter protocol.FileFilter

	limits protocol.SearchLimits

	// name and content are nil without such a filter.
	name *filesearch.Pattern

	content *filesearch.Pattern

	root string

	// visited counts every entry that was looked at, also one that a rule hides.
	visited int64

	halted bool

	result SearchResult
}

func (scan *searchScan) compile() error {
	filter := scan.filter

	var err error

	if filter.Name != "" {
		if scan.name, err = filesearch.Compile(filter.Name, filter.NameRegex, filter.CaseSensitive); err != nil {
			return refuse(CodeFilter, "Name: %s.", err)
		}
	}

	if filter.Content != "" {
		if scan.content, err = filesearch.Compile(filter.Content, filter.ContentRegex, filter.CaseSensitive); err != nil {
			return refuse(CodeFilter, "Content: %s.", err)
		}
	}

	return nil
}

// limit records which bound kept the search from seeing everything.
func (scan *searchScan) limit(name string) {
	report := &scan.result.Report

	if !slices.Contains(report.LimitedBy, name) {
		report.LimitedBy = append(report.LimitedBy, name)
	}
}

// halt ends the search at a bound.
func (scan *searchScan) halt(name string) {
	scan.limit(name)

	scan.halted = true
}

func (scan *searchScan) ended() bool {
	return scan.halted || scan.ctx.Err() != nil
}

// skip counts an entry that could not be examined, unless it has vanished.
func (scan *searchScan) skip(err error) {
	skips := &scan.result.Report.Skips

	var refusal *Refusal

	if !errors.As(translate(err), &refusal) {
		skips.Unreadable++

		return
	}

	switch refusal.Code {
	case CodeMissing:
	case CodeSecret:
		skips.Secret++
	case CodeProtected:
		skips.Protected++
	case CodeLink:
		skips.Link++
	case CodeSpecial:
		skips.Special++
	default:
		skips.Unreadable++
	}
}

func (scan *searchScan) offers(entry protocol.FileEntry) bool {
	filter := scan.filter

	if filter.Kind != "" && entry.Kind != filter.Kind {
		return false
	}

	if scan.name != nil && !scan.name.Match(scan.ctx, entry.Name) {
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

// add keeps a match. One match beyond the limit ends the search, so that a search that found exactly as many as allowed
// does not look incomplete.
func (scan *searchScan) add(match protocol.FileMatch, location string) {
	if int64(len(scan.result.Matches)) >= scan.limits.Results {
		scan.halt(filesearch.LimitResults)

		return
	}

	match.Path = location

	if scan.root != "." {
		match.Path = strings.TrimPrefix(location, scan.root+"/")
	}

	scan.result.Matches = append(scan.result.Matches, match)
}

// walk fails only for a folder that it cannot list.
func (scan *searchScan) walk(directory *os.Root, location string) error {
	names, more, err := readNames(directory, int(max(scan.limits.Entries-scan.visited, 1)))

	if err != nil {
		return err
	}

	slices.Sort(names)

	for _, name := range names {
		if scan.ended() {
			break
		}

		if scan.visited >= scan.limits.Entries {
			scan.halt(filesearch.LimitEntries)

			break
		}

		scan.visited++

		child := path.Join(location, name)

		if scan.tree.hidden(child) {
			scan.result.Report.Skips.Protected++

			continue
		}

		info, err := directory.Lstat(name)

		if err != nil {
			scan.skip(err)

			continue
		}

		scan.result.Scanned++

		scan.examine(directory, info, child)
	}

	if more && !scan.ended() {
		scan.halt(filesearch.LimitEntries)
	}

	return nil
}

func (scan *searchScan) examine(directory *os.Root, info fs.FileInfo, location string) {
	entry := scan.tree.describe(info, location, scan.owned)

	if info.IsDir() {
		if scan.content == nil && scan.offers(entry) {
			scan.add(protocol.FileMatch{Entry: entry}, location)
		}

		if !scan.halted {
			scan.enter(directory, info.Name(), location)
		}

		return
	}

	if !info.Mode().IsRegular() {
		scan.skip(refuseKind(info, "file"))

		return
	}

	// A file can be a renamed or linked copy of one with secrets.
	if scan.content != nil && !entry.Rendered {
		entry.Rendered = scan.tree.identifies(scan.owned, info)
	}

	if !scan.offers(entry) {
		return
	}

	if scan.content == nil {
		scan.add(protocol.FileMatch{Entry: entry}, location)

		return
	}

	// Nothing of such a file is read, so that neither a count nor the time can tell what it contains.
	if entry.Rendered && !scan.tree.options.Reveal {
		scan.result.Report.Skips.Secret++

		return
	}

	lines, more, err := scan.lines(directory, info.Name(), location)

	if err != nil {
		scan.skip(err)
	} else if len(lines) > 0 {
		scan.add(protocol.FileMatch{Entry: entry, Lines: lines, More: more}, location)
	}
}

func (scan *searchScan) enter(directory *os.Root, name string, location string) {
	next, err := descend(directory, name, false)

	if err != nil {
		scan.skip(err)

		return
	}

	defer next.Close()

	if err := scan.walk(next, location); err != nil {
		scan.skip(err)
	}
}

// lines returns the matching lines of a file, and whether there are more than one file may return.
func (scan *searchScan) lines(directory *os.Root, name string, location string) ([]protocol.FileLine, bool, error) {
	report := &scan.result.Report
	remaining := scan.limits.TotalBytes - report.Bytes

	if remaining <= 0 {
		scan.halt(filesearch.LimitTotalBytes)

		return nil, false, nil
	}

	file, info, err := openFile(directory, name)

	if err != nil {
		return nil, false, err
	}

	defer file.Close()

	if _, err := scan.tree.vet(location, file, info); err != nil {
		return nil, false, err
	}

	allowance := min(scan.limits.FileBytes, remaining)

	// One more byte shows whether the file goes on.
	content, err := io.ReadAll(contextual{scan.ctx, io.LimitReader(file, allowance+1)})

	// The end of the time is not a fault of the file.
	if scan.ctx.Err() != nil {
		return nil, false, nil
	}

	if err != nil {
		return nil, false, err
	}

	if int64(len(content)) > allowance {
		content = content[:allowance]
		report.Partial++

		if allowance < scan.limits.FileBytes {
			defer scan.halt(filesearch.LimitTotalBytes)
		} else {
			scan.limit(filesearch.LimitFileBytes)
		}
	}

	report.Bytes += int64(len(content))

	found, more := scan.matching(string(content))

	return found, more, nil
}

func (scan *searchScan) matching(content string) ([]protocol.FileLine, bool) {
	var found []protocol.FileLine

	for number := 1; content != ""; number++ {
		line, rest, _ := strings.Cut(content, "\n")
		content = rest

		// A large file can take longer than the rest of the time.
		if scan.ctx.Err() != nil {
			break
		}

		line = strings.TrimSuffix(line, "\r")

		if !scan.content.Match(scan.ctx, line) || scan.ctx.Err() != nil {
			continue
		}

		if int64(len(found)) >= scan.limits.FileMatches {
			return found, true
		}

		found = append(found, protocol.FileLine{Number: number, Text: shortLine(line)})
	}

	return found, false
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
