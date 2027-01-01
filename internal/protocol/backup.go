package protocol

// Restore describes what a restore operation puts in place of an instance's data. It is carried by Operation.Restore
// only when Kind is KindRestore.
type Restore struct {
	RestoreID string `json:"restoreId"`

	BackupID string `json:"backupId,omitempty"`

	ArchiveTransferID string `json:"archiveTransferId,omitempty"`

	ArchiveDigest string `json:"archiveDigest,omitempty"`

	ArchiveSize int64 `json:"archiveSize,omitempty"`

	ManifestTransferID string `json:"manifestTransferId,omitempty"`

	ManifestDigest string `json:"manifestDigest,omitempty"`

	ManifestSize int64 `json:"manifestSize,omitempty"`

	// Volumes lists the selected volumes of the backup. Empty means every volume named by the list.
	Volumes []string `json:"volumes,omitempty"`

	// Accept deletes what an earlier restore and its undo put aside, instead of restoring anything.
	Accept bool `json:"accept,omitempty"`

	// Undo exchanges the current data for what an earlier restore replaced.
	Undo bool `json:"undo,omitempty"`
}
