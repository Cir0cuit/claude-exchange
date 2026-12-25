//go:build !windows

package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/bank"
	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/mirror"
)

// fakeServer runs what would go over ssh in a folder of its own on this
// computer: the same scripts with the same sh, scp as a plain copy and rsync
// between two local folders.
type fakeServer struct {
	t     *testing.T
	root  string // the exchange "on the server"
	rsync bool   // the server and this host have rsync
	noNet bool   // every connection fails
	// hook is called before and after every command; an error breaks it
	// there, as a lost connection does.
	hook  func(n int, c Command, after bool) error
	calls []string
}

func (s *fakeServer) Has(name string) bool { return name != "rsync" || s.rsync }

func (s *fakeServer) Run(ctx context.Context, c Command) (Output, error) {
	s.calls = append(s.calls, c.Name)
	lost := Output{Code: 255, Stderr: "ssh: connect to host nas port 22: Connection timed out"}
	if s.noNet {
		return lost, nil
	}
	n := len(s.calls)
	if s.hook != nil {
		if err := s.hook(n, c, false); err != nil {
			return lost, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return Output{}, context.Cause(ctx)
	}
	i := slices.Index(c.Args, "--")
	args := slices.Clone(c.Args[i+1:])
	for k, a := range args {
		args[k] = strings.TrimPrefix(a, "nas:")
	}
	var cmd *exec.Cmd
	switch c.Name {
	case "ssh":
		if !reflect.DeepEqual(args, []string{"nas", "env", "LC_ALL=C", "sh", "-s"}) {
			s.t.Errorf("ssh got %q", args)
		}
		cmd = exec.Command(args[1], args[2:]...)
		c.Stdin = append([]byte("sync() { :; }\n"), c.Stdin...) // slow on a busy computer
		if !s.rsync {
			// Not all of PATH: a server without rsync.
			c.Stdin = append([]byte("command() { case $2 in rsync) return 1;; *) return 0;; esac; }\n"), c.Stdin...)
		}
	case "scp":
		cmd = exec.Command("cp", "-r", "-p", "--", args[0], args[1])
	case "rsync":
		opts := slices.Clone(c.Args[:i])
		if k := slices.Index(opts, "-e"); k >= 0 {
			opts = slices.Delete(opts, k, k+2)
		}
		cmd = exec.Command("rsync", append(append(opts, "--"), args...)...)
	}
	cmd.Stdin = bytes.NewReader(c.Stdin)
	cmd.Dir = s.t.TempDir()
	var out, msg bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &msg
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return Output{}, err
	}
	if s.hook != nil {
		if err := s.hook(n, c, true); err != nil {
			return lost, nil
		}
	}
	return Output{Stdout: append([]byte("Welcome to nas\n"), out.Bytes()...), Stderr: msg.String(), Code: cmd.ProcessState.ExitCode()}, nil
}

// computer is one folder exchange with the hosts that use it.
type computer struct {
	t     *testing.T
	share string
	srv   *fakeServer
	home  string // the path of every home folder here while it syncs, see alike
}

// alike gives the computers the same path for the home folder.
func alike(t *testing.T, computers ...*computer) {
	home := filepath.Join(t.TempDir(), "alex")
	for _, c := range computers {
		c.home = home
	}
}

func newFakeServer(t *testing.T, rsync bool) *fakeServer {
	t.Helper()
	if _, err := exec.LookPath("rsync"); rsync && err != nil {
		t.Skip("no rsync here")
	}
	s := &fakeServer{t: t, root: filepath.Join(t.TempDir(), "claude-exchange"), rsync: rsync}
	env := s.env("setup", filepath.Join(t.TempDir(), "nowhere"))
	if joined, err := Create(t.Context(), env, Options{Runner: s}); err != nil || joined {
		t.Fatalf("Create = %v, %v", joined, err)
	}
	return s
}

func (s *fakeServer) env(host, share string) *core.Env {
	home := filepath.Join(filepath.Dir(share), "home-"+host)
	target, err := core.ParseTarget("nas:" + s.root)
	if err != nil {
		s.t.Fatal(err)
	}
	return &core.Env{
		Host: host, OS: "linux", Home: home, Isolated: true,
		ConfigDir: filepath.Join(home, "config"), StateDir: filepath.Join(home, "state"),
		ClaudeDir: filepath.Join(home, ".claude"), ClaudeJSON: filepath.Join(home, ".claude.json"),
		ScratchDirs: []string{filepath.Join(home, "scratch")}, ShareRoot: share,
		Remote: core.Remote{Target: target, Method: core.MethodAuto},
	}
}

func newComputer(t *testing.T, s *fakeServer) *computer {
	t.Helper()
	c := &computer{t: t, share: filepath.Join(t.TempDir(), "exchange"), srv: s}
	write(t, filepath.Join(c.share, core.MarkerFile), "1", 0)
	return c
}

// host is an install that uses the computer's exchange, with some data.
func (c *computer) host(name string) *core.Env {
	env := c.srv.env(name, c.share)
	write(c.t, filepath.Join(env.ClaudeDir, "CLAUDE.md"), "rules of "+name, 0)
	write(c.t, filepath.Join(env.ClaudeDir, "projects", "p", name+".jsonl"), "{\"host\":\""+name+"\"}\n", 0)
	return env
}

func (c *computer) sync(env *core.Env) Result {
	c.t.Helper()
	res, err := c.try(env)
	if err != nil {
		c.t.Fatalf("sync of %s: %v", env.Host, err)
	}
	if res.Err != nil {
		c.t.Fatalf("sync of %s with the server: %v", env.Host, res.Err)
	}
	if res.Waiting != 0 {
		c.t.Errorf("sync of %s leaves %d changes waiting", env.Host, res.Waiting)
	}
	return res
}

func (c *computer) try(env *core.Env) (Result, error) { return c.run(env, false) }

// take is the sync of "claude-exchange install --host NAME".
func (c *computer) take(env *core.Env) (Result, error) { return c.run(env, true) }

func (c *computer) run(env *core.Env, takeOver bool) (Result, error) {
	if c.home != "" {
		os.Remove(c.home)
		if err := os.Symlink(env.Home, c.home); err != nil {
			c.t.Fatal(err)
		}
		here := *env
		here.Home, here.ClaudeDir = c.home, filepath.Join(c.home, ".claude")
		env = &here
	}
	return Sync(context.Background(), env, Options{Runner: c.srv, TakeOver: takeOver, Mirror: func() error {
		_, err := mirror.Run(env, mirror.Options{TakeOver: takeOver})
		return err
	}})
}

// epoch plus min minutes is the time of a file; 0 keeps the present.
var epoch = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func write(t *testing.T, path, content string, min int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if min != 0 {
		mt := epoch.Add(time.Duration(min) * time.Minute)
		if err := os.Chtimes(path, mt, mt); err != nil {
			t.Fatal(err)
		}
	}
}

func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

// tree reads the files below dir, without what belongs to one side only.
// host.json is left out: it holds the time of the last run.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if d.IsDir() {
			switch rel {
			case ".remote", trashDir, core.LocksDir, tmpDir:
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() == "host.json" || d.Name() == areaMark || generated[filepath.ToSlash(rel)] {
			return nil
		}
		data, err := os.ReadFile(p)
		out[filepath.ToSlash(rel)] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func wantSame(t *testing.T, what string, a, b map[string]string) {
	t.Helper()
	for _, p := range sortedKeys(a) {
		if v, ok := b[p]; !ok {
			t.Errorf("%s: %s is only on the first side", what, p)
		} else if v != a[p] {
			t.Errorf("%s: %s is %.60q and %.60q", what, p, a[p], v)
		}
	}
	for _, p := range sortedKeys(b) {
		if _, ok := a[p]; !ok {
			t.Errorf("%s: %s is only on the second side", what, p)
		}
	}
}

func wantFile(t *testing.T, path, content string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Errorf("%v", err)
	} else if string(data) != content {
		t.Errorf("%s = %q, want %q", path, data, content)
	}
}

func wantGone(t *testing.T, path string) {
	t.Helper()
	if core.Exists(path) {
		t.Errorf("%s is still there", path)
	}
}

// eachMethod runs a test over scp and over rsync.
func eachMethod(t *testing.T, test func(t *testing.T, s *fakeServer)) {
	for _, rsync := range []bool{false, true} {
		name := "scp"
		if rsync {
			name = "rsync"
		}
		t.Run(name, func(t *testing.T) { test(t, newFakeServer(t, rsync)) })
	}
}

func TestFirstSyncEmptyServer(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		c := newComputer(t, s)
		a := c.host("fedora")
		write(t, filepath.Join(c.share, "memory", "note.md"), "---\nname: note\ndescription: d\n---\nx\n", 1)
		write(t, filepath.Join(c.share, "tools", "t o'ol", "-run é.sh"), "echo", 1)
		if err := os.Chmod(filepath.Join(c.share, "tools", "t o'ol", "-run é.sh"), 0o777); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(c.share, "tools", "INDEX.md"), "generated", 1)
		write(t, filepath.Join(c.share, "bin", "claude-exchange-linux-amd64"), "program", 1)
		write(t, filepath.Join(c.share, "bin", "VERSION"), "1.4.0\n", 1)
		write(t, filepath.Join(c.share, "skill", "VERSION"), "1.4.0\n", 1)
		write(t, filepath.Join(c.share, "skill", "claude-exchange", "SKILL.md"), "skill", 1)
		res := c.sync(a)
		if res.Program != "sent claude-exchange 1.4.0" || !reflect.DeepEqual(res.Hosts, []string{"sent fedora"}) {
			t.Errorf("result = %+v", res)
		}
		here := tree(t, c.share)
		wantSame(t, "both sides", here, tree(t, s.root))
		wantGone(t, filepath.Join(s.root, "tools", "INDEX.md"))
		for p, mode := range map[string]fs.FileMode{
			"hosts/fedora": 0o700, "hosts/fedora/claude/CLAUDE.md": 0o600, "hosts/fedora/.mirror-id": 0o600, "hosts/fedora/host.json": 0o600,
			"memory/note.md": 0o600, "tools/t o'ol/-run é.sh": 0o700, "tools/t o'ol": 0o700, "bin/claude-exchange-linux-amd64": 0o700, "bin/VERSION": 0o600,
		} {
			if st, err := os.Stat(filepath.Join(s.root, p)); err != nil || st.Mode().Perm() != mode {
				t.Errorf("mode of %s = %v, %v; want %v", p, st.Mode(), err, mode)
			}
		}

		// Nothing to do: one connection, no write on either side.
		before := tree(t, filepath.Dir(s.root))
		s.calls = nil
		res = c.sync(a)
		if len(s.calls) != 1 || res.Sent+res.Fetched+res.Removed != 0 {
			t.Errorf("a sync without changes made the calls %v: %+v", s.calls, res)
		}
		wantSame(t, "no change", before, tree(t, filepath.Dir(s.root)))
		if left, _ := filepath.Glob(filepath.Join(s.root, ".cx-*")); len(left) != 2 { // .cx-root, .cx-tmp
			t.Errorf("left on the server: %v", left)
		}
		if left, _ := filepath.Glob(filepath.Join(c.share, ".cx-*")); len(left) != 1 {
			t.Errorf("left here: %v", left)
		}
		st, ok := ReadStatus(a)
		if !ok || st.LastError != "" || st.LastSuccess.IsZero() || st.Waiting != 0 || st.Method != res.Method {
			t.Errorf("status = %+v, %v", st, ok)
		}
	})
}

func TestTwoComputers(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one, two := newComputer(t, s), newComputer(t, s)
		a, b := one.host("fedora"), two.host("windows")
		write(t, filepath.Join(one.share, "memory", "a.md"), "a1", 1)
		write(t, filepath.Join(one.share, "memory", "del.md"), "x", 1)
		write(t, filepath.Join(one.share, "exchange.json"), "{}", 1)
		write(t, filepath.Join(two.share, "memory", "b.md"), "b1", 1)
		one.sync(a)
		two.sync(b)
		one.sync(a)
		wantSame(t, "after the first round", tree(t, one.share), tree(t, two.share))
		wantSame(t, "server", tree(t, one.share), tree(t, s.root))
		if data, _ := os.ReadFile(filepath.Join(two.share, "memory", "MEMORY.md")); !strings.Contains(string(data), "a.md") {
			t.Errorf("the index was not written again: %q", data)
		}

		// One side changes, the other deletes; both change one file; a
		// setting that is gone goes away in the other's copy of the mirror.
		write(t, filepath.Join(one.share, "memory", "a.md"), "a2 longer", 10)
		remove(t, filepath.Join(two.share, "memory", "del.md"))
		write(t, filepath.Join(one.share, "memory", "b.md"), "from one", 20)
		write(t, filepath.Join(two.share, "memory", "b.md"), "from two!", 30)
		write(t, filepath.Join(a.ClaudeDir, "agents", "x.md"), "agent", 1)
		one.sync(a)
		res := two.sync(b)
		copyName := ".conflicts/memory/b.md.server.20260301-122000"
		if !reflect.DeepEqual(res.Conflicts, []string{copyName}) {
			t.Errorf("conflicts = %v", res.Conflicts)
		}
		one.sync(a)
		wantSame(t, "after the second round", tree(t, one.share), tree(t, two.share))
		wantSame(t, "server", tree(t, one.share), tree(t, s.root))
		wantFile(t, filepath.Join(two.share, "memory", "a.md"), "a2 longer")
		wantFile(t, filepath.Join(one.share, "memory", "b.md"), "from two!")
		wantFile(t, filepath.Join(one.share, copyName), "from one")
		wantGone(t, filepath.Join(one.share, "memory", "del.md"))
		if m, _ := filepath.Glob(filepath.Join(one.share, trashDir, "*", "*", "memory", "del.md")); len(m) != 1 {
			t.Errorf("the deleted file is not in the trash: %v", m)
		}
		if st, _ := ReadStatus(b); !reflect.DeepEqual(st.Conflicts, []string{copyName}) {
			t.Errorf("status names %v", st.Conflicts)
		}
		wantFile(t, filepath.Join(two.share, "hosts", "fedora", "claude", "agents", "x.md"), "agent")

		remove(t, filepath.Join(a.ClaudeDir, "agents", "x.md"))
		remove(t, filepath.Join(a.ClaudeDir, "projects", "p", "fedora.jsonl"))
		if err := os.RemoveAll(filepath.Join(two.share, ".conflicts")); err != nil { // dealt with
			t.Fatal(err)
		}
		one.sync(a)
		two.sync(b)
		one.sync(a)
		wantGone(t, filepath.Join(two.share, "hosts", "fedora", "claude", "agents", "x.md"))
		wantFile(t, filepath.Join(two.share, "hosts", "fedora", "claude", "projects", "p", "fedora.jsonl"), "{\"host\":\"fedora\"}\n")
		wantGone(t, filepath.Join(one.share, copyName))
		wantSame(t, "at the end", tree(t, one.share), tree(t, two.share))
	})
}

func TestInboxLogsAreMerged(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one, two := newComputer(t, s), newComputer(t, s)
		a, b := one.host("fedora"), two.host("debian")
		src := filepath.Join(t.TempDir(), "a.txt")
		write(t, src, "a", 1)
		src2 := filepath.Join(t.TempDir(), "b.txt")
		write(t, src2, "b", 1)
		one.sync(a)
		two.sync(b)
		if _, err := bank.InboxPut(a, "windows", []string{src}, "first", false); err != nil {
			t.Fatal(err)
		}
		if _, err := bank.InboxPut(b, "windows", []string{src2}, "second", false); err != nil {
			t.Fatal(err)
		}
		one.sync(a)
		if res := two.sync(b); len(res.Conflicts) != 0 {
			t.Errorf("conflicts = %v", res.Conflicts)
		}
		one.sync(a)
		list, err := bank.InboxList(a, "windows")
		if err != nil || len(list) != 2 || list[0].From == "" || list[1].From == "" {
			t.Errorf("inbox = %+v, %v", list, err)
		}
		wantSame(t, "both", tree(t, one.share), tree(t, two.share))
	})
}

func TestThreeHostsOnOnePartition(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		laptop, desk := newComputer(t, s), newComputer(t, s)
		fedora, windows, debian := laptop.host("fedora"), laptop.host("windows"), laptop.host("debian")
		// Windows runs without a server for a while.
		if _, err := mirror.Run(windows, mirror.Options{}); err != nil {
			t.Fatal(err)
		}
		laptop.sync(fedora)
		laptop.sync(debian)
		work := desk.host("workstation")
		desk.sync(work)
		for _, h := range []string{"fedora", "windows", "debian"} {
			wantFile(t, filepath.Join(desk.share, "hosts", h, "claude", "CLAUDE.md"), "rules of "+h)
		}
		// A change under Windows goes out with Fedora's sync, deletion included.
		write(t, filepath.Join(windows.ClaudeDir, "agents", "w.md"), "w", 1)
		if _, err := mirror.Run(windows, mirror.Options{}); err != nil {
			t.Fatal(err)
		}
		laptop.sync(fedora)
		desk.sync(work)
		wantFile(t, filepath.Join(desk.share, "hosts", "windows", "claude", "agents", "w.md"), "w")
		remove(t, filepath.Join(windows.ClaudeDir, "agents", "w.md"))
		laptop.sync(windows)
		s.calls = nil
		laptop.sync(fedora) // the state is shared: nothing left for the others
		laptop.sync(debian)
		if want := []string{"ssh", "ssh"}; !reflect.DeepEqual(s.calls, want) {
			t.Errorf("calls = %v", s.calls)
		}
		desk.sync(work)
		wantGone(t, filepath.Join(desk.share, "hosts", "windows", "claude", "agents", "w.md"))
		laptop.sync(debian)
		wantSame(t, "all", tree(t, laptop.share), tree(t, desk.share))
		wantSame(t, "server", tree(t, laptop.share), tree(t, s.root))
	})
}

func TestLostLocalCopy(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one := newComputer(t, s)
		a := one.host("fedora")
		// The local copy of the default place: share_root is empty.
		a.Config.Remote = &core.RemoteConfig{Target: a.Remote.Target.String()}
		a.ShareRoot, a.ShareErr = "", nil
		one.share = a.LocalCopy()
		write(t, filepath.Join(a.LocalCopy(), "memory", "a.md"), "a", 1)
		write(t, filepath.Join(a.ClaudeDir, "projects", "p", "old.jsonl"), "old transcript\n", 1)
		one.sync(a)
		// Claude Code cleans up; now the copies are the only ones.
		remove(t, filepath.Join(a.ClaudeDir, "projects", "p", "old.jsonl"))
		one.sync(a)
		before := tree(t, one.share)

		for _, keepState := range []bool{true, false} {
			if err := os.RemoveAll(one.share); err != nil {
				t.Fatal(err)
			}
			if !keepState {
				if err := os.RemoveAll(a.StateDir); err != nil {
					t.Fatal(err)
				}
			}
			a.ShareRoot = ""
			res := one.sync(a)
			if !slices.Contains(res.Hosts, "fetched fedora") {
				t.Errorf("hosts = %v", res.Hosts)
			}
			after := tree(t, one.share)
			delete(before, "hosts/fedora/.mirror-id")
			delete(after, "hosts/fedora/.mirror-id")
			wantSame(t, "the copy that came back", before, after)
			if st, err := os.Stat(one.share); err != nil || st.Mode().Perm() != 0o700 {
				t.Errorf("mode of the local copy = %v, %v", st.Mode(), err)
			}
		}
		wantFile(t, filepath.Join(s.root, "hosts/fedora/claude/projects/p/old.jsonl"), "old transcript\n")
		wantFile(t, filepath.Join(s.root, "memory/a.md"), "a")

		// The copy is lost while the server is away, and a new mirror
		// starts: the archive still comes back.
		if err := os.RemoveAll(one.share); err != nil {
			t.Fatal(err)
		}
		a.ShareRoot = ""
		s.noNet = true
		if res, err := one.try(a); err != nil || AsError(res.Err) == nil || AsError(res.Err).Kind != KindUnreachable || res.Waiting == 0 {
			t.Errorf("offline: %+v, %v", res, err)
		}
		s.noNet = false
		one.sync(a)
		wantFile(t, filepath.Join(one.share, "hosts/fedora/claude/projects/p/old.jsonl"), "old transcript\n")
		wantFile(t, filepath.Join(s.root, "hosts/fedora/claude/projects/p/old.jsonl"), "old transcript\n")
	})
}

func copyTree(t *testing.T, from, to string) {
	t.Helper()
	if out, err := exec.Command("cp", "-a", from, to).CombinedOutput(); err != nil {
		t.Fatalf("cp: %v: %s", err, out)
	}
}

func TestServerRestoredFromBackup(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one, two := newComputer(t, s), newComputer(t, s)
		a, b := one.host("fedora"), two.host("windows")
		write(t, filepath.Join(one.share, "memory", "a.md"), "a1", 1)
		one.sync(a)
		two.sync(b)
		backup := filepath.Join(t.TempDir(), "backup")
		copyTree(t, s.root, backup)

		write(t, filepath.Join(one.share, "memory", "a.md"), "a2 new", 10)
		write(t, filepath.Join(one.share, "memory", "new.md"), "new", 10)
		write(t, filepath.Join(a.ClaudeDir, "projects", "p", "new.jsonl"), "new\n", 10)
		one.sync(a)
		two.sync(b)
		one.sync(a)
		all := tree(t, one.share)

		if err := os.RemoveAll(s.root); err != nil {
			t.Fatal(err)
		}
		copyTree(t, backup, s.root)
		// Nothing is taken for deleted, and the old version does not win.
		two.sync(b)
		one.sync(a)
		two.sync(b)
		for _, c := range []*computer{one, two} {
			wantFile(t, filepath.Join(c.share, "memory", "a.md"), "a2 new")
			wantFile(t, filepath.Join(c.share, "memory", "new.md"), "new")
		}
		got := tree(t, s.root)
		for p, v := range all {
			if got[p] != v {
				t.Errorf("%s on the server = %q, want %q", p, got[p], v)
			}
		}
		wantSame(t, "both", tree(t, one.share), tree(t, two.share))

		// An empty server that was made new is filled again.
		if err := os.RemoveAll(s.root); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(s.root, core.MarkerFile), "1", 0)
		one.sync(a)
		two.sync(b)
		one.sync(a)
		wantSame(t, "a new server", tree(t, one.share), tree(t, s.root))
	})
}

func TestServerDiskNotMounted(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one := newComputer(t, s)
		a := one.host("fedora")
		write(t, filepath.Join(one.share, "memory", "a.md"), "a", 1)
		one.sync(a)
		before := tree(t, one.share)
		away := s.root + ".away"
		if err := os.Rename(s.root, away); err != nil {
			t.Fatal(err)
		}
		for _, empty := range []bool{false, true} {
			if empty {
				if err := os.Mkdir(s.root, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			res, err := one.try(a)
			e := AsError(res.Err)
			if err != nil || e == nil || e.Kind != KindNoExchange || !strings.Contains(e.Fix(), "mount") {
				t.Fatalf("sync = %+v, %v", res, err)
			}
			wantSame(t, "this side", before, tree(t, one.share))
		}
		if entries, _ := os.ReadDir(s.root); len(entries) != 0 {
			t.Errorf("something was written to the empty mount point: %v", entries)
		}
		if err := os.Remove(s.root); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(away, s.root); err != nil {
			t.Fatal(err)
		}
		one.sync(a)

		// The same on this side.
		if err := os.Rename(one.share, one.share+".away"); err != nil {
			t.Fatal(err)
		}
		a.ShareRoot, a.Config.ShareRoot = "", one.share
		if _, err := one.try(a); !errors.Is(err, core.ErrShareUnavailable) {
			t.Errorf("sync without the local exchange: %v", err)
		}
		wantGone(t, one.share)
		wantFile(t, filepath.Join(s.root, "memory", "a.md"), "a")
	})
}

func TestClocksDiffer(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one, two := newComputer(t, s), newComputer(t, s)
		a, b := one.host("fedora"), two.host("windows")
		m := func(c *computer) string { return filepath.Join(c.share, "memory", "a.md") }
		write(t, m(one), "from one", 60)
		one.sync(a)
		two.sync(b)
		// The clock of two is a day behind: its edit looks older than the
		// version it was made from, and is still the change.
		write(t, m(two), "edited on two", -24*60)
		two.sync(b)
		one.sync(a)
		wantFile(t, m(one), "edited on two")
		wantFile(t, filepath.Join(s.root, "memory", "a.md"), "edited on two")
		if m, _ := filepath.Glob(filepath.Join(one.share, ".conflicts", "*", "*")); len(m) != 0 {
			t.Errorf("conflicts: %v", m)
		}
	})
}

func TestEqualSizeAndTime(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one := newComputer(t, s)
		a := one.host("fedora")
		write(t, filepath.Join(one.share, "memory", "a.md"), "here ", 5)
		write(t, filepath.Join(s.root, "memory", "a.md"), "there", 5)
		// The same content with another time is no conflict.
		write(t, filepath.Join(one.share, "memory", "b.md"), "same", 5)
		write(t, filepath.Join(s.root, "memory", "b.md"), "same", 50)
		// The same size with other content is one.
		write(t, filepath.Join(one.share, "memory", "c.md"), "111", 50)
		write(t, filepath.Join(s.root, "memory", "c.md"), "222", 5)
		res := one.sync(a)
		wantFile(t, filepath.Join(one.share, "memory", "a.md"), "here ")
		wantFile(t, filepath.Join(s.root, "memory", "a.md"), "there")
		if st, _ := os.Stat(filepath.Join(one.share, "memory", "b.md")); !st.ModTime().Equal(epoch.Add(50 * time.Minute)) {
			t.Errorf("time of b.md = %v", st.ModTime())
		}
		if len(res.Conflicts) != 1 {
			t.Errorf("conflicts = %v", res.Conflicts)
		}
		wantFile(t, filepath.Join(s.root, "memory", "c.md"), "111")
		wantFile(t, filepath.Join(s.root, ".conflicts/memory/c.md.server.20260301-120500"), "222")
		wantFile(t, filepath.Join(one.share, ".conflicts/memory/c.md.server.20260301-120500"), "222")
	})
}

func TestHostRemovedOnServer(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one, two := newComputer(t, s), newComputer(t, s)
		a, b := one.host("fedora"), two.host("old-laptop")
		two.sync(b)
		one.sync(a)
		if err := os.RemoveAll(filepath.Join(s.root, "hosts", "old-laptop")); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			res := one.sync(a)
			if len(res.Notes) != 1 || !strings.Contains(res.Notes[0], "old-laptop was removed on the server") {
				t.Errorf("notes = %q", res.Notes)
			}
		}
		wantGone(t, filepath.Join(s.root, "hosts", "old-laptop"))
		wantFile(t, filepath.Join(one.share, "hosts", "old-laptop", "claude", "CLAUDE.md"), "rules of old-laptop")
		if st, _ := ReadStatus(a); len(st.Notes) != 1 {
			t.Errorf("status = %+v", st)
		}
		// Its own computer puts it back.
		two.sync(b)
		wantFile(t, filepath.Join(s.root, "hosts", "old-laptop", "claude", "CLAUDE.md"), "rules of old-laptop")
	})
}

func TestNameTakenByAnotherInstall(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one, two := newComputer(t, s), newComputer(t, s)
		a, b := one.host("fedora"), two.host("fedora")
		one.sync(a)
		info, err := core.ReadHostInfo(filepath.Join(s.root, "hosts/fedora/host.json"))
		if err != nil {
			t.Fatal(err)
		}
		info.Hostname = "another-computer"
		if err := core.WriteHostInfo(filepath.Join(s.root, "hosts/fedora/host.json"), info); err != nil {
			t.Fatal(err)
		}
		before := tree(t, filepath.Join(s.root, "hosts"))
		write(t, filepath.Join(two.share, "memory", "m.md"), "m", 1)

		// Joining brings the other install's mirror along, so the installer
		// sees that the name is taken.
		joiner := newComputer(t, s)
		j := joiner.host("fedora")
		if _, err := Fetch(t.Context(), j, Options{Runner: s}); err != nil {
			t.Fatal(err)
		}
		if got, err := core.ReadHostInfo(filepath.Join(joiner.share, "hosts/fedora/host.json")); err != nil || got.Hostname != "another-computer" {
			t.Errorf("host.json = %+v, %v", got, err)
		}

		res := two.sync(b)
		if len(res.Notes) != 1 || !strings.Contains(res.Notes[0], "belongs to another install") || !strings.Contains(res.Notes[0], "--host NAME") {
			t.Errorf("notes = %q", res.Notes)
		}
		wantSame(t, "the other's mirror", before, tree(t, filepath.Join(s.root, "hosts")))
		wantFile(t, filepath.Join(s.root, "memory", "m.md"), "m") // everything else went on
	})
}

func TestSkipOnPull(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one, two := newComputer(t, s), newComputer(t, s)
		a, b := one.host("fedora"), two.host("windows")
		write(t, filepath.Join(a.ClaudeDir, "file-history", "x"), "x", 1)
		one.sync(a)
		b.Remote.SkipOnPull = []string{"claude"}
		two.sync(b)
		wantGone(t, filepath.Join(two.share, "hosts/fedora/claude"))
		if !core.Exists(filepath.Join(two.share, "hosts/fedora/host.json")) {
			t.Error("host.json was not fetched")
		}
		// Two never takes the missing folder for deleted, also when the
		// server lost a generation and two is the newer side.
		write(t, filepath.Join(s.root, "hosts/fedora/.mirror-id"), strings.Fields(tree(t, s.root)["hosts/fedora/.mirror-id"])[0]+" 0\n", 0)
		two.sync(b)
		wantFile(t, filepath.Join(s.root, "hosts/fedora/claude/CLAUDE.md"), "rules of fedora")
		b.Remote.SkipOnPull = nil
		two.sync(b)
		wantFile(t, filepath.Join(two.share, "hosts/fedora/claude/CLAUDE.md"), "rules of fedora")
	})
}

func TestArchiveKeepsTheLargerCopy(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one, two := newComputer(t, s), newComputer(t, s)
		a, b := one.host("fedora"), two.host("windows")
		p := filepath.Join(a.ClaudeDir, "projects", "p", "s.jsonl")
		write(t, p, strings.Repeat("a long transcript\n", 10), 1)
		one.sync(a)
		two.sync(b)
		write(t, p, "short\n", 2)
		one.sync(a)
		two.sync(b)
		for _, root := range []string{one.share, s.root, two.share} {
			wantFile(t, filepath.Join(root, "hosts/fedora/claude/projects/p/s.jsonl"), "short\n")
			wantFile(t, filepath.Join(root, "hosts/fedora/claude/projects/p/s.jsonl.cx-20260301-120100"), strings.Repeat("a long transcript\n", 10))
		}
	})
}

func TestUnreadableFolderDeletesNothing(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads every folder")
	}
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one := newComputer(t, s)
		a := one.host("fedora")
		write(t, filepath.Join(one.share, "tools", "x", "tool.json"), "{}", 1)
		write(t, filepath.Join(one.share, "memory", "a.md"), "a", 1)
		one.sync(a)
		for _, root := range []string{s.root, one.share} {
			dir := filepath.Join(root, "tools", "x")
			if err := os.Chmod(dir, 0); err != nil {
				t.Fatal(err)
			}
			res, err := one.try(a)
			if err != nil || res.Err == nil {
				t.Errorf("sync = %+v, %v", res, err)
			}
			if err := os.Chmod(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			wantFile(t, filepath.Join(s.root, "tools/x/tool.json"), "{}")
			wantFile(t, filepath.Join(one.share, "tools/x/tool.json"), "{}")
		}
		one.sync(a)
	})
}

// One file that cannot be written here does not hold up the others.
func TestUnwritableFolder(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes everywhere")
	}
	s := newFakeServer(t, false)
	one, two := newComputer(t, s), newComputer(t, s)
	a, b := one.host("fedora"), two.host("windows")
	write(t, filepath.Join(one.share, "handoffs", "x", "1.md"), "1", 1)
	one.sync(a)
	two.sync(b)
	write(t, filepath.Join(two.share, "handoffs", "x", "2.md"), "2", 1)
	write(t, filepath.Join(two.share, "memory", "m.md"), "m", 1)
	two.sync(b)
	dir := filepath.Join(one.share, "handoffs", "x")
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(a.ClaudeDir, "CLAUDE.md"), "changed", 0)
	res, err := one.try(a)
	if err != nil || res.Err == nil || !strings.Contains(res.Err.Error(), "1 shared file could not be written") {
		t.Errorf("sync = %+v, %v", res, err)
	}
	wantFile(t, filepath.Join(one.share, "memory", "m.md"), "m")
	wantFile(t, filepath.Join(s.root, "hosts/fedora/claude/CLAUDE.md"), "changed")
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	one.sync(a)
	wantFile(t, filepath.Join(dir, "2.md"), "2")
}

// A shared folder that belongs to another account, on either side, does not hold
// up the others either.
func TestUnwritableArea(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes everywhere")
	}
	for _, marked := range []bool{false, true} {
		for _, where := range []string{"here", "server"} {
			t.Run(fmt.Sprint(where, marked), func(t *testing.T) {
				s := newFakeServer(t, false)
				one, two := newComputer(t, s), newComputer(t, s)
				a, b := one.host("fedora"), two.host("windows")
				write(t, one.file("handoffs/x/1.md"), "1", 1)
				dir := one.file("handoffs")
				if where == "server" {
					dir = filepath.Join(s.root, "handoffs")
				}
				if marked {
					one.sync(a)
					two.sync(b)
				}
				if err := os.Chmod(dir, 0o555); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { os.Chmod(dir, 0o755) })
				write(t, one.file("memory/a.md"), "a", 1)
				for range 2 {
					res, err := one.try(a)
					// A file that waits for this folder is no success.
					waits := where == "server" && !marked
					if err != nil || (res.Err != nil) != waits || (waits && !strings.Contains(res.Err.Error(), "1 file could not be synced")) {
						t.Fatalf("sync = %+v, %v", res, err)
					}
				}
				wantFile(t, filepath.Join(s.root, "memory/a.md"), "a")
				if st, _ := ReadStatus(a); (where == "here" || !marked) && !strings.Contains(strings.Join(st.Notes, "\n"), "the folder handoffs") {
					t.Errorf("notes = %q", st.Notes)
				}
				// It works again as soon as the folder can be written.
				if err := os.Chmod(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				write(t, one.file("memory/b.md"), "b", 1)
				one.sync(a)
				two.sync(b)
				wantFile(t, two.file("handoffs/x/1.md"), "1")
				remove(t, two.file("handoffs/x/1.md"))
				two.sync(b)
				one.sync(a)
				wantGone(t, one.file("handoffs/x/1.md"))
			})
		}
	}
}

func TestServerLock(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one := newComputer(t, s)
		a := one.host("fedora")
		one.sync(a)
		write(t, filepath.Join(one.share, "memory", "a.md"), "a", 1)
		write(t, filepath.Join(a.ClaudeDir, "CLAUDE.md"), "changed", 0)
		lock := filepath.Join(s.root, serverLock)
		owner := filepath.Join(lock, "owner")
		write(t, owner, "windows-abc 123\n", 0)

		// Another computer is at work: its lock stays, the shared files
		// wait, the own mirror goes out.
		ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
		res, err := Sync(ctx, a, Options{Runner: s, Mirror: func() error { _, err := mirror.Run(a, mirror.Options{}); return err }})
		cancel()
		if err != nil || res.Err != nil || res.Waiting != 1 {
			t.Errorf("sync = %+v, %v", res, err)
		}
		wantFile(t, owner, "windows-abc 123\n")
		wantGone(t, filepath.Join(s.root, "memory", "a.md"))
		wantFile(t, filepath.Join(s.root, "hosts/fedora/claude/CLAUDE.md"), "changed")

		// Without a sign of life for more than 10 minutes it is taken over.
		old := time.Now().Add(-11 * time.Minute)
		for _, p := range []string{owner, lock} {
			if err := os.Chtimes(p, old, old); err != nil {
				t.Fatal(err)
			}
		}
		one.sync(a)
		wantFile(t, filepath.Join(s.root, "memory", "a.md"), "a")
		wantGone(t, lock)
	})
}

// The connection breaks at every command, before it runs and after it ran
// but before the answer came. The next sync must bring everything together
// and nothing may be lost on the way.
func TestBreakAtEveryStep(t *testing.T) {
	old := batchFiles
	batchFiles = 4
	t.Cleanup(func() { batchFiles = old })
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		steps := breakAt(t, s, 0, false)
		if steps < 15 {
			t.Fatalf("only %d steps", steps)
		}
		// The steps are the same with both methods, and every one takes a
		// dozen syncs: with rsync, or with -short, only some.
		every := 1
		if s.rsync || testing.Short() {
			every = 5
		}
		for k, after := range []bool{false, true} {
			for n := 1 + k*(every/2); n <= steps; n += every {
				t.Run(fmt.Sprint(map[bool]string{false: "before-", true: "after-"}[after], n), func(t *testing.T) {
					t.Parallel()
					breakAt(t, newFakeServer(t, s.rsync), n, after)
				})
			}
		}
	})
}

// breakAt makes changes of every kind on two computers, breaks the sync of the
// first one at command n (0 = not at all) and lets both sync again. It returns
// how many commands the sync ran.
func breakAt(t *testing.T, s *fakeServer, n int, after bool) int {
	one, two := newComputer(t, s), newComputer(t, s)
	a, b := one.host("fedora"), two.host("windows")
	mem := func(c *computer, f string) string { return filepath.Join(c.share, "memory", f) }
	for _, f := range []string{"a.md", "b.md", "c.md", "del-one.md", "del-two.md"} {
		write(t, mem(one, f), "first "+f, 1)
	}
	write(t, filepath.Join(a.ClaudeDir, "agents", "gone.md"), "gone", 1)
	one.sync(a)
	two.sync(b)
	one.sync(a)

	write(t, mem(one, "a.md"), "a from one", 10)
	write(t, mem(two, "b.md"), "b from two", 11)
	write(t, mem(one, "c.md"), "c from one", 12)
	write(t, mem(two, "c.md"), "c from two is newer", 13)
	write(t, mem(one, "d.md"), "d from one is newer", 15)
	write(t, mem(two, "d.md"), "d from two", 14)
	remove(t, mem(one, "del-one.md"))
	remove(t, mem(two, "del-two.md"))
	write(t, filepath.Join(one.share, "bin/claude-exchange-linux-amd64"), "program", 1)
	write(t, filepath.Join(one.share, "bin/VERSION"), "1.5.0", 1)
	write(t, filepath.Join(one.share, "skill/VERSION"), "1.5.0", 1)
	write(t, filepath.Join(one.share, "skill/claude-exchange/SKILL.md"), "skill", 1)
	remove(t, filepath.Join(a.ClaudeDir, "agents", "gone.md"))
	for i := range 5 {
		write(t, filepath.Join(a.ClaudeDir, "projects", "q", fmt.Sprint(i, ".jsonl")), "one\n", 1)
		write(t, filepath.Join(b.ClaudeDir, "projects", "q", fmt.Sprint(i, ".jsonl")), "two\n", 1)
	}
	two.sync(b)

	s.calls = nil
	if n > 0 {
		s.hook = func(i int, _ Command, isAfter bool) error {
			if i > n || (i == n && isAfter == after) { // the line is dead from there on
				return errors.New("broken")
			}
			return nil
		}
	}
	res, err := one.try(a)
	s.hook = nil
	if err != nil || (n == 0) != (res.Err == nil) {
		// The last command only cleans up; nobody misses it.
		if err != nil || n < len(s.calls) {
			t.Errorf("the broken sync: %+v, %v", res, err)
		}
	}
	calls := len(s.calls)

	one.sync(a)
	two.sync(b)
	one.sync(a)
	first, second, server := tree(t, one.share), tree(t, two.share), tree(t, s.root)
	wantSame(t, "one and two", first, second)
	wantSame(t, "one and the server", first, server)
	want := map[string]string{
		"memory/a.md": "a from one", "memory/b.md": "b from two", "memory/c.md": "c from two is newer", "memory/d.md": "d from one is newer",
		".conflicts/memory/c.md.fedora.20260301-121200": "c from one", ".conflicts/memory/d.md.server.20260301-121400": "d from two",
		"bin/VERSION": "1.5.0", "bin/claude-exchange-linux-amd64": "program", "skill/claude-exchange/SKILL.md": "skill", "skill/VERSION": "1.5.0", ".cx-root": "1",
	}
	for i := range 5 {
		want[fmt.Sprintf("hosts/fedora/claude/projects/q/%d.jsonl", i)] = "one\n"
		want[fmt.Sprintf("hosts/windows/claude/projects/q/%d.jsonl", i)] = "two\n"
	}
	for p, v := range want {
		if first[p] != v {
			t.Errorf("%s = %q, want %q", p, first[p], v)
		}
	}
	for p := range first {
		if _, ok := want[p]; !ok && !strings.HasPrefix(p, "hosts/") || strings.Contains(p, "gone.md") {
			t.Errorf("%s should not be there", p)
		}
	}
	return calls
}

// Another host that uses the same folder is syncing it: this run leaves the
// server to it, and the mirror run happens all the same.
func TestFolderInUse(t *testing.T) {
	s := newFakeServer(t, false)
	one := newComputer(t, s)
	fedora, windows := one.host("fedora"), one.host("windows")
	one.sync(fedora)
	unlock, err := core.ShareLock(fedora, remoteLock)
	if err != nil {
		t.Fatal(err)
	}
	res, err := one.try(windows)
	unlock()
	if err != nil || res.Err != nil || !res.Busy || res.Waiting != 1 {
		t.Errorf("sync = %+v, %v", res, err)
	}
	wantFile(t, filepath.Join(one.share, "hosts/windows/claude/CLAUDE.md"), "rules of windows")
	wantGone(t, filepath.Join(s.root, "hosts/windows"))
	one.sync(windows)

	unlock, err = core.Lock(fedora.StateDir, remoteLock)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if res, err := one.try(fedora); err != nil || !res.Busy {
		t.Errorf("second run of one host = %+v, %v", res, err)
	}
}

// A transfer gets no more time than Limit; the mirror run is not cut.
func TestLimit(t *testing.T) {
	s := newFakeServer(t, false)
	one := newComputer(t, s)
	a := one.host("fedora")
	s.hook = func(n int, _ Command, after bool) error {
		if n > 1 && !after {
			time.Sleep(60 * time.Millisecond)
		}
		return nil
	}
	res, err := Sync(t.Context(), a, Options{Runner: s, Limit: 50 * time.Millisecond, Mirror: func() error { _, err := mirror.Run(a, mirror.Options{}); return err }})
	if err != nil || res.Err == nil || !strings.Contains(res.Err.Error(), "not enough time") || res.Waiting != 1 {
		t.Errorf("sync = %+v, %v", res, err)
	}
	s.hook = nil
	one.sync(a)
}

// A file that a session writes during the sync is not overwritten.
func TestEditDuringTheSync(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one, two := newComputer(t, s), newComputer(t, s)
		a, b := one.host("fedora"), two.host("windows")
		p := filepath.Join(one.share, "memory", "a.md")
		write(t, p, "first", 1)
		one.sync(a)
		two.sync(b)
		write(t, filepath.Join(two.share, "memory", "a.md"), "from two, newer", 10)
		two.sync(b)
		last := ""
		s.hook = func(_ int, c Command, after bool) error {
			if after && c.Name != "ssh" && last == "" {
				last = "written during the sync"
				write(t, p, last, 20)
			}
			return nil
		}
		res, err := one.try(a)
		s.hook = nil
		if err != nil || res.Err != nil || len(res.Late) != 1 {
			t.Errorf("sync = %+v, %v", res, err)
		}
		wantFile(t, p, last)
		one.sync(a)
		wantFile(t, filepath.Join(s.root, "memory", "a.md"), last)
		wantFile(t, filepath.Join(one.share, ".conflicts/memory/a.md.server.20260301-121000"), "from two, newer")
	})
}

func TestInterrupt(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one := newComputer(t, s)
		a := one.host("fedora")
		write(t, filepath.Join(one.share, "memory", "a.md"), "a", 1)
		for n := 1; n < 12; n++ {
			ctx, cancel := context.WithCancel(t.Context())
			s.calls = nil
			hit := false
			s.hook = func(i int, _ Command, after bool) error {
				if i == n && !after {
					hit = true
					cancel()
				}
				return nil
			}
			_, err := Sync(ctx, a, Options{Runner: s, Mirror: func() error { _, err := mirror.Run(a, mirror.Options{}); return err }})
			cancel()
			if hit && !errors.Is(err, mirror.ErrInterrupted) {
				t.Errorf("stopped at call %d: %v", n, err)
			}
			if core.LockHeld(a.StateDir, remoteLock) || core.Exists(filepath.Join(one.share, core.LocksDir, remoteLock)) {
				t.Errorf("stopped at call %d: a lock is left", n)
			}
		}
		s.hook = nil
		one.sync(a)
		wantSame(t, "after all", tree(t, one.share), tree(t, s.root))
	})
}

func TestWithoutServer(t *testing.T) {
	env := &core.Env{Host: "fedora", ShareRoot: t.TempDir(), StateDir: t.TempDir()}
	ran := 0
	res, err := Sync(t.Context(), env, Options{Runner: nil, Mirror: func() error { ran++; return nil }})
	if err != nil || ran != 1 || !reflect.DeepEqual(res, Result{}) {
		t.Errorf("Sync = %+v, %v; %d mirror runs", res, err, ran)
	}
	if entries, _ := os.ReadDir(env.StateDir); len(entries) != 0 {
		t.Errorf("the state dir got %v", entries)
	}
	if _, err := Fetch(t.Context(), env, Options{}); err == nil {
		t.Error("Fetch without a server worked")
	}
}

func TestCreate(t *testing.T) {
	s := newFakeServer(t, false)
	env := s.env("x", filepath.Join(t.TempDir(), "x"))
	if joined, err := Create(t.Context(), env, Options{Runner: s}); err != nil || !joined {
		t.Errorf("Create on an exchange = %v, %v", joined, err)
	}
	if st, err := os.Stat(s.root); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("mode of the exchange = %v, %v", st.Mode(), err)
	}
	info, err := Probe(t.Context(), env, Options{Runner: s})
	if err != nil || info.Method != "scp" || info.Free <= 0 || info.ClockOff.Abs() > 5*time.Second || len(info.Hosts) != 0 {
		t.Errorf("Probe = %+v, %v", info, err)
	}
	full := filepath.Join(t.TempDir(), "full")
	write(t, filepath.Join(full, ".hidden"), "x", 0)
	for path, want := range map[string]string{full: "is not empty", filepath.Join(full, "no", "folder"): "does not exist on the server"} {
		env.Remote.Target.Path = path
		if _, err := Create(t.Context(), env, Options{Runner: s}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Create in %s = %v, want %q", path, err, want)
		}
	}
	env.Remote.Target.Path = filepath.Join(full, ".hidden")
	if _, err := Create(t.Context(), env, Options{Runner: s}); err == nil || !strings.Contains(err.Error(), "is a file, not a folder") {
		t.Errorf("Create on a file = %v", err)
	}
	// An empty folder that everybody can write to is closed.
	open := filepath.Join(t.TempDir(), "open")
	if err := errors.Join(os.Mkdir(open, 0o755), os.Chmod(open, 0o777)); err != nil {
		t.Fatal(err)
	}
	env.Remote.Target.Path = open
	if _, err := Create(t.Context(), env, Options{Runner: s}); err != nil {
		t.Fatal(err)
	}
	if info, err := Probe(t.Context(), env, Options{Runner: s}); err != nil || info.Open {
		t.Errorf("Probe after Create = %+v, %v", info, err)
	}
	if err := os.Chmod(open, 0o770); err != nil {
		t.Fatal(err)
	}
	if info, err := Probe(t.Context(), env, Options{Runner: s}); err != nil || !info.Open {
		t.Errorf("Probe of an open folder = %+v, %v", info, err)
	}
	if entries, _ := os.ReadDir(full); len(entries) != 1 {
		t.Errorf("Create left %v", entries)
	}
	write(t, filepath.Join(s.root, core.MarkerFile), "2\n", 0)
	env.Remote.Target.Path = s.root
	if _, err := Probe(t.Context(), env, Options{Runner: s}); AsError(err) == nil || AsError(err).Kind != KindNewerLayout {
		t.Errorf("Probe of a newer layout = %v", err)
	}
}
