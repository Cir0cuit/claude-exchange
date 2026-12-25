package core

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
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
	t.Run("old", func(t *testing.T) { staleRace(t, "windows\n1\nx\n", time.Hour) })
	t.Run("holder gone", func(t *testing.T) { staleRace(t, lockOf(endedProcess(t), runningSystem()), 0) })
}

func staleRace(t *testing.T, content string, age time.Duration) {
	if age == 0 && runningSystem() == "" {
		t.Skip("this system cannot be told from others")
	}
	setDur(t, &shareLockWait, 20*time.Second)
	setDur(t, &shareLockPoll, time.Millisecond)
	setDur(t, &shareLockJudge, 0)
	env := lockEnv(t)
	path := env.SharePath(LocksDir, "bank")
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.WriteFile(path, []byte(content), 0o644)
	old := time.Now().Add(-age)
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

func lockOf(pid int, system string) string {
	return fmt.Sprintf("fedora\n%d\n%s\n%s\n", pid, time.Now().Format(time.RFC3339Nano), system)
}

// endedProcess is the number of a process that is not there any more.
func endedProcess(t *testing.T) int {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

// Only what is certain is taken over before its time.
func TestShareLockOfAnotherProcess(t *testing.T) {
	setDur(t, &shareLockWait, 50*time.Millisecond)
	setDur(t, &shareLockPoll, 5*time.Millisecond)
	system, gone := runningSystem(), endedProcess(t)
	if runtime.GOOS != "darwin" && (system == "" || system != runningSystem()) {
		t.Fatalf("this system is %q, then %q", system, runningSystem())
	}
	for _, tt := range []struct {
		name, content string
		taken         bool
	}{
		{"gone", lockOf(gone, system), system != ""},
		{"still there", lockOf(os.Getppid(), system), false},
		{"another computer or an earlier start", lockOf(gone, "0123456789abcdef"), false},
		{"another computer that does not say which", lockOf(gone, ""), false},
		{"an earlier version", fmt.Sprintf("fedora\n%d\n%s\n", gone, time.Now().Format(time.RFC3339Nano)), false},
		{"half written", strings.TrimSuffix(lockOf(gone, system), "\n"), false},
		{"no process", lockOf(0, system), false},
	} {
		env := lockEnv(t)
		path := env.SharePath(LocksDir, "bank")
		if err := AtomicWrite(path, []byte(tt.content), 0o666); err != nil {
			t.Fatal(err)
		}
		unlock, err := ShareLock(env, "bank")
		if (err == nil) != tt.taken {
			t.Errorf("%s: err = %v, want taken = %v", tt.name, err, tt.taken)
		}
		if err == nil {
			unlock()
		}
	}
}

// A holder that was killed does not block the next one.
func TestShareLockAfterAKill(t *testing.T) {
	if root := os.Getenv("LOCK_AND_WAIT"); root != "" { // the process that is killed
		if _, err := ShareLock(&Env{Host: "fedora", ShareRoot: root}, "bank"); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		fmt.Println("held")
		time.Sleep(time.Minute)
		os.Exit(1)
	}
	if runningSystem() == "" {
		t.Skip("this system cannot be told from others")
	}
	env := lockEnv(t)
	cmd := exec.Command(os.Args[0], "-test.run=^TestShareLockAfterAKill$")
	cmd.Env = append(os.Environ(), "LOCK_AND_WAIT="+env.ShareRoot)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(out).ReadString('\n')
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if strings.TrimSpace(line) != "held" {
		t.Fatalf("the other process says %q", line)
	}
	unlock, err := ShareLock(env, "bank")
	if err != nil {
		t.Fatal(err)
	}
	unlock()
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

func TestCannotWrite(t *testing.T) {
	if got := CannotWrite("cannot create x", fs.ErrPermission).Reason; !strings.HasSuffix(got, "it may be mounted read-only") {
		t.Error(got)
	}
	full := error(syscall.ENOSPC)
	if runtime.GOOS == "windows" {
		full = syscall.Errno(112) // ERROR_DISK_FULL
	}
	if got := CannotWrite("cannot create x", full).Reason; !strings.HasSuffix(got, "its disk is full") {
		t.Error(got)
	}
}
