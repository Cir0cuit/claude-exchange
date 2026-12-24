package search

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

func renderFixture(t *testing.T, env *core.Env) string {
	t.Helper()
	path := filepath.Join(projectsDir(env, "fedora"), "-p", "0a1b2c3d-render.jsonl")
	writeTranscript(t, path, 9, false,
		userLine(t, 1, "/p", "first question"),
		userLine(t, 1, "/p", "hidden meta", map[string]any{"isMeta": true}),
		assistantLine(t, 2, "/p", text("first answer"), toolUse("Bash", map[string]any{"command": "ls -la\n/tmp", "description": "List"})),
		userLine(t, 3, "/p", []any{toolResult("total 0\nfile-a\nfile-b")}),
		assistantLine(t, 4, "/p", toolUse("Read", map[string]any{"file_path": "/etc/hosts"})),
		assistantLine(t, 4, "/p", toolUse("Custom", map[string]any{"x": 1, "y": []int{2}})),
		userLine(t, 5, "/p", "second question about zebras"),
		assistantLine(t, 6, "/p", text("second answer")),
		userLine(t, 7, "/p", "third question"),
		userLine(t, 8, "/p", "summary of zebras", map[string]any{"isCompactSummary": true}),
	)
	return path
}

func TestRenderFormat(t *testing.T) {
	env := testEnv(t)
	renderFixture(t, env)
	out, next, err := Render(env, "", "0a1b2c3d-render", RenderOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if next != 0 {
		t.Errorf("next = %d, want 0", next)
	}
	for _, want := range []string{
		"] USER: first question\nASSISTANT: first answer\nTOOL Bash: ls -la /tmp\n",
		"TOOL Read: /etc/hosts\n",
		`TOOL Custom: {"x":1,"y":[2]}`,
		"] COMPACT SUMMARY: summary of zebras",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "hidden meta") || strings.Contains(out, "file-a") {
		t.Errorf("meta line or tool result shown without IncludeResults:\n%s", out)
	}
	out, _, _ = Render(env, "fedora", "0a1b2c3d", RenderOpts{IncludeResults: true}) // unique prefix
	if !strings.Contains(out, "RESULT: total 0 file-a file-b") {
		t.Errorf("result missing:\n%s", out)
	}
}

func TestRenderGrep(t *testing.T) {
	env := testEnv(t)
	renderFixture(t, env)
	out, _, err := Render(env, "fedora", "0a1b2c3d-render", RenderOpts{Grep: "ZEBRAS"})
	if err != nil {
		t.Fatal(err)
	}
	// Chunks: 1 first question, 3 answer+Bash, 5 Read, 6 Custom, 7 second question,
	// 8 second answer, 9 third question, 10 summary. Contiguous groups merge.
	want := "--- line 6 ---\nTOOL Custom: {\"x\":1,\"y\":[2]}\n" +
		"[2026-12-18 ##:05] USER: second question about zebras\n" +
		"ASSISTANT: second answer\n" +
		"[2026-12-18 ##:07] USER: third question\n" +
		"[2026-12-18 ##:08] COMPACT SUMMARY: summary of zebras\n"
	if normaliseHours(out) != want {
		t.Errorf("grep output:\n%s\nwant:\n%s", out, want)
	}
	out, next, _ := Render(env, "fedora", "0a1b2c3d-render", RenderOpts{Grep: "absent"})
	if next != 0 || !strings.Contains(out, "No entries matching") {
		t.Errorf("no-match output %q", out)
	}
}

// normaliseHours replaces the hour of "[YYYY-MM-DD HH:MM]" stamps, which
// depend on the local time zone.
func normaliseHours(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '[' && i+17 < len(s) && s[i+11] == ' ' && s[i+14] == ':' {
			sb.WriteString(s[i : i+12])
			sb.WriteString("##")
			i += 13
			continue
		}
		sb.WriteByte(s[i])
	}
	return sb.String()
}

func TestRenderPaging(t *testing.T) {
	env := testEnv(t)
	var lines []string
	for i := range 50 {
		lines = append(lines, userLine(t, i, "/p", fmt.Sprintf("message %02d %s", i, strings.Repeat("x", 80))))
	}
	writeTranscript(t, filepath.Join(projectsDir(env, "fedora"), "-p", "paged.jsonl"), 50, false, lines...)

	var all strings.Builder
	from, pages := 1, 0
	for {
		out, next, err := Render(env, "fedora", "paged", RenderOpts{FromLine: from, MaxChars: 1000})
		if err != nil {
			t.Fatal(err)
		}
		if len(out) > 1000 {
			t.Errorf("page of %d chars exceeds MaxChars", len(out))
		}
		all.WriteString(out)
		pages++
		if next == 0 {
			break
		}
		if next <= from {
			t.Fatalf("next %d does not advance from %d", next, from)
		}
		from = next
	}
	for i := range 50 {
		if c := strings.Count(all.String(), fmt.Sprintf("message %02d ", i)); c != 1 {
			t.Errorf("message %d shown %d times", i, c)
		}
	}
	if pages < 5 {
		t.Errorf("only %d pages", pages)
	}
}

func TestRenderResolvesSessions(t *testing.T) {
	env := testEnv(t)
	p := filepath.Join(projectsDir(env, "fedora"), "-p")
	writeTranscript(t, filepath.Join(p, "abcdef01-x.jsonl"), 1, false, userLine(t, 1, "/p", "one"))
	writeTranscript(t, filepath.Join(p, "abcdef02-y.jsonl"), 1, false, userLine(t, 1, "/p", "two"))
	sub := filepath.Join(p, "abcdef01-x", "subagents", "agent-a77.jsonl")
	writeTranscript(t, sub, 1, false, userLine(t, 1, "/p", "from the subagent"))
	win := filepath.Join(env.HostDir("windows"), "claude", "projects", "C--Users-u", "win-1.jsonl")
	writeTranscript(t, win, 1, false, userLine(t, 1, `C:\Users\u`, "from windows"))

	outside := filepath.Join(t.TempDir(), "secret.jsonl")
	mustWrite(t, outside, userLine(t, 1, "/", "secret"))
	link := filepath.Join(p, "link.jsonl")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(env.ClaudeDir, ".credentials.json"), `{"token":"fake"}`)

	tests := []struct {
		host, session string
		want          string // substring of output, or "ERR:" + substring of error
	}{
		{"", "abcdef01-x", "USER: one"},
		{"fedora", "a77", "USER: from the subagent"},
		{"fedora", "agent-a77", "USER: from the subagent"},
		{"fedora", sub, "USER: from the subagent"},
		{"fedora", "projects/-p/abcdef02-y.jsonl", "USER: two"},
		{"windows", "win-1", "USER: from windows"},
		{"windows", win, "USER: from windows"},
		{"fedora", "abcdef0", "ERR:matches 2 transcripts"},
		{"fedora", "nope-nope", "ERR:no transcript"},
		{"fedora", "../../../etc/passwd", "ERR:refusing"},
		{"fedora", outside, "ERR:refusing"},
		{"fedora", link, "ERR:refusing"},
		{"fedora", filepath.Join(env.ClaudeDir, ".credentials.json"), "ERR:refusing"},
		{"fedora", "projects/../.credentials.json", "ERR:refusing"},
		{"fedora", win, "ERR:refusing"}, // another host's mirror is not fedora's Claude dir
		{"windows", filepath.Join(p, "abcdef01-x.jsonl"), "ERR:refusing"},
		{"nohost", "x", "ERR:no host"},
	}
	for _, tc := range tests {
		t.Run(tc.host+" "+tc.session, func(t *testing.T) {
			if _, err := os.Stat(link); err != nil && tc.session == link {
				t.Skip("symlinks do not work here")
			}
			out, _, err := Render(env, tc.host, tc.session, RenderOpts{})
			if want, isErr := strings.CutPrefix(tc.want, "ERR:"); isErr {
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("err = %v, want %q (output %q)", err, want, out)
				}
				return
			}
			if err != nil || !strings.Contains(out, tc.want) {
				t.Errorf("out %q err %v, want %q", out, err, tc.want)
			}
		})
	}
}
