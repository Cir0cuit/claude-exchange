package items

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// world is the fixture of the sorting tests. This host is "debian" (linux,
// user u, home = the temp home). The sources are fedora (linux, the same
// home path), fedora-root (linux, /root) and windows (windows, user wu, home
// C:\Users\wu). Everything in it is made up.
type world struct {
	*fixture
	home string
}

type (
	obj = map[string]any
	arr = []any
)

func js(v any) string {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		panic(err)
	}
	return string(data)
}

func newWorld(t *testing.T) *world {
	t.Helper()
	f := newFixture(t)
	f.env.Host = "debian"
	f.env.OS = "linux"
	w := &world{fixture: f, home: f.env.Home}
	f.hostInfo("fedora", "linux", "u", w.home)
	f.hostInfo("fedora-root", "linux", "root", "/root")
	f.hostInfo("windows", "windows", "wu", `C:\Users\wu`)
	return w
}

// settings writes the settings.json of host ("" is this host).
func (w *world) settings(host string, v obj) {
	if host == "" {
		w.local("settings.json", js(v))
		return
	}
	w.mirror(host, "settings.json", js(v))
}

// mcp writes the MCP servers of host ("" is this host): user scope servers
// and, per project folder, project scope servers.
func (w *world) mcp(host string, servers obj, projects obj) {
	doc := obj{"mcpServers": servers}
	if projects != nil {
		p := obj{}
		for folder, s := range projects {
			p[folder] = obj{"mcpServers": s}
		}
		doc["projects"] = p
	}
	path := w.env.ClaudeJSON
	if host != "" {
		path = w.env.ClaudeJSONOf(host)
	}
	writeFile(w.t, path, js(doc))
}

// skill writes a skill of host ("" is this host): its SKILL.md body and any
// other files.
func (w *world) skill(host, name, body string, files map[string]string) {
	put := func(rel, content string) {
		if host == "" {
			w.local("skills/"+name+"/"+rel, content)
		} else {
			w.mirror(host, "skills/"+name+"/"+rel, content)
		}
	}
	put("SKILL.md", "---\nname: "+name+"\ndescription: The "+name+" skill\n---\n"+body+"\n")
	for rel, content := range files {
		put(rel, content)
	}
}

func hook(matcher, command string, timeout int) obj {
	h := obj{"hooks": arr{obj{"type": "command", "command": command, "timeout": timeout}}}
	if matcher != "" {
		h["matcher"] = matcher
	}
	return h
}

func (w *world) pass() *pass {
	w.t.Helper()
	p, err := run(w.env, nil, false)
	if err != nil {
		w.t.Fatalf("run: %v", err)
	}
	return p
}

// top returns the listed, undecided items by id.
func (w *world) top() map[string]Item {
	w.t.Helper()
	m := map[string]Item{}
	for _, it := range w.diff(Filter{}) {
		if _, dup := m[it.ID]; dup {
			w.t.Errorf("%s is listed twice", it.ID)
		}
		m[it.ID] = it
	}
	return m
}

// want checks that id is listed with this "<disposition> <reason>" and
// returns it.
func (w *world) want(id, dispReason string) Item {
	w.t.Helper()
	it, ok := w.top()[id]
	if !ok {
		w.t.Errorf("%s is not listed; want %s", id, dispReason)
		return Item{}
	}
	if disp(it) != dispReason {
		w.t.Errorf("%s: %s (%s); want %s", id, disp(it), it.Why, dispReason)
	}
	return it
}

func (w *world) notListed(ids ...string) {
	w.t.Helper()
	top := w.top()
	for _, id := range ids {
		if it, ok := top[id]; ok {
			w.t.Errorf("%s is listed (%s); want it not listed", id, disp(it))
		}
	}
}

func (w *world) decide(id, decision string) {
	w.t.Helper()
	if err := Decide(w.env, id, "", decision, ""); err != nil {
		w.t.Fatalf("Decide(%s, %s): %v", id, decision, err)
	}
}

// decisionKeys lists the keys of the decisions file, sorted.
func (w *world) decisionKeys() []string {
	w.t.Helper()
	var keys []string
	for k := range mustLoadDecisions(w.t, w.env) {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (w *world) summary() Summary {
	w.t.Helper()
	sum, err := Pending(w.env)
	if err != nil {
		w.t.Fatalf("Pending: %v", err)
	}
	return sum
}

func partIDs(it Item) []string {
	var out []string
	for _, p := range it.Parts {
		out = append(out, p.ID)
	}
	sort.Strings(out)
	return out
}

func flag(it Item, prefix string) (string, bool) {
	for _, f := range it.Flags {
		if strings.HasPrefix(f, prefix) {
			return strings.TrimPrefix(f, prefix), true
		}
	}
	return "", false
}

// invariants checks what must hold for every fixture: one disposition, a
// reason and a sentence per item; each id once; nothing that exists here is
// asked unless it is text or only adds entries; parts are never listed on
// their own; and every difference is accounted for. Every Diff of a test
// fixture runs it.
func (w *fixture) invariants() {
	w.t.Helper()
	p, err := run(w.env, nil, false)
	if err != nil {
		return // a world that cannot be compared is another test's subject
	}
	seen := map[string]bool{}
	instance := map[string]bool{}
	var parts []*cand
	accounted := 0
	for _, n := range p.nodes {
		it := n.it
		switch it.Disposition {
		case DispAsk, DispInfo, DispHidden:
		default:
			w.t.Errorf("%s: disposition %q", it.ID, it.Disposition)
		}
		if it.Reason == "" || it.Why == "" || it.Summary == "" {
			w.t.Errorf("%s: reason %q, sentence %q, summary %q", it.ID, it.Reason, it.Why, it.Summary)
		}
		if seen[it.ID] {
			w.t.Errorf("%s is listed twice", it.ID)
		}
		seen[it.ID] = true
		text := it.Kind == KindClaudeMD || it.Kind == KindRule
		if it.Disposition == DispAsk && n.prim.loc != nil && !text && it.Reason != ReasonAddsEntries {
			w.t.Errorf("%s exists here and is asked (%s)", it.ID, it.Reason)
		}
		if len(it.Sources) == 0 || it.Source != it.Sources[0] {
			w.t.Errorf("%s: source %q, sources %v", it.ID, it.Source, it.Sources)
		}
		if len(it.Records) < len(n.insts) {
			w.t.Errorf("%s: %d records for %d instances", it.ID, len(it.Records), len(n.insts))
		}
		accounted += len(n.all)
		for _, c := range n.all {
			instance[c.key()] = true
			accounted += len(c.parts)
			parts = append(parts, c.parts...)
		}
	}
	for _, c := range parts {
		if instance[c.key()] {
			w.t.Errorf("%s is a part and is also listed on its own", c.key())
		}
		if c.it.Reason != ReasonPartOf || c.it.PartOf == "" || c.it.Why == "" || len(c.parts) != 0 {
			w.t.Errorf("part %s: reason %q, part of %q, sentence %q, %d parts of its own", c.key(), c.it.Reason, c.it.PartOf, c.it.Why, len(c.parts))
		}
	}
	if accounted != p.raw {
		w.t.Errorf("%d differences, but items, parts and folded copies add up to %d", p.raw, accounted)
	}
	// The summary counts the same without dropping anything.
	sum, err := Pending(w.env)
	if err != nil {
		w.t.Errorf("Pending: %v", err)
		return
	}
	if got := sum.Total + sum.Later + sum.Info + sum.Hidden + sum.Decided + sum.Parts + sum.Folded; got != sum.Raw || sum.Raw != p.raw {
		w.t.Errorf("summary %+v adds up to %d, with %d differences found", sum, got, p.raw)
	}
}

var triageCases = []struct {
	name string
	run  func(t *testing.T, w *world)
}{
	{"new_sections", func(t *testing.T, w *world) {
		w.local("CLAUDE.md", "# Local rule\nKeep it local.\n")
		w.mirror("fedora", "CLAUDE.md", "# Local rule\nKeep it local.\n\n# Check the units\nMetric only.\n\n# Test on a copy\nNever touch the original.\n")
		w.mirror("windows", "CLAUDE.md", "# Release Notes (MANDATORY)\nNewest first.\n\n# Version Numbers\nCount up by one.\n\n# Code Comments\nFull sentences.\n")
		for _, id := range []string{"check-the-units", "test-on-a-copy", "release-notes", "version-numbers", "code-comments"} {
			it := w.want("claude_md:"+id, "ask text_new")
			if it.Why != "new, not on this host" || len(it.Sources) != 1 || len(it.Flags) != 0 {
				t.Errorf("%s: %q, sources %v, flags %v", id, it.Why, it.Sources, it.Flags)
			}
		}
		if it := w.top()["claude_md:release-notes"]; it.Summary != `new section "Release Notes"` {
			t.Errorf("summary = %q", it.Summary)
		}
		if sum := w.summary(); sum.Total != 5 || sum.Ask[KindClaudeMD] != 5 || strings.Join(sum.Hosts, ",") != "fedora,windows" {
			t.Errorf("summary = %+v", sum)
		}
	}},
	{"overlap", func(t *testing.T, w *world) {
		w.local("CLAUDE.md", "# scale\nBefore mixing, pouring or baking any dough, batter, filling or glaze, weigh every part with the kitchen scale and write down the weight.\n\n# Unrelated\nWater the plants twice a week, never at noon.\n")
		w.mirror("fedora", "CLAUDE.md", "# Check every recipe before baking it\nBefore mixing, pouring or baking any dough, batter, filling or glaze, weigh every part with the kitchen scale and write down the weight. "+
			"That holds for recipes from a book, a friend or an old magazine as well. Round the weight to grams and note the scale that was used for the work.\n\n"+
			"# Something else\nLabel every box with the month and year it was packed.\n")
		it := w.want("claude_md:check-every-recipe-before-baking-it", "ask text_new")
		if title, ok := flag(it, FlagOverlaps); !ok || title != "scale" {
			t.Errorf("flags = %v, want overlaps:scale", it.Flags)
		}
		if other := w.want("claude_md:something-else", "ask text_new"); len(other.Flags) != 0 {
			t.Errorf("unrelated section flagged: %v", other.Flags)
		}
	}},
	{"other_os_paths", func(t *testing.T, w *world) {
		w.mirror("windows", "CLAUDE.md", "# Backup jobs\nCopies go to C:\\Windows\\x and are read with PowerShell.\n\n# Plain\nNo paths here.\n")
		it := w.want("claude_md:backup-jobs", "ask text_new")
		if !contains(it.Flags, FlagOtherOSPaths) {
			t.Errorf("flags = %v", it.Flags)
		}
		if plain := w.want("claude_md:plain", "ask text_new"); contains(plain.Flags, FlagOtherOSPaths) {
			t.Errorf("plain section flagged: %v", plain.Flags)
		}
	}},
	{"scalars", func(t *testing.T, w *world) {
		w.settings("", obj{"model": "opus"})
		w.settings("fedora", obj{"model": "opus", "disableConnectors": true, "feedbackDrafts": "notify", "autoCompactEnabled": true, "apiToken": "made-up-value"})
		for id, summary := range map[string]string{
			"setting:disableConnectors":  "new setting disableConnectors = true",
			"setting:feedbackDrafts":     `new setting feedbackDrafts = "notify"`,
			"setting:autoCompactEnabled": "new setting autoCompactEnabled = true",
			"setting:apiToken":           `new setting apiToken = "<hidden>"`, // what may be a secret is never in a list line
		} {
			if it := w.want(id, "ask new"); it.Summary != summary {
				t.Errorf("%s: summary %q, want %q", id, it.Summary, summary)
			}
		}
	}},
	{"same_from_two_hosts", func(t *testing.T, w *world) {
		w.settings("fedora", obj{"enableWorkflows": true, "idleCompaction": false})
		w.settings("windows", obj{"enableWorkflows": true, "idleCompaction": false})
		it := w.want("setting:enableWorkflows", "ask new")
		if strings.Join(it.Sources, ",") != "fedora,windows" || len(it.Variants) != 0 {
			t.Errorf("sources %v, versions %v", it.Sources, it.Variants)
		}
		if sum := w.summary(); sum.Total != 2 || len(sum.Keys) != 2 || sum.Keys[0] != "setting:enableWorkflows "+it.Hash {
			t.Errorf("summary = %+v", sum)
		}
		// One decision covers both hosts.
		w.decide("setting:enableWorkflows", DecisionMerged)
		if got := strings.Join(w.decisionKeys(), " "); got != "setting:enableWorkflows@fedora setting:enableWorkflows@windows" {
			t.Errorf("decision keys = %s", got)
		}
		w.notListed("setting:enableWorkflows")
		w.want("setting:idleCompaction", "ask new")
	}},
	{"skillOverride_installed_skill", func(t *testing.T, w *world) {
		w.skill("", "x", "Draws plans.", nil)
		w.skill("fedora", "x", "Draws plans.", nil)
		w.skill("fedora", "y", "Counts words.", nil)
		w.settings("fedora", obj{"skillOverrides": obj{"x": "user-invocable-only", "y": "off", "pack:docs": "off"}})
		// Skill x is here: its override is a choice of its own.
		if it := w.want("setting:skillOverrides.x", "ask new"); it.Summary != `new setting skillOverrides.x = "user-invocable-only"` || len(it.Parts) != 0 {
			t.Errorf("override of an installed skill = %+v", it)
		}
		// A name with a colon is a plugin's skill, never a part.
		w.want("setting:skillOverrides.pack:docs", "ask new")
		// Skill y is new: its override comes with it.
		y := w.want("skill:y", "ask new")
		if strings.Join(partIDs(y), " ") != "setting:skillOverrides.y" {
			t.Errorf("parts of the new skill = %v", partIDs(y))
		}
		w.notListed("setting:skillOverrides.y")
	}},
	{"env_alone", func(t *testing.T, w *world) {
		w.settings("", obj{"enabledPlugins": obj{"tool@market": false}})
		w.local("plugins/installed_plugins.json", js(obj{"version": 2, "plugins": obj{"tool@market": arr{obj{"scope": "user"}}}}))
		w.settings("windows", obj{"enabledPlugins": obj{"tool@market": true}, "env": obj{"TOOL_MODE": "off"}})
		w.mirror("windows", "plugins/installed_plugins.json", js(obj{"version": 2, "plugins": obj{"tool@market": arr{obj{"scope": "user"}}}}))
		// The variable is not tied to the plugin by its name.
		if it := w.want("setting:env.TOOL_MODE", "ask new"); len(it.Parts) != 0 || it.Summary != `new setting env.TOOL_MODE = "off"` {
			t.Errorf("env setting = %+v", it)
		}
		w.want("plugin:tool@market", "hidden exists_here")
	}},
	{"records", func(t *testing.T, w *world) {
		w.settings("", obj{"sandbox": obj{"enabled": true}})
		w.settings("windows", obj{
			"attribution": obj{"commit": "", "pr": ""},
			"worktree":    obj{"baseRef": "fresh"},
			"sandbox":     obj{"enabled": true, "network": "off"},
		})
		if it := w.want("setting:worktree", "ask new"); it.Summary != `new setting worktree = {"baseRef":"fresh"}` || it.Adds != "" {
			t.Errorf("worktree = %q, adds %q", it.Summary, it.Adds)
		}
		w.want("setting:attribution", "ask new")
		// A record that is here is one value: it is never split into
		// members to add.
		if it := w.want("setting:sandbox", "hidden exists_here"); it.Adds != "" {
			t.Errorf("a record was split: %q", it.Adds)
		}
	}},
	{"skill_bundle", func(t *testing.T, w *world) {
		w.settings("", obj{"statusLine": obj{"type": "command", "command": "sh ~/.claude/statusline.sh"}})
		w.skill("windows", "gauge", "Install with `python scripts/install.py`. State is kept in %LOCALAPPDATA%\\gauge on Windows and in ~/.cache/gauge on Linux.",
			map[string]string{"scripts/install.py": "print('install')\n", "scripts/hook.py": "print('hook')\n", "scripts/status.py": "print('status')\n"})
		run := func(arg string) string {
			return `python "C:\Users\wu\.claude\skills\gauge\scripts\hook.py" ` + arg
		}
		w.settings("windows", obj{
			"hooks": obj{
				"PreToolUse":  arr{hook("*", run("pre"), 10)},
				"PostToolUse": arr{hook("Agent", run("post"), 10)},
				"PreCompact":  arr{hook("", run("compact"), 10)},
				"SessionStart": arr{
					hook("startup", run("start"), 10), hook("clear", run("clear"), 10), hook("fork", run("fork"), 10),
					hook("resume", run("resume"), 10), hook("compact", run("restore"), 10),
				},
			},
			"statusLine": obj{"type": "command", "command": "python C:/Users/wu/.claude/skills/gauge/scripts/status.py"},
		})
		top := w.top()
		if len(top) != 1 {
			t.Errorf("listed: %v; want the skill alone", ids(w.diff(Filter{})))
		}
		it := w.want("skill:gauge", "ask new")
		if len(it.Parts) != 9 {
			t.Fatalf("parts = %v, want 8 hooks and the status line", partIDs(it))
		}
		hooks := 0
		for _, p := range it.Parts {
			switch {
			case p.ID == "setting:statusLine":
				if !p.ExistsHere || p.Title != "status line" {
					t.Errorf("status line part = %+v; this host has its own", p)
				}
			case strings.HasPrefix(p.ID, "setting:hooks."):
				hooks++
				if p.ExistsHere || !strings.HasPrefix(p.Title, "hook ") || p.Source != "windows" {
					t.Errorf("hook part = %+v", p)
				}
			}
		}
		if hooks != 8 {
			t.Errorf("%d hook parts, want 8", hooks)
		}
		if rel, ok := flag(it, FlagOwnInstaller); !ok || rel != "scripts/install.py" {
			t.Errorf("flags = %v, want own_installer:scripts/install.py", it.Flags)
		}
		if it.Summary != "new skill gauge: The gauge skill" {
			t.Errorf("summary = %q", it.Summary)
		}
		if sum := w.summary(); sum.Total != 1 || sum.Ask[KindSkill] != 1 || sum.Hidden != 0 {
			t.Errorf("summary = %+v", sum)
		}
		// A part is found by its id and names its head.
		part, err := Find(w.env, "setting:statusLine", "")
		if err != nil || part.PartOf != "skill:gauge" || part.Why != "part of skill:gauge" || part.Mine == "" || part.Theirs == "" {
			t.Errorf("Find(part) = %+v, %v", part, err)
		}
		// One decision records the skill and everything that comes with it.
		w.decide("skill:gauge", DecisionDeclined)
		got := mustLoadDecisions(t, w.env)
		if len(got) != 10 {
			t.Errorf("%d decision keys, want 10: %v", len(got), w.decisionKeys())
		}
		if d := got["setting:statusLine@windows"]; d.Decision != DecisionDeclined || d.Note != "part of skill:gauge" {
			t.Errorf("part decision = %+v", d)
		}
		if left := w.top(); len(left) != 0 {
			t.Errorf("still listed after the decision: %v", ids(w.diff(Filter{})))
		}
	}},
	{"two_versions", func(t *testing.T, w *world) {
		if runtime.GOOS == "windows" {
			t.Skip("the case builds a Unix path from the temp home, which is a drive path on Windows")
		}
		python := w.home + "/Flatbed/.venv/bin/python"
		w.mcp("", obj{}, nil)
		w.mcp("fedora", obj{"flatbed": obj{"command": python, "args": arr{"-m", "flatbed"}}}, nil)
		w.mcp("windows", obj{"flatbed": obj{"command": `C:\Users\wu\Flatbed\.venv\Scripts\python.exe`, "args": arr{"-m", "flatbed"}}}, nil)
		it := w.want("mcp:flatbed", "ask new")
		if it.Source != "fedora" || len(it.Sources) != 1 {
			t.Errorf("sources = %v, want fedora (the version for this OS)", it.Sources)
		}
		if p, ok := flag(it, FlagNeeds); !ok || p != python {
			t.Errorf("flags = %v, want needs:%s", it.Flags, python)
		}
		if len(it.Variants) != 1 || it.Variants[0].Host != "windows" || it.Variants[0].Disposition != DispInfo || it.Variants[0].Reason != ReasonOtherOSOnly {
			t.Errorf("other versions = %+v", it.Variants)
		}
		if it.Summary != "new MCP server flatbed" {
			t.Errorf("summary = %q", it.Summary)
		}
		w.decide("mcp:flatbed", DecisionLater)
		if got := strings.Join(w.decisionKeys(), " "); got != "mcp:flatbed@fedora mcp:flatbed@windows" {
			t.Errorf("decision keys = %s", got)
		}
		// Left for later: still listed, flagged, not counted.
		if it := w.want("mcp:flatbed", "ask new"); !contains(it.Flags, FlagLater) {
			t.Errorf("flags after later = %v", it.Flags)
		}
		if sum := w.summary(); sum.Total != 0 || sum.Later != 1 {
			t.Errorf("summary = %+v", sum)
		}
		// Once the program is here, nothing is missing.
		writeFile(t, python, "")
		if _, ok := flag(w.want("mcp:flatbed", "ask new"), FlagNeeds); ok {
			t.Error("needs: flag although the path exists now")
		}
	}},
	{"list_nothing_new", func(t *testing.T, w *world) {
		w.settings("", obj{"deniedServers": arr{obj{"serverName": "a"}, obj{"serverName": "b"}, obj{"serverName": "c"}}})
		w.settings("fedora", obj{"deniedServers": arr{obj{"serverName": "b"}}})
		w.settings("windows", obj{"deniedServers": arr{obj{"serverName": "b"}}})
		it := w.want("setting:deniedServers", "hidden nothing_new")
		if strings.Join(it.Sources, ",") != "fedora,windows" || it.Why != "nothing new: its 1 entry is already among the 3 here" {
			t.Errorf("sources %v, sentence %q", it.Sources, it.Why)
		}
		if sum := w.summary(); sum.Total != 0 || sum.Hidden != 1 {
			t.Errorf("summary = %+v", sum)
		}
	}},
	{"list_addition", func(t *testing.T, w *world) {
		const id = "setting:deniedServers"
		w.settings("", obj{"deniedServers": arr{obj{"serverName": "a"}, obj{"serverName": "b"}}})
		w.settings("windows", obj{"deniedServers": arr{obj{"serverName": "a"}, obj{"serverName": "z"}}})
		it := w.want(id, "ask adds_entries")
		if !strings.Contains(it.Adds, `"z"`) || strings.Contains(it.Adds, `"a"`) || strings.Contains(it.Adds, `"b"`) {
			t.Errorf("adds = %s; want only the entry that is missing here", it.Adds)
		}
		if it.Why != "adds 1 entry to deniedServers; nothing here is removed" || it.Summary != it.Why {
			t.Errorf("sentence %q, summary %q", it.Why, it.Summary)
		}
		w.decide(id, DecisionDeclined)
		w.notListed(id)
		if d := mustLoadDecisions(t, w.env)[id+"@windows"]; len(d.Elems) != 1 {
			t.Errorf("decision = %+v; want the declined entry remembered", d)
		}

		// A new entry appears: only that one is offered.
		w.settings("windows", obj{"deniedServers": arr{obj{"serverName": "a"}, obj{"serverName": "z"}, obj{"serverName": "y"}}})
		it = w.want(id, "ask adds_entries")
		if !strings.Contains(it.Adds, `"y"`) || strings.Contains(it.Adds, `"z"`) {
			t.Errorf("adds after a decline = %s; want only y", it.Adds)
		}
		w.decide(id, DecisionDeclined)
		if d := mustLoadDecisions(t, w.env)[id+"@windows"]; len(d.Elems) != 2 {
			t.Errorf("decision = %+v; want both declined entries remembered", d)
		}

		// The same entries in another order are nothing new.
		w.settings("windows", obj{"deniedServers": arr{obj{"serverName": "y"}, obj{"serverName": "z"}, obj{"serverName": "a"}}})
		if it, ok := w.top()[id]; ok && it.Disposition != DispHidden {
			t.Errorf("a reordered list is asked again: %s", disp(it))
		}
		if sum := w.summary(); sum.Total != 0 {
			t.Errorf("summary = %+v", sum)
		}
		// The same declined entry offered by another host stays declined.
		w.settings("fedora", obj{"deniedServers": arr{obj{"serverName": "z"}}})
		if sum := w.summary(); sum.Total != 0 {
			t.Errorf("a declined entry came back from another host: %+v", sum)
		}
	}},
	{"modelSettings", func(t *testing.T, w *world) {
		w.settings("", obj{"modelSettings": obj{"big": obj{"effort": "high"}, "small": obj{"effort": "low"}}})
		w.settings("fedora", obj{"modelSettings": obj{"big": obj{"effort": "medium"}, "small": obj{"effort": "low"}}})
		w.settings("windows", obj{"modelSettings": obj{"big": obj{"effort": "max"}, "small": obj{"effort": "low"}}})
		it := w.want("setting:modelSettings", "hidden exists_here")
		if it.Source != "fedora" || len(it.Variants) != 1 || it.Variants[0].Host != "windows" {
			t.Errorf("sources %v, other versions %+v", it.Sources, it.Variants)
		}
		// A member that is missing here is offered, and only that member.
		w.settings("windows", obj{"modelSettings": obj{"big": obj{"effort": "max"}, "small": obj{"effort": "low"}, "tiny": obj{"effort": "low"}}})
		it = w.want("setting:modelSettings", "ask adds_entries")
		if it.Source != "windows" || !strings.Contains(it.Adds, `"tiny"`) || strings.Contains(it.Adds, `"big"`) {
			t.Errorf("source %s, adds %s", it.Source, it.Adds)
		}
		if len(it.Variants) != 1 || it.Variants[0].Host != "fedora" || it.Variants[0].Disposition != DispHidden {
			t.Errorf("other versions = %+v", it.Variants)
		}
	}},
	{"scalars_differ", func(t *testing.T, w *world) {
		w.settings("", obj{"effortLevel": "medium", "model": "opus", "skillOverrides": obj{"pack:web": "on"}})
		w.settings("fedora", obj{"effortLevel": "high"})
		w.settings("fedora-root", obj{"model": "sonnet"})
		w.settings("windows", obj{"effortLevel": "high", "model": "sonnet", "skillOverrides": obj{"pack:web": "off"}})
		if it := w.want("setting:effortLevel", "hidden exists_here"); strings.Join(it.Sources, ",") != "fedora,windows" || it.Why != "already here; this host keeps its own" {
			t.Errorf("effortLevel = %+v", it)
		}
		if it := w.want("setting:model", "hidden exists_here"); strings.Join(it.Sources, ",") != "fedora-root,windows" {
			t.Errorf("model sources = %v", it.Sources)
		}
		w.want("setting:skillOverrides.pack:web", "hidden exists_here")
		if sum := w.summary(); sum.Total != 0 || sum.Hidden != 3 {
			t.Errorf("summary = %+v", sum)
		}
	}},
	{"mcp_differs", func(t *testing.T, w *world) {
		w.mcp("", obj{"relay": obj{"command": "/usr/local/bin/relay"}, "seeker": obj{"command": "npx", "args": arr{"seeker"}}}, nil)
		w.mcp("fedora", obj{"relay": obj{"command": "/opt/relay/bin/relay"}}, nil)
		w.mcp("windows", obj{
			"relay":  obj{"command": `C:\Tools\relay.exe`},
			"seeker": obj{"command": "cmd", "args": arr{"/c", "npx", "seeker"}},
		}, nil)
		// What works here is never offered for replacement, whatever the
		// other version looks like.
		if it := w.want("mcp:relay", "hidden exists_here"); it.Source != "fedora" || len(it.Variants) != 1 || it.Variants[0].Reason != ReasonExistsHere {
			t.Errorf("relay = %+v", it)
		}
		w.want("mcp:seeker", "hidden exists_here")
		for _, it := range w.top() {
			if it.Reason == ReasonOtherOS || it.Reason == ReasonOtherOSOnly || it.Disposition != DispHidden {
				t.Errorf("%s: %s", it.ID, disp(it))
			}
		}
	}},
	{"disabled_plugins", func(t *testing.T, w *world) {
		w.settings("fedora", obj{"enabledPlugins": obj{"nectar@synced": false}})
		w.settings("windows", obj{"enabledPlugins": obj{"nectar@synced": false, "deck@synced": false}})
		w.mirror("windows", "plugins/installed_plugins.json", js(obj{"version": 2, "plugins": obj{"deck@synced": arr{obj{"scope": "user"}}}}))
		n := w.want("plugin:nectar@synced", "hidden nothing_to_merge")
		if strings.Join(n.Sources, ",") != "fedora,windows" || len(n.Parts) != 2 || n.Parts[0].ID != "setting:enabledPlugins.nectar@synced" {
			t.Errorf("nectar: sources %v, parts %+v", n.Sources, n.Parts)
		}
		// Switched off there is nothing to merge, installed there or not.
		d := w.want("plugin:deck@synced", "hidden nothing_to_merge")
		if strings.Join(partIDs(d), " ") != "setting:enabledPlugins.deck@synced" || d.Why != "switched off there and not installed here" {
			t.Errorf("deck = %+v", d)
		}
		w.notListed("setting:enabledPlugins.nectar@synced", "setting:enabledPlugins.deck@synced")
		if sum := w.summary(); sum.Total != 0 || sum.Hidden != 2 || sum.Info != 0 {
			t.Errorf("summary = %+v", sum)
		}
	}},
	{"plugin_differs", func(t *testing.T, w *world) {
		installed := js(obj{"version": 2, "plugins": obj{"poplar@poplar": arr{obj{"scope": "user"}}}})
		w.settings("", obj{"enabledPlugins": obj{"poplar@poplar": false}})
		w.local("plugins/installed_plugins.json", installed)
		w.settings("windows", obj{"enabledPlugins": obj{"poplar@poplar": true}})
		w.mirror("windows", "plugins/installed_plugins.json", installed)
		it := w.want("plugin:poplar@poplar", "hidden exists_here")
		if len(it.Parts) != 1 || it.Parts[0].ID != "setting:enabledPlugins.poplar@poplar" || !it.Parts[0].ExistsHere {
			t.Errorf("parts = %+v", it.Parts)
		}
		w.notListed("setting:enabledPlugins.poplar@poplar")
	}},
	{"host_settings", func(t *testing.T, w *world) {
		w.settings("", obj{"statusLine": obj{"type": "command", "command": "sh ~/.claude/statusline.sh"}})
		w.settings("fedora", obj{"statusLine": obj{"type": "command", "command": "sh ~/.claude/other.sh"}})
		w.settings("windows", obj{
			"permissions":              obj{"allow": arr{"PowerShell(Get-ChildItem:*)"}},
			"autoUpdatesChannel":       "latest",
			"skipAutoPermissionPrompt": true,
		})
		for _, key := range []string{"permissions", "autoUpdatesChannel", "skipAutoPermissionPrompt", "statusLine"} {
			if it := w.want("setting:"+key, "hidden host_setting"); it.Why != "kept per host" {
				t.Errorf("%s: %q", key, it.Why)
			}
		}
		if sum := w.summary(); sum.Hidden != 4 || HiddenGroup(ReasonHostSetting) != HiddenOSSpecific {
			t.Errorf("summary = %+v", sum)
		}
	}},
	{"project_plugins", func(t *testing.T, w *world) {
		w.mirror("windows", "plugins/installed_plugins.json", js(obj{"version": 2, "plugins": obj{
			"slate@official":  arr{obj{"scope": "local", "projectPath": `C:\Users\wu\dev`}},
			"cobalt@official": arr{obj{"scope": "project", "projectPath": `C:\Users\wu\dev`}},
			"real@official":   arr{obj{"scope": "user"}},
		}}))
		for _, id := range []string{"plugin:slate@official", "plugin:cobalt@official"} {
			if it := w.want(id, "hidden project_only"); it.Why != "belongs to a project folder that is not on this host" {
				t.Errorf("%s: %q", id, it.Why)
			}
		}
		w.want("plugin:real@official", "ask new")
	}},
	{"project_mcp", func(t *testing.T, w *world) {
		here := filepath.ToSlash(t.TempDir())
		w.mcp("windows", obj{}, obj{
			"C:/Users/wu/dev/drawer": obj{"mosaic": obj{"command": "npx", "args": arr{"mosaic"}}, "atelier": obj{"type": "sse", "url": "http://localhost:1/sse"}},
			here:                     obj{"shared": obj{"type": "sse", "url": "http://localhost:2/sse"}},
		})
		w.want("mcp:C--Users-wu-dev-drawer/mosaic", "hidden project_only")
		w.want("mcp:C--Users-wu-dev-drawer/atelier", "hidden project_only")
		// The project folder is on this host: the server can work here.
		if it := w.want("mcp:"+core.Slug(here)+"/shared", "ask new"); !strings.HasPrefix(it.Summary, "new MCP server shared for the project ") {
			t.Errorf("summary = %q", it.Summary)
		}
	}},
	{"hook_script_ps1", func(t *testing.T, w *world) {
		w.mirror("windows", "hooks/stop-engine.ps1", "Stop-Process engine\n")
		w.mirror("fedora", "hooks/notify.sh", "#!/bin/sh\nnotify-send done\n")
		// A host that never wrote its host.json: its OS is unknown.
		w.mirror("mystery", "hooks/other.ps1", "Write-Host 1\n")
		if it := w.want("hook_script:stop-engine.ps1", "hidden other_os"); it.Why != "made for Windows: runs Windows programs or paths" {
			t.Errorf("sentence = %q", it.Why)
		}
		// Unknown is never hidden.
		if it := w.want("hook_script:other.ps1", "info other_os"); it.Why != "made for Windows: runs Windows programs or paths (source OS unknown)" {
			t.Errorf("sentence = %q", it.Why)
		}
		w.want("hook_script:notify.sh", "ask new")
	}},
	{"hook_script_bundle", func(t *testing.T, w *world) {
		w.mirror("windows", "hooks/start-engine.ps1", "Start-Process engine\n")
		cmd := `powershell -NoProfile -File "C:\Users\wu\.claude\hooks\start-engine.ps1"`
		w.settings("windows", obj{"hooks": obj{"PreToolUse": arr{hook("mcp__search__.*", cmd, 30), hook("mcp__crate__.*", cmd, 30)}}})
		it := w.want("hook_script:start-engine.ps1", "hidden other_os")
		if len(it.Parts) != 2 || !strings.HasPrefix(it.Parts[0].ID, "setting:hooks.PreToolUse.") || it.Parts[0].Title != `hook PreToolUse "mcp__search__.*"` {
			t.Errorf("parts = %+v", it.Parts)
		}
		if top := w.top(); len(top) != 1 {
			t.Errorf("listed: %v; want one hidden item with its 2 hooks", ids(w.diff(Filter{})))
		}
	}},
	{"hooks_after_install", func(t *testing.T, w *world) {
		local := "python3 " + w.home + "/.claude/skills/gauge/scripts/hook.py pre"
		w.skill("", "gauge", "Measures.", map[string]string{"scripts/hook.py": "print(1)\n"})
		w.skill("windows", "gauge", "Measures.", map[string]string{"scripts/hook.py": "print(1)\n"})
		w.skill("fedora", "gauge", "Measures.", map[string]string{"scripts/hook.py": "print(1)\n"})
		w.settings("", obj{"hooks": obj{"PreToolUse": arr{hook("*", local, 10)}}})
		w.settings("windows", obj{"hooks": obj{
			"PreToolUse":  arr{hook("*", `python "C:\Users\wu\.claude\skills\gauge\scripts\hook.py" pre`, 10)},
			"PostToolUse": arr{hook("Agent", `python "C:\Users\wu\.claude\skills\gauge\scripts\hook.py" post`, 10)},
		}})
		// fedora has the same hook with another time limit.
		w.settings("fedora", obj{"hooks": obj{"PreToolUse": arr{hook("*", local, 60)}}})
		other, same := 0, 0
		for _, it := range w.top() {
			switch disp(it) {
			case "hidden other_os":
				other++
				if it.Source != "windows" {
					t.Errorf("%s from %s", it.ID, it.Source)
				}
			case "hidden same_hook_here":
				same++
				if it.Source != "fedora" || it.Why != "the same hook is already set here" {
					t.Errorf("%s from %s: %q", it.ID, it.Source, it.Why)
				}
			default:
				t.Errorf("%s: %s", it.ID, disp(it))
			}
		}
		if other != 2 || same != 1 {
			t.Errorf("%d made for Windows, %d the same hook; want 2 and 1", other, same)
		}
	}},
	{"newer_there", func(t *testing.T, w *world) {
		w.skill("", "garden", "Garden plans, the shell edition.", map[string]string{".garden_version": "1.4.102\n"})
		w.skill("windows", "garden", "Garden plans, the PowerShell edition.", map[string]string{".garden_version": "1.4.113\n"})
		it := w.want("skill:garden", "info newer_there")
		if it.Why != "newer version on windows (1.4.113, here 1.4.102); update it with its own installer, do not copy files" {
			t.Errorf("sentence = %q", it.Why)
		}
		if sum := w.summary(); sum.Total != 0 || sum.Info != 1 {
			t.Errorf("summary = %+v", sum)
		}
		// This host moves ahead.
		w.skill("", "garden", "Garden plans, the shell edition, improved.", map[string]string{".garden_version": "1.4.131\n"})
		if it := w.want("skill:garden", "hidden newer_here"); it.Why != "this host has the newer version (1.4.131, there 1.4.113)" {
			t.Errorf("sentence = %q", it.Why)
		}
		// Versions of different kinds are not compared.
		w.local("skills/plain/SKILL.md", "---\nname: plain\nversion: 1.0\n---\nbody\n")
		w.skill("windows", "plain", "other body", map[string]string{"VERSION": "2.0\n"})
		w.want("skill:plain", "hidden exists_here")
	}},
	{"other_os_only", func(t *testing.T, w *world) {
		w.skill("windows", "dither", strings.Join(winLines[:4], "\n"), nil)
		w.skill("windows", "mixed", strings.Join(winLines[:4], "\n")+"\n"+unixLines[1], nil)
		w.skill("fedora", "same-os", strings.Join(winLines[:4], "\n"), nil)
		if it := w.want("skill:dither", "info other_os_only"); it.Why != "made for Windows only" {
			t.Errorf("sentence = %q", it.Why)
		}
		// One marker of this OS, and it may work here: asked.
		w.want("skill:mixed", "ask new")
		// A host with this OS is never "another OS".
		w.want("skill:same-os", "ask new")
	}},
	{"skill_with_agents", func(t *testing.T, w *world) {
		w.skill("windows", "wintidy", strings.Join(winLines, "\n"), map[string]string{"agents/a.md": "judge\n", "agents/b.md": "web\n", "commands/go.md": "go\n"})
		w.mirror("windows", "agents/a.md", "judge\n")
		w.mirror("windows", "agents/b.md", "web\n")
		w.mirror("windows", "agents/free.md", "an agent of its own\n")
		w.mirror("windows", "commands/go.md", "go\n")
		it := w.want("skill:wintidy", "info other_os_only")
		if strings.Join(partIDs(it), " ") != "agent:a.md agent:b.md command:go.md" {
			t.Errorf("parts = %v", partIDs(it))
		}
		w.notListed("agent:a.md", "agent:b.md", "command:go.md")
		w.want("agent:free.md", "ask new")
		if sum := w.summary(); sum.Info != 1 || sum.Total != 1 {
			t.Errorf("summary = %+v", sum)
		}
	}},
	{"needs_folder", func(t *testing.T, w *world) {
		w.skill("windows", "regatta", "Reads the journal in C:\\Users\\wu\\proj\\x and writes to ~/out.", nil)
		w.skill("windows", "template", "Copy it to C:\\Users\\<you>\\x\\ or to C:\\Users\\username\\x\\ first; ~/x/ works too.", nil)
		w.skill("windows", "downloads", "Unpack C:\\Users\\wu\\Downloads\\x\\ and run it from ~/x/.", nil)
		it := w.want("skill:regatta", "info needs_missing_folder")
		if it.Why != "needs ~/proj, which is not on this host" {
			t.Errorf("sentence = %q", it.Why)
		}
		// Placeholder users, "~/" and the folders every home has say nothing.
		w.want("skill:template", "ask new")
		w.want("skill:downloads", "ask new")
		// The folder is here now.
		if err := os.MkdirAll(filepath.Join(w.home, "proj"), 0o755); err != nil {
			t.Fatal(err)
		}
		w.want("skill:regatta", "ask new")
	}},
	{"provided_by_plugin", func(t *testing.T, w *world) {
		w.local("plugins/synced/a/b/skills/tundra/SKILL.md", "---\nname: tundra\n---\nfrom a plugin\n")
		w.local("plugins/cache/market/pack/1.0.0/skills/charts/SKILL.md", "---\nname: charts\n---\nfrom a plugin\n")
		w.skill("windows", "tundra", "Grows moss.", nil)
		w.skill("windows", "charts", "Draws charts.", nil)
		w.skill("windows", "fresh", "Something new.", nil)
		for _, id := range []string{"skill:tundra", "skill:charts"} {
			if it := w.want(id, "info provided_by_plugin"); it.Why != "a plugin here already provides a skill of this name" {
				t.Errorf("%s: %q", id, it.Why)
			}
		}
		w.want("skill:fresh", "ask new")
	}},
	{"other_os_mcp", func(t *testing.T, w *world) {
		w.mcp("windows", obj{
			"winpanel": obj{"command": "uvx", "args": arr{"--directory", `C:\Users\wu\tools\winpanel`, "run"}},
			"launcher": obj{"command": "pwsh", "args": arr{"-File", "start.ps1"}},
			"portable": obj{"command": "npx", "args": arr{"-y", "server"}},
		}, nil)
		w.settings("windows", obj{"env": obj{"TOOL_HOME": `D:\tools`}})
		for _, id := range []string{"mcp:winpanel", "mcp:launcher", "setting:env.TOOL_HOME"} {
			if it := w.want(id, "info other_os_only"); it.Why != "made for Windows only" {
				t.Errorf("%s: %q", id, it.Why)
			}
		}
		w.want("mcp:portable", "ask new")
	}},
	{"primary_is_the_version_for_this_os", func(t *testing.T, w *world) {
		// A Windows host whose name sorts first and a Linux host whose name
		// sorts last.
		w.hostInfo("alpha", "windows", "wu", `C:\Users\wu`)
		w.hostInfo("zeta", "linux", "zu", "/home/zu")
		w.mcp("alpha", obj{"tool": obj{"command": "npx", "args": arr{"tool", "--other"}}}, nil)
		w.mcp("zeta", obj{"tool": obj{"command": "npx", "args": arr{"tool"}}}, nil)
		it := w.want("mcp:tool", "ask new")
		if it.Source != "zeta" || len(it.Variants) != 1 || it.Variants[0].Host != "alpha" || it.Variants[0].Disposition != DispAsk {
			t.Errorf("source %s, other versions %+v; want the Linux host to speak for the item", it.Source, it.Variants)
		}
		if len(it.Records) != 2 {
			t.Errorf("records = %+v", it.Records)
		}
		// A real choice speaks before information, whatever the host.
		w.skill("alpha", "lab", "Portable.", nil)
		w.skill("zeta", "lab", "Works on the data in /home/zu/lab/x.", nil)
		it = w.want("skill:lab", "ask new")
		if it.Source != "alpha" || len(it.Variants) != 1 || it.Variants[0].Reason != ReasonNeedsMissingFolder {
			t.Errorf("source %s, other versions %+v", it.Source, it.Variants)
		}
		if sum := w.summary(); sum.Total != 2 || sum.Info != 0 || strings.Join(sum.Hosts, ",") != "alpha,zeta" {
			t.Errorf("summary = %+v", sum)
		}
	}},
	{"changed_here", func(t *testing.T, w *world) {
		w.settleEqual()
		w.local("CLAUDE.md", "# Shared\nThe same text, improved here.\n")
		w.skill("", "tool", "The same tool, improved here.", nil)
		w.settings("", obj{"theme": "light"})
		for _, id := range []string{"claude_md:shared", "skill:tool", "setting:theme"} {
			if it := w.want(id, "hidden changed_here"); it.Why != "only this host changed it since both were the same" {
				t.Errorf("%s: %q", id, it.Why)
			}
		}
		if sum := w.summary(); sum.Total != 0 || sum.Hidden != 3 {
			t.Errorf("summary = %+v", sum)
		}
	}},
	{"removed_here", func(t *testing.T, w *world) {
		w.settleEqual()
		w.local("CLAUDE.md", "# Another\nOnly this is left.\n")
		if err := os.RemoveAll(filepath.Join(w.claude, "skills", "tool")); err != nil {
			t.Fatal(err)
		}
		w.settings("", obj{})
		for _, id := range []string{"claude_md:shared", "skill:tool", "setting:theme"} {
			if it := w.want(id, "hidden changed_here"); it.Status != StatusMissingHere {
				t.Errorf("%s: status %s", id, it.Status)
			}
		}
	}},
	{"only_they_changed", func(t *testing.T, w *world) {
		w.settleEqual()
		w.mirror("windows", "CLAUDE.md", "# Shared\nThe same text, improved there.\n")
		w.skill("windows", "tool", "The same tool, improved there.", nil)
		w.settings("windows", obj{"theme": "light"})
		sec := w.want("claude_md:shared", "ask text_differs")
		if !contains(sec.Flags, FlagUpdatedThere) || sec.Summary != `section "Shared" differs from the one here` {
			t.Errorf("section: flags %v, summary %q", sec.Flags, sec.Summary)
		}
		for _, id := range []string{"skill:tool", "setting:theme"} {
			if it := w.want(id, "info changed_there"); it.Why != "changed on windows since both were the same; this host keeps its own" {
				t.Errorf("%s: %q", id, it.Why)
			}
		}
	}},
	{"both_changed", func(t *testing.T, w *world) {
		w.settleEqual()
		w.local("CLAUDE.md", "# Shared\nThe same text, improved here.\n")
		w.skill("", "tool", "The same tool, improved here.", nil)
		w.settings("", obj{"theme": "light"})
		w.mirror("windows", "CLAUDE.md", "# Shared\nThe same text, changed there too.\n")
		w.skill("windows", "tool", "The same tool, changed there too.", nil)
		w.settings("windows", obj{"theme": "solarized"})
		if sec := w.want("claude_md:shared", "ask text_differs"); contains(sec.Flags, FlagUpdatedThere) {
			t.Errorf("flags = %v", sec.Flags)
		}
		w.want("skill:tool", "hidden exists_here")
		w.want("setting:theme", "hidden exists_here")
	}},
	{"no_baseline", func(t *testing.T, w *world) {
		w.local("CLAUDE.md", "# Shared\nThis host's text.\n")
		w.skill("", "tool", "This host's tool.", nil)
		w.settings("", obj{"theme": "light"})
		w.mirror("windows", "CLAUDE.md", "# Shared\nTheir text.\n")
		w.skill("windows", "tool", "Their tool.", nil)
		w.settings("windows", obj{"theme": "dark"})
		if sec := w.want("claude_md:shared", "ask text_differs"); len(sec.Flags) != 0 {
			t.Errorf("flags = %v", sec.Flags)
		}
		w.want("skill:tool", "hidden exists_here")
		w.want("setting:theme", "hidden exists_here")
		// A lost baseline only ever moves an item towards being asked. The
		// file alone is not the baseline: its copy holds the same pairs.
		w.settleEqual()
		w.local("CLAUDE.md", "# Shared\nChanged here.\n")
		w.want("claude_md:shared", "hidden changed_here")
		if err := os.Remove(baselinePath(w.env)); err != nil {
			t.Fatal(err)
		}
		w.want("claude_md:shared", "hidden changed_here")
		for _, p := range []string{baselinePath(w.env), baselinePath(w.env) + ".bak"} {
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
		}
		w.want("claude_md:shared", "ask text_differs")
	}},
	{"adapted_there", func(t *testing.T, w *world) {
		w.local("CLAUDE.md", "# Test on a copy\nUse a second folder.\n")
		w.mirror("windows", "CLAUDE.md", "# Test on a copy\nUse a sandbox.\n")
		w.want("claude_md:test-on-a-copy", "ask text_differs")
		// windows merged this host's section and adapted it; its decision is
		// mirrored with the hash of this host's section.
		mine, _ := claudeMDEntries(side{env: w.env, dir: w.claude})
		writeFile(t, filepath.Join(w.share, "hosts", "windows", "state", "decisions.json"),
			`{"claude_md:test-on-a-copy@debian": {"decision": "merged", "hash": "`+mine[0].hash+`", "at": "2026-12-18T10:00:00Z", "note": "adapted"}}`)
		if it := w.want("claude_md:test-on-a-copy", "hidden adapted_there"); it.Why != "windows took this host's version and adapted it" {
			t.Errorf("sentence = %q", it.Why)
		}
		// This host edits its own: still nothing to review.
		w.local("CLAUDE.md", "# Test on a copy\nUse a second folder, always.\n")
		w.want("claude_md:test-on-a-copy", "hidden changed_here")
		// windows edits its version: that is a choice again.
		w.mirror("windows", "CLAUDE.md", "# Test on a copy\nUse a sandbox or a spare disk.\n")
		w.want("claude_md:test-on-a-copy", "ask text_differs")
	}},
	{"decided_by_content", func(t *testing.T, w *world) {
		w.settings("windows", obj{"enableWorkflows": true})
		w.want("setting:enableWorkflows", "ask new")
		if err := Decide(w.env, "setting:enableWorkflows", "windows", DecisionDeclined, ""); err != nil {
			t.Fatal(err)
		}
		// The same value shows up on fedora: it was decided already.
		w.settings("fedora", obj{"enableWorkflows": true})
		w.notListed("setting:enableWorkflows")
		if sum := w.summary(); sum.Total != 0 || sum.Info != 0 || sum.Hidden != 0 {
			t.Errorf("summary = %+v", sum)
		}
		all := w.diff(Filter{IncludeDecided: true})
		if len(all) != 1 || !all[0].Decided || strings.Join(all[0].Sources, ",") != "fedora,windows" || all[0].Decision == nil || all[0].Decision.Decision != DecisionDeclined {
			t.Errorf("with decided ones: %+v", all)
		}
		if got := w.decisionKeys(); len(got) != 1 {
			t.Errorf("decision keys = %v", got)
		}
		// Other content from fedora is a new question.
		w.settings("fedora", obj{"enableWorkflows": false})
		if it := w.want("setting:enableWorkflows", "ask new"); it.Source != "fedora" || len(it.Sources) != 1 || len(it.Variants) != 0 {
			t.Errorf("new content = %+v", it)
		}
	}},
	{"declined_then_changed", func(t *testing.T, w *world) {
		w.skill("windows", "tool", "A tool that works anywhere.", nil)
		w.skill("windows", "winonly", strings.Join(winLines[:4], "\n"), nil)
		w.skill("windows", "seen", strings.Join(winLines[:4], "\n"), nil)
		w.mirror("windows", "CLAUDE.md", "# Rule\nFirst wording.\n")
		w.want("skill:tool", "ask new")
		w.want("skill:winonly", "info other_os_only")
		w.decide("skill:tool", DecisionDeclined)
		w.decide("skill:winonly", DecisionDeclined)
		w.decide("claude_md:rule", DecisionDeclined)
		// An information item that was only noted as seen.
		if err := Decide(w.env, "skill:seen", "", DecisionDeclined, NoteInfoOnly); err != nil {
			t.Fatal(err)
		}
		if left := w.top(); len(left) != 0 {
			t.Fatalf("listed after the decisions: %v", ids(w.diff(Filter{})))
		}

		w.skill("windows", "tool", "A tool that works anywhere, second edition.", nil)
		w.skill("windows", "winonly", strings.Join(winLines[:5], "\n"), nil)
		w.skill("windows", "seen", strings.Join(winLines[:5], "\n"), nil)
		w.mirror("windows", "CLAUDE.md", "# Rule\nSecond wording.\n")
		// Not text: one line of information, not a new question.
		if it := w.want("skill:tool", "info declined_changed"); it.Why != "declined on 2026-12-19; changed on windows since" || it.Status != StatusChangedSinceDecision {
			t.Errorf("declined skill = %q, %s", it.Why, it.Status)
		}
		// What was only information stays out of sight.
		if it := w.want("skill:winonly", "hidden declined_before"); it.Why != "declined before; still not for this host" {
			t.Errorf("sentence = %q", it.Why)
		}
		// What was only noted as seen is mentioned again when it changes.
		w.want("skill:seen", "info other_os_only")
		// Text is asked again, with the earlier decision.
		if it := w.want("claude_md:rule", "ask text_new"); it.Decision == nil || it.Decision.Decision != DecisionDeclined || it.Status != StatusChangedSinceDecision {
			t.Errorf("declined section = %+v", it)
		}
		if sum := w.summary(); sum.Total != 1 || sum.Info != 2 || sum.Hidden != 1 {
			t.Errorf("summary = %+v", sum)
		}
	}},
	{"marketplace", func(t *testing.T, w *world) {
		w.mirror("windows", "plugins/known_marketplaces.json", js(obj{
			"mkt":    obj{"source": obj{"source": "github", "repo": "example/mkt"}},
			"lonely": obj{"source": obj{"source": "github", "repo": "example/lonely"}},
		}))
		w.mirror("windows", "plugins/installed_plugins.json", js(obj{"version": 2, "plugins": obj{"alpha@mkt": arr{obj{"scope": "user"}}}}))
		p := w.want("plugin:alpha@mkt", "ask new")
		if strings.Join(partIDs(p), " ") != "marketplace:mkt" {
			t.Errorf("parts = %v", partIDs(p))
		}
		w.notListed("marketplace:mkt")
		if m := w.want("marketplace:lonely", "info marketplace_alone"); m.Why != "known on windows; no plugin from it is offered" {
			t.Errorf("sentence = %q", m.Why)
		}
		// A marketplace that is here in another form is not offered.
		w.local("plugins/known_marketplaces.json", js(obj{"lonely": obj{"source": obj{"source": "github", "repo": "example/lonely-fork"}}}))
		w.want("marketplace:lonely", "hidden exists_here")
	}},
	{"banned", func(t *testing.T, w *world) {
		w.skill("windows", "suspect-x", "Helps.", nil)
		w.settings("windows", obj{"enabledPlugins": obj{"suspect@suspect-marketplace": true}})
		w.mirror("windows", "plugins/installed_plugins.json", js(obj{"version": 2, "plugins": obj{"suspect@suspect-marketplace": arr{obj{"scope": "user"}}}}))
		for _, id := range []string{"skill:suspect-x", "plugin:suspect@suspect-marketplace"} {
			if it := w.want(id, "info banned"); it.Why != "blocked in exchange.json: do not install it; remove it on windows" {
				t.Errorf("%s: %q", id, it.Why)
			}
		}
		if sum := w.summary(); sum.Total != 0 || sum.Info != 2 {
			t.Errorf("a blocked item is asked: %+v", sum)
		}
	}},
	{"memory_tiers", memoryTiers},
}

// settleEqual builds a world in which a CLAUDE.md section, a skill and a
// setting are the same here and on windows, and runs the comparison once so
// that the baseline knows it.
func (w *world) settleEqual() {
	w.t.Helper()
	for _, host := range []string{"", "windows"} {
		md := "# Shared\nThe same text.\n"
		if host == "" {
			w.local("CLAUDE.md", md)
		} else {
			w.mirror(host, "CLAUDE.md", md)
		}
		w.skill(host, "tool", "The same tool.", nil)
		w.settings(host, obj{"theme": "dark"})
	}
	if p := w.pass(); len(p.nodes) != 0 {
		w.t.Fatalf("the two hosts are not equal: %d items", len(p.nodes))
	}
	for _, id := range []string{"claude_md:shared", "skill:tool", "setting:theme"} {
		if _, ok := loadBaseline(w.env).get(id + "@windows"); !ok {
			w.t.Fatalf("%s was not settled", id)
		}
	}
}

func TestTriageRules(t *testing.T) {
	for _, tc := range triageCases {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			tc.run(t, w)
			w.invariants()
		})
	}
}

// note writes a memory note of host in one of its project folders.
func (w *world) note(host, project, name, typ, body string) {
	fm := "---\nname: " + name + "\ndescription: About " + name + "\n"
	if typ != "" {
		fm += "metadata:\n  type: " + typ + "\n"
	}
	w.mirror(host, "projects/"+project+"/memory/"+name+".md", fm+"---\n"+body+"\n")
}

func memoryTiers(t *testing.T, w *world) {
	winHome := core.Slug(`C:\Users\wu`)
	homeHere := core.Slug(w.home)
	bank := func(name, body string) {
		writeFile(t, filepath.Join(w.share, "memory", name+".md"), "---\nname: "+name+"\ndescription: In the bank\n---\n"+body+"\n")
	}
	bank("tone-rule", "Be direct.")
	bank("same-rule", "Exactly this.")

	w.note("windows", winHome, "pref", "feedback", "Prefers short answers.")
	w.note("fedora", homeHere, "pref-copy", "feedback", "Prefers short answers.") // the same text on another host
	w.note("windows", winHome, "locker", "project", "The locker has two shelves.")
	w.note("windows", winHome+"-dev", "build", "project", "The build needs 8 GB.")
	w.note("windows", winHome+"-dev", "habit", "feedback", "Wants tests first.")
	w.note("windows", winHome+"-dev", "untyped", "", "A note without a type.")
	w.note("mystery", "D--work", "fact", "project", "A fact of a host without host.json.")
	w.note("windows", winHome, "Tone_Rule", "feedback", "Be direct and brief.")
	w.note("windows", winHome, "same_rule", "feedback", "Exactly this.")

	if list := w.diff(Filter{}); len(list) != 0 {
		t.Errorf("memory notes listed without being asked for: %v", ids(list))
	}
	list := w.diff(Filter{Kinds: []string{KindMemory}})
	got := map[string]Item{}
	for _, it := range list {
		got[it.ID] = it
		if it.Disposition == DispAsk || it.Reason == "" || it.Why == "" {
			t.Errorf("%s: %s, sentence %q; a memory note is never a question", it.ID, disp(it), it.Why)
		}
	}
	want := map[string]struct{ disp, tier string }{
		"memory:" + homeHere + "/pref-copy":  {"info memory_note", TierLikely},
		"memory:" + winHome + "/locker":      {"info memory_note", TierOther},  // a project note of the home folder is not one project's
		"memory:" + winHome + "-dev/build":   {"hidden one_project", ""},       // known type, known home, another folder
		"memory:" + winHome + "-dev/habit":   {"info memory_note", TierOther},  // the user's feedback is never hidden
		"memory:" + winHome + "-dev/untyped": {"info memory_note", TierOther},  // no type: listed
		"memory:D--work/fact":                {"info memory_note", TierOther},  // home unknown: listed
		"memory:" + winHome + "/Tone_Rule":   {"info memory_note", TierInBank}, // the bank has this name with another text
	}
	for id, exp := range want {
		if it, ok := got[id]; !ok || disp(it) != exp.disp || it.Tier != exp.tier {
			t.Errorf("%s: %s tier %q (listed %v); want %s tier %q", id, disp(it), it.Tier, ok, exp.disp, exp.tier)
		}
	}
	if len(got) != len(want) {
		t.Errorf("items = %v", ids(list))
	}
	// The same text from two hosts is one line.
	if it := got["memory:"+homeHere+"/pref-copy"]; strings.Join(it.Sources, ",") != "fedora,windows" || len(it.Records) != 2 {
		t.Errorf("duplicate: sources %v, records %+v", it.Sources, it.Records)
	}
	// The list shows the type each note names.
	for id, typ := range map[string]string{
		"memory:" + homeHere + "/pref-copy": "feedback", "memory:" + winHome + "/locker": "project",
		"memory:" + winHome + "-dev/build": "project", "memory:" + winHome + "-dev/untyped": "",
	} {
		if got[id].MemType != typ {
			t.Errorf("%s: type %q, want %q", id, got[id].MemType, typ)
		}
	}
	// Likely ones first, hidden ones last.
	if list[0].Tier != TierLikely || list[len(list)-1].Disposition != DispHidden {
		t.Errorf("order = %v", ids(list))
	}
	if HiddenGroup(ReasonOneProject) != HiddenOneProject {
		t.Errorf("hidden group = %q", HiddenGroup(ReasonOneProject))
	}

	n, keys, err := PendingMemories(w.env)
	if err != nil || n != 6 || len(keys) != 6 {
		t.Errorf("memory notes to sort = %d, keys %v, %v; want 6 (the hidden one is not counted)", n, keys, err)
	}
	// The note is found under either name, and one decision records both.
	if it, err := Find(w.env, "memory:"+winHome+"/pref", ""); err != nil || it.ID != "memory:"+homeHere+"/pref-copy" {
		t.Errorf("Find by the other name = %s, %v", it.ID, err)
	}
	w.decide("memory:"+winHome+"/pref", DecisionMerged)
	if got := w.decisionKeys(); len(got) != 2 {
		t.Errorf("decision keys = %v", got)
	}
	if n, _, _ := PendingMemories(w.env); n != 5 {
		t.Errorf("after the decision: %d to sort, want 5", n)
	}
	// The same text under another name on a third host was decided already.
	w.note("fedora-root", homeHere, "short-answers", "feedback", "Prefers short answers.")
	if n, _, _ := PendingMemories(w.env); n != 5 {
		t.Errorf("a decided text came back under another name: %d to sort", n)
	}
	// Left for later: listed, not counted.
	w.decide("memory:"+winHome+"/locker", DecisionLater)
	if n, _, _ := PendingMemories(w.env); n != 4 {
		t.Errorf("after later: %d to sort, want 4", n)
	}
}

// The rules never read the real OS or file system directly: the same code
// sorts for a Windows host when the test says this host is one.
func TestTriagePlayingWindows(t *testing.T) {
	w := newWorld(t)
	w.env.Host, w.env.OS, w.env.Home = "windows", "windows", `C:\Users\wu`
	probe := &fakeProber{dirs: set(`C:\Users\wu\lab`)}
	old := probeFor
	probeFor = func(*core.Env) prober { return probe }
	t.Cleanup(func() { probeFor = old })
	w.hostInfo("debian", "linux", "u", "/home/u")

	w.mirror("debian", "hooks/notify.sh", "#!/bin/sh\nexec /usr/bin/notify-send done\n")
	w.settings("debian", obj{"hooks": obj{"Stop": arr{hook("", "/home/u/.claude/hooks/notify.sh", 5)}}})
	w.skill("debian", "units", "Manage services: "+strings.Join(unixLines[:4], " "), nil)
	w.skill("debian", "lab", "Works in /home/u/lab/data and in C:\\Temp.", nil)
	w.skill("debian", "bench", "Works in /home/u/bench/data and in C:\\Temp.", nil)
	w.mcp("debian", obj{"local": obj{"command": "/opt/tool/bin/server"}}, nil)

	script := w.want("hook_script:notify.sh", "hidden other_os")
	if script.Why != "made for Linux: runs Linux programs or paths" || len(script.Parts) != 1 {
		t.Errorf("hook script = %q, parts %+v", script.Why, script.Parts)
	}
	if it := w.want("skill:units", "info other_os_only"); it.Why != "made for Linux only" {
		t.Errorf("sentence = %q", it.Why)
	}
	w.want("mcp:local", "info other_os_only")
	// ~/lab exists on this Windows host, ~/bench does not.
	w.want("skill:lab", "ask new")
	if it := w.want("skill:bench", "info needs_missing_folder"); it.Why != "needs ~/bench, which is not on this host" {
		t.Errorf("sentence = %q", it.Why)
	}
	asked := false
	for _, c := range probe.calls {
		asked = asked || c == `dir C:\Users\wu\bench`
	}
	if !asked {
		t.Errorf("the prober was not asked in this host's form: %v", probe.calls)
	}
	w.invariants()
}

func TestKindNounAndGroups(t *testing.T) {
	for _, tc := range []struct {
		kind string
		n    int
		want string
	}{
		{KindClaudeMD, 1, "CLAUDE.md rule"}, {KindClaudeMD, 11, "CLAUDE.md rules"}, {KindSetting, 14, "settings"},
		{KindMCP, 1, "MCP server"}, {KindMCP, 0, "MCP servers"}, {KindHookScript, 2, "hook scripts"},
		{KindMemory, 30, "memory notes"}, {"unknown", 2, "unknown"},
	} {
		if got := KindNoun(tc.kind, tc.n); got != tc.want {
			t.Errorf("KindNoun(%s, %d) = %q, want %q", tc.kind, tc.n, got, tc.want)
		}
	}
	for _, k := range AllKinds() {
		if _, ok := kindNouns[k]; !ok {
			t.Errorf("no noun for kind %s", k)
		}
	}
	for reason, want := range map[string]string{
		ReasonExistsHere: HiddenWorksHere, ReasonNewerHere: HiddenWorksHere, ReasonChangedHere: HiddenWorksHere,
		ReasonAdaptedThere: HiddenWorksHere, ReasonSameHookHere: HiddenWorksHere,
		ReasonHostSetting: HiddenOSSpecific, ReasonOtherOS: HiddenOSSpecific, ReasonProjectOnly: HiddenOSSpecific,
		ReasonNothingToMerge: HiddenNothing, ReasonNothingNew: HiddenNothing, ReasonMadeByTool: HiddenNothing, ReasonDeclinedBefore: HiddenNothing,
	} {
		if got := HiddenGroup(reason); got != want {
			t.Errorf("HiddenGroup(%s) = %q, want %q", reason, got, want)
		}
	}
	if got := strings.Join(HiddenGroups(), " | "); got != HiddenWorksHere+" | "+HiddenOSSpecific+" | "+HiddenNothing {
		t.Errorf("groups = %s", got)
	}
}

// TestSortingTotals builds a made-up world in which three other hosts differ
// from this one in every way the rules know, and checks what the user would
// be asked, what is left out, and that every difference is counted once.
func TestSortingTotals(t *testing.T) {
	w := newWorld(t)
	home := w.home
	localMD := "# Local rule\nKeep it local.\n\n# scale\nBefore mixing, pouring or baking any dough, batter, filling or glaze, weigh every part with the kitchen scale and write down the weight.\n"
	statusLine := obj{"type": "command", "command": "python3 " + home + "/.claude/statusline.py"}
	installed := func(ids ...string) string {
		plugins := obj{}
		for _, id := range ids {
			if scope, name, ok := strings.Cut(id, ":"); ok {
				plugins[name] = arr{obj{"scope": scope, "projectPath": `C:\Users\wu\Work\app`}}
			} else {
				plugins[id] = arr{obj{"scope": "user"}}
			}
		}
		return js(obj{"version": 2, "plugins": plugins})
	}
	denied := func(names ...string) arr {
		var out arr
		for _, n := range names {
			out = append(out, obj{"serverName": n})
		}
		return out
	}

	// This host.
	w.local("CLAUDE.md", localMD)
	w.settings("", obj{
		"model": "opus", "effortLevel": "medium",
		"modelSettings":  obj{"big": obj{"effort": "high"}, "small": obj{"effort": "low"}},
		"deniedServers":  denied("a", "b", "c", "d", "e"),
		"skillOverrides": obj{"pack:web": "on"},
		"enabledPlugins": obj{"poplar@poplar": false},
		"statusLine":     statusLine,
	})
	w.local("plugins/installed_plugins.json", installed("poplar@poplar"))
	w.skill("", "garden", "Garden plans, the shell edition.", map[string]string{".garden_version": "1.4.102\n"})
	w.mcp("", obj{
		"crate": obj{"command": "uvx", "args": arr{"crate"}}, "relay": obj{"command": "/usr/local/bin/relay"},
		"plaza": obj{"command": "npx", "args": arr{"plaza"}}, "parcel": obj{"command": "npx", "args": arr{"parcel"}},
		"seeker": obj{"command": "npx", "args": arr{"seeker"}},
	}, nil)

	// fedora.
	w.mirror("fedora", "CLAUDE.md", localMD+
		"\n# Check every recipe before baking it\nBefore mixing, pouring or baking any dough, batter, filling or glaze, weigh every part with the kitchen scale and write down the weight. Round the weight to grams.\n"+
		"\n# Name branches after the ticket\nNo spaces.\n\n# Pull requests\nKeep them small.\n\n# Check the units\nMetric only.\n\n# Test on a copy\nNever touch the original.\n")
	w.settings("fedora", obj{
		"disableConnectors": true, "enableWorkflows": true, "feedbackDrafts": "notify", "autoCompactEnabled": true,
		"remoteControlAtStartup": true, "effortLevel": "high",
		"modelSettings":  obj{"big": obj{"effort": "medium"}, "small": obj{"effort": "low"}},
		"deniedServers":  denied("c"),
		"skillOverrides": obj{"pack:cards": "off", "pack:docs": "off", "garden": "user-invocable-only", "pack:cover": "user-invocable-only"},
		"enabledPlugins": obj{"nectar@synced": false},
		"statusLine":     statusLine,
	})
	w.skill("fedora", "garden", "Garden plans, the shell edition.", map[string]string{".garden_version": "1.4.102\n"})
	w.mcp("fedora", obj{
		"crate": obj{"command": "uvx", "args": arr{"crate", "--fast"}}, "relay": obj{"command": "/opt/relay/bin/relay"},
		"plaza": obj{"command": "npx", "args": arr{"plaza", "--browser", "/usr/bin/chromium"}}, "parcel": obj{"command": "npx", "args": arr{"parcel", "--browser", "/usr/bin/chromium"}},
		"flatbed": obj{"command": home + "/Flatbed/.venv/bin/python", "args": arr{"-m", "flatbed"}},
	}, nil)

	w.mirror("fedora", "rules/labels.md", "Labels are printed in black.\n")
	w.mirror("fedora", "commands/pack.md", "Pack the boxes by size.\n")
	w.mirror("fedora", "agents/sorter.md", "Sorts the boxes by weight.\n")

	// fedora-root.
	w.settings("fedora-root", obj{"model": "sonnet"})

	// windows.
	w.mirror("windows", "CLAUDE.md", localMD+
		"\n# Release Notes (MANDATORY)\nNewest first.\n\n# Version Numbers\nCount up.\n\n# Code Comments\nFull sentences.\n"+
		"\n# Backup jobs\nCopies go to C:\\Windows\\Temp\\jobs.\n\n# User's manual\nKeep it short.\n\n# Time zones\nAlways write UTC.\n")
	gauge := func(arg string) string { return `python "C:\Users\wu\.claude\skills\gauge\scripts\hook.py" ` + arg }
	engine := `powershell -NoProfile -File "C:\Users\wu\.claude\hooks\start-engine.ps1"`
	w.settings("windows", obj{
		"model": "sonnet", "effortLevel": "high", "enableWorkflows": true, "remoteControlAtStartup": true,
		"env":                obj{"POPLAR_MODE": "off"},
		"attribution":        obj{"commit": "", "pr": ""},
		"worktree":           obj{"baseRef": "fresh"},
		"modelSettings":      obj{"big": obj{"effort": "max"}, "small": obj{"effort": "low"}},
		"deniedServers":      denied("c"),
		"skillOverrides":     obj{"pack:cards": "off", "pack:docs": "off", "pack:web": "off"},
		"enabledPlugins":     obj{"poplar@poplar": true, "deck@synced": false, "paper@synced": false, "nectar@synced": false},
		"permissions":        obj{"allow": arr{"PowerShell(Get-ChildItem:*)"}},
		"autoUpdatesChannel": "latest", "skipAutoPermissionPrompt": true,
		"statusLine": obj{"type": "command", "command": "python C:/Users/wu/.claude/skills/gauge/scripts/status.py"},
		"hooks": obj{
			"PreToolUse":  arr{hook("mcp__seeker__.*", engine, 30), hook("mcp__crate__.*", engine, 30), hook("*", gauge("pre"), 10)},
			"PostToolUse": arr{hook("Agent", gauge("post"), 10)},
			"PreCompact":  arr{hook("", gauge("compact"), 10)},
			"SessionStart": arr{
				hook("startup", gauge("start"), 10), hook("clear", gauge("clear"), 10), hook("fork", gauge("fork"), 10),
				hook("resume", gauge("resume"), 10), hook("compact", gauge("restore"), 10),
			},
		},
	})
	w.mirror("windows", "plugins/installed_plugins.json", installed("poplar@poplar", "local:slate@official", "project:cobalt@official"))
	w.skill("windows", "gauge", "Install with `python scripts/install.py`. State is kept in %LOCALAPPDATA%\\gauge on Windows and in ~/.cache/gauge on Linux.",
		map[string]string{"scripts/install.py": "print('install')\n", "scripts/hook.py": "print('hook')\n", "scripts/status.py": "print('status')\n"})
	w.skill("windows", "garden", "Garden plans, the PowerShell edition.", map[string]string{".garden_version": "1.4.113\n"})
	w.skill("windows", "regatta", "Reads C:\\Users\\wu\\orchard\\journal\\x; scripts also run from ~/bin and /usr/local/bin.", nil)
	w.skill("windows", "dither", strings.Join(winLines[:5], "\n"), nil)
	w.skill("windows", "tundra", "Keeps its data in C:\\Users\\wu\\orchard\\tundra\\ and runs setup.exe or install.sh, on %APPDATA% or $HOME.", nil)
	w.skill("windows", "velvet", strings.Join(winLines[:4], "\n")+"\nSamples are in C:\\Users\\wu\\Work\\velvet\\samples.", nil)
	w.skill("windows", "wintidy", strings.Join(winLines, "\n"), map[string]string{"agents/wintidy-judge.md": "judge\n", "agents/wintidy-web.md": "web\n"})
	w.mirror("windows", "agents/wintidy-judge.md", "judge\n")
	w.mirror("windows", "agents/wintidy-web.md", "web\n")
	w.mirror("windows", "rules/labels.md", "Labels are written by hand.\n")
	w.mirror("windows", "hooks/stop-engine.ps1", "Stop-Process engine\n")
	w.mirror("windows", "hooks/start-engine.ps1", "Start-Process engine\n")
	w.mcp("windows", obj{
		"crate": obj{"command": "uvx", "args": arr{"crate", "--slow"}},
		"relay": obj{"command": `C:\Tools\relay\relay.exe`}, "plaza": obj{"command": "cmd", "args": arr{"/c", "npx", "plaza"}},
		"seeker":   obj{"command": "cmd", "args": arr{"/c", "npx", "seeker"}},
		"parcel":   obj{"command": "npx", "args": arr{"parcel", "--browser", `C:\Program Files\Browser\browser.exe`}},
		"winpanel": obj{"command": "uvx", "args": arr{"--directory", `C:\Users\wu\tools\winpanel`, "run"}},
		"flatbed":  obj{"command": `C:\Users\wu\Flatbed\.venv\Scripts\python.exe`, "args": arr{"-m", "flatbed"}},
	}, obj{
		"C:/Users/wu/Work/Reverb": obj{"reverb": obj{"command": "npx", "args": arr{"reverb"}}},
		"C:/Users/wu/Work/drawer": obj{"mosaic": obj{"command": "npx", "args": arr{"mosaic"}}, "atelier": obj{"type": "sse", "url": "http://localhost:1/sse"}},
	})

	p := w.pass()
	if p.raw != 92 {
		t.Errorf("%d raw differences, want 92", p.raw)
	}
	byDisp := map[string][]string{}
	askKinds := map[string]int{}
	groups := map[string]int{}
	parts, folded := 0, 0
	for _, n := range p.nodes {
		it := n.it
		byDisp[it.Disposition] = append(byDisp[it.Disposition], it.ID)
		switch it.Disposition {
		case DispAsk:
			askKinds[it.Kind]++
		case DispHidden:
			groups[HiddenGroup(it.Reason)]++
		}
		parts += len(it.Parts)
		folded += len(n.insts) - 1
	}
	report := func() string {
		var sb strings.Builder
		for _, n := range p.nodes {
			fmt.Fprintf(&sb, "\n  %-6s %-20s %s %v", n.it.Disposition, n.it.Reason, n.it.ID, n.it.Sources)
		}
		return sb.String()
	}
	if len(byDisp[DispAsk]) != 28 || askKinds[KindClaudeMD] != 11 || askKinds[KindSetting] != 12 || askKinds[KindSkill] != 1 || askKinds[KindMCP] != 1 ||
		askKinds[KindRule] != 1 || askKinds[KindCommand] != 1 || askKinds[KindAgent] != 1 {
		t.Errorf("%d asks %v; want 28: 11 CLAUDE.md, 12 settings, and 1 skill, MCP server, rule file, command and agent%s", len(byDisp[DispAsk]), askKinds, report())
	}
	if len(byDisp[DispInfo]) != 7 {
		t.Errorf("%d for information, want 7: %v", len(byDisp[DispInfo]), byDisp[DispInfo])
	}
	if len(byDisp[DispHidden]) != 24 || groups[HiddenWorksHere] != 10 || groups[HiddenOSSpecific] != 10 || groups[HiddenNothing] != 4 {
		t.Errorf("%d hidden %v; want 24: 10, 10 and 4%s", len(byDisp[DispHidden]), groups, report())
	}
	if parts != 18 || folded != 15 {
		t.Errorf("%d parts and %d folded copies, want 18 and 15", parts, folded)
	}

	sum := w.summary()
	if sum.Total != 28 || sum.Info != 7 || sum.Hidden != 24 || sum.Later != 0 || len(sum.Keys) != 28 ||
		sum.KindCounts() != "11 CLAUDE.md rules, 12 settings, 1 skill, 1 agent, 1 command, 1 rule file, 1 MCP server" || strings.Join(sum.Hosts, ", ") != "fedora, windows" {
		t.Errorf("summary = %+v (%s)", sum, sum.KindCounts())
	}

	// The information items: the newer skill, the five Windows skills, the
	// Windows MCP server.
	sort.Strings(byDisp[DispInfo])
	if got := strings.Join(byDisp[DispInfo], " "); got != "mcp:winpanel skill:dither skill:garden skill:regatta skill:tundra skill:velvet skill:wintidy" {
		t.Errorf("for information: %s", got)
	}
	top := w.top()
	for id, reason := range map[string]string{
		"skill:garden": ReasonNewerThere, "skill:regatta": ReasonNeedsMissingFolder,
		"skill:tundra": ReasonNeedsMissingFolder, "skill:dither": ReasonOtherOSOnly, "skill:velvet": ReasonOtherOSOnly,
		"skill:wintidy": ReasonOtherOSOnly, "mcp:winpanel": ReasonOtherOSOnly,
	} {
		if top[id].Reason != reason {
			t.Errorf("%s: %s, want %s", id, top[id].Reason, reason)
		}
	}
	// The skill with everything its installer sets up is one question.
	if g := top["skill:gauge"]; len(g.Parts) != 9 || disp(g) != "ask new" {
		t.Errorf("skill:gauge: %s with %d parts", disp(g), len(g.Parts))
	}
	if f := top["mcp:flatbed"]; f.Source != "fedora" || len(f.Variants) != 1 || disp(f) != "ask new" {
		t.Errorf("mcp:flatbed = %+v", f)
	}
	if o := top["claude_md:check-every-recipe-before-baking-it"]; !contains(o.Flags, FlagOverlaps+"scale") {
		t.Errorf("overlap flags = %v", o.Flags)
	}
	if b := top["claude_md:backup-jobs"]; !contains(b.Flags, FlagOtherOSPaths) {
		t.Errorf("path flags = %v", b.Flags)
	}
	// Nothing that exists and works here is a question, and no part is.
	for _, id := range byDisp[DispAsk] {
		if strings.HasPrefix(id, "setting:hooks.") || strings.HasPrefix(id, "setting:enabledPlugins.") || strings.HasPrefix(id, "plugin:") ||
			strings.HasPrefix(id, "agent:wintidy") || strings.HasPrefix(id, "hook_script:") {
			t.Errorf("%s is asked", id)
		}
	}
	w.invariants()
}
