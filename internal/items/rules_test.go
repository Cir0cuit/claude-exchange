package items

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// Cases for clauses of the sorting rules that no other test can fail.

// Rule 7: a backup copy is not offered; a file whose name merely holds the
// letters "bak" is.
func TestBackupCopiesAreNotOffered(t *testing.T) {
	for name, want := range map[string]bool{
		"x.md.bak": true, "x.bak.md": true, "x.md.bak-20261219": true, "x.bak2": true, "x.md~": true,
		"x.md.orig": true, "x.md.old": true, "sub/x.BAK": true, "x.bak_old.md": true,
		"team.bakery.md": false, "x.md": false, "rebake.md": false, "bak.md": false, "old.md": false, "x.backup.md": false,
	} {
		if got := backupName(name); got != want {
			t.Errorf("backupName(%q) = %v, want %v", name, got, want)
		}
	}
	w := newWorld(t)
	for _, name := range []string{"ship.md.bak", "ship.bak.md", "ship.md.bak-20261219", "ship.md~", "ship.md.orig", "ship.md.old"} {
		w.mirror("fedora", "agents/"+name, "An agent.\n")
		w.mirror("fedora", "commands/"+name, "A command.\n")
		w.want("agent:"+name, "hidden nothing_to_merge")
		if it := w.want("command:"+name, "hidden nothing_to_merge"); it.Why != "a backup copy" {
			t.Errorf("sentence = %q", it.Why)
		}
	}
	w.mirror("fedora", "rules/style.md.bak", "Write plainly.\n")
	w.mirror("fedora", "hooks/run.sh.orig", "#!/bin/sh\n")
	w.want("rule:style.md.bak", "hidden nothing_to_merge")
	w.want("hook_script:run.sh.orig", "hidden nothing_to_merge")
	// Ordinary files are a choice.
	w.mirror("fedora", "agents/team.bakery.md", "The bakery team.\n")
	w.mirror("fedora", "commands/ship.md", "Ships.\n")
	w.want("agent:team.bakery.md", "ask new")
	w.want("command:ship.md", "ask new")
}

// Rule 15 holds for agents and commands as well as skills.
func TestAgentAndCommandMadeForAnotherOS(t *testing.T) {
	w := newWorld(t)
	body := strings.Join(winLines[:4], "\n") + "\n"
	w.mirror("windows", "agents/winfix.md", body)
	w.mirror("windows", "commands/winfix.md", body)
	w.want("agent:winfix.md", "info other_os_only")
	w.want("command:winfix.md", "info other_os_only")
	// One sign of this OS, and it is a choice.
	w.mirror("windows", "agents/mixed.md", body+"Or run ~/bin/fix on Linux.\n")
	w.mirror("windows", "commands/mixed.md", body+"Or run ~/bin/fix on Linux.\n")
	w.want("agent:mixed.md", "ask new")
	w.want("command:mixed.md", "ask new")
}

// A skill, agent, command or hook script that stays a question says so when
// its text names paths or programs of the other OS.
func TestQuestionWithSignsOfAnotherOSIsFlagged(t *testing.T) {
	w := newWorld(t)
	w.mirror("windows", "agents/registry.md", "Use `reg query HKLM\\Software\\X` and powershell Get-ItemProperty.\n")
	w.mirror("windows", "commands/report.md", "Open the report: start %USERPROFILE%\\report.html\n")
	w.skill("windows", "tooling", "Runs C:\\Tools\\bin\\tool on the input.", nil)
	w.mirror("windows", "hooks/winlean.py", "import os\nexe = r'C:\\Tools\\tool.exe' if os.name == 'nt' else '/usr/bin/tool'\n")
	w.mirror("windows", "hooks/both.js", "console.log('done');\n")
	w.settings("windows", obj{"hooks": obj{
		"PostToolUse": arr{hook("Bash", `node "%USERPROFILE%\.claude\hooks\both.js"`, 5)},
		"PreToolUse":  arr{hook("Bash", "node .claude/hooks/both.js", 5)},
	}})
	for _, id := range []string{"agent:registry.md", "command:report.md", "skill:tooling", "hook_script:winlean.py", "hook_script:both.js"} {
		if it := w.want(id, "ask new"); !contains(it.Flags, FlagOtherOSPaths) {
			t.Errorf("%s: flags %v, want %s", id, it.Flags, FlagOtherOSPaths)
		}
	}
	// No sign of another OS, no note; and a host with this OS can name such
	// paths too.
	w.mirror("windows", "agents/plain.md", "Reviews the plan.\n")
	w.mirror("fedora", "commands/wine.md", "Start it with C:\\Tools\\run.exe under wine.\n")
	if it := w.want("agent:plain.md", "ask new"); len(it.Flags) != 0 {
		t.Errorf("plain.md: flags %v", it.Flags)
	}
	// Written for both alike: no note.
	w.skill("windows", "anywhere", "State is kept in %LOCALAPPDATA%\\tool on Windows and in ~/.cache/tool on Linux.", nil)
	if it := w.want("skill:anywhere", "ask new"); len(it.Flags) != 0 {
		t.Errorf("anywhere: flags %v", it.Flags)
	}
	if it := w.want("command:wine.md", "ask new"); !contains(it.Flags, FlagOtherOSPaths) {
		t.Errorf("wine.md: flags %v", it.Flags)
	}
}

// P2: a setting that is banned or written by a tool is never a part of a
// skill, also when it names the skill or its folder.
func TestBannedAndToolWrittenSettingsAreNeverParts(t *testing.T) {
	w := newWorld(t)
	w.skill("fedora", "gauge", "Measures.", nil)
	w.skill("fedora", "suspect-x", "Helps.", nil)
	w.settings("fedora", obj{
		"hooks": obj{
			"SessionStart": arr{hook("", `"/home/u/.local/share/claude-exchange/claude-exchange" hook session-start --from skills/gauge/`, 15)},
			"PreToolUse":   arr{hook("*", "python3 ~/.claude/skills/gauge/run.py", 5)},
		},
		"skillOverrides": obj{"suspect-x": "off"},
	})
	it := w.want("skill:gauge", "ask new")
	if got := partIDs(it); len(got) != 1 || !strings.HasPrefix(got[0], "setting:hooks.PreToolUse.") {
		t.Errorf("parts = %v, want only the hook that is not claude-exchange's own", got)
	}
	own := 0
	for id, other := range w.top() {
		if strings.HasPrefix(id, "setting:hooks.SessionStart.") {
			own++
			if disp(other) != "hidden made_by_tool" {
				t.Errorf("claude-exchange's own hook: %s", disp(other))
			}
		}
	}
	if own != 1 {
		t.Errorf("claude-exchange's own hook is listed %d times on its own, want once", own)
	}
	// The banned skill and its banned setting are two lines of
	// information; neither comes with the other.
	if banned := w.want("skill:suspect-x", "info banned"); len(banned.Parts) != 0 {
		t.Errorf("the banned skill has parts: %v", partIDs(banned))
	}
	w.want("setting:skillOverrides.suspect-x", "info banned")
}

// P2e: a skill override whose name holds a colon names a plugin's skill and
// is never a part of a skill that is missing here, not even of a skill
// folder that carries that very name.
func TestSkillOverrideWithAColonIsNeverAPart(t *testing.T) {
	w := newWorld(t)
	w.skill("fedora", "docs", "Writes documents.", nil)
	// On the share a colon in a file name is written in its safe form.
	w.skill("fedora", core.ShareSafeName("pack:docs"), "A folder with a colon in its name.", nil)
	w.settings("fedora", obj{"skillOverrides": obj{"pack:docs": "off", "docs": "user-invocable-only"}})
	it := w.want("skill:docs", "ask new")
	if got := strings.Join(partIDs(it), " "); got != "setting:skillOverrides.docs" {
		t.Errorf("parts = %q, want only the override of the skill itself", got)
	}
	if odd := w.want("skill:pack:docs", "ask new"); len(odd.Parts) != 0 {
		t.Errorf("the skill folder with a colon took the override as a part: %v", partIDs(odd))
	}
	w.want("setting:skillOverrides.pack:docs", "ask new")
}

// P1: an item left for later for one host stays one flagged line when
// another host has the same content.
func TestLaterWithTheSameContentOnAnotherHost(t *testing.T) {
	w := newWorld(t)
	w.settings("windows", obj{"enableWorkflows": true})
	if err := Decide(w.env, "setting:enableWorkflows", "windows", DecisionLater, ""); err != nil {
		t.Fatal(err)
	}
	w.settings("fedora", obj{"enableWorkflows": true})
	it := w.want("setting:enableWorkflows", "ask new")
	if !contains(it.Flags, FlagLater) || strings.Join(it.Sources, ",") != "fedora,windows" {
		t.Errorf("item = flags %v, sources %v", it.Flags, it.Sources)
	}
	if sum := w.summary(); sum.Total != 0 || sum.Later != 1 {
		t.Errorf("summary = %+v, want nothing to review and one item left for later", sum)
	}
}

// Rule 14: only a CLAUDE.md section is compared with the sections here for
// overlap; a rule file is not.
func TestOverlapIsOnlyForSections(t *testing.T) {
	w := newWorld(t)
	text := "Before installing any extension, plugin, marketplace or server, run the scale skill and follow its verdict.\n"
	w.local("CLAUDE.md", "# scale\n"+text)
	w.mirror("fedora", "CLAUDE.md", "# scale\n"+text+"\n# Check every recipe\n"+text+"Round the weight to grams.\n")
	w.mirror("fedora", "rules/check.md", text+"Round the weight to grams.\n")
	if _, ok := flag(w.want("claude_md:check-every-recipe", "ask text_new"), FlagOverlaps); !ok {
		t.Error("the section is not flagged as close to the one here")
	}
	if got, ok := flag(w.want("rule:check.md", "ask text_new"), FlagOverlaps); ok {
		t.Errorf("a rule file is flagged as close to a section: %q", got)
	}
}

// The twin setting of a plugin always follows the plugin, also when the
// plugin is installed here: the plugin's state on this host is one thing.
func TestPluginSettingFollowsAnInstalledPlugin(t *testing.T) {
	w := newWorld(t)
	installed := js(obj{"version": 2, "plugins": obj{"tool@market": arr{obj{"scope": "user"}}}})
	w.local("plugins/installed_plugins.json", installed)
	w.mirror("fedora", "plugins/installed_plugins.json", installed)
	w.settings("fedora", obj{"enabledPlugins": obj{"tool@market": true}})
	it := w.want("plugin:tool@market", "hidden exists_here")
	if got := strings.Join(partIDs(it), " "); got != "setting:enabledPlugins.tool@market" {
		t.Errorf("parts = %q", got)
	}
	w.notListed("setting:enabledPlugins.tool@market")
	if sum := w.summary(); sum.Total != 0 {
		t.Errorf("summary = %+v", sum)
	}
}

// A decisions file that holds the JSON value null is an empty one.
func TestDecisionsFileHoldingNull(t *testing.T) {
	w := newWorld(t)
	w.settings("fedora", obj{"newset": true})
	writeFile(t, filepath.Join(w.env.StateDir, "decisions.json"), "null\n")
	w.want("setting:newset", "ask new")
	w.decide("setting:newset", DecisionDeclined)
	data, err := os.ReadFile(filepath.Join(w.env.StateDir, "decisions.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]Decision
	if err := json.Unmarshal(data, &got); err != nil || got["setting:newset@fedora"].Decision != DecisionDeclined {
		t.Errorf("decisions = %s (%v)", data, err)
	}
	writeFile(t, filepath.Join(w.share, "hosts", "fedora", "state", "decisions.json"), "null\n")
	w.notListed("setting:newset")
}

// M2 and M3: one memory text that is a note of one project on one host
// (hidden) and a note of the home project on another (listed) is one line,
// and recording the rest writes one record: the hidden copy is not shown
// and not recorded.
func TestHiddenCopyOfAListedMemoryNoteIsNotRecorded(t *testing.T) {
	w := newWorld(t)
	homeHere := core.Slug(w.home)
	winHome := core.Slug(`C:\Users\wu`)
	w.note("fedora", homeHere, "shelves", "project", "The locker has two shelves.")
	w.note("windows", winHome+"-dev", "shelves-dev", "project", "The locker has two shelves.")
	p, err := run(w.env, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.nodes) != 1 || p.nodes[0].it.Disposition == DispHidden || len(p.nodes[0].it.Records) != 1 || p.nodes[0].it.Records[0].Host != "fedora" {
		t.Fatalf("nodes = %+v", p.nodes[0].it)
	}
	res := w.decideMany(nil, DecideOptions{MemoryRest: DecisionDeclined})
	if res.Records != 1 {
		t.Errorf("%d records, want 1", res.Records)
	}
	if got := w.decisionKeys(); len(got) != 1 || got[0] != "memory:"+homeHere+"/shelves@fedora" {
		t.Errorf("decision keys = %v; the hidden copy on windows must not be recorded", got)
	}
}
