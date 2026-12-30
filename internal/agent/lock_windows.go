package agent

import (
	"os"
	"syscall"
)

// lockFile opens the file without sharing, so a second process fails until this handle closes.
func lockFile(path string) (*os.File, error) {
	name, err := syscall.UTF16PtrFromString(path)

	if err != nil {
		return nil, err
	}

	const access = syscall.GENERIC_READ | syscall.GENERIC_WRITE

	handle, err := syscall.CreateFile(name, access, 0, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)

	if err != nil {
		return nil, err
	}

	return os.NewFile(uintptr(handle), path), nil
}
