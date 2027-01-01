package filesearch

import (
	"context"
	"errors"
	"io"
	"regexp"
	"regexp/syntax"
	"strings"
	"unicode/utf8"
)

const (
	// patternLength bounds the text of a regular expression in bytes.
	patternLength = 1000

	// patternSize bounds the instructions of a compiled one, because each character may have to pass all of them.
	patternSize = 5000

	// quickLine is the longest line that is matched without looking at the context in between.
	quickLine = 4 << 10
)

// Pattern accepts text that contains a literal or a match of a regular expression.
type Pattern struct {
	expression *regexp.Regexp

	literal string

	sensitive bool
}

// Compile reads a pattern. Its error is meant for the person who wrote the pattern.
func Compile(text string, regular bool, sensitive bool) (*Pattern, error) {
	if !regular {
		if !sensitive {
			text = strings.ToLower(text)
		}

		return &Pattern{literal: text, sensitive: sensitive}, nil
	}

	if len(text) > patternLength {
		return nil, errors.New("the regular expression is longer than 1,000 bytes")
	}

	parsed, err := syntax.Parse(text, syntax.Perl)

	if err != nil {
		var problem *syntax.Error

		if errors.As(err, &problem) {
			return nil, errors.New("invalid regular expression: " + problem.Code.String() + ": " + clip(problem.Expr))
		}

		return nil, errors.New("invalid regular expression")
	}

	// Measuring before compiling keeps nested repetitions from taking the memory that the limit is meant to save.
	if measure(parsed) > patternSize {
		return nil, errors.New("the regular expression is too complex: use fewer or smaller repetitions")
	}

	// The expression is valid alone, so that nothing in it can end or change this prefix.
	if !sensitive {
		text = "(?i)" + text
	}

	expression, err := regexp.Compile(text)

	if err != nil {
		return nil, errors.New("the regular expression is too complex: use fewer or smaller repetitions")
	}

	return &Pattern{expression: expression}, nil
}

// measure estimates the instructions of an expression. It stops counting above the limit.
func measure(expression *syntax.Regexp) int {
	size := 1

	if expression.Op == syntax.OpLiteral {
		size = len(expression.Rune)
	}

	for _, part := range expression.Sub {
		size = min(size+measure(part), patternSize+1)
	}

	if expression.Op == syntax.OpRepeat {
		size *= max(expression.Min, expression.Max, 1)
	}

	return min(size, patternSize+1)
}

// Match reports whether a line matches. It ends early when the context does, and its answer then means nothing.
func (pattern *Pattern) Match(ctx context.Context, line string) bool {
	if pattern.expression == nil {
		if !pattern.sensitive {
			line = strings.ToLower(line)
		}

		return strings.Contains(line, pattern.literal)
	}

	if len(line) <= quickLine {
		return pattern.expression.MatchString(line)
	}

	return pattern.expression.MatchReader(&runes{ctx: ctx, rest: line})
}

// runes reads a long line and ends it when the context ends, which is the only way to interrupt an expression.
type runes struct {
	ctx context.Context

	rest string

	count int
}

func (reader *runes) ReadRune() (rune, int, error) {
	reader.count++

	if reader.rest == "" || reader.count%1024 == 0 && reader.ctx.Err() != nil {
		return 0, 0, io.EOF
	}

	symbol, size := utf8.DecodeRuneInString(reader.rest)
	reader.rest = reader.rest[size:]

	return symbol, size, nil
}

func clip(text string) string {
	if len(text) <= 200 {
		return text
	}

	return strings.ToValidUTF8(text[:200], "") + "…"
}
