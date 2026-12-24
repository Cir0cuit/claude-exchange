package mirror

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

const (
	skipAddon = `{"blocked": [], "skip": ["addon/copies", "logs-*", "projects/*/big"], "future": 1}`
	withOrig  = "claude/addon/copies/s1/a.txt"
	lastCopy  = "claude/addon/copies/s0/only.txt"
)

func (f *fixture) settings(t *testing.T, content string) {
	t.Helper()
	write(t, filepath.Join(f.share, core.SharedFile), content)
}

func (f *fixture) manifest(t *testing.T) manifest {
	t.Helper()
	m, err := readManifest(filepath.Join(f.state, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// skipLater mirrors an add-on's folder, loses one original without a sync in
// between and then puts the folder on the skip list.
func skipLater(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	write(t, filepath.Join(f.claude, "addon", "copies", "s1", "a.txt"), "one")
	write(t, filepath.Join(f.claude, "addon", "copies", "s0", "only.txt"), "two")
	write(t, filepath.Join(f.claude, "addon", "notes.md"), "note")
	f.run(t, Options{})
	for _, key := range []string{withOrig, lastCopy, "claude/addon/notes.md"} {
		if !f.has(key) {
			t.Fatalf("%s was not mirrored before it was skipped", key)
		}
	}
	if err := os.RemoveAll(filepath.Join(f.claude, "addon", "copies", "s0")); err != nil {
		t.Fatal(err)
	}
	f.settings(t, skipAddon)
	return f
}

func details(rep Report) string { return strings.Join(rep.Details, "\n") }

func TestSkipPathsAreNotMirrored(t *testing.T) {
	f := newFixture(t)
	f.settings(t, skipAddon)
	for _, rel := range []string{"addon/copies/a", "addon/keep/a", "sub/addon/copies/a", "logs-1/a", "logs/a", "projects/p/big/a", "projects/p/s.jsonl"} {
		write(t, filepath.Join(f.claude, filepath.FromSlash(rel)), "x")
	}
	f.run(t, Options{})
	for key, want := range map[string]bool{
		"claude/addon/copies/a": false, "claude/addon/keep/a": true, "claude/sub/addon/copies/a": true,
		"claude/logs-1/a": false, "claude/logs/a": true,
		"claude/projects/p/big/a": false, "claude/projects/p/s.jsonl": true,
	} {
		if f.has(key) != want {
			t.Errorf("%s mirrored = %v, want %v", key, !want, want)
		}
	}
}

// Original present: the copy goes. Original gone: the copy stays, is named
// in the report, and stays in every later run too.
func TestSkippedCopies(t *testing.T) {
	f := skipLater(t)
	rep := f.run(t, Options{})
	if f.has(withOrig) || !f.has(lastCopy) || !f.has("claude/addon/notes.md") || rep.Deleted != 1 {
		t.Errorf("want only the copy with an original removed: %+v", rep)
	}
	if f.has("claude/addon/copies/s1") {
		t.Error("the empty folder stayed")
	}
	if d := details(rep); !strings.Contains(d, "removed 1 file of claude/addon/copies") || !strings.Contains(d, lastCopy) {
		t.Errorf("report:\n%s", d)
	}
	if !core.Exists(filepath.Join(f.claude, "addon", "copies", "s1", "a.txt")) {
		t.Fatal("the original was deleted")
	}
	for _, opts := range []Options{{}, {Verify: true}} {
		if rep := f.run(t, opts); rep.Deleted != 0 || !f.has(lastCopy) || !strings.Contains(details(rep), lastCopy) {
			t.Errorf("later run %+v: %+v", opts, rep)
		}
	}
	// The mirror id is lost, so the next run is a first run in this folder.
	os.Remove(f.mirrored(mirrorIDFile))
	if f.run(t, Options{}); !f.has(lastCopy) {
		t.Error("the last copy was removed after the mirror id was lost")
	}
	// Not skipped any more: mirrored again, and the last copy still stays.
	f.settings(t, `{}`)
	if f.run(t, Options{}); !f.has(withOrig) || !f.has(lastCopy) {
		t.Error("taking the path off the list must bring it back and delete nothing")
	}
}

func TestSkippedCopiesDryRun(t *testing.T) {
	f := skipLater(t)
	before := read(t, filepath.Join(f.state, "manifest.json"))
	rep := f.run(t, Options{DryRun: true})
	if rep.Deleted != 1 || !strings.Contains(details(rep), "would remove 1 file of claude/addon/copies") || !strings.Contains(details(rep), lastCopy) {
		t.Errorf("dry run: %+v", rep)
	}
	if !f.has(withOrig) || !f.has(lastCopy) || read(t, filepath.Join(f.state, "manifest.json")) != before {
		t.Error("the dry run changed something")
	}
}

// Only a folder that the manifest proves to be this mirror's own is touched.
func TestSkippedCopiesOfAnotherMirror(t *testing.T) {
	for name, change := range map[string]func(f *fixture, m manifest) error{
		"no manifest": func(f *fixture, _ manifest) error { return os.Remove(filepath.Join(f.state, "manifest.json")) },
		"another id on the share": func(f *fixture, _ manifest) error {
			return os.WriteFile(f.mirrored(mirrorIDFile), []byte("0123456789abcdef 4\n"), 0o644)
		},
		"manifest of another mirror": func(f *fixture, m manifest) error {
			m.MirrorID = "0123456789abcdef"
			return writeManifest(filepath.Join(f.state, "manifest.json"), m)
		},
		"no id on the share": func(f *fixture, _ manifest) error { return os.Remove(f.mirrored(mirrorIDFile)) },
	} {
		t.Run(name, func(t *testing.T) {
			f := skipLater(t)
			if err := change(f, f.manifest(t)); err != nil {
				t.Fatal(err)
			}
			if rep := f.run(t, Options{TakeOver: true}); rep.Deleted != 0 || !f.has(withOrig) || !f.has(lastCopy) {
				t.Errorf("something was removed: %+v", rep)
			}
			// From now on the manifest is this mirror's: the rule applies.
			if f.run(t, Options{}); f.has(withOrig) || !f.has(lastCopy) {
				t.Error("the run after that did not apply the rule")
			}
		})
	}
}

// On a full exchange the copies go before anything is written, so the same
// run has the space.
func TestSkippedCopiesGoFirst(t *testing.T) {
	f := skipLater(t)
	write(t, filepath.Join(f.claude, "CLAUDE.md"), "rules")
	copied := 0
	copyFile = func(src, dst string) error {
		copied++
		if f.has(withOrig) {
			return errors.New("no space left")
		}
		return core.CopyFile(src, dst)
	}
	t.Cleanup(func() { copyFile = core.CopyFile })
	if f.run(t, Options{}); copied == 0 || !f.has("claude/CLAUDE.md") {
		t.Errorf("%d copies, CLAUDE.md mirrored: %v", copied, f.has("claude/CLAUDE.md"))
	}
}

// A run that stops early forgets what it removed: the files come back when
// the path is taken off the list.
func TestSkippedCopiesLeaveTheManifest(t *testing.T) {
	f := skipLater(t)
	write(t, filepath.Join(f.claude, "CLAUDE.md"), "rules")
	env := f.env(t)
	copyFile = func(src, dst string) error {
		os.RemoveAll(filepath.Join(f.share, "hosts"))
		os.WriteFile(filepath.Join(f.share, "hosts"), nil, 0o644) // not writable any more
		return errors.New("input/output error")
	}
	t.Cleanup(func() { copyFile = core.CopyFile })
	if _, err := Run(env, Options{}); err == nil {
		t.Fatal("the run did not stop")
	}
	if m := f.manifest(t); m.Files[withOrig] != (entry{}) || m.Files["claude/addon/notes.md"] == (entry{}) {
		t.Errorf("manifest after the aborted run: %v", m.Files)
	}
}

// In the archive zones a copy that is larger than its original holds what
// the original has lost.
func TestSkippedArchiveKeepsLargerCopies(t *testing.T) {
	f := newFixture(t)
	write(t, filepath.Join(f.claude, "projects", "p", "big", "same.jsonl"), "12345\n")
	write(t, filepath.Join(f.claude, "projects", "p", "big", "cut.jsonl"), "12345\n67890\n")
	f.run(t, Options{})
	write(t, filepath.Join(f.claude, "projects", "p", "big", "cut.jsonl"), "1\n")
	f.settings(t, skipAddon)
	f.run(t, Options{})
	if f.has("claude/projects/p/big/same.jsonl") || !f.has("claude/projects/p/big/cut.jsonl") {
		t.Error("want the equal copy removed and the larger one kept")
	}
}

// Names are compared as they are on the host, not as the exchange has to
// write them; overlapping skip paths count a file once.
func TestSkippedEscapedNames(t *testing.T) {
	if core.ShareSafeName("a:b") == "a:b" || os.PathSeparator == '\\' {
		t.Skip("such names do not exist here")
	}
	f := newFixture(t)
	write(t, filepath.Join(f.claude, "a:b", "x?.txt"), "x")
	f.run(t, Options{})
	f.settings(t, `{"skip": ["a:b/x*", "a:b", "a*"]}`)
	if rep := f.run(t, Options{}); rep.Deleted != 1 || f.has("claude/a%3Ab") {
		t.Errorf("%+v", rep)
	}
}

// A link on the exchange that leads back to the originals is no copy.
func TestSkippedLinkToOriginal(t *testing.T) {
	f := newFixture(t)
	f.run(t, Options{})
	orig := filepath.Join(f.claude, "addon", "copies", "a.txt")
	write(t, orig, "x")
	symlink(t, filepath.Join(f.claude, "addon"), f.mirrored("claude/addon"))
	f.settings(t, skipAddon)
	if f.run(t, Options{}); !core.Exists(orig) {
		t.Fatal("the original was deleted through a link")
	}
}

// A broken exchange.json skips nothing, is named in the report and never
// leads to a deletion.
func TestBrokenSettings(t *testing.T) {
	f := skipLater(t)
	f.run(t, Options{})
	f.settings(t, `{"skip": [`)
	rep := f.run(t, Options{})
	if !f.has(lastCopy) || !strings.Contains(details(rep), core.SharedFile) {
		t.Errorf("%+v", rep)
	}
	os.Remove(f.mirrored(mirrorIDFile))
	if f.run(t, Options{}); !f.has(lastCopy) {
		t.Error("the last copy was removed while exchange.json was broken")
	}
}

// The same when the broken file is there on the first run after the original
// vanished, while the copy is still in the manifest.
func TestBrokenSettingsKeepVanished(t *testing.T) {
	for _, broken := range []string{`{"skip": [`, `{"skip": "addon/copies"}`, `{"skip": ["addon\\copies"]}`} {
		t.Run(broken, func(t *testing.T) {
			f := skipLater(t)
			if err := os.Remove(filepath.Join(f.claude, "addon", "notes.md")); err != nil {
				t.Fatal(err)
			}
			f.settings(t, broken)
			for _, opts := range []Options{{}, {Verify: true}} {
				if rep := f.run(t, opts); rep.Deleted != 0 || !f.has(lastCopy) || !f.has("claude/addon/notes.md") {
					t.Fatalf("broken file, run %+v: %+v", opts, rep)
				}
			}
			f.settings(t, skipAddon)
			if f.run(t, Options{}); !f.has(lastCopy) || f.has("claude/addon/notes.md") {
				t.Error("the correct file must keep the skipped copy and let the other vanished file go")
			}
		})
	}
}

// A skip path in another letter case matches nothing, also where the file
// system would find the folder: a copy is never removed while the walker
// still mirrors it.
func TestSkipComparesLetterCase(t *testing.T) {
	const key = "claude/projects/p/a.jsonl"
	f := newFixture(t)
	write(t, filepath.Join(f.claude, "projects", "p", "a.jsonl"), "one\n")
	f.run(t, Options{})
	for _, skip := range []string{"Projects/p", "projects/P", "Projects/*"} {
		f.settings(t, `{"skip": ["`+skip+`"]}`)
		r := &run{env: f.env(t), hostDir: f.mirrored(".")}
		if got := r.expandSkip(skip); len(got) != 0 {
			t.Errorf("%s leads to %v", skip, got)
		}
		if rep := f.run(t, Options{}); rep.Deleted != 0 || !f.has(key) {
			t.Errorf("%s: %+v", skip, rep)
		}
	}
}

// A skip path that covers names of the built-in list does not keep what that
// list excludes.
func TestSkipKeepsNoExcludedFiles(t *testing.T) {
	const backup, other = "claude/backups/.claude.json.backup", "claude/addon/only.txt"
	f := newFixture(t)
	write(t, filepath.Join(f.claude, "CLAUDE.md"), "rules")
	write(t, f.mirrored(backup), "account")
	write(t, f.mirrored(other), "last copy")
	f.settings(t, `{"skip": ["backups", "addon"]}`)
	if f.run(t, Options{}); f.has(backup) || !f.has(other) {
		t.Errorf("first run: backup there %v, other there %v", f.has(backup), f.has(other))
	}
	write(t, f.mirrored(backup), "account")
	if f.run(t, Options{}); f.has(backup) || !f.has(other) {
		t.Errorf("later run: backup there %v, other there %v", f.has(backup), f.has(other))
	}
	// A link that leads to the originals is not followed.
	orig := filepath.Join(f.claude, "backups", "x", "a.key")
	write(t, orig, "secret")
	symlink(t, filepath.Join(f.claude, "backups"), f.mirrored("claude/backups"))
	f.settings(t, `{"skip": ["backups/x"]}`)
	if f.run(t, Options{}); !core.Exists(orig) {
		t.Fatal("an original was deleted through a link")
	}
}
