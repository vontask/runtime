package agent

import (
	"strings"

	"github.com/vontask/runtime/internal/protocol"
)

// A filter follows one process. Only the length of a matching prefix survives a chunk boundary.
type filter struct {
	patterns []pattern
	widths   []int
}

type pattern struct {
	text     string
	fallback []int
	progress [2]int
}

func newFilter(masks []string) *filter {
	result := &filter{}

	for _, text := range encodings(masks) {
		item := pattern{text: text, fallback: make([]int, len(text))}

		for index := 1; index < len(text); index++ {
			item.fallback[index] = item.advance(item.fallback[index-1], text[index])
		}

		result.patterns = append(result.patterns, item)
	}

	return result
}

// advance uses the longest matching suffix after a mismatch, including overlapping occurrences.
func (item *pattern) advance(prefix int, letter byte) int {
	for prefix > 0 && item.text[prefix] != letter {
		prefix = item.fallback[prefix-1]
	}

	if item.text[prefix] == letter {
		return prefix + 1
	}

	return 0
}

func (item *pattern) mark(text string, widths []int, stream int) {
	prefix := item.progress[stream]

	for index := 0; index < len(text); index++ {
		if prefix == 0 {
			offset := strings.IndexByte(text[index:], item.text[0])

			if offset < 0 {
				break
			}

			index += offset
		}

		prefix = item.advance(prefix, text[index])

		if prefix == len(item.text) {
			widths[index] = max(widths[index], prefix)
			prefix = item.fallback[prefix-1]
		}
	}

	// Output can stop indefinitely at this point. Hide an unfinished match before recording even the first part.
	widths[len(text)-1] = max(widths[len(text)-1], prefix)
	item.progress[stream] = prefix
}

func (filter *filter) apply(line *protocol.Line) {
	text := line.Text

	if len(filter.patterns) == 0 || text == "" {
		return
	}

	stream := 0

	if line.Stream == "stderr" {
		stream = 1
	}

	size := len(text)

	if cap(filter.widths) < size {
		filter.widths = make([]int, size)
	} else {
		filter.widths = filter.widths[:size]

		clear(filter.widths)
	}

	for index := range filter.patterns {
		filter.patterns[index].mark(text, filter.widths, stream)
	}

	// Merge spans backwards so that a shorter match can never expose the end of a longer one.
	for index := size - 1; index > 0; index-- {
		filter.widths[index-1] = max(filter.widths[index-1], filter.widths[index]-1)
	}

	var output strings.Builder
	var start int

	for index, width := range filter.widths {
		if width == 0 {
			continue
		}

		if index == 0 || index > start {
			output.WriteString(text[start:index])
			output.WriteString("[redacted]")
		}

		start = index + 1
	}

	if start > 0 {
		output.WriteString(text[start:])

		line.Text = output.String()
	}
}
