package sensitive

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

// nearby bounds the lines above a setting that are searched for the section it belongs to.
const nearby = 200

var (
	// setting finds a name, a separator, and the beginning of a value, also within an element of XML.
	setting = regexp.MustCompile(`([\p{L}_][\p{L}\p{N}_.\-]*)["']?[ \t]*(=>|:=|[:=>])[ \t]*`)

	// element finds the value of an element of XML that has attributes.
	element = regexp.MustCompile(`<([\p{L}_][\p{L}\p{N}_.\-]*)\s[^<>]*[^<>/](>)`)

	// entry finds a name and a value that are fields of their own, as in lists of environment variables.
	entry = regexp.MustCompile(
		`(?i)\b(?:name|key)["']?\s*[:=]\s*["']?([A-Za-z_][\w.\-]*)["']?[\s,/>]+(?:<|-\s)?["']?value["']?\s*([:=>])\s*`)

	// constant finds the arguments of a function that stores a setting.
	constant = regexp.MustCompile(
		`(?i)\b(?:define|set\w*|put|add|with\w*)\s*\(\s*["']([A-Za-z_][\w.\-]*)["']\s*(,)\s*`)

	// statement finds a password in SQL.
	statement = regexp.MustCompile(`(?i)\b(?:identified\s+(?:with\s+\S+\s+)?by|password)\s+'([^'\n]+)'`)

	// directive finds a setting without a separator, as in many configuration files.
	directive = regexp.MustCompile(`^[ \t]*([A-Za-z][\w.\-]*)([ \t]+)(?:"[^"\n]*"|'[^'\n]*'|[^\s"']+)[ \t;]*\r?$`)

	section = regexp.MustCompile(`^\s*\[+\s*["']?([^\]"']+)["']?\s*\]+`)

	// closing ends a private key.
	closing = regexp.MustCompile(`-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----`)

	// substitution finds a reference at the beginning of a value, with nothing but punctuation after it.
	substitution = regexp.MustCompile(`^(\$+\{\{[^{}]*\}\}|\$+\{[^{}]*\})[ \t}\])/>"',;]*$`)

	naming = regexp.MustCompile(`^[A-Za-z_][\w.\-]*$`)

	directiveEndings = []string{".conf", ".cfg", ".cnf", ".config", ".rc", ""}
)

func isName(text string) bool {
	return naming.MatchString(text)
}

// place is a credential in text without structure.
type place struct {
	proof proof

	start, end int

	// clear is false when the end of the value is uncertain.
	clear bool

	label []string
}

type scanner struct {
	path, text string

	// lowered is the text in lower case. Its offsets may differ.
	lowered string

	// code is true when only a literal in quotes is a value, because everything else is an expression.
	code bool

	// structured is true when the text is what remains of a document whose values were judged by themselves.
	structured bool

	// mapped reports whether a rule makes every value beneath the name a credential.
	mapped func(name string) bool

	// lines holds where each line begins.
	lines []int
}

func newScanner(name string, text string) *scanner {
	scanner := &scanner{path: name, text: text, lowered: strings.ToLower(text), lines: []int{0}}
	scanner.mapped = func(string) bool { return false }
	scanner.code = slices.Contains(codeEndings, strings.ToLower(path.Ext(name)))

	for offset := range len(text) {
		if text[offset] == '\n' {
			scanner.lines = append(scanner.lines, offset+1)
		}
	}

	return scanner
}

// match finds a pattern that never spans lines, only in the lines that suit it. Short texts are matched much faster.
func (scanner *scanner) match(pattern *regexp.Regexp, suits func(line string) bool, visit func(match []int)) {
	for line, begin := range scanner.lines {
		text := scanner.readLine(line)

		if !suits(text) {
			continue
		}

		for _, match := range pattern.FindAllStringSubmatchIndex(text, -1) {
			for index := range match {
				if match[index] >= 0 {
					match[index] += begin
				}
			}

			visit(match)
		}
	}
}

func (scanner *scanner) scan(visit func(place place)) {
	scanner.scanFormats(visit)
	scanner.scanSettings(visit)

	if scanner.structured {
		return
	}

	if !strings.Contains(scanner.lowered, "password") && !strings.Contains(scanner.lowered, "identified") {
		return
	}

	for _, match := range statement.FindAllStringSubmatchIndex(scanner.text, -1) {
		if value := scanner.text[match[2]:match[3]]; !isPlaceholder(value) {
			visit(place{
				proof: proof{kind: KindName, confidence: Likely}, start: match[2], end: match[3], clear: true,
				label: []string{"password"},
			})
		}
	}
}

// scanFormats finds credentials that need no name, and those within addresses and command lines.
func (scanner *scanner) scanFormats(visit func(place place)) {
	for _, format := range formats {
		if len(format.hints) == 0 {
			scanner.match(format.pattern, format.suits, func(match []int) {
				visit(place{
					proof: format.proof, start: match[0], end: match[1], clear: true, label: scanner.nameLine(match[0]),
				})
			})
		} else if format.suits(scanner.lowered) {
			scanner.scanFormat(format, visit)
		}
	}

	scanner.match(login, hasLogin, func(match []int) {
		if !isPlaceholder(scanner.text[match[2]:match[3]]) {
			visit(place{
				proof: proof{kind: KindAddress, confidence: Certain}, start: match[2], end: match[3], clear: true,
				label: scanner.nameLine(match[0]),
			})
		}
	})

	scanner.match(parameter, hasParameter, func(match []int) {
		name, value := scanner.text[match[2]:match[3]], scanner.text[match[4]:match[5]]

		if evidence := proveParameter(name, value); evidence.confidence != "" {
			visit(place{proof: evidence, start: match[4], end: match[5], clear: true, label: []string{name}})
		}
	})
}

func (scanner *scanner) scanFormat(format format, visit func(place place)) {
	group := max(format.pattern.SubexpIndex("value"), 0) * 2
	passed := 0

	for _, match := range format.pattern.FindAllStringSubmatchIndex(scanner.text, -1) {
		start, end := match[group], match[group+1]
		value := scanner.text[start:end]

		if start < passed {
			continue
		}

		// PuTTY's format has several parts.
		clear := !strings.HasPrefix(value, "PuTTY")

		if strings.HasPrefix(value, "-----BEGIN") {
			last := closing.FindStringIndex(scanner.text[end:])
			clear = last != nil

			// Without an end, the key may continue in a way that nobody can tell.
			if passed = len(scanner.text); clear {
				end += last[1]
				passed = end
			}
		}

		visit(place{proof: format.proof, start: start, end: end, clear: clear, label: scanner.nameLine(start)})
	}
}

// scanSettings finds names that promise a credential, followed by a value.
func (scanner *scanner) scanSettings(visit func(place place)) {
	consider := func(match []int, begin int) {
		before, separator := byte(0), scanner.text[match[4]:match[5]]

		if match[2] > 0 {
			before = scanner.text[match[2]-1]
		}

		// The query of an address is examined as such, and a greater-than sign compares unless it ends an element.
		if before == '?' || before == '&' || (separator == ">" && before != '<') {
			return
		}

		scanner.judge(scanner.text[match[2]:match[3]], match[2], begin, separator, visit)
	}

	separated := func(line string) bool { return strings.ContainsAny(line, ":=>") }

	scanner.match(setting, separated, func(match []int) { consider(match, match[1]) })

	if scanner.structured {
		return
	}

	// These can span lines.
	for _, spanning := range []struct {
		pattern *regexp.Regexp

		hint string
	}{{element, "<"}, {entry, "value"}, {constant, "("}} {
		if !strings.Contains(scanner.lowered, spanning.hint) {
			continue
		}

		for _, match := range spanning.pattern.FindAllStringSubmatchIndex(scanner.text, -1) {
			consider(match, match[1])
		}
	}

	if scanner.path == "" || !slices.Contains(directiveEndings, strings.ToLower(path.Ext(scanner.path))) {
		return
	}

	spaced := func(line string) bool { return strings.ContainsAny(line, " \t") }

	scanner.match(directive, spaced, func(match []int) {
		// What begins with a separator is a setting that was found as such.
		if strings.IndexByte(":=", scanner.text[match[5]]) < 0 {
			consider(match, match[5])
		}
	})
}

func (scanner *scanner) judge(name string, start int, begin int, separator string, visit func(place place)) {
	mapped := scanner.mapped(name)

	if graded, _ := gradeName(splitWords(name)); graded == harmless && !mapped && !scanner.inherits(name) {
		return
	}

	found := scanner.read(start, begin, separator)
	value := scanner.text[found.start:found.end]

	if strings.TrimSpace(value) == "" || (scanner.code && !found.quoted && separator != ",") {
		return
	}

	names := []string{name}

	// The sections matter only to a name that does not say enough by itself.
	if graded, _ := gradeName(splitWords(name)); graded <= vague {
		names = append(scanner.enclose(start), name)
	}

	evidence := proveNamed(names, value, !found.quoted && number.MatchString(value))

	if evidence.confidence == "" && (!mapped || reference.MatchString(value)) {
		return
	}

	visit(place{proof: evidence, start: found.start, end: found.end, clear: found.clear, label: []string{name}})
}

// inherits reports whether a name could be a credential because of the section around it.
func (scanner *scanner) inherits(name string) bool {
	words := splitWords(name)

	return !scanner.structured && len(words) == 1 && slices.Contains(carriers, words[0])
}

// enclose returns the names of the sections around an offset, from the outermost. It follows indentation, which most
// formats have even where it means nothing, and headers in brackets.
func (scanner *scanner) enclose(offset int) []string {
	base := path.Base(scanner.path)
	names := []string{}
	line := scanner.countLine(offset)
	depth := measureIndent(scanner.readLine(line))

	for above := line - 1; above >= max(0, line-nearby); above-- {
		text := scanner.readLine(above)

		if strings.TrimSpace(text) == "" {
			continue
		}

		if strings.HasPrefix(strings.TrimSpace(text), "[") {
			if match := section.FindStringSubmatch(text); match != nil {
				names = append(names, match[1])

				break
			}
		}

		if indent := measureIndent(text); indent < depth {
			depth = indent

			if match := setting.FindStringSubmatch(text); match != nil {
				names = append(names, match[1])
			} else if words := splitWords(text); len(words) > 0 {
				names = append(names, words[0])
			}
		}
	}

	names = append(names, strings.TrimSuffix(base, path.Ext(base)))

	slices.Reverse(names)

	return names
}

// nameLine returns the first setting on the line, which names a credential better than its form does.
func (scanner *scanner) nameLine(offset int) []string {
	begin := scanner.lines[scanner.countLine(offset)]

	if match := setting.FindStringSubmatch(scanner.text[begin:offset]); match != nil {
		return []string{match[1]}
	}

	return nil
}

func (scanner *scanner) countLine(offset int) int {
	line, found := slices.BinarySearch(scanner.lines, offset)

	if found {
		return line
	}

	return line - 1
}

func (scanner *scanner) readLine(line int) string {
	end := len(scanner.text)

	if line+1 < len(scanner.lines) {
		end = scanner.lines[line+1] - 1
	}

	return scanner.text[scanner.lines[line]:end]
}

func measureIndent(line string) int {
	return len(line) - len(strings.TrimLeft(line, " \t"))
}

// extent bounds a value that follows a separator.
type extent struct {
	start, end int

	quoted bool

	clear bool
}

// read finds the value after a separator. A list or a block gives its first line, so that it can be judged, but no
// clear end.
func (scanner *scanner) read(start int, begin int, separator string) extent {
	line := scanner.countLine(begin)
	end := scanner.lines[line] + len(strings.TrimRight(scanner.readLine(line), " \t\r"))

	if begin >= end {
		return scanner.readBelow(line, begin)
	}

	rest := scanner.text[begin:end]

	switch {
	case slices.Contains([]string{"|", ">", "|-", ">-", "|+", ">+"}, rest) && separator == ":":
		return scanner.readBlock(line, begin)
	case strings.HasPrefix(rest, "# "):
		return scanner.readBelow(line, begin)
	case rest[0] == ',':
		return extent{start: begin, end: begin}
	case rest[0] == '[':
		return scanner.readList(begin)
	case rest[0] == '"', rest[0] == '\'', rest[0] == '`':
		return scanner.readQuoted(begin)
	case opensContainer(rest):
		return extent{start: begin, end: begin}
	}

	// In XML the next element ends the value.
	if separator == ">" {
		length := strings.IndexByte(rest, '<')

		if length >= 0 {
			return extent{start: begin, end: begin + length, clear: true}
		}
	}

	return scanner.readPlain(start, begin, end)
}

// opensContainer is true for a mapping, whose settings are examined by themselves, and for an alias in YAML.
func opensContainer(rest string) bool {
	if strings.HasPrefix(rest, "{{") {
		return false
	}

	return rest[0] == '{' && (len(rest) == 1 || strings.IndexByte(" \t\"'}", rest[1]) >= 0) ||
		(rest[0] == '*' || rest[0] == '&') && len(rest) > 1 && isName(rest[1:])
}

// readBelow accepts only a list on the next line, because anything else there is another setting.
func (scanner *scanner) readBelow(line int, begin int) extent {
	if line+1 < len(scanner.lines) {
		next := scanner.readLine(line + 1)

		if trimmed := strings.TrimLeft(next, " \t"); strings.HasPrefix(trimmed, "- ") {
			start := scanner.lines[line+1] + len(next) - len(trimmed) + 2
			end := scanner.lines[line+1] + len(strings.TrimRight(next, " \t\r"))

			return scanner.trim(extent{start: min(start, end), end: end})
		}
	}

	return extent{start: begin, end: begin}
}

func (scanner *scanner) readBlock(line int, begin int) extent {
	if line+1 >= len(scanner.lines) {
		return extent{start: begin, end: begin}
	}

	next := scanner.readLine(line + 1)

	return extent{
		start: scanner.lines[line+1] + measureIndent(next),
		end:   scanner.lines[line+1] + max(measureIndent(next), len(strings.TrimRight(next, " \t\r"))),
	}
}

func (scanner *scanner) readList(begin int) extent {
	start := begin + len(scanner.text[begin:]) - len(strings.TrimLeft(scanner.text[begin:], " \t\r\n["))
	length := strings.IndexAny(scanner.text[start:], ",]\r\n")

	if length < 0 {
		length = len(scanner.text) - start
	}

	return scanner.trim(extent{start: start, end: start + length})
}

// trim removes the quotes around a value.
func (scanner *scanner) trim(found extent) extent {
	for found.end-found.start >= 2 && strings.IndexByte(`"'`, scanner.text[found.start]) >= 0 {
		found.quoted = true
		found.start++

		if scanner.text[found.end-1] == scanner.text[found.start-1] {
			found.end--
		}
	}

	return found
}

func (scanner *scanner) readQuoted(begin int) extent {
	quote := scanner.text[begin]
	line := scanner.countLine(begin)
	end := scanner.lines[line] + len(scanner.readLine(line))

	// Three quotes open text that may span lines.
	if strings.HasPrefix(scanner.text[begin:], strings.Repeat(string(quote), 3)) {
		return extent{start: min(begin+3, end), end: max(begin+3, end), quoted: true}
	}

	for offset := begin + 1; offset < end; offset++ {
		if scanner.text[offset] == '\\' && quote == '"' {
			offset++
		} else if scanner.text[offset] == quote {
			return extent{start: begin + 1, end: offset, quoted: true, clear: true}
		}
	}

	return extent{start: begin + 1, end: end}
}

// readPlain takes everything to the end of the line, without a comment or the punctuation around the value. Spaces
// within the value are clear only where the whole line is one setting.
func (scanner *scanner) readPlain(start int, begin int, end int) extent {
	rest := scanner.text[begin:end]
	before := scanner.text[scanner.lines[scanner.countLine(start)]:start]
	commented := false

	for _, comment := range []string{" #", "\t#", " //", " ;"} {
		if short, _, found := strings.Cut(rest, comment); found {
			rest = strings.TrimRight(short, " \t")
			commented = true
		}
	}

	// The brace of a reference belongs to it, unlike one that ends an object around the value.
	if whole := strings.TrimRight(rest, ",;"); isPlaceholder(whole) {
		return extent{start: begin, end: begin + len(whole), clear: true}
	}

	if match := substitution.FindStringSubmatch(rest); match != nil {
		return extent{start: begin, end: begin + len(match[1]), clear: true}
	}

	rest = strings.TrimRight(rest, ",;")

	if strings.ContainsAny(before, "{[(<") {
		rest, _, _ = strings.Cut(rest, ",")
		rest = strings.TrimRight(rest, " \t}])/>\"'")
	}

	alone := strings.Trim(before, " \t#;/-") == "" || strings.TrimSpace(before) == "export"

	return extent{
		start: begin, end: begin + len(rest),
		clear: !strings.ContainsAny(rest, " \t") || (alone && !commented),
	}
}
