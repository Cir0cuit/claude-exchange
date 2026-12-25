package items

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// One item is one question: an answer covers every version that was shown,
// and never one that was not.

// show plays the list: the user sees the items to review with all their
// versions.
func (w *world) show() {
	w.t.Helper()
	var asks []Item
	for _, it := range w.diff(Filter{}) {
		if it.Disposition == DispAsk {
			asks = append(asks, it)
		}
	}
	MarkShown(w.env, asks)
}

const ruleX, wordingA, wordingB = "claude_md:rule-x", "# Rule X\nAlways use the first wording.\n", "# Rule X\nNever do what the other text says.\n"

func decisionOf(t *testing.T, w *world, key string) (Decision, bool) {
	t.Helper()
	d, ok := mustLoadDecisions(t, w.env)[key]
	return d, ok
}

func TestOneAnswerCoversEveryVersionShown(t *testing.T) {
	setup := func(t *testing.T) *world {
		w := newWorld(t)
		w.mirror("fedora", "CLAUDE.md", wordingA)
		w.mirror("fedora-root", "CLAUDE.md", wordingB)
		w.mirror("windows", "CLAUDE.md", wordingB)
		it := w.want(ruleX, "ask text_new")
		if len(it.Variants) != 1 || !reflect.DeepEqual(it.Variants[0].Hosts, []string{"fedora-root", "windows"}) ||
			!reflect.DeepEqual(it.VersionHosts(), []string{"fedora", "fedora-root", "windows"}) {
			t.Fatalf("versions = %+v", it.Variants)
		}
		if d := w.find(ruleX).Variants[0].Diff; !strings.Contains(d, "-Always use the first wording.") || !strings.Contains(d, "+Never do what the other text says.") {
			t.Errorf("diff = %q", d)
		}
		w.show()
		return w
	}
	merge := func(w *world, id string) DecideResult {
		return w.decideMany([]Choice{{ID: id, Decision: DecisionMerged}}, DecideOptions{})
	}
	record := func(w *world, host string) string {
		d, _ := decisionOf(w.t, w, ruleX+"@"+host)
		return strings.TrimSpace(d.Decision + " " + d.Took)
	}
	check := func(w *world, fedora, windows string) {
		w.t.Helper()
		if f, win := record(w, "fedora"), record(w, "windows"); f != fedora || win != windows || record(w, "fedora-root") != windows {
			w.t.Errorf("records: fedora %q, windows %q, fedora-root %q; want %q and %q", f, win, record(w, "fedora-root"), fedora, windows)
		}
		w.notListed(ruleX)
	}
	t.Run("declined", func(t *testing.T) {
		w := setup(t)
		w.decide(ruleX, DecisionDeclined)
		check(w, "declined", "declined")
		// A version that changes is a new question.
		w.mirror("windows", "CLAUDE.md", "# Rule X\nA third wording.\n")
		if it := w.want(ruleX, "ask text_new"); it.Source != "windows" || it.Status != StatusChangedSinceDecision {
			t.Errorf("item = %+v", it)
		}
	})
	t.Run("a version that was not shown", func(t *testing.T) {
		w := setup(t)
		// It arrives after the list, and would even speak for the item.
		w.hostInfo("arch", "linux", "u", "/home/u")
		w.mirror("arch", "CLAUDE.md", "# Rule X\nA third wording.\n")
		res := w.decideMany([]Choice{{ID: ruleX, Decision: DecisionDeclined}}, DecideOptions{})
		if len(res.Items) != 1 || !reflect.DeepEqual(res.Items[0].Unseen, []string{"arch"}) || !reflect.DeepEqual(res.Items[0].Sources, []string{"fedora", "fedora-root", "windows"}) {
			t.Errorf("result = %+v", res)
		}
		if it := w.want(ruleX, "ask text_new"); it.Source != "arch" || len(it.Variants) != 0 {
			t.Errorf("item = %+v", it)
		}
	})
	t.Run("the only version changed", func(t *testing.T) {
		const third = "# Rule X\nA third wording.\n"
		for _, c := range []Choice{
			{ID: ruleX, Decision: DecisionDeclined}, {ID: ruleX, Decision: DecisionMerged},
			{ID: ruleX, Decision: DecisionDeclined, Host: "fedora"}, {ID: ruleX + "@fedora", Decision: DecisionMerged},
		} {
			w := newWorld(t)
			w.mirror("fedora", "CLAUDE.md", wordingA)
			w.show()
			w.mirror("fedora", "CLAUDE.md", third)
			res := w.decideMany([]Choice{c}, DecideOptions{})
			if !reflect.DeepEqual(res.Unshown, []string{ruleX}) || res.Records != 0 || len(res.Items) != 0 || len(res.Open) != 0 {
				t.Errorf("%+v: result = %+v", c, res)
			}
			w.want(ruleX, "ask text_new")
		}
	})
	t.Run("the chosen version changed", func(t *testing.T) {
		w := setup(t)
		w.local("CLAUDE.md", wordingB)
		w.mirror("windows", "CLAUDE.md", "# Rule X\nA third wording.\n")
		res := merge(w, ruleX+"@windows")
		if len(res.Items) != 1 || !reflect.DeepEqual(res.Items[0].Settled, []string{"fedora"}) || !reflect.DeepEqual(res.Items[0].Unseen, []string{"windows"}) {
			t.Errorf("result = %+v", res)
		}
		if it := w.want(ruleX, "ask text_differs"); it.Source != "windows" || len(it.Versions()) != 0 {
			t.Errorf("item = %+v", it)
		}
	})
	t.Run("an item that was not on the list", func(t *testing.T) {
		w := setup(t)
		w.mirror("fedora", "CLAUDE.md", wordingA+"\n# Rule Y\nCame later.\n")
		if res := w.decideMany([]Choice{{ID: "claude_md:rule-y", Decision: DecisionDeclined}}, DecideOptions{}); len(res.Unshown) != 1 || res.Records != 0 {
			t.Errorf("result = %+v", res)
		}
		w.want("claude_md:rule-y", "ask text_new")
	})
	t.Run("merged, adapted", func(t *testing.T) {
		w := setup(t)
		w.local("CLAUDE.md", "# Rule X\nThe first wording, for this host.\n")
		res := merge(w, ruleX)
		if len(res.Items) != 1 || !reflect.DeepEqual(res.Items[0].Sources, []string{"fedora"}) || !reflect.DeepEqual(res.Items[0].Settled, []string{"fedora-root", "windows"}) {
			t.Errorf("result = %+v", res)
		}
		check(w, "merged", "declined fedora")
	})
	t.Run("merged, the version of a named host", func(t *testing.T) {
		w := setup(t)
		w.local("CLAUDE.md", "# Rule X\nThe other text, for this host.\n")
		merge(w, ruleX+"@windows")
		check(w, "declined windows", "merged")
		// The user chose windows's text, and said no to nothing: gone from
		// here, a changed text of fedora is new.
		w.local("CLAUDE.md", "")
		w.mirror("fedora", "CLAUDE.md", "# Rule X\nA third wording.\n")
		w.want(ruleX, "ask text_new")
	})
	t.Run("merged as it is", func(t *testing.T) {
		w := setup(t)
		w.local("CLAUDE.md", wordingA)
		res := merge(w, ruleX)
		if len(res.Items) != 1 || !reflect.DeepEqual(res.Items[0].Sources, []string{"fedora"}) {
			t.Errorf("result = %+v", res)
		}
		check(w, "", "declined fedora")
	})
	t.Run("the other version as it is", func(t *testing.T) {
		for _, id := range []string{ruleX, ruleX + "@windows"} {
			w := setup(t)
			w.local("CLAUDE.md", wordingB)
			merge(w, id)
			if got := record(w, "fedora"); !strings.HasPrefix(got, "declined ") {
				t.Errorf("%s: fedora %q", id, got)
			}
			w.notListed(ruleX)
		}
	})
	t.Run("a no names the item", func(t *testing.T) {
		w := setup(t)
		if _, err := DecideMany(w.env, []Choice{{ID: ruleX + "@windows", Decision: DecisionDeclined}}, DecideOptions{}); err == nil || !strings.Contains(err.Error(), "covers every version: name "+ruleX) {
			t.Errorf("error = %v", err)
		}
		w.want(ruleX, "ask text_new")
	})
}

// A list that this host lacks: the version of one host is chosen, and the
// entries of the others are not offered again.
func TestVersionsOfAList(t *testing.T) {
	const id = "setting:deniedMcpServers"
	setup := func() *world {
		w := newWorld(t)
		w.settings("fedora", obj{"deniedMcpServers": arr{"a", "x"}})
		w.settings("windows", obj{"deniedMcpServers": arr{"b", "x"}})
		if it := w.want(id, "ask new"); len(it.Versions()) != 1 {
			t.Fatalf("item = %+v", it)
		}
		w.show()
		w.settings("", obj{"deniedMcpServers": arr{"b", "x"}})
		return w
	}
	w := setup()
	res := w.decideMany([]Choice{{ID: id + "@windows", Decision: DecisionMerged}}, DecideOptions{})
	if len(res.Items) != 1 || !reflect.DeepEqual(res.Items[0].Settled, []string{"fedora"}) || len(res.Incomplete) != 0 {
		t.Errorf("result = %+v", res)
	}
	w.notListed(id)
	w.settings("fedora", obj{"deniedMcpServers": arr{"a", "c", "x"}})
	if it := w.want(id, "ask adds_entries"); strings.Contains(w.find(id).Adds, `"a"`) || !strings.Contains(w.find(id).Adds, `"c"`) {
		t.Errorf("item = %+v", it)
	}

	// Without the host, the user may have approved the entries of both.
	w = setup()
	if res := w.decideMany([]Choice{{ID: id, Decision: DecisionMerged}}, DecideOptions{}); !reflect.DeepEqual(res.Incomplete, []string{id}) || res.Records != 0 {
		t.Errorf("result = %+v", res)
	}
	w.want(id, "ask adds_entries")
}

// A version that would be hidden on its own is no part of the question.
func TestOlderTextOfThisHostIsNoVersion(t *testing.T) {
	w := newWorld(t)
	for _, h := range []string{"fedora", "windows"} {
		w.mirror(h, "CLAUDE.md", wordingA)
	}
	w.local("CLAUDE.md", wordingA)
	w.pass()
	w.local("CLAUDE.md", "# Rule X\nThis host changed it.\n")
	w.mirror("windows", "CLAUDE.md", wordingB)
	it := w.want(ruleX, "ask text_differs")
	if it.Source != "windows" || len(it.Versions()) != 0 || len(it.Variants) != 1 {
		t.Errorf("item = %+v", it)
	}
	w.show()
	w.decide(ruleX, DecisionDeclined)
	w.want(ruleX, "hidden changed_here")
	if _, ok := decisionOf(t, w, ruleX+"@fedora"); ok {
		t.Error("the older text was recorded")
	}
}

// Two hosts have one text under two headings, a third has another text under
// one of them: one question.
func TestVersionsUnderTwoHeadings(t *testing.T) {
	w := newWorld(t)
	w.mirror("fedora", "CLAUDE.md", "# Another name\nAlways use the first wording.\n")
	w.mirror("fedora-root", "CLAUDE.md", wordingA)
	w.mirror("windows", "CLAUDE.md", wordingB)
	w.show()
	if sum := w.summary(); sum.Total != 1 {
		t.Fatalf("summary = %+v", sum)
	}
	w.decide("claude_md:another-name", DecisionDeclined)
	if sum := w.summary(); sum.Total != 0 {
		t.Errorf("after the no: %+v", sum)
	}
}

// A setting that fedora removed and windows has with another value.
func TestVersionsNextToARemoval(t *testing.T) {
	setup := func(t *testing.T) *world {
		w := newWorld(t)
		w.both("fedora")
		w.settings("fedora", obj{"theme": "dark"})
		w.settings("windows", obj{"theme": "dark", "skillOverrides": obj{"docs:writer": "on"}})
		if it := w.want(override, removedAsk); len(it.Versions()) != 1 {
			t.Fatalf("item = %+v", it)
		}
		w.show()
		return w
	}
	t.Run("removed here too", func(t *testing.T) {
		w := setup(t)
		w.settings("", obj{"theme": "dark"})
		w.pass()
		res := w.decideMany([]Choice{{ID: override, Decision: DecisionMerged}}, DecideOptions{})
		if len(res.Items) != 1 || !reflect.DeepEqual(res.Items[0].Settled, []string{"windows"}) {
			t.Errorf("result = %+v", res)
		}
		w.notListed(override)
	})
	t.Run("kept", func(t *testing.T) {
		w := setup(t)
		w.decide(override, DecisionDeclined)
		w.notListed(override)
	})
	t.Run("a text that windows changed", func(t *testing.T) {
		texts := func(t *testing.T) *world {
			w := newWorld(t)
			for _, h := range []string{"fedora", "windows"} {
				w.settings(h, obj{})
				w.mirror(h, "CLAUDE.md", "# Keep\nKept.\n\n"+wordingA)
			}
			w.local("CLAUDE.md", "# Keep\nKept.\n\n"+wordingA)
			w.pass()
			w.mirror("fedora", "CLAUDE.md", "# Keep\nKept.\n")
			w.mirror("windows", "CLAUDE.md", "# Keep\nKept.\n\n"+wordingB)
			w.want(ruleX, "ask text_differs")
			w.show()
			return w
		}
		w := texts(t)
		w.decide(ruleX, DecisionDeclined)
		w.notListed(ruleX)

		// The user chose the removal: not while the item is here.
		w = texts(t)
		choice := []Choice{{ID: ruleX + "@fedora", Decision: DecisionMerged}}
		if res := w.decideMany(choice, DecideOptions{}); !reflect.DeepEqual(res.StillHere, []string{ruleX}) || res.Records != 0 {
			t.Errorf("while it is here: %+v", res)
		}
		w.local("CLAUDE.md", "# Keep\nKept.\n")
		w.pass()
		if res := w.decideMany(choice, DecideOptions{}); len(res.Items) != 1 || !reflect.DeepEqual(res.Items[0].Settled, []string{"windows"}) {
			t.Errorf("after the removal: %+v", res)
		}
		w.notListed(ruleX)
	})
}

// Every kind: the versions of two Linux hosts, or of a Linux and a Windows
// host, are one question, and one answer leaves nothing to ask.
func TestVersionsOfEveryKind(t *testing.T) {
	put := map[string]func(w *world, host, v string){
		"claude_md:rule-x": func(w *world, h, v string) { w.mirror(h, "CLAUDE.md", "# Rule X\nWording "+v+".\n") },
		"rule:style.md":    func(w *world, h, v string) { w.mirror(h, "rules/style.md", "Wording "+v+".\n") },
		"setting:worktree": func(w *world, h, v string) { w.settings(h, obj{"worktree": obj{"baseRef": v}}) },
		"skill:pages":      func(w *world, h, v string) { w.skill(h, "pages", "Counts pages.", map[string]string{"run.py": v}) },
		"agent:sorter.md":  func(w *world, h, v string) { w.mirror(h, "agents/sorter.md", "Sorts by "+v+".\n") },
		"command:pack.md":  func(w *world, h, v string) { w.mirror(h, "commands/pack.md", "Packs by "+v+".\n") },
		"mcp:flatbed":      func(w *world, h, v string) { w.mcp(h, obj{"flatbed": obj{"command": "uvx", "args": arr{v}}}, nil) },
		"hook_script:a.py": func(w *world, h, v string) { w.mirror(h, "hooks/a.py", "print('"+v+"')\n") },
	}
	for id, add := range put {
		for _, other := range []string{"fedora-root", "windows"} {
			for _, decision := range []string{DecisionDeclined, DecisionMerged} {
				w := newWorld(t)
				add(w, "fedora", "weight")
				if other == "windows" {
					add(w, other, `C:\\Windows\\Temp\\size`)
				} else {
					add(w, other, "size")
				}
				w.show()
				it := w.find(id)
				if other == "windows" && it.Kind == KindHookScript {
					// Made for Windows: hidden there, and no part of the question.
					if len(it.Versions()) != 0 {
						t.Errorf("%s: versions = %+v", id, it.Versions())
					}
				} else if len(it.Versions()) != 1 || it.Variants[0].Diff == "" && it.Variants[0].Files == "" {
					t.Errorf("%s, %s: versions = %+v", id, other, it.Variants)
				}
				if decision == DecisionMerged {
					w.decide(id+"@"+other, decision)
				} else {
					w.decide(id, decision)
				}
				if sum := w.summary(); sum.Total != 0 || sum.Info != 0 {
					t.Errorf("%s, %s, %s: summary = %+v", id, other, decision, sum)
				}
			}
		}
	}
}

func TestBriefDiff(t *testing.T) {
	long := strings.Repeat("the same words ", 10)
	got := BriefDiff("@@ -1 +1 @@\n context\n-" + long + "one " + long + "\n+" + long + "two " + long + "\n")
	want := "@@ -1 +1 @@\n context\n-…same words the same words the same words one the same words the same words the same wor…\n+…same words the same words the same words two the same words the same words the same wor…\n"
	if len([]rune(got)) > 260 || !strings.Contains(got, "words one the") || !strings.Contains(got, "words two the") || strings.Count(got, "…") != 4 {
		t.Errorf("got  %q\nlike %q", got, want)
	}
	if same := "-short a\n+short b\n-only gone"; BriefDiff(same) != same {
		t.Errorf("short lines were changed: %q", BriefDiff(same))
	}
}

// Without a list before it, a decision covers the version that speaks for the
// item, as it did in earlier versions.
func TestDeclineCoversOnlyTheTextShown(t *testing.T) {
	w := newWorld(t)
	w.mirror("fedora", "CLAUDE.md", "# Rule X\nAlways use the first wording.\n")
	w.mirror("windows", "CLAUDE.md", "# Rule X\nNever do what the other text says.\n")
	it := w.want("claude_md:rule-x", "ask text_new")
	if it.Source != "fedora" || len(it.Variants) != 1 || it.Variants[0].Host != "windows" {
		t.Fatalf("item = %+v", it)
	}
	if strings.Contains(w.find("claude_md:rule-x").Theirs, "Never do") {
		t.Fatal("the text of the other version stands as the text of this one")
	}
	w.decide("claude_md:rule-x", DecisionDeclined)
	if d, ok := decisionOf(t, w, "claude_md:rule-x@fedora"); !ok || d.Decision != DecisionDeclined {
		t.Errorf("the text that was shown: %+v", d)
	}
	if d, ok := decisionOf(t, w, "claude_md:rule-x@windows"); ok {
		t.Errorf("a text the user never saw was recorded: %+v", d)
	}
	// The other text is asked on its own.
	it = w.want("claude_md:rule-x", "ask text_new")
	if it.Source != "windows" || !strings.Contains(w.find("claude_md:rule-x").Theirs, "Never do") {
		t.Errorf("after the decline: %+v", it)
	}
	if sum := w.summary(); sum.Total != 1 {
		t.Errorf("summary = %+v", sum)
	}
}

// Left for later decides nothing, so it covers every version: the item
// stays one line, marked as left for later.
func TestLaterCoversEveryVersion(t *testing.T) {
	w := newWorld(t)
	w.mirror("fedora", "CLAUDE.md", "# Rule X\nAlways use the first wording.\n")
	w.mirror("windows", "CLAUDE.md", "# Rule X\nNever do what the other text says.\n")
	w.decide("claude_md:rule-x", DecisionLater)
	if got := w.decisionKeys(); !reflect.DeepEqual(got, []string{"claude_md:rule-x@fedora", "claude_md:rule-x@windows"}) {
		t.Errorf("decision keys = %v", got)
	}
	it := w.want("claude_md:rule-x", "ask text_new")
	if it.Source != "fedora" || !contains(it.Flags, FlagLater) {
		t.Errorf("item = %+v", it)
	}
	if sum := w.summary(); sum.Total != 0 || sum.Later != 1 {
		t.Errorf("summary = %+v", sum)
	}
}

// What is not text and was declined is not asked again because another host
// has another version of it: that version is one line of information.
func TestDeclinedItemWithAnotherVersionIsInformation(t *testing.T) {
	w := newWorld(t)
	w.skill("fedora", "gauge", "Reads the queue.", nil)
	w.settings("fedora", obj{"hooks": obj{
		"PreToolUse": arr{hook("*", "python3 ~/.claude/skills/gauge/run.py", 5)},
		"Stop":       arr{hook("", "python3 ~/.claude/skills/gauge/run.py stop", 5)},
	}})
	w.skill("fedora-root", "gauge", "Reads the queue. Root edition.", nil)
	w.settings("fedora-root", obj{"hooks": obj{
		"PreToolUse":   arr{hook("*", "python3 /root/.claude/skills/gauge/run.py", 5)},
		"SessionStart": arr{hook("", "python3 /root/.claude/skills/gauge/run.py start", 5)},
		"PreCompact":   arr{hook("", "python3 /root/.claude/skills/gauge/run.py save", 5)},
	}})
	it := w.want("skill:gauge", "ask new")
	// The parts of the other version are listed with that version.
	if it.Source != "fedora" || len(it.Parts) != 2 || len(it.Variants) != 1 {
		t.Fatalf("item: source %s, parts %v, variants %v", it.Source, partIDs(it), it.Variants)
	}
	for _, p := range it.Parts {
		if p.Source != "fedora" {
			t.Errorf("part %s comes from %s", p.ID, p.Source)
		}
	}
	w.decide("skill:gauge", DecisionDeclined)
	for key := range mustLoadDecisions(t, w.env) {
		if strings.HasSuffix(key, "@fedora-root") {
			t.Errorf("%s was recorded; that version was not shown", key)
		}
	}
	if got := len(w.decisionKeys()); got != 3 {
		t.Errorf("%d records, want the skill and its 2 hooks: %v", got, w.decisionKeys())
	}
	it = w.want("skill:gauge", "info declined_changed")
	if it.Why != "declined on 2026-12-19; fedora-root has another version" || len(it.Parts) != 3 {
		t.Errorf("the other version: %q with %d parts", it.Why, len(it.Parts))
	}
	if sum := w.summary(); sum.Total != 0 || sum.Info != 1 {
		t.Errorf("summary = %+v", sum)
	}
}

// Merged is recorded for the version that was taken, never for another one.
// The host that has the other version reads the mirrored decisions and must
// not conclude that its own text was taken and adapted.
func TestMergeIsNotRecordedForAnotherVersion(t *testing.T) {
	// alpha (here: debian) has no Rule X; beta (fedora) and gamma (windows)
	// each have one, with different text.
	w := newWorld(t)
	w.mirror("fedora", "CLAUDE.md", "# Rule X\nAlways use the first wording.\n")
	w.mirror("windows", "CLAUDE.md", "# Rule X\nNever do what the other text says.\n")
	w.want("claude_md:rule-x", "ask text_new")
	// The session brings fedora's text here in its own words and records it.
	adapted := "# Rule X\nAlways use the first wording, as this host spells it.\n"
	w.local("CLAUDE.md", adapted)
	w.decide("claude_md:rule-x", DecisionMerged)
	if got := w.decisionKeys(); !reflect.DeepEqual(got, []string{"claude_md:rule-x@fedora"}) {
		t.Fatalf("decision keys = %v, want only the version that was taken", got)
	}
	// The other text differs from the one here now: it is its own question.
	if it := w.want("claude_md:rule-x", "ask text_differs"); it.Source != "windows" {
		t.Errorf("the other version after the merge: %+v", it)
	}
	alphaDecisions, err := os.ReadFile(filepath.Join(w.env.StateDir, "decisions.json"))
	if err != nil {
		t.Fatal(err)
	}

	// gamma reads alpha's mirror: its own Rule X against alpha's, with
	// alpha's decisions next to it.
	g := newWorld(t)
	g.env.Host = "windows"
	g.hostInfo("debian", "linux", "u", "/home/u")
	g.local("CLAUDE.md", "# Rule X\nNever do what the other text says.\n")
	g.mirror("debian", "CLAUDE.md", adapted)
	writeFile(t, filepath.Join(g.share, "hosts", "debian", "state", "decisions.json"), string(alphaDecisions))
	var fromDebian *Item
	for _, it := range g.diff(Filter{Hosts: []string{"debian"}}) {
		if it.ID == "claude_md:rule-x" {
			it := it
			fromDebian = &it
		}
	}
	if fromDebian == nil || disp(*fromDebian) != "ask text_differs" {
		t.Fatalf("gamma sees alpha's Rule X as %+v; want a question, not %q", fromDebian, ReasonAdaptedThere)
	}
	var bl struct {
		Pairs map[string]json.RawMessage `json:"pairs"`
	}
	if data, err := os.ReadFile(filepath.Join(g.env.StateDir, "baseline.json")); err == nil {
		if err := json.Unmarshal(data, &bl); err != nil {
			t.Fatal(err)
		}
	}
	if _, settled := bl.Pairs["claude_md:rule-x@debian"]; settled {
		t.Error("gamma settled a pair with alpha for a text the two never shared")
	}
}

// The entries that several hosts would add to one list are one item: every
// entry is shown once, a decline records for each host the entries it
// offered, and "merged" is not written for a host whose entries are not all
// here.
func TestListAdditionsOfSeveralHosts(t *testing.T) {
	list := func(names ...string) arr {
		var out arr
		for _, n := range names {
			out = append(out, obj{"serverName": n})
		}
		return out
	}
	setup := func(t *testing.T) *world {
		w := newWorld(t)
		w.settings("", obj{"deniedServers": list("a", "b", "c")})
		w.settings("fedora", obj{"deniedServers": list("a", "x", "y")})
		w.settings("windows", obj{"deniedServers": list("a", "z", "x")})
		return w
	}
	names := func(adds string) []string {
		var got []map[string]string
		if err := json.Unmarshal([]byte(adds), &got); err != nil {
			t.Fatalf("adds is not a list: %v\n%s", err, adds)
		}
		var out []string
		for _, e := range got {
			out = append(out, e["serverName"])
		}
		return out
	}

	t.Run("one item with every entry", func(t *testing.T) {
		w := setup(t)
		it := w.want("setting:deniedServers", "ask adds_entries")
		if got := names(it.Adds); !reflect.DeepEqual(got, []string{"x", "y", "z"}) {
			t.Errorf("adds = %v, want x, y and z, each once", got)
		}
		if !reflect.DeepEqual(it.Sources, []string{"fedora", "windows"}) || len(it.Variants) != 0 {
			t.Errorf("sources %v, variants %v", it.Sources, it.Variants)
		}
		if it.Summary != "adds 3 entries to deniedServers; nothing here is removed" || !strings.Contains(it.Note, "2 entries from fedora, 2 entries from windows") {
			t.Errorf("summary %q, note %q", it.Summary, it.Note)
		}
	})
	t.Run("merged only where every entry is here", func(t *testing.T) {
		w := setup(t)
		// Only fedora's entries are applied.
		w.settings("", obj{"deniedServers": list("a", "b", "c", "x", "y")})
		res, err := DecideMany(w.env, []Choice{{ID: "setting:deniedServers", Decision: DecisionMerged}}, DecideOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(res.Incomplete, []string{"setting:deniedServers"}) {
			t.Errorf("incomplete = %v", res.Incomplete)
		}
		if d, ok := decisionOf(t, w, "setting:deniedServers@windows"); ok {
			t.Errorf("windows was recorded although its entry z is not here: %+v", d)
		}
		// Entry z is still offered, and fedora's list, which has nothing
		// left to add, is not named as another version.
		it := w.want("setting:deniedServers", "ask adds_entries")
		if got := names(it.Adds); !reflect.DeepEqual(got, []string{"z"}) || !reflect.DeepEqual(it.Sources, []string{"windows"}) || len(it.Variants) != 0 {
			t.Errorf("after the partial merge: adds %v from %v, variants %v", got, it.Sources, it.Variants)
		}
		// With z here too, the item is recorded and gone.
		w.settings("", obj{"deniedServers": list("a", "b", "c", "x", "y", "z")})
		res, err = DecideMany(w.env, []Choice{{ID: "setting:deniedServers", Decision: DecisionMerged}}, DecideOptions{})
		if err != nil || len(res.Incomplete) != 0 || len(res.Items) != 1 {
			t.Errorf("after the full merge: %+v, %v", res, err)
		}
		w.notListed("setting:deniedServers")
	})
	t.Run("nothing applied, nothing recorded as merged", func(t *testing.T) {
		w := setup(t)
		res, err := DecideMany(w.env, []Choice{{ID: "setting:deniedServers", Decision: DecisionMerged}}, DecideOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Items) != 0 || res.Records != 0 || !reflect.DeepEqual(res.Incomplete, []string{"setting:deniedServers"}) {
			t.Errorf("result = %+v", res)
		}
		w.want("setting:deniedServers", "ask adds_entries")
	})
	t.Run("declined: each host keeps the entries it offered", func(t *testing.T) {
		w := setup(t)
		w.decide("setting:deniedServers", DecisionDeclined)
		fed, _ := decisionOf(t, w, "setting:deniedServers@fedora")
		win, _ := decisionOf(t, w, "setting:deniedServers@windows")
		if len(fed.Elems) != 2 || len(win.Elems) != 2 {
			t.Errorf("elems: fedora %v, windows %v", fed.Elems, win.Elems)
		}
		w.notListed("setting:deniedServers")
		// A new entry on windows is offered alone.
		w.settings("windows", obj{"deniedServers": list("a", "z", "x", "q")})
		if got := names(w.want("setting:deniedServers", "ask adds_entries").Adds); !reflect.DeepEqual(got, []string{"q"}) {
			t.Errorf("after the decline: adds %v, want only q", got)
		}
	})
}

// The members that several hosts would add to a setting that is compared
// member by member are one item too. A host whose member has another value
// than the one shown stays another version, and is not recorded.
func TestMemberAdditionsOfSeveralHosts(t *testing.T) {
	w := newWorld(t)
	w.settings("", obj{"modelSettings": obj{"a": obj{"effort": "high"}}})
	w.settings("fedora", obj{"modelSettings": obj{"a": obj{"effort": "low"}, "b": obj{"effort": "low"}, "c": obj{"effort": "low"}}})
	w.settings("windows", obj{"modelSettings": obj{"c": obj{"effort": "low"}, "d": obj{"effort": "max"}}})
	w.settings("fedora-root", obj{"modelSettings": obj{"b": obj{"effort": "other"}}})
	it := w.want("setting:modelSettings", "ask adds_entries")
	var members map[string]any
	if err := json.Unmarshal([]byte(it.Adds), &members); err != nil {
		t.Fatal(err)
	}
	if len(members) != 3 || members["b"] == nil || members["c"] == nil || members["d"] == nil {
		t.Errorf("adds = %s, want the members b, c and d", it.Adds)
	}
	if !reflect.DeepEqual(it.Sources, []string{"fedora", "windows"}) || len(it.Variants) != 1 || it.Variants[0].Host != "fedora-root" {
		t.Errorf("sources %v, variants %+v", it.Sources, it.Variants)
	}
	if d := w.find("setting:modelSettings").Variants[0].Diff; !strings.Contains(d, "other") || strings.Contains(d, "high") {
		t.Errorf("the versions are compared by what they add: %q", d)
	}
	w.decide("setting:modelSettings", DecisionDeclined)
	if got := w.decisionKeys(); !reflect.DeepEqual(got, []string{"setting:modelSettings@fedora", "setting:modelSettings@windows"}) {
		t.Errorf("decision keys = %v; the value of fedora-root was not shown", got)
	}
	// What fedora-root would add is offered on its own.
	it = w.want("setting:modelSettings", "ask adds_entries")
	if !reflect.DeepEqual(it.Sources, []string{"fedora-root"}) || !strings.Contains(it.Adds, "other") {
		t.Errorf("after the decline: %v, %s", it.Sources, it.Adds)
	}
}

// Seen together, the additions of every host are answered together. A list
// that arrives after that is not.
func TestAdditionsThatWereShown(t *testing.T) {
	setup := func(t *testing.T) *world {
		w := newWorld(t)
		w.settings("", obj{"modelSettings": obj{"a": obj{"effort": "high"}}, "names": arr{"a"}})
		w.settings("fedora", obj{"modelSettings": obj{"b": obj{"effort": "low"}}, "names": arr{"b"}})
		w.settings("fedora-root", obj{"modelSettings": obj{"b": obj{"effort": "other"}}, "names": arr{"c"}})
		w.show()
		return w
	}
	const members, names = "setting:modelSettings", "setting:names"
	w := setup(t)
	w.settings("windows", obj{"names": arr{"d"}})
	w.decide(names, DecisionDeclined)
	if it := w.want(names, "ask adds_entries"); strings.Contains(it.Adds, `"b"`) || strings.Contains(it.Adds, `"c"`) || !strings.Contains(it.Adds, `"d"`) {
		t.Errorf("adds = %s", it.Adds)
	}
	w.decide(members, DecisionDeclined)
	w.notListed(members)

	w = setup(t)
	w.settings("", obj{"modelSettings": obj{"a": obj{"effort": "high"}, "b": obj{"effort": "low"}}, "names": arr{"a", "b", "c"}})
	res := w.decideMany([]Choice{{ID: members, Decision: DecisionMerged}, {ID: names, Decision: DecisionMerged}}, DecideOptions{})
	if len(res.Items) != 2 || len(res.Incomplete) != 0 {
		t.Errorf("result = %+v", res)
	}
	if sum := w.summary(); sum.Total != 0 {
		t.Errorf("summary = %+v", sum)
	}
}
