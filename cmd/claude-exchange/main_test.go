package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

func isolate(t *testing.T) {
	t.Helper()
	root := t.TempDir()
	share := filepath.Join(root, "share")
	if err := os.MkdirAll(filepath.Join(root, "home", ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(share, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(share, core.MarkerFile), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_EXCHANGE_HOME", filepath.Join(root, "home"))
	t.Setenv("CLAUDE_EXCHANGE_CONFIG_DIR", filepath.Join(root, "config"))
	t.Setenv("CLAUDE_EXCHANGE_STATE_DIR", filepath.Join(root, "state"))
	t.Setenv("CLAUDE_EXCHANGE_SHARE", share)
	t.Setenv("CLAUDE_EXCHANGE_HOST", "fedora")
	t.Setenv("CLAUDE_EXCHANGE_CLAUDE_DIR", filepath.Join(root, "home", ".claude"))
	t.Setenv("CLAUDE_EXCHANGE_CLAUDE_JSON", filepath.Join(root, "home", ".claude.json"))
	t.Setenv("CLAUDE_EXCHANGE_SCRATCH", filepath.Join(root, "scratch"))
}

// The session hooks are not run here: they start a detached `claude-exchange sync`
// through os.Executable, which would be the test binary.
func TestRun(t *testing.T) {
	isolate(t)
	tests := []struct {
		name   string
		argv   []string
		code   int
		stdout string
		stderr string
		silent bool
	}{
		{"no arguments", nil, 0, "Usage: claude-exchange <command>", "", false},
		{"version", []string{"version"}, 0, "claude-exchange dev (", "", false},
		{"help for a command", []string{"help", "search"}, 0, "claude-exchange search [QUERY]", "", false},
		{"--help on a command", []string{"diff", "--help"}, 0, "--include-decided", "", false},
		{"unknown command", []string{"frobnicate"}, 1, "", `unknown command "frobnicate"`, false},
		{"status", []string{"status"}, 0, "This host: fedora", "", false},
		{"tool error", []string{"handoff", "show", "missing-id"}, 1, "", "claude-exchange: ", false},
		{"bad option", []string{"search", "x", "--bogus", "1"}, 1, "", "unknown option --bogus", false},
		{"quiet sync", []string{"sync", "--quiet"}, 0, "", "", true},
		{"loud sync", []string{"sync"}, 0, "Synced fedora", "", false},
		{"unknown hook", []string{"hook", "nonsense"}, 0, "", "unknown hook", false},
		{"install stray argument", []string{"install", "extra"}, 1, "", "unexpected argument", false},
		{"install help", []string{"install", "--help"}, 0, "claude-exchange install: join an exchange", "", false},
		{"install options", []string{"install", "--help"}, 0, "-no-scheduler", "", false},
		{"help for a setup command", []string{"help", "init"}, 0, "-remote", "", false},
		{"doctor help", []string{"doctor", "--help"}, 0, "claude-exchange doctor: check the setup", "", false},
		{"uninstall help", []string{"uninstall", "--help"}, 0, "-dry-run", "", false},
		{"mcp help", []string{"mcp", "-h"}, 0, "claude-exchange mcp: run the MCP server", "", false},
		{"hook help", []string{"hook", "--help"}, 0, "session-start or session-end", "", false},
		{"init without a folder", []string{"init"}, 1, "", "claude-exchange init --share PATH", false},
		{"deploy without a release", []string{"deploy"}, 1, "", "unpack a release archive", false},
		{"deploy stray argument", []string{"deploy", "extra"}, 1, "", "unexpected argument", false},
		{"usage names review", []string{"help"}, 0, "review [--notes FILE] [--timeout 60m] [--no-open]", "", false},
		{"review with nothing to review", []string{"review", "--no-open"}, 0, "Nothing to review.\n", "", false},
		{"review stray argument", []string{"review", "extra"}, 1, "", "unexpected argument", false},
		{"review bad time", []string{"review", "--timeout", "0"}, 1, "", "--timeout must be a time such as 30m", false},
		{"review missing notes", []string{"review", "--notes", "no-such-file.json"}, 1, "", "claude-exchange: cannot read the notes file no-such-file.json", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var out, errb bytes.Buffer
			code := run(tc.argv, strings.NewReader(""), &out, &errb)
			if code != tc.code {
				t.Errorf("exit code %d, want %d (stderr %q)", code, tc.code, errb.String())
			}
			if !strings.Contains(out.String(), tc.stdout) || !strings.Contains(errb.String(), tc.stderr) {
				t.Errorf("stdout %q / stderr %q, want %q / %q", out.String(), errb.String(), tc.stdout, tc.stderr)
			}
			if tc.silent && out.Len()+errb.Len() > 0 {
				t.Errorf("expected no output, got %q %q", out.String(), errb.String())
			}
		})
	}
}

// A quiet sync (timer, logout) without the share succeeds with one line on
// stderr; an interactive one fails.
func TestQuietSyncWithoutShare(t *testing.T) {
	isolate(t)
	t.Setenv("CLAUDE_EXCHANGE_SHARE", t.TempDir()) // no .cx-root marker
	var out, errb bytes.Buffer
	if code := run([]string{"sync", "--quiet", "--wait"}, strings.NewReader(""), &out, &errb); code != 0 || out.Len() != 0 ||
		!strings.Contains(errb.String(), "not available") {
		t.Errorf("quiet: code %d, stdout %q, stderr %q", code, out.String(), errb.String())
	}
	errb.Reset()
	if code := run([]string{"sync"}, strings.NewReader(""), &out, &errb); code != 1 {
		t.Errorf("interactive sync without share: code %d", code)
	}
}
