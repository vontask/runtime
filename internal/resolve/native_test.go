package resolve

import (
	"testing"

	"github.com/vontask/runtime/internal/release"
)

func TestNativeWorkloadsHaveTheirOwnFormat(t *testing.T) {
	for content, format := range map[string]int{
		`{"image":"a","resources":{"memoryBytes":1}}`:                      release.Format,
		`{"image":"a","limits":{"processes":5}}`:                           release.FormatNative,
		`{"mount":"/data","volumes":[{"name":"w","mount":"/data/world"}]}`: release.FormatNative,
		`{"crash":{"restarts":0}}`:                                         release.FormatNative,
	} {
		result, violations := Resolve(Input{Chain: chain, Layers: []Layer{layer("app", workload(content))}})
		if len(violations) > 0 || result.Manifest.Format != format {
			t.Errorf("%s: format %d, %v", content, result.Manifest.Format, violations)
		}
	}
}

func TestVolumeMustNotHideFiles(t *testing.T) {
	manifest := release.Manifest{
		Files:    []release.File{{Path: "worldly.txt"}, {Path: "World/level.dat"}},
		Workload: release.Workload{Mount: "/data", Volumes: []release.Volume{{Name: "w", Mount: "/data/world"}}},
	}
	if path, volume := manifest.FindHidden(); path != "World/level.dat" || volume != "w" {
		t.Errorf("hidden = %q by %q", path, volume)
	}
	manifest.Files = manifest.Files[:1]
	if path, _ := manifest.FindHidden(); path != "" {
		t.Errorf("hidden = %q", path)
	}
}
