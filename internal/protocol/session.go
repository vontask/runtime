package protocol

import (
	"time"

	"github.com/vontask/runtime/internal/protection"
)

const (
	// PathSessions is where an agent opens its session channel.
	PathSessions = "/agent/v1/sessions"

	// CapabilityOutput reads what an application writes to its console.
	CapabilityOutput Capability = "output"

	// ActionFile reports files that a person changed through a session.
	ActionFile = "instance.file_changed"
)

// Access is the one kind of access that a session has.
type Access string

const (
	AccessConsoleRead Access = "console.read"

	AccessConsoleWrite Access = "console.write"

	AccessFileRead Access = "file.read"

	AccessFileWrite Access = "file.write"

	// AccessFileJob hands over one change that outlives the session.
	AccessFileJob Access = "file.job"

	// AccessFileJobs follows all file jobs of an agent, so it names no instance.
	AccessFileJobs Access = "file.jobs"
)

// Session opens a stream. The agent refuses whatever lies outside it.
type Session struct {
	ID string `json:"id"`

	// AgentID keeps a session from reaching another agent through a mistaken route.
	AgentID string `json:"agentId"`

	InstanceID string `json:"instanceId"`

	// Placement is the generation that the control plane believes the agent holds.
	Placement int64 `json:"placement"`

	Access Access `json:"access"`

	ExpiresAt time.Time `json:"expiresAt"`

	// Reveal allows access to rendered files, which may hold secrets.
	Reveal bool `json:"reveal,omitempty"`

	// Managed allows changes to files that the active release owns.
	Managed bool `json:"managed,omitempty"`

	// Protected holds the rules that bind the caller. The server enforces them as well, and the agent repeats the check
	// where the names in folders and archives are known.
	Protected []protection.Rule `json:"protected,omitempty"`

	Console *ConsoleRequest `json:"console,omitempty"`

	File *FileRequest `json:"file,omitempty"`

	// Until is when an unfinished job ends. ExpiresAt is only the first period in which it may change the instance, and
	// every JobOrder extends that.
	Until time.Time `json:"until,omitzero"`

	Jobs []JobOrder `json:"jobs,omitempty"`
}

// ConsoleRequest asks for output, or carries one command when the session may write.
type ConsoleRequest struct {
	// After is the position to continue from. Without one, the last Tail lines come first.
	After *int64 `json:"after,omitempty"`

	// Before ends a search of history at this position.
	Before *int64 `json:"before,omitempty"`

	Tail int `json:"tail,omitempty"`

	// Search selects lines that contain the text, regardless of letter case.
	Search string `json:"search,omitempty"`

	// Follow keeps the stream open for new output.
	Follow bool `json:"follow,omitempty"`

	Command string `json:"command,omitempty"`
}

// Line is one line of output. Position increases by an arbitrary amount from one line to the next.
type Line struct {
	Position int64 `json:"position"`

	At time.Time `json:"at"`

	// Stream is stdout or stderr.
	Stream string `json:"stream"`

	Text string `json:"text"`

	// Dropped counts lines that were not recorded here, usually because the application wrote too quickly. Text is then
	// empty.
	Dropped int64 `json:"dropped,omitempty"`
}

// Output is one message of a console stream.
type Output struct {
	Lines []Line `json:"lines"`

	// Next is the position to continue from.
	Next int64 `json:"next"`

	// Lost is true when output directly before these lines may be missing, because it was deleted before it was read.
	Lost bool `json:"lost,omitempty"`

	// Earlier is true when a search stopped before the oldest line.
	Earlier bool `json:"earlier,omitempty"`
}

// FileAction names what a file session does.
type FileAction string

const (
	FileList FileAction = "list"

	FileRead FileAction = "read"

	FileWrite FileAction = "write"

	FileFolder FileAction = "folder"

	FileMove FileAction = "move"

	FileDelete FileAction = "delete"

	FileCompress FileAction = "compress"

	FileExtract FileAction = "extract"

	FileCopy FileAction = "copy"

	FileMode FileAction = "mode"

	FileSearch FileAction = "search"

	FileFetch FileAction = "fetch"
)

// FileRequest is one action below an instance's live directory or one of its volumes. An empty path is that directory.
type FileRequest struct {
	Action FileAction `json:"action"`

	// Volume selects a volume instead of the live directory.
	Volume string `json:"volume,omitempty"`

	Path string `json:"path"`

	// Paths names several files or folders to delete or compress.
	Paths []string `json:"paths,omitempty"`

	// Target is the destination of a move, an archive, or its contents.
	Target string `json:"target,omitempty"`

	// Digest is the SHA-256 digest the new content must have.
	Digest string `json:"digest,omitempty"`

	// Expected is the digest that the file must still have. Absent means that any content may be replaced.
	Expected *string `json:"expected,omitempty"`

	// Replace allows an existing file to be replaced.
	Replace bool `json:"replace,omitempty"`

	// Limit refuses larger content.
	Limit int64 `json:"limit,omitempty"`

	// Entries refuses archives with more files and folders.
	Entries int `json:"entries,omitempty"`

	// Mode is the permission bits that a mode change sets, from 000 to 777.
	Mode *int `json:"mode,omitempty"`

	// Filter narrows what a search returns.
	Filter *FileFilter `json:"filter,omitempty"`

	// URL is the public HTTP or HTTPS address that a fetch reads.
	URL string `json:"url,omitempty"`
}

// FileFilter says which entries a search returns. A filter with no conditions would match everything.
type FileFilter struct {
	// Name accepts entries whose name contains it, or matches it when NameRegex is set.
	Name string `json:"name,omitempty"`

	// Content accepts regular files with a line that contains it, or matches it when ContentRegex is set.
	Content string `json:"content,omitempty"`

	// Kind accepts files or folders.
	Kind string `json:"kind,omitempty"`

	MinSize *int64 `json:"minSize,omitempty"`

	MaxSize *int64 `json:"maxSize,omitempty"`

	ModifiedAfter *time.Time `json:"modifiedAfter,omitempty"`

	ModifiedBefore *time.Time `json:"modifiedBefore,omitempty"`

	Managed *bool `json:"managed,omitempty"`

	Rendered *bool `json:"rendered,omitempty"`

	Drifted *bool `json:"drifted,omitempty"`

	// Limit is the most matches that one search returns. Zero means 50. Limits replaces it for agents with
	// CapabilitySearch.
	Limit int `json:"limit,omitempty"`

	NameRegex bool `json:"nameRegex,omitempty"`

	ContentRegex bool `json:"contentRegex,omitempty"`

	// CaseSensitive concerns both texts. Otherwise letter case makes no difference.
	CaseSensitive bool `json:"caseSensitive,omitempty"`

	// Limits are what the server allows. The agent applies its own ceiling as well.
	Limits *SearchLimits `json:"limits,omitempty"`
}

// SearchLimits bounds one search of files. Zero leaves a limit to whoever receives it.
type SearchLimits struct {
	// Entries counts the files and folders that the search examines.
	Entries int64 `json:"entries,omitempty"`

	// FileBytes is read from the beginning of each file, and TotalBytes from all of them together.
	FileBytes int64 `json:"fileBytes,omitempty"`

	TotalBytes int64 `json:"totalBytes,omitempty"`

	Results int64 `json:"results,omitempty"`

	// FileMatches counts the lines that one file returns.
	FileMatches int64 `json:"fileMatches,omitempty"`

	Seconds int64 `json:"seconds,omitempty"`
}

// SearchReport says how thorough a search was.
type SearchReport struct {
	// Limits are those that the agent applied.
	Limits SearchLimits `json:"limits"`

	// LimitedBy names every limit that kept the search from examining or returning everything.
	LimitedBy []string `json:"limitedBy,omitempty"`

	// Bytes counts the content that was read, and Partial the files of which only the beginning was.
	Bytes int64 `json:"bytes"`

	Partial int `json:"partial,omitempty"`

	Skips SearchSkips `json:"skips"`
}

// SearchSkips counts what a search left out, by reason. No count depends on whether the content would have matched.
type SearchSkips struct {
	// Protected entries are covered by a rule.
	Protected int `json:"protected,omitempty"`

	// Secret files may contain values that the caller must not see, so their content was not searched.
	Secret int `json:"secret,omitempty"`

	Link int `json:"link,omitempty"`

	Special int `json:"special,omitempty"`

	Unreadable int `json:"unreadable,omitempty"`
}

// Total adds all reasons up.
func (skips SearchSkips) Total() int {
	return skips.Protected + skips.Secret + skips.Link + skips.Special + skips.Unreadable
}

// FileMatch is one entry that a search found, with the lines that matched its content filter.
type FileMatch struct {
	Path string `json:"path"`

	Entry FileEntry `json:"entry"`

	Lines []FileLine `json:"lines,omitempty"`

	// More is true when further lines match.
	More bool `json:"more,omitempty"`
}

// FileLine is one line of a file that contains the searched text.
type FileLine struct {
	Number int `json:"number"`

	Text string `json:"text"`
}

// FileEntry describes one file or folder.
type FileEntry struct {
	Name string `json:"name"`

	// Kind is file, folder, link, or other.
	Kind string `json:"kind"`

	Size int64 `json:"size"`

	ModifiedAt time.Time `json:"modifiedAt"`

	Executable bool `json:"executable,omitempty"`

	// Mode holds the permission bits, from 000 to 777.
	Mode int `json:"mode"`

	// Managed is true for a file of the active release, and for a folder that contains one.
	Managed bool `json:"managed,omitempty"`

	Drifted bool `json:"drifted,omitempty"`

	// Rendered is true when secrets may have been written into the file, or into one inside the folder.
	Rendered bool `json:"rendered,omitempty"`
}

// FileReply is the first message an agent returns. The content of a file follows it.
type FileReply struct {
	Entry *FileEntry `json:"entry,omitempty"`

	Entries []FileEntry `json:"entries,omitempty"`

	// Truncated is true when a folder has more entries than one reply holds.
	Truncated bool `json:"truncated,omitempty"`

	Digest string `json:"digest,omitempty"`

	// Changed counts the files that a change wrote or deleted.
	Changed int `json:"changed,omitempty"`

	// Skipped counts links, special files, and files with secrets that an archive leaves out, or whose content a
	// search did not examine.
	Skipped int `json:"skipped,omitempty"`

	// Search describes a search. Agents without CapabilitySearch leave it out.
	Search *SearchReport `json:"search,omitempty"`

	// Matches are the entries that a search found.
	Matches []FileMatch `json:"matches,omitempty"`

	// Scanned counts the entries that a search examined.
	Scanned int `json:"scanned,omitempty"`
}
