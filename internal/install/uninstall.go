package install

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/ours"
)

// Uninstall runs `claude-exchange uninstall`: it removes the hooks, the MCP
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
	in.step("kept", "%s; delete them by hand if you no longer want them", strings.Join(in.leftThere(), ", "))
	if !in.env.HostIsDefault {
		where := "on the exchange"
		if in.env.HasRemote() {
			where += " and on " + in.env.Remote.Target.String()
		}
		in.step("kept", "the other hosts go on listing this one; if it does not come back, delete hosts/%s %s", in.env.Host, where)
	}
	return in.result()
}

// leftThere names what uninstall does not delete.
func (in *installer) leftThere() []string {
	var left []string
	root := in.env.ShareRoot
	if root == "" {
		root = in.env.Config.ShareRoot // not mounted now
	}
	if root != "" {
		left = append(left, "the exchange "+root)
	}
	if in.env.HasRemote() {
		left = append(left, "the exchange on the server "+in.env.Remote.Target.String())
	}
	left = append(left, "the settings "+in.env.ConfigDir, "the state "+in.env.StateDir)
	if backups, _ := filepath.Glob(filepath.Join(in.env.ClaudeDir, "settings.json"+backupMark+"*")); len(backups) > 0 {
		left = append(left, "the backups "+strings.Join(backups, ", "))
	}
	return left
}

func (in *installer) removeHooks() {
	path := filepath.Join(in.env.ClaudeDir, "settings.json")
	res, err := updateSettings(path, "", in.goos, in.env.Now(), in.opts.DryRun, in.env.Programs()...)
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
	servers, err := readServers(claudeCLIJSON(in.env))
	if err != nil {
		in.fail("mcp", fmt.Errorf("%v; nothing was removed. When that is repaired, run claude-exchange uninstall again", err))
		return
	}
	found := false
	for _, name := range ours.Names {
		found = in.removeServer(servers, name) || found
	}
	if !in.opts.DryRun {
		dropSwitch(in.env)
	}
	if !found {
		in.step("mcp", "server %q is not registered", mcpName)
	}
}

func (in *installer) removeScheduler() {
	if in.goos == "windows" {
		if in.opts.DryRun {
			in.step("scheduler", "would run: schtasks %s", strings.Join(schtasksDeleteArgs(), " "))
			return
		}
		switch taskState(in.run, in.env) {
		case absent:
			in.step("scheduler", "no scheduled task %s", taskName)
			return
		case foreign:
			in.step("scheduler", "the scheduled task %s does not run claude-exchange, so it is left alone", taskName)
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
		if unitState(filepath.Join(dir, name), in.env) == mine {
			present = append(present, name)
		}
	}
	if other := foreignUnits(dir, in.env); len(other) > 0 {
		in.step("scheduler", "%s; left alone", notOurUnits(other, dir))
	}
	if len(present) == 0 {
		in.step("scheduler", "no unit files of claude-exchange in %s", dir)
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
		var enabled []string
		for _, name := range []string{unitTimer, unitFinal} {
			if slices.Contains(present, name) {
				enabled = append(enabled, name)
			}
		}
		if len(enabled) > 0 {
			_, disableErr = in.run("systemctl", append([]string{"--user", "disable", "--now"}, enabled...)...)
		}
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
		if !slices.Contains(present, filepath.Base(l)) {
			continue
		}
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
	found := false
	for _, dir := range []string{skillDir(in.env), formerSkillDir(in.env)} {
		found = in.removeSkillDir(dir) || found
	}
	if !found {
		in.step("skill", "not installed")
	}
}

// removeSkillDir removes a skill folder when the skill in it is ours. It
// reports whether there was one.
func (in *installer) removeSkillDir(dir string) bool {
	switch skillState(dir) {
	case absent:
		return false
	case foreign:
		in.step("skill", "%s is not the skill of claude-exchange, so it is left alone", dir)
		return true
	}
	if !in.opts.DryRun {
		if err := os.RemoveAll(dir); err != nil {
			in.fail("skill", fmt.Errorf("cannot remove %s: %w", dir, err))
			return true
		}
	}
	in.step("skill", "%s %s", in.verb("removed", "would remove"), dir)
	return true
}

func (in *installer) removeBinary() {
	for _, bin := range in.env.Programs() {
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
		_ = os.Remove(namesPath(in.env))
		_ = os.Remove(filepath.Join(in.env.StateDir, packageFile))
		_ = os.RemoveAll(filepath.Join(in.env.StateDir, packageStaged))
		removeIfEmpty(filepath.Dir(in.env.LocalBin))
	}
}
