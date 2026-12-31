package sensitive

import (
	"math"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// format is a credential whose own form gives it away. A group named value bounds it, and otherwise the match does.
type format struct {
	pattern *regexp.Regexp

	// hints are texts in lower case of which every match contains one. Searching for them is far cheaper than matching.
	// Without any, the pattern stays within a line and matches at least minimal characters.
	hints []string

	proof proof
}

// minimal is the length of the shortest credential whose format has no hint.
const minimal = 44

func compile(kind string, pattern string, hints ...string) format {
	return format{
		pattern: regexp.MustCompile(pattern), hints: hints, proof: proof{kind: kind, confidence: Certain},
	}
}

// suits reports whether the pattern could match in a text, which is given in lower case.
func (format format) suits(lowered string) bool {
	if len(format.hints) == 0 {
		return len(lowered) >= minimal
	}

	return slices.ContainsFunc(format.hints, func(hint string) bool { return strings.Contains(lowered, hint) })
}

// formats must match at least ten characters each, which rest relies on.
var formats = []format{
	compile(KindFormat, `-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----`, "-----begin"),
	compile(KindFormat, `PuTTY-User-Key-File-\d|AGE-SECRET-KEY-1[0-9A-Z]*`, "putty-user-key-file-", "age-secret-key-"),
	compile(KindFormat, `\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`, "akia", "asia"),
	compile(KindFormat, `\bgh[pousr]_[A-Za-z0-9]{30,}|\bgithub_pat_[A-Za-z0-9_]{22,}|\bglpat-[\w\-]{20,}`, "ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_", "glpat-"),
	compile(KindFormat, `\bxox[abeprs]-[A-Za-z0-9\-]{10,}|\bxapp-\d-[A-Za-z0-9\-]{10,}`, "xox", "xapp-"),
	compile(KindFormat, `\bAIza[0-9A-Za-z_\-]{35}|\bya29\.[0-9A-Za-z_\-]{20,}|\bGOCSPX-[\w\-]{20,}`, "aiza", "ya29.", "gocspx-"),
	compile(KindFormat, `\b[sr]k_(?:live|test)_[0-9A-Za-z]{16,}|\bwhsec_[0-9A-Za-z+/=]{16,}`, "k_live_", "k_test_", "whsec_"),
	compile(KindFormat, `\bsk-[A-Za-z0-9_\-]*[A-Za-z0-9]{20,}|\bnpm_[A-Za-z0-9]{36}\b|\bSG\.[\w\-]{22}\.[\w\-]{43}`, "sk-", "npm_", "sg."),
	compile(KindFormat, `\b(?:hv[sbr]\.[A-Za-z0-9_\-]{20,}|dop_v1_[a-f0-9]{64}|vt[a-z]_[A-Z2-7]{26,})|`+
		`\bpypi-[\w\-]{40,}`, "hvs.", "hvb.", "hvr.", "dop_v1_", "vt", "pypi-"),
	compile(KindFormat, `\b[MNO][A-Za-z\d_\-]{23,27}\.[A-Za-z\d_\-]{6}\.[A-Za-z\d_\-]{27,}`),
	compile(KindFormat, `\b\d{8,10}:[A-Za-z0-9_\-]{35}\b`),
	compile(KindFormat, `\beyJ[\w\-]{8,}\.eyJ[\w\-]{8,}\.[\w\-]{8,}`, "eyj"),
	compile(KindFormat, `\$2[abxy]\$\d\d\$[./A-Za-z0-9]{53}|\$argon2(?:id|i|d)\$[^\s"'<>;]+|`+
		`\$(?:5|6|y|7)\$[^\s$]+\$[^\s"':]+`, "$2", "$argon2", "$5$", "$6$", "$y$", "$7$"),
	compile(KindFormat, `(?i)\bauthorization["']?\s*[:=]\s*["']?(?:basic|bearer)\s+(?P<value>[\w+/=.~\-]{8,})`, "authorization"),
	compile(KindFormat, `(?i)(?:^|["'\s])bearer\s+(?P<value>[\w+/=.~\-]{20,})`, "bearer"),
	compile(KindAddress, `(?i)(?:https?://)?(?:\w+\.)?discord(?:app)?\.com/api/(?:v\d+/)?webhooks/\d+/[\w\-]{20,}`, "webhooks/"),
	compile(KindAddress, `(?i)(?:https?://)?hooks\.slack\.com/services/\w+/\w+/\w+`, "hooks.slack.com"),
	compile(KindAddress, `(?i)https://[\w.\-]*webhook\.office\.com/[^\s"'<>]{20,}`, "webhook.office.com"),
	compile(KindAddress, `(?i)https://[0-9a-f]{32}(?::[0-9a-f]{32})?@[\w.\-]+/\d+`, "https://"),
}

var (
	// login finds a password inside a connection address.
	login = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.\-]*:(?:\\?/){2}[^\s/:@"'<>]*:([^\s/@"'<>]+)@`)

	// parameter finds a name and a value in the query of an address, a list of options, or a command line.
	parameter = regexp.MustCompile(`(?:[?&;]|(?:^|[\s"'])--?)([A-Za-z][\w.\-]*)[= ]["']?([^\s&"';,<>]+)`)

	// reference finds a value that only refers to another one, also when a template escapes it.
	reference = regexp.MustCompile(`^(\$+\{[^}]*\}|\$+\{\{.*\}\}|\$\([^)]*\)|\$[A-Z_][A-Z0-9_]*|\$\d|%[\w.\-]+%|` +
		`\{\{.*\}\}|<[^<>]*>|\[[A-Za-z _\-]+\]|\{[\w.\-]*\})$`)

	// fallback finds the value that applies when a referenced variable is absent.
	fallback = regexp.MustCompile(`^\$+\{[\w.\-]+:-?([^{}]+)\}$`)

	// sentence matches words that a message contains and a passphrase rarely does.
	sentence = regexp.MustCompile(`(?i)\b(your|enter|the|is|must|please|invalid|incorrect|wrong|for|to|a|an|new|not|` +
		`password|token|secret|be|of)\b`)

	location = regexp.MustCompile(`^(?:/|\./|\.\./|~/|[A-Za-z]:[\\/])[\w ./\\\-]+$`)

	unbroken = regexp.MustCompile(`^[A-Za-z0-9+/=_\-]{32,}$`)
)

// signatures are parameters that make an address valid without any other credential.
var signatures = []string{
	"sig", "signature", "x-amz-signature", "x-goog-signature", "x-amz-credential", "hmac", "sharedaccesssignature",
}

// placeholders are values that stand for no credential at all.
var placeholders = []string{
	"null", "nil", "none", "~", "true", "false", "yes", "no", "on", "off", "undefined", "username:password", "redacted",
	"inherit", "optional", "required", "enabled", "disabled", "unset", "empty", "{}", "[]", "...", "n/a",
}

// examples may be a hint for a person or a very weak password.
var examples = []string{"default", "string", "password", "secret", "token", "user", "username", "pass", "text"}

// proveFormat looks for credentials that need no name.
func proveFormat(value string) proof {
	found := proof{}

	if len(value) < 10 {
		return found
	}

	lowered := strings.ToLower(value)

	for _, format := range formats {
		if format.suits(lowered) && format.pattern.MatchString(value) {
			return format.proof
		}
	}

	if hasLogin(value) {
		for _, match := range login.FindAllStringSubmatch(value, -1) {
			if !isPlaceholder(match[1]) {
				return proof{kind: KindAddress, confidence: Certain}
			}
		}
	}

	if !hasParameter(value) {
		return found
	}

	for _, match := range parameter.FindAllStringSubmatch(value, -1) {
		found = stronger(found, proveParameter(match[1], match[2]))
	}

	return found
}

// hasLogin reports whether login could match.
func hasLogin(text string) bool {
	return strings.IndexByte(text, '@') > 0
}

// hasParameter reports whether parameter could match.
func hasParameter(text string) bool {
	return strings.ContainsAny(text, "?&;-") && strings.ContainsAny(text, "= ")
}

func proveParameter(name string, value string) proof {
	if slices.Contains(signatures, strings.ToLower(name)) && len(value) >= 8 && !isPlaceholder(value) {
		return proof{kind: KindAddress, confidence: Certain}
	}

	found := proveNamed([]string{name}, value, false)

	if found.confidence != "" {
		found.kind = KindAddress
	}

	return found
}

// proveNamed judges a value by the names around it, from the outermost to its own. A plain value is a number or
// something else that is not text.
func proveNamed(names []string, value string, plain bool) proof {
	graded, strict, kind := gradePlace(names)

	if match := fallback.FindStringSubmatch(value); match != nil {
		value = match[1]
	}

	value = strings.TrimSpace(value)

	if graded == harmless || value == "" || isPlaceholder(value) {
		return proof{}
	}

	confidence := ""

	switch graded {
	case chosen:
		confidence = rateChosen(value)
	case issued:
		confidence = rateIssued(value, strict, plain)
	case vague:
		confidence = rateVague(names[len(names)-1], value, plain)
	}

	if confidence == "" {
		return proof{}
	}

	return proof{kind: kind, confidence: confidence}
}

func rateChosen(value string) string {
	if strings.ContainsAny(value, " \t") && sentence.MatchString(value) {
		first := []rune(value)[0]

		// A message begins or ends like a sentence, or carries colours and values.
		if unicode.IsUpper(first) || strings.ContainsAny(value[len(value)-1:], ".!?:") ||
			strings.ContainsAny(value, "&§%{<") {
			return ""
		}

		return Possible
	}

	if slices.Contains(examples, strings.ToLower(value)) || location.MatchString(value) {
		return Possible
	}

	return Likely
}

func rateIssued(value string, strict bool, plain bool) string {
	if strings.ContainsAny(value, " \t") || (plain && (!strict || len(value) < 8)) {
		return ""
	}

	if location.MatchString(value) {
		if len(value) >= 32 && !strings.Contains(value, ".") {
			return Possible
		}

		return ""
	}

	if len(value) >= 8 && looksIssued(value) {
		return Likely
	}

	// The name is clear, but the value could also be the name of a scheme, a header, or another setting.
	if strict && !slices.Contains(examples, strings.ToLower(value)) && len(value) >= 3 {
		return Possible
	}

	return ""
}

// rateVague accepts a short password only beneath pass, because key and auth name many other things.
func rateVague(name string, value string, plain bool) string {
	if plain || strings.ContainsAny(value, " \t") || location.MatchString(value) {
		return ""
	}

	words := splitWords(name)

	if last := words[len(words)-1]; last == "pass" || last == "pw" {
		return Possible
	}

	if len(value) >= 16 && looksIssued(value) && !strings.ContainsAny(value, ".:+") {
		return Possible
	}

	return ""
}

// proveRandom judges a value by nothing but its letters.
func proveRandom(names []string, value string) proof {
	if len(names) == 0 || !unbroken.MatchString(value) || strings.HasPrefix(value, "eyJ") ||
		strings.HasPrefix(value, "sha") {
		return proof{}
	}

	for _, word := range splitWords(names[len(names)-1]) {
		if slices.Contains(identities, word) {
			return proof{}
		}
	}

	if countKinds(value) < 3 || measureEntropy(value) < 4.3 {
		return proof{}
	}

	return proof{kind: KindRandom, confidence: Possible}
}

func countKinds(value string) int {
	count := 0

	for _, kind := range []func(rune) bool{unicode.IsDigit, unicode.IsUpper, unicode.IsLower} {
		if strings.IndexFunc(value, kind) >= 0 {
			count++
		}
	}

	return count
}

// measureEntropy returns the bits that one letter carries.
func measureEntropy(value string) float64 {
	counts := map[rune]int{}

	for _, letter := range value {
		counts[letter]++
	}

	bits := 0.0

	for _, count := range counts {
		share := float64(count) / float64(len(value))
		bits -= share * math.Log2(share)
	}

	return bits
}

// looksIssued tells a value from a word, such as the kind of token that a grammar expects.
func looksIssued(value string) bool {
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

// isPlaceholder recognises values that stand for one given elsewhere.
func isPlaceholder(value string) bool {
	// The default inside a reference is a value of its own.
	if reference.MatchString(value) {
		match := fallback.FindStringSubmatch(value)

		return match == nil || isPlaceholder(match[1])
	}

	lowered := strings.ToLower(value)

	if slices.Contains(placeholders, lowered) || strings.Trim(lowered, "*x.-_") == "" {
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
