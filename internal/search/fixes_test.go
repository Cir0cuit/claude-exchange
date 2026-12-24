package search

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// Every hit search reports inside a transcript can be found again with
// Render's grep, also inside long tool inputs, tool results (without
// IncludeResults) and long texts; the match is shown with its context.
func TestRenderGrepFindsWhatSearchFinds(t *testing.T) {
	env := testEnv(t)
	path := filepath.Join(projectsDir(env, "fedora"), "-p", "1111aaaa-grep.jsonl")
	writeTranscript(t, path, 9, false,
		userLine(t, 1, "/p", "start"),
		assistantLine(t, 2, "/p", toolUse("Write", map[string]any{"file_path": "/x.py", "content": strings.Repeat("a", 2000) + " zebraquokka here"})),
		userLine(t, 3, "/p", []any{toolResult(strings.Repeat("b", 1000) + " lemurxyz end")}),
		assistantLine(t, 4, "/p", text(strings.Repeat("c ", 3500)+"platypusq tail")),
		userLine(t, 5, "/p", "unrelated"),
	)
	for _, word := range []string{"zebraquokka", "lemurxyz", "platypusq"} {
		hits, err := Run(env, Query{Text: word})
		if err != nil || len(hits) != 1 {
			t.Fatalf("search %s: %v %+v", word, err, hits)
		}
		out, _, err := Render(env, "", "1111aaaa-grep", RenderOpts{Grep: word})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, word) || strings.Contains(out, "No entries") {
			t.Errorf("grep %s:\n%s", word, out)
		}
	}
}

// The three-hit cap is per session: subagents share their session's hits.
func TestHitCapCoversSubagents(t *testing.T) {
	env := testEnv(t)
	p := filepath.Join(projectsDir(env, "fedora"), "-p")
	writeTranscript(t, filepath.Join(p, "parent.jsonl"), 1, false, userLine(t, 1, "/p", "common word"))
	for i, id := range []string{"a1", "a2", "a3", "a4", "a5"} {
		writeTranscript(t, filepath.Join(p, "parent", "subagents", "agent-"+id+".jsonl"), 2+i, false,
			userLine(t, 2+i, "/p", "common word one"), userLine(t, 2+i, "/p", "common word two"))
	}
	writeTranscript(t, filepath.Join(p, "other.jsonl"), 1, false, userLine(t, 0, "/p", "common word elsewhere"))
	hits, err := Run(env, Query{Text: "common word", In: []string{InTranscripts}})
	if err != nil {
		t.Fatal(err)
	}
	fromParent := 0
	other := false
	for _, h := range hits {
		if strings.HasPrefix(h.Session, "agent-") || h.Session == "parent" {
			fromParent++
		}
		other = other || h.Session == "other"
	}
	if fromParent != hitsPerSession || !other {
		t.Errorf("%d hits from one session (want %d), other session found: %v", fromParent, hitsPerSession, other)
	}
}

// Two hits in one small file get different snippets: each stays on its
// line.
func TestFileHitSnippetsStayOnTheirLine(t *testing.T) {
	text := "---\nname: test-mem\ndescription: a wombat fact\n---\n" + strings.Repeat("filler line that is long enough to stand on its own here\n", 4) +
		"Wombats produce cube-shaped droppings, which is the wombat fact.\n"
	i := strings.Index(text, "wombat")
	j := strings.LastIndex(text, "Wombats")
	a, b := lineSnippet(text, i, i+6), lineSnippet(text, j, j+7)
	if a == b || strings.Contains(b, "description") {
		t.Errorf("snippets:\n%q\n%q", a, b)
	}
}

// Render tells a missing session from a wrong host and a short prefix.
func TestRenderMissingSessionHints(t *testing.T) {
	env := testEnv(t)
	writeTranscript(t, filepath.Join(projectsDir(env, "fedora"), "-p", "1234567890.jsonl"), 1, false, userLine(t, 1, "/p", "x"))
	_, _, err := Render(env, "", "abc", RenderOpts{})
	if !errors.Is(err, ErrNoTranscript) || !strings.Contains(err.Error(), "at least 6") {
		t.Errorf("short prefix: %v", err)
	}
	_, _, err = Render(env, "", "abcdefgh", RenderOpts{})
	if !errors.Is(err, ErrNoTranscript) || !strings.Contains(err.Error(), "host=") {
		t.Errorf("unknown id: %v", err)
	}
}

// Config search covers this host's own filtered claude.json on the share
// (its MCP servers), as it does for the other hosts.
func TestConfigSearchCoversOwnMCPServers(t *testing.T) {
	env := testEnv(t)
	mustWrite(t, filepath.Join(env.HostDir("fedora"), "claude.json"), `{"mcpServers":{"mcp-seeker":{"command":"npx"}}}`)
	mustWrite(t, env.ClaudeJSON, `{"oauthAccount":{"emailAddress":"FAKE@example.invalid"},"mcpServers":{"mcp-seeker":{"command":"npx"}}}`)
	hits, err := Run(env, Query{Text: "mcp-seeker", In: []string{InConfig}})
	if err != nil || len(hits) != 1 || hits[0].Host != "fedora" {
		t.Fatalf("hits %+v, %v", hits, err)
	}
	if hits, _ := Run(env, Query{Text: "FAKE@example", In: []string{InConfig}}); len(hits) != 0 {
		t.Errorf("the live .claude.json was searched: %+v", hits)
	}
}

// One project folder listed under two spellings is searched once.
func TestProjectSpellingsSearchedOnce(t *testing.T) {
	env := testEnv(t)
	proj := filepath.Join(t.TempDir(), "proj")
	mustWrite(t, filepath.Join(proj, "CLAUDE.md"), "unique-marker-123")
	slash := filepath.ToSlash(proj)
	mustWrite(t, env.ClaudeJSON, `{"projects":{"`+slash+`":{},"`+strings.Replace(slash, "/proj", "//proj", 1)+`":{},"`+slash+`/":{}}}`)
	hits, err := Run(env, Query{Text: "unique-marker-123", In: []string{InConfig}})
	if err != nil || len(hits) != 1 {
		t.Errorf("hits %+v, %v", hits, err)
	}
}
