package app

import (
	"encoding/json"
	"strings"
	"testing"
)

// Every tool has a title and all four hints, as they are written down here: a
// new tool needs a line, and a tool that learns to write must change its own.
func TestToolHints(t *testing.T) {
	want := map[string]string{ // read-only, destructive, idempotent
		"status": "r-i", "diff": "r-i", "search": "r-i", "sessions": "r-i", "transcript": "r-i", "tools": "r-i",
		"sync": "-di", "decide": "-di", "remember": "-di", "tool_save": "-di",
		"handoff": "---", "inbox": "-d-",
	}
	flag := func(on any, letter string) string {
		if on == true {
			return letter
		}
		return "-"
	}
	for _, d := range Tools() {
		data, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		var sent struct {
			Title       string
			Annotations map[string]any
		}
		if err := json.Unmarshal(data, &sent); err != nil {
			t.Fatal(err)
		}
		a := sent.Annotations
		if got := flag(a["readOnlyHint"], "r") + flag(a["destructiveHint"], "d") + flag(a["idempotentHint"], "i"); got != want[d.Name] {
			t.Errorf("%s: hints %s, want %s", d.Name, got, want[d.Name])
		}
		if len(a) != 4 || a["openWorldHint"] != false {
			t.Errorf("%s: annotations %v, want four hints and a closed world", d.Name, a)
		}
		if sent.Title == "" || strings.Contains(sent.Title, "_") {
			t.Errorf("%s: title %q", d.Name, sent.Title)
		}
		delete(want, d.Name)
	}
	for name := range want {
		t.Errorf("there is no tool %s", name)
	}
}

// The names before 1.4.0 still work, and nothing lists them.
func TestFormerToolNames(t *testing.T) {
	f := newFixture(t, true)
	for _, d := range Tools() {
		args := map[string]any{"no-such-argument": true}
		_, err := f.call("exchange_"+d.Name, args)
		if err == nil || !strings.Contains(err.Error(), "for "+d.Name+";") {
			t.Errorf("exchange_%s = %v, want the tool %s", d.Name, err, d.Name)
		}
	}
	_, err := f.call("exchange_nope", nil)
	if err == nil || !strings.Contains(err.Error(), "the tools are: status, sync") || strings.Contains(err.Error(), "exchange_sync") {
		t.Errorf("unknown tool = %v", err)
	}
	if _, err := f.call("exchange_exchange_status", nil); err == nil {
		t.Error("the prefix counts twice")
	}
}
