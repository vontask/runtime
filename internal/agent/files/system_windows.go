package files

import (
	"io/fs"
	"os"
	"path"

	"golang.org/x/sys/windows"
)

const unblocked = 0

func linked(file *os.File, _ fs.FileInfo) bool {
	var info windows.ByHandleFileInformation

	return windows.GetFileInformationByHandle(windows.Handle(file.Fd()), &info) != nil || info.NumberOfLinks != 1
}

func inherit(*os.Root, string, fs.FileInfo) error {
	return nil
}

// rename uses paths, because Windows has no rename between two open folders here. Both folders stay open meanwhile, which
// keeps them from being replaced.
func rename(root *os.Root, source folder, name string, destination folder, target string) error {
	return root.Rename(path.Join(source.path, name), path.Join(destination.path, target))
}

// applyMode changes the mode through the root, because Windows refuses to change the attributes through a read-only
// handle. The caller has already checked that the path still names the opened file.
func applyMode(parent *os.Root, name string, _ *os.File, mode fs.FileMode) error {
	return parent.Chmod(name, mode)
}

func freeSpace(directory string) (int64, error) {
	name, err := windows.UTF16PtrFromString(directory)

	if err != nil {
		return 0, err
	}

	var available uint64

	if err := windows.GetDiskFreeSpaceEx(name, &available, nil, nil); err != nil {
		return 0, err
	}

	return int64(available), nil
}

// identity has nothing to add, because Windows tells it only for an open file. Its size and time still count.
func identity(fs.FileInfo) string {
	return ""
}
