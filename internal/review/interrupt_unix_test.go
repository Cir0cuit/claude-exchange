//go:build !windows

package review

import (
	"bytes"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// An interrupt (Ctrl-C, or the session stopping the command) ends the page
// like its deadline does: nothing is recorded and nothing is left running.
func TestReviewInterrupt(t *testing.T) {
	w := newWorld(t)
	withDisplay(t, true)
	before := goroutines()
	var url string
	var out bytes.Buffer
	code := Run(w.env(), Options{Timeout: testWait, Open: func(u string) error {
		url = u
		return syscall.Kill(os.Getpid(), syscall.SIGINT)
	}}, &out)
	if code != ExitNoAnswer {
		t.Fatalf("exit code %d, want 3\n%s", code, out.String())
	}
	wantText(t, w.plain(out.String()), `Review page: http://127.0.0.1:<port>/r/<secret>/ (open until <time>, or until Send is pressed)
No answer; nothing was recorded.
`)
	if got := w.decisions(); len(got) != 0 {
		t.Errorf("decisions after an interrupted page: %v", got)
	}
	nothingLeft(t, before, url)
}

// A hangup (the terminal of the command closes) ends the page the same way,
// and the lock is gone before the last line is written.
func TestReviewHangup(t *testing.T) {
	w := newWorld(t)
	withDisplay(t, true)
	before := goroutines()
	var url string
	out := &lockCheck{state: w.state}
	code := Run(w.env(), Options{Timeout: testWait, Open: func(u string) error {
		url = u
		return syscall.Kill(os.Getpid(), syscall.SIGHUP)
	}}, out)
	if code != ExitNoAnswer {
		t.Fatalf("exit code %d, want 3\n%s", code, out.buf.String())
	}
	if !bytes.Contains(out.buf.Bytes(), []byte("No answer; nothing was recorded.\n")) {
		t.Errorf("output:\n%s", out.buf.String())
	}
	if out.heldAtEnd {
		t.Error("the review lock was still held when the last line was written; a closed output pipe would leave it behind")
	}
	if got := w.decisions(); len(got) != 0 {
		t.Errorf("decisions after a hangup: %v", got)
	}
	nothingLeft(t, before, url)
}

// lockCheck records whether the review lock exists when the line that ends
// the command is written.
type lockCheck struct {
	state     string
	buf       bytes.Buffer
	heldAtEnd bool
}

func (l *lockCheck) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("No answer")) {
		_, err := os.Stat(filepath.Join(l.state, lockName+".lock"))
		l.heldAtEnd = err == nil
	}
	return l.buf.Write(p)
}
