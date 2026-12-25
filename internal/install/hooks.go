package install

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/mirror"
)

// DigestFunc builds the SessionStart context text (digest.SessionStart) from
// the hook's source and the session's working directory ("" when unknown).
type DigestFunc func(env *core.Env, source, cwd string) string

// syncPause is how long after a hook-started sync the session-start hook
// does not start another one.
const syncPause = 2 * time.Minute

// stdinWait bounds how long a hook waits for its JSON on stdin.
const stdinWait = 500 * time.Millisecond

// spawnMarker records when a hook last started a background sync.
const spawnMarker = "last-sync-spawn"

// hookDeps are the parts of a hook that tests replace.
type hookDeps struct {
	spawn func(exe string, args ...string) error
	exe   string // the running program
	goos  string
	arch  string
}

func realHookDeps() hookDeps {
	exe, _ := os.Executable()
	return hookDeps{spawn: core.SpawnDetached, exe: exe, goos: runtime.GOOS, arch: runtime.GOARCH}
}

// HookSessionStart handles `claude-exchange hook session-start`: it prints the digest for
// the hook's source, starts a detached sync unless one ran in the last two
// minutes or the lock is held (the pause does not count when the digest ran
// out of time), and runs the self-update check. It never
// fails; problems are at most one short line on stdout at startup.
func HookSessionStart(stdin io.Reader, stdout io.Writer, digest DigestFunc) {
	env, err := core.LoadWithin(core.ShareWaitHook)
	if err != nil {
		if readHookInput(stdin).Source == "startup" {
			fmt.Fprintf(stdout, "[claude-exchange] Not available in this session: %s\n", core.Truncate(oneLine(err.Error()), 300))
		}
		return
	}
	sessionStart(env, stdin, stdout, digest, realHookDeps())
}

// HookSessionEnd handles `claude-exchange hook session-end`: it starts a detached sync
// and returns at once. It never fails.
func HookSessionEnd(stdin io.Reader) {
	env, err := core.LoadWithin(core.ShareWaitHook)
	if err != nil {
		return
	}
	sessionEnd(env, realHookDeps())
}

func sessionStart(env *core.Env, stdin io.Reader, stdout io.Writer, digest DigestFunc, deps hookDeps) {
	in := readHookInput(stdin)
	if digest != nil {
		if text := safeDigest(env, in, digest); text != "" {
			fmt.Fprintln(stdout, strings.TrimRight(text, "\n"))
		}
	}
	for _, line := range []string{namesLine(env, in.Source), packageNews(env, in.Source)} {
		if line != "" {
			fmt.Fprintln(stdout, line)
		}
	}
	if env.ShareRoot == "" && !env.LocalCopyMissing() {
		return
	}
	// A digest that ran out of time (a cold cache) asks for a sync now,
	// whenever the last one was: it fills the cache for the next start. So
	// does a local copy that is gone.
	pause := !env.LocalCopyMissing()
	if late := filepath.Join(env.StateDir, core.NewsLateMarker); core.Exists(late) {
		pause = false
		_ = os.Remove(late)
	}
	startSync(env, deps, pause)
	func() {
		defer func() { _ = recover() }()
		_, _ = selfUpdate(env, deps.exe, deps.goos, deps.arch)
	}()
}

func sessionEnd(env *core.Env, deps hookDeps) {
	if env.ShareRoot == "" && !env.LocalCopyMissing() {
		return
	}
	startSync(env, deps, false)
}

func safeDigest(env *core.Env, in hookInput, digest DigestFunc) (text string) {
	defer func() {
		if recover() != nil {
			text = ""
		}
	}()
	return digest(env, in.Source, in.Cwd)
}

// startSync starts `claude-exchange sync --quiet` detached, unless the sync lock is held
// or (with pause) a sync of any kind (timer, hook, claude-exchange sync, sync)
// finished, or a hook started one, less than two minutes ago.
func startSync(env *core.Env, deps hookDeps, pause bool) {
	if core.LockHeld(env.StateDir, "sync") {
		return
	}
	marker := filepath.Join(env.StateDir, spawnMarker)
	if pause {
		// Real time, not env.Now(): the markers' mtimes are real time too.
		if time.Since(mirror.LastRun(env.StateDir)) < syncPause {
			return
		}
		if st, err := os.Stat(marker); err == nil && time.Since(st.ModTime()) < syncPause {
			return
		}
	}
	exe := env.LocalBin
	if !core.Exists(exe) {
		exe = deps.exe
	}
	if exe == "" || deps.spawn == nil {
		return
	}
	if err := deps.spawn(exe, "sync", "--quiet"); err != nil {
		return
	}
	_ = core.AtomicWrite(marker, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o644)
}

// hookInput is what claude-exchange uses of the JSON Claude Code gives a hook.
type hookInput struct {
	Source string `json:"source"`
	Cwd    string `json:"cwd"` // the session's working directory
}

// readHookInput reads the hook JSON from stdin; a missing "source" field
// counts as "startup". Reading stops after half a second so a stdin that
// never closes cannot hold the session up.
func readHookInput(stdin io.Reader) hookInput {
	unknown := hookInput{Source: "startup"}
	if stdin == nil {
		return unknown
	}
	type result struct{ data []byte }
	ch := make(chan result, 1)
	go func() {
		data, _ := io.ReadAll(io.LimitReader(stdin, 1<<20))
		ch <- result{data}
	}()
	var data []byte
	select {
	case r := <-ch:
		data = r.data
	case <-time.After(stdinWait):
	}
	var in hookInput
	if json.Unmarshal(data, &in) != nil {
		return unknown
	}
	if in.Source == "" {
		in.Source = "startup"
	}
	return in
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
