//go:build !windows

package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/mirror"
)

// These tests hold the rule of DESIGN §12: a sync that reports success brought
// everything that was planned; anything else is an error or says what waits.

// cutContext ends when a test says so, with the error of a deadline or of a
// cancel. The contexts made from it end in the same moment.
type cutContext struct {
	context.Context
	done  chan struct{}
	mu    sync.Mutex
	err   error
	after []func()
}

func newCut(t *testing.T) *cutContext {
	return &cutContext{Context: t.Context(), done: make(chan struct{})}
}

func (c *cutContext) Done() <-chan struct{} { return c.done }

func (c *cutContext) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// AfterFunc is what package context calls to pass the end on at once.
func (c *cutContext) AfterFunc(f func()) (stop func() bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := len(c.after)
	c.after = append(c.after, f)
	return func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		was := c.after[i] != nil
		c.after[i] = nil
		return was
	}
}

func (c *cutContext) end(err error) {
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return
	}
	c.err = err
	after := c.after
	c.after = make([]func(), len(after))
	close(c.done)
	c.mu.Unlock()
	for _, f := range after {
		if f != nil {
			f()
		}
	}
}

// cutRunner ends the context at command n: "before" it, "during" it, so that it
// ran but nobody has its answer, or "after" it, when the answer is here.
type cutRunner struct {
	*fakeServer
	ctx  *cutContext
	err  error
	n    int
	when string
	made int
}

func (c *cutRunner) Run(ctx context.Context, cmd Command) (Output, error) {
	c.made++
	if c.made != c.n {
		return c.fakeServer.Run(ctx, cmd)
	}
	if c.when != "before" {
		out, err := c.fakeServer.Run(ctx, cmd)
		c.ctx.end(c.err)
		if c.when == "after" {
			return out, err
		}
	}
	c.ctx.end(c.err)
	return Output{}, context.Cause(ctx)
}

// fullServer holds shared files, a program and two hosts, more than one batch
// of each.
func fullServer(t *testing.T, rsync bool) *fakeServer {
	s := newFakeServer(t, rsync)
	one := newComputer(t, s)
	a, b := one.host("debian"), one.host("windows")
	for i := range 3 {
		write(t, one.file(fmt.Sprintf("memory/m%d.md", i)), "note", 1)
		write(t, filepath.Join(a.ClaudeDir, "projects", "q", fmt.Sprint(i, ".jsonl")), "one\n", 1)
	}
	write(t, one.file("exchange.json"), "{}", 1)
	write(t, one.file("bin/claude-exchange-linux-amd64"), "program", 1)
	write(t, one.file("bin/VERSION"), "1.5.0", 1)
	write(t, one.file("skill/VERSION"), "1.5.0", 1)
	write(t, one.file("skill/claude-exchange/SKILL.md"), "skill", 1)
	one.sync(a)
	one.sync(b)
	return s
}

// missing lists what one side has and the other does not.
func missing(t *testing.T, c *computer) (out []string) {
	here, there := tree(t, c.share), tree(t, c.srv.root)
	for p := range there {
		if v, ok := here[p]; !strings.HasPrefix(p, ".cx-") && (!ok || v != there[p]) {
			out = append(out, "not here: "+p)
		}
	}
	for p := range here {
		if v, ok := there[p]; !strings.HasPrefix(p, ".cx-") && (!ok || v != here[p]) {
			out = append(out, "not there: "+p)
		}
	}
	return compact(out)
}

// A sync that is stopped at any moment never says that it is complete when it
// is not, and the next one brings the rest.
func TestStoppedIsNoSuccess(t *testing.T) {
	old := batchFiles
	batchFiles = 3
	t.Cleanup(func() { batchFiles = old })
	for _, rsync := range []bool{false, true} {
		for _, join := range []bool{true, false} {
			name := map[bool]string{true: "fetch", false: "sync"}[join] + map[bool]string{true: "-rsync", false: "-scp"}[rsync]
			t.Run(name, func(t *testing.T) {
				full := fullServer(t, rsync)
				steps := stopAt(t, full, join, 0, "", nil)
				if steps < 8 {
					t.Fatalf("only %d steps", steps)
				}
				for n := 1; n <= steps; n++ {
					for k, when := range []string{"after", "during", "before"} {
						if n > 1 && (n+k)%3 != 0 && (rsync || testing.Short()) {
							continue // the steps are the same with both methods
						}
						end := context.DeadlineExceeded
						if n > 1 && n%4 == 0 {
							end = context.Canceled
						}
						t.Run(fmt.Sprintf("%s-%d", when, n), func(t *testing.T) {
							t.Parallel()
							stopAt(t, full, join, n, when, end)
						})
					}
				}
			})
		}
	}
}

// stopAt lets another computer join a copy of the server, or sync with it for
// the first time, and stops it at command n; 0 does not stop it. It returns how
// many commands that took.
func stopAt(t *testing.T, full *fakeServer, join bool, n int, when string, end error) int {
	s := &fakeServer{t: t, root: filepath.Join(t.TempDir(), "claude-exchange"), rsync: full.rsync}
	copyTree(t, full.root, s.root)
	two := newComputer(t, s)
	b := two.host("workstation")
	write(t, two.file("memory/mine.md"), "from two", 1)
	write(t, two.file("memory/m0.md"), "another one", 5)
	run := func(ctx context.Context, r Runner) (Result, error) {
		if join {
			return Fetch(ctx, b, Options{Runner: r})
		}
		res, err := Sync(ctx, b, Options{Runner: r, Mirror: mirrorOf(b)})
		if err == nil {
			err = res.Err
		}
		return res, err
	}
	ctx := newCut(t)
	cut := &cutRunner{fakeServer: s, ctx: ctx, err: end, n: n, when: when}
	res, err := run(ctx, cut)
	st, _ := ReadStatus(b)
	left := missing(t, two)
	switch {
	case len(left) > 0 && (err == nil || !st.LastSuccess.IsZero() || !Unfinished(two.share, b.Remote.Target)):
		t.Errorf("%v, result %+v, status %+v; but there is left: %q", err, res, st, left)
	case n == 0 && (err != nil || Unfinished(two.share, b.Remote.Target)):
		t.Errorf("not stopped: %+v, %v", res, err)
	case err != nil && st.LastError == "":
		t.Errorf("the status does not tell of %v", err)
	}
	if asOlder(t, b); join && len(left) > 0 && !Unfinished(two.share, b.Remote.Target) {
		t.Errorf("an earlier version left this state and there is left %q", left)
	}
	if res, err := run(t.Context(), s); err != nil || res.Waiting != 0 || Unfinished(two.share, b.Remote.Target) {
		t.Errorf("the next one: %+v, %v", res, err)
	}
	if left := missing(t, two); len(left) > 0 {
		t.Errorf("after the next one there is left: %q", left)
	}
	wantFile(t, two.file("bin/VERSION"), "1.5.0")
	wantFile(t, two.file("hosts/debian/claude/projects/q/2.jsonl"), "one\n")
	if asOlder(t, b); !join && Unfinished(two.share, b.Remote.Target) {
		t.Error("a host that works with an earlier version counts as unfinished")
	}
	return cut.made
}

// asOlder makes the state file one of 1.4.2, which does not say whether the
// first sync is done.
func asOlder(t *testing.T, env *core.Env) {
	t.Helper()
	path := core.RemoteStatePath(env.ShareRoot, env.Remote.Target)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	var all map[string]any
	if err == nil {
		err = json.Unmarshal(data, &all)
	}
	if err != nil {
		t.Fatal(err)
	}
	delete(all, "unfinished")
	if data, err = json.Marshal(all); err != nil {
		t.Fatal(err)
	}
	write(t, path, string(data), 0)
}

// The time ends while the mirror run works: between two commands.
func TestStoppedBetweenCommands(t *testing.T) {
	for _, end := range []error{context.DeadlineExceeded, context.Canceled} {
		s := newFakeServer(t, false)
		one := newComputer(t, s)
		a := one.host("fedora")
		ctx := newCut(t)
		res, err := Sync(ctx, a, Options{Runner: s, Mirror: func() error {
			err := mirrorOf(a)()
			ctx.end(end)
			return err
		}})
		if err == nil && res.Err == nil {
			t.Errorf("%v: %+v", end, res)
		}
		if st, _ := ReadStatus(a); st.LastError == "" || !st.LastSuccess.IsZero() || strings.Contains(strings.Join(res.Lines(), "\n"), "nothing to do") {
			t.Errorf("%v: status %+v, report %q", end, st, res.Lines())
		}
		one.sync(a)
	}
}

// A lock that is not free, there or here, is no success for a host that joins.
func TestFetchWithALock(t *testing.T) {
	defer func(d time.Duration) { lockWait = d }(lockWait)
	lockWait = time.Second
	s := fullServer(t, false)
	two := newComputer(t, s)
	b := two.host("workstation")
	owner := filepath.Join(s.root, serverLock, "owner")
	write(t, owner, "other-0123456789abcdef x\n", 0)
	if res, err := Fetch(t.Context(), b, Options{Runner: s}); AsError(err) == nil || AsError(err).Kind != KindBusy || !Unfinished(two.share, b.Remote.Target) {
		t.Errorf("with a lock on the server: %+v, %v", res, err)
	}
	wantFile(t, two.file("hosts/debian/claude/CLAUDE.md"), "rules of debian") // that lock is another one
	if err := os.RemoveAll(filepath.Dir(owner)); err != nil {
		t.Fatal(err)
	}

	unlock, err := core.Lock(b.StateDir, remoteLock)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := Fetch(t.Context(), b, Options{Runner: s}); err == nil {
		t.Errorf("with a lock here: %+v", res)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if res, err := Sync(ctx, b, Options{Runner: s, Wait: time.Hour}); !errors.Is(err, mirror.ErrInterrupted) {
		t.Errorf("stopped while it waits for the lock: %+v, %v", res, err)
	}
	unlock()
	if res, err := Fetch(t.Context(), b, Options{Runner: s}); err != nil || Unfinished(two.share, b.Remote.Target) {
		t.Errorf("without a lock: %+v, %v", res, err)
	}
	if left := missing(t, two); len(left) > 0 {
		t.Errorf("there is left: %q", left)
	}
}

// What cannot be read on the server is an error, not an empty server and not a
// host that was removed.
func TestUnreadableHostOnTheServer(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads every folder")
	}
	for _, shut := range []string{"hosts", "hosts/debian", "hosts/debian/.mirror-id", "hosts/debian/host.json"} {
		t.Run(shut, func(t *testing.T) {
			s := fullServer(t, false)
			path := filepath.Join(s.root, shut)
			old, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			known, fresh := newComputer(t, s), newComputer(t, s)
			a, b := known.host("fedora"), fresh.host("workstation")
			known.sync(a)
			if err := os.Chmod(path, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(path, old.Mode().Perm()) })
			res, err := Fetch(t.Context(), b, Options{Runner: s})
			if err == nil || !strings.Contains(err.Error(), "cannot be read") || res.Partial != (shut != "hosts") || !Unfinished(fresh.share, b.Remote.Target) {
				t.Errorf("fetch: %+v, %v", res, err)
			}
			if fix := Fixes(err); !strings.Contains(fix, "readable for the login on the server") || strings.Contains(err.Error()+fix, "next sync") {
				t.Errorf("the advice for %v: %q", err, fix)
			}
			if shut != "hosts" {
				wantFile(t, fresh.file("hosts/windows/claude/CLAUDE.md"), "rules of windows")
				if entries, _ := os.ReadDir(fresh.file("hosts/debian")); len(entries) == 0 {
					t.Error("the name debian looks free")
				}
			}
			wantFile(t, fresh.file("memory/m0.md"), "note") // the rest goes on
			if res, err := known.try(a); err != nil || res.Err == nil || strings.Contains(strings.Join(res.Notes, "\n"), "removed") {
				t.Errorf("sync: %+v, %v", res, err)
			}
			if err := os.Chmod(path, old.Mode().Perm()); err != nil {
				t.Fatal(err)
			}
			known.sync(a)
			if _, err := Fetch(t.Context(), b, Options{Runner: s}); err != nil || len(missing(t, fresh)) > 0 {
				t.Errorf("readable again: %v, left %q", err, missing(t, fresh))
			}
			wantGone(t, fresh.file("hosts/debian/"+takenFile))
		})
	}
}

// A list without its end is an error, not a short list.
func TestListCutShort(t *testing.T) {
	s := fullServer(t, false)
	for _, list := range []string{"area memory", "program bin", "files"} {
		two := newComputer(t, s)
		b := two.host("workstation")
		r := editRunner{s, func(line string) bool { return strings.HasSuffix(line, " "+list) }}
		if res, err := Fetch(t.Context(), b, Options{Runner: r}); err == nil || !strings.Contains(err.Error(), "cut short") {
			t.Errorf("%s: %+v, %v", list, res, err)
		}
		if _, err := Fetch(t.Context(), b, Options{Runner: s}); err != nil || len(missing(t, two)) > 0 {
			t.Errorf("%s: the next one: %v, left %q", list, err, missing(t, two))
		}
	}
}

// editRunner loses the lines of an answer from the one after a line that at
// names to the end of that list.
type editRunner struct {
	*fakeServer
	at func(line string) bool
}

func (e editRunner) Run(ctx context.Context, c Command) (Output, error) {
	out, err := e.fakeServer.Run(ctx, c)
	var keep []string
	lost := false
	for _, l := range strings.SplitAfter(string(out.Stdout), "\n") {
		if !lost {
			keep = append(keep, l)
		}
		plain := strings.TrimSuffix(l, "\n")
		lost = (lost || e.at(plain)) && !strings.Contains(plain, " end ")
	}
	out.Stdout = []byte(strings.Join(keep, ""))
	return out, err
}

// Another computer changes a host between the two looks at it.
func TestHostChangesDuringTheSync(t *testing.T) {
	s := newFakeServer(t, false)
	one, two := newComputer(t, s), newComputer(t, s)
	a, b := one.host("fedora"), two.host("debian")
	one.sync(a)
	two.sync(b)
	// two gets a newer state of fedora by hand, and the server a still newer
	// one while two is about to send that.
	id := two.file("hosts/fedora/.mirror-id")
	line, err := os.ReadFile(id)
	if err != nil {
		t.Fatal(err)
	}
	word, gen := core.ParseMirrorID(strings.TrimSpace(string(line)))
	write(t, id, fmt.Sprintf("%s %d\n", word, gen+1), 0)
	first := true
	s.hook = func(_ int, _ Command, after bool) error {
		if after && first {
			first = false
			write(t, filepath.Join(s.root, "hosts/fedora/.mirror-id"), fmt.Sprintf("%s %d\n", word, gen+2), 0)
		}
		return nil
	}
	res, err := two.try(b)
	s.hook = nil
	if err != nil || res.Err != nil || !strings.Contains(res.Held, "changed the host fedora") {
		t.Errorf("sync = %+v, %v", res, err)
	}
	if st, _ := ReadStatus(b); st.LastError == "" {
		t.Errorf("status = %+v", st)
	}
	two.sync(b)
	wantFile(t, id, fmt.Sprintf("%s %d\n", word, gen+2))
}

// A mirror without its host.json cannot be sent, and the sync says so.
func TestMirrorWithoutHostJSON(t *testing.T) {
	s := newFakeServer(t, false)
	one := newComputer(t, s)
	a := one.host("fedora")
	write(t, one.file("hosts/other/.mirror-id"), "0123456789abcdef 3\n", 0)
	write(t, one.file("hosts/other/claude/CLAUDE.md"), "x", 1)
	res, err := one.try(a)
	if err != nil || res.Err == nil || !strings.Contains(res.Err.Error(), "the host other is not sent") {
		t.Errorf("sync = %+v, %v", res, err)
	}
	wantFile(t, filepath.Join(s.root, "hosts/fedora/claude/CLAUDE.md"), "rules of fedora")
}

// Files that changed during the sync are in the report and in the status.
func TestLateFilesAreTold(t *testing.T) {
	s := newFakeServer(t, false)
	one, two := newComputer(t, s), newComputer(t, s)
	a, b := one.host("fedora"), two.host("debian")
	write(t, one.file("memory/a.md"), "a", 1)
	one.sync(a)
	s.hook = func(_ int, c Command, after bool) error {
		if after && c.Name == "scp" {
			s.hook = nil
			write(t, two.file("memory/a.md"), "written meanwhile", 9)
		}
		return nil
	}
	res, err := Fetch(t.Context(), b, Options{Runner: s})
	text := strings.Join(res.Lines(), "\n")
	if err != nil || len(res.Late) != 1 || !strings.Contains(text, "1 file changed during the sync") || !Unfinished(two.share, b.Remote.Target) {
		t.Errorf("fetch = %+v, %v\n%s", res, err, text)
	}
	if got := Summary(b); !strings.Contains(got, "1 file changed during that sync; the next one looks again.") {
		t.Errorf("summary = %q", got)
	}
	two.sync(b)
	if got := Summary(b); strings.Contains(got, "changed during") || Unfinished(two.share, b.Remote.Target) {
		t.Errorf("summary = %q", got)
	}
}

// Two builds of one version: neither is sent, and a deploy must know.
func TestSameBuild(t *testing.T) {
	s := fullServer(t, false)
	one := newComputer(t, s)
	a := one.host("fedora")
	one.sync(a)
	check := func(what string, want bool) {
		t.Helper()
		res, err := Sync(t.Context(), a, Options{Runner: s, CompareProgram: true})
		if err != nil || res.Err != nil || res.SameBuild != want {
			t.Errorf("%s: %+v, %v", what, res, err)
		}
	}
	program := one.file("bin/claude-exchange-linux-amd64")
	check("the same", true)
	write(t, program, "PROGRAM", 1)
	check("another build", false)
	write(t, program, "a longer one", 1)
	check("another size", false)
	write(t, program, "program", 1)
	if os.Getuid() != 0 {
		there := filepath.Join(s.root, "bin/claude-exchange-linux-amd64")
		if err := os.Chmod(there, 0); err != nil {
			t.Fatal(err)
		}
		if res, _ := Sync(t.Context(), a, Options{Runner: s, CompareProgram: true}); res.SameBuild || res.Err == nil {
			t.Errorf("a program that cannot be read: %+v", res)
		}
		if err := os.Chmod(there, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write(t, one.file("bin/VERSION"), "1.6.0", 1)
	write(t, one.file("skill/VERSION"), "1.6.0", 1)
	check("sent", true)
	res, err := Sync(t.Context(), a, Options{Runner: scriptRunner{s, noSums}, CompareProgram: true})
	if err != nil || res.SameBuild || !res.OtherBuild || !strings.Contains(strings.Join(res.Notes, "\n"), "no program for checksums") {
		t.Errorf("a server that cannot compare: %+v, %v", res, err)
	}
}

// chmod changes a file or folder until the test ends.
func chmod(t *testing.T, path string, mode os.FileMode) (back func()) {
	t.Helper()
	old, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	back = func() { os.Chmod(path, old.Mode().Perm()) }
	t.Cleanup(back)
	return back
}

// noSuccess checks that a sync has an error with this text and that its status
// says so too.
func noSuccess(t *testing.T, env *core.Env, res Result, err error, kind Kind, text string) {
	t.Helper()
	if err != nil || AsError(res.Err) == nil || AsError(res.Err).Kind != kind || !strings.Contains(res.Err.Error(), text) || len(res.Late) != 0 {
		t.Errorf("sync = %+v, %v; want %s with %q", res, err, kind, text)
	}
	if st, _ := ReadStatus(env); st.LastError == "" || !st.LastSuccess.Before(st.LastTry) {
		t.Errorf("status = %+v", st)
	}
}

// A folder on the server that cannot be written is no file that changed during
// the sync. The rest goes on.
func TestServerFolderNotWritable(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes everywhere")
	}
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one, two := newComputer(t, s), newComputer(t, s)
		a, b := one.host("fedora"), two.host("debian")
		for _, f := range []string{"changed", "deleted", "both"} {
			write(t, one.file("memory/"+f+".md"), f, 1)
		}
		one.sync(a)
		two.sync(b)
		write(t, two.file("memory/both.md"), "from two", 5)
		two.sync(b)
		write(t, one.file("memory/both.md"), "from one", 6)
		write(t, one.file("memory/changed.md"), "changed since", 6)
		write(t, one.file("memory/new.md"), "new", 6)
		remove(t, one.file("memory/deleted.md"))
		write(t, one.file("handoffs/h.md"), "goes on", 6)
		back := chmod(t, filepath.Join(s.root, "memory"), 0o500)
		res, err := one.try(a)
		noSuccess(t, a, res, err, KindServer, "4 files could not be synced (server nas: ")
		wantFile(t, filepath.Join(s.root, "handoffs/h.md"), "goes on")
		if len(res.Hosts) == 0 {
			t.Error("the host was not sent")
		}
		back()
		one.sync(a)
		if left := missing(t, one); len(left) > 0 {
			t.Errorf("there is left: %q", left)
		}
	})
}

// scriptRunner puts a line before every script for the server.
type scriptRunner struct {
	*fakeServer
	line string
}

func (r scriptRunner) Run(ctx context.Context, c Command) (Output, error) {
	if c.Name == "ssh" {
		c.Stdin = append([]byte(r.line+"\n"), c.Stdin...)
	}
	return r.fakeServer.Run(ctx, c)
}

// A server that gets full while it changes its files is full.
func TestServerFullDuringTheSteps(t *testing.T) {
	s := newFakeServer(t, false)
	one, two := newComputer(t, s), newComputer(t, s)
	a, b := one.host("fedora"), two.host("debian")
	write(t, one.file("memory/m.md"), "first", 1)
	one.sync(a)
	two.sync(b)
	write(t, two.file("memory/m.md"), "from two", 5)
	two.sync(b)
	write(t, one.file("memory/m.md"), "from one", 6)
	full := scriptRunner{s, `cp() { echo "cp: write error: No space left on device" >&2; return 1; }`}
	res, err := Sync(t.Context(), a, Options{Runner: full, Mirror: mirrorOf(a)})
	noSuccess(t, a, res, err, KindFull, "no space left")
	wantFile(t, filepath.Join(s.root, "memory/m.md"), "from two")
	one.sync(a)
	if left := missing(t, one); len(left) > 0 {
		t.Errorf("there is left: %q", left)
	}
}

// The shell of the server does not always say why it could not write a file.
func TestServerFullWithoutAWord(t *testing.T) {
	s := newFakeServer(t, true)
	one := newComputer(t, s)
	a := one.host("fedora")
	df := func(free string) string {
		return `df() { echo "Filesystem 1024-blocks Used Available Capacity Mounted on"; echo "/dev/sda1 100 100 ` + free + ` /big disk"; }
mkdir() { case $1 in .cx-lock*) return 1 ;; esac; command mkdir "$@"; }`
	}
	res, err := Sync(t.Context(), a, Options{Runner: scriptRunner{s, df("0 100%")}, Mirror: mirrorOf(a)})
	noSuccess(t, a, res, err, KindFull, "no space left")
	res, err = Sync(t.Context(), a, Options{Runner: scriptRunner{s, df("20 80%")}, Mirror: mirrorOf(a)})
	noSuccess(t, a, res, err, KindServer, "cannot write .cx-lock")
	one.sync(a)
}

// One file that cannot be read, on either side, is no refused login and no file
// that changed; the others arrive.
func TestUnreadableFile(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads every file")
	}
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one := newComputer(t, s)
		a := one.host("fedora")
		one.sync(a)
		write(t, filepath.Join(s.root, "memory/there.md"), "there", 1)
		write(t, filepath.Join(s.root, "memory/fine.md"), "fine", 1)
		back := chmod(t, filepath.Join(s.root, "memory/there.md"), 0)
		res, err := one.try(a)
		noSuccess(t, a, res, err, KindServer, "1 file could not be synced")
		wantFile(t, one.file("memory/fine.md"), "fine")
		if text := strings.Join(res.Lines(), "\n"); !strings.Contains(text, "there.md") || !strings.Contains(text, "ermission denied") || !strings.Contains(text, readThere) {
			t.Errorf("there: %s", text)
		}
		back()
		one.sync(a)

		// A sync that broke left an older version of the file on the server.
		write(t, one.file("memory/here.md"), "older", 5)
		s.hook = func(_ int, c Command, after bool) error {
			if after && c.Name != "ssh" {
				return errors.New("broken")
			}
			return nil
		}
		if res, err := one.try(a); err != nil || res.Err == nil {
			t.Errorf("the broken sync = %+v, %v", res, err)
		}
		s.hook = nil
		write(t, one.file("memory/here.md"), "newer", 6)
		write(t, one.file("memory/too.md"), "too", 6)
		back = chmod(t, one.file("memory/here.md"), 0)
		res, err = one.try(a)
		noSuccess(t, a, res, err, KindServer, "1 file could not be synced")
		if text := strings.Join(res.Lines(), "\n"); !strings.Contains(text, "here.md") || !strings.Contains(text, readHere) {
			t.Errorf("here: %s", text)
		}
		wantFile(t, filepath.Join(s.root, "memory/too.md"), "too")
		wantGone(t, filepath.Join(s.root, "memory/here.md"))
		back()
		one.sync(a)
		wantFile(t, filepath.Join(s.root, "memory/here.md"), "newer")
	})
}

// A program whose version cannot be read does not count as none: an older one
// would replace it, and a host that joins would get none without a word.
func TestUnreadableVersion(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads every file")
	}
	s := fullServer(t, false)
	one := newComputer(t, s)
	a := one.host("fedora")
	back := chmod(t, filepath.Join(s.root, "bin/VERSION"), 0)
	res, err := one.try(a)
	noSuccess(t, a, res, err, KindServer, "the folder bin on server nas cannot be read completely")
	for p, text := range map[string]string{"bin/VERSION": "1.4.9", "bin/claude-exchange-linux-amd64": "older", "skill/VERSION": "1.4.9", "skill/claude-exchange/SKILL.md": "older"} {
		write(t, one.file(p), text, 1)
	}
	res, err = one.try(a)
	noSuccess(t, a, res, err, KindServer, "the folder bin on server nas cannot be read completely")
	back()
	wantFile(t, filepath.Join(s.root, "bin/VERSION"), "1.5.0")
	one.sync(a)
	wantFile(t, one.file("bin/VERSION"), "1.5.0")

	back = chmod(t, one.file("bin/VERSION"), 0)
	if res, err = one.try(a); err != nil || res.Err == nil || !strings.Contains(res.Err.Error(), "bin/VERSION") {
		t.Errorf("unreadable here: %+v, %v", res, err)
	}
	back()
	one.sync(a)
}

// noSums are the commands of a server that has no program for checksums.
const noSums = `command() { case $2 in sha*|openssl) return 1 ;; esac; }`

// Without checksums on the server, files that rsync brought still count, and an
// older one of the same size and time does not.
func TestPartialRsyncWithoutChecksums(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads every file")
	}
	s := newFakeServer(t, true)
	r := scriptRunner{s, noSums}
	one := newComputer(t, s)
	a := one.host("fedora")
	one.sync(a)
	write(t, one.file("memory/here.md"), "older", 5)
	s.hook = func(_ int, c Command, after bool) error {
		if after && c.Name == "rsync" {
			return errors.New("broken")
		}
		return nil
	}
	if res, err := one.try(a); err != nil || res.Err == nil {
		t.Errorf("the broken sync = %+v, %v", res, err)
	}
	s.hook = nil
	stages, _ := filepath.Glob(filepath.Join(s.root, ".cx-stage-*/in/memory/here.md"))
	if len(stages) != 1 {
		t.Fatalf("the broken sync left %q", stages)
	}
	write(t, one.file("memory/here.md"), "newer", 5)
	write(t, one.file("memory/too.md"), "too", 6)
	back := chmod(t, one.file("memory/here.md"), 0)
	res, err := Sync(t.Context(), a, Options{Runner: r, Mirror: mirrorOf(a)})
	noSuccess(t, a, res, err, KindServer, "1 file could not be synced")
	wantFile(t, filepath.Join(s.root, "memory/too.md"), "too")
	wantGone(t, filepath.Join(s.root, "memory/here.md"))
	back()
	one.sync(a)
	wantFile(t, filepath.Join(s.root, "memory/here.md"), "newer")
}

// badDisk is a server where the files that hold "bad" break off while they are
// read, which shows only when all of a file is read.
type badDisk struct{ *fakeServer }

func (b badDisk) Run(ctx context.Context, c Command) (Output, error) {
	const cat = `cat() {
	if [ $# -gt 0 ]; then /bin/cat "$@"; return; fi
	x=$(/bin/cat; echo .)
	case $x in bad*) echo "cat: read error: Input/output error" >&2; return 1 ;; esac
	printf %s "${x%.}"
}`
	if slices.Contains(c.Args, "-O") {
		return Output{Code: 1, Stderr: "unknown option -- O"}, nil
	}
	out, err := scriptRunner{b.fakeServer, cat}.Run(ctx, c)
	if c.Name == "scp" && err == nil {
		from := strings.TrimPrefix(c.Args[len(c.Args)-2], "nas:")
		files, _ := filepath.Glob(filepath.Join(from, "*"))
		for _, f := range files {
			if data, _ := os.ReadFile(f); string(data) == "bad" {
				out.Code, out.Stderr = 1, "scp: "+f+": Input/output error"
			}
		}
	}
	return out, err
}

// A file that scp cannot read to its end does not hold up the others either.
func TestScpBadFile(t *testing.T) {
	s := newFakeServer(t, false)
	one := newComputer(t, s)
	a := one.host("fedora")
	one.sync(a)
	write(t, filepath.Join(s.root, "memory/there.md"), "bad", 1)
	write(t, filepath.Join(s.root, "memory/fine.md"), "fine", 1)
	res, err := Sync(t.Context(), a, Options{Runner: badDisk{s}, Mirror: mirrorOf(a)})
	noSuccess(t, a, res, err, KindServer, "1 file could not be synced (server nas: cat: read error")
	wantFile(t, one.file("memory/fine.md"), "fine")
	wantGone(t, one.file("memory/there.md"))
	one.sync(a)
	wantFile(t, one.file("memory/there.md"), "bad")
}

// What earlier versions wrote tells whether the first sync was finished.
func TestUnfinishedByAnEarlierVersion(t *testing.T) {
	const token = `"token":"0123456789abcdef"`
	const others = `"debian":{"fetched":true,"id":"0123456789abcdef","gen":3}`
	for _, tt := range []struct {
		name, state string
		want        bool
	}{
		{"broken before the shared files", `"files":{}`, true},
		{"broken before the hosts", token, true},
		{"broken in a host", token + `,"hosts":{"fedora":{"id":"0123456789abcdef","gen":1},"debian":{"fetched":true}}`, true},
		{"broken between two hosts", token + `,"hosts":{` + others + `}`, true},
		{"works", token + `,"hosts":{"fedora":{"id":"0123456789abcdef","gen":1},` + others + `}`, false},
		{"works with a host without an id", token + `,"hosts":{"fedora":{"id":"0123456789abcdef","gen":1},"seeded":{"fetched":true}}`, false},
		{"1.4.3, broken", token + `,"unfinished":true,"hosts":{"fedora":{"id":"0123456789abcdef","gen":1}}`, true},
		{"done before any host was there", token + `,"unfinished":false`, false},
	} {
		s := newFakeServer(t, false)
		one := newComputer(t, s)
		target := s.env("fedora", one.share).Remote.Target
		write(t, one.file("hosts/seeded/host.json"), `{"host":"seeded"}`, 0)
		write(t, core.RemoteStatePath(one.share, target), fmt.Sprintf(`{"version":1,"target":%q,"client":"0123456789abcdef",%s}`, target, tt.state), 0)
		if got := Unfinished(one.share, target); got != tt.want {
			t.Errorf("%s: unfinished = %v", tt.name, got)
		}
	}
}

// A file that is deleted right before its transfer is no error.
func TestFileGoneBeforeTheTransfer(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one := newComputer(t, s)
		a := one.host("fedora")
		one.sync(a)
		for i, root := range []string{one.share, s.root} {
			name := fmt.Sprintf("memory/gone%d.md", i)
			write(t, filepath.Join(root, name), "x", 5)
			write(t, filepath.Join(root, fmt.Sprintf("memory/stays%d.md", i)), "stays", 5)
			s.hook = func(_ int, c Command, after bool) error {
				// Before rsync, or the script that puts files together for scp.
				if list := string(c.Stdin); !after && (c.Name == "scp" || strings.Contains(list, name)) && !strings.Contains(list, "word \"$NEW") {
					s.hook = nil
					os.Remove(filepath.Join(root, name))
				}
				return nil
			}
			res, err := one.try(a)
			if err != nil || res.Err != nil || s.hook != nil {
				t.Errorf("%s: %+v, %v", name, res, err)
			}
			if late := len(res.Late) == 1 && res.Late[0] == name; !late && (i == 1 || s.rsync) {
				t.Errorf("%s: late = %q", name, res.Late)
			}
			s.hook = nil
			one.sync(a)
			if left := missing(t, one); len(left) > 0 {
				t.Errorf("%s: there is left: %q", name, left)
			}
		}
	})
}
