package mcp

import (
	"context"
	"encoding/json"

	"github.com/vontask/runtime/internal/client"
)

const (
	linesDefault = 100
	linesCeiling = itemLimit
)

type consoleInput struct {
	Instance  string `json:"instance" jsonschema:"instance ID from find"`
	Workspace string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	Search    string `json:"search,omitempty" jsonschema:"only lines with this text, regardless of letter case"`
	Before    int64  `json:"before,omitempty" jsonschema:"only lines before this position, to read further back"`
	Limit     int    `json:"limit,omitempty" jsonschema:"most lines, default 100, at most 200"`
}

type folderInput struct {
	Instance  string `json:"instance" jsonschema:"instance ID from find"`
	Workspace string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	Path      string `json:"path,omitempty" jsonschema:"folder to list (default the live directory)"`
	Offset    int    `json:"offset,omitempty" jsonschema:"entries to skip"`
}

// seekInput names its options as the API does.
type seekInput struct {
	Instance      string `json:"instance" jsonschema:"instance ID from find"`
	Workspace     string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	Path          string `json:"path,omitempty" jsonschema:"folder to search (default the live directory)"`
	Volume        string `json:"volume,omitempty" jsonschema:"search this volume instead of the live directory"`
	Name          string `json:"name,omitempty" jsonschema:"only entries whose name contains this text"`
	Content       string `json:"content,omitempty" jsonschema:"only files with a line that contains this text"`
	Kind          string `json:"kind,omitempty" jsonschema:"file or folder"`
	NameRegex     bool   `json:"nameRegex,omitempty" jsonschema:"read name as a regular expression in RE2 syntax"`
	ContentRegex  bool   `json:"contentRegex,omitempty" jsonschema:"read content as a regular expression for one line"`
	CaseSensitive bool   `json:"caseSensitive,omitempty" jsonschema:"tell capital from small letters"`
	Limit         int    `json:"limit,omitempty" jsonschema:"most matches, usually 50 by default"`
	Entries       int64  `json:"entries,omitempty" jsonschema:"most files and folders to examine"`
	FileBytes     int64  `json:"fileBytes,omitempty" jsonschema:"most bytes to read of each file"`
	TotalBytes    int64  `json:"totalBytes,omitempty" jsonschema:"most bytes to read altogether"`
	FileMatches   int64  `json:"fileMatches,omitempty" jsonschema:"most lines for each file"`
	Seconds       int64  `json:"seconds,omitempty" jsonschema:"longest time to search"`
}

type fileInput struct {
	Instance  string `json:"instance" jsonschema:"instance ID from find"`
	Path      string `json:"path" jsonschema:"text file below the live directory"`
	Workspace string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	Offset    int    `json:"offset,omitempty" jsonschema:"bytes to skip"`
}

type discoveryInput struct {
	Reference string `json:"id" jsonschema:"ID of a discovered_file from find"`
	Workspace string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	Offset    int    `json:"offset,omitempty" jsonschema:"bytes to skip"`
}

func (link *bridge) sessions() {
	register(link, "read_console",
		"Read or search an instance's recent console output, oldest first. It is audited, and the output may "+
			"contain secrets that the application printed; do not repeat them.",
		reads, nil, bounded(link, link.console))

	register(link, "list_files",
		"List a folder in an instance's live directory. It marks files that the active release owns as managed.",
		reads, nil, bounded(link, link.folder))

	register(link, "search_files",
		"Search files and folders of an instance by name, content, or kind. The call is audited. Files that may "+
			"contain secrets are never searched for content. limitedBy names every limit that made the result incomplete.",
		reads, nil, bounded(link, link.seek))

	register(link, "read_file",
		"Read a text file of at most 1 MiB in an instance's live directory. The call is audited. Files into which "+
			"Runtime substituted variables are refused, because they may contain secrets.",
		reads, nil, bounded(link, link.file))

	register(link, "read_discovered_file",
		"Read the collected text of a file that no release owns. The call is audited. References and "+
			"findings stand in for recognised credentials, but others may remain; do not repeat them.",
		reads, nil, bounded(link, link.discovery))
}

func (link *bridge) discovery(ctx context.Context, input discoveryInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	space, found, err := link.target(ctx, input.Workspace, "discovered file", input.Reference)

	if err != nil {
		return result, err
	}

	file, err := fetch[client.DiscoveredContent](link.api.GetDiscoveredContent(ctx, space, found))

	if err != nil {
		return result, err
	}

	text, next := window([]byte(file.Content), input.Offset)

	result.Record = map[string]any{"digest": file.Digest, "expiresAt": file.ExpiresAt, "content": text}

	if len(file.Findings) > 0 {
		result.Record["findings"] = file.Findings
	}

	if next > 0 {
		result.Record["nextOffset"] = next
		result.Next = "Call again with offset set to nextOffset for the rest of the file."
	}

	return result, nil
}

func (link *bridge) console(ctx context.Context, input consoleInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	space, found, err := link.target(ctx, input.Workspace, "instance", input.Instance)

	if err != nil {
		return result, err
	}

	limit := linesDefault

	if input.Limit > 0 {
		limit = min(input.Limit, linesCeiling)
	}

	params := &client.ReadConsoleParams{Limit: &limit}

	if input.Search != "" {
		params.Search = &input.Search
	}

	if input.Before > 0 {
		params.Before = &input.Before
	}

	output, err := record(link.api.ReadConsole(ctx, space, found, params))

	if err != nil {
		return result, err
	}

	lines, _ := output["lines"].([]any)
	start, size := len(lines), 0

	// The newest lines matter most, so those that do not fit are left out from the start.
	for start > 0 {
		line, _ := lines[start-1].(map[string]any)
		text, _ := line["text"].(string)

		size += len(text)

		if size > contentLimit && start < len(lines) {
			output["earlier"] = true

			break
		}

		start--
	}

	output["lines"] = lines[start:]

	if output["earlier"] == true {
		result.Next = "Call again with before set to the position of the first line to read further back."
	}

	result.Record = output

	return result, nil
}

func (link *bridge) folder(ctx context.Context, input folderInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	space, found, err := link.target(ctx, input.Workspace, "instance", input.Instance)

	if err != nil {
		return result, err
	}

	params := &client.ListFilesParams{}

	if input.Path != "" {
		params.Path = &input.Path
	}

	folder, err := fetch[map[string]any](link.api.ListFiles(ctx, space, found, params))

	if err != nil {
		return result, err
	}

	entries, _ := folder["entries"].([]any)

	start := min(max(input.Offset, 0), len(entries))
	end := min(start+itemLimit, len(entries))

	folder["entries"] = entries[start:end]
	folder["entriesTotal"] = len(entries)

	if end < len(entries) {
		folder["nextOffset"] = end
		result.Next = "Call again with offset set to nextOffset for the remaining entries."
	}

	result.Record = folder

	return result, nil
}

func (link *bridge) seek(ctx context.Context, input seekInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	space, found, err := link.target(ctx, input.Workspace, "instance", input.Instance)

	if err != nil {
		return result, err
	}

	params := &client.SearchFilesParams{
		Path: given(input.Path), Volume: given(input.Volume), Name: given(input.Name), Content: given(input.Content),
		Kind: given(client.SearchFilesParamsKind(input.Kind)), NameRegex: given(input.NameRegex),
		ContentRegex: given(input.ContentRegex), CaseSensitive: given(input.CaseSensitive), Limit: given(input.Limit),
		Entries: given(input.Entries), FileBytes: given(input.FileBytes), TotalBytes: given(input.TotalBytes),
		FileMatches: given(input.FileMatches), Seconds: given(input.Seconds),
	}

	// The token may be allowed to reveal secrets, but an assistant never needs them.
	if input.Content != "" {
		params.Rendered = new(bool)
	}

	output, err := fetch[client.FileSearchResult](link.api.SearchFiles(ctx, space, found, params))

	if err != nil {
		return result, err
	}

	total, size := len(output.Matches), 0

	for index, match := range output.Matches {
		size += len(match.Path) + 200

		if match.Lines != nil {
			for _, line := range *match.Lines {
				size += len(line.Text)
			}
		}

		if size > contentLimit && index > 0 {
			output.Matches = output.Matches[:index]
			result.Next = "Not every match is shown. Narrow the search to see the others."

			break
		}
	}

	content, err := json.Marshal(output)

	if err == nil {
		err = json.Unmarshal(content, &result.Record)
	}

	result.Record["matchesTotal"] = total

	if len(output.LimitedBy) > 0 && result.Next == "" {
		result.Next = "The search is incomplete. Narrow it, or raise the limits in limitedBy up to the installation's maximum."
	}

	return result, err
}

// given leaves out what has no value.
func given[Value comparable](value Value) *Value {
	var empty Value

	if value == empty {
		return nil
	}

	return &value
}

func (link *bridge) file(ctx context.Context, input fileInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	space, found, err := link.target(ctx, input.Workspace, "instance", input.Instance)

	if err != nil {
		return result, err
	}

	content, err := receive(link.api.ReadFile(ctx, space, found, &client.ReadFileParams{Path: input.Path}))

	if err != nil {
		return result, err
	}

	var file client.FileText

	if err := json.Unmarshal(content, &file); err != nil {
		return result, err
	}

	// The API allows this to people who may reveal secrets. An assistant's context is not a place for them.
	if file.Entry.Rendered {
		return result, &refusal{
			Code:    "secret_protected",
			Message: "Runtime substituted variables into this file, so it may contain secrets.",
			Next:    "Use read_configuration to see the file without its values.",
		}
	}

	result.Record = map[string]any{
		"path": file.Path, "digest": file.Digest, "size": file.Entry.Size, "managed": file.Entry.Managed,
		"drifted": file.Entry.Drifted, "modifiedAt": file.Entry.ModifiedAt,
	}

	text, next := window([]byte(file.Content), input.Offset)

	result.Record["content"] = text

	if next > 0 {
		result.Record["nextOffset"] = next
		result.Next = "Call again with offset set to nextOffset for the rest of the file."
	}

	return result, nil
}
