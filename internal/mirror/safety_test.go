package mirror

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// The configured .claude.json inside the Claude dir (CLAUDE_CONFIG_DIR) and
// its backups hold account data: only the filtered claude.json may reach
// the share.
func TestClaudeJSONInsideClaudeDirIsNotCopiedRaw(t *testing.T) {
	f := newFixture(t)
	inside := filepath.Join(f.claude, ".claude.json")
	t.Setenv("CLAUDE_EXCHANGE_CLAUDE_JSON", inside)
	secret := `{"oauthAccount":{"emailAddress":"FAKE-SECRET@example.invalid"},"userID":"FAKE-SECRET-ID","mcpServers":{"m":{"command":"x"}}}`
	write(t, inside, secret)
	write(t, inside+".backup", secret)
	write(t, inside+".backup.1734567890", secret)
	write(t, inside+".corrupted.1734567890", secret)
	write(t, filepath.Join(f.claude, "CLAUDE.md"), "rules")
	f.run(t, Options{})

	hostDir := filepath.Join(f.share, "hosts", testHost)
	filepath.WalkDir(hostDir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.Contains(read(t, path), "FAKE-SECRET") {
			t.Errorf("account data on the share in %s", path)
		}
		return nil
	})
	if !f.has("claude.json") || !strings.Contains(read(t, f.mirrored("claude.json")), `"m"`) {
		t.Error("the filtered claude.json is missing")
	}
	if !f.has("claude/CLAUDE.md") {
		t.Error("the rest of the Claude dir was not mirrored")
	}
}

// writeHostJSON puts a host.json on the share for the test host.
func writeHostJSON(t *testing.T, f *fixture, info core.HostInfo) {
	t.Helper()
	info.Host = testHost
	if err := core.WriteHostInfo(f.mirrored("host.json"), info); err != nil {
		t.Fatal(err)
	}
}

// A folder with files from before the first run (no .mirror-id) is cleaned on the
// first run: secret-bearing and skipped files always, stale files only when
// host.json says the folder is this install's. Archive zones are kept.
func TestFirstRunCleansLeftovers(t *testing.T) {
	for _, own := range []bool{true, false} {
		t.Run(map[bool]string{true: "own host.json", false: "no host.json"}[own], func(t *testing.T) {
			f := newFixture(t)
			write(t, filepath.Join(f.claude, "skills", "keep", "SKILL.md"), "keep")
			leftovers := map[string]bool{ // key → removed
				"claude/backups/.claude.json.backup.1": true,
				"claude/.claude.json":                  true,
				"claude/.credentials.json":             true,
				"claude/sessions/1.json":               true,
				"claude/plugins/cache/x/y.js":          true,
				"claude/skills/old/SKILL.md":           own,
				"project-files/-gone/CLAUDE.md":        own,
				"claude/projects/-p/s.jsonl":           false,
				"claude/history.jsonl":                 false,
				"scratch/a.txt":                        false,
				"desktop-app/x":                        false,
			}
			for key := range leftovers {
				write(t, f.mirrored(key), "old")
			}
			if own {
				writeHostJSON(t, f, f.env(t).LocalHostInfo())
			}
			rep := f.run(t, Options{})
			for key, removed := range leftovers {
				if f.has(key) == removed {
					t.Errorf("%s present = %v, want %v", key, f.has(key), !removed)
				}
			}
			if !f.has("claude/skills/keep/SKILL.md") {
				t.Error("a mirrored file was removed")
			}
			if !strings.Contains(strings.Join(rep.Details, "\n"), "in the folder before the first run") {
				t.Errorf("cleanup not reported: %v", rep.Details)
			}
			// Later runs delete nothing they did not mirror.
			write(t, f.mirrored("claude/skills/later/SKILL.md"), "x")
			f.run(t, Options{Verify: true})
			if !f.has("claude/skills/later/SKILL.md") {
				t.Error("a later run removed a file claude-exchange did not mirror")
			}
		})
	}
}

// A host name that belongs to another install is refused before anything is
// written; an explicit takeover is allowed.
func TestRefusesAnotherInstallsFolder(t *testing.T) {
	f := newFixture(t)
	write(t, filepath.Join(f.claude, "CLAUDE.md"), "linux rules")
	write(t, f.mirrored("claude/CLAUDE.md"), "windows rules")
	write(t, f.mirrored(mirrorIDFile), "aaaaaaaaaaaaaaaa 3\n")
	writeHostJSON(t, f, core.HostInfo{OS: "otheros", User: "someone"})

	_, err := Run(f.env(t), Options{})
	if err == nil || !strings.Contains(err.Error(), "claude-exchange install --host") {
		t.Fatalf("Run = %v, want a refusal naming claude-exchange install --host", err)
	}
	if read(t, f.mirrored("claude/CLAUDE.md")) != "windows rules" {
		t.Fatal("the other install's mirror was overwritten")
	}
	if info, _ := core.ReadHostInfo(f.mirrored("host.json")); info.OS != "otheros" {
		t.Fatal("the other install's host.json was overwritten")
	}

	rep, err := Run(f.env(t), Options{TakeOver: true})
	if err != nil || rep.Errors != 0 {
		t.Fatalf("takeover: %v %v", err, rep.Details)
	}
	if read(t, f.mirrored("claude/CLAUDE.md")) != "linux rules" {
		t.Error("takeover did not mirror")
	}
	// From now on the folder is ours: normal runs work.
	f.run(t, Options{})
}

// A second home folder on the same computer, or a first sync there without any
// setup, does not write over the mirror of the first one. The first one goes on
// also when its Claude folder moves, and gets its folder back without its state.
func TestSecondHomeOnOneComputer(t *testing.T) {
	f := newFixture(t)
	rules := filepath.Join(f.claude, "CLAUDE.md")
	write(t, rules, "rules")
	f.run(t, Options{})
	first := filepath.Join(f.root, "home")

	second := filepath.Join(f.root, "second")
	t.Setenv("CLAUDE_EXCHANGE_HOME", second)
	t.Setenv("CLAUDE_EXCHANGE_STATE_DIR", filepath.Join(f.root, "state-two"))
	t.Setenv("CLAUDE_EXCHANGE_CLAUDE_DIR", filepath.Join(second, ".claude"))
	write(t, filepath.Join(second, ".claude", "CLAUDE.md"), "test rules")
	refused := func(texts ...string) {
		t.Helper()
		_, err := Run(f.env(t), Options{})
		for _, want := range append(texts, "claude-exchange install --host NAME", "claude-exchange install --host "+testHost) {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("Run = %v, want %q in it", err, want)
			}
		}
		if got := read(t, f.mirrored("claude/CLAUDE.md")); got != "rules" {
			t.Errorf("the mirror holds %q", got)
		}
	}
	refused(first, second)
	os.Remove(f.mirrored(mirrorIDFile)) // of a mirror without an id
	refused(first, second)
	t.Setenv("CLAUDE_EXCHANGE_HOME", first)
	refused(f.claude, filepath.Join(second, ".claude"))

	t.Setenv("CLAUDE_EXCHANGE_CLAUDE_DIR", f.claude)
	f.run(t, Options{})
	t.Setenv("CLAUDE_EXCHANGE_CLAUDE_DIR", filepath.Join(second, ".claude"))
	f.run(t, Options{})
	if got := read(t, f.mirrored("claude/CLAUDE.md")); got != "test rules" {
		t.Errorf("after the Claude folder moved the mirror holds %q", got)
	}
}

// A share restored from an older image keeps the same mirror id but an older
// generation: the next run compares against the share and repairs it.
func TestRestoredShareIsRepaired(t *testing.T) {
	f := newFixture(t)
	src := filepath.Join(f.claude, "CLAUDE.md")
	write(t, src, "v1")
	write(t, filepath.Join(f.claude, "skills", "a", "SKILL.md"), "a")
	f.run(t, Options{})
	hostDir := filepath.Join(f.share, "hosts", testHost)
	image := filepath.Join(f.root, "image")
	copyTree(t, hostDir, image)

	write(t, src, "v2 longer")
	f.run(t, Options{})

	os.RemoveAll(hostDir)
	copyTree(t, image, hostDir)
	os.Remove(f.mirrored("claude/skills/a/SKILL.md"))
	rep := f.run(t, Options{})
	if read(t, f.mirrored("claude/CLAUDE.md")) != "v2 longer" || !f.has("claude/skills/a/SKILL.md") {
		t.Errorf("restored share not repaired: %+v", rep)
	}
	// And the run after that is trusted again.
	if rep := f.run(t, Options{}); rep.Copied != 0 {
		t.Errorf("run after the repair copied %d", rep.Copied)
	}
}

func copyTree(t *testing.T, from, to string) {
	t.Helper()
	filepath.WalkDir(from, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(from, path)
		dst := filepath.Join(to, rel)
		if d.IsDir() {
			mkdir(t, dst)
			return nil
		}
		info, _ := d.Info()
		write(t, dst, read(t, path))
		os.Chtimes(dst, info.ModTime(), info.ModTime())
		return nil
	})
}

// Once a day the share is compared even when the manifest is trusted, so a
// file lost to a file-system repair comes back without a manual --verify.
func TestDailyVerify(t *testing.T) {
	f := newFixture(t)
	write(t, filepath.Join(f.claude, "settings.json"), "{}")
	f.run(t, Options{})
	os.Remove(f.mirrored("claude/settings.json"))
	if f.run(t, Options{}); f.has("claude/settings.json") {
		t.Fatal("a trusted run within the day looked at the share")
	}
	path := filepath.Join(f.state, "manifest.json")
	m, _ := readManifest(path)
	m.LastVerify = time.Now().Add(-25 * time.Hour).UTC().Format(time.RFC3339)
	writeManifest(path, m)
	f.run(t, Options{})
	if !f.has("claude/settings.json") {
		t.Error("the daily verify did not repair the share")
	}
}

// On a case-insensitive share a rename that changes only the letter case
// must not delete the copy just written. Simulated with a symlink: the old
// name leads to the same file as the new one, as on NTFS.
func TestCaseOnlyRenameKeepsTheCopy(t *testing.T) {
	f := newFixture(t)
	write(t, filepath.Join(f.claude, "agents", "Foo.md"), "agent")
	f.run(t, Options{})
	os.Rename(filepath.Join(f.claude, "agents", "Foo.md"), filepath.Join(f.claude, "agents", "foo.md"))
	// What NTFS does: either spelling opens the same entry.
	os.Rename(f.mirrored("claude/agents/Foo.md"), f.mirrored("claude/agents/foo.md"))
	symlink(t, "foo.md", f.mirrored("claude/agents/Foo.md"))
	rep := f.run(t, Options{})
	// Deleting the old name would delete the only file on NTFS.
	if rep.Deleted != 0 || !f.has("claude/agents/Foo.md") || read(t, f.mirrored("claude/agents/foo.md")) != "agent" {
		t.Fatalf("the old name was deleted (%+v)", rep)
	}

	// On a case-sensitive share the old name is a separate file and goes.
	write(t, filepath.Join(f.claude, "agents", "Bar.md"), "b")
	f.run(t, Options{})
	os.Rename(filepath.Join(f.claude, "agents", "Bar.md"), filepath.Join(f.claude, "agents", "bar.md"))
	f.run(t, Options{})
	if !f.has("claude/agents/bar.md") {
		t.Error("bar.md missing")
	}
	if a, errA := os.Lstat(f.mirrored("claude/agents/Bar.md")); errA == nil {
		if b, _ := os.Lstat(f.mirrored("claude/agents/bar.md")); !os.SameFile(a, b) {
			t.Error("the old name, a separate file, was not deleted")
		}
	}
}

// A .jsonl edited before its last 4 KB and then grown is copied in full.
func TestAppendNeedsMatchingHead(t *testing.T) {
	f := newFixture(t)
	src := filepath.Join(f.claude, "projects", "-p", "s.jsonl")
	var b strings.Builder
	for i := 0; i < 400; i++ {
		b.WriteString(`{"n":1,"status":"open"}` + "\n")
	}
	write(t, src, b.String())
	f.run(t, Options{})
	edited := strings.Replace(b.String(), `"open"`, `"done"`, 1) + `{"n":2,"status":"open"}` + "\n"
	write(t, src, edited)
	rep := f.run(t, Options{})
	if rep.Appended != 0 || rep.Copied != 1 {
		t.Errorf("edited head: %+v", rep)
	}
	if read(t, f.mirrored("claude/projects/-p/s.jsonl")) != edited {
		t.Error("mirror differs from the source")
	}
}

// In the archive zones a source that shrank does not silently replace the
// larger copy: the old copy is kept under a new name.
func TestArchiveKeepsLargerCopy(t *testing.T) {
	f := newFixture(t)
	notes := filepath.Join(f.scratch, "notes.txt")
	write(t, notes, strings.Repeat("x", 5000))
	f.run(t, Options{})
	write(t, notes, "short")
	rep := f.run(t, Options{})
	if read(t, f.mirrored("scratch/notes.txt")) != "short" {
		t.Error("the new version was not mirrored")
	}
	matches, _ := filepath.Glob(f.mirrored("scratch/notes.txt.cx-*"))
	if len(matches) != 1 || len(read(t, matches[0])) != 5000 {
		t.Fatalf("kept copies: %v (details %v)", matches, rep.Details)
	}
	// Outside the archive zones a smaller version simply replaces the copy.
	cfg := filepath.Join(f.claude, "CLAUDE.md")
	write(t, cfg, "long long long")
	f.run(t, Options{})
	write(t, cfg, "s")
	f.run(t, Options{})
	if m, _ := filepath.Glob(f.mirrored("claude/CLAUDE.md.cx-*")); len(m) != 0 {
		t.Errorf("copies kept outside the archive: %v", m)
	}
}

// Temp files of an interrupted copy are removed by the next run that looks
// at the share; fresh ones (a copy in progress) are left alone.
func TestTempLeftoversRemoved(t *testing.T) {
	f := newFixture(t)
	write(t, filepath.Join(f.claude, "projects", "-p", "s.jsonl"), "{}\n")
	f.run(t, Options{})
	old := f.mirrored("claude/projects/-p/.s.jsonl.123456.tmp")
	fresh := f.mirrored("claude/projects/-p/.s.jsonl.654321.tmp")
	write(t, old, "partial")
	write(t, fresh, "partial")
	past := time.Now().Add(-time.Hour)
	os.Chtimes(old, past, past)
	f.run(t, Options{Verify: true})
	if f.has("claude/projects/-p/.s.jsonl.123456.tmp") {
		t.Error("old temp file left on the share")
	}
	if !f.has("claude/projects/-p/.s.jsonl.654321.tmp") {
		t.Error("a fresh temp file was removed")
	}
}

func TestLastRunAndGeneration(t *testing.T) {
	f := newFixture(t)
	if !LastRun(f.state).IsZero() {
		t.Fatal("LastRun before any run")
	}
	write(t, filepath.Join(f.claude, "a.md"), "a")
	f.run(t, Options{})
	if time.Since(LastRun(f.state)) > time.Minute {
		t.Error("LastRun not recorded")
	}
	id, gen := core.ReadMirrorID(f.mirrored(""))
	var m manifest
	json.Unmarshal([]byte(read(t, filepath.Join(f.state, "manifest.json"))), &m)
	if id == "" || gen != m.Generation || gen == 0 {
		t.Errorf("share id %q gen %d, manifest gen %d", id, gen, m.Generation)
	}
	before := read(t, f.mirrored(mirrorIDFile))
	f.run(t, Options{})
	if read(t, f.mirrored(mirrorIDFile)) != before {
		t.Error("a no-change run bumped the generation")
	}
}
