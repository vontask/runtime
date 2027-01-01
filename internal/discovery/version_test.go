package discovery

import "testing"

func TestSucceedsNameComparesEverythingButTheVersion(t *testing.T) {
	for _, sample := range []struct {
		former, latter string
		want           bool
	}{
		{"plugins/plugin-1.0.jar", "plugins/plugin-1.1.jar", true},
		{"plugins/plugin.jar", "plugins/plugin-v2.jar", true},
		{"plugins/WorldEdit-bukkit-7.3.0-SNAPSHOT.jar", "plugins/worldedit-bukkit-7.3.1-beta-02.jar", true},
		{"tool_1.0+5-1a2b3c4d.jar", "tool_1.0+6-5e6f7a8b.jar", true},
		{"plugins/plugin-1.0.jar", "plugins/plugin-1.0.jar", false},
		{"plugins/plugin-1.0.jar", "other/plugin-1.1.jar", false},
		{"plugins/plugin-1.0.jar", "plugins/plugin-api-1.1.jar", false},
		{"plugins/plugin-1.0.jar", "plugins/plugin-1.1.zip", false},
		{"1.0.jar", "1.1.jar", false},
	} {
		if got := SucceedsName(sample.former, sample.latter); got != sample.want {
			t.Errorf("SucceedsName(%q, %q) = %v", sample.former, sample.latter, got)
		}
	}
}
