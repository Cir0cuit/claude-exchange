//go:build !windows

package core

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// SharePerm gives path, best effort, the share permissions of DESIGN §2:
// directories 0777, files 0666 (0777 when already executable), so another
// uid or OS can manage it on the ntfs3 mount. Errors are ignored.
func SharePerm(path string) {
	st, err := os.Lstat(path)
	if err != nil || st.Mode()&os.ModeSymlink != 0 {
		return
	}
	want := os.FileMode(0o666)
	if st.IsDir() || st.Mode().Perm()&0o111 != 0 {
		want = 0o777
	}
	if st.Mode().Perm() != want {
		_ = os.Chmod(path, want)
	}
}

// IsNoSpace reports whether err means that the file system is full.
func IsNoSpace(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}

// DiskFree returns the bytes available to this user on the file system
// holding path.
func DiskFree(path string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, fmt.Errorf("cannot read the free space of %s: %w", path, err)
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}

// OpenShared opens path for reading. On Unix this is os.Open; the Windows
// version also lets other programs rename or delete the file meanwhile.
func OpenShared(path string) (*os.File, error) {
	return os.Open(path)
}

func renameReplace(from, to string) error {
	return os.Rename(from, to)
}
