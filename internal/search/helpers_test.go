package search

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// testEnv builds an isolated environment: host "fedora", a share with the
// marker file, and every CLAUDE_EXCHANGE_* path inside a temp dir.
func testEnv(t testing.TB) *core.Env {
	t.Helper()
	base := t.TempDir()
	share := filepath.Join(base, "share")
	mustWrite(t, filepath.Join(share, ".cx-root"), "1")
	t.Setenv("CLAUDE_EXCHANGE_HOME", filepath.Join(base, "home"))
	t.Setenv("CLAUDE_EXCHANGE_CONFIG_DIR", filepath.Join(base, "config"))
	t.Setenv("CLAUDE_EXCHANGE_STATE_DIR", filepath.Join(base, "state"))
	t.Setenv("CLAUDE_EXCHANGE_SHARE", share)
	t.Setenv("CLAUDE_EXCHANGE_HOST", "fedora")
	t.Setenv("CLAUDE_EXCHANGE_CLAUDE_DIR", filepath.Join(base, "claude"))
	t.Setenv("CLAUDE_EXCHANGE_CLAUDE_JSON", filepath.Join(base, "claude.json"))
	t.Setenv("CLAUDE_EXCHANGE_SCRATCH", filepath.Join(base, "scratch"))
	t.Setenv("CLAUDE_EXCHANGE_NOW", "")
	env, err := core.Load()
	if err != nil {
		t.Fatal(err)
	}
	if env.ShareRoot == "" {
		t.Fatalf("share not found: %v", env.ShareErr)
	}
	return env
}

func mustWrite(t testing.TB, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// setMtime gives a file a fixed modification time.
func setMtime(t testing.TB, path string, mt time.Time) {
	t.Helper()
	if err := os.Chtimes(path, mt, mt); err != nil {
		t.Fatal(err)
	}
}

func ts(minute int) string {
	return time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC).Add(time.Duration(minute) * time.Minute).Format("2006-01-02T15:04:05.000Z")
}

func jsonLine(t testing.TB, v map[string]any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// userLine builds a user transcript line; content is a string or blocks.
func userLine(t testing.TB, minute int, cwd string, content any, extra ...map[string]any) string {
	m := map[string]any{
		"type": "user", "timestamp": ts(minute), "cwd": cwd, "sessionId": "s",
		"message": map[string]any{"role": "user", "content": content},
	}
	for _, e := range extra {
		for k, v := range e {
			m[k] = v
		}
	}
	return jsonLine(t, m)
}

func assistantLine(t testing.TB, minute int, cwd string, blocks ...map[string]any) string {
	return jsonLine(t, map[string]any{
		"type": "assistant", "timestamp": ts(minute), "cwd": cwd, "sessionId": "s",
		"message": map[string]any{"role": "assistant", "content": blocks},
	})
}

func text(s string) map[string]any { return map[string]any{"type": "text", "text": s} }

func toolUse(name string, input map[string]any) map[string]any {
	return map[string]any{"type": "tool_use", "id": "t1", "name": name, "input": input}
}

func toolResult(content any) map[string]any {
	return map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": content}
}

// writeTranscript writes lines joined by "\n" (or "\r\n") and sets the
// file's mtime to the last line's minute.
func writeTranscript(t testing.TB, path string, mtimeMinute int, crlf bool, lines ...string) {
	t.Helper()
	sep := "\n"
	if crlf {
		sep = "\r\n"
	}
	mustWrite(t, path, strings.Join(lines, sep)+sep)
	mt, _ := time.Parse(time.RFC3339, ts(mtimeMinute))
	setMtime(t, path, mt)
}

func projectsDir(env *core.Env, host string) string {
	return filepath.Join(env.ClaudeDirOf(host), "projects")
}
