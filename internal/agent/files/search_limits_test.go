package files

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/filesearch"
	"github.com/vontask/runtime/internal/protection"
	"github.com/vontask/runtime/internal/protocol"
)

func seek(t *testing.T, tree *Tree, filter protocol.FileFilter) SearchResult {
	t.Helper()

	found, err := tree.Search(t.Context(), "", filter)

	if err != nil {
		t.Fatal(err)
	}

	return found
}

func located(found SearchResult) string {
	var names []string

	for _, match := range found.Matches {
		names = append(names, match.Path)
	}

	return strings.Join(names, " ")
}

func TestSearchReadsExpressions(t *testing.T) {
	tree, location := open(t, Options{})
	put(t, location, "Alpha.yml", "port: 25565\n")
	put(t, location, "beta.yaml", "port: none\r\nPORT: 80\r\n")
	put(t, location, "gamma.txt", "port: 1\n")

	for _, test := range []struct {
		filter protocol.FileFilter
		names  string
	}{
		{protocol.FileFilter{Name: `\.ya?ml$`, NameRegex: true}, "Alpha.yml beta.yaml"},
		{protocol.FileFilter{Name: `\.ya?ml$`}, ""},
		{protocol.FileFilter{Name: "^alpha", NameRegex: true}, "Alpha.yml"},
		{protocol.FileFilter{Name: "^alpha", NameRegex: true, CaseSensitive: true}, ""},
		{protocol.FileFilter{Content: `^port: \d+$`, ContentRegex: true}, "Alpha.yml beta.yaml gamma.txt"},
		{protocol.FileFilter{Content: `^port: \d+$`, ContentRegex: true, CaseSensitive: true}, "Alpha.yml gamma.txt"},
		{protocol.FileFilter{Content: "PORT", CaseSensitive: true}, "beta.yaml"},
		{protocol.FileFilter{Name: "a", Content: `\d{5}`, ContentRegex: true}, "Alpha.yml"},
	} {
		if names := located(seek(t, tree, test.filter)); names != test.names {
			t.Errorf("%+v: %q, want %q", test.filter, names, test.names)
		}
	}

	_, err := tree.Search(t.Context(), "", protocol.FileFilter{Content: "(x", ContentRegex: true})
	want(t, CodeFilter, err)

	if err == nil || !strings.Contains(err.Error(), "missing closing )") {
		t.Errorf("err = %v", err)
	}
}

func TestSearchNamesEveryLimit(t *testing.T) {
	tree, location := open(t, Options{})

	for index := range 6 {
		put(t, location, fmt.Sprintf("f%d.txt", index), strings.Repeat("match\n", 10))
	}

	for name, test := range map[string]struct {
		limits  protocol.SearchLimits
		matches int
		limited []string
	}{
		"none":             {protocol.SearchLimits{}, 6, nil},
		"entries exactly":  {protocol.SearchLimits{Entries: 6}, 6, nil},
		"entries":          {protocol.SearchLimits{Entries: 5}, 5, []string{filesearch.LimitEntries}},
		"results exactly":  {protocol.SearchLimits{Results: 6}, 6, nil},
		"results":          {protocol.SearchLimits{Results: 5}, 5, []string{filesearch.LimitResults}},
		"file exactly":     {protocol.SearchLimits{FileBytes: 60}, 6, nil},
		"file":             {protocol.SearchLimits{FileBytes: 59}, 6, []string{filesearch.LimitFileBytes}},
		"total exactly":    {protocol.SearchLimits{TotalBytes: 360}, 6, nil},
		"total":            {protocol.SearchLimits{TotalBytes: 130}, 3, []string{filesearch.LimitTotalBytes}},
		"total at an edge": {protocol.SearchLimits{TotalBytes: 120}, 2, []string{filesearch.LimitTotalBytes}},
	} {
		limits := test.limits
		found := seek(t, tree, protocol.FileFilter{Content: "match", Limits: &limits})

		if len(found.Matches) != test.matches || !slices.Equal(found.Report.LimitedBy, test.limited) {
			t.Errorf("%s: %d matches, limited by %v", name, len(found.Matches), found.Report.LimitedBy)
		}

		if most := limits.TotalBytes; most > 0 && found.Report.Bytes > most {
			t.Errorf("%s: read %d bytes", name, found.Report.Bytes)
		}
	}

	found := seek(t, tree, protocol.FileFilter{Content: "match", Limits: &protocol.SearchLimits{FileBytes: 59}})

	if found.Report.Partial != 6 || found.Report.Bytes != 6*59 {
		t.Errorf("partial files: %+v", found.Report)
	}
}

func TestSearchBoundsLinesOfFiles(t *testing.T) {
	tree, location := open(t, Options{})
	put(t, location, "four.txt", strings.Repeat("match\n", 4))

	for most, more := range map[int64]bool{3: true, 4: false, 5: false} {
		found := seek(t, tree, protocol.FileFilter{Content: "match", Limits: &protocol.SearchLimits{FileMatches: most}})
		match := found.Matches[0]

		if len(match.Lines) != int(min(most, 4)) || match.More != more || len(found.Report.LimitedBy) != 0 {
			t.Errorf("at most %d: %d lines, more = %v, %+v", most, len(match.Lines), match.More, found.Report)
		}
	}
}

func TestSearchKeepsItsOwnCeiling(t *testing.T) {
	tree, location := open(t, Options{})
	put(t, location, "a.txt", "a")

	const huge = 1 << 60

	found := seek(t, tree, protocol.FileFilter{Name: "a", Limits: &protocol.SearchLimits{
		Entries: huge, FileBytes: huge, TotalBytes: huge, Results: huge, FileMatches: huge, Seconds: huge,
	}})

	if found.Report.Limits != filesearch.Ceiling() {
		t.Errorf("limits = %+v", found.Report.Limits)
	}

	// A server from before the options sends only a number of results.
	found = seek(t, tree, protocol.FileFilter{Name: "a", Limit: 9999})
	former := filesearch.Usual()
	former.Results = 200

	if found.Report.Limits != former {
		t.Errorf("limits for an older server = %+v", found.Report.Limits)
	}
}

func TestSearchRunsOutOfTime(t *testing.T) {
	tree, location := open(t, Options{})

	// One long line takes the expression far longer than a second.
	put(t, location, "a.txt", strings.Repeat("a", 15<<20))

	begun := time.Now()

	found := seek(t, tree, protocol.FileFilter{
		Content: strings.Repeat("(a|b|ab)?", 90) + "x$", ContentRegex: true,
		Limits: &protocol.SearchLimits{Seconds: 1, FileBytes: 16 << 20},
	})

	if !slices.Equal(found.Report.LimitedBy, []string{filesearch.LimitSeconds}) || len(found.Matches) != 0 {
		t.Errorf("%d matches, report = %+v", len(found.Matches), found.Report)
	}

	if spent := time.Since(begun); spent > 5*time.Second {
		t.Errorf("stopped after %s", spent)
	}
}

func TestSearchStopsWhenCancelled(t *testing.T) {
	tree, location := open(t, Options{})
	put(t, location, "a.txt", strings.Repeat("a", 15<<20))

	ctx, cancel := context.WithCancel(t.Context())
	timer := time.AfterFunc(200*time.Millisecond, cancel)

	defer timer.Stop()

	begun := time.Now()

	found, err := tree.Search(ctx, "", protocol.FileFilter{
		Content: strings.Repeat("(a|b|ab)?", 90) + "x$", ContentRegex: true,
		Limits: &protocol.SearchLimits{Seconds: 60, FileBytes: 16 << 20},
	})

	if !errors.Is(err, context.Canceled) || len(found.Matches) != 0 {
		t.Errorf("found %+v, err = %v", found, err)
	}

	if spent := time.Since(begun); spent > 5*time.Second {
		t.Errorf("stopped after %s", spent)
	}
}

// What a search answers must be the same whether or not a file that it may not read contains the text.
func TestSearchTellsNothingAboutHiddenContent(t *testing.T) {
	answer := func(content string, filter protocol.FileFilter) string {
		tree, location := open(t, Options{
			Claims:    owning(map[string]bool{"secret.yml": true}),
			Protected: []protection.Rule{{Path: "private", Source: "rule"}, {Path: "*.pem", Source: "rule"}},
		})
		put(t, location, "secret.yml", content)
		put(t, location, "private/key.txt", content)
		put(t, location, "host.pem", content)
		put(t, location, "open.txt", "needle\n")

		if err := os.Link(filepath.Join(location, "secret.yml"), filepath.Join(location, "copy.txt")); err != nil {
			t.Skip("needs hard links")
		}

		found := seek(t, tree, filter)

		for index := range found.Matches {
			found.Matches[index].Entry.ModifiedAt = time.Time{}
		}

		written, err := json.Marshal(found)

		if err != nil {
			t.Fatal(err)
		}

		return string(written)
	}

	for _, filter := range []protocol.FileFilter{
		{Content: "needle"}, {Content: "ne+dle", ContentRegex: true},
		{Content: "needle", Limits: &protocol.SearchLimits{Results: 1}},
		{Content: "needle", Limits: &protocol.SearchLimits{TotalBytes: 7}},
	} {
		with, without := answer("needle\n", filter), answer("nothing", filter)

		if with != without {
			t.Errorf("the answers differ:\n%s\n%s", with, without)
		}

		for _, hidden := range []string{"secret.yml", "copy.txt", "private", "host.pem"} {
			if strings.Contains(with, hidden) {
				t.Errorf("the answer names %s: %s", hidden, with)
			}
		}
	}

	if named := answer("needle\n", protocol.FileFilter{Name: "pem|key|private", NameRegex: true}); !strings.Contains(
		named, `"Matches":null`,
	) {
		t.Errorf("a name search found protected entries: %s", named)
	}
}

func TestSearchCountsWhyItSkipped(t *testing.T) {
	tree, location := open(t, Options{
		Claims:    owning(map[string]bool{"secret.yml": true}),
		Protected: []protection.Rule{{Path: "private", Source: "rule"}},
	})
	outside := t.TempDir()
	put(t, outside, "target.txt", "needle")
	put(t, location, "secret.yml", "needle")
	put(t, location, "private/a.txt", "needle")
	put(t, location, "open.txt", "needle")

	links := 1

	if err := os.Symlink(outside, filepath.Join(location, "outside")); err != nil {
		t.Logf("without links: %v", err)

		links = 0
	}

	found := seek(t, tree, protocol.FileFilter{Content: "needle"})

	if found.Report.Skips != (protocol.SearchSkips{Protected: 1, Secret: 1, Link: links}) || located(found) != "open.txt" {
		t.Errorf("found %q, skips = %+v", located(found), found.Report.Skips)
	}
}
