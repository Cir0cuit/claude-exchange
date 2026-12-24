package app

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/items"
)

// MCP, plugin and marketplace items are applied with the claude command,
// never by editing .claude.json or the plugin lists by hand.
func TestDiffDetailApplyCommands(t *testing.T) {
	f := newFixture(t, true)
	f.otherHost("windows")
	write(t, filepath.Join(f.share, "hosts", "windows", "claude.json"),
		`{"mcpServers":{"winpanel":{"type":"stdio","command":"npx","args":["-y","it's"]}},"projects":{"`+filepath.ToSlash(f.root)+`":{"mcpServers":{"proj":{"type":"sse","url":"http://localhost:1"}}}}}`)
	write(t, filepath.Join(f.share, "hosts", "windows", "claude", "plugins", "installed_plugins.json"),
		`{"version":2,"plugins":{"alpha@mkt":[{"scope":"user"}]}}`)
	write(t, filepath.Join(f.share, "hosts", "windows", "claude", "plugins", "known_marketplaces.json"),
		`{"mkt":{"source":{"source":"github","repo":"example/mkt"},"installLocation":"C:/x"}}`)

	out := f.mustCall("exchange_diff", map[string]any{"item": "mcp:winpanel"})
	wantContains(t, out, `Apply with: claude mcp add-json --scope user winpanel '{"type":"stdio","command":"npx","args":["-y","it'\''s"]}'`,
		"never edit .claude.json")
	if strings.Contains(out, "Apply to:") || strings.Contains(out, "normal file tools") {
		t.Errorf("mcp item suggests a file edit:\n%s", out)
	}
	out = f.mustCall("exchange_diff", map[string]any{"item": "mcp:" + core.Slug(filepath.ToSlash(f.root)) + "/proj"})
	wantContains(t, out, "claude mcp add-json --scope local proj", "project's folder")
	out = f.mustCall("exchange_diff", map[string]any{"item": "plugin:alpha@mkt"})
	wantContains(t, out, "Apply with: claude plugin install alpha@mkt", "never edit installed_plugins.json")
	out = f.mustCall("exchange_diff", map[string]any{"item": "marketplace:mkt"})
	wantContains(t, out, "Apply with: claude plugin marketplace add example/mkt")
}

// A name or source from another host never brings its own shell code along.
func TestApplyCommandFromAnotherHost(t *testing.T) {
	market := func(src string) items.Item {
		return items.Item{ID: "marketplace:m", Kind: items.KindMarketplace, Theirs: `{"known_marketplaces":{"source":{"repo":` + strconv.Quote(src) + `}}}`}
	}
	for _, tt := range []struct {
		it      items.Item
		cmd     string
		refused bool
	}{
		{it: items.Item{ID: "mcp:$(touch x)", Kind: items.KindMCP, Theirs: "{}"}, refused: true},
		{it: items.Item{ID: "mcp:a b;c", Kind: items.KindMCP, Theirs: "{}"}, refused: true},
		{it: items.Item{ID: "mcp:-x", Kind: items.KindMCP, Theirs: "{}"}, refused: true},
		{it: items.Item{ID: "mcp:slug/$(x)", Kind: items.KindMCP, Theirs: "{}", Note: "project scope"}, refused: true},
		{it: items.Item{ID: "plugin:a;touch X@m", Kind: items.KindPlugin}, refused: true},
		{it: items.Item{ID: "plugin:a@m", Kind: items.KindPlugin}, cmd: "claude plugin install a@m"},
		{it: market("--help"), refused: true},
		{it: market("x;touch y"), cmd: "claude plugin marketplace add 'x;touch y'"},
		{it: market("https://example.org/a.git"), cmd: "claude plugin marketplace add https://example.org/a.git"},
	} {
		if cmd, unusual := applyCommand(tt.it); cmd != tt.cmd || (unusual != "") != tt.refused {
			t.Errorf("%s: %q, %q", tt.it.ID, cmd, unusual)
		}
	}
}

// Text of another host's host.json is shown without control characters.
func TestHostInfoIsPrintable(t *testing.T) {
	var h core.HostInfo
	if err := h.UnmarshalJSON([]byte(`{"os_pretty":"Fedora\u001b[31m","user":"al\nex"}`)); err != nil {
		t.Fatal(err)
	}
	if got := h.Describe(); got != "Fedora [31m (user al ex)" {
		t.Errorf("Describe = %q", got)
	}
}

// Blocked items say so once and are not counted as pending in the header.
func TestDiffBlockedOnce(t *testing.T) {
	f := newFixture(t, true)
	f.otherHost("windows")
	write(t, filepath.Join(f.share, core.SharedFile), `{"blocked": ["suspect"]}`)
	write(t, filepath.Join(f.share, "hosts", "windows", "claude", "skills", "suspect-x", "SKILL.md"), "---\nname: x\n---\n")
	write(t, filepath.Join(f.share, "hosts", "windows", "claude", "agents", "a.md"), "agent\n")
	out := f.mustCall("exchange_diff", nil)
	wantContains(t, out, "1 to review on fedora (from windows).",
		"For information, no decision needed (1): blocked in exchange.json, do not install: skill suspect-x (remove it on windows).\n")
	if n := strings.Count(strings.ToLower(out), "blocked in exchange.json"); n != 1 {
		t.Errorf("note printed %d times:\n%s", n, out)
	}
	out = f.mustCall("exchange_diff", map[string]any{"item": "skill:suspect-x"})
	if n := strings.Count(strings.ToLower(out), "blocked in exchange.json"); n != 1 {
		t.Errorf("detail prints the note %d times:\n%s", n, out)
	}
	wantContains(t, out, "Blocked in exchange.json: do not install it; remove it on windows. From windows.\n", "Do not install it and do not offer it to the user.")
	if strings.Contains(out, "approved") {
		t.Errorf("the detail of a blocked item talks about approval:\n%s", out)
	}
	// Noted as seen, it is not mentioned again.
	f.mustCall("exchange_decide", map[string]any{"dismiss_info": true})
	if out = f.mustCall("exchange_diff", nil); strings.Contains(out, "suspect") {
		t.Errorf("a blocked item that was noted as seen is listed again:\n%s", out)
	}
	out = f.mustCall("exchange_diff", map[string]any{"show": "all"})
	if strings.Contains(out, "suspect") {
		t.Errorf("show=all lists what was noted as seen:\n%s", out)
	}
	out = f.mustCall("exchange_diff", map[string]any{"include_decided": true})
	wantContains(t, out, "For information (1)\n- skill:suspect-x — blocked in exchange.json: do not install it; remove it on windows [windows; noted as seen 2026-12-19]\n")
}

// A session id of another host is found without host=, and short or wrong
// ids get a precise hint.
func TestTranscriptFindsOtherHosts(t *testing.T) {
	f := newFixture(t, true)
	f.otherHost("windows")
	write(t, filepath.Join(f.share, "hosts", "windows", "claude", "projects", "C--p", "1c2d3e4f-4d46.jsonl"),
		`{"type":"user","timestamp":"2026-12-18T10:00:00Z","message":{"role":"user","content":"windows question"}}`+"\n")
	out := f.mustCall("exchange_transcript", map[string]any{"session": "1c2d3e4f-4d46"})
	wantContains(t, out, "USER: windows question")
	_, err := f.call("exchange_transcript", map[string]any{"session": "1c2d"})
	if err == nil || !strings.Contains(err.Error(), "at least 6") {
		t.Errorf("short id: %v", err)
	}
	_, err = f.call("exchange_transcript", map[string]any{"session": "ffffffff-0000"})
	if err == nil || !strings.Contains(err.Error(), "other hosts") {
		t.Errorf("unknown id: %v", err)
	}
	// max_chars above one page is lowered, not refused.
	out = f.mustCall("exchange_transcript", map[string]any{"session": "1c2d3e4f-4d46", "max_chars": 40000})
	wantContains(t, out, "windows question")
}

// Without the share, sessions says that only this host was listed, and a
// search that found nothing suggests only areas it did not search.
func TestHintsAndNotices(t *testing.T) {
	f := newFixture(t, false)
	out := f.mustCall("exchange_sessions", nil)
	wantContains(t, out, "Only this host's own data was listed", "No sessions match")

	f2 := newFixture(t, true)
	out = f2.mustCall("exchange_search", map[string]any{"query": "nothing-here", "in": []any{"transcripts", "history", "memory", "tools", "scratch", "config"}})
	if strings.Contains(out, "in=[") {
		t.Errorf("suggests areas already searched:\n%s", out)
	}
	out = f2.mustCall("exchange_search", map[string]any{"query": "nothing-here", "in": []any{"scratch"}})
	wantContains(t, out, "in=[transcripts, history, memory, tools, config]")
}

// Error texts are capped like output and keep what they wrap.
func TestErrorsAreCapped(t *testing.T) {
	f := newFixture(t, true)
	_, err := f.call("exchange_search", map[string]any{"query": strings.Repeat("a", 100000)})
	if err == nil || utf8.RuneCountInString(err.Error()) > 1000 {
		t.Fatalf("long query error: %d characters", len(err.Error()))
	}
	_, err = f.call("exchange_handoff", map[string]any{"action": strings.Repeat("x", 50000)})
	if err == nil || len(err.Error()) > 1000 {
		t.Errorf("enum error echoes the value: %d characters", len(err.Error()))
	}
	big := errors.New(strings.Repeat("error line\n", 5000))
	if got := capError(big, "narrow it"); utf8.RuneCountInString(got.Error()) > MaxOutput || !errors.Is(got, big) {
		t.Errorf("capError: %d characters", len(got.Error()))
	}
	nf := newFixture(t, false)
	_, err = nf.call("exchange_diff", nil)
	if !errors.Is(err, core.ErrShareUnavailable) {
		t.Errorf("share error no longer matches ErrShareUnavailable: %v", err)
	}
}

// The CLI resolves relative paths of inbox put and tool-save against the
// working folder.
func TestCLIRelativePaths(t *testing.T) {
	dir := t.TempDir()
	wd, _ := os.Getwd()
	t.Cleanup(func() { os.Chdir(wd) })
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	got, err := ParseCLI("exchange_inbox", []string{"put", "--to", "windows", "--paths", "one.txt,sub/two.txt"})
	if err != nil {
		t.Fatal(err)
	}
	paths := got.Args["paths"].([]any)
	if paths[0] != filepath.Join(dir, "one.txt") || paths[1] != filepath.Join(dir, "sub", "two.txt") {
		t.Errorf("paths %v", paths)
	}
	got, err = ParseCLI("exchange_tool_save", []string{"--name", "t", "--files", "a.py=bin/a.py", "--files", "/abs/b.py"})
	if err != nil {
		t.Fatal(err)
	}
	files := got.Args["files"].([]any)
	if files[0].(map[string]any)["src"] != filepath.Join(dir, "a.py") || files[1].(map[string]any)["src"] != "/abs/b.py" {
		t.Errorf("files %v", files)
	}
	if got, err := ParseCLI("exchange_sync", []string{"--quiet", "--wait"}); err != nil || !got.Quiet || !got.Wait {
		t.Errorf("sync flags: %+v %v", got, err)
	}
	if _, err := ParseCLI("exchange_status", []string{"--wait"}); err == nil {
		t.Error("--wait accepted for status")
	}
}
