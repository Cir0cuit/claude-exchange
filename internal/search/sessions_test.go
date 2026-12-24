package search

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSessions(t *testing.T) {
	env := testEnv(t)
	p := filepath.Join(projectsDir(env, "fedora"), "-home-u-alpha")
	long := strings.Repeat("word ", 100)
	writeTranscript(t, filepath.Join(p, "s1.jsonl"), 30, false,
		jsonLine(t, map[string]any{"type": "file-history-snapshot", "snapshot": map[string]any{}}),
		userLine(t, 10, "/home/u/alpha", "<command-name>/effort</command-name>"),
		userLine(t, 11, "/home/u/alpha", "caveat", map[string]any{"isMeta": true}),
		userLine(t, 12, "/home/u/alpha", []any{toolResult("result")}),
		userLine(t, 13, "/home/u/alpha", "  The real\nfirst prompt "+long),
		assistantLine(t, 20, "/home/u/alpha", text("answer")),
		jsonLine(t, map[string]any{"type": "last-prompt", "sessionId": "s1"}),
	)
	writeTranscript(t, filepath.Join(p, "s1", "subagents", "agent-a1.jsonl"), 15, false, userLine(t, 15, "/home/u/alpha", "sub"))
	writeTranscript(t, filepath.Join(p, "s1", "subagents", "workflows", "wf", "agent-a2.jsonl"), 16, false, userLine(t, 16, "/home/u/alpha", "sub"))
	writeTranscript(t, filepath.Join(projectsDir(env, "fedora"), "-home-u-beta", "s2.jsonl"), 40, false,
		userLine(t, 40, "/home/u/beta", "beta prompt"))
	writeTranscript(t, filepath.Join(env.HostDir("windows"), "claude", "projects", "C--Users-u", "w1.jsonl"), 35, false,
		userLine(t, 35, `C:\Users\u`, "windows prompt"))

	all, err := Sessions(env, "", "", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, s := range all {
		ids = append(ids, s.Host+"/"+s.ID)
	}
	if got := strings.Join(ids, " "); got != "fedora/s2 windows/w1 fedora/s1" {
		t.Errorf("sessions = %s", got)
	}

	s1 := all[2]
	start, _ := time.Parse(time.RFC3339, ts(10))
	end, _ := time.Parse(time.RFC3339, ts(20))
	if !s1.Start.Equal(start) || !s1.End.Equal(end) {
		t.Errorf("start %v end %v", s1.Start, s1.End)
	}
	if s1.Subagents != 2 || s1.Project != "/home/u/alpha" || s1.SizeBytes == 0 {
		t.Errorf("s1 = %+v", s1)
	}
	if !strings.HasPrefix(s1.FirstPrompt, "The real first prompt word") || len([]rune(s1.FirstPrompt)) != firstPromptLen || !strings.HasSuffix(s1.FirstPrompt, "…") {
		t.Errorf("first prompt %q", s1.FirstPrompt)
	}

	since, _ := time.Parse(time.RFC3339, ts(32))
	tests := []struct {
		host, project string
		since         time.Time
		limit         int
		want          string
	}{
		{"fedora", "", time.Time{}, 0, "s2 s1"},
		{"windows", "", time.Time{}, 0, "w1"},
		{"", "alpha", time.Time{}, 0, "s1"},
		{"", "", since, 0, "s2 w1"},
		{"", "", time.Time{}, 1, "s2"},
	}
	for _, tc := range tests {
		got, err := Sessions(env, tc.host, tc.project, tc.since, tc.limit)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, s := range got {
			ids = append(ids, s.ID)
		}
		if strings.Join(ids, " ") != tc.want {
			t.Errorf("%+v: got %v", tc, ids)
		}
	}
	if _, err := Sessions(env, "nohost", "", time.Time{}, 0); err == nil {
		t.Error("unknown host accepted")
	}
}
