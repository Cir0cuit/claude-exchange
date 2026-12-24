package search

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

const cwd = "/home/u/proj"

// fixture writes one rich session for host fedora and returns its path.
func fixture(t *testing.T, env *core.Env) string {
	t.Helper()
	big := strings.Repeat("filler text without the word ", 200_000) + "the NEEDLE-big is here" // ~6 MB
	path := filepath.Join(projectsDir(env, "fedora"), "-home-u-proj", "sess-one.jsonl")
	writeTranscript(t, path, 20, true, // CRLF line endings
		userLine(t, 1, cwd, "please look at the needle-user problem"),
		`{"type":"user","message": not json needle-broken`,
		userLine(t, 2, cwd, "needle-meta caveat", map[string]any{"isMeta": true}),
		userLine(t, 3, cwd, "summary with needle-compact", map[string]any{"isCompactSummary": true}),
		jsonLine(t, map[string]any{"type": "api-request-blob", "message": map[string]any{"content": "needle-ignored"}}),
		assistantLine(t, 4, cwd, map[string]any{"type": "thinking", "thinking": "needle-thinking"}, text("I will check the needle-assistant now")),
		assistantLine(t, 5, cwd, toolUse("Bash", map[string]any{"command": "mount -t ntfs3 /dev/needle-tool /mnt", "description": "Mount"})),
		userLine(t, 6, cwd, []any{toolResult([]any{text("result says needle-result-array")})}),
		userLine(t, 7, cwd, []any{toolResult(big)}),
		userLine(t, 8, cwd, "Größe der ÜNÏCODE-Datei"),
	)
	return path
}

func TestRunFindsEachPart(t *testing.T) {
	env := testEnv(t)
	path := fixture(t, env)
	tests := []struct {
		query    string
		regex    bool
		wantRole string
		wantLine int
		wantSnip string
	}{
		{"needle-user", false, RoleUser, 1, "please look at the needle-user problem"},
		{"NEEDLE-ASSISTANT", false, RoleAssistant, 6, "needle-assistant"},
		{"/dev/needle-tool", false, RoleToolUse, 7, "[Bash] command: mount -t ntfs3 /dev/needle-tool"},
		{"needle-result-array", false, RoleToolResult, 8, "result says needle-result-array"},
		{"needle-big", false, RoleToolResult, 9, "the NEEDLE-big is here"},
		{"ünïcode", false, RoleUser, 10, "ÜNÏCODE"},
		{`ntfs\d\s+/dev/needle-t[o]+l`, true, RoleToolUse, 7, "needle-tool"},
		{`(?i)GRÖSSE|größe`, true, RoleUser, 10, "Größe"},
	}
	for _, tc := range tests {
		t.Run(tc.query, func(t *testing.T) {
			hits, err := Run(env, Query{Text: tc.query, Regex: tc.regex, In: []string{"transcripts"}})
			if err != nil {
				t.Fatal(err)
			}
			if len(hits) != 1 {
				t.Fatalf("got %d hits, want 1: %+v", len(hits), hits)
			}
			h := hits[0]
			if h.Role != tc.wantRole || h.Line != tc.wantLine || !strings.Contains(h.Snippet, tc.wantSnip) {
				t.Errorf("hit = role %q line %d snippet %q; want role %q line %d containing %q", h.Role, h.Line, h.Snippet, tc.wantRole, tc.wantLine, tc.wantSnip)
			}
			if h.Host != "fedora" || h.Kind != "transcript" || h.Path != path || h.Session != "sess-one" || h.Project != cwd {
				t.Errorf("hit metadata wrong: %+v", h)
			}
			if n := len([]rune(h.Snippet)); n > 2*snippetRadius+len([]rune(tc.query))+40 {
				t.Errorf("snippet has %d characters, too long", n)
			}
		})
	}
}

func TestRunSkipsMetaCompactInvalidAndOtherTypes(t *testing.T) {
	env := testEnv(t)
	fixture(t, env)
	for _, q := range []string{"needle-meta", "needle-compact", "needle-broken", "needle-ignored", "needle-thinking", "nothing-like-this"} {
		hits, err := Run(env, Query{Text: q})
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 0 {
			t.Errorf("%s: got %+v, want no hits", q, hits)
		}
	}
}

func TestRunCapsHitsPerSessionAndSortsNewestFirst(t *testing.T) {
	env := testEnv(t)
	var lines []string
	for i := range 10 {
		lines = append(lines, userLine(t, i, cwd, fmt.Sprintf("repeat word number %d", i)))
	}
	dir := filepath.Join(projectsDir(env, "fedora"), "-home-u-proj")
	writeTranscript(t, filepath.Join(dir, "a.jsonl"), 9, false, lines...)
	writeTranscript(t, filepath.Join(dir, "b.jsonl"), 100, false, userLine(t, 100, cwd, "a newer repeat word"))

	hits, err := Run(env, Query{Text: "REPEAT WORD"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, h := range hits {
		got = append(got, fmt.Sprintf("%s:%d", h.Session, h.Line))
	}
	want := "b:1 a:10 a:9 a:8"
	if strings.Join(got, " ") != want {
		t.Errorf("hits = %v, want %s", got, want)
	}

	hits, _ = Run(env, Query{Text: "repeat word", Limit: 2})
	if len(hits) != 2 || hits[0].Session != "b" {
		t.Errorf("limit 2: got %+v", hits)
	}
}

func TestRunLimitSkipsOldFiles(t *testing.T) {
	env := testEnv(t)
	dir := filepath.Join(projectsDir(env, "fedora"), "-p")
	for i := range 30 {
		writeTranscript(t, filepath.Join(dir, fmt.Sprintf("s%02d.jsonl", i)), i, false, userLine(t, i, "/p", "common term"))
	}
	hits, err := Run(env, Query{Text: "common term", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 5 || hits[0].Session != "s29" || hits[4].Session != "s25" {
		t.Errorf("got %+v", hits)
	}
	hits, _ = Run(env, Query{Text: "common term", Limit: 1000})
	if len(hits) != 30 {
		t.Errorf("limit above max: %d hits", len(hits))
	}
	if hits, _ = Run(env, Query{Text: "common term"}); len(hits) != defaultLimit {
		t.Errorf("default limit: %d hits", len(hits))
	}
}

func TestRunFilters(t *testing.T) {
	env := testEnv(t)
	writeTranscript(t, filepath.Join(projectsDir(env, "fedora"), "-home-u-alpha", "a.jsonl"), 10, false,
		userLine(t, 1, "/home/u/alpha", "marker early"),
		userLine(t, 10, "/home/u/alpha", "marker late"))
	writeTranscript(t, filepath.Join(projectsDir(env, "fedora"), "-home-u-beta", "b.jsonl"), 5, false,
		userLine(t, 5, "/home/u/beta", "marker beta"))
	// Another host's mirror on the share.
	winDir := filepath.Join(env.HostDir("windows"), "claude", "projects", "C--Users-u-alpha")
	writeTranscript(t, filepath.Join(winDir, "w.jsonl"), 7, false, userLine(t, 7, `C:\Users\u\alpha`, `marker on C:\Users\u\alpha`))

	since, _ := time.Parse(time.RFC3339, ts(6))
	tests := []struct {
		name string
		q    Query
		want string
	}{
		{"all", Query{}, "a:2 w:1 b:1 a:1"},
		{"since", Query{Since: since}, "a:2 w:1"},
		{"project path", Query{Project: "/home/u/alpha"}, "a:2 a:1"},
		{"project part", Query{Project: "alpha"}, "a:2 w:1 a:1"},
		{"host", Query{Hosts: []string{"windows"}}, "w:1"},
		{"windows path text", Query{Text: `C:\Users\u\alpha`}, "w:1"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.q.Text == "" {
				tc.q.Text = "marker"
			}
			hits, err := Run(env, tc.q)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, h := range hits {
				got = append(got, fmt.Sprintf("%s:%d", h.Session, h.Line))
			}
			if strings.Join(got, " ") != tc.want {
				t.Errorf("got %v, want %s", got, tc.want)
			}
		})
	}
	if hits, _ := Run(env, Query{Text: "marker", Hosts: []string{"windows"}}); len(hits) == 1 && hits[0].Host != "windows" {
		t.Errorf("host of mirrored hit = %q", hits[0].Host)
	}
}

func TestRunHistory(t *testing.T) {
	env := testEnv(t)
	var lines []string
	for i := range 5 {
		lines = append(lines, jsonLine(t, map[string]any{
			"display": fmt.Sprintf("deploy step %d", i), "pastedContents": map[string]any{},
			"timestamp": 1797600000000 + i*1000, "project": "/home/u/proj", "sessionId": "hs1",
		}))
	}
	lines = append(lines, jsonLine(t, map[string]any{
		"display": "[Pasted text #1]", "pastedContents": map[string]any{"1": map[string]any{"id": 1, "type": "text", "content": "pasted DEPLOY notes"}},
		"timestamp": 1797600009000, "project": "/home/u/other", "sessionId": "hs2",
	}), "garbage deploy line")
	mustWrite(t, filepath.Join(env.ClaudeDir, "history.jsonl"), strings.Join(lines, "\n"))

	hits, err := Run(env, Query{Text: "deploy", In: []string{"history"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 4 {
		t.Fatalf("got %d hits, want 1 + 3 (cap per session): %+v", len(hits), hits)
	}
	if hits[0].Session != "hs2" || !strings.Contains(hits[0].Snippet, "pasted DEPLOY notes") || hits[0].Kind != "history" {
		t.Errorf("first hit %+v", hits[0])
	}
	if hits[1].Line != 5 || !hits[1].Time.Equal(time.UnixMilli(1797600004000)) {
		t.Errorf("second hit %+v", hits[1])
	}
	hits, _ = Run(env, Query{Text: "deploy", In: []string{"history"}, Project: "/home/u/other"})
	if len(hits) != 1 || hits[0].Session != "hs2" {
		t.Errorf("project filter: %+v", hits)
	}
}

func TestRunFileAreas(t *testing.T) {
	env := testEnv(t)
	mustWrite(t, filepath.Join(env.ClaudeDir, "projects", "-home-u", "memory", "fact.md"), "---\nname: fact\n---\nline two\nthe Zebra fact\n")
	mustWrite(t, filepath.Join(env.ClaudeDir, "projects", "-home-u", "memory", "MEMORY.md"), "- zebra index\n")
	mustWrite(t, env.SharePath("memory", "shared-fact.md"), "shared zebra\n")
	mustWrite(t, env.SharePath("tools", "title", "tool.json"), `{"name":"title","description":"zebra painter"}`)
	mustWrite(t, env.SharePath("tools", "title", ".prev", "old.py"), "zebra old")
	mustWrite(t, env.SharePath("tools", "INDEX.md"), "zebra index")
	mustWrite(t, filepath.Join(env.ScratchDirs[0], "work", "zebra-notes.txt"), "nothing here")
	mustWrite(t, filepath.Join(env.ScratchDirs[0], "work", "data.bin"), "zebra\x00binary")
	mustWrite(t, filepath.Join(env.ScratchDirs[0], "node_modules", "zebra.js"), "zebra")
	mustWrite(t, filepath.Join(env.ScratchDirs[0], "multi.txt"), "zebra 1\nzebra 2\nzebra 3\nzebra 4\n")
	mustWrite(t, filepath.Join(env.ClaudeDir, "CLAUDE.md"), "# Rules\nno zebras\n")
	mustWrite(t, filepath.Join(env.ClaudeDir, "skills", "z", "SKILL.md"), "zebra skill")
	proj := filepath.Join(filepath.Dir(env.ClaudeDir), "proj")
	mustWrite(t, filepath.Join(proj, ".mcp.json"), `{"mcpServers":{"zebra":{}}}`)
	mustWrite(t, filepath.Join(proj, ".claude", "rules", "r.md"), "a zebra rule")
	mustWrite(t, filepath.Join(proj, "src", "zebra.go"), "zebra code is not config")
	projects, _ := json.Marshal(map[string]any{proj: map[string]any{"history": []string{"zebra"}}})
	mustWrite(t, env.ClaudeJSON, `{"oauthAccount":"zebra","projects":`+string(projects)+`}`)
	mustWrite(t, filepath.Join(env.HostDir("debian"), "claude.json"), `{"mcpServers":{"zebra":{}}}`)
	mustWrite(t, filepath.Join(env.HostDir("debian"), "scratch", "k", "zebra.log"), "x")

	tests := []struct {
		in   string
		want []string // "host kind base:line"
	}{
		{"memory", []string{"fedora memory fact.md:5", "(shared) memory shared-fact.md:1"}},
		{"tools", []string{"(shared) tool tool.json:1"}},
		{"scratch", []string{"fedora scratch zebra-notes.txt:0", "fedora scratch multi.txt:1", "fedora scratch multi.txt:2", "fedora scratch multi.txt:3", "debian scratch zebra.log:0"}},
		{"config", []string{"fedora config CLAUDE.md:2", "fedora config SKILL.md:1", "fedora config .mcp.json:1", "fedora config r.md:1", "debian config claude.json:1"}},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			hits, err := Run(env, Query{Text: "zebra", In: []string{tc.in}, Limit: 100})
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]bool{}
			for _, h := range hits {
				got[fmt.Sprintf("%s %s %s:%d", h.Host, h.Kind, filepath.Base(h.Path), h.Line)] = true
			}
			for _, w := range tc.want {
				if !got[w] {
					t.Errorf("missing %q in %v", w, got)
				}
			}
			if len(got) != len(tc.want) {
				t.Errorf("got %v, want exactly %v", got, tc.want)
			}
		})
	}
}

func TestRunErrors(t *testing.T) {
	env := testEnv(t)
	tests := []struct {
		q    Query
		want string
	}{
		{Query{Text: "  "}, "empty"},
		{Query{Text: "a(", Regex: true}, "not a valid regular expression"},
		{Query{Text: "x", In: []string{"mail"}}, "cannot search in"},
		{Query{Text: "x", Hosts: []string{"nohost"}}, `no host "nohost"`},
		{Query{Text: "x", Hosts: []string{"Bad/Host"}}, "not a host name"},
	}
	for _, tc := range tests {
		_, err := Run(env, tc.q)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v: err = %v, want %q", tc.q, err, tc.want)
		}
	}
}

func TestRunWithoutShare(t *testing.T) {
	env := testEnv(t)
	writeTranscript(t, filepath.Join(projectsDir(env, "fedora"), "-p", "s.jsonl"), 1, false, userLine(t, 1, "/p", "local only"))
	env.ShareRoot, env.ShareErr = "", &core.ShareError{Reason: "test"}
	hits, err := Run(env, Query{Text: "local"})
	if err != nil || len(hits) != 1 {
		t.Fatalf("hits %+v, err %v", hits, err)
	}
	_, err = Run(env, Query{Text: "local", Hosts: []string{"windows"}})
	if !errors.Is(err, core.ErrShareUnavailable) {
		t.Errorf("err = %v, want share unavailable", err)
	}
}

func TestRunSubagentTranscripts(t *testing.T) {
	env := testEnv(t)
	p := filepath.Join(projectsDir(env, "fedora"), "-p")
	writeTranscript(t, filepath.Join(p, "parent.jsonl"), 1, false, userLine(t, 1, "/p", "hello"))
	sub := filepath.Join(p, "parent", "subagents", "workflows", "wf_1", "agent-abc123.jsonl")
	writeTranscript(t, sub, 2, false, userLine(t, 2, "/p", "subagent secret word"))
	mustWrite(t, filepath.Join(p, "parent", "subagents", "workflows", "wf_1", "journal.jsonl"), userLine(t, 3, "/p", "secret word in journal"))
	hits, err := Run(env, Query{Text: "secret word"})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Session != "agent-abc123" || hits[0].Path != sub {
		t.Errorf("got %+v", hits)
	}
}

func TestSnippet(t *testing.T) {
	long := strings.Repeat("a", 1000) + "MATCH" + strings.Repeat("ü", 1000)
	i := strings.Index(long, "MATCH")
	s := snippet(long, i, i+5)
	if !strings.HasPrefix(s, "…") || !strings.HasSuffix(s, "…") || !strings.Contains(s, "MATCH") {
		t.Errorf("snippet %q", s)
	}
	if n := len([]rune(s)); n != 2*snippetRadius+5+2 {
		t.Errorf("snippet has %d runes", n)
	}
	if s := snippet("short\n\ttext", 0, 5); s != "short text" {
		t.Errorf("short snippet %q", s)
	}
	huge := strings.Repeat("x", 5000)
	if n := len([]rune(snippet(huge, 0, 5000))); n > 2*snippetRadius+1 {
		t.Errorf("long match snippet has %d runes", n)
	}
}
