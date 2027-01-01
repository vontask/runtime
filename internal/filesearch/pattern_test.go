package filesearch

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/protocol"
)

func TestPatternsMatchLines(t *testing.T) {
	for _, test := range []struct {
		pattern   string
		line      string
		regular   bool
		sensitive bool
		matches   bool
	}{
		{"LAMP", "a lamp", false, false, true},
		{"LAMP", "a lamp", false, true, false},
		{"a.b", "axb", false, false, false},
		{"(", "f(x)", false, false, true},
		{"a.b", "axb", true, false, true},
		{"A.B", "axb", true, true, false},
		{`^\d{3}$`, "142", true, false, true},
		{`^\d{3}$`, "1422", true, false, false},
		{"first|SECOND", "the second", true, false, true},
		{"(?-i)SECOND", "the second", true, false, false},
		{"É", "café", false, false, true},
		{"É", "café", true, false, true},
	} {
		pattern, err := Compile(test.pattern, test.regular, test.sensitive)

		if err != nil {
			t.Errorf("%q: %v", test.pattern, err)

			continue
		}

		if found := pattern.Match(t.Context(), test.line); found != test.matches {
			t.Errorf("%+v: %v", test, found)
		}

		// A long line takes another path, which must agree.
		if strings.ContainsAny(test.pattern, "^$") {
			continue
		}

		if found := pattern.Match(t.Context(), strings.Repeat("-", quickLine)+test.line); found != test.matches {
			t.Errorf("long line, %+v: %v", test, found)
		}
	}
}

func TestPatternsNameTheirProblem(t *testing.T) {
	for pattern, problem := range map[string]string{
		"(a":                              "missing closing )",
		"[z-a]":                           "invalid character class range: z-a",
		"a**":                             "invalid nested repetition operator: **",
		`a(?=b)`:                          "invalid or unsupported Perl syntax",
		`\1`:                              "invalid escape sequence",
		"\xff":                            "invalid UTF-8",
		"a{1001}":                         "invalid repeat count",
		")(?i:x":                          "unexpected )",
		strings.Repeat("a", 1001):         "longer than 1,000 bytes",
		"(a{100}){100}":                   "invalid repeat count",
		strings.Repeat("[a-c]{900}x?", 9): "too complex",
		strings.Repeat("(", 999):          "invalid regular expression",
	} {
		if _, err := Compile(pattern, true, false); err == nil || !strings.Contains(err.Error(), problem) {
			t.Errorf("%.30q: %v, want %q", pattern, err, problem)
		}
	}
}

func TestDifficultExpressionsStayLinear(t *testing.T) {
	pattern, err := Compile("(a*)*(a|aa)+(a?){30}b", true, true)

	if err != nil {
		t.Fatal(err)
	}

	begun := time.Now()

	if pattern.Match(t.Context(), strings.Repeat("a", 200_000)) {
		t.Error("matched without a b")
	}

	if spent := time.Since(begun); spent > 20*time.Second {
		t.Errorf("took %s", spent)
	}
}

func TestLongLinesEndWithTheContext(t *testing.T) {
	pattern, err := Compile("a.*z", true, true)

	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	reader := &runes{ctx: ctx, rest: strings.Repeat("a", 1<<20)}

	if pattern.expression.MatchReader(reader) || reader.count > 1024 {
		t.Errorf("read %d characters after the end", reader.count)
	}
}

func TestLimitsAreCompletedAndLowered(t *testing.T) {
	limits, lowered := Settle(protocol.SearchLimits{Entries: 7, Seconds: 99, FileBytes: -1}, Usual(), Permitted())
	wanted := Usual()
	wanted.Entries, wanted.Seconds = 7, 30

	if limits != wanted || len(lowered) != 1 || lowered[0] != LimitSeconds {
		t.Errorf("limits = %+v, lowered = %v", limits, lowered)
	}

	usual, highest, ceiling := Usual(), Permitted(), Ceiling()

	for index, field := range Fields(&highest) {
		if *Fields(&usual)[index].Value > *field.Value || *field.Value > *Fields(&ceiling)[index].Value {
			t.Errorf("%s is out of order", field.Name)
		}
	}
}
