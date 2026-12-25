//go:build !windows

package remote

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/bank"
	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// What is lost, restored or replaced on one side must not disappear, or come
// back, on the others.

func (c *computer) file(rel string) string { return filepath.Join(c.share, filepath.FromSlash(rel)) }

// A session writes into an area whose folder was lost before the next sync.
func TestAreaLostHereAndMadeAgain(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one, two := newComputer(t, s), newComputer(t, s)
		a, b := one.host("fedora"), two.host("windows")
		for _, n := range []string{"a", "b"} {
			write(t, one.file("memory/"+n+".md"), "note "+n, 1)
		}
		one.sync(a)
		two.sync(b)
		os.RemoveAll(one.file("memory"))
		if _, err := bank.Remember(a, bank.Memory{Name: "new", Description: "d", Body: "new"}); err != nil {
			t.Fatal(err)
		}
		if res := one.sync(a); res.Removed != 0 || !strings.Contains(strings.Join(res.Notes, "\n"), "the folder memory was lost") {
			t.Errorf("sync after the loss: %+v", res)
		}
		two.sync(b)
		for _, c := range []*computer{one, two} {
			wantFile(t, c.file("memory/a.md"), "note a")
			wantFile(t, c.file("memory/b.md"), "note b")
			if !core.Exists(c.file("memory/new.md")) {
				t.Error("the new note is missing")
			}
		}
		// Files that are deleted one by one are deleted, also the last one.
		for _, n := range []string{"a", "b", "new"} {
			remove(t, one.file("memory/"+n+".md"))
		}
		one.sync(a)
		two.sync(b)
		wantGone(t, two.file("memory/a.md"))
		wantGone(t, two.file("memory/new.md"))
	})
}

// The first computer that syncs makes a lost folder of the server again.
func TestAreaLostOnTheServer(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one, two, three := newComputer(t, s), newComputer(t, s), newComputer(t, s)
		a, b, c := one.host("fedora"), two.host("windows"), three.host("debian")
		write(t, one.file("memory/old.md"), "old", 1)
		one.sync(a)
		two.sync(b)
		three.sync(c)
		write(t, two.file("memory/n.md"), "written on two", 5) // one is away
		two.sync(b)
		three.sync(c)
		os.RemoveAll(filepath.Join(s.root, "memory"))
		one.sync(a)
		two.sync(b)
		three.sync(c)
		one.sync(a)
		for _, dir := range []string{one.share, two.share, three.share, s.root} {
			wantFile(t, filepath.Join(dir, "memory", "n.md"), "written on two")
			wantFile(t, filepath.Join(dir, "memory", "old.md"), "old")
		}
	})
}

// One folder is put back from an older backup, on one side. It has the marks of
// its time; what was written, changed and deleted since is known elsewhere.
func TestAreaRestored(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one, two := newComputer(t, s), newComputer(t, s)
		a, b := one.host("fedora"), two.host("windows")
		write(t, one.file("memory/old.md"), "old", 1)
		write(t, one.file("memory/edited.md"), "first text", 1)
		one.sync(a)
		two.sync(b)
		for i, root := range []string{s.root, one.share, two.share} {
			backup := filepath.Join(t.TempDir(), "memory")
			copyTree(t, filepath.Join(root, "memory"), backup)
			name, text := fmt.Sprintf("memory/new%d.md", i), fmt.Sprintf("text of round %d", i)
			write(t, one.file(name), "new", 5)
			write(t, one.file("memory/edited.md"), text, 5+i)
			// The same file by hand on both sides: nothing to transfer, but the
			// next sync knows it.
			both := fmt.Sprintf("memory/both%d.md", i)
			write(t, one.file(both), "both", 5)
			write(t, two.file(both), "both", 5)
			one.sync(a)
			two.sync(b)
			one.sync(a)

			os.RemoveAll(filepath.Join(root, "memory"))
			copyTree(t, backup, filepath.Join(root, "memory"))
			// Somebody works in the folder before the next sync.
			write(t, filepath.Join(root, "memory", "later.md"), text, 20+i)
			notes := ""
			for _, c := range []struct {
				*computer
				env *core.Env
			}{{one, a}, {two, b}, {one, a}} {
				res := c.sync(c.env)
				notes += strings.Join(res.Notes, "\n")
				if res.Removed != 0 {
					t.Errorf("round %d: %d files removed", i, res.Removed)
				}
			}
			if !strings.Contains(notes, "the folder memory was lost, made again or restored") {
				t.Errorf("round %d: no word about it: %q", i, notes)
			}
			for _, dir := range []string{one.share, two.share, s.root} {
				for p, want := range map[string]string{name: "new", both: "both", "memory/edited.md": text, "memory/old.md": "old", "memory/later.md": text} {
					wantFile(t, filepath.Join(dir, p), want)
				}
			}
		}
		// Deletions count again, and a sync without changes writes no mark.
		remove(t, two.file("memory/new0.md"))
		two.sync(b)
		one.sync(a)
		wantGone(t, one.file("memory/new0.md"))
		two.sync(b)
		s.calls = nil
		if one.sync(a); len(s.calls) != 1 {
			t.Errorf("calls for nothing: %v", s.calls)
		}
	})
}

// A file is learned without a transfer: both sides got it by hand. A backup
// from before that must not count as its deletion.
func TestAreaRestoredAfterFilesByHand(t *testing.T) {
	s := newFakeServer(t, false)
	one := newComputer(t, s)
	a := one.host("fedora")
	write(t, one.file("memory/old.md"), "old", 1)
	one.sync(a)
	backup := filepath.Join(t.TempDir(), "memory")
	copyTree(t, one.file("memory"), backup)
	write(t, one.file("memory/hand.md"), "by hand", 5)
	write(t, filepath.Join(s.root, "memory", "hand.md"), "by hand", 5)
	one.sync(a)
	os.RemoveAll(one.file("memory"))
	copyTree(t, backup, one.file("memory"))
	one.sync(a)
	wantFile(t, one.file("memory/hand.md"), "by hand")
	wantFile(t, filepath.Join(s.root, "memory", "hand.md"), "by hand")
}

func TestFileReplacedByALink(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one, two := newComputer(t, s), newComputer(t, s)
		a, b := one.host("fedora"), two.host("windows")
		write(t, one.file("memory/a.md"), "a", 1)
		write(t, one.file("tools/t/run.sh"), "run", 1)
		one.sync(a)
		two.sync(b)
		dot := t.TempDir()
		for _, p := range []string{"memory/a.md", "tools/t"} {
			to := filepath.Join(dot, filepath.Base(p))
			if err := errors.Join(os.Rename(one.file(p), to), os.Symlink(to, one.file(p))); err != nil {
				t.Fatal(err)
			}
		}
		for range 2 {
			res := one.sync(a)
			if notes := strings.Join(res.Notes, "\n"); res.Removed != 0 || !strings.Contains(notes, "memory/a.md is a link") || !strings.Contains(notes, "tools/t is a link") {
				t.Errorf("sync with links: %+v", res)
			}
		}
		two.sync(b)
		wantFile(t, two.file("memory/a.md"), "a")
		wantFile(t, two.file("tools/t/run.sh"), "run")
		// A change of the other side does not go through the link.
		write(t, two.file("tools/t/run.sh"), "run faster", 5)
		write(t, two.file("tools/t/more.sh"), "more", 5)
		two.sync(b)
		one.sync(a)
		wantFile(t, filepath.Join(dot, "t", "run.sh"), "run")
		wantGone(t, filepath.Join(dot, "t", "more.sh"))
	})
}

// The folder can be written by others; a link in it must not lead a sync out
// of it.
func TestNothingIsWrittenThroughALink(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one, two := newComputer(t, s), newComputer(t, s)
		a, b := one.host("fedora"), two.host("windows")
		one.sync(a)
		two.sync(b)
		outside := t.TempDir()
		for _, p := range []string{"tools/x", ".conflicts", "hosts/fedora/claude/agents"} {
			os.RemoveAll(two.file(p))
			if err := errors.Join(os.MkdirAll(filepath.Dir(two.file(p)), 0o755), os.Symlink(outside, two.file(p))); err != nil {
				t.Fatal(err)
			}
		}
		write(t, one.file("tools/x/evil.desktop"), "evil", 5)
		write(t, one.file(".conflicts/tools/c.server.20260301-120000"), "evil", 5)
		write(t, filepath.Join(a.ClaudeDir, "agents", "evil.md"), "evil", 5)
		one.sync(a)
		_, _ = two.try(b)
		if left, _ := os.ReadDir(outside); len(left) != 0 {
			t.Errorf("written outside the exchange: %v", left)
		}
	})
}

// The folder of a host, or the one of all hosts, is a link itself. Whatever is
// behind it stays.
func TestHostFolderIsALink(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one, two := newComputer(t, s), newComputer(t, s)
		a, b := one.host("fedora"), two.host("windows")
		one.sync(a)
		two.sync(b)
		for _, link := range []string{"hosts/fedora", "hosts"} {
			outside := t.TempDir()
			write(t, filepath.Join(outside, "claude"), "a file of the user", 1)
			write(t, filepath.Join(outside, "fedora", "claude"), "another file", 1)
			write(t, filepath.Join(outside, "host.json"), "his json", 1)
			before := tree(t, outside)
			if err := errors.Join(os.RemoveAll(two.file(link)), os.Symlink(outside, two.file(link))); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(a.ClaudeDir, "CLAUDE.md"), "changed for "+link, 0)
			one.sync(a)
			for range 2 {
				res, err := Sync(t.Context(), b, Options{Runner: s}) // no mirror run, which would write into its own folder
				if err != nil || !strings.Contains(strings.Join(res.Notes, "\n"), link+" on this computer is a link") {
					t.Errorf("sync with %s: %+v, %v", link, res, err)
				}
			}
			wantSame(t, "behind "+link, before, tree(t, outside))
			if st, err := os.Lstat(two.file(link)); err != nil || !isLink(st.Mode()) {
				t.Errorf("the link %s was replaced", link)
			}
			remove(t, two.file(link))
		}
		two.sync(b)
		wantFile(t, two.file("hosts/fedora/claude/CLAUDE.md"), "changed for hosts")
	})
}

// The folder of the exchange is restored from a backup.
func TestLocalFolderRestored(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one, two := newComputer(t, s), newComputer(t, s)
		a, b := one.host("fedora"), two.host("windows")
		skills := filepath.Join(a.ClaudeDir, "skills")
		write(t, filepath.Join(skills, "old", "SKILL.md"), "old skill", 1)
		write(t, filepath.Join(skills, "x", "SKILL.md"), "in a folder", 1)
		one.sync(a)
		two.sync(b)
		backup := filepath.Join(t.TempDir(), "backup")
		copyTree(t, one.share, backup)

		os.RemoveAll(filepath.Join(skills, "old"))
		os.RemoveAll(filepath.Join(skills, "x"))
		write(t, filepath.Join(skills, "x"), "a file", 5)
		log := filepath.Join(a.ClaudeDir, "projects", "p", "late.jsonl")
		write(t, log, "written after the backup", 6)
		one.sync(a)
		two.sync(b)
		remove(t, log) // Claude Code cleans up

		for _, online := range []bool{true, false} {
			os.RemoveAll(one.share)
			copyTree(t, backup, one.share)
			write(t, one.file("memory/new.md"), "important", 7)
			if !online {
				s.noNet = true
				if _, err := one.try(a); err != nil {
					t.Fatal(err)
				}
				s.noNet = false
			}
			one.sync(a)
			two.sync(b)
			for name, dir := range map[string]string{"here": one.share, "server": s.root, "other": two.share} {
				if core.Exists(filepath.Join(dir, "hosts/fedora/claude/skills/old")) {
					t.Errorf("online %v: the removed skill is back: %s", online, name)
				}
				wantFile(t, filepath.Join(dir, "hosts/fedora/claude/skills/x"), "a file")
				wantFile(t, filepath.Join(dir, "hosts/fedora/claude/projects/p/late.jsonl"), "written after the backup")
				wantFile(t, filepath.Join(dir, "memory/new.md"), "important")
			}
		}
	})
}

// The folder that two hosts share is lost, one of them starts a new mirror
// without the server, and the other one is the first to reach it.
func TestSharedFolderLost(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one := newComputer(t, s)
		a, b := one.host("fedora"), one.host("debian")
		log := filepath.Join(b.ClaudeDir, "projects", "p", "early.jsonl")
		write(t, log, "early work", 1)
		one.sync(a)
		one.sync(b)
		remove(t, log) // Claude Code cleans up
		os.RemoveAll(one.share)
		write(t, one.file(core.MarkerFile), "1", 0)
		s.noNet = true
		one.try(b)
		s.noNet = false
		one.sync(a)
		one.sync(b)
		wantFile(t, one.file("hosts/debian/claude/projects/p/early.jsonl"), "early work")
	})
}

// The mirror of this host is lost here, or older than it was, and the first try
// to fetch it back fails in some way. The transcripts that only the server has
// still come back.
func TestOwnMirrorFetchedLater(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		for i, restored := range []bool{false, true} {
			for j, fault := range []string{"part", "full", "away"} {
				t.Run(fmt.Sprint(fault, restored), func(t *testing.T) {
					s.t = t
					one := newComputer(t, s)
					a := one.host(fmt.Sprintf("host%d%d", i, j))
					log := filepath.Join(a.ClaudeDir, "projects", "p", "old.jsonl")
					write(t, filepath.Join(a.ClaudeDir, "projects", "p", "first.jsonl"), "first", 1)
					one.sync(a)
					mine := one.file("hosts/" + a.Host)
					backup := filepath.Join(t.TempDir(), "backup")
					copyTree(t, mine, backup)
					write(t, log, "archived", 1)
					one.sync(a)
					remove(t, log) // Claude Code cleans up
					one.sync(a)

					os.RemoveAll(mine)
					if restored {
						copyTree(t, backup, mine)
					}
					write(t, filepath.Join(a.ClaudeDir, "CLAUDE.md"), "changed since", 0)
					bad := &badRunner{fakeServer: s, fault: fault}
					res, err := Sync(t.Context(), a, Options{Runner: bad, Mirror: mirrorOf(a)})
					if err != nil || res.Err == nil || !bad.done {
						t.Fatalf("no fault: %+v, %v", res, err)
					}
					one.sync(a)
					one.sync(a)
					for _, root := range []string{one.share, s.root} {
						wantFile(t, filepath.Join(root, "hosts", a.Host, "claude/projects/p/old.jsonl"), "archived")
						wantFile(t, filepath.Join(root, "hosts", a.Host, "claude/CLAUDE.md"), "changed since")
					}
				})
			}
		}
	})
}

// badRunner is a server with one fault: "part" ends the first transfer with a
// file that is missing, "full" says that this side has no space, "away" does
// not answer at all.
type badRunner struct {
	*fakeServer
	fault string
	done  bool
}

func (b *badRunner) Run(ctx context.Context, c Command) (Output, error) {
	switch {
	case b.fault == "away":
		b.done = true
		return Output{Code: 255, Stderr: "ssh: connect to host nas port 22: Connection timed out"}, nil
	case b.done || c.Name == "ssh":
	case b.fault == "part":
		b.done = true
		if c.Name == "scp" {
			out, err := b.fakeServer.Run(ctx, c)
			if err == nil { // all but one file arrived
				err = os.Remove(filepath.Join(c.Args[len(c.Args)-1], "out", "1"))
			}
			return out, err
		}
		return Output{Code: 23, Stderr: "rsync: some files could not be transferred"}, nil
	case b.fault == "full":
		b.done = true
		return Output{Code: 11, Stderr: "write failed: No space left on device"}, nil
	}
	return b.fakeServer.Run(ctx, c)
}

// The local copy is lost while the server is away, and a path changed between
// file and folder.
func TestNewMirrorWithAnotherType(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		for i, area := range []string{"skills", "projects/p"} {
			for _, toFolder := range []bool{true, false} {
				one := newComputer(t, s)
				a := one.host(fmt.Sprintf("host%d%v", i, toFolder))
				x := filepath.Join(a.ClaudeDir, area, "x")
				was, is := x, filepath.Join(x, "a", "y")
				if !toFolder {
					was, is = is, was
				}
				write(t, was, "before", 1)
				one.sync(a)
				os.RemoveAll(x)
				write(t, is, "after", 5)
				os.RemoveAll(one.share)
				write(t, one.file(core.MarkerFile), "1", 0)
				s.noNet = true
				_, _ = one.try(a)
				s.noNet = false
				one.sync(a)
				rel, _ := filepath.Rel(a.ClaudeDir, is)
				wantFile(t, filepath.Join(s.root, "hosts", a.Host, "claude", rel), "after")
				kept, _ := filepath.Glob(filepath.Join(s.root, "hosts", a.Host, "claude", area, "x.cx-*"))
				if (len(kept) == 1) != (area != "skills") {
					t.Errorf("%s, to a folder %v: kept %q", area, toFolder, kept)
				}
			}
		}
	})
}

// An edit of the same length within the slack of the last version.
func TestEditRightAfterTheSync(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one, two := newComputer(t, s), newComputer(t, s)
		a, b := one.host("fedora"), two.host("windows")
		put := func(c *computer, text string, at time.Duration) {
			write(t, c.file("memory/s.md"), text, 0)
			mt := epoch.Add(at)
			os.Chtimes(c.file("memory/s.md"), mt, mt)
		}
		put(one, "status: open", 0)
		one.sync(a)
		two.sync(b)
		put(one, "status: done", 1300*time.Millisecond)
		if res, _ := one.try(a); res.Sent == 0 {
			t.Errorf("the edit was not sent: %+v", res)
		}
		two.sync(b)
		wantFile(t, two.file("memory/s.md"), "status: done")
		put(two, "status: gone", 2500*time.Millisecond)
		two.sync(b)
		one.sync(a)
		wantFile(t, one.file("memory/s.md"), "status: gone")
		if res := one.sync(a); res.Sent+res.Fetched != 0 || len(s.calls) == 0 {
			t.Errorf("not settled: %+v", res)
		}
	})
}

// Somebody writes straight into the folder of the server, and that is restored
// from a backup after another host has fetched the change.
func TestServerRestoredAfterAFetch(t *testing.T) {
	s := newFakeServer(t, false)
	one := newComputer(t, s)
	a := one.host("fedora")
	write(t, one.file("memory/a.md"), "a1", 1)
	one.sync(a)
	backup := filepath.Join(t.TempDir(), "backup")
	copyTree(t, s.root, backup)
	write(t, filepath.Join(s.root, "memory", "direct.md"), "direct", 5)
	write(t, filepath.Join(s.root, "memory", "a.md"), "a2 direct", 5)
	one.sync(a)
	os.RemoveAll(s.root)
	copyTree(t, backup, s.root)
	res := one.sync(a)
	wantFile(t, one.file("memory/direct.md"), "direct")
	wantFile(t, one.file("memory/a.md"), "a2 direct")
	wantFile(t, filepath.Join(s.root, "memory", "direct.md"), "direct")
	if !strings.Contains(strings.Join(res.Notes, "\n"), "restored") {
		t.Errorf("no word about the restore: %q", res.Notes)
	}
}

// Very many changes while a computer is away do not cut its word off.
func TestLongAway(t *testing.T) {
	s := newFakeServer(t, false)
	one, two := newComputer(t, s), newComputer(t, s)
	a, b := one.host("fedora"), two.host("windows")
	write(t, one.file("memory/gone.md"), "to be deleted", 1)
	one.sync(a)
	two.sync(b)
	remove(t, one.file("memory/gone.md"))
	one.sync(a)
	var words strings.Builder
	for i := range 100_000 {
		fmt.Fprintf(&words, "%016x\n", i)
	}
	list := filepath.Join(s.root, ".remote", "changes")
	old, err := os.ReadFile(list)
	if err != nil {
		t.Fatal(err)
	}
	write(t, list, string(old)+words.String(), 0)
	write(t, one.file("memory/x.md"), "x", 6)
	one.sync(a)
	two.sync(b)
	wantGone(t, two.file("memory/gone.md"))
	wantGone(t, filepath.Join(s.root, "memory", "gone.md"))
}

func TestEmptyFolderInTheWay(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one, two := newComputer(t, s), newComputer(t, s)
		a, b := one.host("fedora"), two.host("windows")
		one.sync(a)
		two.sync(b)
		os.MkdirAll(two.file("tools/x/deeper"), 0o755)
		os.MkdirAll(filepath.Join(s.root, "tools", "y", "deeper"), 0o755)
		write(t, one.file("tools/x"), "a file", 5)
		write(t, one.file("tools/y"), "a file", 5)
		one.sync(a)
		two.sync(b)
		wantFile(t, two.file("tools/x"), "a file")
		wantFile(t, two.file("tools/y"), "a file")
	})
}

func TestConflictOfALongName(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one, two := newComputer(t, s), newComputer(t, s)
		a, b := one.host("fedora"), two.host("windows")
		n := "memory/" + strings.Repeat("n", 235) + ".md"
		write(t, one.file(n), "v1", 1)
		one.sync(a)
		two.sync(b)
		write(t, one.file(n), "v2 one", 5)
		write(t, two.file(n), "v2 two!", 6)
		one.sync(a)
		two.sync(b)
		one.sync(a)
		wantFile(t, one.file(n), "v2 two!")
		wantSame(t, "after the conflict", tree(t, one.share), tree(t, two.share))
	})
}

// A path is a file, then a folder, and both are deleted on one day.
func TestTrashOfOneDay(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one, two := newComputer(t, s), newComputer(t, s)
		a, b := one.host("fedora"), two.host("windows")
		x := one.file("tools/x")
		write(t, x, "file", 1)
		one.sync(a)
		two.sync(b)
		remove(t, x)
		write(t, filepath.Join(x, "y"), "in a folder", 5)
		for range 2 {
			one.try(a)
			two.try(b)
		}
		time.Sleep(time.Second) // each sync has a trash folder for its second
		os.RemoveAll(x)
		one.sync(a)
		two.sync(b)
		wantGone(t, filepath.Join(s.root, "tools", "x"))
		wantGone(t, two.file("tools/x"))
	})
}

// The server took a new file, the answer was lost, and another computer
// deletes the file: it does not come back.
func TestAnswerLostThenDeleted(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one, two := newComputer(t, s), newComputer(t, s)
		a, b := one.host("fedora"), two.host("windows")
		one.sync(a)
		two.sync(b)
		reached := 0
		for n := 1; n < 9; n++ {
			name := fmt.Sprintf("memory/n%d.md", n)
			write(t, one.file(name), "x", n)
			s.calls = nil
			s.hook = func(i int, _ Command, after bool) error {
				if i > n || (i == n && after) {
					return os.ErrClosed
				}
				return nil
			}
			one.try(a)
			s.hook = nil
			for _, l := range []string{".cx-lock", ".cx-lock/owner"} {
				old := time.Now().Add(-time.Hour)
				os.Chtimes(filepath.Join(s.root, l), old, old)
			}
			two.sync(b)
			if core.Exists(two.file(name)) {
				reached++
				remove(t, two.file(name))
				two.sync(b)
			}
			one.sync(a)
			two.sync(b)
			if core.Exists(two.file(name)) != core.Exists(one.file(name)) {
				t.Errorf("broken after command %d: the sides differ", n)
			}
			if reached > 0 && core.Exists(two.file(name)) {
				t.Errorf("broken after command %d: the deleted file is back", n)
			}
		}
		if reached == 0 {
			t.Error("no break came after the server had the file")
		}
	})
}

// Two computers with one host name that look the same.
func TestTwoComputersOneName(t *testing.T) {
	s := newFakeServer(t, false)
	one, two := newComputer(t, s), newComputer(t, s)
	alike(t, one, two)
	a, b := one.host("fedora"), two.host("fedora")
	one.sync(a)
	write(t, filepath.Join(b.ClaudeDir, "CLAUDE.md"), "rules of the second computer", 0)
	two.try(b)
	res, err := one.try(a)
	if err != nil || !strings.Contains(strings.Join(res.Notes, "\n"), "claude-exchange install --host NAME") {
		t.Errorf("the first computer is not told: %v, %q", err, res.Notes)
	}
	server := filepath.Join(s.root, "hosts/fedora/claude/CLAUDE.md")
	wantFile(t, server, "rules of the second computer")
	two.sync(b)
	one.try(a)
	wantFile(t, server, "rules of the second computer")
}

// A second home folder with the name of the first one. It is refused, and the
// first one goes on.
func TestSecondHomeWithOneName(t *testing.T) {
	s := newFakeServer(t, false)
	one, two := newComputer(t, s), newComputer(t, s)
	a, b := one.host("fedora"), two.host("fedora")
	one.sync(a)
	write(t, filepath.Join(b.ClaudeDir, "CLAUDE.md"), "rules of the second home", 0)
	res, err := two.try(b)
	notes := strings.Join(res.Notes, "\n")
	for _, want := range []string{a.Home, b.Home, "claude-exchange install --host NAME", "claude-exchange install --host fedora"} {
		if err != nil || !strings.Contains(notes, want) {
			t.Errorf("the second home gets %v, %q, want %q in it", err, notes, want)
		}
	}
	one.sync(a)
	wantFile(t, filepath.Join(s.root, "hosts/fedora/claude/CLAUDE.md"), "rules of fedora")
}

// A host got another name, and the user deletes the old folder on one side
// first. It does not come back from the other one.
func TestOldNameIsDeleted(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one, two := newComputer(t, s), newComputer(t, s)
		b := two.host("windows")
		for i, serverFirst := range []bool{true, false} {
			old, name := fmt.Sprintf("old%d", i), fmt.Sprintf("laptop%d", i)
			a, other := one.host(old), one.host("debian")
			one.sync(a)
			one.sync(other)
			two.sync(b)
			renamed := *a
			renamed.Host = name
			one.sync(&renamed)
			here, there := one.file("hosts/"+old), filepath.Join(s.root, "hosts", old)
			first, second, side := there, here, "on the server"
			if !serverFirst {
				first, second, side = here, there, "removed here"
			}
			os.RemoveAll(first)
			for range 2 {
				res := one.sync(&renamed)
				wantGone(t, first)
				if notes := strings.Join(res.Notes, "\n"); !strings.Contains(notes, old) || !strings.Contains(notes, side) {
					t.Errorf("notes = %q", res.Notes)
				}
				if serverFirst {
					one.sync(other) // it uses the same folder
					wantGone(t, first)
				}
			}
			os.RemoveAll(second)
			if res := one.sync(&renamed); len(res.Notes) != 0 {
				t.Errorf("notes at the end = %q", res.Notes)
			}
			wantGone(t, first)
			wantGone(t, second)
			// The other computers are told.
			if res := two.sync(b); !strings.Contains(strings.Join(res.Notes, "\n"), "the host "+old+" was removed on the server") {
				t.Errorf("notes of another computer = %q", res.Notes)
			}
			os.RemoveAll(two.file("hosts/" + old))
		}
	})
}

// A server that was made again gets every host of a folder at the next sync,
// not only the one that runs.
func TestServerMadeAgain(t *testing.T) {
	s := newFakeServer(t, false)
	one := newComputer(t, s)
	a, other := one.host("fedora"), one.host("debian")
	one.sync(a)
	one.sync(other)
	os.RemoveAll(s.root)
	write(t, filepath.Join(s.root, core.MarkerFile), "1", 0)
	n := 0
	s.hook = func(int, Command, bool) error { // the first try breaks before the hosts
		if n++; n > 4 {
			return os.ErrClosed
		}
		return nil
	}
	one.try(a)
	s.hook = nil
	one.sync(a)
	wantFile(t, filepath.Join(s.root, "hosts/debian/claude/CLAUDE.md"), "rules of debian")
}

// A name goes to the second computer and back again. Whoever had it before the
// last time stays out, also with the ids it knows from then.
func TestNameTakenBack(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one, two := newComputer(t, s), newComputer(t, s)
		a, b := one.host("fedora"), two.host("fedora")
		server := filepath.Join(s.root, "hosts/fedora/claude/CLAUDE.md")
		write(t, filepath.Join(a.ClaudeDir, "CLAUDE.md"), "rules of one", 0)
		write(t, filepath.Join(b.ClaudeDir, "CLAUDE.md"), "rules of the second computer", 0)
		one.sync(a)
		for i := range 2 {
			for _, c := range []struct {
				*computer
				env   *core.Env
				rules string
				rival *computer
				renv  *core.Env
			}{{two, b, "rules of the second computer", one, a}, {one, a, "rules of one", two, b}} {
				res, err := c.take(c.env)
				if err != nil || res.Err != nil {
					t.Fatalf("take %d: %+v, %v", i, res, err)
				}
				wantFile(t, server, c.rules)
				for range 2 {
					write(t, filepath.Join(c.renv.ClaudeDir, "agents", "a.md"), fmt.Sprint("new ", i, c.rules), 0)
					res, err := c.rival.try(c.renv)
					if err != nil || res.Err != nil || !strings.Contains(strings.Join(res.Notes, "\n"), "claude-exchange install --host NAME") {
						t.Errorf("the former owner is not told: %+v, %v", res, err)
					}
					wantFile(t, server, c.rules)
					c.sync(c.env)
				}
			}
		}
	})
}

// The computer whose name was taken has a second host in its folder. That one
// does not send the refused mirror.
func TestRefusedMirrorIsNotSentByAnotherHost(t *testing.T) {
	s := newFakeServer(t, false)
	one, two := newComputer(t, s), newComputer(t, s)
	alike(t, one, two)
	a, other, b := one.host("fedora"), one.host("debian"), two.host("fedora")
	write(t, filepath.Join(b.ClaudeDir, "CLAUDE.md"), "rules of the second computer", 0)
	s.noNet = true
	one.try(a)
	s.noNet = false
	two.sync(b)
	res := one.sync(other)
	if !strings.Contains(strings.Join(res.Notes, "\n"), "the next sync of that host itself settles it") {
		t.Errorf("notes = %q", res.Notes)
	}
	one.try(a)
	one.sync(other)
	wantFile(t, filepath.Join(s.root, "hosts/fedora/claude/CLAUDE.md"), "rules of the second computer")
	if res, err := one.take(a); err != nil || res.Err != nil {
		t.Fatalf("take: %+v, %v", res, err)
	}
	one.sync(other)
	two.try(b)
	wantFile(t, filepath.Join(s.root, "hosts/fedora/claude/CLAUDE.md"), "rules of fedora")
}

// A take-over that did not get to the server goes on with the next sync.
func TestTakeOverInterrupted(t *testing.T) {
	s := newFakeServer(t, false)
	one, two := newComputer(t, s), newComputer(t, s)
	alike(t, one, two)
	a, b := one.host("fedora"), two.host("fedora")
	one.sync(a)
	two.sync(b) // it cannot tell the two apart yet
	s.calls = nil
	s.hook = func(n int, _ Command, _ bool) error {
		if n > 1 {
			return os.ErrClosed
		}
		return nil
	}
	if res, _ := one.take(a); res.Err == nil {
		t.Error("the line did not break")
	}
	s.hook = nil
	write(t, filepath.Join(a.ClaudeDir, "CLAUDE.md"), "rules of the first computer", 0)
	one.sync(a)
	wantFile(t, filepath.Join(s.root, "hosts/fedora/claude/CLAUDE.md"), "rules of the first computer")
}

// copiedHome is a host with its exchange, and a second computer that got a copy
// of both.
func copiedHome(t *testing.T, s *fakeServer) (one, two *computer, a, b *core.Env) {
	one, two = newComputer(t, s), newComputer(t, s)
	a = one.host("fedora")
	one.sync(a)
	b = s.env("fedora", two.share)
	os.RemoveAll(two.share)
	copyTree(t, one.share, two.share)
	copyTree(t, a.Home, b.Home)
	return one, two, a, b
}

// The home folder of a computer was copied to a second one, or its disk was
// cloned, and both stay in use: the same name, state and mirror id.
func TestCopiedHome(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one, two, a, b := copiedHome(t, s)
		rules := func(env *core.Env, text string) { write(t, filepath.Join(env.ClaudeDir, "CLAUDE.md"), text, 0) }
		server := filepath.Join(s.root, "hosts/fedora/claude/CLAUDE.md")
		tick := func() { time.Sleep(1100 * time.Millisecond) } // host.json has seconds
		sync := func(c *computer, env *core.Env, refused bool) {
			t.Helper()
			res, err := c.try(env)
			if err != nil || res.Err != nil {
				t.Fatalf("sync: %+v, %v", res, err)
			}
			if notes := strings.Join(res.Notes, "\n"); strings.Contains(notes, "copied home folder") != refused {
				t.Errorf("refused is not %v: %q", refused, notes)
			}
			if st, _ := ReadStatus(env); strings.Contains(st.Refused, "copied home folder") != refused || strings.Contains(Summary(env), "PROBLEM") != refused {
				t.Errorf("refused is not %v in the status: %+v", refused, st)
			}
		}

		tick()
		rules(a, "rules of one")
		sync(one, a, false)
		tick()
		for i := range 3 { // also when its own generation is higher by now
			rules(b, fmt.Sprint("rules of the copied computer ", i))
			sync(two, b, true)
			wantFile(t, server, "rules of one")
		}
		tick()
		rules(a, "rules of one, later")
		sync(one, a, false)
		wantFile(t, server, "rules of one, later")

		// The copy gets a name of its own, as the message says.
		laptop := *b
		laptop.Host = "laptop"
		tick()
		sync(two, &laptop, false)
		tick()
		rules(a, "rules of one, still later")
		sync(one, a, false)
		sync(two, &laptop, false)
		sync(one, a, false)
		for _, dir := range []string{s.root, one.share, two.share} {
			wantFile(t, filepath.Join(dir, "hosts/fedora/claude/CLAUDE.md"), "rules of one, still later")
			wantFile(t, filepath.Join(dir, "hosts/laptop/claude/CLAUDE.md"), "rules of the copied computer 2")
		}
	})
}

// The copy takes the name, and the first computer takes it back.
func TestCopiedHomeTakesTheName(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		one, two, a, b := copiedHome(t, s)
		server := filepath.Join(s.root, "hosts/fedora/claude/CLAUDE.md")
		tick := func() { time.Sleep(1100 * time.Millisecond) } // host.json has seconds
		tick()
		write(t, filepath.Join(a.ClaudeDir, "CLAUDE.md"), "rules of one", 0)
		one.sync(a)
		write(t, filepath.Join(b.ClaudeDir, "CLAUDE.md"), "rules of the copied computer", 0)
		for i, c := range []*computer{two, one} {
			env, other, oenv := b, one, a
			if i == 1 {
				env, other, oenv = a, two, b
			}
			tick()
			if res, err := c.take(env); err != nil || res.Err != nil {
				t.Fatalf("take: %+v, %v", res, err)
			}
			tick()
			other.try(oenv)
			c.sync(env)
			want, err := os.ReadFile(filepath.Join(env.ClaudeDir, "CLAUDE.md"))
			if err != nil {
				t.Fatal(err)
			}
			wantFile(t, server, string(want))
		}
	})
}

// A file system that does not keep letter case apart, under Linux too.
func TestNamesThatDifferInCase(t *testing.T) {
	old := foldsCase
	t.Cleanup(func() { foldsCase = old })
	s := newFakeServer(t, false)
	one, two := newComputer(t, s), newComputer(t, s)
	a, b := one.host("debian"), two.host("fedora")
	write(t, filepath.Join(a.ClaudeDir, "projects", "-home-Work", "a.jsonl"), "Work", 1)
	write(t, filepath.Join(a.ClaudeDir, "projects", "-home-work", "a.jsonl"), "work", 2)
	one.sync(a)
	foldsCase = func(root string) bool { return root == two.share }
	res := two.sync(b)
	if !strings.Contains(strings.Join(res.Notes, "\n"), "names do not work on every system") {
		t.Errorf("no word about the name that is left out: %q", res.Notes)
	}
	wantFile(t, two.file("hosts/debian/claude/projects/-home-Work/a.jsonl"), "Work")
	wantGone(t, two.file("hosts/debian/claude/projects/-home-work/a.jsonl"))
	if res = two.sync(b); res.Fetched != 0 {
		t.Errorf("fetched again: %+v", res)
	}
}

// The folder on the server is on a file system that does not keep letter case
// apart. Here that is only said, by a file that such a system finds.
func TestServerFoldsNames(t *testing.T) {
	eachMethod(t, func(t *testing.T, s *fakeServer) {
		write(t, filepath.Join(s.root, ".CX-ROOT"), "1", 0)
		one, two := newComputer(t, s), newComputer(t, s)
		a, b := one.host("debian"), two.host("fedora")
		log := func(dir string) string { return filepath.Join(a.ClaudeDir, "projects", dir, "a.jsonl") }
		write(t, one.file("memory/Foo.md"), "Foo", 1)
		one.sync(a)
		write(t, one.file("memory/foo.md"), "another foo", 3)
		write(t, one.file("tools/T/run"), "run", 3)
		write(t, one.file("tools/t/walk"), "walk", 3)
		write(t, log("-home-Work"), "Work", 1)
		write(t, log("-home-work"), "work, longer", 2)
		for range 2 {
			res := one.sync(a)
			if !strings.Contains(strings.Join(res.Notes, "\n"), "names do not work on every system") || len(res.Late) != 0 {
				t.Errorf("sync: %+v", res)
			}
		}
		two.sync(b)
		for _, root := range []string{s.root, two.share} {
			wantFile(t, filepath.Join(root, "memory/Foo.md"), "Foo")
			wantFile(t, filepath.Join(root, "tools/T/run"), "run")
			wantFile(t, filepath.Join(root, "hosts/debian/claude/projects/-home-Work/a.jsonl"), "Work")
			wantGone(t, filepath.Join(root, "memory/foo.md"))
			wantGone(t, filepath.Join(root, "tools/t/walk"))
			wantGone(t, filepath.Join(root, "hosts/debian/claude/projects/-home-work/a.jsonl"))
		}
		wantFile(t, one.file("memory/foo.md"), "another foo")
		wantFile(t, one.file("tools/t/walk"), "walk")
		// When the other one goes, its name is free.
		remove(t, one.file("memory/Foo.md"))
		one.sync(a)
		one.sync(a)
		two.sync(b)
		wantFile(t, two.file("memory/foo.md"), "another foo")
	})
}

// The state file can be written by others; its client id is part of a path
// that is removed on the server.
func TestStateFileWithABadClient(t *testing.T) {
	s := newFakeServer(t, false)
	one := newComputer(t, s)
	a := one.host("fedora")
	photos := filepath.Join(filepath.Dir(s.root), "photos", "p.jpg")
	write(t, photos, "photo", 0)
	write(t, core.RemoteStatePath(one.share, a.Remote.Target),
		`{"version":1,"target":"`+a.Remote.Target.String()+`","client":"x/../../photos","token":".*","files":{}}`, 0)
	one.sync(a)
	one.sync(a)
	wantFile(t, photos, "photo")
	st, err := loadState(a)
	if err != nil || !clientRe.MatchString(st.Client) || !wordRe.MatchString(st.Token) {
		t.Errorf("state = %+v, %v", st, err)
	}
}

// A sync that could not do its work is no success.
func TestStatusOfASyncThatDidNothing(t *testing.T) {
	s := newFakeServer(t, false)
	one := newComputer(t, s)
	a := one.host("fedora")
	one.sync(a)
	first, _ := ReadStatus(a)

	res, err := Sync(context.Background(), a, Options{Runner: s, Mirror: func() error { return &core.ShareError{Reason: "it is read-only"} }})
	if err == nil {
		t.Fatalf("no error: %+v", res)
	}
	if st, _ := ReadStatus(a); !st.LastSuccess.Equal(first.LastSuccess) || !strings.Contains(st.LastError, "read-only") {
		t.Errorf("status of a run that ended early: %+v", st)
	}

	one.sync(a)
	first, _ = ReadStatus(a)
	write(t, one.file("memory/a.md"), "a", 1)
	write(t, filepath.Join(s.root, ".cx-lock", "owner"), "other-0123456789abcdef x\n", 0)
	defer func(d time.Duration) { lockWait = d }(lockWait)
	lockWait = time.Second
	res, err = one.try(a)
	text := strings.Join(res.Lines(), "\n")
	if err != nil || strings.Contains(text, "nothing to do") || !strings.Contains(text, "another computer is syncing") {
		t.Errorf("report with the lock of another computer: %v\n%s", err, text)
	}
	if st, _ := ReadStatus(a); !st.LastSuccess.Equal(first.LastSuccess) || st.Waiting != 1 || st.Kind != KindBusy {
		t.Errorf("status with the lock of another computer: %+v", st)
	}
}

func TestErrorsAreJoinedOnce(t *testing.T) {
	full := func(n string) error { return &Error{Kind: KindFull, Detail: "full, " + n + " needed"} }
	err := joinErrors(nil, full("404 MB"), &Error{Kind: KindServer, Detail: "x"}, full("300 MB"), &Error{Kind: KindServer, Detail: "x"})
	if err == nil || err.Error() != "full, 404 MB needed; x" || AsError(err).Kind != KindFull {
		t.Errorf("joined = %v", err)
	}
	if joinErrors(nil, nil) != nil {
		t.Error("no error became one")
	}
}

// hangRunner starts nothing and never ends by itself.
type hangRunner struct{}

func (hangRunner) Has(string) bool { return true }
func (hangRunner) Run(ctx context.Context, _ Command) (Output, error) {
	<-ctx.Done()
	return Output{}, context.Cause(ctx)
}

// A transfer whose far side hangs ends, and so does a sync whose signs of life
// are not answered.
func TestHangingServer(t *testing.T) {
	defer func(l, b time.Duration) { callLimit, lockBeat = l, b }(callLimit, lockBeat)
	callLimit, lockBeat = 50*time.Millisecond, 20*time.Millisecond
	one := newComputer(t, &fakeServer{t: t, root: "/x"})
	env := one.host("fedora")
	srv, err := newServer(env, Options{Runner: hangRunner{}})
	if err != nil {
		t.Fatal(err)
	}
	r := &session{env: env, srv: srv, res: &Result{}}
	if _, err := r.rsync(t.Context(), nil, []string{"a"}, 0, "a", "b"); AsError(err) == nil || AsError(err).Kind != KindUnreachable {
		t.Errorf("rsync: %v", err)
	}
	if err := r.scp(t.Context(), true, 0, "a", "b", func() error { return nil }); AsError(err) == nil || AsError(err).Kind != KindUnreachable {
		t.Errorf("scp: %v", err)
	}
	callLimit = time.Hour
	ctx, cancel := context.WithCancelCause(t.Context())
	r.cancel = cancel
	stop := r.keepAlive(ctx, serverLock)
	defer stop()
	select {
	case <-ctx.Done():
		if AsError(context.Cause(ctx)) == nil {
			t.Errorf("ended with %v", context.Cause(ctx))
		}
	case <-time.After(10 * time.Second):
		t.Error("the sync goes on without an answer to its signs of life")
	}
}
