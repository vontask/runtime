//go:build unix

package tree

import (
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// Owner returns the user and group of an entry as "user:group".
func Owner(info fs.FileInfo) string {
	status, able := info.Sys().(*syscall.Stat_t)

	if !able {
		return ""
	}

	return fmt.Sprintf("%d:%d", status.Uid, status.Gid)
}

// Assign gives an entry an owner and never follows a link. Only root can, so any other agent keeps its own entries.
// Assign before setting a mode, because a change of owner may clear part of it.
func Assign(name string, owner string) error {
	if owner == "" || os.Geteuid() != 0 {
		return nil
	}

	user, group, err := parseOwner(owner)

	if err != nil {
		return err
	}

	return os.Lchown(name, user, group)
}

// owned reports whether an entry has the owner that Assign should have given it.
func owned(info fs.FileInfo, owner string) bool {
	return owner == "" || os.Geteuid() != 0 || Owner(info) == owner
}

// parseOwner reads the user and the group that Owner wrote.
func parseOwner(text string) (int, int, error) {
	left, right, found := strings.Cut(text, ":")

	if !found {
		return 0, 0, fmt.Errorf("%w: bad owner", ErrInvalid)
	}

	user, err := strconv.ParseUint(left, 10, 31)

	if err != nil {
		return 0, 0, fmt.Errorf("%w: bad owner", ErrInvalid)
	}

	group, err := strconv.ParseUint(right, 10, 31)

	if err != nil {
		return 0, 0, fmt.Errorf("%w: bad owner", ErrInvalid)
	}

	return int(user), int(group), nil
}
