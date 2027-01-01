package protocol

// KindImport copies data that already lies on the agent's machine into a stopped instance, one pass at a time.
const KindImport Kind = "import"

// CapabilityImport means that the machine's administrator has named directories to import from.
const CapabilityImport Capability = "data_import"

// Pass is what one operation does for an import.
type Pass string

const (
	// PassCopy copies what is missing beside the instance's data, while the source may still be in use.
	PassCopy Pass = "copy"

	// PassFinal carries the last changes, verifies everything, and puts the copy in place.
	PassFinal Pass = "final"

	// PassDiscard deletes the copy and leaves the instance's own data as it is.
	PassDiscard Pass = "discard"
)

// Import is present only for KindImport.
type Import struct {
	ID string `json:"id"`

	Pass Pass `json:"pass"`

	// Path is the absolute directory on the machine. The agent accepts it only beneath a directory of its own settings.
	Path string `json:"path"`

	// Volume is the volume that receives the data. Empty means the live files.
	Volume string `json:"volume,omitempty"`

	// Exclude lists patterns of paths, relative to Path, that stay behind.
	Exclude []string `json:"exclude,omitempty"`

	// Owner is the numeric user and group that the copy belongs to. Empty follows the user of the application.
	Owner string `json:"owner,omitempty"`

	// Replace allows the copy to take the place of data that the instance already has.
	Replace bool `json:"replace,omitempty"`
}

// Imported describes the result of one pass.
type Imported struct {
	Entries int64 `json:"entries"`

	Bytes int64 `json:"bytes"`

	// Copied counts only the bytes that this pass had to copy.
	Copied int64 `json:"copied"`

	// Unsettled counts what changed during a pass over a source in use. A final pass never leaves any.
	Unsettled int64 `json:"unsettled,omitempty"`

	// ListDigest identifies the verified tree. Only a final pass has one.
	ListDigest string `json:"listDigest,omitempty"`
}
