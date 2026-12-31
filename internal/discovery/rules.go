package discovery

import (
	"slices"

	"github.com/vontask/runtime/internal/protocol"
)

// Verdict is what the rules say about one file.
type Verdict struct {
	Listed bool

	// Content asks for the text as well, and Adopt for the import without a person, which needs the text.
	Content bool

	Adopt bool
}

type rule struct {
	patterns []Pattern

	verdict Verdict
}

// Rules are the ordered rules of one instance. The last one that matches a path decides it.
type Rules []rule

// ParseRules leaves out rules whose pattern cannot match any path.
func ParseRules(sources []protocol.DiscoveryRule) Rules {
	rules := make(Rules, 0, len(sources))

	for _, source := range sources {
		patterns := ParsePatterns([]string{source.Pattern})

		if len(patterns) == 0 {
			continue
		}

		var verdict Verdict

		if !source.Exclude {
			verdict = Verdict{Listed: true, Content: source.Content || source.Adopt, Adopt: source.Adopt}
		}

		rules = append(rules, rule{patterns: patterns, verdict: verdict})
	}

	return rules
}

// Decide returns nothing for a path that no rule matches.
func (rules Rules) Decide(name string) Verdict {
	for _, rule := range slices.Backward(rules) {
		if Matches(rule.patterns, name) {
			return rule.verdict
		}
	}

	return Verdict{}
}

// Reaches reports whether something inside the folder could be listed, or adopted if that is what the caller looks for.
func (rules Rules) Reaches(folder string, adopt bool) bool {
	for _, rule := range slices.Backward(rules) {
		if rule.verdict.Listed && (rule.verdict.Adopt || !adopt) && Reaches(rule.patterns, folder) {
			return true
		}

		// Every earlier rule is overruled for the whole folder.
		if fills(rule.patterns, folder) {
			return false
		}
	}

	return false
}

// Adopts reports whether any rule asks for adoption.
func (rules Rules) Adopts() bool {
	return slices.ContainsFunc(rules, func(rule rule) bool { return rule.verdict.Adopt })
}

// fills reports whether one of the patterns covers everything inside the folder.
func fills(patterns []Pattern, folder string) bool {
	return slices.ContainsFunc(patterns, func(pattern Pattern) bool {
		last := len(pattern.parts) - 1

		if pattern.parts[last] != spread {
			return false
		}

		// The folder has led to the final ** when the pattern without it may end there or earlier.
		ended, _ := pattern.follow(folder)

		return ended
	})
}
