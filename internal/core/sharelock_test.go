package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func lockEnv(t *testing.T) *Env {
	t.Helper()
	return &Env{Host: "fedora", ShareRoot: makeShare(t)}
}

func setDur(t *testing.T, p *time.Duration, d time.Duration) {
	t.Helper()
	old := *p
	*p = d
	t.Cleanup(func() { *p = old })
}

func TestShareLockTakeAndRelease(t *testing.T) {
	env := lockEnv(t)
	path := env.SharePath(LocksDir, "bank")
	unlock, err := ShareLock(env, "bank")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("fedora\n%d\n", os.Getpid()); !strings.HasPrefix(string(data), want) {
		t.Errorf("lock file holds %q, want it to start with %q", data, want)
	}
	unlock()
	unlock()
	if entries, _ := os.ReadDir(env.SharePath(LocksDir)); len(entries) != 0 {
		t.Errorf("left in %s: %v", LocksDir, entries)
	}
}

func TestShareLockSaysWhoHoldsIt(t *testing.T) {
	setDur(t, &shareLockWait, 50*time.Millisecond)
	setDur(t, &shareLockPoll, 5*time.Millisecond)
	env := lockEnv(t)
	other := &Env{Host: "windows", ShareRoot: env.ShareRoot}
	unlock, err := ShareLock(other, "bank")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	_, err = ShareLock(env, "bank")
	var held *ShareLockError
	if !errors.As(err, &held) || !errors.Is(err, ErrLocked) || held.Host != "windows" || held.PID != os.Getpid() {
		t.Fatalf("err = %#v", err)
	}
	if !strings.Contains(err.Error(), "the host windows is writing") {
		t.Errorf("text %q", err)
	}
	// Another name is another lock.
	u, err := ShareLock(env, "remote")
	if err != nil {
		t.Fatal(err)
	}
	u()
}

func TestShareLockWaits(t *testing.T) {
	env := lockEnv(t)
	unlock, err := ShareLock(env, "bank")
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(150*time.Millisecond, unlock)
	second, err := ShareLock(env, "bank")
	if err != nil {
		t.Fatalf("not taken after the holder let go: %v", err)
	}
	second()
}

// The age counts by the file times on the share. A lock that looks fresh or
// ancient by the time written in it is judged by its file alone.
func TestShareLockStale(t *testing.T) {
	setDur(t, &shareLockWait, 50*time.Millisecond)
	setDur(t, &shareLockPoll, 5*time.Millisecond)
	tests := []struct {
		name    string
		age     time.Duration
		written time.Time
		taken   bool
	}{
		{"left behind", 3 * time.Minute, time.Now(), true},
		{"holder's clock is a day behind", time.Minute, time.Now().Add(-24 * time.Hour), false},
		{"file from the future", -time.Hour, time.Now(), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := lockEnv(t)
			path := env.SharePath(LocksDir, "bank")
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			content := "windows\n4711\n" + tt.written.Format(time.RFC3339Nano) + "\n"
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			mt := time.Now().Add(-tt.age)
			if err := os.Chtimes(path, mt, mt); err != nil {
				t.Fatal(err)
			}
			unlock, err := ShareLock(env, "bank")
			if (err == nil) != tt.taken {
				t.Fatalf("err = %v, want taken = %v", err, tt.taken)
			}
			if err == nil {
				unlock()
			} else if data, _ := os.ReadFile(path); string(data) != content {
				t.Errorf("the other host's lock was changed to %q", data)
			}
		})
	}
}

// Many waiters find one stale lock: one after the other gets it, never two
// at once.
func TestShareLockStaleRace(t *testing.T) {
	setDur(t, &shareLockWait, 20*time.Second)
	setDur(t, &shareLockPoll, time.Millisecond)
	setDur(t, &shareLockJudge, 0)
	env := lockEnv(t)
	path := env.SharePath(LocksDir, "bank")
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.WriteFile(path, []byte("windows\n1\nx\n"), 0o644)
	old := time.Now().Add(-time.Hour)
	os.Chtimes(path, old, old)
	var inside, bad atomic.Int32
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			unlock, err := ShareLock(env, "bank")
			if err != nil {
				t.Error(err)
				return
			}
			if inside.Add(1) != 1 {
				bad.Add(1)
			}
			time.Sleep(2 * time.Millisecond)
			inside.Add(-1)
			unlock()
		}()
	}
	wg.Wait()
	if bad.Load() != 0 {
		t.Errorf("the lock was held twice at once %d times", bad.Load())
	}
}

func TestShareLockRenews(t *testing.T) {
	setDur(t, &shareLockRenew, 10*time.Millisecond)
	env := lockEnv(t)
	unlock, err := ShareLock(env, "bank")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	path := env.SharePath(LocksDir, "bank")
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if st, err := os.Stat(path); err == nil && time.Since(st.ModTime()) < time.Minute {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the lock file was not renewed")
		}
	}
}

// A holder whose lock was taken over leaves the new holder's file alone.
func TestShareLockTakenOver(t *testing.T) {
	setDur(t, &shareLockRenew, 50*time.Millisecond)
	env := lockEnv(t)
	unlock, err := ShareLock(env, "bank")
	if err != nil {
		t.Fatal(err)
	}
	path := env.SharePath(LocksDir, "bank")
	const theirs = "windows\n12\n2026-12-19T10:00:00Z\n"
	if err := AtomicWrite(path, []byte(theirs), 0o666); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	unlock()
	if data, _ := os.ReadFile(path); string(data) != theirs {
		t.Errorf("the lock file of the new holder is %q", data)
	}
}

func TestShareLockWithoutShare(t *testing.T) {
	if _, err := ShareLock(&Env{Host: "fedora"}, "bank"); !errors.Is(err, ErrShareUnavailable) {
		t.Errorf("err = %v", err)
	}
	if _, err := ShareLock(lockEnv(t), "../bank"); err == nil {
		t.Error("a name with a path was accepted")
	}
}
