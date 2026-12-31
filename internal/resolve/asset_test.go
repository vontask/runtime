package resolve

import (
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/release"
)

func plugin(path string, version int) Entry {
	digest := strings.Repeat(string(rune('a'+version)), 64)

	return Entry{
		ID: path, Kind: KindAsset, Path: path,
		Asset: &Asset{ID: "asset", Version: version, Digest: digest, Size: int64(version)},
	}
}

func TestResolveAssets(t *testing.T) {
	cases := map[string]struct {
		layers     []Layer
		versions   map[string]int
		violations string
	}{
		"a later layer pins another version": {
			[]Layer{layer("root", plugin("p.jar", 1), plugin("q.jar", 1)), layer("group/env", plugin("p.jar", 2))},
			map[string]int{"p.jar": 2, "q.jar": 1}, "",
		},
		"assets and files replace each other": {
			[]Layer{
				layer("root", plugin("p.jar", 1), document("q.jar", "text")),
				layer("app", document("p.jar", "text"), plugin("q.jar", 2)),
			},
			map[string]int{"q.jar": 2}, "",
		},
		"an exclusion removes an asset": {
			[]Layer{layer("root", plugin("p.jar", 1)), layer("app", exclusion("p.jar"))}, nil, "",
		},
		"a mandatory asset cannot be replaced": {
			[]Layer{layer("root", mandatory(plugin("p.jar", 1))), layer("app", plugin("p.jar", 2))},
			map[string]int{"p.jar": 1}, "mandatory_override:p.jar",
		},
		"an asset reaches only the chosen scopes": {
			[]Layer{layer("root", only(plugin("p.jar", 1), "elsewhere"), only(plugin("q.jar", 1), "app"))},
			map[string]int{"q.jar": 1}, "",
		},
		"a patch cannot change an asset": {
			[]Layer{
				layer("root", plugin("a.json", 1)),
				layer("app", change("a.json", `{"op":"set","path":["x"],"value":1}`)),
			},
			map[string]int{"a.json": 1}, "patch_on_asset:a.json",
		},
		"an asset and a file cannot share a path in one layer": {
			[]Layer{layer("root", document("p.jar", "text"), plugin("p.jar", 1))},
			map[string]int{"p.jar": 1}, "duplicate_entry:p.jar",
		},
	}

	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			result, violations := Resolve(Input{Chain: chain, Layers: test.layers})

			if got := codes(violations); got != test.violations {
				t.Errorf("violations:\n got %q\nwant %q", got, test.violations)
			}

			if len(result.Assets) != len(test.versions) {
				t.Errorf("assets: got %v, want %v", result.Assets, test.versions)
			}

			for path, version := range test.versions {
				if result.Assets[path].Version != version {
					t.Errorf("%s: got version %d, want %d", path, result.Assets[path].Version, version)
				}
			}

			format := release.Format

			if len(test.versions) > 0 {
				format = release.FormatAssets
			}

			if result.Manifest.Format != format {
				t.Errorf("format: got %d, want %d", result.Manifest.Format, format)
			}
		})
	}
}

// A release without assets must keep the digest it had before assets existed.
func TestAssetsLeaveOtherManifestsUnchanged(t *testing.T) {
	result, violations := Resolve(Input{Chain: chain, Layers: []Layer{layer("root", document("a", "1"))}})

	if len(violations) > 0 {
		t.Fatal(violations)
	}

	encoded, _, err := release.EncodeManifest(result.Manifest)

	if err != nil {
		t.Fatal(err)
	}

	const want = `{"format":1,"files":[{"path":"a",` +
		`"digest":"6b86b273ff34fce19d6b804eff5a3f5747ada4eaa22f1d49c01e52ddb7875b4b","size":1}]`

	if !strings.HasPrefix(string(encoded), want) || strings.Contains(string(encoded), "asset") {
		t.Fatalf("the encoding changed: %s", encoded)
	}
}
