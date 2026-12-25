//go:build !windows

package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// foreignFS are the file systems on which the unix modes cannot protect an
// exchange, or stand in the way of another operating system or computer that
// uses it: Windows file systems, network mounts and FUSE.
var foreignFS = map[int64]bool{
	0x7366746e: true, // ntfs3
	0x5346544e: true, // the old ntfs driver
	0x4d44:     true, // vfat
	0x2011bab0: true, // exfat
	0x65735546: true, // fuse, also ntfs-3g and sshfs
	0x6969:     true, // nfs
	0xff534d42: true, // cifs
	0xfe534d42: true, // smb
	0x01021997: true, // 9p
	0x00c36400: true, // ceph
}

// onForeignFS is a variable for tests.
var onForeignFS = func(path string) bool {
	var st syscall.Statfs_t
	return syscall.Statfs(path, &st) == nil && foreignFS[int64(uint32(st.Type))]
}

// sharedMode is the mode of a new entry in dir: open to every user where the
// file system needs it (DESIGN §2) or where dir is open too, because the
// exchange is used by several accounts; else for this user alone.
func sharedMode(dir string) os.FileMode {
	if onForeignFS(dir) {
		return 0o777
	}
	st, err := os.Stat(dir)
	switch {
	case err != nil:
		return 0o700
	case st.Mode().Perm()&0o002 != 0:
		return 0o777
	case st.Mode().Perm()&0o020 != 0:
		return 0o770
	}
	return 0o700
}

// SharePerm gives path, best effort, the permissions of the exchange folder it
// is in (sharedMode); files are executable only when they already were. What
// root writes gets the owner of that folder, who could not use it otherwise.
// Errors are ignored.
func SharePerm(path string) { SharePermIn(path, filepath.Dir(path)) }

// SharePermIn is SharePerm for a file that is about to be moved into dir.
func SharePermIn(path, dir string) {
	st, err := os.Lstat(path)
	if err != nil || st.Mode()&os.ModeSymlink != 0 {
		return
	}
	if os.Geteuid() == 0 && !onForeignFS(dir) {
		if d, err := os.Stat(dir); err == nil {
			if o, ok := d.Sys().(*syscall.Stat_t); ok {
				_ = os.Lchown(path, int(o.Uid), int(o.Gid))
			}
		}
	}
	want := sharedMode(dir)
	if !st.IsDir() && st.Mode().Perm()&0o111 == 0 {
		want &^= 0o111
	}
	if st.Mode().Perm() != want {
		_ = os.Chmod(path, want)
	}
}

// ShareRootPerm gives a folder that becomes an exchange its permissions. Those
// of everything in it follow from them.
func ShareRootPerm(root string) error {
	if onForeignFS(root) {
		_ = os.Chmod(root, 0o777)
		return nil
	}
	return os.Chmod(root, 0o700)
}

// OpenToOthers names the folder, the exchange at root or its bin/, that other
// users of this computer can write to, on a file system where the modes say
// so. "" means none.
func OpenToOthers(root string) string {
	for _, dir := range []string{root, filepath.Join(root, "bin")} {
		st, err := os.Stat(dir)
		switch {
		case err != nil || onForeignFS(dir):
			return ""
		case st.Mode().Perm()&0o022 != 0:
			return dir
		case st.Mode().Perm()&0o011 == 0:
			return "" // nobody else gets into it
		}
	}
	return ""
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

// ReadFile reads a whole file. On Unix this is os.ReadFile; the Windows
// version waits for a file that another process is replacing.
func ReadFile(path string) ([]byte, error) {
	return os.ReadFile(path)
}

// fileBusy is only ever true on Windows.
func fileBusy(error) bool { return false }

func renameReplace(from, to string) error {
	return os.Rename(from, to)
}

// Owner is the user id that path belongs to.
func Owner(path string) (uid uint32, ok bool) {
	st, err := os.Lstat(path)
	if err != nil {
		return 0, false
	}
	s, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return s.Uid, true
}
