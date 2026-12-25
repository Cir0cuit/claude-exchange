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

// A file that another process has open without sharing it is read once that
// process is done.
func TestReadFileWaits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte("content"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, _ := syscall.UTF16PtrFromString(path)
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(path); !errors.Is(err, errSharingViolation) {
		t.Fatalf("the file is not locked: %v", err)
	}
	time.AfterFunc(100*time.Millisecond, func() { syscall.CloseHandle(h) })
	if data, err := ReadFile(path); err != nil || string(data) != "content" {
		t.Errorf("read %q, %v", data, err)
	}
	if _, err := ReadFile(path + ".none"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing file: %v", err)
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
