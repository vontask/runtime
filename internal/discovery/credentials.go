package discovery

import (
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// known matches credentials whose own form gives them away, whatever stands around them.
var known = []*regexp.Regexp{
	regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY( BLOCK)?-----`),
	regexp.MustCompile(`PuTTY-User-Key-File-\d|AGE-SECRET-KEY-1`),
	regexp.MustCompile(`\b(AKIA|ASIA)[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{30,}|\bgithub_pat_[A-Za-z0-9_]{22,}|\bglpat-[\w\-]{20,}`),
	regexp.MustCompile(`\bxox[abeprs]-[A-Za-z0-9\-]{10,}|\bxapp-\d-[A-Za-z0-9\-]{10,}`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_\-]{35}|\bya29\.[0-9A-Za-z_\-]{20,}`),
	regexp.MustCompile(`\b[sr]k_(live|test)_[0-9A-Za-z]{16,}|\bwhsec_[0-9A-Za-z+/=]{16,}`),
	regexp.MustCompile(`\bsk-[A-Za-z0-9_\-]*[A-Za-z0-9]{20,}|\bnpm_[A-Za-z0-9]{36}\b|\bSG\.[\w\-]{22}\.[\w\-]{43}`),
	regexp.MustCompile(`\b(hv[sbr]\.[A-Za-z0-9_\-]{20,}|dop_v1_[a-f0-9]{64}|vt[a-z]_[A-Z2-7]{26,})`),
	regexp.MustCompile(`\b[MNO][A-Za-z\d_\-]{23,27}\.[A-Za-z\d_\-]{6}\.[A-Za-z\d_\-]{27,}`),
	regexp.MustCompile(`\b\d{8,10}:[A-Za-z0-9_\-]{35}\b`),
	regexp.MustCompile(`\beyJ[\w\-]{8,}\.eyJ[\w\-]{8,}\.[\w\-]{8,}`),
	regexp.MustCompile(`(?i)discord(app)?\.com/api/(v\d+/)?webhooks/\d+/[\w\-]{20,}`),
	regexp.MustCompile(`(?i)hooks\.slack\.com/services/\w+/\w+/\w+`),
	regexp.MustCompile(`\$2[abxy]\$\d\d\$[./A-Za-z0-9]{53}|\$argon2(id|i|d)\$|\$(5|6|y|7)\$[^\s$]+\$`),
	regexp.MustCompile(`(?i)\bauthorization["']?\s*[:=]\s*["']?(basic|bearer)\s+[\w+/=.\-]{8,}`),
}

var (
	// login finds a password inside a connection address.
	login = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.\-]*://[^\s/:@"'<>]*:([^\s/@"'<>]+)@`)

	// setting finds a name, a separator, and the beginning of a value. An element of XML counts as well.
	setting = regexp.MustCompile(`([A-Za-z_][\w.\-]*)["']?[ \t]*(=>|:=|[:=>])[ \t]*`)

	// entry finds a name and a value that are fields of their own, as in lists of environment variables.
	entry = regexp.MustCompile(
		`(?i)\b(?:name|key)["']?\s*[:=]\s*["']?([A-Za-z_][\w.\-]*)["']?[\s,]+["']?value["']?\s*[:=]\s*`)

	// parameter finds a password in the query of an address or on a command line.
	parameter = regexp.MustCompile(
		`(?i)(?:[?&;]|--)(?:[\w\-]+[_\-])?(?:password|passwd|pwd|secret|token|api_?key)[= ]([^\s&"';]+)`)

	reference = regexp.MustCompile(`^(\$\{[^}]*\}|\$\([^)]*\)|\$[A-Z_][A-Z0-9_]*|\$\d|%[\w.\-]+%|\{\{.*\}\}|` +
		`<[^<>]*>|\[[A-Za-z _\-]+\]|\{[\w.\-]*\})$`)

	// sentence matches words that a message contains and a passphrase rarely does.
	sentence = regexp.MustCompile(`(?i)\b(your|enter|the|is|must|please|invalid|incorrect|wrong|for|to|a|an|new|not|` +
		`password|token|secret|be|of)\b`)
)

// passwords end the names of settings whose value is a secret however short it is. keys end those of generated values.
var (
	passwords = []string{
		"password", "passwords", "passwd", "passwort", "pwd", "passphrase", "secret", "secrets", "credential",
		"credentials", "pass", "pw", "psk",
	}

	keys = []string{
		"token", "tokens", "apikey", "apikeys", "secretkey", "privatekey", "accesskey", "authkey", "webhook",
	}

	// qualifiers turn a following "key", "hash", or "salt" into something that must stay secret.
	qualifiers = []string{
		"api", "secret", "private", "access", "auth", "encryption", "signing", "master", "license", "licence",
		"session", "password", "app", "account", "storage", "shared", "hmac", "jwt", "admin",
	}
)

func holdsCredentials(name string, content string) bool {
	for _, pattern := range known {
		if pattern.MatchString(content) {
			return true
		}
	}

	for _, match := range login.FindAllStringSubmatch(content, -1) {
		if !isPlaceholder(match[1]) {
			return true
		}
	}

	for _, match := range parameter.FindAllStringSubmatch(content, -1) {
		if len(match[1]) >= 6 && !isPlaceholder(match[1]) {
			return true
		}
	}

	code := slices.Contains(codeEndings, strings.ToLower(path.Ext(name)))

	for _, pattern := range []*regexp.Regexp{setting, entry} {
		for _, match := range pattern.FindAllStringSubmatchIndex(content, -1) {
			if isSecret(content[match[2]:match[3]], content[match[1]:], code) {
				return true
			}
		}
	}

	return false
}

// strength says how much a name promises.
type strength int

const (
	harmless strength = iota

	// generated values are long and look random.
	generated

	// chosen values may be anything at all.
	chosen
)

func weigh(name string) strength {
	words := splitWords(name)

	if len(words) == 0 {
		return harmless
	}

	last := words[len(words)-1]

	if slices.Contains(passwords, last) {
		return chosen
	}

	for _, ending := range []string{"password", "passwd", "passphrase"} {
		if strings.HasSuffix(last, ending) {
			return chosen
		}
	}

	if slices.Contains(keys, last) || strings.HasSuffix(last, "token") || strings.HasSuffix(last, "apikey") ||
		strings.HasSuffix(last, "secret") {
		return generated
	}

	if len(words) < 2 {
		return harmless
	}

	before := words[len(words)-2]

	switch last {
	case "key", "keys", "hash", "salt":
		if slices.Contains(qualifiers, before) {
			return generated
		}
	case "base", "value", "data":
		return weigh(strings.Join(words[:len(words)-1], "-"))
	}

	return harmless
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
	for len(words) > 1 && strings.Trim(words[len(words)-1], "0123456789") == "" {
		words = words[:len(words)-1]
	}

	return words
}

// isSecret examines the value that follows a name. In code, only a literal counts, because everything else is an
// expression.
func isSecret(name string, rest string, code bool) bool {
	expected := weigh(name)

	if expected == harmless {
		return false
	}

	value, quoted := readValue(rest)

	if value == "" || isPlaceholder(value) || (code && !quoted) {
		return false
	}

	if strings.ContainsAny(value, " \t") && (expected == generated || sentence.MatchString(value)) {
		return false
	}

	if expected == generated {
		return len(value) >= 8 && looksGenerated(value)
	}

	return true
}

// looksGenerated tells a value from a word, such as the kind of token that a grammar expects.
func looksGenerated(value string) bool {
	var digits, uppers, lowers int

	for _, letter := range value {
		switch {
		case unicode.IsDigit(letter):
			digits++
		case unicode.IsUpper(letter):
			uppers++
		case unicode.IsLower(letter):
			lowers++
		}
	}

	mixed := uppers > 1 && lowers > 1 && len(value) >= 16

	return mixed || (digits > 0 && digits+uppers+lowers >= 8) || len(value) >= 24
}

// readValue returns the first value of what follows a separator, and whether it was quoted. A list gives its first
// element.
func readValue(rest string) (string, bool) {
	line, following, _ := strings.Cut(rest, "\n")
	line = strings.TrimSpace(line)

	if strings.HasPrefix(line, "[") {
		rest = strings.TrimLeft(rest, " \t\r\n[")
		line, _, _ = strings.Cut(rest, "\n")
		line = strings.TrimSpace(line)
	} else if comment := strings.HasPrefix(line, "# "); line == "" || comment || slices.Contains(
		[]string{"|", ">", "|-", ">-", "|+", ">+"}, line,
	) {
		next, _, _ := strings.Cut(following, "\n")
		item := strings.TrimSpace(next)

		// Without a list or a block, the next line is another setting.
		if trimmed, listed := strings.CutPrefix(item, "- "); listed {
			line = strings.TrimSpace(trimmed)
		} else if line == "" || comment {
			return "", false
		} else {
			line = item
		}
	}

	if line == "" {
		return "", false
	}

	if quote := line[0]; quote == '"' || quote == '\'' || quote == '`' {
		value, _, closed := strings.Cut(line[1:], string(quote))

		return strings.TrimSpace(value), closed
	}

	// An element of a list or an object that holds more settings is examined through those.
	if line[0] == '{' && !strings.HasPrefix(line, "{{") || line[0] == '&' || line[0] == '*' {
		return "", false
	}

	if !strings.HasPrefix(line, "<") {
		line, _, _ = strings.Cut(line, "<")
	}

	for _, comment := range []string{" #", "\t#", " //", " ;"} {
		line, _, _ = strings.Cut(line, comment)
	}

	// The brace of a reference belongs to it, unlike one that ends an object around the value.
	if whole := strings.Trim(line, " \t\r,;"); isPlaceholder(whole) {
		return whole, false
	}

	return strings.Trim(line, " \t\r,;}])\"'"), false
}

// isPlaceholder recognises values that stand for one given elsewhere.
func isPlaceholder(value string) bool {
	if reference.MatchString(value) {
		return true
	}

	lowered := strings.ToLower(value)

	switch lowered {
	case "null", "nil", "none", "~", "true", "false", "yes", "no", "on", "off", "undefined", "default", "string",
		"password", "secret", "token", "user", "username", "username:password", "pass", "redacted", "optional",
		"required", "enabled", "disabled", "unset", "empty", "{}", "[]", "...", "n/a":
		return true
	}

	if strings.Trim(lowered, "*x.-_") == "" {
		return true
	}

	// A digit suggests that somebody replaced the example.
	if strings.ContainsAny(lowered, "0123456789") {
		return false
	}

	for _, sign := range []string{"your", "example", "placeholder", "<", "insert", "replace"} {
		if strings.HasPrefix(lowered, sign) {
			return true
		}
	}

	return false
}
