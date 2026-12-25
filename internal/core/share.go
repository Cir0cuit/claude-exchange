package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ErrShareUnavailable is wrapped by every error that means "the
// exchange cannot be used".
var ErrShareUnavailable = errors.New("exchange not available")

// MarkerFile marks the share root.
const MarkerFile = ".cx-root"

// ShareFolder is the folder name looked for on every mounted partition.
const ShareFolder = "claude-exchange"

// ShareWait is how long the first look at a share root may take. A stat on a
// network mount whose server is gone can hang for minutes.
const ShareWait = 2 * time.Second

// ShareWaitHook is ShareWait for the session hooks.
const ShareWaitHook = time.Second

// ShareError carries a one-line reason why the share cannot be used.
type ShareError struct {
	Reason string
	// NoAnswer is true when the share root did not answer in time.
	NoAnswer bool
	// NotSetUp is true when this host has no exchange at all.
	NotSetUp bool
	// Found is an exchange that the scan found and that is not used.
	Found string
}

func (e *ShareError) Error() string { return ErrShareUnavailable.Error() + ": " + e.Reason }

// Unwrap makes errors.Is(err, ErrShareUnavailable) true.
func (e *ShareError) Unwrap() error { return ErrShareUnavailable }

// ShareReason returns the short reason of a share error, or err.Error() for
// any other error.
func ShareReason(err error) string {
	var se *ShareError
	if errors.As(err, &se) {
		return se.Reason
	}
	if err == nil {
		return ""
	}
	return err.Error()
}

// shareCandidates lists the places the scan looks at; tests replace it.
var shareCandidates = mountedShares

// statMarker looks at the marker file; tests replace it.
var statMarker = os.Stat

// look is one look at a share root. A look that hangs cannot be stopped, so
// later callers wait for the same one instead of starting another: the MCP
// server would otherwise collect a stuck thread with every tool call.
type look struct {
	done chan struct{}
	is   bool
}

var (
	looksMu sync.Mutex
	looks   = map[string]*look{} // the ones still running
)

// LookAtShare reports whether dir contains the .cx-root marker. When there is
// no answer within wait, answered is false.
func LookAtShare(dir string, wait time.Duration) (is, answered bool) {
	if dir == "" {
		return false, true
	}
	looksMu.Lock()
	l := looks[dir]
	if l == nil {
		l = &look{done: make(chan struct{})}
		looks[dir] = l
		stat := statMarker
		go func() {
			st, err := stat(filepath.Join(dir, MarkerFile))
			looksMu.Lock()
			delete(looks, dir)
			looksMu.Unlock()
			l.is = err == nil && !st.IsDir()
			close(l.done)
		}()
	}
	looksMu.Unlock()
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-l.done:
		return l.is, true
	case <-t.C:
		return false, false
	}
}

// IsShareRoot reports whether dir contains the .cx-root marker. A folder that
// does not answer within ShareWait is no share root.
func IsShareRoot(dir string) bool {
	is, _ := LookAtShare(dir, ShareWait)
	return is
}

// FoldsCase reports whether the file system of the exchange at root takes two
// names that differ only in letter case for one: Windows, and Linux with an
// exFAT or FAT disk.
func FoldsCase(root string) bool {
	return sameFile(filepath.Join(root, MarkerFile), filepath.Join(root, strings.ToUpper(MarkerFile)))
}

func sameFile(a, b string) bool {
	sa, err1 := os.Stat(a)
	sb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(sa, sb)
}

// NoAnswer is the error for a share root that did not answer in time.
func NoAnswer(dir string) error {
	return &ShareError{Reason: fmt.Sprintf("%s does not answer; the network drive or its server may be gone", dir), NoAnswer: true}
}

// FindShare locates the share root (DESIGN §1). override (CLAUDE_EXCHANGE_SHARE) is used
// alone when set, so tests never fall through to a real share. Otherwise the
// configured root is tried, then, unless accept is nil, <mount>/claude-exchange
// on every mounted partition (Linux) or drive D..Z (Windows), of which the
// first one that accept takes is used. A configured root that does not answer
// within wait ends the search: the exchange is there, and another one found by
// the scan would be the wrong one.
func FindShare(override, configured string, accept func(root string) bool, wait time.Duration) (string, error) {
	if override != "" {
		is, answered := LookAtShare(override, wait)
		switch {
		case is:
			return absClean(override), nil
		case !answered:
			return "", NoAnswer(override)
		}
		return "", &ShareError{Reason: fmt.Sprintf("CLAUDE_EXCHANGE_SHARE=%s has no %s marker", override, MarkerFile)}
	}
	is, answered := LookAtShare(configured, wait)
	switch {
	case is:
		return absClean(configured), nil
	case !answered:
		return "", NoAnswer(configured)
	}
	other := ""
	if accept != nil {
		for _, c := range shareCandidates() {
			if !IsShareRoot(c) {
				continue
			}
			if accept(c) {
				return absClean(c), nil
			}
			if other == "" {
				other = absClean(c)
			}
		}
	}
	if other != "" {
		return "", &ShareError{Reason: fmt.Sprintf("%s is not mounted; the exchange in %s is not used, because this host never synced with it; if it is the right one, run claude-exchange install --share %s",
			firstNonEmpty(configured, "the exchange of this host"), other, ShellWord(other)), Found: other}
	}
	if configured != "" {
		return "", &ShareError{Reason: fmt.Sprintf("%s is not mounted or has no %s marker", configured, MarkerFile)}
	}
	return "", &ShareError{Reason: notSetUp, NotSetUp: true}
}

// notSetUp is the reason on a host that has no exchange at all.
const notSetUp = "claude-exchange is not set up on this host yet: create an exchange with claude-exchange init --share FOLDER or claude-exchange init --remote SERVER:FOLDER, " +
	"or join one with claude-exchange install --share FOLDER or claude-exchange install --remote SERVER:FOLDER"

// notJoined is the error on a host that has no exchange while the scan found
// one in root.
func notJoined(root string) error {
	return &ShareError{Reason: fmt.Sprintf("claude-exchange is not set up on this host yet; there is an exchange in %s; to join it, run claude-exchange install --share %s",
		root, ShellWord(root)), NotSetUp: true, Found: root}
}

// FindShareUp walks up from start (a file or directory) to the first
// directory holding .cx-root; install uses it to find the share it runs from.
func FindShareUp(start string) (string, error) {
	dir := absClean(start)
	if st, err := os.Stat(dir); err == nil && !st.IsDir() {
		dir = filepath.Dir(dir)
	}
	for {
		if IsShareRoot(dir) {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", &ShareError{Reason: fmt.Sprintf("no %s marker above %s", MarkerFile, start)}
		}
		dir = parent
	}
}

func absClean(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return filepath.Clean(p)
}
