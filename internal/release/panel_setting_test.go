package release

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPanelNumbersKeepTheirType(t *testing.T) {
	patch := json.RawMessage(`{"operations":[{"op":"set","path":["a"],"value":"${runtime.panel.port}"},
		{"op":"set","path":["b"],"value":"x:${runtime.panel.port}"},{"op":"set","path":["c"],"value":"${runtime.port.web}"}]}`)
	replace := func(text string) (string, error) {
		return strings.NewReplacer("${runtime.panel.port}", "25565", "${runtime.port.web}", "80").Replace(text), nil
	}

	for path, want := range map[string][]string{
		"a.yml":             {`"value":25565`, `"value":"x:25565"`, `"value":"80"`},
		"server.properties": {`"value":"25565"`, `"value":"x:25565"`, `"value":"80"`},
	} {
		found, err := Setting{Path: path, Patch: patch}.Expand(replace)

		if err != nil {
			t.Fatal(err)
		}

		for _, part := range want {
			if !strings.Contains(string(found.Patch), part) {
				t.Errorf("%s: %s lacks %s", path, found.Patch, part)
			}
		}
	}
}
