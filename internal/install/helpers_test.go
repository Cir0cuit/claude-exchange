package install

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// linuxSettings has the shape of a Linux settings.json as Claude Code writes
// it; every value is invented.
const linuxSettings = `{
  "cleanupPeriodDays": 30,
  "env": {
    "EXAMPLE_CACHE": "1",
    "EXAMPLE_TTL_S": "3600"
  },
  "model": "opus",
  "disableClaudeAiConnectors": true,
  "skillOverrides": {
    "example-skills:browser": "off",
    "garden": "on"
  },
  "deniedMcpServers": [
    {
      "serverName": "example-crawler"
    }
  ],
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {
            "type": "command",
            "command": "/home/user/.claude/hooks/gauge.sh",
            "timeout": 10
          }
        ]
      },
      {
        "matcher": "mcp__example__.*",
        "hooks": [
          {
            "type": "command",
            "command": "/home/user/.claude/hooks/ensure.sh"
          }
        ]
      }
    ]
  },
  "enableWorkflows": true,
  "statusLine": {
    "type": "command",
    "command": "bash /home/user/.claude/statusline.sh"
  },
  "enabledPlugins": {
    "example@example": true,
    "frontend-design@claude-plugins-official": false
  },
  "extraKnownMarketplaces": {
    "example": {
      "source": {
        "source": "github",
        "repo": "example/example"
      }
    }
  },
  "effortLevel": "high",
  "modelSettings": {
    "claude-opus-5": {
      "effortLevel": "high",
      "autoCompactWindow": 400000
    }
  },
  "tui": "default",
  "autoCompactEnabled": true,
  "agentPushNotifEnabled": true
}
`

// windowsSettings has the shape of the Windows host's settings.json, with an
// unrelated SessionStart hook already present; every value is invented.
const windowsSettings = `{
  "cleanupPeriodDays": 30,
  "env": {
    "EXAMPLE_TOKEN": "fake-value-0000"
  },
  "attribution": {
    "commit": "",
    "pr": "",
    "sessionUrl": false
  },
  "permissions": {
    "allow": [
      "Bash(git status:*)",
      "WebSearch"
    ],
    "defaultMode": "default"
  },
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "*",
        "hooks": [
          {
            "type": "command",
            "command": "python -X utf8 \"C:/Users/user/.claude/skills/gauge/gate.py\"",
            "timeout": 5
          }
        ]
      }
    ],
    "PreCompact": [
      {
        "matcher": "",
        "hooks": [
          {
            "type": "command",
            "command": "python -X utf8 \"C:/Users/user/.claude/skills/gauge/restore.py\" save",
            "timeout": 30
          }
        ]
      }
    ],
    "SessionStart": [
      {
        "matcher": "startup",
        "hooks": [
          {
            "type": "command",
            "command": "python -X utf8 \"C:/Users/user/.claude/skills/gauge/restore.py\" env",
            "timeout": 10
          }
        ]
      },
      {
        "matcher": "resume",
        "hooks": [
          {
            "type": "command",
            "command": "python -X utf8 \"C:/Users/user/.claude/skills/gauge/restore.py\" inject",
            "timeout": 10
          }
        ]
      }
    ]
  },
  "statusLine": {
    "type": "command",
    "command": "bash \"C:/Users/user/.claude/statusline.sh\"",
    "refreshInterval": 30
  },
  "enabledPlugins": {
    "example@example": true
  },
  "autoUpdatesChannel": "latest",
  "skipAutoPermissionPrompt": true
}
`

// testEnv is an isolated environment: every CLAUDE_EXCHANGE_* path in temp dirs, PATH
// pointing at an empty folder so no real program can be found.
type testEnv struct {
	home, share, claudeDir, claudeJSON, configDir, stateDir, pathDir string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	root := t.TempDir()
	te := &testEnv{
		home:       filepath.Join(root, "home"),
		share:      filepath.Join(root, "share", "claude-exchange"),
		claudeDir:  filepath.Join(root, "home", ".claude"),
		claudeJSON: filepath.Join(root, "home", ".claude.json"),
		configDir:  filepath.Join(root, "config"),
		stateDir:   filepath.Join(root, "state"),
		pathDir:    filepath.Join(root, "path"),
	}
	for _, d := range []string{te.home, te.share, te.claudeDir, te.pathDir} {
		must(t, os.MkdirAll(d, 0o755))
	}
	writeFile(t, filepath.Join(te.share, core.MarkerFile), "1")
	writeFile(t, filepath.Join(te.share, "bin", "VERSION"), "v2\n")
	writeFile(t, filepath.Join(te.share, "bin", "claude-exchange-linux-amd64"), "binary v2")
	writeFile(t, filepath.Join(te.share, "bin", "claude-exchange-windows-amd64.exe"), "binary v2 windows")
	writeFile(t, filepath.Join(te.share, "bin", "claude-exchangew-windows-amd64.exe"), "binary v2 windowless")
	writeFile(t, filepath.Join(te.share, "skill", "claude-exchange", "SKILL.md"), skillText("v2"))
	writeFile(t, filepath.Join(te.share, "skill", "claude-exchange", "ref", "notes.md"), "notes\n")
	writeFile(t, filepath.Join(te.share, "skill", "VERSION"), "v2\n")

	t.Setenv("CLAUDE_EXCHANGE_HOME", te.home)
	t.Setenv("CLAUDE_EXCHANGE_CONFIG_DIR", te.configDir)
	t.Setenv("CLAUDE_EXCHANGE_STATE_DIR", te.stateDir)
	t.Setenv("CLAUDE_EXCHANGE_SHARE", te.share)
	t.Setenv("CLAUDE_EXCHANGE_CLAUDE_DIR", te.claudeDir)
	t.Setenv("CLAUDE_EXCHANGE_CLAUDE_JSON", te.claudeJSON)
	t.Setenv("CLAUDE_EXCHANGE_SCRATCH", filepath.Join(root, "scratch"))
	t.Setenv("CLAUDE_EXCHANGE_HOST", "")
	t.Setenv("CLAUDE_EXCHANGE_REMOTE", "")
	t.Setenv("CLAUDE_EXCHANGE_SSH_CONFIG", "")
	t.Setenv(packageDone, "")
	t.Setenv("CLAUDE_EXCHANGE_NOW", "2026-12-19T10:00:00Z")
	t.Setenv("PATH", te.pathDir)
	return te
}

func (te *testEnv) load(t *testing.T) *core.Env {
	t.Helper()
	env, err := core.Load()
	if err != nil {
		t.Fatal(err)
	}
	return env
}

// fakeClaude puts a do-nothing "claude" in PATH so findClaude succeeds; the
// fake runner never executes it.
func (te *testEnv) fakeClaude(t *testing.T) string {
	name := "claude"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	p := filepath.Join(te.pathDir, name)
	writeFile(t, p, "#!/bin/sh\nexit 0\n")
	must(t, os.Chmod(p, 0o755))
	return p
}

// fakeRunner records calls and answers from a table keyed by the command
// line without the program's directory.
type fakeRunner struct {
	mu      sync.Mutex
	calls   []string
	fail    map[string]bool
	outputs map[string]string
}

func newFakeRunner() *fakeRunner {
	return &fakeRunner{fail: map[string]bool{}, outputs: map[string]string{
		"systemctl --user is-enabled " + unitTimer: "enabled",
		"systemctl --user is-enabled " + unitFinal: "enabled",
	}}
}

func (f *fakeRunner) run(name string, args ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	line := strings.Join(append([]string{strings.TrimSuffix(filepath.Base(name), ".exe")}, args...), " ")
	f.calls = append(f.calls, line)
	for prefix := range f.fail {
		if strings.HasPrefix(line, prefix) {
			return "", os.ErrPermission
		}
	}
	return f.outputs[line], nil
}

func (f *fakeRunner) called(prefix string) int {
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

// skillText is a SKILL.md of ours that says which version it is.
func skillText(version string) string {
	return "---\nname: claude-exchange\n---\nRun `~/.local/share/claude-exchange/claude-exchange status`.\n\nskill " + version + "\n"
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(path), 0o755))
	must(t, os.WriteFile(path, []byte(content), 0o644))
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
