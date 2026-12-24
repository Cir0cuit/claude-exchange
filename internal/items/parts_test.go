package items

import (
	"strings"
	"testing"
)

// A decision that names a part is not recorded: it would decide the whole
// item, which the user was never asked about under that name.
func TestDecisionThatNamesAPartIsNotRecorded(t *testing.T) {
	w := newWorld(t)
	w.reviewWorld()
	skill := w.want("skill:gauge", "ask new")
	if len(skill.Parts) != 3 {
		t.Fatalf("parts of the skill: %v", partIDs(skill))
	}

	// Alone: nothing is recorded, and the error names the item to decide.
	for _, decision := range []string{DecisionDeclined, DecisionMerged, DecisionLater} {
		res, err := DecideMany(w.env, []Choice{{ID: "setting:statusLine", Decision: decision}}, DecideOptions{})
		if err == nil || !strings.Contains(err.Error(), "setting:statusLine comes with skill:gauge and is decided with it: name skill:gauge") {
			t.Errorf("%s by the id of a part: %v", decision, err)
		}
		if len(res.Parts) != 1 || res.Parts[0] != (PartNamed{ID: "setting:statusLine", Head: "skill:gauge"}) {
			t.Errorf("%s: Parts = %+v", decision, res.Parts)
		}
	}
	if keys := w.decisionKeys(); len(keys) != 0 {
		t.Fatalf("recorded: %v", keys)
	}
	w.want("skill:gauge", "ask new")

	// With its item and another answer: the item's answer is recorded, the
	// answer for the part is reported, in whatever order they are named.
	res := w.decideMany([]Choice{
		{ID: "setting:statusLine", Decision: DecisionDeclined},
		{ID: "skill:gauge", Decision: DecisionLater},
		{ID: "agent:dither-helper.md", Decision: DecisionDeclined},
	}, DecideOptions{})
	if got := recordedIDs(res); strings.Join(got, " ") != "skill:gauge=later" {
		t.Errorf("recorded %v, want only the skill", got)
	}
	want := []PartNamed{{ID: "setting:statusLine", Head: "skill:gauge"}, {ID: "agent:dither-helper.md", Head: "skill:dither"}}
	if len(res.Parts) != 2 || res.Parts[0] != want[0] || res.Parts[1] != want[1] {
		t.Errorf("Parts = %+v, want %+v", res.Parts, want)
	}
	all := mustLoadDecisions(t, w.env)
	for key, d := range all {
		if d.Decision != DecisionLater {
			t.Errorf("%s was recorded as %s", key, d.Decision)
		}
	}
	if _, ok := all["skill:dither@windows"]; ok {
		t.Error("the skill of the named agent was recorded")
	}
	if got := PartsSentence(res.Parts); got != "setting:statusLine comes with skill:gauge, agent:dither-helper.md comes with skill:dither. "+
		"A part is decided with the item it comes with: name skill:gauge and skill:dither" {
		t.Errorf("sentence = %q", got)
	}
}

// What names the same change under another id still decides the item: the
// setting that switches a plugin on, and the same hook under a second event.
func TestSameChangeUnderAnotherIDDecidesTheItem(t *testing.T) {
	w := newWorld(t)
	w.reviewWorld()
	res := w.decideMany([]Choice{{ID: "setting:enabledPlugins.tool@market", Decision: DecisionDeclined}}, DecideOptions{})
	if got := recordedIDs(res); strings.Join(got, " ") != "plugin:tool@market=declined" || len(res.Parts) != 0 {
		t.Errorf("recorded %v, parts %+v", got, res.Parts)
	}

	w = newWorld(t)
	same := hook("", "node save-state.js", 5)
	w.settings("fedora", obj{"hooks": obj{"Stop": arr{same}, "PreCompact": arr{same}}})
	var head Item
	for id, it := range w.top() {
		if strings.HasPrefix(id, "setting:hooks.") {
			head = it
		}
	}
	if len(head.Parts) != 1 {
		t.Fatalf("the hook under two events: %+v", head)
	}
	res = w.decideMany([]Choice{{ID: head.Parts[0].ID, Decision: DecisionDeclined}}, DecideOptions{})
	if len(res.Items) != 1 || res.Items[0].ID != head.ID || len(res.Parts) != 0 {
		t.Errorf("deciding by the other event: %+v", res)
	}
}
