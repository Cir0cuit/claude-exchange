//go:build !windows

package remote

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// stub puts a program with that name first on PATH.
func stub(t *testing.T, name, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
}

func TestExecRunner(t *testing.T) {
	stub(t, "ssh", `cat; echo "args: $*"; echo "a message" >&2; exit 7`)
	out, err := ExecRunner{}.Run(t.Context(), Command{Name: "ssh", Args: []string{"a b", "-c"}, Stdin: []byte("in\n")})
	if err != nil || string(out.Stdout) != "in\nargs: a b -c\n" || out.Stderr != "a message\n" || out.Code != 7 {
		t.Errorf("Run = %+v, %v", out, err)
	}
	if !(ExecRunner{}).Has("ssh") || (ExecRunner{}).Has("cx-no-such-program") {
		t.Error("Has is wrong")
	}
	if _, err := (ExecRunner{}).Run(t.Context(), Command{Name: "cx-no-such-program"}); AsError(err) == nil || AsError(err).Kind != KindNoClient {
		t.Errorf("a missing program = %v", err)
	}
}

// A shared connection that ssh keeps in the background holds the message pipe
// open; that must not be waited for.
func TestRunnerDoesNotWaitForTheBackground(t *testing.T) {
	stub(t, "ssh", `sleep 20 >/dev/null & echo done`)
	start := time.Now()
	out, err := ExecRunner{}.Run(t.Context(), Command{Name: "ssh"})
	if err != nil || string(out.Stdout) != "done\n" || time.Since(start) > 5*time.Second {
		t.Errorf("Run = %+v, %v after %v", out, err, time.Since(start))
	}
}

// Stopping rsync stops the ssh it started, too.
func TestRunnerStopsChildren(t *testing.T) {
	mark := filepath.Join(t.TempDir(), "alive")
	stub(t, "rsync", `(sleep 1; touch "`+mark+`") & wait`)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := (ExecRunner{}).Run(ctx, Command{Name: "rsync"}); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 900*time.Millisecond {
		t.Errorf("Run = %v after %v", err, time.Since(start))
	}
	time.Sleep(1200 * time.Millisecond)
	if core.Exists(mark) {
		t.Error("the child went on")
	}
}

func TestFailure(t *testing.T) {
	target := core.Target{User: "alex", Host: "nas", Path: "/x"}
	for _, tt := range []struct {
		name, prog, stderr string
		code               int
		kind               Kind
		detail             string
	}{
		{"key", "ssh", "Welcome to nas\nalex@nas: Permission denied (publickey).\n", 255, KindKeyRefused, "alex@nas: Permission denied (publickey)."},
		{"unknown", "ssh", "No ED25519 host key is known for nas and you have requested strict checking.\nHost key verification failed.\n", 255, KindHostKey, ""},
		{"changed", "scp", "@@@@\n@ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @\nHost key verification failed.\n", 255, KindHostKey, "CHANGED"},
		{"dns", "ssh", "ssh: Could not resolve hostname nas: Name or service not known\n", 255, KindUnreachable, "ssh: Could not resolve hostname nas: Name or service not known"},
		{"silent", "ssh", "", 255, KindUnreachable, ""},
		{"full", "scp", "scp: write remote \"x\": No space left on device\n", 1, KindFull, "there is no space left for the transfer"},
		{"rsync", "rsync", "Welcome\nrsync: [sender] link_stat \"/a\" failed: No such file or directory (2)\nrsync error: some files could not be transferred (code 23)\n", 23,
			KindServer, "rsync to server nas failed: rsync: [sender] link_stat \"/a\" failed: No such file or directory (2)"},
	} {
		e := failure(target, tt.prog, Output{Stderr: tt.stderr, Code: tt.code})
		if e.Kind != tt.kind || e.Detail != tt.detail {
			t.Errorf("%s: %s %q, want %s %q", tt.name, e.Kind, e.Detail, tt.kind, tt.detail)
		}
		if e.Error() == "" || (e.Kind == KindKeyRefused && !strings.Contains(e.Fix(), "ssh alex@nas")) {
			t.Errorf("%s: %q, %q", tt.name, e.Error(), e.Fix())
		}
	}
}

// The words that rsync, scp and ssh get.
func TestArguments(t *testing.T) {
	s := &server{target: core.Target{User: "alex", Host: "fe80::1", Path: "my files/x"}, config: "/a b/config"}
	if got := s.place("in/", false); got != "alex@[fe80::1]:my files/x/in/" {
		t.Errorf("place = %q", got)
	}
	if got := s.place("in/", true); got != "alex@[fe80::1]:'my files/x/in/'" {
		t.Errorf("quoted place = %q", got)
	}
	if s.root() != "./my files/x" || s.target.Login() != "alex@fe80::1" {
		t.Errorf("root = %q, login = %q", s.root(), s.target.Login())
	}
	if got := core.ShellQuote("it's $x"); got != `'it'\''s $x'` {
		t.Errorf("quote = %s", got)
	}
}
