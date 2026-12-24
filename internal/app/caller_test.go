package app

import (
	"regexp"
	"testing"
)

func TestCallHints(t *testing.T) {
	for _, tc := range []struct {
		tool          string
		kv            []string
		mcp, terminal string
	}{
		{"diff", []string{"item", "<id>"}, "diff item=<id>", "claude-exchange diff ID"},
		{"diff", []string{"kind", "memory", "include_decided", "true", "page", "2"},
			"diff kind=memory include_decided=true page=2", "claude-exchange diff --kind memory --include-decided --page 2"},
		{"decide", []string{"kind", "memory", "merged", "[ids you saved]", "rest", "declined"},
			"decide kind=memory merged=[ids you saved] rest=declined", "claude-exchange decide --kind memory --merged ID,ID --rest declined"},
		{"handoff", []string{"action", "show", "id", "<id>"}, "handoff action=show id=<id>", "claude-exchange handoff show ID"},
		{"tool_save", []string{"name", "x"}, "tool_save name=x", "claude-exchange tool-save --name x"},
		{"transcript", []string{"host", "h", "session", "s", "grep", "it's here"},
			`transcript host=h session=s grep="it's here"`, `claude-exchange transcript --host h s --grep 'it'\''s here'`},
	} {
		if got := fromMCP.call(tc.tool, tc.kv...); got != tc.mcp {
			t.Errorf("MCP: %q, want %q", got, tc.mcp)
		}
		if got := fromTerminal.call(tc.tool, tc.kv...); got != tc.terminal {
			t.Errorf("terminal: %q, want %q", got, tc.terminal)
		}
	}
}

// What the command line prints names commands that the command line takes.
func TestTerminalOutputHasNoToolSyntax(t *testing.T) {
	f := newReviewWorld(t).fixture
	if _, err := f.call("handoff", map[string]any{"action": "create", "title": "T", "body": "B"}); err != nil {
		t.Fatal(err)
	}
	toolSyntax := regexp.MustCompile(`\b(show|item|kind|host|page|action|id|name|rest|merged|dismiss_info|session|grep|regex|in)=`)
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"status", nil},
		{"diff", nil},
		{"diff", map[string]any{"show": "all"}},
		{"diff", map[string]any{"kind": "memory"}},
		{"handoff", map[string]any{"action": "list"}},
		{"inbox", map[string]any{"action": "list"}},
		{"search", map[string]any{"query": "zzz-nothing"}},
	} {
		out, err := CallFromTerminal(f.env(), tc.tool, tc.args)
		if err != nil {
			t.Fatalf("%s: %v", tc.tool, err)
		}
		if m := toolSyntax.FindString(out); m != "" {
			t.Errorf("%s %v prints %q:\n%s", tc.tool, tc.args, m, out)
		}
	}
	out, err := CallFromTerminal(f.env(), "diff", nil)
	if err != nil {
		t.Fatal(err)
	}
	wantContains(t, out, "show with --show all.", "claude-exchange diff ID", "--kind memory")
}
