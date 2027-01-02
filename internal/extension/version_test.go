package extension_test

import (
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/extension"
)

func TestVersionsParseStrictly(t *testing.T) {
	version, err := extension.ParseVersion("1.2.3-rc.1+meta")

	if err != nil {
		t.Fatal(err)
	}

	if version.Major() != 1 || version.Minor() != 2 || version.Patch() != 3 ||
		version.Prerelease() != "rc.1" || version.Metadata() != "meta" {
		t.Errorf("version parts: %+v", version)
	}

	other, err := extension.ParseVersion("1.2.3-rc.2")

	if err != nil || version.Compare(other) >= 0 {
		t.Errorf("prerelease order: %v", err)
	}

	for _, invalid := range []string{"", "v1.2.3", "1.2", "01.2.3", "1.2.3+", "not-a-version", strings.Repeat("1", 200)} {
		if _, err := extension.ParseVersion(invalid); err == nil {
			t.Errorf("accepted version %q", invalid)
		}
	}
}

func TestRangesMatchSemverOperators(t *testing.T) {
	cases := []struct {
		rangeValue string
		version    string
		want       bool
	}{
		{"^1.2.3", "1.2.3", true},
		{"^1.2.3", "1.9.0", true},
		{"^1.2.3", "2.0.0", false},
		{"^0.2.3", "0.2.9", true},
		{"^0.2.3", "0.3.0", false},
		{"~1.2.3", "1.2.9", true},
		{"~1.2.3", "1.3.0", false},
		{">=1.0.0 <2.0.0", "1.5.0", true},
		{">=1.0.0 <2.0.0", "2.0.0", false},
		{">1.0.0", "1.0.0", false},
		{"<=1.0.0", "1.0.0", true},
		{"=1.2.3", "1.2.3", true},
		{"1.2.3", "1.2.3", true},
		{"1.2.3", "1.2.4", false},
		{"^1.0.0 || ^2.0.0", "2.5.0", true},
		{"^1.0.0 || ^2.0.0", "3.0.0", false},
		{">=1.0.0 <2.0.0 || >=3.0.0", "3.1.0", true},
		{"^1.0.0", "2.0.0-rc.1", false},
		{"*", "9.9.9", true},
	}

	for _, testCase := range cases {
		versionRange, err := extension.ParseRange(testCase.rangeValue)

		if err != nil {
			t.Fatalf("parse %q: %v", testCase.rangeValue, err)
		}

		version, err := extension.ParseVersion(testCase.version)

		if err != nil {
			t.Fatalf("parse version %q: %v", testCase.version, err)
		}

		if got := versionRange.Matches(version); got != testCase.want {
			t.Errorf("%q matches %q = %v, want %v", testCase.rangeValue, testCase.version, got, testCase.want)
		}

		if versionRange.String() != testCase.rangeValue || !versionRange.Valid() {
			t.Errorf("round trip %q", testCase.rangeValue)
		}
	}
}

func TestPrereleaseServersMatchTheirRelease(t *testing.T) {
	cases := []struct {
		rangeValue string
		server     string
		want       bool
	}{
		{">=0.1.0 <0.2.0", "0.1.0-alpha.1", true},
		{">=0.1.0 <0.2.0", "0.1.0", true},
		{">=0.1.0 <0.2.0", "0.2.0-alpha.1", false},
		{"^0.1.0", "0.1.3-rc.1", true},
		{"0.1.0 - 0.1.9", "0.1.0-beta.1", true},
		{">0.1.0", "0.1.0-rc.1", false},
		{">=0.1.0-alpha.2 <0.2.0", "0.1.0-alpha.1", false},
		{">=0.1.0-alpha.2 <0.2.0", "0.1.0-beta.1", true},
		{">=0.1.0-alpha.2 <0.2.0", "0.1.0", true},
	}

	for _, testCase := range cases {
		versionRange, err := extension.ParseRange(testCase.rangeValue)

		if err != nil {
			t.Fatalf("parse %q: %v", testCase.rangeValue, err)
		}

		server, err := extension.ParseVersion(testCase.server)

		if err != nil {
			t.Fatalf("parse server version %q: %v", testCase.server, err)
		}

		if got := versionRange.MatchesServerVersion(server); got != testCase.want {
			t.Errorf("%q admits server %q = %v, want %v", testCase.rangeValue, testCase.server, got, testCase.want)
		}
	}
}

func TestRangesRefuseInvalidInput(t *testing.T) {
	for _, invalid := range []string{"", "not-a-range", "^1.0.0 ||", "|| ^1.0.0", strings.Repeat("||", 40), strings.Repeat("1", 300)} {
		if _, err := extension.ParseRange(invalid); err == nil {
			t.Errorf("accepted range %q", invalid)
		}
	}
}
