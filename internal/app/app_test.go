package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/items"
)

type fixture struct {
	t      *testing.T
	root   string
	share  string
	claude string
	state  string
}

// newFixture isolates every path cx uses inside a temp dir. withShare
// false points CX_SHARE at a folder without the marker.
func newFixture(t *testing.T, withShare bool) *fixture {
	t.Helper()
	root := t.TempDir()
	f := &fixture{t: t, root: root, share: filepath.Join(root, "share"),
		claude: filepath.Join(root, "home", ".claude"), state: filepath.Join(root, "state")}
	if withShare {
		write(t, filepath.Join(f.share, core.MarkerFile), "1")
	} else if err := os.MkdirAll(f.share, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(f.claude, "CLAUDE.md"), "# Instructions\n\n## Local rule\n\nkeep it local\n")
	t.Setenv("CX_HOME", filepath.Join(root, "home"))
	t.Setenv("CX_CONFIG_DIR", filepath.Join(root, "config"))
	t.Setenv("CX_STATE_DIR", f.state)
	t.Setenv("CX_SHARE", f.share)
	t.Setenv("CX_HOST", "fedora")
	t.Setenv("CX_CLAUDE_DIR", f.claude)
	t.Setenv("CX_CLAUDE_JSON", filepath.Join(root, "home", ".claude.json"))
	t.Setenv("CX_SCRATCH", filepath.Join(root, "scratch"))
	t.Setenv("CX_NOW", "2026-12-19T10:00:00Z")
	return f
}

func (f *fixture) env() *core.Env {
	f.t.Helper()
	env, err := core.Load()
	if err != nil {
		f.t.Fatal(err)
	}
	return env
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// otherHost creates a mirrored host on the share.
func (f *fixture) otherHost(name string) {
	f.t.Helper()
	h := core.HostInfo{Host: name, OS: "windows", OSPretty: "Windows 11", User: "u", CxVersion: "dev",
		LastSync: time.Date(2026, 12, 18, 19, 48, 0, 0, time.UTC)}
	if err := core.WriteHostInfo(filepath.Join(f.share, "hosts", name, "host.json"), h); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) call(name string, a map[string]any) (string, error) {
	f.t.Helper()
	return Call(f.env(), name, a)
}

func (f *fixture) mustCall(name string, a map[string]any) string {
	f.t.Helper()
	out, err := f.call(name, a)
	if err != nil {
		f.t.Fatalf("%s(%v): %v", name, a, err)
	}
	return out
}

func wantContains(t *testing.T, got string, subs ...string) {
	t.Helper()
	for _, s := range subs {
		if !strings.Contains(got, s) {
			t.Errorf("output lacks %q:\n%s", s, got)
		}
	}
}

func TestToolDefs(t *testing.T) {
	defs := Tools()
	if len(defs) != 12 {
		t.Fatalf("got %d tools, want 12", len(defs))
	}
	seen := map[string]bool{}
	for _, d := range defs {
		if seen[d.Name] || !strings.HasPrefix(d.Name, "exchange_") {
			t.Errorf("bad or duplicate name %q", d.Name)
		}
		seen[d.Name] = true
		if len(d.Description) < 80 || !strings.Contains(strings.ToLower(d.Description), "use it") {
			t.Errorf("%s: description must say when to use it: %q", d.Name, d.Description)
		}
		if d.InputSchema.Type != "object" {
			t.Errorf("%s: schema type %q", d.Name, d.InputSchema.Type)
		}
		for n, p := range d.InputSchema.Properties {
			if p.Description == "" {
				t.Errorf("%s.%s has no description", d.Name, n)
			}
		}
		for _, r := range d.InputSchema.Required {
			if d.InputSchema.Properties[r] == nil {
				t.Errorf("%s: required %q is not a property", d.Name, r)
			}
		}
		if _, err := json.Marshal(d); err != nil {
			t.Errorf("%s: %v", d.Name, err)
		}
	}
	for _, c := range Commands() {
		if tool, ok := ToolForCommand(c); !ok || !seen[tool] {
			t.Errorf("command %q maps to no tool", c)
		}
	}
}

func TestArgumentValidation(t *testing.T) {
	f := newFixture(t, true)
	tests := []struct {
		name string
		tool string
		args map[string]any
		want string
	}{
		{"unknown tool", "exchange_nope", nil, "unknown tool"},
		{"unknown argument", "exchange_search", map[string]any{"query": "x", "qeury": "y"}, `unknown argument "qeury" for exchange_search; accepted: query, regex, in`},
		{"missing required", "exchange_search", map[string]any{}, `needs the argument "query"`},
		{"wrong type", "exchange_search", map[string]any{"query": 5.0}, `"query" must be a string`},
		{"bad enum", "exchange_diff", map[string]any{"kind": "x"}, `unknown kind "x"; use one of: all, claude_md`},
		{"enum in array", "exchange_search", map[string]any{"query": "x", "in": []any{"mail"}}, `unknown in "mail"; use one of: transcripts`},
		{"out of range", "exchange_search", map[string]any{"query": "x", "limit": 500.0}, `between 1 and 100`},
		{"fraction", "exchange_search", map[string]any{"query": "x", "limit": 2.5}, `whole number`},
		{"bool as text", "exchange_sync", map[string]any{"verify": "yes"}, `true or false`},
		{"nested unknown", "exchange_tool_save", map[string]any{"name": "t", "files": []any{map[string]any{"src": "/x", "to": "y"}}}, `unknown argument "to"`},
		{"bad since", "exchange_search", map[string]any{"query": "x", "since": "yesterday"}, `YYYY-MM-DD`},
		{"action arg mismatch", "exchange_handoff", map[string]any{"action": "list", "body": "b"}, `"body" is not used with action=list`},
		{"not kebab", "exchange_remember", map[string]any{"name": "My Note", "description": "d", "body": "b"}, `kebab-case`},
		{"forget plus fields", "exchange_remember", map[string]any{"forget": "a", "body": "b"}, `not used with forget`},
		{"bad item id", "exchange_decide", map[string]any{"item": "nonsense", "decision": "merged"}, `is not an item id`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.call(tc.tool, tc.args)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want it to contain %q", err, tc.want)
			}
			if strings.Contains(err.Error(), "\n") {
				t.Errorf("error is not one line: %q", err)
			}
		})
	}
	if _, err := f.call("exchange_nope", nil); !errors.Is(err, ErrUnknownTool) {
		t.Errorf("unknown tool error does not wrap ErrUnknownTool: %v", err)
	}
	// null counts as absent; json.Number and a single string for a list are accepted
	if _, err := f.call("exchange_search", map[string]any{"query": "zz", "limit": json.Number("3"), "in": "memory", "since": nil}); err != nil {
		t.Errorf("lenient forms refused: %v", err)
	}
}

func TestShareUnavailable(t *testing.T) {
	f := newFixture(t, false)
	out := f.mustCall("exchange_status", nil)
	wantContains(t, out, "This host: fedora", "Exchange not available")
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"exchange_sync", nil},
		{"exchange_diff", nil},
		{"exchange_tools", nil},
		{"exchange_remember", map[string]any{"name": "a", "description": "d", "body": "b"}},
		{"exchange_handoff", map[string]any{"action": "list"}},
		{"exchange_inbox", map[string]any{"action": "list"}},
	} {
		_, err := f.call(tc.tool, tc.args)
		if err == nil || !strings.Contains(err.Error(), "exchange is not available") || strings.Contains(err.Error(), "\n") {
			t.Errorf("%s: error = %v", tc.tool, err)
		}
	}
}

func TestStatusAndSync(t *testing.T) {
	f := newFixture(t, true)
	f.otherHost("windows")
	out := f.mustCall("exchange_sync", nil)
	wantContains(t, out, "Synced fedora to the exchange", "copied")
	out = f.mustCall("exchange_status", nil)
	wantContains(t, out, "Exchange: "+f.share, "Hosts:", "- fedora (this host)", "- windows [Windows 11, user u]: last sync 2026-12-18",
		"Open handoffs for this host: none.", "Inbox: empty.", "Shared bank: 0 memories, 0 tools.", "Not mirrored:")
	if strings.Contains(out, "not mirrored yet") {
		t.Errorf("this host was synced but status says otherwise:\n%s", out)
	}
}

func TestMemoryAndTools(t *testing.T) {
	f := newFixture(t, true)
	out := f.mustCall("exchange_remember", map[string]any{"name": "ntfs-perms", "description": "share files need 0666", "type": "reference", "body": "Use 0666.\n"})
	wantContains(t, out, `Saved shared memory "ntfs-perms"`)
	out = f.mustCall("exchange_search", map[string]any{"query": "0666", "in": []any{"memory"}})
	wantContains(t, out, "(shared) | memory", "Read a file with your normal file tools")
	out = f.mustCall("exchange_remember", map[string]any{"forget": "ntfs-perms"})
	wantContains(t, out, "Forgot shared memory")

	src := filepath.Join(f.root, "work", "title.py")
	write(t, src, "print('title')\n")
	out = f.mustCall("exchange_tool_save", map[string]any{
		"name": "title-card", "description": "makes title cards", "language": "python", "run": "python3 title.py",
		"os": []any{"linux"}, "deps": map[string]any{"python": []any{"pillow"}},
		"files": []any{map[string]any{"src": src}}, "tested": true,
	})
	wantContains(t, out, `Saved tool "title-card"`, "1 file written")
	out = f.mustCall("exchange_tools", map[string]any{"query": "title"})
	wantContains(t, out, "- title-card (python; linux) — makes title cards", "run: python3 title.py", "needs: python: pillow", "tested on fedora 2026-12-19")
	out = f.mustCall("exchange_tools", map[string]any{"query": "nothing-like-this"})
	wantContains(t, out, "No shared tool matches")
}

func TestHandoffAndInbox(t *testing.T) {
	f := newFixture(t, true)
	f.otherHost("windows")
	out := f.mustCall("exchange_handoff", map[string]any{"action": "create", "title": "Fix the mount", "to": "windows", "body": "## Goal\nmount it"})
	wantContains(t, out, "Created handoff ", "for windows")
	id := strings.Fields(strings.TrimPrefix(out, "Created handoff "))[0]
	out = f.mustCall("exchange_handoff", map[string]any{"action": "list"})
	wantContains(t, out, "- "+id+" [open] fedora → windows", "Fix the mount")
	out = f.mustCall("exchange_handoff", map[string]any{"action": "show", "id": id})
	wantContains(t, out, "## Goal", "action=close id="+id)
	out = f.mustCall("exchange_handoff", map[string]any{"action": "close", "id": id, "note": "done it"})
	wantContains(t, out, "Closed handoff "+id)
	out = f.mustCall("exchange_handoff", map[string]any{"action": "list"})
	wantContains(t, out, "No open handoffs.")

	src := filepath.Join(f.root, "work", "notes.txt")
	write(t, src, "hello\n")
	out = f.mustCall("exchange_inbox", map[string]any{"action": "put", "to": "fedora", "paths": []any{src}, "note": "for later"})
	wantContains(t, out, "Put 1 entry into the inbox of fedora")
	out = f.mustCall("exchange_inbox", map[string]any{"action": "list"})
	wantContains(t, out, "- notes.txt (", "from fedora", "for later", "action=remove name=<name>")
	out = f.mustCall("exchange_inbox", map[string]any{"action": "remove", "name": "notes.txt"})
	wantContains(t, out, `Removed "notes.txt"`)
	if _, err := f.call("exchange_inbox", map[string]any{"action": "put", "to": "windows"}); err == nil {
		t.Error("put without paths was accepted")
	}
}

func TestDiffAndDecide(t *testing.T) {
	f := newFixture(t, true)
	out := f.mustCall("exchange_diff", nil)
	wantContains(t, out, "No other host has mirrored")

	f.otherHost("windows")
	write(t, filepath.Join(f.share, "hosts", "windows", "claude", "CLAUDE.md"),
		"# Instructions\n\n## Local rule\n\nkeep it local\n\n## Paint rules\n\nnever paint the back\n")
	out = f.mustCall("exchange_diff", map[string]any{"kind": "claude_md"})
	wantContains(t, out, "1 to review on fedora (from windows; kind claude_md). Nothing is applied until the user agrees. Each line: id — what it is [source; notes].\n\n"+
		"CLAUDE.md rules (1)\n- claude_md:paint-rules — new section \"Paint rules\" [windows]\n\n"+
		"One item in full: exchange_diff item=<id>. Ask the user once, in groups (skill /exchange), then record every choice in one exchange_decide call.")

	out = f.mustCall("exchange_diff", map[string]any{"item": "claude_md:paint-rules"})
	wantContains(t, out, "claude_md:paint-rules — new section \"Paint rules\"\nTo review: new, not on this host. From windows.\n", "--- theirs (windows) ---",
		"never paint the back", "Apply to: ", "Apply only what the user approved in the review prompt, then record the whole review in one exchange_decide call.")

	out = f.mustCall("exchange_decide", map[string]any{"item": "claude_md:paint-rules", "decision": "declined", "note": "not here"})
	wantContains(t, out, "Recorded: claude_md:paint-rules from windows → declined.")
	out = f.mustCall("exchange_diff", map[string]any{"kind": "claude_md", "host": "windows"})
	wantContains(t, out, "Nothing to review on fedora (from windows; kind claude_md).")
	out = f.mustCall("exchange_diff", map[string]any{"kind": "claude_md", "include_decided": true})
	wantContains(t, out, "- claude_md:paint-rules — new section \"Paint rules\" [windows; decided declined 2026-12-19]\n", "Items decided before are included.")
	out = f.mustCall("exchange_diff", map[string]any{"item": "claude_md:paint-rules"})
	wantContains(t, out, "Last decision: declined on 2026-12-19 (not here).\n")

	if _, err := f.call("exchange_diff", map[string]any{"host": "debian"}); err == nil || !strings.Contains(err.Error(), "no mirror of host") {
		t.Errorf("unknown host: %v", err)
	}
}

func TestMemoryDecisionMarksSeen(t *testing.T) {
	f := newFixture(t, true)
	f.otherHost("windows")
	mem := filepath.Join(f.share, "hosts", "windows", "claude", "projects", "C--Users-u", "memory", "desk-facts.md")
	write(t, mem, "---\nname: desk-facts\ndescription: the desk is 160 cm wide\n---\n160 cm\n")
	out := f.mustCall("exchange_diff", map[string]any{"kind": "memory"})
	wantContains(t, out, "memory:C--Users-u/desk-facts")
	out = f.mustCall("exchange_decide", map[string]any{"item": "memory:C--Users-u/desk-facts", "decision": "declined"})
	wantContains(t, out, "no longer show as news")
	list, err := items.Diff(f.env(), items.Filter{Kinds: []string{"memory"}, IncludeDecided: true})
	if err != nil || len(list) != 0 {
		t.Errorf("memory still listed after review: %v %v", list, err)
	}
}

func TestSearchSessionsTranscript(t *testing.T) {
	f := newFixture(t, true)
	lines := []string{
		`{"type":"user","timestamp":"2026-12-18T10:00:00Z","cwd":"/home/u/proj","sessionId":"abcdef12-0000","message":{"role":"user","content":"how do I fix the zebra mount"}}`,
		`{"type":"assistant","timestamp":"2026-12-18T10:01:00Z","cwd":"/home/u/proj","sessionId":"abcdef12-0000","message":{"role":"assistant","content":[{"type":"text","text":"Use ntfs3 for the zebra share."}]}}`,
	}
	write(t, filepath.Join(f.claude, "projects", "-home-u-proj", "abcdef12-0000.jsonl"), strings.Join(lines, "\n")+"\n")

	out := f.mustCall("exchange_search", map[string]any{"query": "zebra"})
	wantContains(t, out, "hits for \"zebra\"", "fedora | transcript", "session=abcdef12-0000", "exchange_transcript host=<host> session=<session>")
	out = f.mustCall("exchange_search", map[string]any{"query": "nothing-matches-this"})
	wantContains(t, out, "No matches")

	out = f.mustCall("exchange_sessions", map[string]any{"host": "fedora"})
	wantContains(t, out, "1 session, newest first", "| abcdef12-0000 |", `"how do I fix the zebra mount"`)

	out = f.mustCall("exchange_transcript", map[string]any{"session": "abcdef12-0000"})
	wantContains(t, out, "USER: how do I fix the zebra mount", "ASSISTANT: Use ntfs3", "[end of transcript]")
	out = f.mustCall("exchange_transcript", map[string]any{"session": "abcdef12-0000", "max_chars": 40.0})
	wantContains(t, out, "[continues: exchange_transcript host=fedora session=abcdef12-0000 from_line=")
}

func TestCapOutput(t *testing.T) {
	long := strings.Repeat("line of text\n", 3000)
	got := capOutput(long, "use a smaller limit")
	if n := len([]rune(got)); n > MaxOutput {
		t.Errorf("capped output has %d characters", n)
	}
	if !strings.HasSuffix(got, "[output cut at 20000 characters; use a smaller limit]\n") {
		t.Errorf("no cut line: %q", got[len(got)-100:])
	}
	if !strings.Contains(got, "line of text\n[output cut") {
		t.Error("not cut at a line break")
	}
	if capOutput("short", "") != "short\n" {
		t.Error("short output changed")
	}
}

func TestParseCLI(t *testing.T) {
	tests := []struct {
		name  string
		tool  string
		argv  []string
		want  map[string]any
		quiet bool
		err   string
	}{
		{"positional and options", "exchange_search", []string{"zebra", "--in", "transcripts,memory", "--in=tools", "--limit", "5", "--regex"},
			map[string]any{"query": "zebra", "in": []any{"transcripts", "memory", "tools"}, "limit": 5, "regex": true}, false, ""},
		{"dash keys", "exchange_transcript", []string{"--session", "abc", "--from-line=3", "--results", "false"},
			map[string]any{"session": "abc", "from_line": 3, "results": false}, false, ""},
		{"quiet", "exchange_sync", []string{"--quiet", "--verify"}, map[string]any{"verify": true}, true, ""},
		{"quiet elsewhere", "exchange_status", []string{"--quiet"}, nil, false, "only for cx sync"},
		{"json", "exchange_handoff", []string{"--json", `{"action":"list","status":"all"}`}, map[string]any{"action": "list", "status": "all"}, false, ""},
		{"files", "exchange_tool_save", []string{"--name", "t", "--files", "/a/b.py", "--files", "/a/dir=lib", "--deps", `{"npm":["x"]}`},
			map[string]any{"name": "t", "files": []any{map[string]any{"src": "/a/b.py"}, map[string]any{"src": "/a/dir", "dest": "lib"}}, "deps": map[string]any{"npm": []any{"x"}}}, false, ""},
		{"handoff words", "exchange_handoff", []string{"show", "20261219-x"}, map[string]any{"action": "show", "id": "20261219-x"}, false, ""},
		{"unknown option", "exchange_search", []string{"--qeury", "x"}, nil, false, "unknown option --qeury for cx search; options: --query"},
		{"too many words", "exchange_status", []string{"extra"}, nil, false, `unexpected argument "extra"`},
		{"bad int", "exchange_search", []string{"x", "--limit", "many"}, nil, false, "--limit takes a whole number"},
		{"missing value", "exchange_search", []string{"--query"}, nil, false, "--query needs a value"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseCLI(tc.tool, tc.argv)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("error = %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			a, _ := json.Marshal(got.Args)
			b, _ := json.Marshal(tc.want)
			if string(a) != string(b) || got.Quiet != tc.quiet {
				t.Errorf("got %s quiet=%v, want %s quiet=%v", a, got.Quiet, b, tc.quiet)
			}
		})
	}
	if _, err := ParseCLI("exchange_search", []string{"--help"}); !errors.Is(err, ErrHelp) {
		t.Errorf("--help: %v", err)
	}
	if u := Usage("exchange_search"); !strings.Contains(u, "--query (string, required)") || !strings.Contains(u, "--in (list") {
		t.Errorf("usage:\n%s", u)
	}
}

// The CLI form must reach the same handler with values Call accepts.
func TestCLIArgsPassValidation(t *testing.T) {
	f := newFixture(t, true)
	parsed, err := ParseCLI("exchange_search", []string{"zebra", "--limit", "3", "--in", "memory"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.call("exchange_search", parsed.Args); err != nil {
		t.Fatal(err)
	}
}
