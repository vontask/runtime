package protection_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/vontask/runtime/internal/protection"
)

func TestValidateAcceptsBoundedPatterns(t *testing.T) {
	for _, pattern := range []protection.Pattern{
		{Path: "secret.txt"},
		{Path: ""},
		{Path: "."},
		{Volume: "*", Path: "config/*.yml"},
		{Volume: "worlds", Path: "level?.dat"},
		{Path: ".env"},
		{Path: "a/b/c"},
	} {
		if err := protection.Validate(pattern); err != nil {
			t.Errorf("Validate(%+v) = %v", pattern, err)
		}
	}
}

func TestValidateRefusesUnsafePatterns(t *testing.T) {
	for _, pattern := range []protection.Pattern{
		{Path: "/etc/passwd"},
		{Path: "../secret"},
		{Path: "a//b"},
		{Path: "a/./b"},
		{Path: `a\b`},
		{Path: "a/**"},
		{Path: "file[1].txt"},
		{Path: "a/{b,c}.txt"},
		{Path: "a/secret."},
		{Path: "a/secret "},
		{Path: ".runtime/x"},
		{Path: "a/\x00b"},
		{Path: "a:stream"},
		{Volume: "Bad Name", Path: "x"},
	} {
		if err := protection.Validate(pattern); err == nil {
			t.Errorf("Validate(%+v) succeeded, want invalid", pattern)
		} else if !errors.Is(err, protection.ErrInvalid) {
			t.Errorf("Validate(%+v) = %v, want ErrInvalid", pattern, err)
		}
	}
}

func TestMatchCoversExactPathSubtreeVolumesAndWildcards(t *testing.T) {
	set, err := protection.New([]protection.Rule{
		{Path: "secret.txt", Source: "administrator"},
		{Path: "config", Source: "administrator"},
		{Path: "plugins/*.jar", Source: "administrator"},
		{Volume: "worlds", Path: "level.dat", Source: "template"},
		{Volume: "*", Path: "all.txt", Source: "administrator"},
		{Volume: "*", Path: "", Source: "administrator"},
	})

	if err != nil {
		t.Fatal(err)
	}

	// The empty-path rule covers every place; use a set without it to exercise the rest first.
	partial, err := protection.New([]protection.Rule{
		{Path: "secret.txt", Source: "administrator"},
		{Path: "config", Source: "administrator"},
		{Path: "plugins/*.jar", Source: "administrator"},
		{Volume: "worlds", Path: "level.dat", Source: "template"},
		{Volume: "*", Path: "all.txt", Source: "administrator"},
	})

	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		volume string
		path   string
		source string
		want   bool
	}{
		{"", "secret.txt", "administrator", true},
		{"", "CONFIG/settings.yml", "administrator", true},
		{"", "config", "administrator", true},
		{"", "plugins/example.jar", "administrator", true},
		{"", "plugins/example.jar.bak", "", false},
		{"", "plugins/deep/example.jar", "", false},
		{"", "plugins/.hidden.jar", "administrator", true},
		{"", "notes.txt", "", false},
		{"worlds", "level.dat", "template", true},
		{"worlds", "level.dat.bak", "", false},
		{"worlds", "nested/level.dat", "", false},
		{"", "level.dat", "", false},
		{"other", "all.txt", "administrator", true},
		{"", "all.txt", "administrator", true},
		{"", "config/../notes.txt", "", false},
		{"", `config\\settings.yml`, "administrator", true},
	}

	for _, check := range cases {
		rule, covered := partial.Match(check.volume, check.path)

		if covered != check.want || covered && rule.Source != check.source {
			t.Errorf("Match(%q, %q) = %+v, %v; want %v %q", check.volume, check.path, rule, covered, check.want, check.source)
		}
	}

	rule, covered := set.Match("anything", "any/path.txt")
	if !covered || rule.Source != "administrator" {
		t.Errorf("root rule did not cover a path: %+v %v", rule, covered)
	}
}

func TestMatchFoldsCaseAndUnicodeSpelling(t *testing.T) {
	set, err := protection.New([]protection.Rule{{Path: "données/Café.txt", Source: "administrator"}})

	if err != nil {
		t.Fatal(err)
	}

	for _, alias := range []string{
		"données/café.txt",
		"DONNÉES/CAFÉ.TXT",
		"donne\u0301es/cafe\u0301.txt",
	} {
		if _, covered := set.Match("", alias); !covered {
			t.Errorf("Match(%q) missed the rule", alias)
		}
	}

	if _, covered := set.Match("", "données/other.txt"); covered {
		t.Error("an unrelated path matched")
	}
}

func TestOverlapsFindsFoldersContainingProtectedPaths(t *testing.T) {
	set, err := protection.New([]protection.Rule{
		{Path: "config/secret.txt", Source: "administrator"},
		{Path: "data/*.db", Source: "administrator"},
	})

	if err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"", ".", "config", "data"} {
		if _, covered := set.Overlaps("", name); !covered {
			t.Errorf("Overlaps(%q) = false", name)
		}
	}

	for _, name := range []string{"config/other.txt", "data/notes.txt", "free"} {
		if _, covered := set.Overlaps("", name); covered {
			t.Errorf("Overlaps(%q) = true", name)
		}
	}
}

func TestCombinedSortsAndRemovesDuplicates(t *testing.T) {
	rules := protection.Combined(
		[]protection.Rule{{Path: "b"}, {Path: "a", Source: "template"}},
		[]protection.Rule{{Path: "a", Source: "template"}, {Path: "a", Source: "administrator"}},
	)

	got := make([]string, 0, len(rules))
	for _, rule := range rules {
		got = append(got, rule.Source+":"+rule.Path)
	}

	want := []string{"administrator:a", "template:a", ":b"}

	if !slices.Equal(got, want) {
		t.Errorf("Combined = %v, want %v", got, want)
	}
}
