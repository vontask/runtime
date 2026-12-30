package build

import (
	"runtime/debug"
	"testing"
)

func TestResolveVersion(t *testing.T) {
	const revision = "e16fd190123456789abcdef0123456789abcdef0"

	cases := []struct {
		name     string
		linked   string
		module   string
		revision string
		modified string
		want     string
	}{
		{name: "release flags win", linked: "v1.2.3-rc.1", module: "(devel)", revision: revision, want: "1.2.3-rc.1"},
		{name: "clean checkout", module: "(devel)", revision: revision, want: "0.0.0-dev+e16fd19"},
		{name: "dirty checkout", module: "(devel)", revision: revision, modified: "true", want: "0.0.0-dev+e16fd19.dirty"},
		{name: "dirty tagged checkout", module: "v0.1.0+dirty", revision: revision, modified: "true", want: "0.0.0-dev+e16fd19.dirty"},
		{name: "installed at tag", module: "v0.1.0-alpha.1", want: "0.1.0-alpha.1"},
		{name: "installed at commit", module: "v0.0.0-20261231000000-abcdef012345", want: "0.0.0-dev+abcdef0"},
		{name: "no information", module: "(devel)", want: "0.0.0-dev"},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			read := func() (*debug.BuildInfo, bool) {
				return &debug.BuildInfo{
					Main: debug.Module{Version: test.module},
					Settings: []debug.BuildSetting{
						{Key: "vcs.revision", Value: test.revision},
						{Key: "vcs.modified", Value: test.modified},
					},
				}, true
			}

			if got := resolve(details{version: test.linked}, read).version; got != test.want {
				t.Errorf("version = %q, want %q", got, test.want)
			}
		})
	}
}

func TestResolveWithoutBuildInformation(t *testing.T) {
	read := func() (*debug.BuildInfo, bool) {
		return nil, false
	}

	got := resolve(details{commit: "abc", date: "2026-12-31T00:00:00Z"}, read)

	want := details{version: "0.0.0-dev+abc", commit: "abc", date: "2026-12-31T00:00:00Z"}

	if got != want {
		t.Errorf("resolve = %+v, want %+v", got, want)
	}
}
