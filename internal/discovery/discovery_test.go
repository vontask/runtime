package discovery

import (
	"strings"
	"testing"
)

func TestPatterns(t *testing.T) {
	for _, example := range []struct {
		pattern string
		name    string
		matches bool
		reaches bool
	}{
		{"**", "a/b/c.yml", true, true},
		{"**", "a", true, true},
		{"plugins/**", "plugins/A/config.yml", true, true},
		{"plugins/**", "plugins", true, true},
		{"plugins/**", "world", false, false},
		{"plugins/*/config.yml", "plugins/A/config.yml", true, false},
		{"plugins/*/config.yml", "plugins/A", false, true},
		{"plugins/*/config.yml", "plugins/A/B/config.yml", false, false},
		{"**/*.yml", "a/b/c.yml", true, true},
		{"**/*.yml", "c.yml", true, true},
		{"**/lang/**/*.yml", "x/lang/y/z/en.yml", true, true},
		{"**/lang/**/*.yml", "x/other/en.yml", false, true},
		{"*.yml", "a/c.yml", false, false},
		{"config/[a-c]*.json", "config/beta.json", true, false},
		{"config/[a-c]*.json", "config/delta.json", false, false},
	} {
		patterns := ParsePatterns([]string{example.pattern})

		if Matches(patterns, example.name) != example.matches || Reaches(patterns, example.name) != example.reaches {
			t.Errorf("%s against %s: matches %v, reaches %v", example.pattern, example.name,
				Matches(patterns, example.name), Reaches(patterns, example.name))
		}
	}

	if len(ParsePatterns([]string{"[", "", "a"})) != 1 {
		t.Error("an invalid pattern was kept")
	}
}

func TestNames(t *testing.T) {
	for name, expected := range map[string]Reason{
		"app/.env.example":                       "",
		"config/clientSecret.json":               "",
		"templates/forgot-password.html":         "",
		"src/password.js":                        "",
		"docs/secrets.md":                        "",
		"plugins/Essentials/config.yml":          "",
		"plugins/KeyBindings/keys.yml":           "",
		"server.properties":                      "",
		"tokenizer.json":                         "",
		"logs/latest.log":                        Log,
		"logs/2026-01-01-1.log.gz":               Log,
		"plugins/X/debug.log.3":                  Log,
		"crash-reports/crash-1.txt":              Log,
		"catalogue.yml":                          "",
		"blog/post.txt":                          "",
		"data/app.sqlite":                        Database,
		"data/app.sqlite-wal":                    Database,
		"world/region/r.0.0.mca":                 Database,
		"backup.sql":                             "",
		"data/dump.rdb":                          Database,
		"composer.lock":                          "",
		"config/database.yml":                    "",
		"config/session/settings.yml":            "",
		"config/log/log4j2.xml":                  "",
		"data/session/abc.json":                  Session,
		"plugins/LuckPerms/luckperms-h2.mv.db":   Database,
		"world/session.lock":                     Session,
		"storage/sessions/abcdef":                Session,
		"tmp/sess_0123456789abcdef":              Session,
		"config/obsession.yml":                   "",
		"plugins/Lang/messages_en.yml":           "",
		"plugins/WorldGuard/worlds/w/config.yml": "",
	} {
		if found := JudgeName(name); found != expected {
			t.Errorf("%s: %q instead of %q", name, found, expected)
		}
	}
}

func TestContentKinds(t *testing.T) {
	for name, example := range map[string]struct {
		content  string
		expected Reason
	}{
		"text":     {"a: ü\n", ""},
		"empty":    {"", ""},
		"nul":      {"a\x00b", Binary},
		"latin":    {"caf\xe9", Binary},
		"sqlite":   {"SQLite format 3\x00rest", Database},
		"limit":    {strings.Repeat("a", ContentLimit), ""},
		"over":     {strings.Repeat("a", ContentLimit+1), TooLarge},
		"utf-16":   {"\xff\xfea\x00", Binary},
		"big null": {strings.Repeat("a", ContentLimit) + "\x00", Binary},
	} {
		if reason := Judge("data/file", []byte(example.content)); reason != example.expected {
			t.Errorf("%s: %q instead of %q", name, reason, example.expected)
		}
	}
}
