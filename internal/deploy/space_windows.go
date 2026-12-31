package deploy

import (
	"syscall"
	"unsafe"
)

var getSpace = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW")

func freeSpace(directory string) (int64, error) {
	name, err := syscall.UTF16PtrFromString(directory)

	if err != nil {
		return 0, err
	}

	var available int64

	result, _, err := getSpace.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&available)), 0, 0)

	if result == 0 {
		return 0, err
	}

	return available, nil
}
