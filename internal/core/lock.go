package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrLocked is returned by Lock when another live process holds the lock.
var ErrLocked = errors.New("another claude-exchange process holds the lock")

// LockMaxAge is the age after which a lock file is considered stale even
// when its process still seems to exist (the pid may have been reused).
const LockMaxAge = 30 * time.Minute

// lockGrace protects a lock file that was just created but not yet filled
// in by its owner from being judged unreadable and therefore stale.
const lockGrace = 5 * time.Second

// held is the set of lock files this process holds. A lock file that names
// this process and is not in the set was left behind (its removal failed)
// and is stale: without the set it would block this process, which never
// counts as gone to itself, until the 30-minute rule.
var (
	heldMu sync.Mutex
	held   = map[string]bool{}
)

// removeLockFile removes a lock file and openLockFile creates one; tests
// replace them.
var (
	removeLockFile = os.Remove
	openLockFile   = func(path string) (*os.File, error) {
		return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	}
)

// Windows refuses a lock file for a moment while the one before it is being
// removed. Lock tries again for this long.
const lockBusyFor = 500 * time.Millisecond

// Removing a lock file can fail for a moment on Windows, while another
// process has it open to look at it. The removal is tried again for this
// long.
const (
	unlockRetryFor  = 2 * time.Second
	unlockRetryWait = 5 * time.Millisecond
)

// releaseLock removes the lock file at path when it still holds content,
// and keeps trying for a short while when the removal fails. Until it is
// done the lock counts as held by this process, so no other goroutine
// takes the file over half way.
func releaseLock(path, content string) {
	deadline := time.Now().Add(unlockRetryFor)
	for {
		heldMu.Lock()
		data, err := os.ReadFile(path)
		done := true // gone, or taken over by someone else
		if err == nil && string(data) == content {
			rerr := removeLockFile(path)
			done = rerr == nil || errors.Is(rerr, os.ErrNotExist)
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			done = false // could not be read just now
		}
		if done || !time.Now().Before(deadline) {
			// Given up or done: a file that is still there is stale from
			// now on (lockIsStale).
			delete(held, path)
			heldMu.Unlock()
			return
		}
		heldMu.Unlock()
		time.Sleep(unlockRetryWait)
	}
}

func lockPath(stateDir, name string) string {
	return filepath.Join(stateDir, name+".lock")
}

// Lock takes the lock <stateDir>/<name>.lock (created with O_EXCL, holding
// pid and start time). A stale lock (its pid is gone, or the file is older
// than 30 minutes) is removed and taken over. When a live process holds it,
// the error wraps ErrLocked. unlock removes the file if it is still ours and
// may be called more than once.
func Lock(stateDir, name string) (unlock func(), err error) {
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return nil, fmt.Errorf("cannot create the state directory %s: %w", stateDir, err)
	}
	path := lockPath(stateDir, name)
	content := fmt.Sprintf("%d\n%s\n", os.Getpid(), time.Now().Format(time.RFC3339Nano))

	deadline := time.Now().Add(lockBusyFor)
	for attempt := 0; attempt < 2; {
		// Creating the file and noting that this process holds it is one
		// step for the other goroutines of this process (lockIsStale).
		heldMu.Lock()
		f, err := openLockFile(path)
		if err == nil {
			_, werr := f.WriteString(content)
			cerr := f.Close()
			if werr != nil || cerr != nil {
				heldMu.Unlock()
				os.Remove(path)
				return nil, fmt.Errorf("cannot write the lock file %s: %w", path, errors.Join(werr, cerr))
			}
			held[path] = true
			heldMu.Unlock()
			var once sync.Once
			return func() { once.Do(func() { releaseLock(path, content) }) }, nil
		}
		if !errors.Is(err, os.ErrExist) {
			heldMu.Unlock()
			if fileBusy(err) && time.Now().Before(deadline) {
				time.Sleep(unlockRetryWait)
				continue
			}
			return nil, fmt.Errorf("cannot create the lock file %s: %w", path, err)
		}
		// Judging the file and removing it is one step too, so two
		// goroutines of this process never take over the same stale file.
		gone, err := removeIfStale(path)
		heldMu.Unlock()
		switch {
		case err != nil && fileBusy(err) && time.Now().Before(deadline):
			time.Sleep(unlockRetryWait)
			continue
		case err != nil:
			return nil, err
		case !gone:
			return nil, fmt.Errorf("%w %q (%s)", ErrLocked, name, path)
		}
		attempt++
	}
	return nil, fmt.Errorf("%w %q (%s)", ErrLocked, name, path)
}

// removeIfStale removes the lock file at path when it is stale. It reports
// false when a live process holds the lock. The caller holds heldMu.
func removeIfStale(path string) (bool, error) {
	stale, old := lockIsStaleLocked(path)
	if !stale {
		return false, nil
	}
	// Remove the stale file only if it is still the file that was judged.
	// A file that is gone was released by its owner, and a file that is new
	// belongs to whoever just took the lock: removing either would take the
	// lock away from under its holder.
	st, err := os.Stat(path)
	if err != nil {
		return true, nil
	}
	if cur, err := os.ReadFile(path); err != nil || string(cur) != old {
		return true, nil
	}
	if _, perr := strconv.Atoi(strings.TrimSpace(strings.SplitN(old, "\n", 2)[0])); perr != nil && time.Since(st.ModTime()) <= lockGrace {
		return true, nil // just created, its owner has not written it yet
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("cannot remove the stale lock file %s: %w", path, err)
	}
	return true, nil
}

// LockHeld reports whether a live process holds the lock, without taking it.
func LockHeld(stateDir, name string) bool {
	path := lockPath(stateDir, name)
	if _, err := os.Stat(path); err != nil {
		return false
	}
	stale, _ := lockIsStale(path)
	return !stale
}

// lockIsStale returns whether the lock at path is stale, and the content it
// judged.
func lockIsStale(path string) (bool, string) {
	heldMu.Lock()
	defer heldMu.Unlock()
	return lockIsStaleLocked(path)
}

// lockIsStaleLocked is lockIsStale for a caller that holds heldMu.
func lockIsStaleLocked(path string) (bool, string) {
	st, err := os.Stat(path)
	if err != nil {
		return true, ""
	}
	age := time.Since(st.ModTime())
	if age > LockMaxAge {
		return true, readString(path)
	}
	data := readString(path)
	pidLine, _, _ := strings.Cut(data, "\n")
	pid, err := strconv.Atoi(strings.TrimSpace(pidLine))
	if err != nil || pid <= 0 {
		// Unreadable content: stale unless the owner may still be writing it.
		return age > lockGrace, data
	}
	if pid == os.Getpid() {
		// This process: held when it says so, otherwise left behind.
		return !held[path], data
	}
	return !processAlive(pid), data
}

func readString(path string) string {
	data, _ := os.ReadFile(path)
	return string(data)
}

// RefreshLock sets the modification time of the lock <stateDir>/<name>.lock
// to now when this process holds it, so a long run is never mistaken for a
// stale lock by the 30-minute rule. Errors are ignored.
func RefreshLock(stateDir, name string) {
	path := lockPath(stateDir, name)
	pidLine, _, _ := strings.Cut(readString(path), "\n")
	if pid, err := strconv.Atoi(strings.TrimSpace(pidLine)); err != nil || pid != os.Getpid() {
		return
	}
	now := time.Now()
	_ = os.Chtimes(path, now, now)
}
