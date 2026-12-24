package items

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// A skill checked out with CRLF line ends (Git for Windows) is the same
// skill as its LF copy.
func TestSkillCRLFIsTheSame(t *testing.T) {
	f := newFixture(t)
	lf := "---\nname: demo\ndescription: Demo\n---\nStep one.\nStep two.\n"
	f.local("skills/demo/SKILL.md", lf)
	f.local("skills/demo/run.py", "print(1)\n")
	f.mirror("windows", "skills/demo/SKILL.md", strings.ReplaceAll(lf, "\n", "\r\n"))
	f.mirror("windows", "skills/demo/run.py", "print(1)\r\n")
	if list := f.diff(Filter{Kinds: []string{KindSkill}}); len(list) != 0 {
		t.Errorf("CRLF copy reported: %+v", list)
	}
	sum, err := Pending(f.env)
	if err != nil || sum.Total != 0 {
		t.Errorf("pending = %+v, %v", sum, err)
	}
}

// A skill's working data (state, logs, temp folders) is not part of its
// hash, so using the skill does not bring a declined skill back.
func TestSkillWorkingDataNotCompared(t *testing.T) {
	f := newFixture(t)
	f.mirror("windows", "skills/updater/SKILL.md", "---\nname: updater\ndescription: Updates\n---\nbody\n")
	f.mirror("windows", "skills/updater/state/decisions.jsonl", "{}\n")
	f.mirror("windows", "skills/updater/tests/x/tmp123/usage.jsonl", "{}\n")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(Decide(f.env, "skill:updater", "windows", DecisionDeclined, ""))
	f.mirror("windows", "skills/updater/state/decisions.jsonl", "{}\n{\"more\":1}\n")
	f.mirror("windows", "skills/updater/state/backup/old.json.bak", "x")
	f.mirror("windows", "skills/updater/run.log", "log line")
	if list := f.diff(Filter{Kinds: []string{KindSkill}}); len(list) != 0 {
		t.Errorf("working data brought the skill back: %+v", list)
	}
	all := f.diff(Filter{Kinds: []string{KindSkill}, IncludeDecided: true})
	if len(all) != 1 || !strings.Contains(all[0].Note, "working data not compared") {
		t.Errorf("note = %+v", all)
	}
	// A real change still counts.
	f.mirror("windows", "skills/updater/SKILL.md", "---\nname: updater\ndescription: Updates\n---\nbody v2\n")
	if list := f.diff(Filter{Kinds: []string{KindSkill}}); len(list) != 1 || list[0].Status != StatusChangedSinceDecision || disp(list[0]) != "info declined_changed" {
		t.Errorf("changed SKILL.md: %+v", list)
	}
}

// Skill file hashes are cached by path, size and mtime.
func TestSkillHashCache(t *testing.T) {
	f := newFixture(t)
	f.mirror("windows", "skills/s/SKILL.md", "---\nname: s\n---\nv1\n")
	if _, err := Pending(f.env); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(f.env.StateDir, "hash-cache-2.json"))
	if err != nil || !strings.Contains(string(data), "SKILL.md") {
		t.Fatalf("cache: %s, %v", data, err)
	}
	f.local("skills/s/SKILL.md", "---\nname: s\n---\nv1\n")
	if list := f.diff(Filter{Kinds: []string{KindSkill}}); len(list) != 0 {
		t.Errorf("identical skill reported with a warm cache: %+v", list)
	}
	f.local("skills/s/SKILL.md", "---\nname: s\n---\nv2 changed\n")
	if list := f.diff(Filter{Kinds: []string{KindSkill}}); len(list) != 1 {
		t.Errorf("changed local skill not seen through the cache: %+v", list)
	}
}

// A plugin that is only listed as disabled on the other host, and not
// installed there, offers nothing to merge.
func TestDisabledOnlyPluginNotPending(t *testing.T) {
	f := newFixture(t)
	f.mirror("windows", "settings.json", `{"enabledPlugins": {"paper@synced": false, "tool@market": true}}`)
	f.mirror("windows", "plugins/installed_plugins.json", `{"version": 2, "plugins": {"tool@market": [{"scope": "user"}]}}`)
	got := byID(f.diff(Filter{Kinds: []string{KindPlugin}}))
	if p := got["plugin:paper@synced@windows"]; p.Class != ClassOSSpecific || disp(p) != "hidden nothing_to_merge" || p.Why != "switched off there and not installed here" {
		t.Errorf("disabled-only plugin = %+v", p)
	}
	if p := got["plugin:tool@market@windows"]; p.Class != ClassPortable || disp(p) != "ask new" {
		t.Errorf("installed plugin = %+v", p)
	}
	sum, _ := Pending(f.env)
	if sum.Ask[KindPlugin] != 1 || sum.Total != 1 || sum.Hidden != 1 {
		t.Errorf("to review = %+v", sum)
	}
}

// Windows-only MCP commands and project servers of folders that do not
// exist here are OS-specific.
func TestMCPClassesForOtherOS(t *testing.T) {
	f := newFixture(t)
	here := t.TempDir()
	writeFile(t, f.env.ClaudeJSON, `{}`)
	writeFile(t, filepath.Join(f.share, "hosts", "windows", "claude.json"), `{
  "mcpServers": {
    "seeker": {"command": "run-mcp", "args": ["--", "cmd", "/c", "npx", "mcp-seeker"]},
    "ps": {"command": "powershell", "args": ["-File", "x"]},
    "node": {"command": "npx", "args": ["-y", "server"]},
    "viewer": {"command": "npx", "args": ["--executable-path", "/opt/example.com/viewer/viewer"]}
  },
  "projects": {
    "C:/Users/u/Work/app": {"mcpServers": {"atelier": {"type": "sse", "url": "http://localhost:1/sse"}}},
    "`+filepath.ToSlash(here)+`": {"mcpServers": {"shared": {"type": "sse", "url": "http://localhost:2/sse"}}}
  }
}`)
	got := byID(f.diff(Filter{Kinds: []string{KindMCP}}))
	for id, class := range map[string]string{
		"mcp:seeker": ClassOSSpecific, "mcp:ps": ClassOSSpecific, "mcp:node": ClassPortable, "mcp:viewer": ClassOSSpecific,
		"mcp:C--Users-u-Work-app/atelier":                      ClassOSSpecific,
		"mcp:" + core.Slug(filepath.ToSlash(here)) + "/shared": ClassPortable,
	} {
		if it, ok := got[id+"@windows"]; !ok || it.Class != class {
			t.Errorf("%s: class %q (present %v), want %s", id, it.Class, ok, class)
		}
	}
}

// After windows merged (and adapted) this host's CLAUDE.md section, its
// adaptation does not come back here as news.
func TestAdaptedMergeDoesNotBounceBack(t *testing.T) {
	f := newFixture(t)
	f.local("CLAUDE.md", "# Test on a copy\nUse a second folder.\n")
	f.mirror("windows", "CLAUDE.md", "# Test on a copy\nUse a Windows Sandbox.\n")
	list := f.diff(Filter{Kinds: []string{KindClaudeMD}})
	if len(list) != 1 || list[0].Class != ClassPortable {
		t.Fatalf("before: %+v", list)
	}
	// What windows' claude-exchange recorded when it merged fedora's version, as
	// mirrored to its state folder; the hash is fedora's current section.
	ours, _ := claudeMDEntries(side{env: f.env, dir: f.claude})
	writeFile(t, filepath.Join(f.share, "hosts", "windows", "state", "decisions.json"),
		`{"claude_md:test-on-a-copy@fedora": {"decision": "merged", "hash": "`+ours[0].hash+`", "at": "2026-12-18T10:00:00Z", "note": "adapted"}}`)
	list = f.diff(Filter{Kinds: []string{KindClaudeMD}})
	if len(list) != 1 || list[0].Class != ClassOSSpecific || !strings.Contains(list[0].Note, "adapted") || disp(list[0]) != "hidden adapted_there" {
		t.Fatalf("after: %+v", list)
	}
	if list[0].Why != "windows took this host's version and adapted it" {
		t.Errorf("why = %q", list[0].Why)
	}
	if sum, _ := Pending(f.env); sum.Total != 0 {
		t.Errorf("adaptation still to review: %+v", sum)
	}
	// This host changes its own version: only this host changed it since, so
	// there is still nothing to review.
	f.local("CLAUDE.md", "# Test on a copy\nUse a second folder, always.\n")
	if sum, _ := Pending(f.env); sum.Total != 0 || sum.Hidden != 1 {
		t.Errorf("after a local change: %+v", sum)
	}
	if list = f.diff(Filter{Kinds: []string{KindClaudeMD}}); len(list) != 1 || disp(list[0]) != "hidden changed_here" {
		t.Errorf("after a local change: %+v", list)
	}
	// windows changes its section: that is news.
	f.mirror("windows", "CLAUDE.md", "# Test on a copy\nUse a Windows Sandbox or a spare disk.\n")
	if sum, _ := Pending(f.env); sum.Total != 1 {
		t.Errorf("after a change on windows: %+v", sum)
	}
}
