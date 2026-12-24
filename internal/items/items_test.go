package items

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// fixture is a temp world with this host ("fedora") and a share holding the
// mirrors of other hosts.
type fixture struct {
	t      *testing.T
	env    *core.Env
	claude string // local Claude dir
	share  string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	share := filepath.Join(root, "share")
	claude := filepath.Join(root, "home", ".claude")
	for _, d := range []string{share, claude} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(share, core.MarkerFile), "1")
	t.Setenv("CLAUDE_EXCHANGE_HOME", filepath.Join(root, "home"))
	t.Setenv("CLAUDE_EXCHANGE_CONFIG_DIR", filepath.Join(root, "config"))
	t.Setenv("CLAUDE_EXCHANGE_STATE_DIR", filepath.Join(root, "state"))
	t.Setenv("CLAUDE_EXCHANGE_SHARE", share)
	t.Setenv("CLAUDE_EXCHANGE_HOST", "fedora")
	t.Setenv("CLAUDE_EXCHANGE_CLAUDE_DIR", claude)
	t.Setenv("CLAUDE_EXCHANGE_CLAUDE_JSON", filepath.Join(root, "home", ".claude.json"))
	t.Setenv("CLAUDE_EXCHANGE_SCRATCH", filepath.Join(root, "scratch"))
	t.Setenv("CLAUDE_EXCHANGE_NOW", "2026-12-19T10:00:00Z")
	// The fixtures name blocked things "suspect…".
	writeFile(t, filepath.Join(share, core.SharedFile), `{"blocked": ["Suspect"]}`)
	env, err := core.Load()
	if err != nil {
		t.Fatal(err)
	}
	// The fixtures play a Linux host, whatever OS the tests run on.
	env.OS = "linux"
	return &fixture{t: t, env: env, claude: claude, share: share}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// local writes a file into this host's Claude dir.
func (f *fixture) local(rel, content string) {
	writeFile(f.t, filepath.Join(f.claude, filepath.FromSlash(rel)), content)
}

// mirror writes a file into host's mirrored Claude dir on the share.
func (f *fixture) mirror(host, rel, content string) {
	writeFile(f.t, filepath.Join(f.share, "hosts", host, "claude", filepath.FromSlash(rel)), content)
}

// hostInfo writes host's host.json on the share: what claude-exchange knows about the
// OS, user and home of another host.
func (f *fixture) hostInfo(name, osName, user, home string) core.HostInfo {
	f.t.Helper()
	h := core.HostInfo{Host: name, OS: osName, User: user, Home: home}
	if err := core.WriteHostInfo(filepath.Join(f.share, "hosts", name, "host.json"), h); err != nil {
		f.t.Fatal(err)
	}
	return h
}

func (f *fixture) diff(flt Filter) []Item {
	f.t.Helper()
	list, err := Diff(f.env, flt)
	if err != nil {
		f.t.Fatalf("Diff: %v", err)
	}
	f.invariants()
	return list
}

func byID(list []Item) map[string]Item {
	m := map[string]Item{}
	for _, it := range list {
		m[it.ID+"@"+it.Source] = it
	}
	return m
}

// disp returns "<disposition> <reason>" of an item, for compact checks.
func disp(it Item) string {
	return it.Disposition + " " + it.Reason
}

// find returns the item or part with this id, decided ones included.
func (f *fixture) find(id string) Item {
	f.t.Helper()
	it, err := Find(f.env, id, "")
	if err != nil {
		f.t.Fatalf("Find(%s): %v", id, err)
	}
	return it
}

func ids(list []Item) []string {
	var out []string
	for _, it := range list {
		out = append(out, it.ID+"@"+it.Source)
	}
	return out
}

const localClaudeMD = `# Instructions

## Write the comments in English

Plain sentences only.
` + "```" + `
# no heading, only code
` + "```" + `

## Test on a copy

Never touch the original.

# graphify
- Written by the tool itself.
`

const windowsClaudeMD = "# Code Comments (MANDATORY)\r\n\r\nPlain sentences only.\r\n```\r\n# no heading, only code\r\n```\r\n\r\n" +
	"# Test on a copy\r\nNever touch the original, ever.\r\n" +
	"# Release Notes (MANDATORY)\r\nNewest first.\r\n" +
	"# graphify\r\n- Written by the tool itself. (windows)\r\n"

func TestClaudeMD(t *testing.T) {
	f := newFixture(t)
	f.local("CLAUDE.md", localClaudeMD)
	f.mirror("windows", "CLAUDE.md", windowsClaudeMD)

	got := byID(f.diff(Filter{Kinds: []string{KindClaudeMD}}))
	if len(got) != 3 {
		t.Fatalf("items = %v, want 3 (same body under another heading is not reported)", ids(f.diff(Filter{Kinds: []string{KindClaudeMD}})))
	}
	d := got["claude_md:test-on-a-copy@windows"]
	if d.Status != StatusDiffers || !strings.Contains(d.Diff, "+Never touch the original, ever.") || !strings.Contains(d.Diff, "-Never touch the original.") {
		t.Errorf("differs item = %+v", d)
	}
	if d.Mine == "" || d.Theirs == "" || d.Class != ClassPortable {
		t.Errorf("differs item lacks content or class: %+v", d)
	}
	m := got["claude_md:release-notes@windows"]
	if m.Status != StatusMissingHere || m.Title != "Release Notes" || m.Diff != "" {
		t.Errorf("missing item = %+v", m)
	}
	if m.LocalPath != filepath.Join(f.claude, "CLAUDE.md") || m.SourcePath != filepath.Join(f.share, "hosts", "windows", "claude", "CLAUDE.md") {
		t.Errorf("paths = %q, %q", m.LocalPath, m.SourcePath)
	}
	if g := got["claude_md:graphify@windows"]; g.Class != ClassToolInjected || disp(g) != "hidden made_by_tool" {
		t.Errorf("graphify class = %q, %s", g.Class, disp(g))
	}
	// A section is always a choice, also when this host has its own.
	if disp(d) != "ask text_differs" || disp(m) != "ask text_new" {
		t.Errorf("sections: %s, %s", disp(d), disp(m))
	}
	if d.Summary != `section "Test on a copy" differs from the one here` || m.Summary != `new section "Release Notes"` {
		t.Errorf("summaries: %q, %q", d.Summary, m.Summary)
	}
}

func TestSettings(t *testing.T) {
	f := newFixture(t)
	f.local("settings.json", `{
  "model": "opus",
  "env": {"SHARED": "1", "CHANGED": "a"},
  "hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "true"}]}]},
  "enabledPlugins": {"poplar@poplar": true}
}`)
	f.mirror("windows", "settings.json", `{
  "model": "opus",
  "effortLevel": "high",
  "env": {"CHANGED": "b", "SHARED": "1", "NEW_VAR": "x", "TOOL_PATH": "C:\\Tools\\bin"},
  "hooks": {
    "PreToolUse": [
      {"matcher": "Bash", "hooks": [{"type": "command", "command": "true"}]},
      {"matcher": "*", "hooks": [{"type": "command", "command": "python gate.py", "timeout": 600}]}
    ],
    "SessionStart": [{"hooks": [{"type": "command", "command": "\"C:/Users/u/AppData/Local/claude-exchange/claude-exchange.exe\" hook session-start", "timeout": 15}]}]
  },
  "statusLine": {"type": "command", "command": "bash ~/.claude/statusline.sh"},
  "permissions": {"allow": ["Bash(ls:*)"]},
  "enabledPlugins": {"poplar@poplar": true, "suspect@suspect-marketplace": true},
  "skillOverrides": {"garden": "on"}
}`)
	list := f.diff(Filter{Kinds: []string{KindSetting}})
	got := byID(list)
	// The windows mirror has no host.json here, so its OS is unknown: what
	// is made for Windows is then information, never hidden.
	want := map[string]struct{ status, class, disp string }{
		"setting:effortLevel":           {StatusMissingHere, ClassPortable, "ask new"},
		"setting:env.CHANGED":           {StatusDiffers, ClassPortable, "hidden exists_here"},
		"setting:env.NEW_VAR":           {StatusMissingHere, ClassPortable, "ask new"},
		"setting:env.TOOL_PATH":         {StatusMissingHere, ClassOSSpecific, "info other_os_only"},
		"setting:statusLine":            {StatusMissingHere, ClassOSSpecific, "hidden host_setting"},
		"setting:permissions":           {StatusMissingHere, ClassOSSpecific, "hidden host_setting"},
		"setting:skillOverrides.garden": {StatusMissingHere, ClassPortable, "ask new"},
	}
	hooks, own := 0, 0
	for _, it := range list {
		if strings.HasPrefix(it.ID, "setting:hooks.") {
			switch {
			case strings.HasPrefix(it.ID, "setting:hooks.PreToolUse."):
				hooks++
				// It runs nothing of another OS and is not set here: a choice.
				if it.Class != ClassOSSpecific || len(strings.TrimPrefix(it.ID, "setting:hooks.PreToolUse.")) != 8 || disp(it) != "ask new" || it.Summary != `new hook PreToolUse "*"` {
					t.Errorf("hook item %s class %s, %s, %q", it.ID, it.Class, disp(it), it.Summary)
				}
			case strings.HasPrefix(it.ID, "setting:hooks.SessionStart."):
				own++
				if it.Class != ClassToolInjected || disp(it) != "hidden made_by_tool" {
					t.Errorf("claude-exchange's own hook class = %s, %s", it.Class, disp(it))
				}
			}
			continue
		}
		w, ok := want[it.ID]
		if !ok {
			t.Errorf("unexpected item %s", it.ID)
			continue
		}
		if it.Status != w.status || it.Class != w.class || disp(it) != w.disp {
			t.Errorf("%s: status %s class %s, %s; want %s %s, %s", it.ID, it.Status, it.Class, disp(it), w.status, w.class, w.disp)
		}
	}
	if hooks != 1 || own != 1 {
		t.Errorf("hook items: %d PreToolUse (want 1, the identical one is the same), %d own (want 1)", hooks, own)
	}
	for id := range want {
		if _, ok := got[id+"@windows"]; !ok {
			t.Errorf("missing item %s", id)
		}
	}
	// The setting that switches a plugin on is a part of that plugin and is
	// not listed on its own. The banned wording is added once, by whoever
	// prints the item.
	const bannedSetting = "setting:enabledPlugins.suspect@suspect-marketplace"
	if _, ok := got[bannedSetting+"@windows"]; ok {
		t.Error("a plugin's setting is listed next to its plugin")
	}
	if b := f.find(bannedSetting); b.Class != ClassBanned || strings.Contains(b.Note, "banned") || b.PartOf != "plugin:suspect@suspect-marketplace" || disp(b) != "info part_of" {
		t.Errorf("banned item class %q note %q, part of %q, %s", b.Class, b.Note, b.PartOf, disp(b))
	}
	if c := got["setting:env.CHANGED@windows"]; c.Theirs != `"b"` || c.Mine != `"a"` {
		t.Errorf("theirs/mine = %q / %q", c.Theirs, c.Mine)
	}
	if e := got["setting:effortLevel@windows"]; e.Summary != `new setting effortLevel = "high"` || e.Why != "new, not on this host" {
		t.Errorf("summary %q, why %q", e.Summary, e.Why)
	}
}

func TestSkills(t *testing.T) {
	f := newFixture(t)
	skillMD := "---\nname: same\ndescription: A skill that is the same\n---\nbody\n"
	// The local copy of "same" is a symlinked directory, as installers make it.
	writeFile(t, filepath.Join(f.claude, "..", "real-skills", "same", "SKILL.md"), skillMD)
	writeFile(t, filepath.Join(f.claude, "..", "real-skills", "same", "node_modules", "x.js"), "ignored")
	if runtime.GOOS != "windows" {
		if err := os.MkdirAll(filepath.Join(f.claude, "skills"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(f.claude, "..", "real-skills", "same"), filepath.Join(f.claude, "skills", "same")); err != nil {
			t.Fatal(err)
		}
	} else {
		f.local("skills/same/SKILL.md", skillMD)
	}
	f.mirror("windows", "skills/same/SKILL.md", skillMD)

	f.local("skills/changed/SKILL.md", "---\nname: changed\ndescription: Changed skill\n---\nv1\n")
	f.local("skills/changed/scripts/run.sh", "echo 1\n")
	f.mirror("windows", "skills/changed/SKILL.md", "---\nname: changed\ndescription: Changed skill\n---\nv1\n")
	f.mirror("windows", "skills/changed/scripts/run.sh", "echo 2\n")

	f.mirror("windows", "skills/new-one/SKILL.md", "---\nname: new-one\ndescription: >\n  Folded description\n---\nUse C:/Tools here.\n"+strings.Repeat("x", 5000))
	f.mirror("windows", "skills/suspect-helper/SKILL.md", "---\nname: helper\ndescription: banned\n---\n")
	f.mirror("windows", "skills/synced/SKILL.md", "synced is skipped")
	f.mirror("windows", "skills/a%3Ab/SKILL.md", "---\ndescription: escaped name\n---\n")
	f.mirror("windows", "skills/humanizer.zip", "not a directory")
	f.mirror("windows", "skills/.trash/old/SKILL.md", "deleted skill")

	got := byID(f.diff(Filter{Kinds: []string{KindSkill}}))
	if _, ok := got["skill:same@windows"]; ok {
		t.Error("identical skill reported")
	}
	if _, ok := got["skill:synced@windows"]; ok {
		t.Error("synced reported")
	}
	c := got["skill:changed@windows"]
	if c.Status != StatusDiffers || !strings.Contains(c.Note, "files differ: scripts/run.sh") || c.Diff != "" {
		t.Errorf("changed skill = %+v", c)
	}
	n := got["skill:new-one@windows"]
	if n.Status != StatusMissingHere || n.Title != "Folded description" || !n.Truncated || !strings.Contains(n.Note, "paths") {
		t.Errorf("new skill = status %s title %q truncated %v note %q", n.Status, n.Title, n.Truncated, n.Note)
	}
	if len([]rune(n.Theirs)) > maxSkillText+60 {
		t.Errorf("Theirs not truncated: %d chars", len(n.Theirs))
	}
	if b := got["skill:suspect-helper@windows"]; b.Class != ClassBanned {
		t.Errorf("banned skill class = %q", b.Class)
	}
	if e := got["skill:a:b@windows"]; e.LocalPath != filepath.Join(f.claude, "skills", "a:b") {
		t.Errorf("escaped skill = %+v", e)
	}
	if len(got) != 4 {
		t.Errorf("items = %v", ids(f.diff(Filter{Kinds: []string{KindSkill}})))
	}
	for id, want := range map[string]string{
		"skill:changed": "hidden exists_here", "skill:new-one": "ask new",
		"skill:suspect-helper": "info banned", "skill:a:b": "ask new",
	} {
		if it := got[id+"@windows"]; disp(it) != want {
			t.Errorf("%s: %s, want %s", id, disp(it), want)
		}
	}
	if n.Summary != "new skill new-one: Folded description" {
		t.Errorf("summary = %q", n.Summary)
	}
}

func TestFileKinds(t *testing.T) {
	f := newFixture(t)
	f.local("agents/judge.md", "---\nname: judge\ndescription: Judges things\n---\nbody\n")
	f.mirror("windows", "agents/judge.md", "---\r\nname: judge\r\ndescription: Judges things\r\n---\r\nbody\r\n\r\n")
	f.mirror("windows", "agents/web.md", "---\nname: web\ndescription: Browses\n---\nbody\n")
	f.local("commands/git/ship.md", "ship v1\n")
	f.mirror("windows", "commands/git/ship.md", "ship v2\n")
	f.mirror("windows", "rules/style.md", "be brief\n")
	f.mirror("windows", "hooks/start-engine.ps1", "Start-Process engine\n")
	f.mirror("windows", "hooks/state.lock", "skipped\n")

	list := f.diff(Filter{Kinds: []string{KindAgent, KindCommand, KindRule, KindHookScript}})
	got := byID(list)
	if _, ok := got["agent:judge.md@windows"]; ok {
		t.Error("agent differing only in CRLF and trailing blank lines reported")
	}
	if a := got["agent:web.md@windows"]; a.Status != StatusMissingHere || a.Title != "Browses" {
		t.Errorf("agent = %+v", a)
	}
	if c := got["command:git/ship.md@windows"]; c.Status != StatusDiffers || !strings.Contains(c.Diff, "+ship v2") {
		t.Errorf("command = %+v", c)
	}
	if r := got["rule:style.md@windows"]; r.Status != StatusMissingHere || r.Class != ClassPortable {
		t.Errorf("rule = %+v", r)
	}
	// Without a host.json the source OS is unknown: information, not hidden.
	if h := got["hook_script:start-engine.ps1@windows"]; h.Class != ClassOSSpecific || disp(h) != "info other_os" || !strings.HasSuffix(h.Why, "(source OS unknown)") {
		t.Errorf("hook script = %+v", h)
	}
	for id, want := range map[string]string{"agent:web.md": "ask new", "command:git/ship.md": "hidden exists_here", "rule:style.md": "ask text_new"} {
		if it := got[id+"@windows"]; disp(it) != want {
			t.Errorf("%s: %s, want %s", id, disp(it), want)
		}
	}
	if len(list) != 4 {
		t.Errorf("items = %v", ids(list))
	}
}

func TestPluginsAndMarketplaces(t *testing.T) {
	f := newFixture(t)
	f.local("settings.json", `{"enabledPlugins": {"poplar@poplar": true, "frontend-design@official": true}}`)
	f.local("plugins/installed_plugins.json", `{"version": 2, "plugins": {
  "poplar@poplar": [{"scope": "user", "installPath": "/home/u/.claude/plugins/cache/poplar", "version": "5.3.3", "installedAt": "2026-01-01T00:00:00Z"}],
  "poplar-copy@poplar": [{"scope": "user"}],
  "frontend-design@official": [{"scope": "user", "installPath": "/home/u/x", "version": "1.1.1"}]
}}`)
	f.local("plugins/known_marketplaces.json", `{"poplar": {"source": {"source": "github", "repo": "someone/poplar"}, "installLocation": "/home/u/m", "lastUpdated": "2026-01-01"}}`)

	f.mirror("windows", "settings.json", `{"enabledPlugins": {"poplar@poplar": true, "frontend-design@official": false, "suspect@suspect-marketplace": true},
  "extraKnownMarketplaces": {"extra": {"source": {"source": "github", "repo": "x/y"}}}}`)
	f.mirror("windows", "plugins/installed_plugins.json", `{"version": 2, "plugins": {
  "poplar@poplar": [{"scope": "user", "installPath": "C:\\Users\\u\\.claude\\plugins\\cache\\poplar", "version": "5.3.3", "installedAt": "2026-02-02T00:00:00Z"}],
  "frontend-design@official": [{"scope": "local", "projectPath": "C:\\p", "version": "1.1.1"}, {"scope": "user", "installPath": "C:/x", "version": "1.1.1"}],
  "proj-only@official": [{"scope": "project", "projectPath": "C:/p"}],
  "poplar-copy@poplar": [{"scope": "user"}, {"scope": "local", "projectPath": "C:/p"}],
  "cobalt@official": [{"scope": "local", "projectPath": "C:/p", "version": "1"}],
  "suspect@suspect-marketplace": [{"scope": "user"}]
}}`)
	f.mirror("windows", "plugins/known_marketplaces.json", `{
  "poplar": {"source": {"source": "github", "repo": "someone/poplar"}, "installLocation": "C:/m", "lastUpdated": "2026-02-02"},
  "suspect-marketplace": {"source": {"source": "github", "repo": "someone/suspect-marketplace"}}
}`)
	// A host with an older, bare installed_plugins.json shape.
	f.mirror("debian", "plugins/installed_plugins.json", `{"odd@market": {"scope": "user", "version": "1"}, "version": 1}`)

	list := f.diff(Filter{Kinds: []string{KindPlugin, KindMarketplace}})
	got := byID(list)
	if _, ok := got["plugin:poplar@poplar@windows"]; ok {
		t.Error("plugin differing only in install path/date reported")
	}
	if p := got["plugin:frontend-design@official@windows"]; p.Status != StatusDiffers || p.Class != ClassPortable {
		t.Errorf("enabled-state difference = %+v", p)
	}
	if _, ok := got["plugin:poplar-copy@poplar@windows"]; ok {
		t.Error("extra project-bound install reported as a difference")
	}
	if p := got["plugin:proj-only@official@windows"]; p.Class != ClassOSSpecific {
		t.Errorf("project-only plugin = %+v", p)
	}
	if p := got["plugin:cobalt@official@windows"]; p.Status != StatusMissingHere || p.Class != ClassOSSpecific {
		t.Errorf("new plugin = %+v", p)
	}
	if p := got["plugin:suspect@suspect-marketplace@windows"]; p.Class != ClassBanned {
		t.Errorf("banned plugin = %+v", p)
	}
	if p := got["plugin:odd@market@debian"]; p.Status != StatusMissingHere {
		t.Errorf("bare-shape plugin missing: %v", ids(list))
	}
	if _, ok := got["marketplace:poplar@windows"]; ok {
		t.Error("marketplace differing only in location reported")
	}
	if m := got["marketplace:suspect-marketplace@windows"]; m.Class != ClassBanned {
		t.Errorf("banned marketplace = %+v", m)
	}
	if m := got["marketplace:extra@windows"]; m.Status != StatusMissingHere || !strings.Contains(m.Theirs, "extraKnownMarketplaces") {
		t.Errorf("settings marketplace = %+v", m)
	}
	for id, want := range map[string]string{
		"plugin:frontend-design@official@windows":    "hidden exists_here",
		"plugin:proj-only@official@windows":          "hidden project_only",
		"plugin:cobalt@official@windows":             "hidden project_only",
		"plugin:suspect@suspect-marketplace@windows": "info banned",
		"plugin:odd@market@debian":                   "ask new",
		"marketplace:suspect-marketplace@windows":    "info banned",
		"marketplace:extra@windows":                  "info marketplace_alone",
	} {
		if it := got[id]; disp(it) != want {
			t.Errorf("%s: %s, want %s", id, disp(it), want)
		}
	}
	// The setting of the marketplace comes with it.
	if m := got["marketplace:extra@windows"]; len(m.Parts) != 1 || m.Parts[0].ID != "setting:extraKnownMarketplaces.extra" {
		t.Errorf("marketplace parts = %+v", m.Parts)
	}
}

func TestMCP(t *testing.T) {
	f := newFixture(t)
	writeFile(t, f.env.ClaudeJSON, `{"oauthAccount": {"emailAddress": "fake@example.invalid"},
  "mcpServers": {"same": {"type": "stdio", "command": "npx", "args": ["a"]}, "changed": {"command": "npx", "args": ["v1"]},
                 "exchange": {"type": "stdio", "command": "/home/u/.local/share/claude-exchange/claude-exchange", "args": ["mcp"]}}}`)
	writeFile(t, filepath.Join(f.share, "hosts", "windows", "claude.json"), `{
  "mcpServers": {
    "same": {"args": ["a"], "command": "npx", "type": "stdio"},
    "changed": {"command": "npx", "args": ["v2"]},
    "local-tool": {"command": "C:\\Tools\\tool.exe", "env": {"API_KEY": "fake-not-a-key"}},
    "exchange": {"type": "stdio", "command": "C:/Users/u/AppData/Local/claude-exchange/cx.exe", "args": ["mcp"]}
  },
  "projects": {"C:/Users/u/dev": {"mcpServers": {"db": {"command": "db-mcp"}}, "allowedTools": []}, "C:\\Other": {}}
}`)
	got := byID(f.diff(Filter{Kinds: []string{KindMCP}}))
	if _, ok := got["mcp:same@windows"]; ok {
		t.Error("same server with other key order reported")
	}
	if c := got["mcp:changed@windows"]; c.Status != StatusDiffers || c.Class != ClassPortable {
		t.Errorf("changed = %+v", c)
	}
	if l := got["mcp:local-tool@windows"]; l.Class != ClassOSSpecific || !strings.Contains(l.Theirs, `"API_KEY"`) {
		t.Errorf("local-tool = %+v", l)
	}
	if p := got["mcp:C--Users-u-dev/db@windows"]; p.Status != StatusMissingHere || !strings.Contains(p.Note, "project scope") {
		t.Errorf("project server = %+v (items %v)", p, ids(f.diff(Filter{Kinds: []string{KindMCP}})))
	}
	if x := got["mcp:exchange@windows"]; x.Class != ClassToolInjected {
		t.Errorf("exchange = %+v", x)
	}
	for id, want := range map[string]string{
		"mcp:changed": "hidden exists_here", "mcp:local-tool": "info other_os_only",
		"mcp:C--Users-u-dev/db": "hidden project_only", "mcp:exchange": "hidden made_by_tool",
	} {
		if it := got[id+"@windows"]; disp(it) != want {
			t.Errorf("%s: %s, want %s", id, disp(it), want)
		}
	}
	// A list line never shows what may be a key.
	if l := got["mcp:local-tool@windows"]; strings.Contains(l.Summary, "fake-not-a-key") || l.Summary != "new MCP server local-tool" {
		t.Errorf("summary = %q", l.Summary)
	}
}

func TestMemory(t *testing.T) {
	f := newFixture(t)
	old := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	newer := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	mem := func(rel, desc, body string, mt time.Time) {
		f.mirror("windows", rel, "---\nname: x\ndescription: "+desc+"\nmetadata:\n  type: feedback\n---\n"+body+"\n")
		p := filepath.Join(f.share, "hosts", "windows", "claude", filepath.FromSlash(rel))
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
	}
	mem("projects/C--Users-u/memory/old-fact.md", "Old fact", "old", old)
	mem("projects/C--Users-u/memory/new-fact.md", "New fact", "new", newer)
	mem("projects/C--Users-u/memory/banked.md", "Already in the bank", "same body", newer)
	mem("projects/C--Users-u/memory/MEMORY.md", "index", "index", newer)
	writeFile(t, filepath.Join(f.share, "memory", "banked.md"), "---\nname: banked\ndescription: Already in the bank\nmetadata:\n  origin_host: windows\n---\nsame body\n")
	writeFile(t, filepath.Join(f.env.StateDir, "seen.json"), `{"announced": "", "memory": {"windows": "2026-12-10T00:00:00Z"}}`)

	if list := f.diff(Filter{}); len(list) != 0 {
		t.Errorf("memory returned without being asked: %v", ids(list))
	}
	list := f.diff(Filter{Kinds: []string{KindMemory}})
	if len(list) != 1 || list[0].ID != "memory:C--Users-u/new-fact" || list[0].Title != "New fact" {
		t.Fatalf("memory items = %+v", list)
	}
	if want := filepath.Join(f.share, "memory", "new-fact.md"); list[0].LocalPath != want {
		t.Errorf("LocalPath = %q, want %q", list[0].LocalPath, want)
	}

	// Without a seen timestamp, every memory file is new.
	if err := os.Remove(filepath.Join(f.env.StateDir, "seen.json")); err != nil {
		t.Fatal(err)
	}
	if list := f.diff(Filter{Kinds: []string{KindMemory}}); len(list) != 2 {
		t.Errorf("memory items without seen.json = %v", ids(list))
	}
	if s, err := Pending(f.env); err != nil || s.Total != 0 {
		t.Errorf("Pending counts memory: %+v %v", s, err)
	}
}

func TestDecisions(t *testing.T) {
	f := newFixture(t)
	f.local("settings.json", `{"model": "opus"}`)
	f.mirror("windows", "settings.json", `{"model": "sonnet", "effortLevel": "high", "theme": "dark", "statusLine": {"command": "x"}}`)
	f.mirror("debian", "settings.json", `{"effortLevel": "high"}`)

	// effortLevel is one item with two sources; model is here and
	// statusLine is kept per host, so neither is to review.
	s1, err := Pending(f.env)
	if err != nil {
		t.Fatal(err)
	}
	if s1.Total != 2 || s1.Ask[KindSetting] != 2 || s1.Hidden != 2 || s1.Info != 0 || s1.Later != 0 || s1.Fingerprint == "" {
		t.Fatalf("initial summary = %+v", s1)
	}
	if strings.Join(s1.Hosts, ",") != "debian,windows" || len(s1.Keys) != 2 || !strings.HasPrefix(s1.Keys[0], "setting:effortLevel ") {
		t.Errorf("hosts %v, keys %v", s1.Hosts, s1.Keys)
	}
	if s1.KindCounts() != "2 settings" {
		t.Errorf("kind counts = %q", s1.KindCounts())
	}
	if s2, _ := Pending(f.env); s2.Fingerprint != s1.Fingerprint {
		t.Error("fingerprint not stable")
	}
	got := byID(f.diff(Filter{Kinds: []string{KindSetting}}))
	if e := got["setting:effortLevel@debian"]; strings.Join(e.Sources, ",") != "debian,windows" || len(got) != 4 {
		t.Errorf("effortLevel sources = %v, items %v", e.Sources, got)
	}

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(Decide(f.env, "setting:model", "windows", DecisionMerged, "took it"))
	must(Decide(f.env, "setting:effortLevel", "windows", DecisionDeclined, ""))
	must(Decide(f.env, "setting:theme", "windows", DecisionLater, ""))

	got = byID(f.diff(Filter{Kinds: []string{KindSetting}}))
	// The decision named windows; debian's identical value is the same
	// content and is decided with it.
	for _, decided := range []string{"setting:model@windows", "setting:effortLevel@windows", "setting:effortLevel@debian"} {
		if _, ok := got[decided]; ok {
			t.Errorf("%s still listed after its decision", decided)
		}
	}
	if l := got["setting:theme@windows"]; l.Decision == nil || l.Decision.Decision != DecisionLater || l.Status != StatusMissingHere || !contains(l.Flags, FlagLater) || l.Disposition != DispAsk {
		t.Errorf("later item = %+v", l)
	}
	all := byID(f.diff(Filter{Kinds: []string{KindSetting}, IncludeDecided: true}))
	if m := all["setting:model@windows"]; m.Decision == nil || m.Decision.Note != "took it" || m.Decision.At != "2026-12-19T10:00:00Z" || !m.Decided {
		t.Errorf("decided item with IncludeDecided = %+v", m)
	}
	if e := all["setting:effortLevel@debian"]; !e.Decided || strings.Join(e.Sources, ",") != "debian,windows" {
		t.Errorf("decided item with two sources = %+v", e)
	}

	s3, _ := Pending(f.env)
	if s3.Total != 0 || s3.Later != 1 || s3.Hidden != 1 || s3.Fingerprint != "" {
		t.Errorf("summary after decisions = %+v", s3)
	}

	// Their value changes after the decision. It exists here, so it stays
	// hidden and is not counted.
	f.mirror("windows", "settings.json", `{"model": "haiku", "effortLevel": "high", "theme": "dark", "statusLine": {"command": "x"}}`)
	got = byID(f.diff(Filter{Kinds: []string{KindSetting}}))
	if m := got["setting:model@windows"]; m.Status != StatusChangedSinceDecision || m.Decision == nil || disp(m) != "hidden exists_here" {
		t.Errorf("changed item = %+v", m)
	}
	s4, _ := Pending(f.env)
	if s4.Total != 0 || s4.Hidden != 2 {
		t.Errorf("summary after change = %+v", s4)
	}

	for _, tc := range []struct{ id, host, decision string }{
		{"setting:model", "windows", "maybe"},
		{"nonsense", "windows", DecisionMerged},
		{"setting:nothing", "windows", DecisionMerged},
		{"setting:model", "Bad Host", DecisionMerged},
		{"setting:model", "nohost", DecisionMerged},
	} {
		if err := Decide(f.env, tc.id, tc.host, tc.decision, ""); err == nil {
			t.Errorf("Decide(%q, %q, %q) succeeded", tc.id, tc.host, tc.decision)
		}
	}
}

func TestMirrorGaps(t *testing.T) {
	f := newFixture(t)
	f.local("CLAUDE.md", "# A\nx\n")
	f.local("settings.json", `{"model": "opus"}`)
	writeFile(t, filepath.Join(f.share, "hosts", "debian", "host.json"), `{"host": "debian"}`)
	f.mirror("broken", "settings.json", `{"model": `)
	f.mirror("broken", "plugins/installed_plugins.json", `[1, 2]`)
	writeFile(t, filepath.Join(f.share, "hosts", "broken", "claude.json"), `not json`)
	f.mirror("broken", "rules/ok.md", "still listed\n")

	list := f.diff(Filter{})
	if len(list) != 1 || list[0].ID != "rule:ok.md" || list[0].Source != "broken" || disp(list[0]) != "ask text_new" || list[0].Summary != "new rule file ok.md" {
		t.Errorf("items = %v", ids(list))
	}
	if _, err := Diff(f.env, Filter{Hosts: []string{"windows"}}); err == nil || !strings.Contains(err.Error(), "no mirror") {
		t.Errorf("unknown host error = %v", err)
	}
	if _, err := Diff(f.env, Filter{Hosts: []string{"fedora"}}); err == nil {
		t.Error("diff against this host succeeded")
	}
	if _, err := Diff(f.env, Filter{Kinds: []string{"bogus"}}); err == nil {
		t.Error("unknown kind accepted")
	}
	if list := f.diff(Filter{Kinds: []string{"all"}, Hosts: []string{"debian"}}); len(list) != 0 {
		t.Errorf("empty mirror gave %v", ids(list))
	}

	// A damaged local settings.json is reported, not read as empty.
	f.local("settings.json", "{")
	if _, err := Diff(f.env, Filter{Kinds: []string{KindSetting}}); err == nil {
		t.Error("broken local settings.json not reported")
	}
}

func TestNoShare(t *testing.T) {
	f := newFixture(t)
	f.env.ShareRoot = ""
	f.env.ShareErr = &core.ShareError{Reason: "not mounted"}
	if _, err := Diff(f.env, Filter{}); !errors.Is(err, core.ErrShareUnavailable) {
		t.Errorf("Diff error = %v", err)
	}
	if _, err := Pending(f.env); !errors.Is(err, core.ErrShareUnavailable) {
		t.Errorf("Pending error = %v", err)
	}
}

func TestNoOtherHosts(t *testing.T) {
	f := newFixture(t)
	s, err := Pending(f.env)
	if err != nil || s.Total != 0 || s.Fingerprint != "" {
		t.Errorf("Pending = %+v, %v", s, err)
	}
}

func TestPluginSettingTwins(t *testing.T) {
	f := newFixture(t)
	f.local("settings.json", `{"model": "opus"}`)
	f.mirror("windows", "settings.json", `{"model": "opus", "enabledPlugins": {"tool@market": true},
  "extraKnownMarketplaces": {"market": {"source": {"source": "github", "repo": "x/market"}}}}`)

	// One thing to review: the plugin. Its marketplace and the two settings
	// come with it.
	sum, err := Pending(f.env)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Total != 1 || sum.Ask[KindPlugin] != 1 || sum.Info != 0 || sum.Hidden != 0 {
		t.Errorf("summary = %+v; want the plugin counted once", sum)
	}
	list := f.diff(Filter{})
	if len(list) != 1 || list[0].ID != "plugin:tool@market" || disp(list[0]) != "ask new" {
		t.Fatalf("items = %v", ids(list))
	}
	var parts []string
	for _, p := range list[0].Parts {
		parts = append(parts, p.ID)
	}
	sort.Strings(parts)
	if strings.Join(parts, " ") != "marketplace:market setting:enabledPlugins.tool@market setting:extraKnownMarketplaces.market" {
		t.Errorf("parts = %v", parts)
	}
	if s := f.find("setting:enabledPlugins.tool@market"); !strings.Contains(s.Note, "plugin:tool@market") || s.PartOf != "plugin:tool@market" {
		t.Errorf("setting twin note = %q, part of %q", s.Note, s.PartOf)
	}
	if m := f.find("marketplace:market"); m.PartOf != "plugin:tool@market" || m.Why != "part of plugin:tool@market" {
		t.Errorf("marketplace = %+v", m)
	}

	// The marketplace and its setting only come with the plugin: a decision
	// that names one of them is not recorded.
	for _, id := range []string{"setting:extraKnownMarketplaces.market", "marketplace:market"} {
		err := Decide(f.env, id, "windows", DecisionDeclined, "not here")
		if err == nil || !strings.Contains(err.Error(), id+" comes with plugin:tool@market and is decided with it: name plugin:tool@market") {
			t.Errorf("Decide(%s) = %v, want it refused as a part", id, err)
		}
	}
	if got := mustLoadDecisions(t, f.env); len(got) != 0 {
		t.Errorf("a decision on a part was recorded: %+v", got)
	}
	// The setting that switches the plugin on is the same change as the
	// plugin: one decision, named by it, covers the plugin and all parts.
	if err := Decide(f.env, "setting:enabledPlugins.tool@market", "windows", DecisionDeclined, "not here"); err != nil {
		t.Fatal(err)
	}
	if left := ids(f.diff(Filter{})); len(left) != 0 {
		t.Errorf("after one decision, still listed: %v", left)
	}
	got := mustLoadDecisions(t, f.env)
	if len(got) != 4 || got["plugin:tool@market@windows"].Note != "not here" || got["marketplace:market@windows"].Note != "not here; part of plugin:tool@market" {
		t.Errorf("decisions = %+v", got)
	}
}

func TestHasAbsPath(t *testing.T) {
	for s, want := range map[string]bool{
		"/home/u/x": true, "/usr/bin/x": true, "/root/.local/bin/x": true,
		`C:\Users\u`: true, "d:/tools/x": true, `"E:\\x"`: true,
		"https://example.com/a": false, "npx -y server": false, "a:b": false,
		"--executable-path /opt/example.com/viewer/viewer": true, "/mnt/data/x": true, "/etc/hosts/": true,
		"/var/lib/x": true, "/tmp/claude-1000/x": true, "PATH=/srv/bin/x": true,
		"https://example.com/opt/x": false, "see docs/var/x": false,
	} {
		if got := hasAbsPath(s); got != want {
			t.Errorf("hasAbsPath(%q) = %v, want %v", s, got, want)
		}
	}
}
