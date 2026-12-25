//go:build windows

package core

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
	"testing"
	"time"
)

// The lock file of another process that is just being removed is refused for a
// moment. Without permission there is an error after a short while.
func TestLockWaitsForRemoval(t *testing.T) {
	realOpen := openLockFile
	defer func() { openLockFile = realOpen }()
	calls, refused := 0, 3
	openLockFile = func(path string) (*os.File, error) {
		if calls++; calls <= refused {
			return nil, &fs.PathError{Op: "open", Path: path, Err: syscall.ERROR_ACCESS_DENIED}
		}
		return realOpen(path)
	}
	dir := t.TempDir()
	unlock, err := Lock(dir, "sync")
	if err != nil || calls != 4 {
		t.Fatalf("Lock after %d tries: %v", calls, err)
	}
	unlock()

	calls, refused = 0, 1<<30
	start := time.Now()
	if _, err := Lock(dir, "sync"); !errors.Is(err, fs.ErrPermission) || errors.Is(err, ErrLocked) {
		t.Errorf("Lock without permission: %v", err)
	}
	if d := time.Since(start); d < lockBusyFor || d > 20*lockBusyFor {
		t.Errorf("gave up after %v", d)
	}
}
