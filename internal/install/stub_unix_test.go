//go:build !windows

package install

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestInstallWithStubPrograms runs Install, Doctor and Uninstall with the
// real runner against stub systemctl and claude executables. PATH holds
// only the stub folder, and the test checks that every external program
// resolves to a stub before anything runs.
func TestInstallWithStubPrograms(t *testing.T) {
	te := newTestEnv(t)
	log := filepath.Join(t.TempDir(), "calls.log")
	// Only shell builtins: PATH holds nothing but the stubs.
	for _, name := range []string{"systemctl", "claude"} {
		stub := `#!/bin/sh
echo "` + name + ` $*" >> "` + log + `"
case "$2" in is-enabled) echo enabled ;; esac
exit 0
`
		p := filepath.Join(te.pathDir, name)
		writeFile(t, p, stub)
		must(t, os.Chmod(p, 0o755))
	}
	for _, name := range []string{"systemctl", "claude"} {
		got, err := exec.LookPath(name)
		if err != nil || got != filepath.Join(te.pathDir, name) {
			t.Fatalf("%s resolves to %q (%v), not the stub; refusing to run", name, got, err)
		}
	}
	for _, name := range []string{"sudo", "schtasks"} {
		if p, err := exec.LookPath(name); err == nil {
			t.Fatalf("%s is reachable at %s; refusing to run", name, p)
		}
	}
	writeFile(t, filepath.Join(te.claudeDir, "settings.json"), linuxSettings)

	var out bytes.Buffer
	err := Install(Options{exe: filepath.Join(te.share, "bin", "cx-linux-amd64")}, &out)
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out.String())
	}
	env := te.load(t)
	calls := readFile(t, log)
	for _, want := range []string{
		"claude mcp remove --scope user exchange\n",
		`claude mcp add-json --scope user exchange {"type":"stdio","command":"` + env.LocalBin + `","args":["mcp"]}` + "\n",
		"systemctl --user show-environment\n",
		"systemctl --user daemon-reload\n",
		"systemctl --user enable --now " + unitTimer + " " + unitFinal + "\n",
	} {
		if !strings.Contains(calls, want) {
			t.Errorf("stub log lacks %q:\n%s", want, calls)
		}
	}

	writeFile(t, te.claudeJSON, `{"mcpServers":{"exchange":{"type":"stdio","command":"`+env.LocalBin+`","args":["mcp"]}}}`)
	out.Reset()
	if err := Doctor(env, &out); err != nil {
		t.Fatalf("doctor: %v\n%s", err, out.String())
	}

	out.Reset()
	if err := Uninstall(Options{}, &out); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out.String())
	}
	calls = readFile(t, log)
	if !strings.Contains(calls, "claude mcp remove --scope user exchange\n") ||
		!strings.Contains(calls, "systemctl --user disable --now "+unitTimer+" "+unitFinal+"\n") {
		t.Errorf("uninstall calls:\n%s", calls)
	}
	if readFile(t, filepath.Join(te.claudeDir, "settings.json")) != linuxSettings {
		t.Error("settings.json not restored")
	}
}
