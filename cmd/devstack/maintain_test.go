package main

import (
	"crypto/sha256"
	"path/filepath"
	"slices"
	"testing"
)

func TestDifferenceReportsEveryKindOfDrift(t *testing.T) {
	before := map[string][sha256.Size]byte{"same": {1}, "changed": {2}, "removed": {3}}
	after := map[string][sha256.Size]byte{"same": {1}, "changed": {4}, "added": {5}}

	got := difference(before, after)
	want := []string{"added", "changed", "removed"}

	if !slices.Equal(got, want) {
		t.Errorf("difference = %v, want %v", got, want)
	}
}

func TestSecretIsGeneratedOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret")
	first, err := secret(path, encode)

	if err != nil {
		t.Fatal(err)
	}

	second, err := secret(path, encode)

	if err != nil {
		t.Fatal(err)
	}

	if first == "" || first != second {
		t.Error("the stored secret was not reused")
	}
}

func TestWithinComparesWindowsAndDockerDesktopPaths(t *testing.T) {
	cases := []struct {
		source string
		want   bool
	}{
		{source: `D:\work\runtime\.data\agent\a`, want: true},
		{source: "/run/desktop/mnt/host/d/work/runtime/.data/agent/a", want: true},
		{source: `D:\work\runtime\.data-other\a`, want: false},
		{source: `D:\work\other\.data\a`, want: false},
	}

	for _, test := range cases {
		if got := within(test.source, `D:\work\runtime\.data`); got != test.want {
			t.Errorf("within(%q) = %v, want %v", test.source, got, test.want)
		}
	}
}
