package loop

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/patch"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
)

// text is a source file, whose references have not been replaced.
type text struct {
	content []byte

	digest string

	executable bool

	template bool

	// asset is true for a binary, whose content is not here.
	asset bool
}

// lift returns the same file as a template. Whatever only looks like a reference is escaped.
func (source text) lift() text {
	if !source.template {
		source.content = resolve.Escape(source.content)
		source.template = true
	}

	return source
}

// lower undoes lift. A file with references stays a template.
func (source text) lower() text {
	if !source.template {
		return source
	}

	if content, err := resolve.Substitute(source.content, nil); err == nil {
		source.content = content
		source.template = false
	}

	return source
}

// applyChange returns what the live file would be as source, starting from the released source.
func applyChange(change change, released text) (text, error) {
	// Only credentials changed, which the content does not show.
	if change.Form == generated.LoopFormWithheld {
		return released, nil
	}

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

// mergeContent combines two edits of a base. The conflicts name the keys that both changed, where the result has the
// value of the winner, and an empty name is the whole file. Text without keys is either merged or in conflict as a whole.
func mergeContent(path string, base []byte, left []byte, right []byte, winner patch.Side) ([]byte, []string, error) {
	if format, err := patch.DetectFormat(path); err == nil {
		merged, conflicts, err := patch.SettleDocuments(format, base, left, right, winner)

		return merged, nameConflicts(conflicts), err
	}

	merged, ok := mergeLines(splitLines(base), splitLines(left), splitLines(right))

	switch {
	case ok:
		return merged, nil, nil
	case winner == patch.SideRight:
		return right, []string{""}, nil
	default:
		return left, []string{""}, nil
	}
}

func nameConflicts(conflicts []patch.Conflict) []string {
	names := make([]string, len(conflicts))

	for index, conflict := range conflicts {
		names[index] = conflict.String()
	}

	return names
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

	same, err := patch.EqualDocuments(format, left, right)

	return err == nil && same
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

// hasKeys reports whether semantic patches exist for the format of a file.
func hasKeys(path string) bool {
	_, err := patch.DetectFormat(path)

	return err == nil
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

// layer is what the application itself has for a path, in one environment or in all of them.
type layer struct {
	place generated.ChangePut

	own *configuration.OwnedEntry

	// inherited is the file without the layer's own patch.
	inherited text
}

// describe returns the place of the layer's entry. Whoever limited or fixed the entry meant it for its new content as
// well.
func (layer layer) describe() generated.ChangePut {
	place, own := layer.place, layer.own

	if own == nil {
		return place
	}

	place.Mandatory = &own.Mandatory

	if len(own.Include) > 0 {
		place.Include = &own.Include
	}

	if len(own.Exclude) > 0 {
		place.Exclude = &own.Exclude
	}

	return place
}

// amend returns the entry that turns the present file into the wanted one, or nil when the layer needs none. In a format
// with semantic patches, a file replaces what it inherits only if it already did so, or if whole is true.
func (layer layer) amend(present text, wanted text, whole bool) (*generated.ChangePut, error) {
	place, own := layer.describe(), layer.own

	if own != nil && own.Kind == generated.EntryKindFile {
		former := text{content: own.Content, template: own.Template}

		if wanted.template {
			former = former.lift()
		}

		content, conflicts, err := mergeContent(
			place.Path, present.content, former.content, wanted.content, patch.SideLeft,
		)

		if err == nil && len(conflicts) > 0 {
			err = &patch.Error{Code: patch.CodeConflict, Path: conflicts[0], Reason: "another entry in the configuration decides this value"}
		}

		return fileEntry(place, text{
			content: content, executable: wanted.executable, template: own.Template || wanted.template,
		}), err
	}

	if whole || !hasKeys(place.Path) {
		return fileEntry(place, wanted), nil
	}

	format, err := patch.DetectFormat(place.Path)

	if err != nil {
		return nil, err
	}

	if wanted.executable != present.executable || wanted.template != present.template {
		return nil, &patch.Error{Code: patch.CodeDocument, Reason: "an override cannot change the properties of a file"}
	}

	var existing patch.Patch

	inherited := layer.inherited
	converts := wanted.template && !inherited.template

	if converts {
		inherited = inherited.lift()
		place.Template = &converts
	}

	if own != nil && own.Kind == generated.EntryKindPatch {
		operations := own.Patch

		// The syntax of JSON has nothing that looks like a reference, so this changes only names and values.
		if converts && !own.Template {
			operations = resolve.Escape(operations)
		}

		existing, err = patch.ParsePatch(operations)

		if err != nil {
			return nil, err
		}
	}

	amended, err := patch.AmendPatch(format, inherited.content, existing, present.content, wanted.content)

	if err != nil {
		return nil, err
	}

	place.Kind = generated.EntryKindPatch

	if len(amended.Operations) == 0 {
		if own == nil {
			return nil, nil
		}

		place.Mandatory, place.Include, place.Exclude, place.Template = nil, nil, nil, nil
		place.Delete = new(true)

		return &place, nil
	}

	encoded := json.RawMessage(encode(amended))
	place.Patch = &encoded

	return &place, nil
}

func fileEntry(place generated.ChangePut, wanted text) *generated.ChangePut {
	content := string(wanted.content)

	place.Kind = generated.EntryKindFile
	place.File = &generated.FileInput{
		Text: &content, Executable: &wanted.executable, Template: &wanted.template,
	}

	return &place
}

// digestText identifies the content that a change leads to.
func digestText(merged text) string {
	return release.HashContent(merged.content)
}
