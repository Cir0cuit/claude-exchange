//go:build windows

package core

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"
)

// SharePerm only clears the read-only attribute on Windows: NTFS ACLs, not
// unix modes, govern access, but a read-only file cannot be replaced by the
// next update.
func SharePerm(path string) {
	st, err := os.Lstat(path)
	if err != nil || st.Mode()&os.ModeSymlink != 0 || st.Mode().Perm()&0o200 != 0 {
		return
	}
	_ = os.Chmod(path, st.Mode().Perm()|0o200)
}

// SharePermIn is SharePerm for a file that is about to be moved into another
// folder.
func SharePermIn(path, _ string) { SharePerm(path) }

// ShareRootPerm gives a folder that becomes an exchange its permissions.
func ShareRootPerm(string) error { return nil }

// OpenToOthers names a folder of the exchange that other users can write to.
// Unix modes say nothing about that on Windows.
func OpenToOthers(string) string { return "" }

// OpenShared opens path for reading with FILE_SHARE_DELETE added to Go's
// usual sharing mode, so that Claude Code can still rename a new version
// over a file claude-exchange is reading (.claude.json, settings.json).
func OpenShared(path string) (*os.File, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL|syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}

const (
	errSharingViolation syscall.Errno = 32
	errLockViolation    syscall.Errno = 33
	renameRetryFor                    = 500 * time.Millisecond
	// A file that is being replaced can also say "access denied" for a
	// moment. So does one without permission, which no waiting helps.
	deniedRetryFor = 30 * time.Millisecond
)

// ReadFile reads a whole file like os.ReadFile, and waits for a short while
// when another process is replacing it: Windows refuses to open it then. It
// does not keep others from replacing the file meanwhile.
func ReadFile(path string) ([]byte, error) {
	start := time.Now()
	gone := false
	for {
		data, err := readOnce(path)
		waited := time.Since(start)
		switch {
		// On FAT and some network shares a file is gone for a moment while
		// it is replaced: look twice before it counts as missing.
		case errors.Is(err, fs.ErrNotExist) && !gone:
			gone = true
		case (errors.Is(err, errSharingViolation) || errors.Is(err, errLockViolation)) && waited < renameRetryFor:
		case errors.Is(err, syscall.ERROR_ACCESS_DENIED) && waited < deniedRetryFor:
		default:
			return data, err
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// readOnce is a variable so that tests can play a file that is in use.
var readOnce = func(path string) ([]byte, error) {
	f, err := OpenShared(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// renameOver puts from in the place of to in one step. os.Rename first removes
// the old file on Windows, and who looks at that moment finds none; os.Root
// uses the rename of NTFS that has no such gap (and the other one where the
// file system knows no better).
func renameOver(from, to string) error {
	dir := filepath.Dir(to)
	if filepath.Dir(from) != dir {
		return os.Rename(from, to)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return os.Rename(from, to)
	}
	defer root.Close()
	err = root.Rename(filepath.Base(from), filepath.Base(to))
	if err != nil && !fileBusy(err) {
		// A network drive may not know a rename relative to a folder.
		return os.Rename(from, to)
	}
	return err
}

// fileBusy reports whether err can come from another process that is using or
// removing the file at this moment.
func fileBusy(err error) bool {
	return errors.Is(err, syscall.ERROR_ACCESS_DENIED) || errors.Is(err, errSharingViolation)
}

// renameReplace renames from over to, retrying for a short while when
// another program (Claude Code, an indexer, a virus scanner) has the target
// open: Windows refuses the rename then instead of waiting.
func renameReplace(from, to string) error {
	// A read-only target (copied by an older claude-exchange from a read-only source)
	// cannot be replaced at all.
	SharePerm(to)
	deadline := time.Now().Add(renameRetryFor)
	wait := 10 * time.Millisecond
	for {
		err := renameOver(from, to)
		if err == nil || time.Now().After(deadline) || !fileBusy(err) {
			return err
		}
		time.Sleep(wait)
		wait = min(2*wait, 100*time.Millisecond)
	}
}

const (
	errHandleDiskFull syscall.Errno = 39
	errDiskFull       syscall.Errno = 112
)

// IsNoSpace reports whether err means that the file system is full.
func IsNoSpace(err error) bool {
	return errors.Is(err, errDiskFull) || errors.Is(err, errHandleDiskFull)
}

// DiskFree returns the bytes available to this user on the volume holding
// path.
func DiskFree(path string) (uint64, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, fmt.Errorf("cannot read the free space of %s: %w", path, err)
	}
	var free, total, totalFree uint64
	r, _, callErr := procGetDiskFreeSpace.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&free)),
		uintptr(unsafe.Pointer(&total)),
		uintptr(unsafe.Pointer(&totalFree)),
	)
	if r == 0 {
		return 0, fmt.Errorf("cannot read the free space of %s: %w", path, callErr)
	}
	return free, nil
}

// Owner is the user id that path belongs to; Windows has none.
func Owner(string) (uid uint32, ok bool) { return 0, false }
