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
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/core/ojson"
)

const testHost = "testhost"

// fixture is an isolated host: Claude dir, .claude.json, scratch, state and
// a share, all inside one temp dir.
type fixture struct {
	root, claude, claudeJSON, scratch, state, share string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	f := &fixture{
		root:       root,
		claude:     filepath.Join(root, "claude"),
		claudeJSON: filepath.Join(root, "claude.json"),
		scratch:    filepath.Join(root, "scratch"),
		state:      filepath.Join(root, "state"),
		share:      filepath.Join(root, "share"),
	}
	for _, d := range []string{f.claude, f.scratch, f.state, f.share} {
		mkdir(t, d)
	}
	write(t, filepath.Join(f.share, core.MarkerFile), "1")
	t.Setenv("CLAUDE_EXCHANGE_HOME", filepath.Join(root, "home"))
	t.Setenv("CLAUDE_EXCHANGE_CONFIG_DIR", filepath.Join(root, "config"))
	t.Setenv("CLAUDE_EXCHANGE_STATE_DIR", f.state)
	t.Setenv("CLAUDE_EXCHANGE_SHARE", f.share)
	t.Setenv("CLAUDE_EXCHANGE_HOST", testHost)
	t.Setenv("CLAUDE_EXCHANGE_CLAUDE_DIR", f.claude)
	t.Setenv("CLAUDE_EXCHANGE_CLAUDE_JSON", f.claudeJSON)
	t.Setenv("CLAUDE_EXCHANGE_SCRATCH", f.scratch)
	t.Setenv("CLAUDE_EXCHANGE_NOW", "2026-12-19T10:00:00Z")
	return f
}

func (f *fixture) env(t *testing.T) *core.Env {
	t.Helper()
	env, err := core.Load()
	if err != nil {
		t.Fatal(err)
	}
	return env
}

func (f *fixture) run(t *testing.T, opts Options) Report {
	t.Helper()
	rep, err := Run(f.env(t), opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if rep.Errors != 0 {
		t.Fatalf("Run reported %d errors: %v", rep.Errors, rep.Details)
	}
	return rep
}

// mirrored is the share path of a destination key.
func (f *fixture) mirrored(key string) string {
	return filepath.Join(f.share, "hosts", testHost, filepath.FromSlash(key))
}

func (f *fixture) has(key string) bool {
	_, err := os.Lstat(f.mirrored(key))
	return err == nil
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	mkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	mkdir(t, filepath.Dir(link))
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if st, err := os.Lstat(link); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Skip("symlinks do not work here")
	}
}

func TestSkipList(t *testing.T) {
	f := newFixture(t)
	cases := []struct {
		rel  string
		want bool
	}{
		// Default include, including unknown new entries.
		{"settings.json", true},
		{"CLAUDE.md", true},
		{"brand-new-feature/data.json", true},
		{".some-new-dotfile", true},
		{"agents/reviewer.md", true},
		// Top-level names are skipped only at the top.
		{"agents/cache/note.md", true},
		{"skills/sessions/SKILL.md", true},
		// Top-level skip list.
		{".credentials.json", false},
		{"backups/settings.json", false},
		{"cache/x", false},
		{"mcp-discovery-cache/x", false},
		{"mcp-needs-auth-cache.json", false},
		{"paste-cache/x", false},
		{"sessions/x.json", false},
		{"session-env/x", false},
		{"shell-snapshots/x.sh", false},
		{"daemon/x", false},
		{"daemon.log", false},
		{"daemon.status.json", false},
		{"daemon-auth-status.json", false},
		{"daemon-auth-cooldown", false},
		{"jobs/x", false},
		{"state/x", false},
		{"telemetry/x", false},
		{"usage/x", false},
		{"stats-cache.json", false},
		{"statsig/x", false},
		{"ide/x.json", false},
		{"chrome/x", false},
		{"debug/x.txt", false},
		{"downloads/x", false},
		{"feedback/x", false},
		{".last-cleanup", false},
		{".last-update-result.json", false},
		{"skills/synced/a/SKILL.md", false},
		// plugins/ allowlist.
		{"plugins/installed_plugins.json", true},
		{"plugins/known_marketplaces.json", true},
		{"plugins/blocklist.json", false},
		{"plugins/cache/mkt/p/1.0/plugin.json", false},
		{"plugins/marketplaces/mkt/README.md", false},
		// Anywhere patterns.
		{"daemon.lock", false},
		{"scheduled_tasks.lock", false},
		{"todos/a.lock", false},
		{"skills/s/secret.key", false},
		{"agents/x.tmp", false},
		{"hooks/run.sock", false},
		{"skills/s/node_modules/pkg/index.js", false},
		{"hooks/__pycache__/x.pyc", false},
		{"skills/s/.git/config", false},
		{"skills/s/script.py", true},
	}
	for _, c := range cases {
		write(t, filepath.Join(f.claude, filepath.FromSlash(c.rel)), "x")
	}
	f.run(t, Options{})
	for _, c := range cases {
		if got := f.has("claude/" + c.rel); got != c.want {
			t.Errorf("%s mirrored = %v, want %v", c.rel, got, c.want)
		}
	}
}

func TestSymlinks(t *testing.T) {
	f := newFixture(t)
	ext := filepath.Join(f.root, "external-skill")
	write(t, filepath.Join(ext, "SKILL.md"), "linked skill")
	write(t, filepath.Join(ext, "sub", "helper.sh"), "echo")
	extFile := filepath.Join(f.root, "external-agent.md")
	write(t, extFile, "agent")
	write(t, filepath.Join(f.claude, "skills", "real", "SKILL.md"), "real")

	symlink(t, ext, filepath.Join(f.claude, "skills", "linked"))
	symlink(t, ext, filepath.Join(f.claude, "commands", "linked-cmds"))
	symlink(t, f.claude, filepath.Join(f.claude, "skills", "loop-root"))
	symlink(t, filepath.Join(f.claude, "agents"), filepath.Join(f.claude, "agents", "loop-self"))
	// A link to a sibling folder is no loop: it is copied once more.
	symlink(t, filepath.Join(f.claude, "skills", "real"), filepath.Join(f.claude, "agents", "sibling"))
	symlink(t, extFile, filepath.Join(f.claude, "agents", "file-link.md"))
	symlink(t, ext, filepath.Join(f.claude, "top-link"))
	symlink(t, ext, filepath.Join(f.claude, "hooks", "dir-link"))
	symlink(t, ext, filepath.Join(f.claude, "skills", "real", "nested-link"))
	// A link inside a followed folder is not followed again.
	symlink(t, f.root, filepath.Join(ext, "inner-link"))

	symlink(t, extFile, filepath.Join(f.claude, "CLAUDE.local.md"))
	symlink(t, ext, filepath.Join(f.claude, "rules"))
	rep := f.run(t, Options{})
	for _, rel := range []string{"CLAUDE.local.md", "rules", "agents/file-link.md", "hooks/dir-link"} {
		if want := "skipped " + filepath.Join(f.claude, rel) + ": it is a link;"; !strings.Contains(details(rep), want) {
			t.Errorf("the report lacks %q:\n%s", want, details(rep))
		}
	}
	for _, rel := range []string{"top-link", "linked", "nested-link"} {
		if strings.Contains(details(rep), rel+": it is a link;") {
			t.Errorf("the report names %s:\n%s", rel, details(rep))
		}
	}
	for key, want := range map[string]bool{
		"claude/skills/real/SKILL.md":                 true,
		"claude/skills/linked/SKILL.md":               true,
		"claude/skills/linked/sub/helper.sh":          true,
		"claude/commands/linked-cmds/SKILL.md":        true,
		"claude/skills/linked/inner-link":             false,
		"claude/skills/loop-root":                     false,
		"claude/agents/loop-self":                     false,
		"claude/agents/sibling/SKILL.md":              true,
		"claude/agents/file-link.md":                  false,
		"claude/top-link":                             false,
		"claude/hooks/dir-link":                       false,
		"claude/skills/real/nested-link":              false,
		"claude/skills/real/nested-link/SKILL.md":     false,
		"claude/skills/loop-root/settings.json":       false,
		"claude/skills/linked/inner-link/claude.json": false,
	} {
		if got := f.has(key); got != want {
			t.Errorf("%s mirrored = %v, want %v", key, got, want)
		}
	}
	if fi, err := os.Lstat(f.mirrored("claude/skills/linked")); err != nil || !fi.IsDir() {
		t.Errorf("a followed link must become a real folder on the share: %v", err)
	}
}

const sampleClaudeJSON = `{
  "numStartups": 12,
  "userID": "fake-user-id",
  "oauthAccount": {"emailAddress": "someone@example.invalid"},
  "installMethod": "native",
  "mcpServers": {
    "api": {"type": "http", "url": "https://example.invalid", "headers": {"Authorization": "Bearer fake-token-123"}},
    "local": {"command": "srv", "env": {"API_KEY": "fake-secret-value"}}
  },
  "projects": {
    "PROJECT": {
      "allowedTools": [],
      "mcpServers": {},
      "lastCost": 1.5,
      "lastSessionId": "fake-session",
      "enabledMcpjsonServers": ["x"],
      "disabledMcpjsonServers": []
    }
  },
  "cachedGrowthBookFeatures": {"a": 1},
  "autoUpdates": true,
  "skillUsage": {"s": 3}
}
`

func TestClaudeJSONFilter(t *testing.T) {
	f := newFixture(t)
	write(t, f.claudeJSON, sampleClaudeJSON)
	f.run(t, Options{})

	got, err := ojson.ParseObject([]byte(read(t, f.mirrored("claude.json"))))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"installMethod", "mcpServers", "projects", "autoUpdates", "skillUsage"}; strings.Join(got.Keys(), ",") != strings.Join(want, ",") {
		t.Errorf("top-level keys = %v, want %v (source order, allowlist only)", got.Keys(), want)
	}
	text := read(t, f.mirrored("claude.json"))
	for _, secret := range []string{"fake-secret-value", "fake-token-123"} {
		if !strings.Contains(text, secret) {
			t.Errorf("MCP env/header value %q must be kept", secret)
		}
	}
	for _, dropped := range []string{"fake-user-id", "someone@example.invalid", "lastCost", "fake-session", "cachedGrowthBookFeatures"} {
		if strings.Contains(text, dropped) {
			t.Errorf("%q must be dropped", dropped)
		}
	}
	proj := got.Object("projects").Object("PROJECT")
	if want := "allowedTools,mcpServers,enabledMcpjsonServers,disabledMcpjsonServers"; strings.Join(proj.Keys(), ",") != want {
		t.Errorf("project keys = %v, want %s", proj.Keys(), want)
	}

	// A change in a dropped key only: the mirrored file is not rewritten.
	before, _ := os.Stat(f.mirrored("claude.json"))
	write(t, f.claudeJSON, strings.Replace(sampleClaudeJSON, `"numStartups": 12`, `"numStartups": 13`, 1))
	rep := f.run(t, Options{})
	after, _ := os.Stat(f.mirrored("claude.json"))
	if rep.Copied != 0 || !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("claude.json rewritten although its filtered content did not change (copied %d)", rep.Copied)
	}
	// A change in a kept key is mirrored.
	write(t, f.claudeJSON, strings.Replace(sampleClaudeJSON, `"autoUpdates": true`, `"autoUpdates": false`, 1))
	if rep := f.run(t, Options{}); rep.Copied != 1 {
		t.Errorf("copied = %d, want 1 after a kept key changed", rep.Copied)
	}
}

func TestProjectFiles(t *testing.T) {
	f := newFixture(t)
	proj := filepath.Join(f.root, "work", "my proj")
	missing := filepath.Join(f.root, "gone")
	for rel, content := range map[string]string{
		"CLAUDE.md":                          "project rules",
		".mcp.json":                          "{}",
		".claude/settings.json":              "{}",
		".claude/settings.local.json":        "{}",
		".claude/rules/style.md":             "style",
		".claude/agents/a.md":                "agent",
		".claude/commands/c.md":              "cmd",
		".claude/skills/s/SKILL.md":          "skill",
		".claude/skills/s/node_modules/x.js": "dep",
		".claude/other/x.md":                 "not listed",
		"README.md":                          "not listed",
	} {
		write(t, filepath.Join(proj, filepath.FromSlash(rel)), content)
	}
	projJSON := filepath.ToSlash(proj)
	write(t, f.claudeJSON, `{"projects": {"`+projJSON+`": {}, "`+filepath.ToSlash(missing)+`": {}}}`)
	f.run(t, Options{})

	slug := core.Slug(projJSON)
	base := "project-files/" + slug + "/"
	for rel, want := range map[string]bool{
		"CLAUDE.md": true, ".mcp.json": true, ".claude/settings.json": true,
		".claude/settings.local.json": true, ".claude/rules/style.md": true,
		".claude/agents/a.md": true, ".claude/commands/c.md": true,
		".claude/skills/s/SKILL.md": true, ".claude/skills/s/node_modules/x.js": false,
		".claude/other/x.md": false, "README.md": false,
	} {
		if got := f.has(base + rel); got != want {
			t.Errorf("%s mirrored = %v, want %v", rel, got, want)
		}
	}
	idx, err := ojson.ParseObject([]byte(read(t, f.mirrored("project-files/index.json"))))
	if err != nil {
		t.Fatal(err)
	}
	if idx.Len() != 1 || idx.String(slug) != projJSON {
		t.Errorf("index.json = %v, want only %s → %s", idx.Keys(), slug, projJSON)
	}

	// A project whose .claude is the Claude dir (the home folder): only its
	// own top-level files, the Claude dir is mirrored under claude/ already.
	home := filepath.Join(f.root, "home")
	write(t, filepath.Join(home, "CLAUDE.md"), "home project")
	symlink(t, f.claude, filepath.Join(home, ".claude"))
	write(t, filepath.Join(f.claude, "settings.json"), "{}")
	write(t, filepath.Join(f.claude, "skills", "synced", "x", "SKILL.md"), "synced")
	write(t, f.claudeJSON, `{"projects": {"`+projJSON+`": {}, "`+filepath.ToSlash(home)+`": {}}}`)
	f.run(t, Options{})
	homeBase := "project-files/" + core.Slug(filepath.ToSlash(home)) + "/"
	if !f.has(homeBase+"CLAUDE.md") || f.has(homeBase+".claude") {
		t.Errorf("home project: CLAUDE.md mirrored = %v, .claude mirrored = %v", f.has(homeBase+"CLAUDE.md"), f.has(homeBase+".claude"))
	}

	// A project file removed locally is removed from the mirror.
	os.Remove(filepath.Join(proj, "CLAUDE.md"))
	if rep := f.run(t, Options{}); rep.Deleted != 1 || f.has(base+"CLAUDE.md") {
		t.Errorf("deleted = %d; CLAUDE.md still mirrored = %v", rep.Deleted, f.has(base+"CLAUDE.md"))
	}
}

func TestScratch(t *testing.T) {
	f := newFixture(t)
	second := filepath.Join(f.root, "scratch2")
	t.Setenv("CLAUDE_EXCHANGE_SCRATCH", f.scratch+string(os.PathListSeparator)+second)
	write(t, filepath.Join(f.scratch, "sess", "notes.md"), "notes")
	write(t, filepath.Join(f.scratch, "sess", "same.txt"), "first")
	write(t, filepath.Join(second, "sess", "same.txt"), "second")
	write(t, filepath.Join(second, "other", "b.txt"), "b")
	for _, d := range []string{".git", "node_modules", "__pycache__", "Cache", "Code Cache", "GPUCache", "Service Worker", "ShaderCache", "GrShaderCache", "Crashpad"} {
		write(t, filepath.Join(f.scratch, "s", "1", "app", d, "f"), "x")
	}
	// Scratch keeps lock files, such as uv.lock, which the Claude dir skips.
	write(t, filepath.Join(f.scratch, "s", "1", "app", "x.lock"), "x")
	big := filepath.Join(f.scratch, "s", "1", "big.bin")
	exact := filepath.Join(f.scratch, "s", "1", "exact.bin")
	for path, size := range map[string]int64{big: 2<<20 + 1, exact: 2 << 20} {
		fh, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := fh.Truncate(size); err != nil {
			t.Fatal(err)
		}
		fh.Close()
	}
	unreadable := filepath.Join(f.scratch, "secret.txt")
	write(t, unreadable, "x")
	os.Chmod(unreadable, 0)
	unreadableDir := filepath.Join(f.scratch, "locked")
	write(t, filepath.Join(unreadableDir, "x"), "x")
	os.Chmod(unreadableDir, 0)
	t.Cleanup(func() { os.Chmod(unreadableDir, 0o755) })

	f.run(t, Options{}) // fails on any reported error: unreadable entries must be silent
	for key, want := range map[string]bool{
		"scratch/sess/notes.md": true, "scratch/other/b.txt": true,
		"scratch/s/1/app/x.lock": true, "scratch/s/1/exact.bin": true, "scratch/s/1/big.bin": false,
		"scratch/s/1/app/.git": false, "scratch/s/1/app/node_modules": false, "scratch/s/1/app/__pycache__": false,
		"scratch/s/1/app/Cache": false, "scratch/s/1/app/Code Cache": false, "scratch/s/1/app/GPUCache": false,
		"scratch/s/1/app/Service Worker": false, "scratch/s/1/app/ShaderCache": false,
		"scratch/s/1/app/GrShaderCache": false, "scratch/s/1/app/Crashpad": false,
	} {
		if got := f.has(key); got != want {
			t.Errorf("%s mirrored = %v, want %v", key, got, want)
		}
	}
	if got := read(t, f.mirrored("scratch/sess/same.txt")); got != "first" {
		t.Errorf("same path in two scratch dirs: got %q, want the first dir's", got)
	}
	if os.Geteuid() != 0 && runtime.GOOS != "windows" && f.has("scratch/secret.txt") {
		t.Error("an unreadable file was mirrored")
	}

	// The scratch archive is never pruned.
	os.RemoveAll(filepath.Join(f.scratch, "sess"))
	if rep := f.run(t, Options{}); rep.Deleted != 0 || !f.has("scratch/sess/notes.md") {
		t.Errorf("scratch file deleted from the archive (deleted %d)", rep.Deleted)
	}
}

func TestDeletion(t *testing.T) {
	f := newFixture(t)
	files := []string{
		"projects/-p/s.jsonl", "file-history/s/abc@v1", "history.jsonl",
		"agents/a.md", "skills/s/SKILL.md", "skills/s/ref/deep.md",
	}
	for _, rel := range files {
		write(t, filepath.Join(f.claude, filepath.FromSlash(rel)), "x")
	}
	write(t, f.claudeJSON, `{"mcpServers": {}}`)
	write(t, filepath.Join(f.state, "seen.json"), "{}")
	f.run(t, Options{})
	foreign := []string{"claude/agents/foreign.md", "claude/stray.txt", "other/x"}
	for _, key := range foreign {
		write(t, f.mirrored(key), "not from claude-exchange")
	}

	for _, rel := range files {
		os.Remove(filepath.Join(f.claude, filepath.FromSlash(rel)))
	}
	os.Remove(f.claudeJSON)
	os.Remove(filepath.Join(f.state, "seen.json"))
	rep := f.run(t, Options{})
	for key, want := range map[string]bool{
		"claude/projects/-p/s.jsonl":   true,
		"claude/file-history/s/abc@v1": true,
		"claude/history.jsonl":         true,
		"claude/agents/a.md":           false,
		"claude/skills/s/SKILL.md":     false,
		"claude/skills/s/ref/deep.md":  false,
		"claude/skills/s":              false, // emptied folders go too
		"claude.json":                  false,
		"state/seen.json":              false,
		"claude/agents/foreign.md":     true,
		"claude/stray.txt":             true,
		"other/x":                      true,
		"claude/agents":                true,
		mirrorIDFile:                   true,
		"host.json":                    true,
	} {
		if got := f.has(key); got != want {
			t.Errorf("%s present = %v, want %v", key, got, want)
		}
	}
	if rep.Deleted != 5 {
		t.Errorf("deleted = %d, want 5", rep.Deleted)
	}
}

// snapshot records path → mtime of everything under dir.
func snapshot(t *testing.T, dir string) map[string]time.Time {
	t.Helper()
	m := map[string]time.Time{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		m[path] = fi.ModTime()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func setTreeMode(t *testing.T, dir string, mode fs.FileMode) {
	t.Helper()
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			os.Chmod(path, mode)
		}
		return nil
	})
}

func populate(t *testing.T, f *fixture) {
	t.Helper()
	write(t, filepath.Join(f.claude, "settings.json"), `{"a": 1}`)
	write(t, filepath.Join(f.claude, "projects", "-p", "s.jsonl"), "{}\n")
	write(t, filepath.Join(f.claude, "skills", "s", "SKILL.md"), "skill")
	write(t, filepath.Join(f.scratch, "s", "notes.md"), "n")
	write(t, filepath.Join(f.state, "decisions.json"), "{}")
	proj := filepath.Join(f.root, "proj")
	write(t, filepath.Join(proj, "CLAUDE.md"), "rules")
	write(t, f.claudeJSON, `{"mcpServers": {}, "projects": {"`+filepath.ToSlash(proj)+`": {}}}`)
}

func TestNoChangeRunWritesNothing(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs unix permissions enforced for a non-root user")
	}
	f := newFixture(t)
	populate(t, f)
	first := f.run(t, Options{})
	if first.Copied == 0 {
		t.Fatal("first run copied nothing")
	}
	hostDir := filepath.Join(f.share, "hosts", testHost)
	shareBefore := snapshot(t, hostDir)
	manifestPath := filepath.Join(f.state, "manifest.json")
	manifestBefore, _ := os.Stat(manifestPath)

	setTreeMode(t, hostDir, 0o555)
	t.Cleanup(func() { setTreeMode(t, hostDir, 0o777) })
	rep := f.run(t, Options{})
	if rep.Copied+rep.Appended+rep.Deleted != 0 || rep.Unchanged == 0 {
		t.Errorf("no-change run: %+v", rep)
	}
	setTreeMode(t, hostDir, 0o777)
	shareAfter := snapshot(t, hostDir)
	for p, mt := range shareBefore {
		if !shareAfter[p].Equal(mt) {
			t.Errorf("%s changed during a no-change run", p)
		}
	}
	if len(shareAfter) != len(shareBefore) {
		t.Errorf("share entries: %d before, %d after", len(shareBefore), len(shareAfter))
	}
	if manifestAfter, _ := os.Stat(manifestPath); !manifestAfter.ModTime().Equal(manifestBefore.ModTime()) {
		t.Error("the manifest was rewritten during a no-change run")
	}
}

func TestVerifyAndMirrorID(t *testing.T) {
	f := newFixture(t)
	populate(t, f)
	f.run(t, Options{})
	settings := "claude/settings.json"

	// Trusted manifest: a file removed from the share is not noticed.
	os.Remove(f.mirrored(settings))
	if rep := f.run(t, Options{}); rep.Copied != 0 || f.has(settings) {
		t.Fatalf("trusted run should not look at the share (copied %d)", rep.Copied)
	}
	// Verify compares against the share and repairs it.
	if rep := f.run(t, Options{Verify: true}); rep.Copied != 1 || !f.has(settings) {
		t.Fatalf("verify run copied %d, want 1", rep.Copied)
	}

	// The share has the id of an earlier mirror of this install: verify mode,
	// adopt that id, delete nothing (we cannot know which files are ours).
	write(t, f.mirrored(mirrorIDFile), "0123456789abcdef\n")
	m, err := readManifest(filepath.Join(f.state, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	m.Earlier = []string{"0123456789abcdef"}
	if err := writeManifest(filepath.Join(f.state, "manifest.json"), m); err != nil {
		t.Fatal(err)
	}
	os.Remove(f.mirrored(settings))
	os.Remove(filepath.Join(f.claude, "skills", "s", "SKILL.md"))
	rep := f.run(t, Options{})
	if rep.Copied != 1 || rep.Deleted != 0 || !f.has(settings) || !f.has("claude/skills/s/SKILL.md") {
		t.Errorf("mismatch run: %+v", rep)
	}
	m, err = readManifest(filepath.Join(f.state, "manifest.json"))
	if err != nil || m.MirrorID != "0123456789abcdef" {
		t.Errorf("manifest id = %q (%v), want the share's", m.MirrorID, err)
	}
	if _, ok := m.Files["claude/skills/s/SKILL.md"]; ok {
		t.Error("an unverified file entered the rebuilt manifest")
	}

	// Share re-created (no id): a new id is written to the share.
	os.Remove(f.mirrored(mirrorIDFile))
	f.run(t, Options{})
	id := strings.Fields(read(t, f.mirrored(mirrorIDFile)))[0]
	m, _ = readManifest(filepath.Join(f.state, "manifest.json"))
	if len(id) != 16 || id != m.MirrorID {
		t.Errorf("new mirror id %q, manifest %q", id, m.MirrorID)
	}
}

func TestAppendFastPath(t *testing.T) {
	f := newFixture(t)
	src := filepath.Join(f.claude, "projects", "-p", "s.jsonl")
	line := `{"type":"user","message":{"content":"` + strings.Repeat("x", 3000) + `"}}` + "\n"
	write(t, src, line+line)
	f.run(t, Options{})
	key := "claude/projects/-p/s.jsonl"

	appendTo := func(s string) {
		fh, err := os.OpenFile(src, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		fh.WriteString(s)
		fh.Close()
	}
	appendTo(line)
	rep := f.run(t, Options{})
	if rep.Appended != 1 || rep.Copied != 0 || rep.Bytes != int64(len(line)) {
		t.Errorf("append run: %+v", rep)
	}
	if read(t, f.mirrored(key)) != read(t, src) {
		t.Error("appended copy differs from the source")
	}
	si, _ := os.Stat(src)
	di, _ := os.Stat(f.mirrored(key))
	if !si.ModTime().Equal(di.ModTime()) {
		t.Errorf("mtime %v, want the source's %v", di.ModTime(), si.ModTime())
	}

	// The copy's tail no longer matches the source: full copy.
	mirrored := []byte(read(t, f.mirrored(key)))
	mirrored[len(mirrored)-10] = 'Y'
	os.WriteFile(f.mirrored(key), mirrored, 0o666)
	appendTo(line)
	rep = f.run(t, Options{})
	if rep.Appended != 0 || rep.Copied != 1 {
		t.Errorf("non-matching tail: %+v", rep)
	}
	if read(t, f.mirrored(key)) != read(t, src) {
		t.Error("full copy differs from the source")
	}

	// Not a .jsonl file: always a full copy.
	other := filepath.Join(f.claude, "notes.txt")
	write(t, other, "a")
	f.run(t, Options{})
	write(t, other, "ab")
	if rep := f.run(t, Options{}); rep.Copied != 1 || rep.Appended != 0 {
		t.Errorf("non-jsonl growth: %+v", rep)
	}
}

func TestBusy(t *testing.T) {
	f := newFixture(t)
	populate(t, f)
	unlock, err := core.Lock(f.state, lockName)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	for _, opts := range []Options{{}, {DryRun: true}} {
		if _, err := Run(f.env(t), opts); !errors.Is(err, ErrBusy) {
			t.Errorf("Run(%+v) under a held lock: %v, want ErrBusy", opts, err)
		}
	}
	if f.has("claude/settings.json") {
		t.Error("a busy run wrote to the share")
	}
}

func TestShareUnavailable(t *testing.T) {
	f := newFixture(t)
	os.Remove(filepath.Join(f.share, core.MarkerFile))
	if _, err := Run(f.env(t), Options{}); !errors.Is(err, core.ErrShareUnavailable) {
		t.Errorf("err = %v, want ErrShareUnavailable", err)
	}
}

func TestShareSafeNames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("these names cannot exist on Windows")
	}
	f := newFixture(t)
	for _, rel := range []string{"agents/a:b?.md", "commands/CON.txt", "skills/trail./SKILL.md", "rules/100%.md"} {
		write(t, filepath.Join(f.claude, filepath.FromSlash(rel)), "x")
	}
	f.run(t, Options{})
	for _, key := range []string{"claude/agents/a%3Ab%3F.md", "claude/commands/%CON.txt", "claude/skills/trail%2E/SKILL.md", "claude/rules/100%25.md"} {
		if !f.has(key) {
			t.Errorf("%s missing", key)
		}
	}
	if rep := f.run(t, Options{}); rep.Copied != 0 {
		t.Errorf("escaped names are copied again on every run: %+v", rep)
	}
}

func TestHostInfo(t *testing.T) {
	f := newFixture(t)
	populate(t, f)
	t0 := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	hostInfo := func() core.HostInfo {
		h, err := core.ReadHostInfo(f.mirrored("host.json"))
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	at := func(d time.Duration) { t.Setenv("CLAUDE_EXCHANGE_NOW", t0.Add(d).Format(time.RFC3339)) }

	at(0)
	f.run(t, Options{})
	h := hostInfo()
	if !h.LastSync.Equal(t0) || !h.LastChange.Equal(t0) || h.Host != testHost {
		t.Fatalf("first run: %+v", h)
	}
	at(time.Hour) // nothing changed, last_sync recent: untouched
	f.run(t, Options{})
	if h := hostInfo(); !h.LastSync.Equal(t0) || !h.LastChange.Equal(t0) {
		t.Errorf("after 1h without change: sync %v change %v", h.LastSync, h.LastChange)
	}
	at(7 * time.Hour) // nothing changed, last_sync stale: refreshed
	f.run(t, Options{})
	if h := hostInfo(); !h.LastSync.Equal(t0.Add(7*time.Hour)) || !h.LastChange.Equal(t0) {
		t.Errorf("after 7h without change: sync %v change %v", h.LastSync, h.LastChange)
	}
	at(8 * time.Hour) // a copy: both refreshed
	write(t, filepath.Join(f.claude, "settings.json"), `{"a": 2}`)
	f.run(t, Options{})
	if h := hostInfo(); !h.LastSync.Equal(t0.Add(8*time.Hour)) || !h.LastChange.Equal(t0.Add(8*time.Hour)) {
		t.Errorf("after a change: sync %v change %v", h.LastSync, h.LastChange)
	}
}

func TestDryRun(t *testing.T) {
	f := newFixture(t)
	populate(t, f)
	rep := f.run(t, Options{DryRun: true})
	if rep.Copied == 0 || len(rep.Details) == 0 {
		t.Errorf("dry run reported nothing: %+v", rep)
	}
	if _, err := os.Stat(filepath.Join(f.share, "hosts")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("dry run wrote to the share: %v", err)
	}
	entries, _ := os.ReadDir(f.state)
	if len(entries) != 1 || entries[0].Name() != "decisions.json" {
		t.Errorf("dry run wrote to the state dir: %v", entries)
	}

	// After a real run, a dry run of a deletion deletes nothing.
	f.run(t, Options{})
	os.Remove(filepath.Join(f.claude, "settings.json"))
	write(t, filepath.Join(f.claude, "skills", "s", "SKILL.md"), "changed")
	rep = f.run(t, Options{DryRun: true})
	if rep.Deleted != 1 || rep.Copied != 1 || !f.has("claude/settings.json") || read(t, f.mirrored("claude/skills/s/SKILL.md")) != "skill" {
		t.Errorf("dry run changed the share: %+v", rep)
	}
}

func TestStateFiles(t *testing.T) {
	f := newFixture(t)
	write(t, filepath.Join(f.state, "seen.json"), `{"announced":"x"}`)
	write(t, filepath.Join(f.state, "decisions.json"), `{}`)
	write(t, filepath.Join(f.state, "other.json"), `{}`)
	f.run(t, Options{})
	if !f.has("state/seen.json") || !f.has("state/decisions.json") || f.has("state/other.json") || f.has("state/manifest.json") {
		t.Error("state/ must hold exactly seen.json and decisions.json")
	}
}

func TestManyFilesNoChangeRun(t *testing.T) {
	if testing.Short() {
		t.Skip("builds 10 000 files")
	}
	f := newFixture(t)
	for d := 0; d < 100; d++ {
		dir := filepath.Join(f.claude, "projects", fmt.Sprintf("p%03d", d))
		mkdir(t, dir)
		for i := 0; i < 100; i++ {
			name := filepath.Join(dir, fmt.Sprintf("f%03d.jsonl", i))
			if err := os.WriteFile(name, []byte("{}\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	first := f.run(t, Options{})
	if first.Copied != 10000 {
		t.Fatalf("first run copied %d, want 10000", first.Copied)
	}
	rep := f.run(t, Options{})
	if rep.Copied != 0 || rep.Unchanged != 10000 {
		t.Errorf("no-change run: %+v", rep)
	}
	t.Logf("first run over 10 000 files: %v; no-change run: %v", first.Duration, rep.Duration)
	if rep.Duration > 3*time.Second {
		t.Errorf("no-change run took %v", rep.Duration)
	}
}

func BenchmarkNoChangeRun(b *testing.B) {
	root := b.TempDir()
	claude := filepath.Join(root, "claude")
	share := filepath.Join(root, "share")
	os.MkdirAll(share, 0o755)
	os.WriteFile(filepath.Join(share, core.MarkerFile), []byte("1"), 0o644)
	for d := 0; d < 100; d++ {
		dir := filepath.Join(claude, "projects", fmt.Sprintf("d%03d", d))
		os.MkdirAll(dir, 0o755)
		for i := 0; i < 100; i++ {
			os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%03d.md", i)), []byte("x"), 0o644)
		}
	}
	for k, v := range map[string]string{
		"CLAUDE_EXCHANGE_HOME": filepath.Join(root, "home"), "CLAUDE_EXCHANGE_CONFIG_DIR": filepath.Join(root, "config"),
		"CLAUDE_EXCHANGE_STATE_DIR": filepath.Join(root, "state"), "CLAUDE_EXCHANGE_SHARE": share, "CLAUDE_EXCHANGE_HOST": testHost,
		"CLAUDE_EXCHANGE_CLAUDE_DIR": claude, "CLAUDE_EXCHANGE_CLAUDE_JSON": filepath.Join(root, "claude.json"),
		"CLAUDE_EXCHANGE_SCRATCH": filepath.Join(root, "scratch"),
	} {
		b.Setenv(k, v)
	}
	env, err := core.Load()
	if err != nil {
		b.Fatal(err)
	}
	if _, err := Run(env, Options{}); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for b.Loop() {
		rep, err := Run(env, Options{})
		if err != nil || rep.Copied != 0 {
			b.Fatalf("%v %+v", err, rep)
		}
	}
}

func TestReadOnlyShareStopsRun(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs unix permissions enforced for a non-root user")
	}
	f := newFixture(t)
	populate(t, f)
	f.run(t, Options{})
	hostDir := filepath.Join(f.share, "hosts", testHost)
	setTreeMode(t, hostDir, 0o555)
	t.Cleanup(func() { setTreeMode(t, hostDir, 0o777) })
	for i := 0; i < 5; i++ {
		write(t, filepath.Join(f.claude, "agents", fmt.Sprintf("a%d.md", i)), "new")
	}
	rep, err := Run(f.env(t), Options{})
	if !errors.Is(err, core.ErrShareUnavailable) {
		t.Fatalf("err = %v, want ErrShareUnavailable", err)
	}
	if rep.Errors != 1 {
		t.Errorf("errors = %d: the run must stop at the first failed write", rep.Errors)
	}
}
