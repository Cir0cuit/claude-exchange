package items

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

const removedAsk, removedInfo = "ask removed_there", "info removed_there"

// drop deletes a file or folder of host's mirror, or of this host ("").
func (w *world) drop(host, rel string) {
	w.t.Helper()
	dir := w.claude
	if host != "" {
		dir = w.env.ClaudeDirOf(host)
	}
	if err := os.RemoveAll(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
		w.t.Fatal(err)
	}
}

// at sets the clock of the world to hours after its start.
func (w *world) at(hours int) {
	w.t.Helper()
	w.t.Setenv("CLAUDE_EXCHANGE_NOW", time.Date(2026, 12, 19, 10+hours, 0, 0, 0, time.UTC).Format(time.RFC3339))
	env, err := core.Load()
	if err != nil {
		w.t.Fatal(err)
	}
	env.Host, env.OS = w.env.Host, w.env.OS
	w.env = env
}

const override = "setting:skillOverrides.docs:writer"

// both gives this host and the named hosts the same setting, settled.
func (w *world) both(hosts ...string) {
	for _, h := range append([]string{""}, hosts...) {
		w.settings(h, obj{"theme": "dark", "skillOverrides": obj{"docs:writer": "off"}})
	}
	w.notListed(override)
}

func TestRemovedSetting(t *testing.T) {
	w := newWorld(t)
	w.both("fedora")
	w.settings("fedora", obj{"theme": "dark"})
	it := w.want(override, removedAsk)
	if want := `setting skillOverrides.docs:writer = "off": removed on fedora since both were the same; this host still has it`; it.Summary != want {
		t.Errorf("summary = %q\nwant      %q", it.Summary, want)
	}
	if !it.Removed || it.Mine != `"off"` || it.Theirs != "" || it.Diff != "" || !reflect.DeepEqual(it.Sources, []string{"fedora"}) {
		t.Errorf("item = %+v", it)
	}
	if sum := w.summary(); sum.Total != 1 || sum.Ask[KindSetting] != 1 || !reflect.DeepEqual(sum.Hosts, []string{"fedora"}) {
		t.Errorf("summary = %+v", sum)
	}

	// Not while the item is here: merged would be untrue.
	res := w.decideMany([]Choice{{ID: override, Decision: DecisionMerged}}, DecideOptions{})
	if !reflect.DeepEqual(res.StillHere, []string{override}) || res.Records != 0 || len(res.Open) != 0 {
		t.Errorf("merged while it is here: %+v", res)
	}
	w.decide(override, DecisionLater)
	if sum := w.summary(); sum.Total != 0 || sum.Later != 1 {
		t.Errorf("left for later: %+v", sum)
	}
	w.want(override, removedAsk)

	// Removed here too: nothing is left, and merged is understood also
	// after further runs.
	w.settings("", obj{"theme": "dark"})
	w.notListed(override)
	w.pass()
	res = w.decideMany([]Choice{{ID: override, Decision: DecisionMerged}}, DecideOptions{})
	if !reflect.DeepEqual(res.AlreadySame, []string{override}) || len(res.NotFound) != 0 {
		t.Errorf("merged after it was removed here: %+v", res)
	}

	// Set on both hosts again and removed there again: a new question.
	w.at(1)
	w.both("fedora")
	w.settings("fedora", obj{"theme": "dark"})
	if sum := w.summary(); sum.Total != 1 {
		t.Errorf("removed a second time: %+v", sum)
	}
}

func TestRemovedSettingKept(t *testing.T) {
	w := newWorld(t)
	w.both("fedora")
	w.settings("fedora", obj{"theme": "dark"})
	w.decide(override, DecisionDeclined)
	w.notListed(override)
	w.at(1)
	w.notListed(override)
	if keys := w.decisionKeys(); !reflect.DeepEqual(keys, []string{"removed:" + override + "@fedora"}) {
		t.Errorf("decisions = %v", keys)
	}
	// The answer says nothing about the setting itself.
	w.settings("fedora", obj{"theme": "dark", "skillOverrides": obj{"docs:writer": "on"}})
	w.want(override, "info changed_there")
	w.settings("fedora", obj{"theme": "dark", "skillOverrides": obj{"docs:writer": "off"}})
	w.notListed(override)
	w.at(2)
	w.settings("fedora", obj{"theme": "dark"})
	w.want(override, removedAsk)
	// Changed here: it is no longer the one that was removed there.
	w.settings("", obj{"theme": "dark", "skillOverrides": obj{"docs:writer": "on"}})
	w.notListed(override)
}

func TestRemovedOnSeveralHosts(t *testing.T) {
	w := newWorld(t)
	w.both("fedora", "fedora-root", "windows")
	w.settings("fedora", obj{"theme": "dark"})
	const still = "removed on fedora since both were the same; this host still has it, and so do fedora-root and windows"
	if it := w.want(override, removedAsk); it.Why != still {
		t.Errorf("why = %q", it.Why)
	}
	// Also when only one host is compared.
	if it, err := Find(w.env, override, "fedora"); err != nil || it.Why != still {
		t.Errorf("for one host: %q, %v", it.Why, err)
	}
	w.settings("fedora-root", obj{"theme": "dark"})
	it := w.want(override, removedAsk)
	if want := "removed on fedora and fedora-root since all of them were the same; this host still has it, and so does windows"; it.Why != want || len(it.Records) != 2 {
		t.Errorf("why = %q, %d records", it.Why, len(it.Records))
	}
	// This host keeps it, whichever host removes it next.
	w.decide(override, DecisionDeclined)
	w.settings("windows", obj{"theme": "dark"})
	w.notListed(override)
}

func TestRemovedNextToAnotherVersion(t *testing.T) {
	w := newWorld(t)
	for _, h := range []string{"fedora", "windows"} {
		w.settings(h, obj{})
		w.mirror(h, "CLAUDE.md", "# Keep\nKept.\n\n# Units\nUse metric units.\n")
	}
	w.local("CLAUDE.md", "# Keep\nKept.\n\n# Units\nUse metric units.\n")
	w.pass()
	w.mirror("fedora", "CLAUDE.md", "# Keep\nKept.\n")
	w.mirror("windows", "CLAUDE.md", "# Keep\nKept.\n\n# Units\nUse metric units, always.\n")
	it := w.want("claude_md:units", "ask text_differs")
	if host, ok := flag(it, FlagRemovedOn); !ok || host != "fedora" || len(it.Variants) != 0 {
		t.Errorf("flags = %v, variants = %v", it.Flags, it.Variants)
	}
	w.decide("claude_md:units", DecisionDeclined)
	w.want("claude_md:units", removedAsk)
}

func TestRemovedText(t *testing.T) {
	const units, rest = "# Units\nUse metric units.\n\n", "# Keep\nKept.\n"
	setup := func(t *testing.T) *world {
		w := newWorld(t)
		w.settings("fedora", obj{})
		w.local("CLAUDE.md", units+rest)
		w.mirror("fedora", "CLAUDE.md", units+rest)
		w.local("rules/style.md", "Short lines.\n")
		w.mirror("fedora", "rules/style.md", "Short lines.\n")
		w.pass()
		return w
	}
	t.Run("removed", func(t *testing.T) {
		w := setup(t)
		w.mirror("fedora", "CLAUDE.md", rest)
		w.drop("fedora", "rules")
		if it := w.want("claude_md:units", removedAsk); !strings.Contains(it.Mine, "Use metric units.") || !strings.HasPrefix(it.Summary, `section "Units": removed on fedora`) {
			t.Errorf("section = %+v", it)
		}
		w.want("rule:style.md", removedAsk)
	})
	t.Run("moved there", func(t *testing.T) {
		w := setup(t)
		w.mirror("fedora", "CLAUDE.md", "# Measures\nUse metric units.\n\n"+rest)
		w.drop("fedora", "rules")
		w.mirror("fedora", "rules/lines.md", "Short lines.\n")
		w.notListed("claude_md:units", "rule:style.md")
		// Removed after that: one question, not one for each heading.
		w.mirror("fedora", "CLAUDE.md", rest)
		if sum := w.summary(); sum.Ask[KindClaudeMD] != 1 {
			t.Errorf("summary = %+v", sum)
		}
	})
	t.Run("under another heading here", func(t *testing.T) {
		w := setup(t)
		w.local("CLAUDE.md", "# Measures\nUse metric units.\n\n"+rest)
		w.pass()
		w.mirror("fedora", "CLAUDE.md", rest)
		if it := w.want("claude_md:units", removedAsk); !strings.HasPrefix(it.Summary, `section "Measures": removed`) {
			t.Errorf("summary = %q", it.Summary)
		}
	})
	t.Run("changed here", func(t *testing.T) {
		w := setup(t)
		w.local("CLAUDE.md", "# Units\nUse metric units only.\n\n"+rest)
		w.mirror("fedora", "CLAUDE.md", rest)
		w.notListed("claude_md:units")
	})
	t.Run("adapted there", func(t *testing.T) {
		w := setup(t)
		it := func() Item {
			w.mirror("fedora", "CLAUDE.md", "# Units\nMetric.\n\n"+rest)
			return w.top()["claude_md:units"]
		}()
		if it.ID == "" {
			t.Fatal("the adapted section is not a difference")
		}
		mine, _ := claudeMDEntries(side{env: w.env, dir: w.claude})
		writeFile(t, filepath.Join(w.share, "hosts", "fedora", "state", "decisions.json"),
			`{"claude_md:units@debian": {"decision": "merged", "hash": "`+mine[0].hash+`", "at": "2026-12-18T10:00:00Z", "note": ""}}`)
		w.want("claude_md:units", "hidden adapted_there")
		w.mirror("fedora", "CLAUDE.md", rest)
		if it := w.want("claude_md:units", removedAsk); !strings.HasPrefix(it.Why, "removed on fedora, where it had been adapted;") {
			t.Errorf("why = %q", it.Why)
		}
	})
}

// What cannot be proven to be gone is not reported, and its pair is kept.
func TestRemovedNeedsACompleteMirror(t *testing.T) {
	setup := func(t *testing.T) *world {
		w := newWorld(t)
		for _, h := range []string{"", "fedora"} {
			w.settings(h, obj{"theme": "dark"})
			w.skill(h, "tool", "A tool.", nil)
			w.mcp(h, obj{"db": obj{"command": "db-server"}}, nil)
			if h == "" {
				w.local("CLAUDE.md", "# Units\nMetric.\n")
				w.local("agents/helper.md", "Help.\n")
			} else {
				w.mirror(h, "CLAUDE.md", "# Units\nMetric.\n")
				w.mirror(h, "agents/helper.md", "Help.\n")
			}
		}
		w.pass()
		return w
	}
	all := []string{"setting:theme", "skill:tool", "mcp:db", "claude_md:units", "agent:helper.md"}
	back := func(t *testing.T, w *world) {
		t.Helper()
		w.notListed(all...)
		pairs := readPairs(t, w.env)
		for _, id := range all {
			if pairs[id+"@fedora"].M == "" {
				t.Errorf("the pair of %s was lost", id)
			}
		}
	}
	t.Run("everything gone", func(t *testing.T) {
		w := setup(t)
		w.drop("fedora", "")
		os.Remove(w.env.ClaudeJSONOf("fedora"))
		back(t, w)
	})
	t.Run("settings.json missing", func(t *testing.T) {
		w := setup(t)
		w.drop("fedora", "settings.json")
		w.drop("fedora", "skills")
		back(t, w)
	})
	t.Run("one file missing", func(t *testing.T) {
		w := setup(t)
		w.drop("fedora", "CLAUDE.md")
		os.Remove(w.env.ClaudeJSONOf("fedora"))
		back(t, w)
	})
	t.Run("damaged file", func(t *testing.T) {
		w := setup(t)
		w.mirror("fedora", "settings.json", `{"other": `)
		w.drop("fedora", "skills")
		back(t, w)
	})
	t.Run("host.json not there yet", func(t *testing.T) {
		w := setup(t)
		os.Remove(filepath.Join(w.share, "hosts", "fedora", "host.json"))
		w.drop("fedora", "skills")
		back(t, w)
	})
	t.Run("no longer mirrored", func(t *testing.T) {
		w := setup(t)
		w.reload(`{"skip": ["skills/tool"]}`)
		w.drop("fedora", "skills")
		back(t, w)
	})
	t.Run("unreadable folder", func(t *testing.T) {
		w := setup(t)
		dir := filepath.Join(w.env.ClaudeDirOf("fedora"), "agents")
		if err := os.Chmod(dir, 0); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(dir, 0o755)
		if _, err := os.ReadDir(dir); err == nil {
			t.Skip("this user can read every folder")
		}
		w.drop("fedora", "skills")
		back(t, w)
	})
	t.Run("whole", func(t *testing.T) {
		w := setup(t)
		w.settings("fedora", obj{"other": true})
		w.mirror("fedora", "CLAUDE.md", "# Other\nText.\n")
		w.mcp("fedora", obj{}, nil)
		w.drop("fedora", "skills")
		w.drop("fedora", "agents")
		w.want("setting:theme", removedAsk)
		w.want("claude_md:units", removedAsk)
		for _, id := range []string{"skill:tool", "mcp:db", "agent:helper.md"} {
			w.want(id, removedInfo)
		}
		// Noted as seen, the information is not repeated.
		w.decideMany(nil, DecideOptions{DismissInfo: true})
		w.notListed("skill:tool", "mcp:db", "agent:helper.md")
		w.want("setting:theme", removedAsk)
	})
}

func TestRemovedSettingThatIsNoQuestion(t *testing.T) {
	w := newWorld(t)
	guard := func(timeout int) obj {
		return obj{"PreToolUse": arr{hook("Bash", "~/.claude/hooks/guard.sh", timeout)}}
	}
	full := obj{"statusLine": obj{"type": "command", "command": "line"}, "permissions": obj{"allow": arr{"Bash"}},
		"hooks": guard(5), "enabledPlugins": obj{"lint@market": true}}
	plugins := `{"version": 2, "plugins": {"lint@market": [{"scope": "user"}], "other@market": [{"scope": "user"}]}}`
	w.settings("", full)
	w.settings("fedora", full)
	w.local("plugins/installed_plugins.json", plugins)
	w.mirror("fedora", "plugins/installed_plugins.json", plugins)
	w.pass()
	w.settings("fedora", obj{"hooks": guard(9)})
	w.mirror("fedora", "plugins/installed_plugins.json", `{"version": 2, "plugins": {"other@market": [{"scope": "user"}]}}`)
	for id, it := range w.top() {
		if it.Removed && id != "setting:enabledPlugins.lint@market" {
			t.Errorf("%s is listed as removed", id)
		}
	}
	// The plugin and the setting that switched it on are one question.
	it := w.want("setting:enabledPlugins.lint@market", removedAsk)
	if got := partIDs(it); !reflect.DeepEqual(got, []string{"plugin:lint@market"}) {
		t.Errorf("parts = %v", got)
	}
	w.decide("plugin:lint@market", DecisionDeclined)
	w.notListed("setting:enabledPlugins.lint@market", "plugin:lint@market")
}
