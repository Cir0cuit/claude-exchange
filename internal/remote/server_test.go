//go:build !windows

package remote

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/mirror"
)

// TestRealServer runs against the server of the ssh config in CLAUDE_EXCHANGE_SSH_CONFIG.
// test/remote/run.sh starts containers and sets the variables; without them
// the test does nothing.
func TestRealServer(t *testing.T) {
	config, folder := os.Getenv("CLAUDE_EXCHANGE_SSH_CONFIG"), os.Getenv("CLAUDE_EXCHANGE_REMOTE_TEST")
	if config == "" || folder == "" {
		t.Skip("needs a test server: run test/remote/run.sh")
	}
	real := &realServer{t: t, config: config}
	methods := strings.Fields(os.Getenv("CLAUDE_EXCHANGE_REMOTE_TEST_METHODS"))
	for _, method := range methods {
		t.Run(method, func(t *testing.T) {
			real.t = t
			real.folder = folder + "-" + method
			real.sh(`mkdir -p "$1"`, filepath.Dir(real.folder))
			t.Run("errors", func(t *testing.T) { real.errors(t, method) })
			t.Run("sync", func(t *testing.T) { real.sync(t, method) })
			t.Run("interrupted", func(t *testing.T) { real.interrupted(t, method) })
		})
	}
}

type realServer struct {
	t      *testing.T
	config string
	folder string // the exchange, below the login folder
}

// sh runs a script on the server, outside the code under test.
func (s *realServer) sh(script string, args ...string) string {
	s.t.Helper()
	set := "set --"
	for _, a := range args {
		set += " " + core.ShellQuote(a)
	}
	cmd := exec.Command("ssh", "-F", s.config, "-o", "BatchMode=yes", "nas", "sh", "-s")
	cmd.Stdin = strings.NewReader(set + "\n" + script + "\n")
	var msg bytes.Buffer
	cmd.Stderr = &msg
	out, err := cmd.Output()
	if err != nil {
		s.t.Fatalf("on the server: %v: %s", err, msg.String())
	}
	return string(out)
}

func (s *realServer) env(t *testing.T, alias, host, share, method string) *core.Env {
	t.Helper()
	e := (&fakeServer{t: t, root: "/x"}).env(host, share)
	target, err := core.ParseTarget(alias + ":" + s.folder)
	if err != nil {
		t.Fatal(err)
	}
	e.Remote = core.Remote{Target: target, Method: method, SSHConfig: s.config}
	write(t, filepath.Join(e.ClaudeDir, "CLAUDE.md"), "rules of "+host, 0)
	write(t, filepath.Join(share, core.MarkerFile), "1", 0)
	return e
}

func realSync(ctx context.Context, e *core.Env) (Result, error) {
	return Sync(ctx, e, Options{Mirror: func() error { _, err := mirror.Run(e, mirror.Options{}); return err }})
}

func (s *realServer) errors(t *testing.T, method string) {
	share := filepath.Join(t.TempDir(), "exchange")
	for alias, want := range map[string]Kind{
		"nas-unknown": KindHostKey, "nas-wrongkey": KindKeyRefused, "nas-down": KindUnreachable, "nas": KindNoExchange,
	} {
		e := s.env(t, alias, "fedora", share, method)
		_, err := Probe(t.Context(), e, Options{})
		if AsError(err) == nil || AsError(err).Kind != want {
			t.Errorf("Probe of %s = %v, want %s", alias, err, want)
			continue
		}
		t.Logf("%s: %v; %s", alias, err, AsError(err).Fix())
		if res, err := realSync(t.Context(), e); err != nil || AsError(res.Err) == nil {
			t.Errorf("sync with %s = %+v, %v", alias, res, err)
		}
	}
	wantFile(t, filepath.Join(share, "hosts/fedora/claude/CLAUDE.md"), "rules of fedora") // the local part ran
	e := s.env(t, "nas", "fedora", share, method)
	s.sh(`mkdir "$1" && touch "$1/.mine"`, s.folder)
	if _, err := Create(t.Context(), e, Options{}); err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Errorf("Create in a folder in use = %v", err)
	}
	s.sh(`rm "$1/.mine" && rmdir "$1"`, s.folder)
}

// oddNames must arrive as they are, whatever shell is on the other side.
var oddNames = []string{
	"with space", " leading and trailing ", "it's", `say "hi"`, "-rf", "--delete", "ünïcödé 日本語", "100%", "%41",
	"$(touch pwned)", "`id`", "$HOME", "a;b&c|d", "*", "[a]", "{a,b}", "#x", "~", "!x", "a=b", "CX-END-OF-LIST",
}

func (s *realServer) sync(t *testing.T, method string) {
	one, two := filepath.Join(t.TempDir(), "exchange"), filepath.Join(t.TempDir(), "exchange")
	a, b := s.env(t, "nas", "fedora", one, method), s.env(t, "nas", "windows", two, method)
	if joined, err := Create(t.Context(), a, Options{}); err != nil || joined {
		t.Fatalf("Create = %v, %v", joined, err)
	}
	info, err := Probe(t.Context(), a, Options{})
	if err != nil || info.Method != method || info.Free <= 0 || info.ClockOff.Abs() > time.Minute {
		t.Fatalf("Probe = %+v, %v", info, err)
	}
	for i, n := range oddNames {
		write(t, filepath.Join(one, "tools", n, n+".sh"), "tool "+n, i+1)
		write(t, filepath.Join(a.ClaudeDir, "projects", n, "s.jsonl"), "transcript "+n+"\n", i+1)
	}
	if err := os.Chmod(filepath.Join(one, "tools", "-rf", "-rf.sh"), 0o777); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(one, "memory", "c.md"), "first", 1)
	write(t, filepath.Join(one, "memory", "del.md"), "x", 1)
	write(t, filepath.Join(one, "bin", "claude-exchange-linux-amd64"), "program", 1)
	for _, v := range []string{"bin", "skill"} {
		write(t, filepath.Join(one, v, "VERSION"), "1.4.0\n", 1)
	}
	write(t, filepath.Join(one, "skill", "claude-exchange", "SKILL.md"), "skill", 1)

	step := func(name string, e *core.Env) Result {
		t.Helper()
		start := time.Now()
		res, err := realSync(t.Context(), e)
		if err != nil || res.Err != nil || res.Method != method || len(res.LeftOut) != 0 || res.Waiting != 0 || len(res.Late) != 0 {
			t.Fatalf("%s: %+v, %v", name, res, err)
		}
		t.Logf("%-22s %4d ms  %s", name, time.Since(start).Milliseconds(), strings.Join(res.Lines(), "; "))
		return res
	}
	step("first push", a)
	step("first fetch", b)
	step("back", a)
	wantSame(t, "after the first round", tree(t, one), tree(t, two))
	if st, err := os.Stat(filepath.Join(two, "tools", "-rf", "-rf.sh")); err != nil || st.Mode()&0o100 == 0 {
		t.Errorf("the tool cannot be run on the other side: %v, %v", st.Mode(), err)
	}

	// Permissions on the server: nobody else reads anything.
	open := s.sh(`cd "$1" && find . ! -type l -exec stat -c '%a %n' {} + | grep -v '^[0-9]*[67]00 '; true`, s.folder)
	if open != "" {
		t.Errorf("others can read on the server:\n%s", open)
	}
	exec := s.sh(`cd "$1" && find . -type f -exec stat -c '%a %n' {} + | grep '^700 ' | sort`, s.folder)
	if want := "700 ./bin/claude-exchange-linux-amd64\n700 ./tools/-rf/-rf.sh\n"; exec != want {
		t.Errorf("programs on the server:\n%swant\n%s", exec, want)
	}
	// Another test makes folders there that cannot be read.
	if n := s.sh(`find "$HOME" -name pwned 2>/dev/null; true`); n != "" {
		t.Errorf("a name was run as a command: %s", n)
	}

	// Changes on both sides.
	write(t, filepath.Join(one, "memory", "c.md"), "from one", 10)
	write(t, filepath.Join(two, "memory", "c.md"), "from two!", 11)
	if err := os.Remove(filepath.Join(two, "memory", "del.md")); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(a.ClaudeDir, "projects", "-rf", "s.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(f, "more")
	f.Close()
	step("a change", a)
	if res := step("a conflict", b); len(res.Conflicts) != 1 {
		t.Errorf("conflicts = %v", res.Conflicts)
	}
	step("back", a)
	wantSame(t, "after the second round", tree(t, one), tree(t, two))
	wantFile(t, filepath.Join(one, "memory", "c.md"), "from two!")
	wantFile(t, filepath.Join(one, ".conflicts/memory/c.md.server.20260301-121000"), "from one")
	wantFile(t, filepath.Join(two, "hosts/fedora/claude/projects/-rf/s.jsonl"), "transcript -rf\nmore\n")
	wantGone(t, filepath.Join(one, "memory", "del.md"))
	step("nothing to do", a)

	// What the server cannot list is not taken for deleted.
	s.sh(`chmod 0 "$1/tools/-rf"`, s.folder)
	if res, err := realSync(t.Context(), a); err != nil || res.Err == nil || !strings.Contains(res.Err.Error(), "cannot be read completely") {
		t.Errorf("sync with an unreadable folder = %+v, %v", res, err)
	}
	wantFile(t, filepath.Join(one, "tools", "-rf", "-rf.sh"), "tool -rf")
	s.sh(`chmod 700 "$1/tools/-rf"`, s.folder)
	step("readable again", a)

	// One file that cannot be read does not hold up the others.
	s.sh(`cd "$1/memory" && echo shut >shut.md && echo open >open.md && chmod 0 shut.md`, s.folder)
	res, err := realSync(t.Context(), a)
	if text := strings.Join(res.Lines(), "\n"); err != nil || res.Err == nil || !strings.Contains(text, "1 file could not be synced") || !strings.Contains(text, "shut.md") || !strings.Contains(text, readThere) {
		t.Errorf("sync with an unreadable file = %+v, %v", res, err)
	}
	t.Logf("%s", strings.Join(res.Lines(), "; "))
	wantFile(t, filepath.Join(one, "memory", "open.md"), "open\n")
	s.sh(`chmod 600 "$1/memory/shut.md"`, s.folder)
	write(t, filepath.Join(one, "memory", "here.md"), "here", 20)
	write(t, filepath.Join(one, "memory", "too.md"), "too", 20)
	if err := os.Chmod(filepath.Join(one, "memory", "here.md"), 0); err != nil {
		t.Fatal(err)
	}
	if os.Getuid() != 0 {
		if res, err = realSync(t.Context(), a); err != nil || res.Err == nil || res.Sent != 1 || res.Fetched != 1 {
			t.Errorf("sync with an unreadable file here = %+v, %v", res, err)
		}
		t.Logf("%s", strings.Join(res.Lines(), "; "))
	}
	if err := os.Chmod(filepath.Join(one, "memory", "here.md"), 0o600); err != nil {
		t.Fatal(err)
	}
	step("all readable", a)
	if left := s.sh(`cd "$1" && ls -d .cx-*`, s.folder); left != ".cx-root\n.cx-tmp\n" {
		t.Errorf("left on the server: %q", left)
	}
}

// interrupted breaks the transfer of large files again and again: the program
// on the server dies, or this side stops. Nothing half may ever be seen, and a
// sync that reports success is complete. How far each one gets depends on the
// speed of the computer; sync_test.go and success_test.go break every step.
func (s *realServer) interrupted(t *testing.T, method string) {
	one := filepath.Join(t.TempDir(), "exchange")
	a := s.env(t, "nas", "debian", one, method)
	blobs := 0
	blob := func(path string, mb int) []byte {
		data := make([]byte, mb<<20)
		_, _ = rand.Read(data)
		blobs++
		write(t, path, string(data), blobs)
		return data
	}
	big := blob(filepath.Join(one, "inbox", "windows", "big.bin"), 48)
	log := blob(filepath.Join(a.ClaudeDir, "projects", "big", "s.jsonl"), 48)
	// The parts of the exchange that others see: whole files or none.
	whole := func(when string, complete bool) {
		t.Helper()
		out := s.sh(`cd "$1" && find inbox hosts/debian \( -name '.cx-*' -prune \) -o -name 'big.bin' -size +0 -exec stat -c '%s' {} + -o -name s.jsonl -exec stat -c '%s' {} +; true`, s.folder)
		sizes := strings.Fields(out)
		for _, size := range sizes {
			if size != fmt.Sprint(48<<20) {
				t.Errorf("%s: a file of %s bytes is visible", when, size)
			}
		}
		if complete && len(sizes) != 2 {
			t.Errorf("%s: success, but only %d of 2 files are there", when, len(sizes))
		}
	}
	for i := range 4 {
		ctx, cancel := context.WithCancel(t.Context())
		wait := time.Duration(250+150*i) * time.Millisecond
		stop := make(chan struct{})
		go func() {
			defer close(stop)
			if i%2 == 0 {
				// As soon as the transfer runs on the server, end it there.
				kill := exec.Command("ssh", "-F", s.config, "-o", "BatchMode=yes", "nas", "sh", "-s")
				kill.Stdin = strings.NewReader("n=0; while [ $n -lt 200 ]; do for p in rsync scp sftp-server internal-sftp; do pkill -9 -f \"$p\" && k=1; done; [ -z \"$k\" ] || exit 0; sleep 0.02; n=$((n+1)); done\n")
				_ = kill.Run()
				return
			}
			time.Sleep(wait)
			cancel()
		}()
		res, err := realSync(ctx, a)
		<-stop
		cancel()
		complete := err == nil && res.Err == nil && len(res.Late) == 0 && res.Held == ""
		t.Logf("break %d: complete %v; %v, %v", i, complete, res.Err, err)
		whole(fmt.Sprintf("after break %d", i), complete)
		if complete {
			// Faster than the break: something new to send.
			big = blob(filepath.Join(one, "inbox", "windows", "big.bin"), 48)
			log = blob(filepath.Join(a.ClaudeDir, "projects", "big", "s.jsonl"), 48)
		}
	}
	if res, err := realSync(t.Context(), a); err != nil || res.Err != nil || res.Waiting != 0 {
		t.Fatalf("the sync after that: %+v, %v", res, err)
	}
	whole("at the end", true)

	// The same for fetching, with a host that joins.
	two := filepath.Join(t.TempDir(), "exchange")
	b := s.env(t, "nas", "workstation", two, method)
	for i := range 2 {
		ctx, cancel := context.WithTimeout(t.Context(), time.Duration(400+300*i)*time.Millisecond)
		res, err := Fetch(ctx, b, Options{})
		cancel()
		t.Logf("fetch %d: %v", i, err)
		complete := err == nil && len(res.Late) == 0
		if complete && !core.Exists(filepath.Join(two, "hosts/debian/.mirror-id")) {
			t.Error("the host is not complete after a fetch that worked")
		}
		for p, want := range map[string][]byte{"inbox/windows/big.bin": big, "hosts/debian/claude/projects/big/s.jsonl": log} {
			if data, err := os.ReadFile(filepath.Join(two, p)); (err == nil || complete) && !bytes.Equal(data, want) {
				t.Errorf("after fetch %d: %s is not whole (%v)", i, p, err)
			}
		}
	}
	if _, err := Fetch(t.Context(), b, Options{}); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string][]byte{"inbox/windows/big.bin": big, "hosts/debian/claude/projects/big/s.jsonl": log} {
		if data, err := os.ReadFile(filepath.Join(two, p)); err != nil || !bytes.Equal(data, want) {
			t.Errorf("%s did not arrive: %v", p, err)
		}
	}
}
