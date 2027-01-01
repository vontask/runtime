package sensitive

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/resolve"
)

// letters and the prefixes below are joined here, because scanners would otherwise report this file.
const letters = "aB3dE5gH7jK9mN1pQ3sT5vW7yZ9bC1dF3hJ5"

// want is a finding: its key or, in text, its reference, then its kind and confidence.
type want struct {
	place, kind, confidence string
}

// inspect also proves that the masked text holds no value, and that the values give back the content.
func inspect(t *testing.T, rules []protocol.DetectionRule, path string, content string) (Report, string) {
	t.Helper()

	report := NewDetector(rules).Inspect(path, []byte(content))
	masked, findings, ok := report.Mask([]byte(content))

	if ok == report.Whole {
		t.Fatalf("masked %v although whole is %v", ok, report.Whole)
	}

	if !ok {
		return report, ""
	}

	values := map[string]string{}

	for index, finding := range report.Findings {
		if _, exists := values[finding.Reference]; exists || !resolve.ValidVariableName(finding.Reference) {
			t.Errorf("the reference %q is invalid or used twice", finding.Reference)
		}

		values[finding.Reference] = content[finding.Start:finding.End]

		if findings[index].Reference != finding.Reference || finding.Line < 1 {
			t.Errorf("finding %d is %+v", index, findings[index])
		}
	}

	restored, err := resolve.Substitute(masked, values)

	if err != nil || string(restored) != content {
		t.Errorf("the values do not give back the content: %v\n%s", err, restored)
	}

	// The control plane examines what it receives again, and must not find anything that the agent has replaced.
	if again := NewDetector(nil).Inspect(path, masked); len(again.Findings) != 0 && rules == nil {
		t.Errorf("the masked text still has %v:\n%s", describe(again), masked)
	}

	return report, string(masked)
}

func describe(report Report) []want {
	var found []want

	for _, finding := range report.Findings {
		place := strings.Join(finding.Key, ".")

		if place == "" {
			place = finding.Reference
		}

		found = append(found, want{place, finding.Kind, finding.Confidence})
	}

	return found
}

func TestRealisticFiles(t *testing.T) {
	webhook := "https://discord.com/api/webhooks/123456789/" + letters

	for name, example := range map[string]struct {
		path, content string
		wants         []want
	}{
		"plugin settings in yaml": {
			"plugins/Essentials/config.yml",
			"# Storage\nserver-name: lobby\nstorage-method: mysql\ndata:\n  address: db.internal:3306\n" +
				"  database: perms\n" +
				"  username: app\n  password: 'hunter2'\n  pool-settings:\n    maximum-pool-size: 10\n" +
				"password-min-length: 8\ntokenizer: standard\nkeyboard: us\n",
			[]want{{"data.password", KindName, Likely}},
		},
		"sections in yaml": {
			"config/app.yml",
			"database:\n  host: db\n  user: app\n  pass: swordfish\nredis:\n  auth: " + letters + "\n  key: players\n" +
				"smtp:\n  pass: 1234\noauth:\n  client-id: abc\n  key: 0a1b2c3d4e5f\nintegrations:\n  weather:\n" +
				"    key: " +
				letters + "\ntravel:\n  pass: north\nhotkeys:\n  key: ctrl+shift+p\n",
			[]want{
				{"database.pass", KindSection, Likely}, {"redis.auth", KindSection, Likely},
				{"smtp.pass", KindSection, Likely}, {"oauth.key", KindSection, Likely},
				{"integrations.weather.key", KindSection, Likely}, {"travel.pass", KindName, Possible},
			},
		},
		"environment list in yaml": {
			"deploy/compose.yml",
			"services:\n  web:\n    environment:\n      - DB_HOST=db\n      - DB_PASSWORD=swordfish\n    env:\n" +
				"      - name: API_TOKEN\n        value: 0123456789abcdef\n      - name: MODE\n" +
				"        value: production1\n",
			[]want{
				{"services.web.environment.1", KindName, Likely}, {"services.web.env.0.value", KindName, Likely},
			},
		},
		"named secrets in yaml": {
			"config/access.yml",
			"passwords:\n  alice: swordfish\n  bob: ${bob.password}\ntokens:\n  - " + letters + "\napi-keys:\n" +
				"  maps: abc123def456\n" +
				"credentials:\n  username: app\n  value: hunter2\n",
			[]want{
				{"passwords.alice", KindSection, Likely}, {"tokens.0", KindName, Likely},
				{"api-keys.maps", KindSection, Likely}, {"credentials.value", KindSection, Likely},
			},
		},
		"known forms in yaml": {
			"config/bot.yml",
			"author: ghp" + "_" + letters + "\nlog: " + webhook + "\nurl: postgres://app:swordfish@db:5432/app\n" +
				"plain: postgres://db:5432/app\nkey: |\n  -----BEGIN OPENSSH PRIVATE KEY-----\n  abc\n" +
				"  -----END OPENSSH PRIVATE KEY-----\n",
			[]want{
				{"author", KindFormat, Certain}, {"log", KindAddress, Certain}, {"url", KindAddress, Certain},
				{"key", KindFormat, Certain},
			},
		},
		"signed addresses in yaml": {
			"config/downloads.yml",
			"bundle: https://b.s3.amazonaws.com/f?X-Amz-Expires=60&X-Amz-Signature=" + strings.Repeat("ab12", 16) +
				"\nblob: https://a.blob.core.windows.net/c?sv=2024&sig=abc123def456\n" +
				"feed: https://x.test/feed?user=a&token=0a1b2c3d4e\n" +
				"search: https://x.test/find?q=token&page=2\n",
			[]want{
				{"bundle", KindAddress, Certain}, {"blob", KindAddress, Certain}, {"feed", KindAddress, Likely},
			},
		},
		"comments in yaml": {
			"config/app.yml", "# password: swordfish\npassword: ${db.password}\n",
			[]want{{"config.app.password", KindName, Likely}},
		},
		"copies in yaml": {
			"config/app.yml", "token: 0a1b2c3d4e5f\nexample: 0a1b2c3d4e5f\n# was 0a1b2c3d4e5f\n",
			[]want{
				{"token", KindName, Likely}, {"example", KindName, Likely}, {"config.app.token-*", KindName, Likely},
			},
		},
		"json": {
			"config/settings.json",
			`{"db":{"user":"app","password":"s3\"cr3t"},"clientSecret":"0a1b2c3d4e",` +
				`"servers":[{"rcon":{"pass":"x1"}}],` +
				`"tokenType":"bearer","maxTokens":4096,"pin":"\u0024{a}"}`,
			[]want{
				{"db.password", KindName, Likely}, {"clientSecret", KindName, Likely},
				{"servers.0.rcon.pass", KindSection, Likely},
			},
		},
		"toml": {
			"config/velocity.toml",
			"bind = \"0.0.0.0:25565\"\nforwarding-secret-file = \"forwarding.secret\"\n[mysql]\n" +
				"passwd = 'swordfish'\n" +
				"port = 3306\n[metrics]\nkey = \"players\"\n# secret = \"old-one-1\"\n",
			[]want{{"mysql.passwd", KindName, Likely}, {"config.velocity.secret", KindName, Likely}},
		},
		"properties": {
			"server.properties",
			"rcon.port=25575\nrcon.password=letmein\nmanagement-server-secret=\nenable-rcon=true\n" +
				"level-seed=-123456789\n" +
				"spring.datasource.password=x\\=y z\n",
			[]want{
				{"rcon.password", KindName, Likely}, {"spring.datasource.password", KindName, Likely},
			},
		},
		"ini": {
			"config/app.ini",
			"; settings\n[smtp]\nhost = mail\npass = swordfish\n[database]\nDB_PASS=correct horse battery\nport=3306\n",
			[]want{{"config.app.pass", KindSection, Likely}, {"config.app.db-pass", KindName, Likely}},
		},
		"xml with attributes": {
			"config/users.xml", "<users>\n  <password type=\"plain\">swordfish</password>\n  <token/>\n</users>\n",
			[]want{{"config.users.password", KindName, Likely}},
		},
		"shell": {
			"start.sh",
			"export MYSQL_PWD=swordfish\nbackup --password \"$DB_PASSWORD\" --token 0123456789abcdef --verbose\n",
			[]want{{"start.mysql-pwd", KindName, Likely}, {"start.token", KindAddress, Likely}},
		},
		"xml": {
			"config/server.xml",
			"<server>\n  <smtp>\n    <user>app</user>\n    <pass>swordfish</pass>\n  </smtp>\n" +
				"  <password>fish&amp;chips</password>\n  <datasource user=\"sa\" password=\"swordfish\"/>\n" +
				"  <property name=\"jdbc.password\" value=\"swordfish\"/>\n  <port>8080</port>\n</server>\n",
			[]want{
				{"config.server.pass", KindSection, Likely}, {"config.server.password", KindName, Likely},
				{"config.server.password-*", KindName, Likely}, {"config.server.jdbc-password", KindName, Likely},
			},
		},
		"php": {
			"wp-config.php",
			"<?php\ndefine( 'DB_NAME', 'site' );\ndefine( 'DB_PASSWORD', 'swordfish' );\n$token = getToken($user);\n",
			[]want{{"wp-config.db-password", KindName, Likely}},
		},
		"sql": {
			"init.sql",
			"CREATE TABLE users (id int, password text);\nCREATE USER app IDENTIFIED BY 'swordfish';\n" +
				"ALTER ROLE app PASSWORD 'swordfish2';\n",
			[]want{{"init.password", KindName, Likely}, {"init.password-*", KindName, Likely}},
		},
		"directives": {
			"redis.conf", "port 6379\nrequirepass swordfish\nmasterauth \"hunter2\"\nmaxmemory-policy noeviction\n",
			[]want{{"redis.requirepass", KindName, Likely}, {"redis.masterauth", KindName, Likely}},
		},
		"several documents": {
			"deploy/all.yaml", "kind: A\nredis:\n  pass: swordfish\n---\nkind: B\npassword: hunter2\n",
			[]want{{"deploy.all.pass", KindSection, Likely}, {"deploy.all.password", KindName, Likely}},
		},
		"plain text": {
			"notes.txt", "The panel is at https://panel.test\nadmin password: swordfish\nCall me tomorrow.\n",
			[]want{{"notes.password", KindName, Likely}},
		},
		"defaults of references": {
			"application.yml", "spring:\n  datasource:\n    password: ${DB_PASSWORD:swordfish}\n" +
				"    username: ${DB_USER:app}\n",
			[]want{{"spring.datasource.password", KindName, Likely}},
		},
		"random text": {
			"config/app.yml", "blob: " + letters + "\nsha256: " + strings.Repeat("0a1b", 16) + "\n" +
				"hash: " + letters + "\n",
			[]want{{"blob", KindRandom, Possible}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			report, masked := inspect(t, nil, example.path, example.content)

			if report.Whole {
				t.Fatalf("the whole file is protected: %v", describe(report))
			}

			found := describe(report)

			// A second place with the same name has a digest behind it.
			equal := slices.EqualFunc(found, example.wants, func(found, wanted want) bool {
				prefix, open := strings.CutSuffix(wanted.place, "*")

				return found.kind == wanted.kind && found.confidence == wanted.confidence &&
					(found.place == wanted.place || open && strings.HasPrefix(found.place, prefix))
			})

			if !equal {
				t.Fatalf("found %v, want %v\n%s", found, example.wants, masked)
			}

			for _, value := range []string{"swordfish", "hunter2", letters, "0a1b2c3d4e5f"} {
				if strings.Contains(masked, value) && name != "random text" {
					t.Errorf("the masked text holds a value:\n%s", masked)
				}
			}
		})
	}
}

func TestCredentialsInText(t *testing.T) {
	// The bool is true when the value can be separated from the text.
	for name, example := range map[string]struct {
		content  string
		separate bool
	}{
		"number":            {"password: 1234\n", true},
		"list":              {"passwords:\n  - hunter2\n", false},
		"block":             {"secret: |\n  line one\n", false},
		"flow list":         {"tokens: [\"" + letters + "\", \"b\"]\n", false},
		"json lines":        {"{\n  \"apiKeys\": [\n    \"" + letters + "\"\n  ]\n}", false},
		"json value":        {`{"db":{"user":"app","password":"s3cr3t"}}`, true},
		"leading hash":      {"db.password=#1sharp\n", true},
		"passphrase":        {"passphrase: correct horse battery staple\n", true},
		"unclear end":       {"passphrase: correct horse battery # staple\n", false},
		"numbered":          {"api_key_2: 0123456789abcdef\n", true},
		"concatenated":      {"mysqlpassword: swordfish\ndbpass: swordfish\n", true},
		"language":          {"Kennwort: swordfish\n", true},
		"lua literal":       {`Config.Password = "swordfish"`, true},
		"triple quotes":     {"password = \"\"\"swordfish\"\"\"\n", false},
		"redis address":     {"redis://:swordfish@cache:6379/0", true},
		"options":           {"jdbc:sqlserver://db;user=sa;password=swordfish\n", true},
		"private key":       {"-----BEGIN PRIVATE KEY-----\nabc\n-----END PRIVATE KEY-----\n", true},
		"open private key":  {"text\n-----BEGIN PRIVATE KEY-----\nabc\n", false},
		"aws":               {"id: AKIA" + "IOSFODNN7EXAMPLE\n", true},
		"slack":             {"x: xoxb" + "-123456789012-abcdefghij\n", true},
		"stripe":            {"x: sk" + "_live_" + letters[:24] + "\n", true},
		"google":            {"x: AIza" + letters[:35] + "\n", true},
		"telegram":          {"bot: 123456789:" + letters[:35] + "\n", true},
		"jwt":               {"x: eyJ" + letters[:12] + ".eyJ" + letters[:12] + "." + letters[:12] + "\n", true},
		"bcrypt":            {"admin: $2y$10$" + strings.Repeat("a", 53) + "\n", true},
		"argon2":            {"admin: $argon2id$v=19$m=65536,t=3,p=4$c29tZXNhbHQ$" + letters + "\n", true},
		"basic":             {"Authorization: Basic dXNlcjpwYXNz\n", true},
		"runtime token":     {"x: vtr" + "_" + strings.Repeat("ABCDEFG2", 6) + "\n", true},
		"registry":          {"//registry.npmjs.org/:_authToken=0123456789abcdef\n", true},
		"encryption key":    {"encryption-key: 0123456789abcdef0123\n", true},
		"carriage returns":  {"password: swordfish\r\nuser: a\r\n", true},
		"dollar before":     {"password: $swordfish\n", true},
		"references beside": {"a: ${name} $${b}\npassword: swordfish\nc: ${other}\n", true},
	} {
		t.Run(name, func(t *testing.T) {
			report, masked := inspect(t, nil, "config/file.txt", example.content)

			if len(report.Findings) == 0 || report.Whole == example.separate {
				t.Fatalf("found %v, whole %v", describe(report), report.Whole)
			}

			if strings.Contains(masked, "swordfish") || strings.Contains(masked, letters[:12]) {
				t.Errorf("the masked text holds the value: %s", masked)
			}

			for _, finding := range report.Findings {
				encoded, _ := json.Marshal(finding.Finding)

				if strings.Contains(string(encoded), "swordfish") || strings.Contains(string(encoded), letters[:8]) {
					t.Errorf("the finding holds the value: %s", encoded)
				}
			}
		})
	}
}

func TestOrdinaryContent(t *testing.T) {
	for name, content := range map[string]string{
		"plugin settings":     "prefix: '&7[Server]'\nmax-players: 100\ncooldowns:\n  heal: 30\n",
		"empty password":      "rcon.password=\nenable-rcon=false\n",
		"empty in yaml":       "password: ''\nuser: root\n",
		"empty before key":    "password:\nuser: root\n",
		"null":                "password: null\ntoken: ~\n",
		"reference":           "password: ${db.password}\ntoken: \"${api.token}\"\n",
		"environment":         "password: $DB_PASSWORD\nsecret: %SECRET%\n",
		"template":            "password: {{ vault.password }}\ntoken: ${{ secrets.TOKEN }}\n",
		"placeholder":         "password: <password>\ntoken: your-token-here\napi_key: YOUR_API_KEY\nsecret: xxxx\n",
		"stars":               "password: ********\n",
		"policy":              "password-min-length: 12\nmax-tokens: 4096\ntoken-expiry-seconds: 3600\n",
		"names alike":         "tokenizer: standard\nkeyboard: us\nmonkey: banana1234\nauthor: jane\nsecretary: jane\n",
		"messages":            "enter-password: 'Please enter your password.'\npassword: \"Your password is wrong\"\n",
		"secret file":         "forwarding-secret-file = \"forwarding.secret\"\nprivate-key: ./tls/server.pem\n",
		"flag":                "secret: false\npass: true\n",
		"grammar":             "token: identifier\ntokens: keyword\n",
		"public key":          "key: ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA\npublic-key: 0123456789abcdef0123456789\n",
		"certificate":         "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n",
		"digest":              "sha256: e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855\n",
		"uuid":                "id: 01890a5d-ac96-774b-bcce-b302099a8057\n",
		"address":             "url: https://example.com:8443/path@2\nsite: http://localhost:8080/\n",
		"address placeholder": "url: postgres://user:${db.password}@db/app\n",
		"connection":          "database:\n  host: db\n  port: 3306\n  name: app\n  user: root\n  key: id\n",
		"keybindings":         "key: ctrl+shift+p\nhotkey: F12\n",
		"permissions":         "essentials.passthrough: true\nbypass: 5\ncompass: north\n",
		"nested object":       "password:\n  min-length: 8\n  type: string\n",
		"existing secret":     "existingSecret: database-credentials\nsecretName: app\n",
		"greater than":        "if tokens > 5 then bonus > 10\n",
		"html":                "<label for=\"password\">Password</label>\n",
	} {
		for _, path := range []string{"config/file.yml", "config/file.txt"} {
			if report, _ := inspect(t, nil, path, content); len(report.Findings) != 0 {
				t.Errorf("%s in %s: %v", name, path, describe(report))
			}
		}
	}

	code := "const password = request.body.password;\nlet token = await fetchToken(user);\nif (password === other) {}\n"

	if report, _ := inspect(t, nil, "scripts/login.js", code); len(report.Findings) != 0 {
		t.Errorf("code without a literal: %v", describe(report))
	}
}

func TestDoubtfulValues(t *testing.T) {
	for content, confidence := range map[string]string{
		"password: password\n":              Possible,
		"password: root\n":                  Likely,
		"api-token: hunter\n":               Possible,
		"password: /run/secrets/db\n":       Possible,
		"password: the quick brown fox\n":   Possible,
		"password: correct horse battery\n": Likely,
	} {
		report, _ := inspect(t, nil, "config/file.yml", content)

		if len(report.Findings) != 1 || report.Findings[0].Confidence != confidence {
			t.Errorf("%q: %v", content, describe(report))
		}
	}

	if report, _ := inspect(t, nil, "lang/de.yml", "password: Passwort\nask-password: Bitte Kennwort eingeben\n"); len(
		report.Findings) != 1 || report.Findings[0].Confidence != Possible {
		t.Errorf("messages: %v", describe(report))
	}
}

func TestNames(t *testing.T) {
	detector := NewDetector(nil)

	for name, expected := range map[string]bool{
		".env":                           true,
		"app/.env.production":            true,
		"app/.env.example":               false,
		"config/prod.env":                true,
		"forwarding.secret":              true,
		"tls/server.pem":                 true,
		"tls/server.KEY":                 true,
		"home/.ssh/config":               true,
		"home/.ssh/id_ed25519":           true,
		"secrets/anything.txt":           true,
		"config/db-credentials.yml":      true,
		"config/clientSecret.json":       false,
		"config/client_secret_123.json":  true,
		"config/service-account.json":    true,
		"config/admin-password.txt":      true,
		"terraform.tfstate":              true,
		"wp-config.php":                  false,
		".my.cnf":                        false,
		"config/database.yml":            false,
		"templates/forgot-password.html": false,
		"src/password.js":                false,
		"docs/secrets.md":                false,
		"plugins/KeyBindings/keys.yml":   false,
		"tokenizer.json":                 false,
	} {
		finding, found := detector.Name(name)

		if found != expected || found && (finding.Kind != KindFile || finding.Confidence != Likely) {
			t.Errorf("%s: %v %+v", name, found, finding)
		}
	}

	report := detector.Inspect(".env", []byte("A=b\n"))

	if !report.Whole || len(report.Findings) != 1 || report.Findings[0].Reference != "" {
		t.Errorf("a dedicated file: %+v", report)
	}

	if report := detector.Inspect("tls/ca.pem", []byte("-----BEGIN CERTIFICATE-----\n"+
		"MIIB\n")); len(report.Findings) != 0 {
		t.Errorf("a certificate: %v", describe(report))
	}
}

// An exception counts only when nothing above it still marks the place, or the whole file around it.
func TestExemptedPlaces(t *testing.T) {
	key := []string{"session", "salt"}
	exact := protocol.DetectionRule{Pattern: "config/app.yml", Key: key, Ordinary: true}
	broad := protocol.DetectionRule{Pattern: "**", Key: []string{"**"}, Ordinary: true}
	whole := protocol.DetectionRule{Pattern: "config/*.yml"}
	mandatory := protocol.DetectionRule{Pattern: "**", Key: []string{"**", "salt"}, Mandatory: true}

	for name, example := range map[string]struct {
		rules []protocol.DetectionRule
		want  bool
	}{
		"no rule":                  {nil, false},
		"an exact exception":       {[]protocol.DetectionRule{exact}, true},
		"a broad exception":        {[]protocol.DetectionRule{broad}, false},
		"a mandatory rule":         {[]protocol.DetectionRule{mandatory, exact}, false},
		"a secret file around it":  {[]protocol.DetectionRule{whole, exact}, false},
		"a later rule in its turn": {[]protocol.DetectionRule{exact, {Pattern: "config/app.yml", Key: key}}, false},
	} {
		if got := NewDetector(example.rules).Exempts("config/app.yml", key); got != example.want {
			t.Errorf("%s: exempts = %t, want %t", name, got, example.want)
		}
	}
}

func TestRules(t *testing.T) {
	content := "auth:\n  code: 7\n  words:\n    a: b\npassword: swordfish\ntoken: ghp" + "_" + letters + "\n"
	secret := func(pattern string, key ...string) protocol.DetectionRule {
		return protocol.DetectionRule{Pattern: pattern, Key: key}
	}
	ordinary := func(pattern string, key ...string) protocol.DetectionRule {
		return protocol.DetectionRule{Pattern: pattern, Key: key, Ordinary: true}
	}
	named := secret("**/*.yml", "auth", "code")
	named.Variable = "door.code"
	mandatory := secret("**", "**", "code")
	mandatory.Mandatory = true

	for name, example := range map[string]struct {
		rules []protocol.DetectionRule
		want  string
	}{
		"none":         {nil, "password token"},
		"a mapped key": {[]protocol.DetectionRule{named}, "auth.code password token"},
		"a mapping": {
			[]protocol.DetectionRule{secret("**", "auth", "words")},
			"auth.words.a password token",
		},
		"another file": {
			[]protocol.DetectionRule{secret("other/*.yml", "auth", "code")},
			"password token",
		},
		"any depth": {
			[]protocol.DetectionRule{secret("config/**", "**", "code")},
			"auth.code password token",
		},
		"an exception":       {[]protocol.DetectionRule{ordinary("**", "password")}, "token"},
		"a broad exception":  {[]protocol.DetectionRule{ordinary("**", "**")}, "token"},
		"an exact exception": {[]protocol.DetectionRule{ordinary("config/app.yml", "token")}, "password"},
		"an exact file":      {[]protocol.DetectionRule{ordinary("config/app.yml")}, ""},
		"the last one decides": {
			[]protocol.DetectionRule{ordinary("**", "password"), secret("**", "password")},
			"password token",
		},
		"an exception after mapping": {
			[]protocol.DetectionRule{named, ordinary("**", "auth", "code")},
			"password token",
		},
		"a mandatory rule": {
			[]protocol.DetectionRule{mandatory, ordinary("config/app.yml", "auth", "code")},
			"auth.code password token",
		},
	} {
		report, _ := inspect(t, example.rules, "config/app.yml", content)

		var keys []string

		for _, finding := range report.Findings {
			keys = append(keys, strings.Join(finding.Key, "."))
		}

		if strings.Join(keys, " ") != example.want {
			t.Errorf("%s: %q instead of %q", name, keys, example.want)
		}
	}

	report, masked := inspect(t, []protocol.DetectionRule{named}, "config/app.yml", content)

	if report.Findings[0].Kind != KindRule || report.Findings[0].Confidence != Certain ||
		!strings.Contains(masked, "code: ${door.code}") {
		t.Errorf("a named variable: %+v\n%s", report.Findings[0], masked)
	}

	text := []protocol.DetectionRule{secret("app.conf", "door"), ordinary("app.conf", "password")}

	if report, _ := inspect(t, text, "app.conf", "door = 7\npassword = swordfish\n"); len(report.Findings) != 1 ||
		report.Findings[0].Reference != "app.door" {
		t.Errorf("rules for text: %v", describe(report))
	}

	detector := NewDetector([]protocol.DetectionRule{secret("data/*.txt"), ordinary(".env")})

	if finding, found := detector.Name("data/a.txt"); !found || finding.Confidence != Certain {
		t.Error("a mapped file was not recognised")
	}

	if _, found := detector.Name(".env"); found {
		t.Error("an excepted file was recognised")
	}
}

func TestValues(t *testing.T) {
	detector := NewDetector(nil)
	nested := map[string]any{
		"host": "db", "password": "hunter2", "port": 3306, "replicas": []any{map[string]any{"pass": "x1"}, nil},
	}

	for name, example := range map[string]struct {
		key   []string
		value any
		want  string
	}{
		"text":     {[]string{"database", "pass"}, "x1", "database.pass"},
		"ordinary": {[]string{"database", "host"}, "db", ""},
		"number":   {[]string{"password"}, json.Number("1234"), "password"},
		"nested":   {[]string{"database"}, nested, "database.password database.replicas.0.pass"},
		"encoded": {
			[]string{"database"}, json.RawMessage(`{"password": "hunter2", "port": 1}`), "database.password",
		},
		"removed":    {[]string{"password"}, nil, ""},
		"known form": {[]string{"x"}, "ghp" + "_" + letters, "x"},
	} {
		var keys []string

		for _, finding := range detector.Value("config/app.yml", example.key, example.value) {
			keys = append(keys, strings.Join(finding.Key, "."))

			if finding.Reference != VariableName("config/app.yml", finding.Key) {
				t.Errorf("%s: the reference is %q", name, finding.Reference)
			}
		}

		if strings.Join(keys, " ") != example.want {
			t.Errorf("%s: %q instead of %q", name, keys, example.want)
		}
	}
}

// A name that is a credential itself must not reach the finding or the masked text.
func TestCredentialsAsNames(t *testing.T) {
	token := "ghp" + "_" + letters
	report, _ := inspect(t, nil, "config/app.yml", "allowed:\n  "+token+":\n    password: swordfish\n")
	encoded, _ := json.Marshal(report.Findings)

	if !report.Whole && len(report.Findings) == 0 || strings.Contains(string(encoded), token) {
		t.Errorf("found %s", encoded)
	}
}

func TestVariableNames(t *testing.T) {
	long := strings.Repeat("a", 300)

	for name, example := range map[string]struct {
		path string
		key  []string
		want string
	}{
		"nested": {
			"plugins/Essentials/config.yml", []string{"database", "password"},
			"plugins.essentials.config.database.password",
		},
		"mixed":    {"a b/my.App.json", []string{"API_KEY", "0"}, "a-b.my-app.api-key.0"},
		"hidden":   {".npmrc", []string{"_authToken"}, "npmrc.authtoken"},
		"reserved": {"runtime/a.yml", nil, "live-runtime.a"},
	} {
		if found := VariableName(example.path, example.key); found != example.want {
			t.Errorf("%s: %q instead of %q", name, found, example.want)
		}
	}

	for _, key := range [][]string{{long}, {"密码"}, {"-", "é"}} {
		found := VariableName("config.yml", key)

		if !resolve.ValidVariableName(found) || len(found) > 200 || found != VariableName("config.yml", key) {
			t.Errorf("%q gives %q", key, found)
		}
	}
}

// An application may write any file, and every instance has many of them.
func TestLargeFilesAreInspectedQuickly(t *testing.T) {
	for name, line := range map[string]string{
		"names":        "password: 0a1b2c3d4e\n",
		"sections":     "  pass: x\n",
		"keys":         "-----BEGIN PRIVATE KEY-----\n",
		"separators":   "a=a:a",
		"addresses":    "a://b:c@",
		"dollars":      "$",
		"brackets":     "[<\"{",
		"declarations": "define('password', 'x')\n",
	} {
		for _, path := range []string{"config/file.yml", "config/file.conf"} {
			began := time.Now()

			NewDetector(nil).Inspect(path, []byte(strings.Repeat(line, (256<<10)/len(line))))

			if taken := time.Since(began); taken > 5*time.Second {
				t.Errorf("%s in %s took %s", name, path, taken)
			}
		}
	}
}

// A brace after a reference may end the object around it, and must not make the reference look like a value.
func TestReferencesWithinObjects(t *testing.T) {
	for _, content := range []string{
		"db { password: ${x} }", "{password: ${x}}", "db { password: ${{ x }} }", "(secret: $${x})\n",
	} {
		if report, _ := inspect(t, nil, "app.conf", content); len(report.Findings) != 0 {
			t.Errorf("%s: %v", content, describe(report))
		}
	}

	const content = "db { password: correct-horse-9 }"

	if _, masked := inspect(t, nil, "app.conf", content); masked != "db { password: ${app.password} }" {
		t.Errorf("masked as %s", masked)
	}
}

func FuzzInspect(f *testing.F) {
	for _, content := range []string{
		"password: 'a'\n# token: b\n", "{\"secret\": \"${a}\"}", "pass=$${x\n", "tokens: [\"", "password: |\n\t",
		"\"\"\"password\"\"\"='''", "a: &x\n  pass: $", "[db]\npass=\n",
	} {
		for _, path := range []string{"a.yml", "a.json", "a.toml", "a.properties", "a.conf", "a.xml"} {
			f.Add(path, content)
		}
	}

	f.Fuzz(func(t *testing.T, path string, content string) {
		inspect(t, nil, path, content)
	})
}
