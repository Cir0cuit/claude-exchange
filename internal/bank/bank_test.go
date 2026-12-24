package bank

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

const testNow = "2026-12-19T10:00:00Z"

// newShare isolates every CLAUDE_EXCHANGE_* path in temp dirs and returns a share root
// with its marker.
func newShare(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	share := filepath.Join(base, "share", "claude-exchange")
	if err := os.MkdirAll(share, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(share, core.MarkerFile), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(share, 0o777); err != nil { // an exchange for every account
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	t.Setenv("CLAUDE_EXCHANGE_HOME", home)
	t.Setenv("CLAUDE_EXCHANGE_CONFIG_DIR", filepath.Join(home, "config"))
	t.Setenv("CLAUDE_EXCHANGE_STATE_DIR", filepath.Join(home, "state"))
	t.Setenv("CLAUDE_EXCHANGE_CLAUDE_DIR", filepath.Join(home, "claude"))
	t.Setenv("CLAUDE_EXCHANGE_CLAUDE_JSON", filepath.Join(home, "claude.json"))
	t.Setenv("CLAUDE_EXCHANGE_SCRATCH", filepath.Join(home, "scratch"))
	t.Setenv("CLAUDE_EXCHANGE_SHARE", share)
	return share
}

// envAs loads an Env for host at the RFC3339 time now, on the share set up
// by newShare.
func envAs(t *testing.T, host, now string) *core.Env {
	t.Helper()
	t.Setenv("CLAUDE_EXCHANGE_HOST", host)
	t.Setenv("CLAUDE_EXCHANGE_NOW", now)
	env, err := core.Load()
	if err != nil {
		t.Fatalf("core.Load: %v", err)
	}
	if env.ShareErr != nil {
		t.Fatalf("share not found: %v", env.ShareErr)
	}
	return env
}

func newEnv(t *testing.T) *core.Env {
	t.Helper()
	newShare(t)
	return envAs(t, "fedora", testNow)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func wantErr(t *testing.T, err error, substr string) {
	t.Helper()
	if err == nil {
		t.Fatalf("want an error containing %q, got nil", substr)
	}
	if !strings.Contains(err.Error(), substr) {
		t.Fatalf("error %q does not contain %q", err, substr)
	}
}

func TestShareUnavailable(t *testing.T) {
	newShare(t)
	noMarker := t.TempDir()
	t.Setenv("CLAUDE_EXCHANGE_SHARE", noMarker)
	env := envAsAllowMissing(t)
	src := filepath.Join(t.TempDir(), "f.txt")
	writeFile(t, src, "x")

	calls := map[string]func() error{
		"Remember": func() error {
			_, err := Remember(env, Memory{Name: "a", Description: "d", Body: "b"})
			return err
		},
		"Forget":   func() error { return Forget(env, "a") },
		"Memories": func() error { _, err := Memories(env); return err },
		"ToolSave": func() error {
			_, _, err := ToolSave(env, Manifest{Name: "t", Description: "d"}, nil, false)
			return err
		},
		"Tools":         func() error { _, err := Tools(env, ""); return err },
		"HandoffCreate": func() error { _, err := HandoffCreate(env, Handoff{Title: "x"}); return err },
		"HandoffList":   func() error { _, err := HandoffList(env, "", ""); return err },
		"HandoffGet":    func() error { _, err := HandoffGet(env, "x"); return err },
		"HandoffClose":  func() error { _, err := HandoffClose(env, "x", ""); return err },
		"InboxPut": func() error {
			_, err := InboxPut(env, "debian", []string{src}, "", false)
			return err
		},
		"InboxList":   func() error { _, err := InboxList(env, ""); return err },
		"InboxRemove": func() error { return InboxRemove(env, "x") },
	}
	for name, call := range calls {
		err := call()
		if !errors.Is(err, core.ErrShareUnavailable) {
			t.Errorf("%s: error %v, want ErrShareUnavailable", name, err)
		}
	}
	entries, _ := os.ReadDir(noMarker)
	if len(entries) != 0 {
		t.Errorf("something was written to the unavailable share: %v", entries)
	}
}

func envAsAllowMissing(t *testing.T) *core.Env {
	t.Helper()
	t.Setenv("CLAUDE_EXCHANGE_HOST", "fedora")
	t.Setenv("CLAUDE_EXCHANGE_NOW", testNow)
	env, err := core.Load()
	if err != nil {
		t.Fatalf("core.Load: %v", err)
	}
	if env.ShareErr == nil {
		t.Fatal("expected the share to be unavailable")
	}
	return env
}

func TestNameValidation(t *testing.T) {
	env := newEnv(t)
	long := strings.Repeat("a", 81)
	for _, name := range []string{"", "  ", "a/b", `a\b`, "..", "a..b", ".hidden", long, "a:b"} {
		if _, err := Remember(env, Memory{Name: name, Description: "d", Body: "b"}); err == nil {
			t.Errorf("Remember accepted the name %q", name)
		}
		if _, _, err := ToolSave(env, Manifest{Name: name, Description: "d"}, nil, false); err == nil {
			t.Errorf("ToolSave accepted the name %q", name)
		}
		if err := Forget(env, name); err == nil {
			t.Errorf("Forget accepted the name %q", name)
		}
		if _, err := HandoffGet(env, name); err == nil {
			t.Errorf("HandoffGet accepted the id %q", name)
		}
		if err := InboxRemove(env, name); err == nil {
			t.Errorf("InboxRemove accepted the name %q", name)
		}
	}
	if _, err := Remember(env, Memory{Name: "MEMORY", Description: "d", Body: "b"}); err == nil {
		t.Error("Remember accepted the reserved name MEMORY")
	}
	if _, _, err := ToolSave(env, Manifest{Name: "INDEX.md", Description: "d"}, nil, false); err == nil {
		t.Error("ToolSave accepted the reserved name INDEX.md")
	}
	if _, err := Remember(env, Memory{Name: strings.Repeat("a", 80), Description: "d", Body: "b"}); err != nil {
		t.Errorf("an 80-character name was refused: %v", err)
	}
}
