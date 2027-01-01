package extension_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/vontask/runtime/internal/extension"
)

const pluginManifest = `{
  "api": "v0alpha1",
  "id": "acme/server-status",
  "name": "Server status",
  "version": "1.2.0",
  "kind": "plugin",
  "runtime": ">=0.1.0 <0.2.0",
  "publisher": {"name": "Acme Pty Ltd", "url": "https://example.com", "email": "packages@example.com"},
  "description": "Shows instance health on workspace and instance pages.",
  "license": "MIT",
  "dependencies": {"acme/ui-kit": "^1.0.0"},
  "backend": "backend/plugin.wasm",
  "dashboard": {
    "entry": "dashboard/index.html",
    "extensionPoints": [
      {"id": "overview", "type": "workspace.overview.widget", "title": "Server status", "entry": "dashboard/overview.html", "icon": "activity"},
      {"id": "instance", "type": "instance.page.panel", "title": "Server status", "entry": "dashboard/instance.html"},
      {"id": "servers", "type": "workspace.page", "title": "Servers", "entry": "dashboard/servers.html", "navigation": "Servers"}
    ]
  },
  "requests": {
    "permissions": ["instance.read", "instance.control"],
    "outboundHosts": ["status.example.com"],
    "events": ["deployment.*"],
    "schedules": [{"name": "refresh", "cron": "*/5 * * * *", "timeZone": "UTC"}],
    "storage": {"bytes": 1048576},
    "memoryBytes": 134217728,
    "deadlineSeconds": 30
  },
  "settings": {
    "apiToken": {"type": "string", "label": "API token", "description": "Token for the status API.", "secret": true, "required": true},
    "refreshSeconds": {"type": "integer", "default": 30, "minimum": 5, "maximum": 300},
    "threshold": {"type": "number", "default": 0.5, "minimum": 0, "maximum": 1},
    "verbose": {"type": "boolean", "default": false},
    "region": {"type": "string", "default": "syd", "enum": ["syd", "mel"]}
  }
}`

const themeManifest = `{
  "api": "v0alpha1",
  "id": "acme/aurora",
  "name": "Aurora",
  "version": "2.0.0-rc.1",
  "kind": "theme",
  "runtime": "^0.1.0",
  "publisher": {"name": "Acme Pty Ltd"},
  "description": "A calm theme for the dashboard.",
  "license": "Apache-2.0",
  "theme": {
    "tokens": {
      "light": {"--color-background": "#ffffff", "--color-text": "#111111"},
      "dark": {"--color-background": "#111111", "--color-text": "#eeeeee"}
    },
    "css": "theme.css",
    "preview": "assets/preview.png"
  }
}`

func manifestObject(t *testing.T, text string) map[string]any {
	t.Helper()

	var document map[string]any

	if err := json.Unmarshal([]byte(text), &document); err != nil {
		t.Fatal(err)
	}

	return document
}

func encodeJSON(t *testing.T, value any) []byte {
	t.Helper()

	content, err := json.Marshal(value)

	if err != nil {
		t.Fatal(err)
	}

	return content
}

func TestDecodeManifestAcceptsPluginAndTheme(t *testing.T) {
	plugin, err := extension.DecodeManifest([]byte(pluginManifest))

	if err != nil {
		t.Fatalf("plugin manifest: %v", err)
	}

	if plugin.ID != "acme/server-status" || plugin.Kind != extension.KindPlugin {
		t.Errorf("plugin fields: %+v", plugin)
	}

	if got := plugin.Requests.EffectiveMemoryBytes(); got != 134217728 {
		t.Errorf("memory = %d", got)
	}

	if got := plugin.Requests.EffectiveDeadline(); got != 30*time.Second {
		t.Errorf("deadline = %v", got)
	}

	if got := plugin.Requests.Storage.EffectiveBytes(); got != 1048576 {
		t.Errorf("storage = %d", got)
	}

	empty := &extension.Requests{}

	if empty.EffectiveMemoryBytes() != extension.DefaultMemoryBytes || empty.EffectiveDeadline() != 10*time.Second {
		t.Errorf("defaults: %d %v", empty.EffectiveMemoryBytes(), empty.EffectiveDeadline())
	}

	var nilRequests *extension.Requests

	if nilRequests.EffectiveMemoryBytes() != extension.DefaultMemoryBytes || nilRequests.EffectiveDeadline() != 10*time.Second {
		t.Error("nil requests defaults")
	}

	theme, err := extension.DecodeManifest([]byte(themeManifest))

	if err != nil {
		t.Fatalf("theme manifest: %v", err)
	}

	if theme.Theme.CSS != "theme.css" || theme.Theme.Preview != "assets/preview.png" {
		t.Errorf("theme paths: %+v", theme.Theme)
	}
}

func TestDecodeManifestReportsProblemsWithPaths(t *testing.T) {
	cases := []struct {
		name    string
		text    string
		paths   []string
		message string
	}{
		{"unknown property", strings.Replace(pluginManifest, `"api": "v0alpha1",`, `"api": "v0alpha1", "extra": 1,`, 1), []string{"/extra"}, "unknown property"},
		{"duplicate property", strings.Replace(pluginManifest, `"version": "1.2.0",`, `"version": "1.2.0", "version": "1.2.0",`, 1), []string{"/version"}, "duplicate property"},
		{"wrong type", strings.Replace(pluginManifest, `"kind": "plugin"`, `"kind": 4`, 1), []string{"/kind"}, "expected string"},
		{"invalid JSON", `{"api":`, []string{""}, "invalid JSON"},
		{"bad id", mutate(t, pluginManifest, func(m map[string]any) { m["id"] = "Acme/Server" }), []string{"/id"}, "publisher/name"},
		{"long id part", mutate(t, pluginManifest, func(m map[string]any) { m["id"] = strings.Repeat("a", 65) + "/x" }), []string{"/id"}, "at most 64"},
		{"bad version", mutate(t, pluginManifest, func(m map[string]any) { m["version"] = "1.2" }), []string{"/version"}, "semantic version"},
		{"build metadata", mutate(t, pluginManifest, func(m map[string]any) { m["version"] = "1.2.3+build" }), []string{"/version"}, "build metadata"},
		{"bad runtime", mutate(t, pluginManifest, func(m map[string]any) { m["runtime"] = "not-a-range" }), []string{"/runtime"}, "not valid"},
		{"bad license", mutate(t, pluginManifest, func(m map[string]any) { m["license"] = strings.Repeat("x", 65) }), []string{"/license"}, "longer than 64"},
		{"publisher missing name", mutate(t, pluginManifest, func(m map[string]any) { m["publisher"] = map[string]any{} }), []string{"/publisher/name"}, "required"},
		{"publisher bad url", mutate(t, pluginManifest, func(m map[string]any) { m["publisher"].(map[string]any)["url"] = "ftp://example.com" }), []string{"/publisher/url"}, "http or https"},
		{"publisher bad email", mutate(t, pluginManifest, func(m map[string]any) { m["publisher"].(map[string]any)["email"] = "not-an-email" }), []string{"/publisher/email"}, "email"},
		{"dependencies self", mutate(t, pluginManifest, func(m map[string]any) { m["dependencies"] = map[string]any{"acme/server-status": "^1.0.0"} }), []string{"/dependencies/acme~1server-status"}, "itself"},
		{"dependencies bad range", mutate(t, pluginManifest, func(m map[string]any) { m["dependencies"] = map[string]any{"acme/ui": ">=wat"} }), []string{"/dependencies/acme~1ui"}, "not valid"},
		{"theme fields on plugin", mutate(t, themeManifest, func(m map[string]any) { m["kind"] = "plugin" }), []string{"/theme"}, "only allowed when kind is theme"},
		{"plugin without parts", mutate(t, pluginManifest, func(m map[string]any) { delete(m, "backend"); delete(m, "dashboard") }), []string{"/plugin"}, "backend, a dashboard"},
		{"backend not wasm", mutate(t, pluginManifest, func(m map[string]any) { m["backend"] = "backend/plugin.bin" }), []string{"/backend"}, ".wasm"},
		{"bad backend path", mutate(t, pluginManifest, func(m map[string]any) { m["backend"] = "../plugin.wasm" }), []string{"/backend"}, "unsupported"},
		{"memory too high", mutate(t, pluginManifest, func(m map[string]any) { m["requests"].(map[string]any)["memoryBytes"] = extension.MaxMemoryBytes + 1 }), []string{"/requests/memoryBytes"}, "must not exceed"},
		{"deadline too high", mutate(t, pluginManifest, func(m map[string]any) { m["requests"].(map[string]any)["deadlineSeconds"] = 61 }), []string{"/requests/deadlineSeconds"}, "must not exceed"},
		{"memory without backend", mutate(t, pluginManifest, func(m map[string]any) { delete(m, "backend") }), []string{"/requests/memoryBytes"}, "requires a backend"},
		{"forbidden permission", mutate(t, pluginManifest, func(m map[string]any) {
			m["requests"].(map[string]any)["permissions"] = []any{"secret.reveal", "secret.declassify", "datastore.reveal"}
		}), []string{"/requests/permissions/0", "/requests/permissions/1", "/requests/permissions/2"}, "cannot be requested"},
		{"duplicate permission", mutate(t, pluginManifest, func(m map[string]any) {
			m["requests"].(map[string]any)["permissions"] = []any{"instance.read", "instance.read"}
		}), []string{"/requests/permissions/1"}, "repeated"},
		{"host scheme", mutate(t, pluginManifest, func(m map[string]any) {
			m["requests"].(map[string]any)["outboundHosts"] = []any{"https://example.com"}
		}), []string{"/requests/outboundHosts/0"}, "bare host"},
		{"host port", mutate(t, pluginManifest, func(m map[string]any) {
			m["requests"].(map[string]any)["outboundHosts"] = []any{"example.com:443"}
		}), []string{"/requests/outboundHosts/0"}, "port"},
		{"host wildcard", mutate(t, pluginManifest, func(m map[string]any) {
			m["requests"].(map[string]any)["outboundHosts"] = []any{"*.example.com"}
		}), []string{"/requests/outboundHosts/0"}, "invalid"},
		{"bad event", mutate(t, pluginManifest, func(m map[string]any) {
			m["requests"].(map[string]any)["events"] = []any{"Deployment Held"}
		}), []string{"/requests/events/0"}, "event"},
		{"bad cron", mutate(t, pluginManifest, func(m map[string]any) {
			m["requests"].(map[string]any)["schedules"] = []any{map[string]any{"name": "refresh", "cron": "bad", "timeZone": "UTC"}}
		}), []string{"/requests/schedules/0/cron"}, "cron"},
		{"bad timezone", mutate(t, pluginManifest, func(m map[string]any) {
			m["requests"].(map[string]any)["schedules"] = []any{map[string]any{"name": "refresh", "cron": "* * * * *", "timeZone": "Mars/Olympus"}}
		}), []string{"/requests/schedules/0/timeZone"}, "IANA"},
		{"storage too high", mutate(t, pluginManifest, func(m map[string]any) {
			m["requests"].(map[string]any)["storage"] = map[string]any{"bytes": extension.MaxStorageBytes + 1}
		}), []string{"/requests/storage/bytes"}, "must not exceed"},
		{"point bad type", mutate(t, pluginManifest, func(m map[string]any) {
			m["dashboard"].(map[string]any)["extensionPoints"].([]any)[0].(map[string]any)["type"] = "workspace.sidebar"
		}), []string{"/dashboard/extensionPoints/0/type"}, "workspace.page"},
		{"point bad icon", mutate(t, pluginManifest, func(m map[string]any) {
			m["dashboard"].(map[string]any)["extensionPoints"].([]any)[0].(map[string]any)["icon"] = "rocket"
		}), []string{"/dashboard/extensionPoints/0/icon"}, "icon"},
		{"navigation on widget", mutate(t, pluginManifest, func(m map[string]any) {
			m["dashboard"].(map[string]any)["extensionPoints"].([]any)[0].(map[string]any)["navigation"] = "No"
		}), []string{"/dashboard/extensionPoints/0/navigation"}, "workspace.page"},
		{"point duplicate id", mutate(t, pluginManifest, func(m map[string]any) {
			m["dashboard"].(map[string]any)["extensionPoints"].([]any)[1].(map[string]any)["id"] = "overview"
		}), []string{"/dashboard/extensionPoints/1/id"}, "already used"},
		{"empty dashboard", mutate(t, pluginManifest, func(m map[string]any) { m["dashboard"] = map[string]any{} }), []string{"/dashboard"}, "entry"},
		{"setting bad type", mutate(t, pluginManifest, func(m map[string]any) {
			m["settings"].(map[string]any)["apiToken"].(map[string]any)["type"] = "secret"
		}), []string{"/settings/apiToken/type"}, "must be"},
		{"setting integer default string", mutate(t, pluginManifest, func(m map[string]any) {
			m["settings"].(map[string]any)["refreshSeconds"].(map[string]any)["default"] = "30"
		}), []string{"/settings/refreshSeconds/default"}, "integer"},
		{"setting min greater max", mutate(t, pluginManifest, func(m map[string]any) {
			m["settings"].(map[string]any)["refreshSeconds"].(map[string]any)["minimum"] = 400
		}), []string{"/settings/refreshSeconds/minimum"}, "greater than maximum"},
		{"setting enum on integer", mutate(t, pluginManifest, func(m map[string]any) {
			m["settings"].(map[string]any)["refreshSeconds"].(map[string]any)["enum"] = []any{"1"}
		}), []string{"/settings/refreshSeconds/enum"}, "only allowed for string"},
		{"setting default outside enum", mutate(t, pluginManifest, func(m map[string]any) {
			m["settings"].(map[string]any)["region"].(map[string]any)["default"] = "per"
		}), []string{"/settings/region/default"}, "enum"},
		{"setting default outside bounds", mutate(t, pluginManifest, func(m map[string]any) {
			m["settings"].(map[string]any)["refreshSeconds"].(map[string]any)["default"] = 2
		}), []string{"/settings/refreshSeconds/default"}, "minimum and maximum"},
		{"settings too many", mutate(t, pluginManifest, func(m map[string]any) {
			settings := map[string]any{}
			for index := 0; index < extension.MaxSettingCount+1; index++ {
				settings["s"+string(rune('a'+index%26))+strings.Repeat("x", index/26)] = map[string]any{"type": "string"}
			}
			m["settings"] = settings
		}), []string{"/settings"}, "more than"},
		{"theme missing tokens", mutate(t, themeManifest, func(m map[string]any) {
			m["theme"].(map[string]any)["tokens"].(map[string]any)["light"] = map[string]any{"color": "#fff"}
		}), []string{"/theme/tokens/light/color"}, "CSS custom property"},
		{"theme missing dark", mutate(t, themeManifest, func(m map[string]any) {
			delete(m["theme"].(map[string]any)["tokens"].(map[string]any), "dark")
		}), []string{"/theme/tokens/dark"}, "required"},
		{"theme with backend", mutate(t, themeManifest, func(m map[string]any) { m["backend"] = "plugin.wasm" }), []string{"/backend"}, "only allowed when kind is plugin"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := extension.DecodeManifest([]byte(testCase.text))

			if err == nil {
				t.Fatal("manifest was accepted")
			}

			var validation *extension.ValidationError

			if !asValidation(err, &validation) {
				t.Fatalf("error type %T: %v", err, err)
			}

			found := map[string]bool{}

			for _, problem := range validation.Problems {
				found[problem.Path] = true
			}

			for _, path := range testCase.paths {
				if !found[path] {
					t.Errorf("missing path %q in %+v", path, validation.Problems)
				}
			}

			if !strings.Contains(err.Error(), testCase.message) {
				t.Errorf("message %q does not contain %q", err.Error(), testCase.message)
			}
		})
	}
}

func asValidation(err error, target **extension.ValidationError) bool {
	validation, ok := err.(*extension.ValidationError)

	if ok {
		*target = validation
	}

	return ok
}

func mutate(t *testing.T, text string, change func(map[string]any)) string {
	t.Helper()

	document := manifestObject(t, text)
	change(document)

	return string(encodeJSON(t, document))
}

func TestManifestReportsEveryProblem(t *testing.T) {
	document := manifestObject(t, pluginManifest)
	document["api"] = "v9"
	document["id"] = "BAD"
	document["version"] = "nope"
	document["runtime"] = "nope"
	document["license"] = "fine"

	_, err := extension.DecodeManifest(encodeJSON(t, document))
	validation, ok := err.(*extension.ValidationError)

	if !ok {
		t.Fatalf("error type %T: %v", err, err)
	}

	paths := map[string]bool{}

	for _, problem := range validation.Problems {
		paths[problem.Path] = true
	}

	for _, path := range []string{"/api", "/id", "/version", "/runtime"} {
		if !paths[path] {
			t.Errorf("missing %s in %+v", path, validation.Problems)
		}
	}
}

func loadSchema(t *testing.T) *jsonschema.Schema {
	t.Helper()

	content, err := os.ReadFile(filepath.Join("..", "..", "api", "extension-manifest.schema.json"))

	if err != nil {
		t.Fatal(err)
	}

	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(content))

	if err != nil {
		t.Fatal(err)
	}

	compiler := jsonschema.NewCompiler()

	if err := compiler.AddResource("extension-manifest.schema.json", document); err != nil {
		t.Fatal(err)
	}

	schema, err := compiler.Compile("extension-manifest.schema.json")

	if err != nil {
		t.Fatal(err)
	}

	return schema
}

func TestSchemaAgreesWithValidation(t *testing.T) {
	schema := loadSchema(t)

	type agreementCase struct {
		name string
		text string
	}

	cases := []agreementCase{
		{"plugin", pluginManifest},
		{"theme", themeManifest},
		{"unknown property", mutate(t, pluginManifest, func(m map[string]any) { m["extra"] = true })},
		{"missing api", mutate(t, pluginManifest, func(m map[string]any) { delete(m, "api") })},
		{"bad api", mutate(t, pluginManifest, func(m map[string]any) { m["api"] = "v0alpha2" })},
		{"bad id uppercase", mutate(t, pluginManifest, func(m map[string]any) { m["id"] = "Acme/tool" })},
		{"bad id slash", mutate(t, pluginManifest, func(m map[string]any) { m["id"] = "acme/tool/extra" })},
		{"bad version", mutate(t, pluginManifest, func(m map[string]any) { m["version"] = "1.2" })},
		{"build metadata", mutate(t, pluginManifest, func(m map[string]any) { m["version"] = "1.2.3+build" })},
		{"bad kind", mutate(t, pluginManifest, func(m map[string]any) { m["kind"] = "widget" })},
		{"missing publisher name", mutate(t, pluginManifest, func(m map[string]any) { m["publisher"] = map[string]any{} })},
		{"publisher bad url", mutate(t, pluginManifest, func(m map[string]any) { m["publisher"].(map[string]any)["url"] = "ftp://example.com" })},
		{"publisher bad email", mutate(t, pluginManifest, func(m map[string]any) { m["publisher"].(map[string]any)["email"] = "not-an-email" })},
		{"empty name", mutate(t, pluginManifest, func(m map[string]any) { m["name"] = "" })},
		{"padded name", mutate(t, pluginManifest, func(m map[string]any) { m["name"] = " name" })},
		{"untrimmed description", mutate(t, pluginManifest, func(m map[string]any) { m["description"] = "description " })},
		{"license too long", mutate(t, pluginManifest, func(m map[string]any) { m["license"] = strings.Repeat("x", 65) })},
		{"empty dependency range", mutate(t, pluginManifest, func(m map[string]any) { m["dependencies"] = map[string]any{"acme/ui": ""} })},
		{"bad dependency name", mutate(t, pluginManifest, func(m map[string]any) { m["dependencies"] = map[string]any{"Acme/ui": "^1.0.0"} })},
		{"theme missing theme", mutate(t, themeManifest, func(m map[string]any) { delete(m, "theme") })},
		{"theme with dashboard", mutate(t, themeManifest, func(m map[string]any) { m["dashboard"] = map[string]any{"entry": "index.html"} })},
		{"theme missing dark", mutate(t, themeManifest, func(m map[string]any) { delete(m["theme"].(map[string]any)["tokens"].(map[string]any), "dark") })},
		{"theme bad token name", mutate(t, themeManifest, func(m map[string]any) {
			m["theme"].(map[string]any)["tokens"].(map[string]any)["light"].(map[string]any)["color"] = "#fff"
		})},
		{"theme empty token value", mutate(t, themeManifest, func(m map[string]any) {
			m["theme"].(map[string]any)["tokens"].(map[string]any)["light"].(map[string]any)["--x"] = ""
		})},
		{"theme bad css path", mutate(t, themeManifest, func(m map[string]any) { m["theme"].(map[string]any)["css"] = "../theme.css" })},
		{"plugin without parts", mutate(t, pluginManifest, func(m map[string]any) { delete(m, "backend"); delete(m, "dashboard") })},
		{"plugin with theme", mutate(t, pluginManifest, func(m map[string]any) {
			m["theme"] = map[string]any{"tokens": map[string]any{"light": map[string]any{}, "dark": map[string]any{}}}
		})},
		{"backend not wasm", mutate(t, pluginManifest, func(m map[string]any) { m["backend"] = "backend/plugin.bin" })},
		{"backend absolute", mutate(t, pluginManifest, func(m map[string]any) { m["backend"] = "/plugin.wasm" })},
		{"empty dashboard", mutate(t, pluginManifest, func(m map[string]any) { m["dashboard"] = map[string]any{} })},
		{"point bad type", mutate(t, pluginManifest, func(m map[string]any) {
			m["dashboard"].(map[string]any)["extensionPoints"].([]any)[0].(map[string]any)["type"] = "other"
		})},
		{"point bad icon", mutate(t, pluginManifest, func(m map[string]any) {
			m["dashboard"].(map[string]any)["extensionPoints"].([]any)[0].(map[string]any)["icon"] = "rocket"
		})},
		{"navigation on widget", mutate(t, pluginManifest, func(m map[string]any) {
			m["dashboard"].(map[string]any)["extensionPoints"].([]any)[0].(map[string]any)["navigation"] = "Nav"
		})},
		{"navigation on page", mutate(t, pluginManifest, func(m map[string]any) {
			m["dashboard"].(map[string]any)["extensionPoints"].([]any)[2].(map[string]any)["navigation"] = "Servers"
		})},
		{"forbidden permission", mutate(t, pluginManifest, func(m map[string]any) { m["requests"].(map[string]any)["permissions"] = []any{"secret.reveal"} })},
		{"host scheme", mutate(t, pluginManifest, func(m map[string]any) { m["requests"].(map[string]any)["outboundHosts"] = []any{"https://example.com"} })},
		{"host port", mutate(t, pluginManifest, func(m map[string]any) { m["requests"].(map[string]any)["outboundHosts"] = []any{"example.com:80"} })},
		{"host wildcard", mutate(t, pluginManifest, func(m map[string]any) { m["requests"].(map[string]any)["outboundHosts"] = []any{"*.example.com"} })},
		{"host valid ip", mutate(t, pluginManifest, func(m map[string]any) { m["requests"].(map[string]any)["outboundHosts"] = []any{"192.0.2.1"} })},
		{"bad event", mutate(t, pluginManifest, func(m map[string]any) { m["requests"].(map[string]any)["events"] = []any{"Bad Event"} })},
		{"empty event", mutate(t, pluginManifest, func(m map[string]any) { m["requests"].(map[string]any)["events"] = []any{""} })},
		{"memory negative", mutate(t, pluginManifest, func(m map[string]any) { m["requests"].(map[string]any)["memoryBytes"] = -1 })},
		{"memory too high", mutate(t, pluginManifest, func(m map[string]any) { m["requests"].(map[string]any)["memoryBytes"] = extension.MaxMemoryBytes + 1 })},
		{"deadline too high", mutate(t, pluginManifest, func(m map[string]any) { m["requests"].(map[string]any)["deadlineSeconds"] = 61 })},
		{"memory without backend", mutate(t, pluginManifest, func(m map[string]any) { delete(m, "backend") })},
		{"storage too high", mutate(t, pluginManifest, func(m map[string]any) {
			m["requests"].(map[string]any)["storage"] = map[string]any{"bytes": extension.MaxStorageBytes + 1}
		})},
		{"storage negative", mutate(t, pluginManifest, func(m map[string]any) { m["requests"].(map[string]any)["storage"] = map[string]any{"bytes": -1} })},
		{"setting bad type", mutate(t, pluginManifest, func(m map[string]any) { m["settings"].(map[string]any)["verbose"].(map[string]any)["type"] = "text" })},
		{"setting bad name", mutate(t, pluginManifest, func(m map[string]any) { m["settings"].(map[string]any)["1bad"] = map[string]any{"type": "string"} })},
		{"setting string default number", mutate(t, pluginManifest, func(m map[string]any) { m["settings"].(map[string]any)["apiToken"].(map[string]any)["default"] = 5 })},
		{"setting integer default fraction", mutate(t, pluginManifest, func(m map[string]any) {
			m["settings"].(map[string]any)["refreshSeconds"].(map[string]any)["default"] = 1.5
		})},
		{"setting integer min fraction", mutate(t, pluginManifest, func(m map[string]any) {
			m["settings"].(map[string]any)["refreshSeconds"].(map[string]any)["minimum"] = 1.5
		})},
		{"setting boolean minimum", mutate(t, pluginManifest, func(m map[string]any) { m["settings"].(map[string]any)["verbose"].(map[string]any)["minimum"] = 1 })},
		{"setting integer enum", mutate(t, pluginManifest, func(m map[string]any) {
			m["settings"].(map[string]any)["refreshSeconds"].(map[string]any)["enum"] = []any{"1"}
		})},
		{"setting enum duplicate", mutate(t, pluginManifest, func(m map[string]any) {
			m["settings"].(map[string]any)["region"].(map[string]any)["enum"] = []any{"syd", "syd"}
		})},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, goErr := extension.DecodeManifest([]byte(testCase.text))

			document, err := jsonschema.UnmarshalJSON(strings.NewReader(testCase.text))

			if err != nil {
				t.Fatal(err)
			}

			schemaErr := schema.Validate(document)

			if (goErr == nil) != (schemaErr == nil) {
				t.Errorf("disagreement: go=%v schema=%v", goErr, schemaErr)
			}
		})
	}
}

func TestSchemaCoversEveryManifestFieldAndIcon(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("..", "..", "api", "extension-manifest.schema.json"))

	if err != nil {
		t.Fatal(err)
	}

	var document map[string]any

	if err := json.Unmarshal(content, &document); err != nil {
		t.Fatal(err)
	}

	rootProperties := document["properties"].(map[string]any)
	definitions := document["$defs"].(map[string]any)

	check := func(name string, fields any) {
		t.Helper()

		properties := map[string]bool{}

		for _, field := range reflect.VisibleFields(reflect.TypeOf(fields)) {
			tag := strings.Split(field.Tag.Get("json"), ",")[0]

			if tag != "" && tag != "-" {
				properties[tag] = true
			}
		}

		target := rootProperties

		if name == "tokens" {
			theme := rootProperties["theme"].(map[string]any)
			tokenObject := theme["properties"].(map[string]any)["tokens"].(map[string]any)
			target = tokenObject["properties"].(map[string]any)
		} else if name != "manifest" {
			if candidate, ok := rootProperties[name].(map[string]any); ok {
				target = candidate["properties"].(map[string]any)
			} else {
				target = definitions[name].(map[string]any)["properties"].(map[string]any)
			}
		}

		for property := range properties {
			if _, exists := target[property]; !exists {
				t.Errorf("%s is missing schema property %q", name, property)
			}
		}

		for property := range target {
			if !properties[property] {
				t.Errorf("%s schema has unexpected property %q", name, property)
			}
		}
	}

	check("manifest", extension.Manifest{})
	check("publisher", extension.Publisher{})
	check("dashboard", extension.Dashboard{})
	check("extensionPoint", extension.ExtensionPoint{})
	check("requests", extension.Requests{})
	check("schedule", extension.Schedule{})
	check("storage", extension.StorageLimit{})
	check("setting", extension.Setting{})
	check("theme", extension.Theme{})
	check("tokens", extension.ThemeTokens{})

	iconSchema := definitions["extensionPoint"].(map[string]any)["properties"].(map[string]any)["icon"].(map[string]any)
	iconValues := iconSchema["enum"].([]any)
	icons := extension.IconNames()
	seen := map[string]bool{}

	for _, value := range iconValues {
		seen[value.(string)] = true
	}

	if len(iconValues) != len(icons) {
		t.Errorf("icon enum has %d entries, Go has %d", len(iconValues), len(icons))
	}

	for _, icon := range icons {
		if !seen[icon] {
			t.Errorf("schema is missing icon %q", icon)
		}
	}

	requests := rootProperties["requests"].(map[string]any)["properties"].(map[string]any)
	permissionSchema := requests["permissions"].(map[string]any)["items"].(map[string]any)
	notValues := permissionSchema["not"].(map[string]any)["enum"].([]any)

	for _, forbidden := range []string{"secret.reveal", "secret.declassify", "datastore.reveal"} {
		if !slices.ContainsFunc(notValues, func(value any) bool { return value == forbidden }) {
			t.Errorf("schema does not forbid %q", forbidden)
		}
	}
}
