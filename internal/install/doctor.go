package install

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// lowSpace is the free space below which doctor warns (DESIGN §8 status).
const lowSpace = 1 << 30

// staleSync is the age of the last sync after which doctor warns.
const staleSync = 24 * time.Hour

// Doctor checks config, share, binary, skill, hooks, MCP registration and
// scheduler, and prints each finding with how to fix it. It returns an
// error when it found a problem.
func Doctor(env *core.Env, w io.Writer) error {
	return doctor(env, w, ExecRunner, runtime.GOOS)
}

type checker struct {
	w        io.Writer
	problems int
}

func (c *checker) ok(format string, args ...any) {
	fmt.Fprintf(c.w, "ok       %s\n", fmt.Sprintf(format, args...))
}

func (c *checker) warn(format string, args ...any) {
	fmt.Fprintf(c.w, "warning  %s\n", fmt.Sprintf(format, args...))
}

func (c *checker) bad(what, fix string) {
	c.problems++
	fmt.Fprintf(c.w, "PROBLEM  %s\n         fix: %s\n", what, fix)
}

func doctor(env *core.Env, w io.Writer, run Runner, goos string) error {
	c := &checker{w: w}

	// Config.
	if core.Exists(env.ConfigPath()) {
		c.ok("config %s (host %s)", env.ConfigPath(), env.Host)
		if env.Config.Host != "" && env.Config.Host != env.Host {
			c.warn("CX_HOST=%s overrides the configured host %s", env.Host, env.Config.Host)
		}
	} else {
		c.bad("no config file at "+env.ConfigPath(), "run cx install from <exchange>/bin")
	}
	if v := os.Getenv("CLAUDE_CONFIG_DIR"); v != "" && !env.Isolated && !samePath(v, env.ClaudeDir) {
		c.warn("CLAUDE_CONFIG_DIR=%s, but cx uses the Claude dir %s; set claude_dir in %s to the one Claude Code uses", v, env.ClaudeDir, env.ConfigPath())
	} else if env.ClaudeFromVar {
		c.warn("the Claude dir %s comes from CLAUDE_CONFIG_DIR, which scheduled syncs do not see; run cx install again to record it in %s", env.ClaudeDir, env.ConfigPath())
	}

	// Share.
	shareOK := false
	var shareErr *core.ShareError
	if err := env.RequireShare(); errors.As(err, &shareErr) && shareErr.NoAnswer {
		c.bad("exchange not available: "+core.ShareReason(err),
			"check the network and the server; if the server is gone for good, unmount the network drive and set share_root in "+env.ConfigPath())
	} else if err != nil {
		c.bad("exchange not available: "+core.ShareReason(err),
			"mount the drive or network folder it is on, or set share_root in "+env.ConfigPath())
	} else if err := env.ShareWritable(); err != nil {
		c.bad("exchange "+env.ShareRoot+" is not writable: "+core.ShareReason(err),
			"remount it read-write (a Windows partition is mounted read-only on Linux after an unclean Windows shutdown)")
	} else {
		shareOK = true
		c.ok("exchange %s", env.ShareRoot)
		if free, err := core.DiskFree(env.ShareRoot); err == nil && free < lowSpace {
			c.warn("only %s free on the exchange", core.HumanSize(int64(free)))
		}
		doctorShared(env, c)
	}

	// Binary and version.
	if core.Exists(env.LocalBin) {
		c.ok("program %s (running version %s)", env.LocalBin, core.Version)
	} else {
		c.bad("the program is not installed at "+env.LocalBin, "run cx install from <exchange>/bin")
	}
	if goos == "windows" && env.LocalBinW != "" && !core.Exists(env.LocalBinW) {
		c.bad("the windowless program is not installed at "+env.LocalBinW, "run cx install from <exchange>/bin")
	}
	if shareOK {
		if data, err := os.ReadFile(env.SharePath("bin", "VERSION")); err == nil {
			if v := strings.TrimSpace(string(data)); v != "" && v != core.Version && !HasProgram(env) {
				c.warn("the exchange has version %s, but no program for %s/%s, so this host stays at %s; deploy a complete release", v, goos, runtime.GOARCH, core.Version)
			} else if v != "" && v != core.Version {
				c.warn("the exchange has version %s, this program is %s; the next session start or sync updates it", v, core.Version)
			}
		}
	}

	// Skill.
	if core.Exists(filepath.Join(skillDir(env), "SKILL.md")) {
		c.ok("skill %s", skillDir(env))
	} else {
		c.bad("the exchange skill is not installed in "+skillDir(env), "run cx install again")
	}

	// Hooks.
	settings := filepath.Join(env.ClaudeDir, "settings.json")
	found, err := hooksInstalled(env.ClaudeDir, env.LocalBin, goos)
	switch {
	case err != nil:
		c.bad(fmt.Sprintf("cannot read the hooks in %s: %v", settings, err), "fix the file, then run cx install again")
	default:
		for _, he := range hookEvents {
			if found[he.event] {
				c.ok("%s hook in %s", he.event, settings)
			} else {
				c.bad(fmt.Sprintf("no %s hook for %s in %s", he.event, env.LocalBin, settings), "run cx install again")
			}
		}
	}

	// MCP registration.
	if ok, err := mcpRegistered(env.ClaudeJSON, env.LocalBin); ok {
		c.ok("MCP server %q registered at user scope", mcpName)
	} else {
		what := fmt.Sprintf("MCP server %q is not registered at user scope with %s", mcpName, env.LocalBin)
		if err != nil {
			what += fmt.Sprintf(" (cannot read %s: %v)", env.ClaudeJSON, err)
		}
		c.bad(what, "run cx install again, or: "+manualMCPCommand(env, goos))
	}
	if note := claudeJSONMismatch(env); note != "" {
		c.warn("%s", note)
	}

	// Scheduler.
	doctorScheduler(env, c, run, goos)

	// Last sync.
	if shareOK {
		if h, err := core.ReadHostInfo(filepath.Join(env.HostDir(env.Host), "host.json")); err != nil || h.LastSync.IsZero() {
			c.bad("this host has never synced to the exchange", "run cx sync")
		} else if age := env.Now().Sub(h.LastSync); age > staleSync {
			c.warn("last sync %s ago (%s)", age.Round(time.Minute), core.FormatTime(h.LastSync))
		} else {
			c.ok("last sync %s", core.FormatTime(h.LastSync))
		}
	}

	if c.problems > 0 {
		return fmt.Errorf("%d problem(s) found", c.problems)
	}
	fmt.Fprintln(w, "No problems found.")
	return nil
}

// doctorShared checks exchange.json. Without the file nothing is wrong.
func doctorShared(env *core.Env, c *checker) {
	s, path := env.Shared(), env.SharePath(core.SharedFile)
	switch {
	case s.Problem != "":
		c.bad(path+" "+s.Problem, "correct the file; its lists hold for every host")
	case s.Exists:
		c.ok("%s (%d blocked, %d skipped, %d tool sections)", path, len(s.Blocked), len(s.Skip), len(s.ToolSections))
	}
}

// sameUnit compares two unit files without their descriptions, whose
// wording differs between versions of cx.
func sameUnit(a, b string) bool {
	plain := func(s string) string {
		var out []string
		for _, l := range strings.Split(s, "\n") {
			if !strings.HasPrefix(l, "Description=") {
				out = append(out, l)
			}
		}
		return strings.Join(out, "\n")
	}
	return plain(a) == plain(b)
}

func doctorScheduler(env *core.Env, c *checker, run Runner, goos string) {
	if goos == "windows" {
		out, err := run("schtasks", schtasksQueryXMLArgs()...)
		if err != nil {
			c.warn("no scheduled task %s, so nothing syncs between sessions; run cx install again (the session hooks still sync)", taskName)
			return
		}
		onBattery, rightProgram := taskRunsOnBattery(out, env.LocalBinW)
		switch {
		case !rightProgram:
			c.bad("the scheduled task "+taskName+" does not run "+env.LocalBinW, "run cx install again")
		case !onBattery:
			c.bad("the scheduled task "+taskName+" runs only on mains power", "run cx install again")
		default:
			c.ok("scheduled task %s (every 15 minutes, also on battery)", taskName)
		}
		return
	}
	if _, err := run("systemctl", "--user", "show-environment"); err != nil {
		c.warn("systemd user services are not available here, so there is no periodic sync (the session hooks still sync)")
		return
	}
	dir := systemdUnitDir(env)
	units := systemdUnits(env.LocalBin)
	var missing, outdated []string
	for _, name := range unitOrder {
		data, err := os.ReadFile(filepath.Join(dir, name))
		switch {
		case err != nil:
			missing = append(missing, name)
		case !sameUnit(string(data), units[name]):
			outdated = append(outdated, name)
		}
	}
	switch {
	case len(missing) == len(unitOrder):
		c.warn("no periodic sync installed (installed with --no-scheduler?); the session hooks still sync. cx install adds it")
		return
	case len(missing) > 0:
		c.bad("missing "+strings.Join(missing, ", ")+" in "+dir, "run cx install again")
		return
	case len(outdated) > 0:
		c.bad(strings.Join(outdated, ", ")+" in "+dir+" differ from what cx install writes", "run cx install again")
		return
	}
	for _, unit := range []string{unitTimer, unitFinal} {
		out, err := run("systemctl", "--user", "is-enabled", unit)
		if err != nil || strings.TrimSpace(out) != "enabled" {
			c.bad(unit+" is not enabled", "run: systemctl --user enable --now "+unit)
			continue
		}
		c.ok("%s enabled", unit)
	}
}
