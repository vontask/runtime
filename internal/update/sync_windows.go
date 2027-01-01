package update

// syncDirectory does nothing, because NTFS journals the names of files itself and a directory cannot be flushed.
func syncDirectory(string) error {
	return nil
}
