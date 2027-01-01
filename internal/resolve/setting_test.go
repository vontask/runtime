package resolve

import (
	"testing"

	"github.com/vontask/runtime/internal/release"
)

func withSettings(entries string) string {
	return `{"image":"a","settings":[` + entries + `]}`
}

func yamlSetting(path string) string {
	return `{"path":"` + path + `","patch":{"operations":[{"op":"set","path":["a"],"value":1}]}}`
}

func TestSettingsAcceptBoundedWildcards(t *testing.T) {
	for content, want := range map[string]struct {
		format     int
		violations string
	}{
		withSettings(yamlSetting("*.yml")): {
			release.FormatPatterns, "",
		},
		withSettings(yamlSetting("*.yml") + "," + yamlSetting("*.json")): {
			release.FormatPatterns, "",
		},
		withSettings(yamlSetting("*.toml")): {
			release.FormatPatterns, "",
		},
		withSettings(`{"path":"*","format":"yaml","patch":{"operations":[{"op":"set","path":["a"],"value":1}]}}`): {
			release.FormatPatterns, "",
		},
		withSettings(`{"path":"server.properties","patch":{"operations":[{"op":"set","path":["a"],"value":"1"}]}}`): {
			release.FormatOperating, "",
		},
		withSettings(`{"path":"*.properties","patch":{"operations":[{"op":"set","path":["a"],"value":"1"}]}},` +
			`{"path":"server.properties","patch":{"operations":[{"op":"set","path":["a"],"value":"1"}]}}`): {
			release.FormatOperating, "invalid_workload workload",
		},
		withSettings(yamlSetting("*.yml") + "," + yamlSetting("server.yml")): {
			release.FormatOperating, "invalid_workload workload",
		},
		withSettings(yamlSetting("../*.yml")): {
			release.FormatOperating, "invalid_workload workload",
		},
		withSettings(yamlSetting("**/*.yml")): {
			release.FormatOperating, "invalid_workload workload",
		},
		withSettings(yamlSetting(".runtime/*.yml")): {
			release.FormatOperating, "invalid_workload workload",
		},
		withSettings(yamlSetting("[a]*.yml")): {
			release.FormatOperating, "invalid_workload workload",
		},
		withSettings(yamlSetting("*")): {
			release.FormatOperating, "invalid_workload workload",
		},
	} {
		result, violations := Resolve(Input{Chain: chain, Layers: []Layer{layer("app", workload(content))}})

		if got := outline(violations); got != want.violations {
			t.Errorf("%s: violations %q, want %q", content, got, want.violations)
		}

		if len(violations) == 0 && result.Manifest.Format != want.format {
			t.Errorf("%s: format %d, want %d", content, result.Manifest.Format, want.format)
		}
	}
}

func TestWildcardSettingsDoNotTouchManagedFilesOrVolumes(t *testing.T) {
	for name, test := range map[string]struct {
		files      []Entry
		content    string
		violations string
	}{
		"managed file": {
			files: []Entry{document("Server.properties", "a=1\n")},
			content: `{"image":"a","settings":[{"path":"*.properties",` +
				`"patch":{"operations":[{"op":"set","path":["a"],"value":"2"}]}}]}`,
			violations: "path_conflict *.properties",
		},
		"managed file through a literal": {
			files: []Entry{document("config/server.yml", "a: 1\n")},
			content: `{"image":"a","settings":[{"path":"Config/*.yml",` +
				`"patch":{"operations":[{"op":"set","path":["a"],"value":2}]}}]}`,
			violations: "path_conflict Config/*.yml",
		},
		"volume beneath pattern": {
			content: `{"image":"a","mount":"/data","volumes":[{"name":"w","mount":"/data/config"}],` +
				`"settings":[{"path":"config/*.properties",` +
				`"patch":{"operations":[{"op":"set","path":["a"],"value":"2"}]}}]}`,
			violations: "path_conflict config/*.properties",
		},
		"volume beside pattern": {
			content: `{"image":"a","mount":"/data","volumes":[{"name":"w","mount":"/data/config"}],` +
				`"settings":[{"path":"*.properties",` +
				`"patch":{"operations":[{"op":"set","path":["a"],"value":"2"}]}}]}`,
			violations: "",
		},
	} {
		entries := append(test.files, workload(test.content))
		result, violations := Resolve(Input{Chain: chain, Layers: []Layer{layer("app", entries...)}})

		if got := outline(violations); got != test.violations {
			t.Errorf("%s: violations %q, want %q", name, got, test.violations)
		}

		if name == "volume beside pattern" && len(violations) == 0 && len(result.Manifest.Workload.Settings) != 1 {
			t.Errorf("%s: settings = %+v", name, result.Manifest.Workload.Settings)
		}
	}
}
