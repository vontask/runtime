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
		".env":                                   Credentials,
		"app/.env.production":                    Credentials,
		"app/.env.example":                       "",
		"config/prod.env":                        Credentials,
		"forwarding.secret":                      Credentials,
		"tls/server.pem":                         Credentials,
		"tls/server.KEY":                         Credentials,
		"home/.ssh/config":                       Credentials,
		"home/.ssh/id_ed25519":                   Credentials,
		"secrets/anything.txt":                   Credentials,
		"config/db-credentials.yml":              Credentials,
		"config/clientSecret.json":               "",
		"config/client_secret_123.json":          Credentials,
		"config/service-account.json":            Credentials,
		"config/admin-password.txt":              Credentials,
		"terraform.tfstate":                      Credentials,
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
		"backup.sql":                             Database,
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

func TestCredentials(t *testing.T) {
	// Joined here, because scanners would otherwise report this file.
	letters := "aB3dE5gH7jK9mN1pQ3sT5vW7yZ9bC1dF3hJ5"

	for name, content := range map[string]string{
		"yaml":                 "database:\n  user: app\n  password: hunter2\n",
		"yaml number":          "password: 1234\n",
		"yaml list":            "passwords:\n  - hunter2\n",
		"yaml block":           "secret: |\n  line one\n",
		"flow list":            "tokens: [\"" + letters + "\"]\n",
		"json":                 `{"db":{"user":"app","password":"s3cr3t"}}`,
		"json camel case":      `{"clientSecret": "0a1b2c3d4e"}`,
		"json lines":           "{\n  \"apiKeys\": [\n    \"" + letters + "\"\n  ]\n}",
		"properties":           "rcon.port=25575\nrcon.password=letmein\n",
		"properties with hash": "db.password=#1sharp\n",
		"toml":                 "[mysql]\npasswd = 'swordfish'\n",
		"ini":                  "; settings\nDB_PASS=swordfish\n",
		"xml element":          "<server><password>swordfish</password></server>",
		"xml attribute":        `<datasource user="sa" password="swordfish"/>`,
		"xml property":         `<property name="jdbc.password" value="swordfish"/>`,
		"environment list":     "env:\n  - name: DB_PASSWORD\n    value: swordfish\n",
		"commented out":        "# password: swordfish\n",
		"passphrase":           "passphrase: correct horse battery staple\n",
		"numbered":             "api_key_2: 0123456789abcdef\n",
		"concatenated":         "mysqlpassword: swordfish\n",
		"shell":                "export MYSQL_PWD=swordfish\n",
		"lua literal":          `Config.Password = "swordfish"`,
		"connection address":   "url: postgres://app:swordfish@db:5432/app\n",
		"redis address":        "redis://:swordfish@cache:6379/0",
		"query":                "endpoint: https://api.test/v1?user=a&token=0123456789abcdef\n",
		"command line":         "command: backup --password swordfish\n",
		"jdbc":                 "jdbc:sqlserver://db;user=sa;password=swordfish\n",
		"private key":          "-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----\n",
		"plain private key":    "text\n-----BEGIN PRIVATE KEY-----\nabc\n",
		"aws":                  "id: AKIA" + "IOSFODNN7EXAMPLE\n",
		"github":               "x: ghp" + "_" + letters + "\n",
		"slack":                "x: xoxb" + "-123456789012-abcdefghij\n",
		"stripe":               "x: sk" + "_live_" + letters[:24] + "\n",
		"google":               "x: AIza" + letters[:35] + "\n",
		"discord webhook":      "log: https://discord.com/api/webhooks/123456789/" + letters + "\n",
		"telegram":             "bot: 123456789:" + letters[:35] + "\n",
		"jwt":                  "x: eyJ" + letters[:12] + ".eyJ" + letters[:12] + "." + letters[:12] + "\n",
		"bcrypt":               "admin: $2y$10$" + strings.Repeat("a", 53) + "\n",
		"basic auth":           "Authorization: Basic dXNlcjpwYXNz\n",
		"runtime token":        "x: vtr" + "_" + strings.Repeat("ABCDEFG2", 6) + "\n",
		"npmrc":                "//registry.npmjs.org/:_authToken=0123456789abcdef\n",
		"encryption key":       "encryption-key: 0123456789abcdef0123\n",
		"windows lines":        "password: swordfish\r\nuser: a\r\n",
	} {
		if reason := Judge("config/file.txt", []byte(content)); reason != Credentials {
			t.Errorf("%s was not recognised: %q", name, reason)
		}
	}
}

func TestHarmlessContent(t *testing.T) {
	for name, content := range map[string]string{
		"plugin settings":     "prefix: '&7[Server]'\nmax-players: 100\ncooldowns:\n  heal: 30\n",
		"empty password":      "rcon.password=\nenable-rcon=false\n",
		"empty in yaml":       "password: ''\nuser: root\n",
		"empty before key":    "password:\nuser: root\n",
		"null":                "password: null\ntoken: ~\n",
		"reference":           "password: ${db.password}\ntoken: \"${api.token}\"\n",
		"environment":         "password: $DB_PASSWORD\nsecret: %SECRET%\n",
		"template":            "password: {{ vault.password }}\n",
		"placeholder":         "password: <password>\ntoken: your-token-here\napi_key: YOUR_API_KEY\nsecret: xxxx\n",
		"stars":               "password: ********\n",
		"policy":              "password-min-length: 12\nmax-tokens: 4096\ntoken-expiry-seconds: 3600\n",
		"messages":            "enter-password: 'Please enter your password.'\npassword: \"Your password is wrong\"\n",
		"secret file":         "forwarding-secret-file = \"forwarding.secret\"\n",
		"flag":                "secret: false\npass: true\n",
		"grammar":             "token: identifier\ntokens: keyword\n",
		"public key":          "key: ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA\npublic-key: 0123456789abcdef0123456789\n",
		"certificate":         "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n",
		"digest":              "sha256: e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855\n",
		"uuid":                "id: 01890a5d-ac96-774b-bcce-b302099a8057\n",
		"address":             "url: https://example.com:8443/path@2\nsite: http://localhost:8080/\n",
		"address placeholder": "url: postgres://user:${db.password}@db/app\n",
		"keybindings":         "key: ctrl+shift+p\nhotkey: F12\n",
		"permissions":         "essentials.passthrough: true\nbypass: 5\ncompass: north\n",
		"nested object":       "password:\n  min-length: 8\n",
		"greater than":        "if tokens > 5 then bonus > 10\n",
		"html":                "<label for=\"password\">Password</label>\n",
	} {
		if reason := Judge("config/file.yml", []byte(content)); reason != "" {
			t.Errorf("%s was withheld as %s", name, reason)
		}
	}

	code := "const password = request.body.password;\nlet token = await fetchToken(user);\nif (password === other) {}\n"

	if reason := Judge("scripts/login.js", []byte(code)); reason != "" {
		t.Errorf("code without a literal was withheld as %s", reason)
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
