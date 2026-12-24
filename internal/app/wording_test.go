package app

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/items"
)

// A list that could not be recorded as merged was named: the call does not
// also say that it was not named.
func TestDecideDoesNotCallANamedListNotNamed(t *testing.T) {
	f := newFixture(t, true)
	f.otherHost("windows")
	write(t, filepath.Join(f.claude, "settings.json"), `{"denied": ["a"]}`)
	write(t, filepath.Join(f.share, "hosts", "windows", "claude", "settings.json"), `{"denied": ["a", "x"], "other": 1}`)
	out := f.mustCall("exchange_decide", map[string]any{"merged": []any{"setting:denied"}, "later": []any{"setting:other"}})
	wantContains(t, out, "Not recorded as merged for every host (1): setting:denied.")
	if strings.Contains(out, "Not named") {
		t.Errorf("a named list is called not named:\n%s", out)
	}
}

// The line of information names a hook by its event and matcher, not by the
// hash in its id.
func TestInfoLineNamesHooksByEvent(t *testing.T) {
	f := newFixture(t, true)
	f.otherHost("windows")
	data, err := json.Marshal(obj{
		"hooks": obj{
			"PreCompact":  arr{obj{"hooks": arr{obj{"type": "command", "command": "node save-state.js"}}}},
			"PostToolUse": arr{hookEntry("Bash", "node check.js")},
		},
		"env": obj{"TOOLS": `%USERPROFILE%\tools`},
	})
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(f.share, "hosts", "windows", "claude", "settings.json"), string(data))
	env := f.env()
	env.OS = "linux"
	out, err := Call(env, "exchange_diff", nil)
	if err != nil {
		t.Fatal(err)
	}
	wantContains(t, out, "For information, no decision needed (3): made for another OS only: setting env.TOOLS; "+
		`hooks written on another OS, check that they run here before use: hooks PostToolUse "Bash" (on windows), PreCompact (on windows).`+"\n")
	if strings.Contains(out, "hooks.PostToolUse.") || strings.Contains(out, "hooks.PreCompact.") {
		t.Errorf("the line names a hook by its id:\n%s", out)
	}
}

// A record whose value is null prints nothing about a decision.
func TestNullRecordPrintsNoDecision(t *testing.T) {
	f := newFixture(t, true)
	f.otherHost("windows")
	write(t, filepath.Join(f.share, "hosts", "windows", "claude", "settings.json"), `{"fancy": 1}`)
	write(t, filepath.Join(f.state, "decisions.json"), `{"setting:fancy@windows": null}`)
	out := f.mustCall("exchange_diff", nil)
	wantContains(t, out, "- setting:fancy — new setting fancy = 1 [windows]\n")
	if out = f.mustCall("exchange_diff", map[string]any{"item": "setting:fancy"}); strings.Contains(out, "Last decision") {
		t.Errorf("the detail speaks of a decision:\n%s", out)
	}
}

// The detail finds an item by the id as the list printed it.
func TestItemDetailByThePrintedID(t *testing.T) {
	f := newFixture(t, true)
	f.otherHost("windows")
	evil := "zz\nline two\x1b[2K"
	data, err := json.Marshal(map[string]any{evil: true})
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(f.share, "hosts", "windows", "claude", "settings.json"), string(data))
	shown := items.Printable("setting:" + evil)
	wantContains(t, f.mustCall("exchange_diff", nil), "- "+shown+" — ")
	out := f.mustCall("exchange_diff", map[string]any{"item": shown})
	wantContains(t, out, shown+" — new setting ", "To review: new, not on this host. From windows.\n")
}
