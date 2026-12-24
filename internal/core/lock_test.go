package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLockExclusive(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	unlock, err := Lock(dir, "sync")
	if err != nil {
		t.Fatal(err)
	}
	if !LockHeld(dir, "sync") {
		t.Error("LockHeld = false while held")
	}
	if _, err := Lock(dir, "sync"); !errors.Is(err, ErrLocked) {
		t.Fatalf("second Lock = %v, want ErrLocked", err)
	}
	// A different name is independent.
	u2, err := Lock(dir, "other")
	if err != nil {
		t.Fatal(err)
	}
	u2()
	unlock()
	unlock() // idempotent
	if LockHeld(dir, "sync") {
		t.Error("LockHeld = true after unlock")
	}
	u3, err := Lock(dir, "sync")
	if err != nil {
		t.Fatalf("Lock after unlock: %v", err)
	}
	u3()
}

func TestLockStale(t *testing.T) {
	old := time.Now().Add(-31 * time.Minute)
	tests := []struct {
		name      string
		content   string
		mtime     time.Time
		wantTaken bool
	}{
		{"dead pid", "999999999\n2026-12-19T10:00:00Z\n", time.Now(), true},
		{"too old though alive", fmt.Sprintf("%d\nx\n", os.Getppid()), old, true},
		{"alive and fresh", fmt.Sprintf("%d\nx\n", os.Getppid()), time.Now(), false},
		{"garbage but fresh", "", time.Now(), false},
		{"garbage and older than grace", "junk", time.Now().Add(-time.Minute), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "sync.lock")
			if err := os.WriteFile(path, []byte(tt.content), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, tt.mtime, tt.mtime); err != nil {
				t.Fatal(err)
			}
			unlock, err := Lock(dir, "sync")
			if tt.wantTaken {
				if err != nil {
					t.Fatalf("stale lock not taken over: %v", err)
				}
				unlock()
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Errorf("lock file still exists after unlock")
				}
			} else if !errors.Is(err, ErrLocked) {
				t.Fatalf("Lock = %v, want ErrLocked", err)
			}
		})
	}
}

func TestUnlockLeavesForeignLock(t *testing.T) {
	dir := t.TempDir()
	unlock, err := Lock(dir, "sync")
	if err != nil {
		t.Fatal(err)
	}
	// Someone judged our lock stale and replaced it.
	path := filepath.Join(dir, "sync.lock")
	os.WriteFile(path, []byte("1\nother\n"), 0o644)
	unlock()
	if _, err := os.Stat(path); err != nil {
		t.Error("unlock removed a lock that was not ours")
	}
}

func TestRefreshLockKeepsALongRunHeld(t *testing.T) {
	dir := t.TempDir()
	unlock, err := Lock(dir, "sync")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	path := filepath.Join(dir, "sync.lock")
	old := time.Now().Add(-31 * time.Minute)
	os.Chtimes(path, old, old)
	RefreshLock(dir, "sync")
	if st, _ := os.Stat(path); time.Since(st.ModTime()) > time.Minute {
		t.Fatalf("lock mtime not refreshed: %v", st.ModTime())
	}
	if !LockHeld(dir, "sync") {
		t.Error("a refreshed lock of a live process counts as stale")
	}

	// A lock of another process is left alone.
	foreign := filepath.Join(dir, "other.lock")
	os.WriteFile(foreign, []byte(fmt.Sprintf("%d\nx\n", os.Getppid())), 0o644)
	os.Chtimes(foreign, old, old)
	RefreshLock(dir, "other")
	if st, _ := os.Stat(foreign); !st.ModTime().Equal(old) {
		t.Error("RefreshLock touched a lock it does not hold")
	}
}

// Many goroutines taking and releasing one lock: never two holders at once.
// A lock that was just released, or just taken by somebody else, must not
// be mistaken for a stale one and removed.
func TestLockIsExclusiveUnderContention(t *testing.T) {
	dir := t.TempDir()
	const workers, rounds = 16, 300
	var held, taken, broken atomic.Int32
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < rounds; i++ {
				unlock, err := Lock(dir, "busy")
				if err != nil {
					if !errors.Is(err, ErrLocked) {
						t.Error(err)
					}
					continue
				}
				if held.Add(1) != 1 {
					broken.Add(1)
				}
				taken.Add(1)
				held.Add(-1)
				unlock()
			}
		}()
	}
	wg.Wait()
	if n := broken.Load(); n != 0 {
		t.Errorf("the lock had two holders at once %d times (taken %d times)", n, taken.Load())
	}
	if taken.Load() == 0 {
		t.Error("nobody ever got the lock")
	}
	if LockHeld(dir, "busy") {
		t.Error("the lock is still held at the end")
	}
}

// On Windows the removal of a lock file fails while another process has it
// open to look at it. unlock tries again until the file is gone.
func TestUnlockRetriesAFailedRemoval(t *testing.T) {
	dir := t.TempDir()
	fails := 3
	removeLockFile = func(path string) error {
		if fails > 0 {
			fails--
			return errors.New("sharing violation")
		}
		return os.Remove(path)
	}
	t.Cleanup(func() { removeLockFile = os.Remove })
	unlock, err := Lock(dir, "decisions")
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	if fails != 0 {
		t.Errorf("unlock gave up after the first failed removal (%d failures left)", fails)
	}
	if _, err := os.Stat(filepath.Join(dir, "decisions.lock")); !os.IsNotExist(err) {
		t.Errorf("the lock file is still there after unlock: %v", err)
	}
	if LockHeld(dir, "decisions") {
		t.Error("the lock still counts as held")
	}
}

// A lock file that names this process but that this process does not hold
// was left behind by a removal that never succeeded. It is stale: the next
// Lock takes it over at once instead of failing for 30 minutes.
func TestLockLeftBehindByThisProcessIsStale(t *testing.T) {
	dir := t.TempDir()
	removeLockFile = func(string) error { return errors.New("sharing violation") }
	old := time.Now().Add(-10 * time.Second) // the retries of unlock are over at once
	unlock, err := Lock(dir, "decisions")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { unlock(); close(done) }()
	select {
	case <-done:
	case <-time.After(unlockRetryFor + 3*time.Second):
		t.Fatal("unlock never gave up on a removal that always fails")
	}
	removeLockFile = os.Remove
	path := filepath.Join(dir, "decisions.lock")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the fixture has no lock file left behind: %v", err)
	}
	_ = os.Chtimes(path, old, old)
	if LockHeld(dir, "decisions") {
		t.Error("a lock file this process left behind counts as held")
	}
	again, err := Lock(dir, "decisions")
	if err != nil {
		t.Fatalf("Lock after a lock file was left behind: %v", err)
	}
	// A lock this process really holds is not stale to itself.
	if _, err := Lock(dir, "decisions"); !errors.Is(err, ErrLocked) {
		t.Errorf("a second Lock while it is held: %v, want ErrLocked", err)
	}
	again()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the lock file is still there: %v", err)
	}
}
