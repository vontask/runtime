package protocol

import "time"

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

	Protected Protection `json:"protected,omitempty"`

	// Managed allows changes to files that the active release owns.
	Managed bool `json:"managed,omitempty"`

	Console *ConsoleRequest `json:"console,omitempty"`

	File *FileRequest `json:"file,omitempty"`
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

	// Dropped counts lines that were not recorded here because the application wrote too quickly. Text is then empty.
	Dropped int64 `json:"dropped,omitempty"`
}

// Output is one message of a console stream.
type Output struct {
	Lines []Line `json:"lines"`

	// Next is the position to continue from.
	Next int64 `json:"next"`

	// Lost is true when output before these lines had already been deleted.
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
}

// FileEntry describes one file or folder.
type FileEntry struct {
	Name string `json:"name"`

	// Kind is file, folder, link, or other.
	Kind string `json:"kind"`

	Size int64 `json:"size"`

	ModifiedAt time.Time `json:"modifiedAt"`

	Executable bool `json:"executable,omitempty"`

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

	// Skipped counts links, special files, and files with secrets that an archive leaves out.
	Skipped int `json:"skipped,omitempty"`
}
