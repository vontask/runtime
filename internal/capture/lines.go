package capture

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/vontask/runtime/internal/patch"
	"github.com/vontask/runtime/internal/protocol"
)

// depthLimit bounds how often a gap between two equal lines is searched again, which keeps the work for a file of n
// lines near n log n. Whatever remains counts as changed, and then only shares fewer lines with the template.
const depthLimit = 32

// chunk is the smallest run of whole rendered lines whose borders no value crosses.
type chunk struct {
	first int

	last int

	start int

	end int

	secret bool
}

// compareLines takes unchanged lines from the template and all others from the target.
func (current *comparison) compareLines(target []byte) (Result, error) {
	source := current.source
	rendered, text := string(source.Rendered), string(target)

	if rendered == text {
		if len(current.result.Withheld) > 0 {
			current.result.Form = protocol.FormWithheld

			return current.result, nil
		}

		return Result{Unmatched: current.result.Unmatched}, nil
	}

	content := target

	if source.Expanded {
		former, latter := splitLines(rendered), splitLines(text)
		restored, safe := source.restore(former, latter)

		if !safe {
			return current.withhold(SecretChanged), nil
		}

		written, err := source.render(restored)

		if err != nil || string(written) != text {
			return Result{}, fmt.Errorf("%w: its lines cannot be restored", ErrSource)
		}

		content = restored
	}

	if len(content) > Limit {
		return current.withhold(TooLarge), nil
	}

	if current.exposes(content) {
		return current.withhold(SecretPresent), nil
	}

	current.result.Form = protocol.FormContent
	current.result.Content = content

	return current.result, nil
}

// exposes also looks at decoded values, because every format has its own ways to write one text.
func (current *comparison) exposes(content []byte) bool {
	if current.detector.inText(string(content)) {
		return true
	}

	format, err := patch.DetectFormat(current.source.Path)

	if err != nil {
		return false
	}

	document, err := patch.ReadDocument(format, content)

	return err == nil && current.detector.inDocument(document)
}

// restore returns the source of the latter lines, and false when a line that held a secret changed.
func (source Source) restore(former []string, latter []string) ([]byte, bool) {
	matches := align(former, latter)
	places := slices.Repeat([]int{-1}, len(former))

	for position, match := range matches {
		if match >= 0 {
			places[match] = position
		}
	}

	chunks := source.divide(former)
	kept := make(map[int]chunk, len(chunks))

	// Without any line, all values are empty, and nothing says where they stood.
	if len(former) == 0 && slices.ContainsFunc(source.Spans, func(span Span) bool { return span.Secret }) {
		return nil, false
	}

	for _, part := range chunks {
		whole := places[part.first] >= 0

		for line := part.first + 1; line < part.last; line++ {
			whole = whole && places[line] == places[line-1]+1
		}

		if whole {
			kept[places[part.first]] = part
		} else if part.secret {
			return nil, false
		}
	}

	var output []byte

	for position := 0; position < len(latter); position++ {
		part, exists := kept[position]

		if !exists {
			output = append(output, source.escape([]byte(latter[position]))...)

			continue
		}

		output = append(output, source.Template[part.start:part.end]...)
		position += part.last - part.first - 1
	}

	return output, true
}

// divide groups the rendered lines into chunks and finds the part of the template behind each.
func (source Source) divide(lines []string) []chunk {
	var chunks []chunk
	var current chunk

	offset, taken := 0, 0

	for index, line := range lines {
		final := index == len(lines)-1
		offset += len(line)

		// An empty value between two lines belongs to the second one.
		for taken < len(source.Spans) && (source.Spans[taken].Start < offset || final) {
			current.secret = current.secret || source.Spans[taken].Secret
			taken++
		}

		current.last = index + 1
		current.end = offset

		if taken > 0 {
			latest := source.Spans[taken-1]

			if latest.End > offset {
				continue
			}

			current.end = latest.TemplateEnd + offset - latest.End
		}

		chunks = append(chunks, current)
		current = chunk{first: current.last, start: current.end}
	}

	return chunks
}

// splitLines keeps line endings, so that a changed ending is a changed line.
func splitLines(text string) []string {
	if text == "" {
		return nil
	}

	lines := strings.SplitAfter(text, "\n")

	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	return lines
}

// align returns for each latter line the equal former line it is matched with, or -1. Matches never cross. It relies on
// lines that occur once on each side, and on equal lines next to those.
func align(former []string, latter []string) []int {
	aligner := aligner{former: former, latter: latter, matches: slices.Repeat([]int{-1}, len(latter))}

	aligner.match(region{formerEnd: len(former), latterEnd: len(latter)}, 0)

	return aligner.matches
}

type aligner struct {
	former []string

	latter []string

	matches []int
}

type region struct {
	formerStart, formerEnd int

	latterStart, latterEnd int
}

// tally counts one text on both sides and remembers its last former line.
type tally struct {
	former int

	latter int

	line int
}

type anchor struct {
	former int

	latter int
}

func (aligner *aligner) match(area region, depth int) {
	for area.formerStart < area.formerEnd && area.latterStart < area.latterEnd &&
		aligner.former[area.formerStart] == aligner.latter[area.latterStart] {
		aligner.matches[area.latterStart] = area.formerStart
		area.formerStart++
		area.latterStart++
	}

	for area.formerStart < area.formerEnd && area.latterStart < area.latterEnd &&
		aligner.former[area.formerEnd-1] == aligner.latter[area.latterEnd-1] {
		area.formerEnd--
		area.latterEnd--
		aligner.matches[area.latterEnd] = area.formerEnd
	}

	if area.formerStart == area.formerEnd || area.latterStart == area.latterEnd || depth == depthLimit {
		return
	}

	anchors := aligner.findAnchors(area)

	for _, anchor := range anchors {
		aligner.matches[anchor.latter] = anchor.former

		gap := area
		gap.formerEnd, gap.latterEnd = anchor.former, anchor.latter
		area.formerStart, area.latterStart = anchor.former+1, anchor.latter+1

		aligner.match(gap, depth+1)
	}

	if len(anchors) > 0 {
		aligner.match(area, depth+1)
	}
}

// findAnchors returns the longest run of unique lines that keep their order.
func (aligner *aligner) findAnchors(area region) []anchor {
	tallies := make(map[string]tally, area.formerEnd-area.formerStart)

	for line := area.formerStart; line < area.formerEnd; line++ {
		found := tallies[aligner.former[line]]
		found.former++
		found.line = line
		tallies[aligner.former[line]] = found
	}

	for line := area.latterStart; line < area.latterEnd; line++ {
		found, exists := tallies[aligner.latter[line]]

		if exists {
			found.latter++
			tallies[aligner.latter[line]] = found
		}
	}

	var unique []anchor

	for line := area.latterStart; line < area.latterEnd; line++ {
		if found := tallies[aligner.latter[line]]; found.former == 1 && found.latter == 1 {
			unique = append(unique, anchor{former: found.line, latter: line})
		}
	}

	return longestRun(unique)
}

// longestRun returns the longest subsequence whose former lines increase.
func longestRun(anchors []anchor) []anchor {
	// ends holds for each length the index of the smallest anchor that ends a run of that length.
	var ends []int

	previous := make([]int, len(anchors))

	for index, candidate := range anchors {
		length := sort.Search(len(ends), func(length int) bool {
			return anchors[ends[length]].former >= candidate.former
		})

		previous[index] = -1

		if length > 0 {
			previous[index] = ends[length-1]
		}

		if length == len(ends) {
			ends = append(ends, index)
		} else {
			ends[length] = index
		}
	}

	run := make([]anchor, len(ends))

	if len(ends) == 0 {
		return run
	}

	index := ends[len(ends)-1]

	for position := len(run) - 1; position >= 0; position-- {
		run[position] = anchors[index]
		index = previous[index]
	}

	return run
}
