package mirror

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

func (f *fixture) id(t *testing.T) (string, int64) {
	t.Helper()
	return core.ReadMirrorID(f.mirrored(""))
}

// Two computers that look the same and use one host name: whoever takes the
// name over gives the mirror a new id, and the former owner is refused instead
// of taking it back.
func TestTakeOverShutsOutTheFormerOwner(t *testing.T) {
	f := newFixture(t)
	write(t, filepath.Join(f.claude, "CLAUDE.md"), "rules of one")
	f.run(t, Options{})
	first, _ := f.id(t)

	one, two := f.state, filepath.Join(f.root, "state-two")
	mkdir(t, two)
	t.Setenv("CLAUDE_EXCHANGE_STATE_DIR", two)
	write(t, filepath.Join(f.claude, "CLAUDE.md"), "the rules of two")
	f.run(t, Options{TakeOver: true})
	second, _ := f.id(t)
	if second == first {
		t.Fatalf("the mirror kept the id %s", first)
	}
	if ids := core.OwnMirrorIDs(two); len(ids) != 2 || ids[0] != second || ids[1] != first {
		t.Errorf("ids of the new owner = %q", ids)
	}
	f.run(t, Options{})

	t.Setenv("CLAUDE_EXCHANGE_STATE_DIR", one)
	write(t, filepath.Join(f.claude, "CLAUDE.md"), "rules of one again")
	if _, err := Run(f.env(t), Options{}); err == nil || !strings.Contains(err.Error(), "claude-exchange install --host NAME") {
		t.Errorf("the former owner got %v, want a refusal", err)
	}
	if got := read(t, f.mirrored("claude/CLAUDE.md")); got != "the rules of two" {
		t.Errorf("the mirror holds %q", got)
	}
}

// The home folder was copied to a second computer, or the disk was cloned, and
// both use one exchange: both have the state dir with the mirror id.
func TestCopiedHome(t *testing.T) {
	f := newFixture(t)
	rules := filepath.Join(f.claude, "CLAUDE.md")
	at := func(state, now, text string, opts Options) error {
		t.Helper()
		t.Setenv("CLAUDE_EXCHANGE_STATE_DIR", state)
		t.Setenv("CLAUDE_EXCHANGE_NOW", "2026-12-19T"+now+":00Z")
		write(t, rules, text)
		_, err := Run(f.env(t), opts)
		return err
	}
	refused := func(err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "copy") || !strings.Contains(err.Error(), "claude-exchange install --host NAME") ||
			!strings.Contains(err.Error(), "claude-exchange install --host "+testHost) {
			t.Errorf("got %v, want a refusal", err)
		}
	}
	one, two := f.state, filepath.Join(f.root, "state-two")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(at(one, "10:00", "both", Options{}))
	copyTree(t, one, two)

	must(at(one, "10:10", "rules of one", Options{}))
	refused(at(two, "10:20", "the rules of two", Options{}))
	refused(at(two, "10:30", "the rules of two", Options{Verify: true}))
	// Only the time tells when both reached the same generation.
	m, err := readManifest(filepath.Join(two, "manifest.json"))
	must(err)
	_, m.Generation = f.id(t)
	must(writeManifest(filepath.Join(two, "manifest.json"), m))
	refused(at(two, "10:40", "the rules of two", Options{}))
	if got := read(t, f.mirrored("claude/CLAUDE.md")); got != "rules of one" {
		t.Errorf("the mirror holds %q", got)
	}
	must(at(one, "10:50", "rules of one, later", Options{}))

	// The computer that keeps the name says so; the other one stays out.
	first, _ := f.id(t)
	must(at(two, "11:00", "the rules of two", Options{TakeOver: true}))
	if id, _ := f.id(t); id == first {
		t.Error("the mirror kept its id")
	}
	must(at(two, "11:10", "more rules of two", Options{}))
	if err := at(one, "11:20", "rules of one", Options{}); err == nil {
		t.Error("the other computer still writes")
	}
}

// A session of an earlier version that was open during the update syncs once
// more: without a change it writes a new last_sync and nothing else, which
// this state dir does not know of.
func TestLastSyncOfAnEarlierVersion(t *testing.T) {
	f := newFixture(t)
	rules, path := filepath.Join(f.claude, "CLAUDE.md"), f.mirrored("host.json")
	at := func(now, text string) error {
		t.Setenv("CLAUDE_EXCHANGE_NOW", "2026-12-19T"+now+":00Z")
		write(t, rules, text)
		_, err := Run(f.env(t), Options{})
		return err
	}
	if err := errors.Join(at("10:00", "one"), at("10:10", "one, two")); err != nil {
		t.Fatal(err)
	}
	stamp := func(version string, hour int) {
		t.Helper()
		info, err := core.ReadHostInfo(path)
		if err != nil {
			t.Fatal(err)
		}
		info.CxVersion, info.LastSync = version, time.Date(2026, 12, 19, hour, 0, 0, 0, time.UTC)
		if err := core.WriteHostInfo(path, info); err != nil {
			t.Fatal(err)
		}
	}
	stamp("1.3.0", 17)
	if err := at("17:10", "one, two"); err != nil {
		t.Errorf("after a sync of 1.3.0: %v", err)
	}
	if err := at("17:20", "one, two, three"); err != nil {
		t.Errorf("the next sync: %v", err)
	}
	// A copied computer with 1.3.0 that changed something is still noticed, and
	// so is one with this version.
	id, gen := f.id(t)
	stamp("1.3.0", 18)
	write(t, f.mirrored(mirrorIDFile), fmt.Sprintf("%s %d\n", id, gen+1))
	if at("18:10", "one") == nil {
		t.Error("the generation of another computer is accepted")
	}
	write(t, f.mirrored(mirrorIDFile), fmt.Sprintf("%s %d\n", id, gen))
	stamp("1.4.0", 18)
	if at("18:20", "one") == nil {
		t.Error("the last_sync of another computer is accepted")
	}
}

// A run that ends anywhere between its last writes is not taken for another
// computer.
func TestStoppedWhileFinishing(t *testing.T) {
	f := newFixture(t)
	rules, manifestFile := filepath.Join(f.claude, "CLAUDE.md"), filepath.Join(f.state, "manifest.json")
	run := func(now, text string) {
		t.Helper()
		t.Setenv("CLAUDE_EXCHANGE_NOW", "2026-12-19T"+now+":00Z")
		write(t, rules, text)
		f.run(t, Options{})
	}
	run("10:00", "one")
	run("11:00", "one, two")
	files := []string{mirrorIDFile, "host.json"}
	for back := 1; back <= len(files); back++ { // the last writes did not happen
		var old []string
		for _, n := range files[:back] {
			old = append(old, read(t, f.mirrored(n)))
		}
		run(fmt.Sprintf("1%d:10", back+1), fmt.Sprint("changed ", back))
		for i, n := range files[:back] {
			write(t, f.mirrored(n), old[i])
		}
		_, before := f.id(t)
		run(fmt.Sprintf("1%d:20", back+1), fmt.Sprint("changed ", back))
		if _, gen := f.id(t); gen < before+2 {
			t.Errorf("generation %d after %d", gen, before)
		}
	}
	// A manifest of a version that did not remember its times.
	m, err := readManifest(manifestFile)
	if err != nil {
		t.Fatal(err)
	}
	m.Written, m.Generation = nil, m.Generation-1
	if err := writeManifest(manifestFile, m); err != nil {
		t.Fatal(err)
	}
	run("15:00", "from the new version")
}

// A run that was stopped after it copied something leaves a sign, so that the
// next one raises the generation although it finds nothing to copy.
func TestGenerationAfterAnInterruptedRun(t *testing.T) {
	f := newFixture(t)
	write(t, filepath.Join(f.claude, "CLAUDE.md"), "rules")
	f.run(t, Options{})
	_, before := f.id(t)
	for i := range 3 {
		write(t, filepath.Join(f.claude, "projects", "p", fmt.Sprint(i, ".jsonl")), "x")
	}
	old := copyFile
	t.Cleanup(func() { copyFile = old })
	stop := false
	// The run ends early: the share stops being writable after one file.
	hosts := f.mirrored("")
	copyFile = func(src, dst string) error {
		if stop {
			_ = os.Chmod(hosts, 0o500)
			return os.ErrPermission
		}
		stop = true
		return old(src, dst)
	}
	_, err := Run(f.env(t), Options{})
	_ = os.Chmod(hosts, 0o755)
	copyFile = old
	if err == nil {
		t.Skip("this user can write everywhere")
	}
	if _, gen := f.id(t); gen != before {
		t.Fatalf("the interrupted run raised the generation to %d", gen)
	}
	// Claude Code removed what was not copied yet.
	for i := range 3 {
		if name := fmt.Sprint(i, ".jsonl"); !f.has("claude/projects/p/" + name) {
			os.Remove(filepath.Join(f.claude, "projects", "p", name))
		}
	}
	rep := f.run(t, Options{})
	if _, gen := f.id(t); rep.Copied != 0 || gen != before+1 {
		t.Errorf("next run: %d copied, generation %d, want 0 and %d", rep.Copied, gen, before+1)
	}
	f.run(t, Options{})
	if _, gen := f.id(t); gen != before+1 {
		t.Errorf("a run without changes raised the generation to %d", gen)
	}
}

// The share went back in time: a setting that was removed since is removed
// again, and the generation is higher than any before.
func TestShareRestoredFromBackup(t *testing.T) {
	f := newFixture(t)
	skill := filepath.Join(f.claude, "skills", "old", "SKILL.md")
	write(t, skill, "old skill")
	write(t, filepath.Join(f.claude, "projects", "p", "s.jsonl"), "line")
	f.run(t, Options{})
	backup := filepath.Join(f.root, "backup")
	if err := os.CopyFS(backup, os.DirFS(f.share)); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(filepath.Dir(skill))
	os.Remove(filepath.Join(f.claude, "projects", "p", "s.jsonl"))
	f.run(t, Options{})
	_, gen := f.id(t)

	os.RemoveAll(f.share)
	if err := os.CopyFS(f.share, os.DirFS(backup)); err != nil {
		t.Fatal(err)
	}
	f.run(t, Options{})
	if f.has("claude/skills/old/SKILL.md") {
		t.Error("the removed skill is back in the mirror")
	}
	if !f.has("claude/projects/p/s.jsonl") {
		t.Error("an archived transcript was removed")
	}
	if _, now := f.id(t); now != gen+1 {
		t.Errorf("generation %d, want %d", now, gen+1)
	}
}

// A path that was a file and is a folder now, or the other way round.
func TestFileBecomesFolder(t *testing.T) {
	for _, area := range []string{"skills", "projects/p"} {
		for _, toFolder := range []bool{true, false} {
			t.Run(fmt.Sprint(area, toFolder), func(t *testing.T) {
				f := newFixture(t)
				x := filepath.Join(f.claude, filepath.FromSlash(area), "x")
				file, inside := x, filepath.Join(x, "a", "y")
				was, is := file, inside
				if !toFolder {
					was, is = inside, file
				}
				write(t, was, "before")
				f.run(t, Options{})
				os.RemoveAll(x)
				write(t, is, "after")
				f.run(t, Options{})
				rel, _ := filepath.Rel(f.claude, is)
				if got := read(t, f.mirrored("claude/"+filepath.ToSlash(rel))); got != "after" {
					t.Errorf("the mirror holds %q", got)
				}
				kept, _ := filepath.Glob(f.mirrored("claude/" + area + "/x.cx-*"))
				if want := area != "skills"; (len(kept) == 1) != want {
					t.Errorf("earlier copies: %q", kept)
				}
			})
		}
	}
}

// What made a run fail is kept until one works, for doctor, status and the
// session start.
func TestProblem(t *testing.T) {
	f := newFixture(t)
	write(t, filepath.Join(f.claude, "CLAUDE.md"), "rules")
	f.run(t, Options{})
	id := read(t, f.mirrored(mirrorIDFile))
	write(t, f.mirrored(mirrorIDFile), "0123456789abcdef 7\n") // another install took the name
	fail := func(now string) string {
		t.Helper()
		t.Setenv("CLAUDE_EXCHANGE_NOW", now)
		if _, err := Run(f.env(t), Options{}); err == nil {
			t.Fatal("the run was not refused")
		}
		return Problem(f.env(t))
	}
	first := fail("2026-12-20T10:00:00Z")
	if !strings.Contains(first, "claude-exchange install --host "+testHost) || strings.Contains(first, "\n") {
		t.Errorf("problem = %q", first)
	}
	if later := fail("2026-12-22T10:00:00Z"); later != first {
		t.Errorf("two days later: %q, want the time of the first failure", later)
	}
	env := f.env(t)
	for _, err := range []error{ErrBusy, ErrInterrupted, &core.ShareError{Reason: "not mounted"}} {
		if recordOutcome(env, Report{}, false, err); Problem(env) != first {
			t.Errorf("after %v: %q", err, Problem(env))
		}
	}
	other := *env
	other.Host = "another"
	if got := Problem(&other); got != "" {
		t.Errorf("under another name: %q", got)
	}
	write(t, f.mirrored(mirrorIDFile), id)
	f.run(t, Options{DryRun: true})
	if Problem(env) != first {
		t.Error("a dry run changed the record")
	}
	f.run(t, Options{})
	if got := Problem(env); got != "" {
		t.Errorf("after a run that worked: %q", got)
	}
}

// A home folder copied with its settings and state to another place on the same
// computer, for a test for example, does not write over the mirror of the
// first one. A home folder that was moved goes on with its mirror.
func TestCopiedHomeOnOneComputer(t *testing.T) {
	f := newFixture(t)
	home := func(name string) string {
		dir := filepath.Join(f.root, name)
		t.Setenv("CLAUDE_EXCHANGE_HOME", dir)
		t.Setenv("CLAUDE_EXCHANGE_CONFIG_DIR", "")
		t.Setenv("CLAUDE_EXCHANGE_STATE_DIR", "")
		t.Setenv("CLAUDE_EXCHANGE_CLAUDE_DIR", "")
		t.Setenv("CLAUDE_EXCHANGE_CLAUDE_JSON", "")
		return dir
	}
	first := home("first")
	write(t, filepath.Join(first, ".claude", "CLAUDE.md"), "rules")
	f.run(t, Options{})
	before, _ := f.id(t)

	second := filepath.Join(f.root, "second")
	if err := os.CopyFS(second, os.DirFS(first)); err != nil {
		t.Fatal(err)
	}
	home("second")
	write(t, filepath.Join(second, ".claude", "CLAUDE.md"), "test rules")
	_, err := Run(f.env(t), Options{})
	for _, want := range []string{first, second, "claude-exchange install --host NAME", "claude-exchange install --host " + testHost} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Run = %v, want %q in it", err, want)
		}
	}
	if id, _ := f.id(t); id != before || read(t, f.mirrored("claude/CLAUDE.md")) != "rules" {
		t.Error("the copy changed the mirror")
	}
	home("first")
	f.run(t, Options{})

	moved := filepath.Join(f.root, "moved")
	if err := os.Rename(first, moved); err != nil {
		t.Fatal(err)
	}
	home("moved")
	write(t, filepath.Join(moved, ".claude", "CLAUDE.md"), "rules after the move")
	f.run(t, Options{})
	if got := read(t, f.mirrored("claude/CLAUDE.md")); got != "rules after the move" {
		t.Errorf("after the move the mirror holds %q", got)
	}

	// The copy may still take the name on purpose, and has the mirror alone then.
	home("second")
	f.run(t, Options{TakeOver: true})
	if id, _ := f.id(t); id == before || read(t, f.mirrored("claude/CLAUDE.md")) != "test rules" {
		t.Errorf("the takeover kept the id %s, or did not mirror", id)
	}
	f.run(t, Options{})
	home("moved")
	if _, err := Run(f.env(t), Options{}); err == nil {
		t.Error("the former owner took the mirror back")
	}
}

// CLAUDE_CONFIG_DIR in one shell does not swap the mirror of the host for that
// of a second Claude folder. After install, or when the first one is gone, it
// does.
func TestSecondClaudeFolderFromTheVariable(t *testing.T) {
	f := newFixture(t)
	f.run(t, Options{})
	env := f.env(t)
	second := filepath.Join(f.root, "claude-two")
	write(t, filepath.Join(second, "CLAUDE.md"), "rules of two")
	env.ClaudeDir, env.ClaudeFromVar = second, true
	if _, err := Run(env, Options{}); err == nil || !strings.Contains(err.Error(), second) || !strings.Contains(err.Error(), "run claude-exchange install") {
		t.Errorf("Run = %v, want a refusal", err)
	}
	if f.has("claude/CLAUDE.md") {
		t.Error("the second Claude folder was mirrored")
	}
	env.Config.ClaudeDir = second
	if _, err := Run(env, Options{}); err != nil || read(t, f.mirrored("claude/CLAUDE.md")) != "rules of two" {
		t.Errorf("after install: %v", err)
	}
}
