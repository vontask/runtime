package sensitive

import (
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

var (
	// passwords end the names of settings whose value is a secret however short it is.
	passwords = []string{
		"password", "passwords", "passwd", "passwort", "kennwort", "contrasena", "contraseña", "senha", "wachtwoord",
		"haslo", "hasło", "pwd", "passphrase", "secret", "secrets", "credential", "credentials", "psk",
	}

	// tokens end the names of values that a machine created.
	tokens = []string{
		"token", "tokens", "apikey", "apikeys", "secretkey", "privatekey", "accesskey", "authkey", "webhook", "bearer",
	}

	// abbreviations need a word before them, or a section around them, that says what they belong to.
	abbreviations = []string{"pass", "pw", "auth", "key", "keys"}

	// qualifiers turn a following "key", "hash", or "salt" into something that must stay secret.
	qualifiers = []string{
		"api", "secret", "private", "access", "auth", "encryption", "signing", "master", "license", "licence",
		"session", "password", "app", "account", "storage", "shared", "hmac", "jwt", "admin", "client", "server",
	}

	services = []string{
		"database", "databases", "db", "datasource", "mysql", "mariadb", "postgres", "postgresql", "pgsql", "mongo",
		"mongodb", "redis", "rabbitmq", "amqp", "mqtt", "kafka", "nats", "sql", "jdbc", "hikari", "elasticsearch",
		"influxdb", "clickhouse", "ldap", "smtp", "mail", "email", "mailer", "imap", "pop3", "ftp", "sftp", "ssh",
		"proxy", "socks", "vpn", "oauth", "oauth2", "oidc", "saml", "sso", "discord", "slack", "telegram", "github",
		"gitlab", "stripe", "paypal", "twilio", "aws", "s3", "minio", "azure", "gcp", "google", "cloudflare",
		"sentry", "grafana", "rcon", "api", "webhook", "webhooks", "integration", "integrations", "auth",
		"authentication", "login", "account", "registry", "vault", "connection", "credentials", "root", "admin", "user",
	}

	// collections hold one secret beneath each name.
	collections = []string{
		"passwords", "secrets", "credentials", "tokens", "apikeys", "authtokens", "accesstokens",
	}

	// carriers are names that only say that a value follows, so the name above them counts.
	carriers = []string{"value", "values", "plain", "plaintext", "raw", "current", "default", "content", "data", "base"}

	// descriptions end names that say something about a credential and do not hold it.
	descriptions = []string{
		"name", "user", "username", "login", "email", "host", "hostname", "port", "address", "url", "uri", "endpoint",
		"database", "type", "kind", "driver", "enabled", "path", "file", "folder", "directory", "length", "size", "min",
		"max", "limit", "count", "expiry", "ttl", "timeout", "algorithm", "format", "prefix", "suffix", "header",
		"description", "message", "policy", "rounds", "cost", "version", "region", "id", "scope", "scopes", "required",
		"rotation", "interval", "comment", "mode", "provider", "method",
	}

	// identities end names of long random values that everybody may know.
	identities = []string{
		"hash", "digest", "checksum", "sum", "sha", "sha1", "sha256", "sha512", "md5", "id", "uuid", "public",
		"fingerprint", "texture", "textures", "skin", "skull", "head", "icon", "image", "etag", "integrity", "commit",
		"url", "path", "signature",
	}

	// phrases are folders and files with the messages of an application.
	phrases = regexp.MustCompile(`(?i)(^|[/_.\-])(lang|langs|language|languages|locale|locales|messages|message|i18n|` +
		`translation|translations)([/_.\-]|$)`)

	number = regexp.MustCompile(`^\d+$`)
)

// grade says how much a name promises.
type grade int

const (
	harmless grade = iota

	// vague names may mean anything. Only what surrounds them can say more.
	vague

	// issued values are long and look random.
	issued

	// chosen values may be anything at all, because people choose them.
	chosen
)

// gradeName judges the last name of a setting by itself. It is strict when the name leaves no doubt what is meant.
func gradeName(words []string) (grade, bool) {
	if len(words) == 0 {
		return harmless, false
	}

	last := words[len(words)-1]
	before := ""

	if len(words) > 1 {
		before = words[len(words)-2]
	}

	// The key of a public pair, and the name of an object that holds the secret.
	if slices.Contains(words, "public") || before == "existing" {
		return harmless, false
	}

	if slices.Contains(passwords, last) {
		return chosen, true
	}

	for _, ending := range []string{"password", "passwd", "passphrase", "requirepass", "masterauth"} {
		if strings.HasSuffix(last, ending) {
			return chosen, true
		}
	}

	for _, ending := range []string{"token", "apikey", "secret", "privatekey", "secretkey"} {
		if strings.HasSuffix(last, ending) || slices.Contains(tokens, last) {
			return issued, before != "" || last != "token" && last != "tokens"
		}
	}

	if owner, short := strings.CutSuffix(last, "pass"); short && slices.Contains(services, owner) {
		return chosen, true
	}

	switch last {
	case "pass", "pw":
		if slices.Contains(services, before) {
			return chosen, true
		}
	case "key", "keys", "hash", "salt":
		if slices.Contains(qualifiers, before) || slices.Contains(services, before) {
			return issued, last == "key" || last == "keys"
		}
	}

	if len(words) > 1 && slices.Contains(carriers, last) {
		return gradeName(words[:len(words)-1])
	}

	if slices.Contains(abbreviations, last) && (len(words) == 1 || last == "pass" || last == "pw") {
		return vague, false
	}

	return harmless, false
}

// gradePlace judges a name within the sections around it. It returns the kind of the evidence as well.
func gradePlace(names []string) (grade, bool, string) {
	if len(names) == 0 {
		return harmless, false, ""
	}

	words := splitWords(names[len(names)-1])
	graded, strict := gradeName(words)

	if graded > vague || len(names) == 1 || len(words) == 0 {
		return graded, strict, KindName
	}

	above := splitWords(names[len(names)-2])
	last := words[len(words)-1]

	if len(words) == 1 && slices.Contains(carriers, last) {
		graded, strict, _ = gradePlace(names[:len(names)-1])

		return graded, strict, KindSection
	}

	if graded == harmless {
		if !slices.Contains(collections, strings.Join(above, "")) && (len(above) == 0 ||
			!slices.Contains(collections, above[len(above)-1])) || slices.Contains(descriptions, last) {
			return harmless, false, ""
		}

		graded, strict = gradeName(above)

		return graded, strict, KindSection
	}

	for _, name := range names[:len(names)-1] {
		if !slices.ContainsFunc(splitWords(name), func(word string) bool { return slices.Contains(services, word) }) {
			continue
		}

		if last == "pass" || last == "pw" {
			return chosen, true, KindSection
		}

		return issued, false, KindSection
	}

	return vague, false, KindName
}

// splitWords separates snake_case, kebab-case, dotted, and camelCase names.
func splitWords(name string) []string {
	var words []string

	letters := []rune(name)
	begin := 0

	flush := func(end int) {
		if end > begin {
			words = append(words, strings.ToLower(string(letters[begin:end])))
		}
	}

	for index, letter := range letters {
		if !unicode.IsLetter(letter) && !unicode.IsDigit(letter) {
			flush(index)

			begin = index + 1

			continue
		}

		if index > begin && unicode.IsUpper(letter) && (!unicode.IsUpper(letters[index-1]) ||
			(index+1 < len(letters) && unicode.IsLower(letters[index+1]))) {
			flush(index)

			begin = index
		}
	}

	flush(len(letters))

	// A trailing number tells several of a kind apart.
	for len(words) > 1 && number.MatchString(words[len(words)-1]) {
		words = words[:len(words)-1]
	}

	return words
}

// surround returns the names around a value in a file, whose own name often says what the file configures.
func surround(name string, key []string) []string {
	base := path.Base(name)
	names := []string{strings.TrimSuffix(base, path.Ext(base))}

	for _, part := range key {
		// A position in a list is not a name.
		if !number.MatchString(part) {
			names = append(names, part)
		}
	}

	return names
}
