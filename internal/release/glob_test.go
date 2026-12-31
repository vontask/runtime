package release

import "testing"

func TestBoundedSettingPaths(t *testing.T) {
	for _, name := range []string{
		"server.properties", "*.yml", "config/*.properties", "config/*/settings.yml", "a?.json", ".env*", "*",
		"plugins/*/config.toml",
	} {
		if err := CheckSettingPath(name); err != nil {
			t.Errorf("%q was refused: %v", name, err)
		}
	}

	for _, name := range []string{
		"", "../*.yml", "config/../*.yml", "/etc/*.yml", "config//*.yml", "config/**/*.yml", "a**b.yml",
		"[a]*.yml", "{a,b}*.yml", `a\*.yml`, "C:/*.yml", ".runtime/*", ".*/*.yml", "a./*.yml", "a /*.yml",
		"a\n*.yml", "a:b.yml", "a>b.yml", "*.yml/../x",
	} {
		if err := CheckSettingPath(name); err == nil {
			t.Errorf("%q was accepted", name)
		}
	}
}

func TestSettingPathMatchesWithinSegments(t *testing.T) {
	for _, test := range []struct {
		pattern string
		name    string
		match   bool
	}{
		{"server.properties", "server.properties", true},
		{"server.properties", "Server.properties", false},
		{"*.yml", "server.yml", true},
		{"*.yml", ".server.yml", false},
		{"*.yml", "config/server.yml", false},
		{"config/*.properties", "config/server.properties", true},
		{"config/*.properties", "config/.server.properties", false},
		{"config/*.properties", "config/sub/server.properties", false},
		{"config/*.properties", "config/server.yml", false},
		{"a?.json", "ab.json", true},
		{"a?.json", "a.json", false},
		{"a?.json", "a猫.json", true},
		{"plugins/*/settings.yml", "plugins/one/settings.yml", true},
		{"plugins/*/settings.yml", "plugins/one/two/settings.yml", false},
		{".env*", ".env.local", true},
		{"*", ".hidden", false},
		{"*", "visible", true},
	} {
		if got := MatchSettingPath(test.pattern, test.name); got != test.match {
			t.Errorf("%q matches %q = %v", test.pattern, test.name, got)
		}
	}
}

func TestSettingPathsOverlapConservatively(t *testing.T) {
	for _, test := range []struct {
		left  string
		right string
		over  bool
	}{
		{"*.yml", "*.yml", true},
		{"*.yml", "server.yml", true},
		{"*.yml", "*.yaml", false},
		{"*.yml", "*.json", false},
		{"*.yml", "config/*.yml", false},
		{"config/*.properties", "config/server.properties", true},
		{"config/*.properties", "config/*.properties", true},
		{"config/*.properties", "other/*.properties", false},
		{"a*.yml", "b*.yml", false},
		{"a?c", "abc", true},
		{"a?c", "ac", false},
		{"*", ".env", false},
		{".*", ".env", true},
		{"Foo.YML", "foo.yml", true},
		{"config/*/settings.yml", "config/app/settings.yml", true},
		{"config/*/settings.yml", "config/app/other.yml", false},
	} {
		if got := SettingPathsOverlap(test.left, test.right); got != test.over {
			t.Errorf("%q overlaps %q = %v", test.left, test.right, got)
		}
	}
}

func TestSettingPathMayMatchBelow(t *testing.T) {
	for _, test := range []struct {
		pattern   string
		directory string
		below     bool
	}{
		{"config/*.properties", "config", true},
		{"config/*.properties", "other", false},
		{"*.properties", "config", false},
		{"*/*.properties", "config", true},
		{"config", "config", true},
		{"config", "config/sub", false},
		{"config/*/settings.yml", "config/sub", true},
		{"config/*/settings.yml", "config", true},
		{"Config/*.YML", "config", true},
		{"*", "config", true},
	} {
		if got := SettingPathMayMatchBelow(test.pattern, test.directory); got != test.below {
			t.Errorf("%q below %q = %v", test.pattern, test.directory, got)
		}
	}
}
