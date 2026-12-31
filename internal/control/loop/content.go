package loop

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/patch"
	"github.com/vontask/runtime/internal/release"
)

// errDiverged means that both sides changed the same place.
var errDiverged = errors.New("both sides changed the same place")

// text is a source file, whose references have not been replaced.
type text struct {
	content []byte

	digest string

	executable bool

	template bool

	// asset is true for a binary, whose content is not here.
	asset bool
}

// applyChange returns what the live file would be as source, starting from the released source.
func applyChange(change change, released text) (text, error) {
	if change.Form == generated.LoopFormContent {
		return text{
			content: change.Content, executable: change.Executable, template: change.Template || released.template,
		}, nil
	}

	content, err := applyPatch(change.Path, released.content, change.Patch)

	return text{content: content, executable: released.executable, template: released.template}, err
}

// applyPatch applies an agent's patch. What its operations expected were rendered values, which the source has as
// references, so the expectations are left out.
func applyPatch(path string, base []byte, encoded []byte) ([]byte, error) {
	format, err := patch.DetectFormat(path)

	if err != nil {
		return nil, err
	}

	parsed, err := patch.ParsePatch(encoded)

	if err != nil {
		return nil, err
	}

	return patch.ApplyPatch(format, base, relax(parsed))
}

func relax(parsed patch.Patch) patch.Patch {
	relaxed := patch.Patch{Operations: make([]patch.Operation, len(parsed.Operations))}

	for index, operation := range parsed.Operations {
		operation.Expect = nil
		operation.Absent = false

		relaxed.Operations[index] = operation
	}

	return relaxed
}

// mergeContent combines two edits of a base. The conflicts name the keys that both changed, and an empty name is the
// whole file.
func mergeContent(path string, base []byte, left []byte, right []byte) ([]byte, []string, error) {
	if format, err := patch.DetectFormat(path); err == nil {
		merged, conflicts, err := patch.MergeDocuments(format, base, left, right)

		if err == nil && len(conflicts) == 0 {
			return merged, nil, nil
		}

		if err == nil {
			names := make([]string, len(conflicts))

			for index, conflict := range conflicts {
				names[index] = strings.Join(conflict.Path, ".")
			}

			return nil, names, errDiverged
		}
	}

	merged, ok := mergeLines(splitLines(base), splitLines(left), splitLines(right))

	if !ok {
		return nil, []string{""}, errDiverged
	}

	return merged, nil, nil
}

// sameContent compares by meaning where the format allows it.
func sameContent(path string, left []byte, right []byte) bool {
	if bytes.Equal(left, right) {
		return true
	}

	format, err := patch.DetectFormat(path)

	if err != nil {
		return false
	}

	difference, err := patch.DerivePatch(format, left, right)

	return err == nil && len(difference.Operations) == 0
}

func splitLines(content []byte) [][]byte {
	return slices.Collect(bytes.Lines(content))
}

// span is the range of base lines that one side replaced, and what it put there.
type span struct {
	start int

	end int

	lines [][]byte
}

// mergeLines combines two edits when the ranges they replaced lie apart. Each side counts as one range from its first to
// its last difference, so it refuses some edits that could be combined and never combines two that touch.
func mergeLines(base [][]byte, left [][]byte, right [][]byte) ([]byte, bool) {
	first, second := changedSpan(base, left), changedSpan(base, right)

	if first.start == first.end && len(first.lines) == 0 {
		return bytes.Join(right, nil), true
	}

	if second.start == second.end && len(second.lines) == 0 || equalLines(left, right) {
		return bytes.Join(left, nil), true
	}

	if second.start < first.start {
		first, second = second, first
	}

	if first.end >= second.start {
		return nil, false
	}

	return bytes.Join(slices.Concat(
		base[:first.start], first.lines, base[first.end:second.start], second.lines, base[second.end:],
	), nil), true
}

func changedSpan(base [][]byte, side [][]byte) span {
	start := 0

	for start < len(base) && start < len(side) && bytes.Equal(base[start], side[start]) {
		start++
	}

	tail := 0

	for tail < len(base)-start && tail < len(side)-start &&
		bytes.Equal(base[len(base)-1-tail], side[len(side)-1-tail]) {
		tail++
	}

	return span{start: start, end: len(base) - tail, lines: side[start : len(side)-tail]}
}

func equalLines(left [][]byte, right [][]byte) bool {
	return slices.EqualFunc(left, right, bytes.Equal)
}

// destroys reports whether an edit removed more than half of the keys or lines of a file.
func destroys(path string, before []byte, after []byte) bool {
	if format, err := patch.DetectFormat(path); err == nil {
		if lost, total, err := patch.MeasureLoss(format, before, after); err == nil {
			return lost*2 > total
		}
	}

	former, latter := len(splitLines(before)), len(splitLines(after))

	return (former-latter)*2 > former
}

// draftEntries returns the entries that could turn the present file at the destination into the merged one, best first.
// The caller checks which one leads there, because layers above the destination can change the result.
func draftEntries(
	place generated.ChangePut,
	own *configuration.OwnedEntry,
	present text,
	beneath *text,
	merged text,
) []generated.ChangePut {
	entries := []generated.ChangePut{}

	if own != nil {
		// Whoever limited or fixed the entry meant it for its present content as well.
		place.Mandatory = &own.Mandatory

		if len(own.Include) > 0 {
			place.Include = &own.Include
		}

		if len(own.Exclude) > 0 {
			place.Exclude = &own.Exclude
		}
	}

	if own != nil && own.Kind == generated.EntryKindFile {
		content := merged.content

		if !bytes.Equal(own.Content, present.content) {
			combined, _, err := mergeContent(place.Path, present.content, own.Content, merged.content)

			if err != nil {
				return entries
			}

			content = combined
		}

		return append(entries, fileEntry(place, text{
			content: content, executable: merged.executable, template: own.Template || merged.template,
		}))
	}

	flagged := merged.executable == present.executable && merged.template == present.template

	if flagged {
		if own != nil && own.Kind == generated.EntryKindPatch {
			if entry, ok := extendPatch(place, own.Patch, present.content, merged.content); ok {
				entries = append(entries, entry)
			}

			if beneath != nil {
				if entry, ok := extendPatch(place, nil, beneath.content, merged.content); ok {
					entries = append(entries, entry)
				}
			}
		} else if entry, ok := extendPatch(place, nil, present.content, merged.content); ok {
			entries = append(entries, entry)
		}
	}

	return append(entries, fileEntry(place, merged))
}

func fileEntry(place generated.ChangePut, merged text) generated.ChangePut {
	content := string(merged.content)

	place.Kind = generated.EntryKindFile
	place.File = &generated.FileInput{
		Text: &content, Executable: &merged.executable, Template: &merged.template,
	}

	return place
}

// extendPatch adds the difference to a patch. An operation that a new one replaces is left out.
func extendPatch(
	place generated.ChangePut,
	existing []byte,
	before []byte,
	after []byte,
) (generated.ChangePut, bool) {
	format, err := patch.DetectFormat(place.Path)

	if err != nil {
		return place, false
	}

	difference, err := patch.DerivePatch(format, before, after)

	if err != nil {
		return place, false
	}

	combined := relax(difference)

	if existing != nil {
		former, err := patch.ParsePatch(existing)

		if err != nil {
			return place, false
		}

		kept := slices.DeleteFunc(former.Operations, func(operation patch.Operation) bool {
			return slices.ContainsFunc(combined.Operations, func(other patch.Operation) bool {
				return bytes.Equal(encode(operation.Path), encode(other.Path))
			})
		})

		combined.Operations = append(kept, combined.Operations...)
	}

	encoded := json.RawMessage(encode(combined))

	place.Kind = generated.EntryKindPatch
	place.Patch = &encoded

	return place, true
}

// digestText identifies the content that a change leads to.
func digestText(merged text) string {
	return release.HashContent(merged.content)
}
