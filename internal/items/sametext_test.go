package items

import (
	"reflect"
	"testing"
)

// The same text under two headings on two hosts is one question, and one
// decision records both.
func TestSameTextUnderTwoHeadingsIsOneItem(t *testing.T) {
	const body = "\nBefore installing any skill, run the review skill on it and follow its verdict.\n"
	w := newWorld(t)
	w.mirror("fedora", "CLAUDE.md", "# kitchen scale\n"+body)
	w.mirror("windows", "CLAUDE.md", "# kitchen scale rules\n"+body+"\n# Another rule\n\nKeep notes short.\n")
	w.mirror("windows", "rules/style.md", "Write plainly.\n")
	w.mirror("fedora", "rules/plain-style.md", "Write plainly.\n")

	it := w.want("claude_md:kitchen-scale", "ask text_new")
	if !reflect.DeepEqual(it.Sources, []string{"fedora", "windows"}) || len(it.Variants) != 0 {
		t.Errorf("sources %v, variants %v", it.Sources, it.Variants)
	}
	if also, ok := flag(it, FlagAlsoAs); !ok || also != "windows: kitchen scale rules" {
		t.Errorf("flags = %v", it.Flags)
	}
	w.notListed("claude_md:kitchen-scale-rules", "rule:style.md")
	if rule := w.want("rule:plain-style.md", "ask text_new"); !reflect.DeepEqual(rule.Sources, []string{"fedora", "windows"}) {
		t.Errorf("rule sources = %v", rule.Sources)
	}
	if sum := w.summary(); sum.Total != 3 || sum.Folded != 2 {
		t.Errorf("summary = %+v, want 3 items to review and 2 further copies", sum)
	}
	// The other id still finds the item.
	if got := w.find("claude_md:kitchen-scale-rules"); got.ID != "claude_md:kitchen-scale" {
		t.Errorf("found %s by the other heading", got.ID)
	}

	w.decide("claude_md:kitchen-scale-rules", DecisionDeclined)
	if got := w.decisionKeys(); !reflect.DeepEqual(got, []string{"claude_md:kitchen-scale-rules@windows", "claude_md:kitchen-scale@fedora"}) {
		t.Errorf("decision keys = %v", got)
	}
	w.notListed("claude_md:kitchen-scale", "claude_md:kitchen-scale-rules")
	// The same text under a third heading on a third host was decided.
	w.mirror("fedora-root", "CLAUDE.md", "# Weights\n"+body)
	w.notListed("claude_md:gate-for-extensions")
	if sum := w.summary(); sum.Total != 2 {
		t.Errorf("after the decline: %+v", sum)
	}
}
