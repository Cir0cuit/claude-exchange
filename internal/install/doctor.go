package install

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/mirror"
	"github.com/Cir0cuit/claude-exchange/internal/remote"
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
	var shareErr *core.ShareError
	if err := env.RequireShare(); errors.As(err, &shareErr) && shareErr.NotSetUp && !core.Exists(env.ConfigPath()) {
		return errors.New(shareErr.Reason) // every check would only say the same
	}

	// Config.
	if core.Exists(env.ConfigPath()) {
		c.ok("config %s (host %s)", env.ConfigPath(), env.Host)
		if env.Config.Host != "" && env.Config.Host != env.Host {
			c.warn("CLAUDE_EXCHANGE_HOST=%s overrides the configured host %s", env.Host, env.Config.Host)
		}
	} else {
		c.bad("no config file at "+env.ConfigPath(), "run claude-exchange install from <exchange>/bin")
	}
	if v := os.Getenv("CLAUDE_CONFIG_DIR"); v != "" && !env.Isolated && !samePath(v, env.ClaudeDir) {
		c.warn("CLAUDE_CONFIG_DIR=%s, but claude-exchange uses the Claude dir %s; set claude_dir in %s to the one Claude Code uses", v, env.ClaudeDir, env.ConfigPath())
	} else if env.ClaudeFromVar {
		c.warn("the Claude dir %s comes from CLAUDE_CONFIG_DIR, which scheduled syncs do not see; run claude-exchange install again to record it in %s", env.ClaudeDir, env.ConfigPath())
	}

	// Share.
	shareOK := false
	if err := env.RequireShare(); errors.As(err, &shareErr) && shareErr.NoAnswer {
		c.bad("exchange not available: "+core.ShareReason(err),
			"check the network and the server; if the server is gone for good, unmount the network drive and set share_root in "+env.ConfigPath())
	} else if env.LocalCopyMissing() {
		c.bad("exchange not available: "+core.ShareReason(err), "run claude-exchange sync")
	} else if err != nil {
		c.bad("exchange not available: "+core.ShareReason(err),
			"mount the drive or network folder it is on, or set share_root in "+env.ConfigPath())
	} else if err := env.ShareWritable(); err != nil {
		c.bad("exchange "+env.ShareRoot+" is not writable: "+core.ShareReason(err),
			"check that your user may write there; if its drive is mounted read-only, mount it read-write (Linux mounts a Windows partition read-only after an unclean Windows shutdown)")
	} else {
		shareOK = true
		c.ok("exchange %s", env.ShareRoot)
		if free, err := core.DiskFree(env.ShareRoot); err == nil && free < lowSpace {
			c.warn("only %s free on the exchange", core.HumanSize(int64(free)))
		}
		if dir := core.OpenToOthers(env.ShareRoot); dir != "" {
			c.warn("other users of this computer can write to %s, and every host runs the program that is on the exchange; if nobody else uses it: chmod go-rwx %s", dir, core.ShellWord(env.ShareRoot))
		}
		doctorShared(env, c)
	}
	doctorServer(env, c)

	// Binary and version.
	rec, moving := readNames(env)
	if moving || slices.ContainsFunc(env.FormerBins, core.Exists) {
		for _, l := range append(rec.ByHand, formerVars()...) {
			c.warn("%s", l)
		}
	}
	if !core.Exists(env.LocalBin) && len(env.FormerBins) > 0 && core.Exists(env.FormerBins[0]) {
		what := "this host still has the names from before version 1.4.0 (program, skill, MCP server)"
		if len(rec.Left) > 0 {
			what += "; the last sync could not change them: " + oneLine(strings.Join(rec.Left, "; "))
		}
		c.bad(what, "run "+core.ShellWord(env.FormerBins[0])+" sync; the periodic sync does the same")
		return fmt.Errorf("%d problem(s) found", c.problems)
	}
	if moving {
		for _, l := range rec.Left {
			c.warn("still under the former name, tried again at every sync: %s", l)
		}
	}
	if core.Exists(env.LocalBin) {
		c.ok("program %s (running version %s)", env.LocalBin, core.Version)
	} else {
		c.bad("the program is not installed at "+env.LocalBin, "run claude-exchange install from <exchange>/bin")
	}
	if goos == "windows" && env.LocalBinW != "" && !core.Exists(env.LocalBinW) {
		c.bad("the windowless program is not installed at "+env.LocalBinW, "run claude-exchange install from <exchange>/bin")
	}
	if shareOK {
		if data, err := core.ReadFile(env.SharePath("bin", "VERSION")); err == nil {
			if v := strings.TrimSpace(string(data)); hasFormerNames(v) {
				former := shareBinary(env.ShareRoot, "cx", goos, runtime.GOARCH)
				back := ""
				if core.Exists(former) {
					back = "; to go back too, run claude-exchange uninstall and then " + core.ShellWord(former) + " install"
				}
				c.warn("the exchange went back to version %s, which has other names, so this host stays at %s%s", v, core.Version, back)
			} else if v != "" && v != core.Version && !HasProgram(env) {
				c.warn("the exchange has version %s, but no program for %s/%s, so this host stays at %s; deploy a complete release", v, goos, runtime.GOARCH, core.Version)
			} else if v != "" && v != core.Version && !env.Config.UpdatesItself() {
				c.warn("the exchange has version %s, this program is %s and does not update itself (self_update in %s); to update it, run claude-exchange install from %s", v, core.Version, env.ConfigPath(), env.SharePath("bin"))
			} else if v != "" && v != core.Version {
				c.warn("the exchange has version %s, this program is %s; the next session start or sync updates it", v, core.Version)
			}
		}
	}
	switch text, fine := PackageStatus(env); {
	case text != "" && fine:
		c.ok("package %s", text)
	case text != "":
		c.warn("package %s", text)
	}

	// Skill.
	switch skillState(skillDir(env)) {
	case mine:
		c.ok("skill %s", skillDir(env))
	case foreign:
		c.bad(skillDir(env)+" is not the skill of claude-exchange", "rename or move that folder, then run claude-exchange install again")
	default:
		c.bad("the skill is not installed in "+skillDir(env), "run claude-exchange install again")
	}
	if skillState(formerSkillDir(env)) == mine {
		c.warn("the skill is also installed under its former name in %s; run claude-exchange sync", formerSkillDir(env))
	}

	// Hooks.
	settings := filepath.Join(env.ClaudeDir, "settings.json")
	found, err := hooksInstalled(env.ClaudeDir, env.LocalBin, goos)
	switch {
	case err != nil:
		c.bad(fmt.Sprintf("cannot read the hooks in %s: %v", settings, err), "fix the file, then run claude-exchange install again")
	default:
		for _, he := range hookEvents {
			if found[he.event] {
				c.ok("%s hook in %s", he.event, settings)
			} else {
				c.bad(fmt.Sprintf("no %s hook for %s in %s", he.event, env.LocalBin, settings), "run claude-exchange install again")
			}
		}
	}

	// MCP registration.
	servers, err := readServers(env.ClaudeJSON)
	if state, current := serverState(servers, mcpName, env); current {
		c.ok("MCP server %q registered at user scope", mcpName)
	} else if state == foreign {
		c.bad(fmt.Sprintf("another MCP server is registered as %q", mcpName), foreignMCPFix(env, goos))
	} else {
		what := fmt.Sprintf("MCP server %q is not registered at user scope with %s", mcpName, env.LocalBin)
		if err != nil {
			what += fmt.Sprintf(" (cannot read %s: %v)", env.ClaudeJSON, err)
		}
		c.bad(what, "run claude-exchange install again, or: "+manualMCPCommand(env, goos))
	}
	if state, _ := serverState(servers, formerMCPName, env); state == mine {
		c.warn("the MCP server is also registered under its former name %q; run claude-exchange install again, or: %s", formerMCPName, manualMCPRemove(env, goos, formerMCPName))
	}
	if note := claudeJSONMismatch(env); note != "" {
		c.warn("%s", note)
	}

	// Scheduler.
	doctorScheduler(env, c, run, goos)

	// Last sync.
	doctorFiles(env, c, goos)
	if shareOK {
		if s := mirror.Problem(env); s != "" {
			c.bad(s, "do what the message says; it is settled when claude-exchange sync works")
		} else if h, err := core.ReadHostInfo(filepath.Join(env.HostDir(env.Host), "host.json")); err != nil || h.LastSync.IsZero() {
			c.bad("this host has never synced to the exchange", "run claude-exchange sync")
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

// clockSlack is how far the clock of the server may be off. When a file was
// changed on two hosts, the later change wins, so the clocks must be right.
const clockSlack = 2 * time.Minute

// doctorServer looks at the server now, with one connection, and tells what
// the last sync left.
func doctorServer(env *core.Env, c *checker) {
	if env.RemoteErr != nil {
		c.bad(env.RemoteErr.Error(), "correct \"remote\" in "+env.ConfigPath())
		return
	}
	if !env.HasRemote() {
		return
	}
	target := env.Remote.Target
	last, synced := remote.ReadStatus(env)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	info, err := remote.Probe(ctx, env, remote.Options{})
	switch e := remote.AsError(err); {
	case errors.Is(err, context.DeadlineExceeded):
		c.bad(fmt.Sprintf("server %s did not answer within 30 seconds", target.Host), "test it with: ssh "+target.Login())
	case e != nil && e.Kind == remote.KindUnreachable:
		// A computer away from home: the next sync catches up.
		c.warn("%v; the work goes on here, a later sync catches up", err)
	case e != nil && e.Fix() != "":
		c.bad(e.Error(), e.Fix())
	case err != nil:
		c.bad(err.Error(), "see the message; test the connection with: ssh "+target.Login())
	default:
		c.ok("server %s (%s, claude-exchange %s, %s)", target, info.Method, orNone(info.Version), plural(len(info.Hosts), "host", "hosts"))
		if synced && last.LastError != "" {
			c.warn("the last sync with it failed: %s; run claude-exchange sync", last.Problem())
		}
		if info.Free >= 0 && info.Free < lowSpace {
			c.warn("only %s free on the server %s", core.HumanSize(info.Free), target.Host)
		}
		if info.Open {
			c.warn("other accounts of the server %s can write to %s, and every host runs the program that is there; if nobody else uses it, run on the server: chmod go-w on that folder and its bin/", target.Host, target.Path)
		}
		if off := info.ClockOff; off > clockSlack || off < -clockSlack {
			c.warn("the clock of the server %s and the one of this host differ by %s; when a file was changed on two hosts the later change wins, so set both clocks", target.Host, off.Abs())
		}
	}
	switch {
	case !synced || last.LastSuccess.IsZero():
		c.warn("this host was never synced with the server %s; run claude-exchange sync", target.Host)
	case env.Now().Sub(last.LastSuccess) > staleSync:
		c.warn("last sync with the server %s: %s", target.Host, core.FormatTime(last.LastSuccess))
	default:
		c.ok("last sync with the server %s: %s", target.Host, core.FormatTime(last.LastSuccess))
	}
	if last.Refused != "" {
		c.bad("nothing new of this host reaches the server: "+last.Refused, "do what the message says; it is settled when claude-exchange sync works")
	}
	if n := len(last.Conflicts); n > 0 {
		c.warn("%s on two hosts at once; the other version is in %s; the skill /claude-exchange settles that", plural(n, "file was changed", "files were changed"), env.SharePath(".conflicts"))
	}
	if last.Late > 0 && last.LastError == "" {
		c.warn("%s changed during the last sync with the server; run claude-exchange sync", plural(last.Late, "file", "files"))
	}
	for _, n := range last.Notes {
		c.warn("%s", n)
	}
}

func orNone(version string) string {
	if version == "" {
		return "none"
	}
	return version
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
// wording differs between versions of claude-exchange.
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
			c.warn("no scheduled task %s, so nothing syncs between sessions; run claude-exchange install again (the session hooks still sync)", taskName)
			return
		}
		onBattery, rightProgram := taskRunsOnBattery(out, env.LocalBinW)
		switch {
		case taskState(run, env) == foreign:
			c.bad("the scheduled task "+taskName+" does not run claude-exchange", "rename or delete that task, then run claude-exchange install again")
		case !rightProgram:
			c.bad("the scheduled task "+taskName+" does not run "+env.LocalBinW, "run claude-exchange install again")
		case !onBattery:
			c.bad("the scheduled task "+taskName+" runs only on mains power", "run claude-exchange install again")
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
	if other := foreignUnits(dir, env); len(other) > 0 {
		c.bad(notOurUnits(other, dir), "rename or remove what is in the way, then run claude-exchange install again")
		return
	}
	units := systemdUnits(env.LocalBin)
	var missing, outdated []string
	for _, name := range unitOrder {
		data, err := core.ReadFile(filepath.Join(dir, name))
		switch {
		case err != nil:
			missing = append(missing, name)
		case !sameUnit(string(data), units[name]):
			outdated = append(outdated, name)
		}
	}
	switch {
	case len(missing) == len(unitOrder):
		c.warn("no periodic sync installed (installed with --no-scheduler?); the session hooks still sync. claude-exchange install adds it")
		return
	case len(missing) > 0:
		c.bad("missing "+strings.Join(missing, ", ")+" in "+dir, "run claude-exchange install again")
		return
	case len(outdated) > 0:
		c.bad(strings.Join(outdated, ", ")+" in "+dir+" differ from what claude-exchange install writes", "run claude-exchange install again")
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
	switch what, fix, network := lateLastSync(env, run, os.Getuid()); {
	case what == "":
	case network:
		c.warn("%s\n         to change that, at the price that a login waits for the network and the server: %s", what, fix)
	default:
		c.bad(what, fix)
	}
}
