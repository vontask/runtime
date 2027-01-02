package mcp

import (
	"context"
	"unicode/utf8"

	"github.com/vontask/runtime/internal/client"
)

const contentLimit = 32 << 10

type readInput struct {
	Application string `json:"application" jsonschema:"application path or ID"`
	Environment string `json:"environment" jsonschema:"environment slug or ID"`

	Workspace string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	Path      string `json:"path,omitempty" jsonschema:"one file, to read its content and origin"`
	Draft     string `json:"draft,omitempty" jsonschema:"draft ID, to see the result of its changes"`
	Revision  int64  `json:"revision,omitempty" jsonschema:"revision number, default latest"`
	Offset    int    `json:"offset,omitempty" jsonschema:"number of files and variables to skip, or bytes of one file"`
	Limit     int    `json:"limit,omitempty" jsonschema:"files and variables per call, default 25"`
}

func (link *bridge) configuration() {
	register(link, "read_configuration",
		"Show an application's configuration in one environment as it results after inheritance, with where each value is inherited from or set in. "+
			"Name a path to read one file. Secret values are never included.",
		reads, nil, bounded(link, link.read))
}

func (link *bridge) read(ctx context.Context, input readInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	space, err := link.workspace(ctx, input.Workspace)

	if err != nil {
		return result, err
	}

	scope, stage, err := link.pair(ctx, space, input.Application, input.Environment)

	if err != nil {
		return result, err
	}

	params := &client.GetEffectiveParams{EnvironmentID: stage}

	if input.Revision > 0 {
		params.Revision = &input.Revision
	}

	if input.Draft != "" {
		draft, err := identifier("draft", input.Draft)

		if err != nil {
			return result, err
		}

		params.DraftID = &draft
	}

	found, err := fetch[map[string]any](link.api.GetEffective(ctx, space, scope, params))

	if err != nil {
		return result, err
	}

	offset := max(input.Offset, 0)

	if input.Path == "" {
		for _, name := range []string{"files", "variables"} {
			items, _ := found[name].([]any)

			start := min(offset, len(items))
			end := min(start+pageSize(input.Limit), len(items))

			found[name] = items[start:end]
			found[name+"Total"] = len(items)

			if end < len(items) {
				result.Next = "Call again with a higher offset for the remaining files and variables."
			}
		}

		clip(found)

		result.Record = found

		return result, nil
	}

	files, _ := found["files"].([]any)

	for _, item := range files {
		file, _ := item.(map[string]any)

		if file["path"] == input.Path {
			result.Record = file
		}
	}

	content, err := receive(link.api.ReadEffective(ctx, space, scope, &client.ReadEffectiveParams{
		EnvironmentID: stage, Path: input.Path, Revision: params.Revision, DraftID: params.DraftID,
	}))

	if err != nil {
		return result, err
	}

	if !utf8.Valid(content) {
		result.Record["binary"] = true

		return result, nil
	}

	text, next := window(content, offset)

	result.Record["content"] = text

	if next > 0 {
		result.Record["nextOffset"] = next
		result.Next = "Call again with offset set to nextOffset for the rest of the file."
	}

	return result, nil
}

// window returns the part of a text that starts at offset, and the offset of the next part or zero after the last.
func window(content []byte, offset int) (string, int) {
	start := min(max(offset, 0), len(content))
	end := min(start+contentLimit, len(content))

	for start < end && !utf8.RuneStart(content[start]) {
		start++
	}

	for end < len(content) && !utf8.RuneStart(content[end]) {
		end--
	}

	if end == len(content) {
		return string(content[start:end]), 0
	}

	return string(content[start:end]), end
}
