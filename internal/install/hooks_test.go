package install

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

type spawnRecorder struct{ calls []string }

func (s *spawnRecorder) spawn(exe string, args ...string) error {
	s.calls = append(s.calls, exe+" "+strings.Join(args, " "))
	return nil
}

func testDeps(s *spawnRecorder, exe string) hookDeps {
	return hookDeps{spawn: s.spawn, exe: exe, goos: "linux", arch: "amd64"}
}

func TestSessionStartHook(t *testing.T) {
	te := newTestEnv(t)
	env := te.load(t)
	writeFile(t, env.LocalBin, "binary v2")
	setVersion(t, "v2")
	sp := &spawnRecorder{}
	var gotSource, gotCwd string
	digest := func(env *core.Env, source, cwd string) string {
		gotSource, gotCwd = source, cwd
		return "[claude-exchange] digest text\n"
	}

	var out bytes.Buffer
	start := time.Now()
	sessionStart(env, strings.NewReader(`{"session_id":"abc","cwd":"/home/u/widget","source":"resume","hook_event_name":"SessionStart"}`), &out, digest, testDeps(sp, env.LocalBin))
	// A busy machine can make one run slow: the hook is too slow only when
	// fresh runs are as well.
	for d, n := time.Since(start), 1; d > 200*time.Millisecond; n++ {
		if n == 3 {
			t.Errorf("hook took %v, the third slow run", d)
			break
		}
		again := newTestEnv(t).load(t)
		writeFile(t, again.LocalBin, "binary v2")
		from := time.Now()
		sessionStart(again, strings.NewReader(`{"source":"resume"}`), io.Discard, func(*core.Env, string, string) string { return "" }, testDeps(&spawnRecorder{}, again.LocalBin))
		d = time.Since(from)
	}
	if gotSource != "resume" || gotCwd != "/home/u/widget" || out.String() != "[claude-exchange] digest text\n" {
		t.Errorf("source %q, cwd %q, output %q", gotSource, gotCwd, out.String())
	}
	if len(sp.calls) != 1 || sp.calls[0] != env.LocalBin+" sync --quiet" {
		t.Fatalf("spawn calls %q", sp.calls)
	}

	// Within two minutes no second sync.
	sessionStart(env, strings.NewReader(`{}`), io.Discard, digest, testDeps(sp, env.LocalBin))
	if len(sp.calls) != 1 || gotSource != "startup" || gotCwd != "" {
		t.Errorf("second hook: spawns %q, source %q, cwd %q", sp.calls, gotSource, gotCwd)
	}

	// A digest that ran out of time asks for a sync now, pause or not, and
	// only once.
	writeFile(t, filepath.Join(te.stateDir, core.NewsLateMarker), "1\n")
	sessionStart(env, strings.NewReader(`{}`), io.Discard, digest, testDeps(sp, env.LocalBin))
	if len(sp.calls) != 2 {
		t.Fatalf("a start that ran out of time did not start a sync: %q", sp.calls)
	}
	if fileExists(filepath.Join(te.stateDir, core.NewsLateMarker)) {
		t.Error("the marker of the late start was left behind")
	}
	sessionStart(env, strings.NewReader(`{}`), io.Discard, digest, testDeps(sp, env.LocalBin))
	if len(sp.calls) != 2 {
		t.Errorf("a sync was started again within the pause: %q", sp.calls)
	}
	sp.calls = sp.calls[:1]

	// After two minutes it syncs again.
	old := time.Now().Add(-3 * time.Minute)
	must(t, os.Chtimes(filepath.Join(te.stateDir, spawnMarker), old, old))
	sessionStart(env, nil, io.Discard, digest, testDeps(sp, env.LocalBin))
	if len(sp.calls) != 2 {
		t.Errorf("no sync after the pause: %q", sp.calls)
	}

	// Session end always starts one, unless the lock is held.
	sessionEnd(env, testDeps(sp, env.LocalBin))
	if len(sp.calls) != 3 {
		t.Errorf("session end did not sync: %q", sp.calls)
	}
	unlock, err := core.Lock(te.stateDir, "sync")
	must(t, err)
	must(t, os.Chtimes(filepath.Join(te.stateDir, spawnMarker), old, old))
	sessionEnd(env, testDeps(sp, env.LocalBin))
	sessionStart(env, nil, io.Discard, digest, testDeps(sp, env.LocalBin))
	unlock()
	if len(sp.calls) != 3 {
		t.Errorf("synced while the lock was held: %q", sp.calls)
	}
}

func TestSessionStartHookRobust(t *testing.T) {
	tests := []struct {
		name    string
		share   bool
		stdin   io.Reader
		digest  DigestFunc
		spawnOK bool
		wantOut string
	}{
		{name: "share unavailable", share: false, stdin: strings.NewReader(`{"source":"startup"}`),
			digest:  func(_ *core.Env, _, _ string) string { return "[claude-exchange] Exchange not available (x)" },
			wantOut: "[claude-exchange] Exchange not available (x)\n"},
		{name: "digest panics", share: true, stdin: strings.NewReader(`{"source":"startup"}`),
			digest: func(_ *core.Env, _, _ string) string { panic("boom") }, spawnOK: true},
		{name: "garbage stdin", share: true, stdin: strings.NewReader("\x00not json"),
			digest: func(_ *core.Env, s, _ string) string { return s }, spawnOK: true, wantOut: "startup\n"},
		{name: "nil digest", share: true, spawnOK: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			te := newTestEnv(t)
			if !tc.share {
				t.Setenv("CLAUDE_EXCHANGE_SHARE", filepath.Join(t.TempDir(), "missing"))
			}
			env := te.load(t)
			sp := &spawnRecorder{}
			var out bytes.Buffer
			sessionStart(env, tc.stdin, &out, tc.digest, testDeps(sp, "/x/claude-exchange"))
			if out.String() != tc.wantOut {
				t.Errorf("output %q, want %q", out.String(), tc.wantOut)
			}
			if (len(sp.calls) == 1) != tc.spawnOK {
				t.Errorf("spawn calls %q", sp.calls)
			}
		})
	}
}

func TestSessionStartStdinNeverCloses(t *testing.T) {
	te := newTestEnv(t)
	env := te.load(t)
	r, w := io.Pipe()
	defer w.Close()
	start := time.Now()
	sessionStart(env, r, io.Discard, nil, testDeps(&spawnRecorder{}, "/x/claude-exchange"))
	if d := time.Since(start); d > stdinWait+time.Second {
		t.Fatalf("hook blocked for %v", d)
	}
}

func TestSessionStartSelfUpdates(t *testing.T) {
	te := newTestEnv(t)
	env := te.load(t)
	writeFile(t, env.LocalBin, "binary v1")
	setVersion(t, "v1")
	sessionStart(env, strings.NewReader(`{"source":"startup"}`), io.Discard, nil, testDeps(&spawnRecorder{}, env.LocalBin))
	if readFile(t, env.LocalBin) != "binary v2" {
		t.Fatal("no self-update from the hook")
	}
}

// The hook of a program that is already current still puts a differing
// skill right, and leaves the binary alone.
func TestSessionStartRefreshesSkill(t *testing.T) {
	te := newTestEnv(t)
	env := te.load(t)
	setVersion(t, "v2")
	installed(t, te, env)
	sessionStart(env, strings.NewReader(`{"source":"startup"}`), io.Discard, nil, testDeps(&spawnRecorder{}, env.LocalBin))
	if got := readFile(t, filepath.Join(te.claudeDir, "skills", "claude-exchange", "SKILL.md")); got != skillText("v2") {
		t.Fatalf("skill not refreshed by the hook: %q", got)
	}
	if readFile(t, env.LocalBin) != "binary v1" {
		t.Fatal("the hook replaced a binary of the current version")
	}
}

func TestHookLoadErrorNeverFails(t *testing.T) {
	te := newTestEnv(t)
	writeFile(t, filepath.Join(te.configDir, "config.json"), "{broken")
	var out bytes.Buffer
	HookSessionStart(strings.NewReader(`{"source":"startup"}`), &out, func(_ *core.Env, _, _ string) string { return "x" })
	if !strings.HasPrefix(out.String(), "[claude-exchange] ") || strings.Count(out.String(), "\n") != 1 {
		t.Errorf("output %q", out.String())
	}
	out.Reset()
	HookSessionStart(strings.NewReader(`{"source":"resume"}`), &out, nil)
	if out.Len() != 0 {
		t.Errorf("printed for resume: %q", out.String())
	}
	HookSessionEnd(strings.NewReader(`{}`)) // must simply return
}
