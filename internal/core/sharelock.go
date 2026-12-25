package core

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// LocksDir is the folder in the share root that holds the lock files of
// ShareLock. It is never listed as content.
const LocksDir = ".locks"

// BankLock is the ShareLock that every writer of the shared areas (memory,
// tools, handoffs, inbox) takes.
const BankLock = "bank"

// ShareLockMaxAge is the age after which a lock on the share counts as left
// behind. A holder renews its lock every shareLockRenew.
const ShareLockMaxAge = 2 * time.Minute

// Tests shorten these.
var (
	shareLockWait  = 5 * time.Second
	shareLockPoll  = 100 * time.Millisecond
	shareLockRenew = 30 * time.Second
	shareLockJudge = time.Second // how often a waiter judges the age
)

var shareLockName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// ShareLockError says who holds a lock on the share. It wraps ErrLocked.
type ShareLockError struct {
	Name  string
	Host  string // "" when the lock file could not be read
	PID   int
	Since time.Time // by the holder's clock
}

func (e *ShareLockError) Error() string {
	if e.Host == "" {
		return "another host is writing to the exchange right now; try again in a moment"
	}
	return fmt.Sprintf("the host %s is writing to the exchange right now (process %d, since %s); try again in a moment",
		e.Host, e.PID, FormatTime(e.Since))
}

// Unwrap makes errors.Is(err, ErrLocked) true.
func (e *ShareLockError) Unwrap() error { return ErrLocked }

// ShareLock takes the lock <share>/.locks/<name>, which holds for every host
// and process that uses the exchange (DESIGN §2). It waits up to 5 seconds
// for another holder, then returns a *ShareLockError. A lock that was not
// renewed for 2 minutes is taken over; its age is measured with a file
// created now on the same share, because the clocks of two computers differ.
// One whose holder ran on this very system and is gone is taken over at once.
// While the lock is held it is renewed in the background, so a long copy
// keeps it. unlock may be called more than once.
func ShareLock(env *Env, name string) (unlock func(), err error) {
	if err := env.RequireShare(); err != nil {
		return nil, err
	}
	if !shareLockName.MatchString(name) {
		return nil, fmt.Errorf("invalid lock name %q", name)
	}
	dir := env.SharePath(LocksDir)
	if err := MkdirShare(dir); err != nil {
		return nil, &ShareError{Reason: fmt.Sprintf("cannot write in %s (%v); it may be mounted read-only", env.ShareRoot, err)}
	}
	path := filepath.Join(dir, name)
	content := fmt.Sprintf("%s\n%d\n%s\n", env.Host, os.Getpid(), time.Now().Format(time.RFC3339Nano))
	if id := runningSystem(); id != "" {
		content += id + "\n" // versions before 1.4.4 read three lines
	}

	deadline := time.Now().Add(shareLockWait)
	var judged time.Time
	for {
		err := createLockFile(path, content)
		if err == nil {
			return holdShareLock(path, content), nil
		}
		// Windows answers "access denied" for a moment while a lock file
		// that was just removed is still open elsewhere.
		busy := errors.Is(err, fs.ErrExist) || (runtime.GOOS == "windows" && errors.Is(err, fs.ErrPermission))
		if !busy {
			return nil, &ShareError{Reason: fmt.Sprintf("cannot create %s (%v); it may be mounted read-only", path, err)}
		}
		if errors.Is(err, fs.ErrExist) && time.Since(judged) >= shareLockJudge {
			judged = time.Now()
			if breakStaleShareLock(path) {
				continue
			}
		}
		if !time.Now().Before(deadline) {
			return nil, readShareLock(path, name)
		}
		time.Sleep(shareLockPoll)
	}
}

// createLockFile creates path with O_EXCL and fills it.
func createLockFile(path, content string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return err
	}
	_, err = f.WriteString(content)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
		return err
	}
	SharePerm(path)
	return nil
}

// holdShareLock renews the lock file until the returned function removes it.
func holdShareLock(path, content string) func() {
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		t := time.NewTicker(shareLockRenew)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				renewShareLock(path, content)
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(stop)
			// A renewal that hangs on a dead network mount is not waited
			// for: the lock then runs out by itself.
			select {
			case <-stopped:
			case <-time.After(unlockRetryFor):
				return
			}
			removeOwnFile(path, content)
		})
	}
}

// renewShareLock gives the lock file a new modification time by writing its
// content again: the time then comes from the server of a network mount, as
// the times it is compared with do. A file that is not ours stays as it is.
func renewShareLock(path, content string) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 4096))
	if err != nil || string(data) != content {
		return
	}
	if _, err := f.WriteAt(data, 0); err == nil {
		_ = f.Sync()
	}
}

// removeOwnFile removes path while it holds content. On Windows a reader can
// be in the way for a moment, so it tries for a short while.
func removeOwnFile(path, content string) {
	deadline := time.Now().Add(unlockRetryFor)
	for {
		data, err := ReadFileShared(path)
		if errors.Is(err, fs.ErrNotExist) || (err == nil && string(data) != content) {
			return
		}
		if err == nil {
			if err := os.Remove(path); err == nil || errors.Is(err, fs.ErrNotExist) {
				return
			}
		}
		if !time.Now().Before(deadline) {
			return
		}
		time.Sleep(unlockRetryWait)
	}
}

// breakStaleShareLock removes the lock file at path when it was left behind.
// Two waiters must not both do that: the second could remove the lock that
// the first has just taken. So whoever breaks a lock first creates a guard
// file with O_EXCL, and judges the lock again while it holds that.
func breakStaleShareLock(path string) bool {
	if !leftBehind(path) {
		return false
	}
	guard := filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".break")
	if err := createLockFile(guard, ""); err != nil {
		// Somebody else is at it, or was and died.
		if _, old := shareFileAge(guard); old {
			_ = os.Remove(guard)
		}
		return false
	}
	defer os.Remove(guard)
	if !leftBehind(path) {
		return false
	}
	err := os.Remove(path)
	return err == nil || errors.Is(err, fs.ErrNotExist)
}

// leftBehind reports whether nobody holds the lock file at path any more.
func leftBehind(path string) bool {
	if holderGone(path) {
		return true
	}
	_, old := shareFileAge(path)
	return old
}

// holderGone reports whether the holder of the lock file at path is certain to
// be gone: it ran on this computer since its last start, where this process can
// see it, and is not there any more. Nothing is certain about a file without
// the fourth line, or with one that is not complete yet.
func holderGone(path string) bool {
	data, err := ReadFileShared(path)
	lines := strings.Split(string(data), "\n")
	if err != nil || len(lines) < 5 || lines[3] == "" || lines[3] != runningSystem() {
		return false
	}
	pid, err := strconv.Atoi(lines[1])
	return err == nil && pid > 0 && !processAlive(pid)
}

// shareFileAge returns how old the file at path is by the clock of the file
// system it is on, and whether that is more than ShareLockMaxAge. A file
// whose age cannot be told is not old.
func shareFileAge(path string) (age time.Duration, old bool) {
	st, err := os.Stat(path)
	if err != nil {
		return 0, false
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".now-*.tmp")
	if err != nil {
		return 0, false
	}
	defer os.Remove(f.Name())
	now, err := f.Stat()
	f.Close()
	if err != nil {
		return 0, false
	}
	age = now.ModTime().Sub(st.ModTime())
	return age, age > ShareLockMaxAge
}

// readShareLock describes the holder of the lock file at path.
func readShareLock(path, name string) *ShareLockError {
	e := &ShareLockError{Name: name}
	data, err := ReadFileShared(path)
	if err != nil {
		return e
	}
	lines := strings.Split(string(data), "\n")
	if len(lines) < 3 || !ValidHost(lines[0]) {
		return e
	}
	pid, err := strconv.Atoi(lines[1])
	since, terr := time.Parse(time.RFC3339Nano, lines[2])
	if err != nil || terr != nil {
		return e
	}
	e.Host, e.PID, e.Since = lines[0], pid, since
	return e
}
