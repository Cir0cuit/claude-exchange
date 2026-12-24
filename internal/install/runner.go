package install

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Runner runs an external program (claude, systemctl, schtasks) and returns
// its combined output. Every external command of this package goes through
// one, so tests can replace it.
type Runner func(name string, args ...string) (string, error)

// commandTimeout bounds every external command, so a hanging CLI cannot
// hang install, uninstall or doctor.
const commandTimeout = 2 * time.Minute

// ExecRunner runs the program for real.
func ExecRunner(name string, args ...string) (string, error) {
	return execRun(nil, name, args...)
}

// ExecRunnerEnv is ExecRunner with extra environment variables ("K=V").
func ExecRunnerEnv(extra []string) Runner {
	return func(name string, args ...string) (string, error) {
		return execRun(extra, name, args...)
	}
}

func execRun(extra []string, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	if len(extra) > 0 {
		cmd.Env = append(os.Environ(), extra...)
	}
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return text, fmt.Errorf("%s did not finish within %s", name, commandTimeout)
	}
	if err != nil {
		if text != "" {
			return text, fmt.Errorf("%s %s failed: %s", filepath.Base(name), strings.Join(args, " "), firstLine(text))
		}
		return text, fmt.Errorf("%s %s failed: %w", filepath.Base(name), strings.Join(args, " "), err)
	}
	return text, nil
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(line)
}

// findClaude looks the Claude CLI up in PATH, then in ~/.local/bin.
func findClaude(home string) string {
	if p, err := exec.LookPath("claude"); err == nil {
		return p
	}
	name := "claude"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	p := filepath.Join(home, ".local", "bin", name)
	if _, err := exec.LookPath(p); err == nil {
		return p
	}
	return ""
}
