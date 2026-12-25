package mirror

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func setElevated(t *testing.T, on bool) {
	t.Helper()
	old := elevated
	elevated = func() bool { return on }
	t.Cleanup(func() { elevated = old })
}

// A file that fails is named from its second sync in a row on. A sync with
// administrator rights that works does not hide that the others fail.
func TestFileFailures(t *testing.T) {
	f := newFixture(t)
	env := f.env(t)
	setElevated(t, false)
	rep := func(paths ...string) (r Report) {
		for _, p := range paths {
			r.Failed = append(r.Failed, FailedPath{Path: p, Error: "cannot read " + p})
		}
		return r
	}
	check := func(step, want string) {
		t.Helper()
		if got := FileProblem(env); (got == "") != (want == "") || !strings.Contains(got, want) {
			t.Errorf("%s: %q, want %q", step, got, want)
		}
		if got := Problem(env); got != "" {
			t.Errorf("%s: the whole mirror counts as failed: %q", step, got)
		}
	}
	recordOutcome(env, rep("a"), true, nil)
	check("once", "")
	if got := Failing(env); len(got.Files) != 1 || got.Files[0].Syncs != 1 || !got.Background {
		t.Errorf("once: %+v", got)
	}
	recordOutcome(env, rep("b"), true, nil)
	check("another file", "")
	recordOutcome(env, rep("c", "b"), false, nil)
	check("twice", "2 syncs in a row, since 2026-")
	if got := Failing(env); len(got.Files) != 2 || got.Files[0].Syncs != 2 || got.Files[1].Syncs != 1 || got.Background {
		t.Errorf("twice: %+v", got)
	}

	setElevated(t, true)
	recordOutcome(env, Report{}, false, nil)
	check("elevated and clean", "could not mirror b;")
	recordOutcome(env, rep("x"), false, nil)
	recordOutcome(env, rep("x"), false, nil)
	check("elevated and failed", "could not mirror b;")
	setElevated(t, false)
	recordOutcome(env, Report{}, true, nil)
	check("clean", "")

	setElevated(t, true)
	recordOutcome(env, rep("x"), false, nil)
	recordOutcome(env, rep("x"), false, nil)
	check("only elevated ones", "could not mirror x;")
	if !Failing(env).Elevated {
		t.Error("the record does not say that it is of an elevated sync")
	}
	recordOutcome(env, Report{}, true, nil)
	check("elevated and clean again", "")

	// A long list is cut, always at the same place.
	setElevated(t, false)
	var many []string
	for i := range maxFailed + 5 {
		many = append(many, fmt.Sprintf("f%03d", i))
	}
	recordOutcome(env, rep(many...), true, nil)
	recordOutcome(env, rep(many...), true, nil)
	check("many", fmt.Sprintf("f000 and %d more", maxFailed+4))

	// A run that fails as a whole says nothing new about the files.
	recordOutcome(env, Report{}, true, errors.New("refused"))
	if !strings.Contains(Problem(env), "refused") || FileProblem(env) != "" {
		t.Errorf("refused: %q, %q", Problem(env), FileProblem(env))
	}
	recordOutcome(env, rep(many...), true, nil)
	check("many again", "3 syncs in a row")
}

// What cannot be read stops nothing else, and its copies stay.
func TestUnreadableSources(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs unix permissions enforced for a non-root user")
	}
	f := newFixture(t)
	proj, away, gone := filepath.Join(f.root, "proj"), filepath.Join(f.root, "away"), filepath.Join(f.root, "closed")
	write(t, f.claudeJSON, `{"projects": {"`+proj+`": {}, "`+filepath.Join(gone, "p")+`": {}}}`)
	closed := map[string]fs.FileMode{ // the folder or file, and its mode
		filepath.Join(f.claude, "skills", "s", "references"): 0,
		filepath.Join(f.claude, "skills", "listed"):          0o444, // its names can be read, nothing else
		filepath.Join(f.claude, "agents", "file.md"):         0,
		filepath.Join(proj, ".claude"):                       0,
		away:                                                 0,
		gone:                                                 0,
	}
	sources := map[string]string{
		filepath.Join(f.claude, "skills", "s", "references", "r.md"): "claude/skills/s/references/r.md",
		filepath.Join(f.claude, "skills", "listed", "SKILL.md"):      "claude/skills/listed/SKILL.md",
		filepath.Join(f.claude, "skills", "listed", "sub", "x.md"):   "claude/skills/listed/sub/x.md",
		filepath.Join(f.claude, "agents", "file.md"):                 "claude/agents/file.md",
		filepath.Join(away, "linked", "SKILL.md"):                    "claude/skills/linked/SKILL.md",
		filepath.Join(proj, ".claude", "settings.json"):              "",
		filepath.Join(proj, ".claude", "rules", "r.md"):              "",
		filepath.Join(gone, "p", "CLAUDE.md"):                        "",
	}
	for src := range sources {
		write(t, src, "one")
	}
	symlink(t, filepath.Join(away, "linked"), filepath.Join(f.claude, "skills", "linked"))
	last := filepath.Join(f.claude, "skills", "z", "SKILL.md")
	write(t, last, "one")
	f.run(t, Options{})
	files := func() (n int) {
		t.Helper()
		if err := filepath.WalkDir(f.mirrored(""), func(_ string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				n++
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := files()

	write(t, filepath.Join(f.claude, "agents", "file.md"), "a new text")
	open := func() {
		for p := range closed {
			os.Chmod(p, 0o755)
		}
	}
	t.Cleanup(open)
	for p, mode := range closed {
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
	}
	want := len(closed) + 1 // the folder in "listed" counts too
	for i, opts := range []Options{{Background: true}, {Background: true}, {Verify: true}} {
		text := strings.Repeat("new ", i+1) // another size each time
		write(t, last, text)
		rep, err := Run(f.env(t), opts)
		if err != nil {
			t.Fatal(err)
		}
		if rep.Errors != want || len(rep.Failed) != want || rep.Deleted != 0 {
			t.Errorf("run %d: %d errors, %d deleted:\n%s", i, rep.Errors, rep.Deleted, strings.Join(rep.Details, "\n"))
		}
		for _, p := range rep.Failed {
			if !p.Denied || p.Folder != (filepath.Base(p.Path) != "file.md") {
				t.Errorf("run %d: %+v", i, p)
			}
		}
		if got := read(t, f.mirrored("claude/skills/z/SKILL.md")); got != text {
			t.Errorf("run %d: the file after the unreadable ones holds %q", i, got)
		}
		if got := files(); got != before {
			t.Errorf("run %d: %d files in the mirror, want %d", i, got, before)
		}
		for _, key := range sources {
			if key != "" && !f.has(key) {
				t.Errorf("run %d: %s is gone from the mirror", i, key)
			}
		}
	}
	if got := FileProblem(f.env(t)); !strings.HasPrefix(got, "3 syncs in a row") || strings.Contains(got, "\n") {
		t.Errorf("problem = %q", got)
	}
	open()
	f.run(t, Options{})
	if got := Failing(f.env(t)); len(got.Files) != 0 {
		t.Errorf("after the repair: %+v", got)
	}
}
