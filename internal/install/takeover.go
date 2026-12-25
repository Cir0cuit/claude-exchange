package install

import (
	"cmp"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/core/ojson"
	"github.com/Cir0cuit/claude-exchange/internal/ours"
)

// The command of a Python package on a host that is set up runs the installed
// program. An earlier one it replaces first, so that an install with uv takes
// the place of what was there (DESIGN §10, Package).

// setupCommands need the release files beside the program, so the program of the
// package runs them itself.
var setupCommands = []string{"init", "install", "deploy", "uninstall"}

// quickCommands must answer at once or print nothing of ours, so nothing is
// replaced before them.
var quickCommands = []string{"hook", "mcp", "version", "--version", "help"}

// handOverPackage runs the installed program in place of the one of a package:
// the exchange keeps the installed one up to date, on every host alike. Before
// that it remembers the package, and replaces an earlier installed program.
func handOverPackage(exe string, args []string) (code int, done bool) {
	dir := packageOf(exe)
	env, err := core.Paths()
	if dir == "" || err != nil {
		return 0, false
	}
	installed := installedProgram(env)
	if installed == "" {
		return 0, false
	}
	cmd := ""
	if len(args) > 0 {
		cmd = args[0]
	}
	if cmd != "uninstall" {
		rememberPackage(env.StateDir, dir)
	}
	if cmd == "" || slices.Contains(setupCommands, cmd) {
		return 0, false
	}
	// sync --wait is the last sync before a shutdown.
	quick := slices.Contains(quickCommands, cmd) || slices.ContainsFunc(args, func(a string) bool {
		return a == "--wait" || a == "--help" || a == "-help" || a == "-h"
	})
	if !quick && !inCache(dir) {
		in := &installer{w: io.Discard, env: env, run: ExecRunner, exe: exe, goos: runtime.GOOS}
		var stderr io.Writer = os.Stderr
		if slices.Contains(args, "--quiet") {
			stderr = io.Discard
		}
		if in.takeOver(installed, cmd == "sync", core.Load, stderr) && cmd != "sync" && in.env.HasRemote() {
			startSync(in.env, realHookDeps(), false) // it brings the release to the server
		}
	}
	if !isFile(env.LocalBin) {
		return 0, false // still the former program
	}
	return runInstead(env.LocalBin, args)
}

// installedProgram is the program that this host is set up with, "" for none.
// Before 1.4.0 it had another name.
func installedProgram(env *core.Env) string {
	for _, p := range []string{env.LocalBin, env.FormerBins[0]} {
		if isFile(p) {
			return p
		}
	}
	return ""
}

// versionOf is the version that the program at path answers, "" for none.
func versionOf(run Runner, path string) string {
	out, err := run(path, "version")
	if fields := strings.Fields(out); err == nil && len(fields) > 1 {
		return fields[1]
	}
	return ""
}

// takeOver replaces the program installed, when a package on this computer has
// a later release or the program does not start. The release goes to the exchange first, and this host then
// follows the exchange as at every update: one that skipped the exchange would
// go back at the next sync. sync is true when a sync follows. What was replaced,
// or why it waits, goes to w. It returns true when the program was replaced.
func (in *installer) takeOver(installed string, sync bool, load func() (*core.Env, error), w io.Writer) bool {
	all, _ := packages(in.env)
	if len(all) == 0 {
		return false // one of another user
	}
	version, was := all[0].version, versionOf(in.run, installed)
	if was == "" && in.goos != "windows" {
		_ = os.Chmod(installed, 0o755)
		was = versionOf(in.run, installed)
	}
	// One that does not start is replaced too: the hooks call it.
	broken := was == ""
	if !broken && !core.NewerRelease(version, was) {
		return false
	}
	what := was
	if broken {
		what = "the installed program, which does not start,"
	}
	env, err := load()
	if err != nil {
		return false // the command itself says what is wrong
	}
	if !env.Config.UpdatesItself() {
		if sync {
			fmt.Fprintf(w, "claude-exchange %s from the package on this computer does not replace %s: self_update is off in %s. claude-exchange install replaces it once.\n", version, strings.TrimSuffix(what, ","), env.ConfigPath())
		}
		return false
	}
	in.env = env
	waits := func(why string) bool {
		goes := ", and " + was + " goes on"
		if broken {
			goes = ", and the installed program does not start"
		}
		fmt.Fprintf(w, "claude-exchange %s from the package on this computer waits%s: %s. When that is settled, run claude-exchange sync.\n", version, goes, strings.TrimSuffix(why, "."))
		return false
	}
	if err := env.EnsureLocalCopy(); err != nil {
		return waits(core.ShareReason(err))
	}
	offer := offerPackage(env, sync)
	switch {
	case offer.problem != "":
		if sync {
			_ = os.Setenv(packageDone, "1") // or it would be said twice
		}
		return waits(offer.problem)
	case offer.busy != "":
		fmt.Fprintf(w, "%s, so this command still runs %s; the next one looks again.\n", offer.busy, cmp.Or(was, "without it"))
		return false
	}
	there := shareVersion(env)
	if !broken && (there == was || core.NewerRelease(was, there)) {
		return false // the user went back to an earlier release
	}
	up, err := updateInstalled(env, installed, was, in.goos, runtime.GOARCH)
	if err != nil {
		return waits(err.Error())
	}
	if !up.Binary {
		return false // nothing on the exchange for this platform
	}
	where := ""
	switch {
	case env.HasRemote():
		where = " The next sync compares it with the server."
	case offer.done():
		where = " It is on the exchange, so every host updates itself."
	}
	fmt.Fprintf(w, "claude-exchange %s has replaced %s on this host; the config stays.%s\n", there, what, where)
	in.exe = installed
	lines := in.migrate()
	if isFile(env.LocalBin) {
		in.exe = env.LocalBin
	}
	lines = slices.Concat(lines, in.repairServer(), refreshUnits(env, in.run), in.refreshHooks())
	for _, l := range lines {
		fmt.Fprintln(w, l)
	}
	return true
}

// refreshHooks lets the session hooks of ours that run another path of the
// program run the installed one. A hook that the user removed stays away.
func (in *installer) refreshHooks() []string {
	known := in.env.Programs()
	path := filepath.Join(in.env.ClaudeDir, "settings.json")
	res, err := editSettings(path, in.env.Now(), false, false, func(settings *ojson.Object) error {
		hooks := settings.Object("hooks")
		for _, he := range hookEvents {
			for _, e := range hooks.Array(he.event) {
				entry, _ := e.(*ojson.Object)
				for _, h := range entry.Array("hooks") {
					hook, _ := h.(*ojson.Object)
					if hook == nil {
						continue
					}
					program, ok := ours.Command(hook.String("command"), "hook "+he.arg)
					if ok && ours.Program(program, known...) && !samePath(program, in.env.LocalBin) {
						hook.Set("command", hookCommand(in.env.LocalBin, in.goos, he.arg))
					}
				}
			}
		}
		return nil
	})
	switch {
	case err != nil:
		return []string{fmt.Sprintf("The session hooks could not be brought up to date: %v", err)}
	case res.Changed:
		return []string{"The session hooks in " + path + " run the installed program now."}
	}
	return nil
}
