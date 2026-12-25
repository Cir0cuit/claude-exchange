package core

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"
)

// A file that is in use is read once it is free. One without permission is
// given up soon, and a missing one after a second look.
func TestReadFileWaits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte("content"), 0o644); err != nil {
		t.Fatal(err)
	}
	real := readOnce
	defer func() { readOnce = real }()
	refuse := func(code syscall.Errno, times int) *int {
		calls := 0
		readOnce = func(p string) ([]byte, error) {
			if calls++; calls <= times {
				return nil, &fs.PathError{Op: "open", Path: p, Err: code}
			}
			return real(p)
		}
		return &calls
	}
	for _, code := range []syscall.Errno{errSharingViolation, errLockViolation, syscall.ERROR_ACCESS_DENIED} {
		refuse(code, 2)
		if data, err := ReadFile(path); err != nil || string(data) != "content" {
			t.Errorf("after %v: read %q, %v", code, data, err)
		}
	}
	start := time.Now()
	refuse(syscall.ERROR_ACCESS_DENIED, 1<<30)
	if _, err := ReadFile(path); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("no permission: %v", err)
	}
	if d := time.Since(start); d > renameRetryFor {
		t.Errorf("waited %v for a file without permission", d)
	}
	calls := refuse(0, 0)
	if _, err := ReadFile(path + ".none"); !errors.Is(err, fs.ErrNotExist) || *calls != 2 {
		t.Errorf("a missing file: %v after %d tries", err, *calls)
	}
	refuse(syscall.ERROR_FILE_NOT_FOUND, 1)
	if data, err := ReadFile(path); err != nil || string(data) != "content" {
		t.Errorf("a file that was gone for a moment: read %q, %v", data, err)
	}
	calls = refuse(0, 0)
	inner := readOnce
	readOnce = func(p string) ([]byte, error) {
		data, err := inner(p)
		switch *calls {
		case 1:
			return nil, &fs.PathError{Op: "open", Path: p, Err: errSharingViolation}
		case 2:
			return nil, &fs.PathError{Op: "open", Path: p, Err: syscall.ERROR_FILE_NOT_FOUND}
		}
		return data, err
	}
	if data, err := ReadFile(path); err != nil || string(data) != "content" {
		t.Errorf("a file that was in use and then gone for a moment: read %q, %v", data, err)
	}
}

// Reading and replacing at the same time never fails and never gives half a
// file.
func TestReadFileWhileReplaced(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := AtomicWrite(path, []byte("0000"), 0o644); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				if data, err := readOnce(path); errors.Is(err, fs.ErrNotExist) {
					t.Error("the file is gone while it is replaced")
					return
				} else if err == nil && len(data) != 4 {
					t.Errorf("half a file: %q", data)
					return
				}
				if data, err := ReadFile(path); err != nil || len(data) != 4 {
					t.Errorf("read %q, %v", data, err)
					return
				}
				time.Sleep(2 * time.Millisecond)
			}
		}()
	}
	for i := 0; i < 200; i++ {
		if err := AtomicWrite(path, []byte("1111"), 0o644); err != nil {
			t.Errorf("replace %d: %v", i, err)
			break
		}
	}
	close(stop)
	wg.Wait()
}
