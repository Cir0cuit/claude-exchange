package install

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// Uninstall runs `cx uninstall`: it removes the hooks, the MCP
// registration, the scheduler, the local binary and the skill, and leaves
// the share and the local config and state alone. Only DryRun of opts is
// used.
func Uninstall(opts Options, w io.Writer) error {
	in, err := newInstaller(opts, w)
	if err != nil {
		return err
	}
	return in.uninstall()
}

func (in *installer) uninstall() error {
	if in.opts.DryRun {
		fmt.Fprintln(in.w, "Dry run: nothing is removed and no command is run.")
	}
	in.removeHooks()
	in.unregisterMCP()
	in.removeScheduler()
	in.removeSkill()
	in.removeBinary()
	in.step("kept", "the exchange, %s and %s are left alone; delete them by hand if you no longer want them",
		in.env.ConfigDir, in.env.StateDir)
	if !in.env.HostIsDefault {
		where := "on the exchange"
		if in.env.HasRemote() {
			where += " and on " + in.env.Remote.Target.String()
		}
		in.step("kept", "the other hosts go on listing this one; if it does not come back, delete hosts/%s %s", in.env.Host, where)
	}
	return in.result()
}

func (in *installer) removeHooks() {
	path := filepath.Join(in.env.ClaudeDir, "settings.json")
	res, err := updateSettings(path, "", in.goos, in.env.Now(), in.opts.DryRun)
	switch {
	case err != nil:
		in.fail("hooks", err)
	case !res.Changed:
		in.step("hooks", "none in %s", path)
	default:
		in.step("hooks", "%s %s", in.verb("removed from", "would remove from"), path)
	}
}

func (in *installer) unregisterMCP() {
	if present, err := mcpPresent(in.env.ClaudeJSON); err == nil && !present {
		in.step("mcp", "server %q is not registered", mcpName)
		return
	}
	claude := findClaude(in.env.Home)
	if claude == "" {
		in.step("mcp", "the claude command was not found; remove the server by running:\n           %s", manualCommand(mcpRemoveArgs()))
		in.problems = append(in.problems, "mcp")
		return
	}
	if in.opts.DryRun {
		in.step("mcp", "would run: %s", manualCommand(mcpRemoveArgs()))
		return
	}
	if _, err := in.run(claude, mcpRemoveArgs()...); err != nil {
		in.fail("mcp", err)
		return
	}
	in.step("mcp", "removed server %q", mcpName)
}

func (in *installer) removeScheduler() {
	if in.goos == "windows" {
		if in.opts.DryRun {
			in.step("scheduler", "would run: schtasks %s", strings.Join(schtasksDeleteArgs(), " "))
			return
		}
		if _, err := in.run("schtasks", schtasksQueryArgs()...); err != nil {
			in.step("scheduler", "no scheduled task %s", taskName)
			return
		}
		if _, err := in.run("schtasks", schtasksDeleteArgs()...); err != nil {
			in.fail("scheduler", err)
			return
		}
		in.step("scheduler", "removed scheduled task %s", taskName)
		return
	}
	dir := systemdUnitDir(in.env)
	var present []string
	for _, name := range unitOrder {
		if core.Exists(filepath.Join(dir, name)) {
			present = append(present, name)
		}
	}
	if len(present) == 0 {
		in.step("scheduler", "no unit files in %s", dir)
		return
	}
	if in.opts.DryRun {
		in.step("scheduler", "would disable and remove %s", strings.Join(present, ", "))
		return
	}
	systemd := true
	var disableErr error
	if _, err := in.run("systemctl", "--user", "show-environment"); err != nil {
		systemd = false
	} else {
		// Stopping the final service runs one last sync; that is fine.
		_, disableErr = in.run("systemctl", "--user", "disable", "--now", unitTimer, unitFinal)
	}
	for _, name := range present {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			in.fail("scheduler", fmt.Errorf("cannot remove %s: %w", filepath.Join(dir, name), err))
			return
		}
	}
	// What "enable" created, in case disable could not run or failed:
	// dangling links make systemd complain at every login.
	for _, l := range []string{filepath.Join(dir, "timers.target.wants", unitTimer), filepath.Join(dir, "default.target.wants", unitFinal)} {
		if st, err := os.Lstat(l); err == nil && st.Mode()&os.ModeSymlink != 0 {
			_ = os.Remove(l)
		}
	}
	if systemd {
		_, _ = in.run("systemctl", "--user", "daemon-reload")
	}
	if disableErr != nil {
		in.fail("scheduler", fmt.Errorf("removed %s, but systemctl --user disable failed: %v; run systemctl --user daemon-reload", strings.Join(present, ", "), disableErr))
		return
	}
	in.step("scheduler", "removed %s", strings.Join(present, ", "))
}

func (in *installer) removeSkill() {
	dir := skillDir(in.env)
	if !core.Exists(dir) {
		in.step("skill", "not installed")
		return
	}
	if !in.opts.DryRun {
		if err := os.RemoveAll(dir); err != nil {
			in.fail("skill", fmt.Errorf("cannot remove %s: %w", dir, err))
			return
		}
	}
	in.step("skill", "%s %s", in.verb("removed", "would remove"), dir)
}

func (in *installer) removeBinary() {
	for _, bin := range []string{in.env.LocalBin, in.env.LocalBinW} {
		if bin != "" && in.goos == "windows" && !in.opts.DryRun {
			if left := removeOldCopies(bin); len(left) > 0 {
				in.step("binary", "still in use, delete later: %s", strings.Join(left, ", "))
			}
		}
		if bin == "" || !core.Exists(bin) {
			continue
		}
		if in.opts.DryRun {
			in.step("binary", "would remove %s", bin)
			continue
		}
		err := os.Remove(bin)
		if err != nil && in.goos == "windows" {
			// A running program cannot be deleted on Windows, but it can be
			// renamed; the .old file goes at the next reboot or reinstall.
			if rerr := os.Rename(bin, bin+".old"); rerr == nil {
				in.step("binary", "%s is running; renamed it to %s, delete that later", bin, filepath.Base(bin)+".old")
				continue
			}
		}
		if err != nil {
			in.fail("binary", fmt.Errorf("cannot remove %s: %w", bin, err))
			continue
		}
		in.step("binary", "removed %s", bin)
	}
	if !in.opts.DryRun {
		removeIfEmpty(filepath.Dir(in.env.LocalBin))
	}
}
