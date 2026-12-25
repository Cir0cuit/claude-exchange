package install

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/mirror"
)

func TestRepair(t *testing.T) {
	te := newTestEnv(t)
	env := te.load(t)
	refs := filepath.Join(env.ClaudeDir, "skills", "g", "my refs")
	file := filepath.Join(env.ClaudeDir, "agents", "a.md")
	writeFile(t, filepath.Join(refs, "r.md"), "r")
	writeFile(t, file, "a")
	outside := filepath.Join(t.TempDir(), "project")
	tests := []struct {
		name, goos string
		p          mirror.FailedPath
		want       string
	}{
		{"folder on Windows", "windows", mirror.FailedPath{Path: refs, Folder: true, Denied: true}, `icacls "` + refs + `" /reset /T `},
		{"file on Windows", "windows", mirror.FailedPath{Path: file, Denied: true}, `icacls "` + file + `" /reset (`},
		{"project on Windows", "windows", mirror.FailedPath{Path: outside, Folder: true, Denied: true}, "Properties, Security"},
		{"project", "linux", mirror.FailedPath{Path: outside, Folder: true, Denied: true}, "namei -l " + core.ShellWord(outside)},
		{"held open", "windows", mirror.FailedPath{Path: file}, "another program has open"},
		{"on the exchange", "linux", mirror.FailedPath{Path: env.SharePath("hosts", "x"), Denied: true}, "it is on the exchange"},
		{"full", "linux", mirror.FailedPath{Path: env.ShareRoot, Folder: true}, "free some space"},
	}
	for _, tt := range tests {
		if got := repair(env, tt.p, tt.goos); !strings.Contains(got, tt.want) {
			t.Errorf("%s: %q lacks %q", tt.name, got, tt.want)
		}
	}
	if runtime.GOOS == "windows" {
		return
	}
	denied := mirror.FailedPath{Path: refs, Folder: true, Denied: true}
	if uid, _ := core.Owner("/"); uid != uint32(os.Getuid()) {
		other := *env
		other.ClaudeDir = "/"
		if got, want := repair(&other, denied, "linux"), fmt.Sprintf("Run: sudo chown -R %d %s", uid, core.ShellQuote(refs)); !strings.HasSuffix(got, want) {
			t.Errorf("another owner: %q, want %q", got, want)
		}
	}
	if got := repair(env, denied, "linux"); !strings.Contains(got, "getfacl") {
		t.Errorf("mode and owner are right: %q", got)
	}
	must(t, os.Chmod(refs, 0o400))
	t.Cleanup(func() { os.Chmod(refs, 0o700) })
	if got, want := repair(env, denied, "linux"), "chmod -R u+rX "+core.ShellQuote(refs); !strings.HasSuffix(got, want) {
		t.Errorf("wrong mode: %q, want %q", got, want)
	}
}

// doctor names a file from its first failed sync on, and says when a sync with
// administrator rights cannot settle it.
func TestDoctorFailedFiles(t *testing.T) {
	te := newTestEnv(t)
	env := te.load(t)
	writeFile(t, env.ClaudeJSON, "{") // cannot be mirrored, with any rights
	for range 2 {
		if rep, err := mirror.Run(env, mirror.Options{Background: true}); err != nil || rep.Errors != 1 {
			t.Fatalf("%+v, %v", rep, err)
		}
	}
	report := func() string {
		var out bytes.Buffer
		doctorFiles(env, &checker{w: &out}, "linux")
		return out.String()
	}
	out := report()
	for _, want := range []string{"PROBLEM  " + env.ClaudeJSON, "in 2 syncs in a row, since ", "it ran in the background", "fix: ", "run claude-exchange sync"} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor lacks %q:\n%s", want, out)
		}
	}
	if core.Elevated() {
		return
	}
	defer func(f func() bool) { elevated = f }(elevated)
	elevated = func() bool { return true }
	if out := report(); !strings.Contains(out, "without administrator rights") {
		t.Errorf("elevated doctor:\n%s", out)
	}
	mirror.RecordFailure(env, true, errors.New("refused"))
	if out := report(); out != "" {
		t.Errorf("the whole sync fails, which doctor says elsewhere:\n%s", out)
	}
}
