package items

import (
	"reflect"
	"strings"
	"testing"
)

// A hook's id holds the hash of its content, so an edited hook has a new
// id. A decline is found again by what the hook does: after an edit the
// hook is one line of information, never a new question.
func TestDeclinedHookStaysDeclinedAfterAnEdit(t *testing.T) {
	w := newWorld(t)
	set := func(timeout int, extra string) string {
		w.settings("fedora", obj{"hooks": obj{"Stop": arr{obj{"hooks": arr{obj{"type": "command", "command": "notify-send done" + extra, "timeout": timeout}}}}}})
		for id := range w.top() {
			if strings.HasPrefix(id, "setting:hooks.Stop.") {
				return id
			}
		}
		t.Fatal("the hook is not listed")
		return ""
	}
	first := set(5, "")
	w.want(first, "ask new")
	w.decide(first, DecisionDeclined)
	w.notListed(first)
	if d := mustLoadDecisions(t, w.env)[first+"@fedora"]; d.Hook == "" {
		t.Fatalf("the decision does not name what the hook does: %+v", d)
	}

	// Only its time limit changes: a new id, the same hook.
	second := set(10, "")
	if second == first {
		t.Fatal("the edited hook kept its id; the fixture does not test what it should")
	}
	it := w.want(second, "info declined_changed")
	if it.Why != "declined on 2026-12-19; changed on fedora since" {
		t.Errorf("sentence = %q", it.Why)
	}
	if sum := w.summary(); sum.Total != 0 || sum.Info != 1 {
		t.Errorf("summary = %+v", sum)
	}
	// Noted as seen, it is not mentioned again; the next edit is one line
	// of information again.
	if res := w.decideMany(nil, DecideOptions{DismissInfo: true}); !reflect.DeepEqual(res.InfoNoted, []string{second}) {
		t.Fatalf("noted: %v", res.InfoNoted)
	}
	w.notListed(second)
	third := set(20, "")
	w.want(third, "info declined_changed")

	// A hook that runs something else is another hook: it is asked.
	other := set(20, " --loud")
	w.want(other, "ask new")
}

// One hook that a host has set under several events is one item that names
// the events, and one decision records every entry.
func TestSameHookUnderSeveralEventsIsOneItem(t *testing.T) {
	w := newWorld(t)
	h := obj{"hooks": arr{obj{"type": "command", "command": "histtool hook claude-code"}}}
	w.settings("fedora", obj{"hooks": obj{"PreToolUse": arr{h}, "PostToolUse": arr{h}, "PostToolUseFailure": arr{h}, "Stop": arr{hook("", "other-tool done", 5)}}})
	var heads []Item
	for id, it := range w.top() {
		if strings.HasPrefix(id, "setting:hooks.") {
			heads = append(heads, it)
		}
	}
	if len(heads) != 2 {
		t.Fatalf("%d hook items, want 2 (one for the three events, one for the other hook): %v", len(heads), ids(w.diff(Filter{})))
	}
	var it Item
	for _, h := range heads {
		if len(h.Parts) > 0 {
			it = h
		}
	}
	if disp(it) != "ask new" || !strings.HasPrefix(it.ID, "setting:hooks.PostToolUse.") || len(it.Parts) != 2 ||
		it.Summary != "new hook PostToolUse, PostToolUseFailure and PreToolUse" {
		t.Fatalf("item = %s %q (%s) with parts %v", it.ID, it.Summary, disp(it), partIDs(it))
	}
	if sum := w.summary(); sum.Total != 2 || sum.Parts != 2 {
		t.Errorf("summary = %+v", sum)
	}
	// Deciding by the id of any of the three records all three.
	w.decide(it.Parts[1].ID, DecisionDeclined)
	if got := w.decisionKeys(); len(got) != 3 {
		t.Errorf("decision keys = %v, want the three entries", got)
	}
	if left := w.summary(); left.Total != 1 {
		t.Errorf("after the decline: %+v", left)
	}
}

// A hook that runs a file of a skill follows that skill, also when the
// skill is here in another version: the skill's installer or update brings
// it, so it is no question of its own.
func TestHooksFollowASkillThatIsHere(t *testing.T) {
	w := newWorld(t)
	run := "python3 " + w.home + "/.claude/skills/gauge/scripts/gauge.py"
	w.local("skills/gauge/SKILL.md", "---\nname: gauge\ndescription: Queue gauge.\nversion: 1.0\n---\nGauge.\n")
	w.mirror("fedora", "skills/gauge/SKILL.md", "---\nname: gauge\ndescription: Queue gauge.\nversion: 2.0\n---\nGauge.\n")
	w.settings("", obj{"hooks": obj{"PreToolUse": arr{hook("*", run, 5)}}})
	w.settings("fedora", obj{"hooks": obj{
		"PreToolUse":   arr{hook("*", run, 5)},
		"PreCompact":   arr{hook("", run+" save", 5)},
		"SessionStart": arr{hook("resume", run+" inject", 5)},
	}})
	it := w.want("skill:gauge", "info newer_there")
	if len(it.Parts) != 2 {
		t.Errorf("parts = %v, want the two hooks that are not set here", partIDs(it))
	}
	for id, other := range w.top() {
		if strings.HasPrefix(id, "setting:hooks.") {
			t.Errorf("%s is listed on its own (%s)", id, disp(other))
		}
	}
	if sum := w.summary(); sum.Total != 0 || sum.Info != 1 || sum.Parts != 2 {
		t.Errorf("summary = %+v", sum)
	}
	// With the same version here, the skill is no difference and a hook
	// that is missing here is judged on its own, as before.
	w.local("skills/gauge/SKILL.md", "---\nname: gauge\ndescription: Queue gauge.\nversion: 2.0\n---\nGauge.\n")
	asks := 0
	for id, other := range w.top() {
		if strings.HasPrefix(id, "setting:hooks.") && other.Disposition == DispAsk {
			asks++
		}
	}
	if asks != 2 {
		t.Errorf("%d hooks asked with the skill equal here, want 2", asks)
	}
}
