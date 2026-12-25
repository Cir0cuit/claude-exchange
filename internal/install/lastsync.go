package install

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// The last sync runs when the user's systemd stops (unitFinal). At shutdown
// that must come before the exchange is unmounted. systemd orders a mount with
// "nofail" before nothing, so its line in fstab has to name the user's systemd
// (DESIGN §10, Last sync).

// deviceWait is how long a login waits at most for a disk that is missing or
// a server that does not answer.
const deviceWait = "15s"

// Files that tests replace.
var (
	mountsFile = "/proc/self/mounts"
	fstabFile  = "/etc/fstab"
)

func userManager(uid int) string { return fmt.Sprintf("user@%d.service", uid) }

// orderOptions are the fstab options that a mount with nofail needs for the
// last sync. A disk that is unlocked with a passphrase gets no time limit: the
// time to type it would count.
func orderOptions(device string, uid int) string {
	opts := "x-systemd.before=" + userManager(uid)
	switch {
	case strings.HasPrefix(device, "/dev/mapper/"), strings.HasPrefix(device, "/dev/dm-"):
	case strings.HasPrefix(device, "/dev/"):
		opts += ",x-systemd.device-timeout=" + deviceWait
	default:
		opts += ",x-systemd.mount-timeout=" + deviceWait
	}
	return opts
}

// exchangeMount is the mount that holds the exchange.
func exchangeMount(env *core.Env) (mountEntry, bool) {
	mounts, err := core.ReadFile(mountsFile)
	if err != nil {
		return mountEntry{}, false
	}
	share := env.ShareRoot
	if r, err := filepath.EvalSymlinks(share); err == nil {
		share = r
	}
	return mountOf(parseMounts(string(mounts)), share)
}

// lateLastSync says why the exchange can be gone at shutdown before the last
// sync, and the exact change that puts it right. what is "" when the order is
// right or cannot be told. network is set for a mount that is not on a disk of
// this computer: a login that waits for a server can be worse than a late sync.
func lateLastSync(env *core.Env, run Runner, uid int) (what, fix string, network bool) {
	if env.IsLocalCopy() {
		return "", "", false
	}
	m, ok := exchangeMount(env)
	if !ok || m.dir == "/" {
		return "", "", false
	}
	// systemctl takes the path of a mount for its unit.
	unit := properties(run, m.dir, "Before", "FragmentPath")
	if unit["Before"] == "" {
		return "", "", false
	}
	network = !strings.HasPrefix(m.device, "/dev/")
	manager := userManager(uid)
	// The user's systemd starts after local-fs.target, as every service does,
	// and stops before it.
	inTime := []string{manager, "local-fs.target"}
	after := strings.Fields(properties(run, manager, "After")["After"])
	inTime = append(inTime, after...)
	if slices.Contains(after, "systemd-user-sessions.service") {
		inTime = append(inTime, "remote-fs.target")
	}
	for _, b := range strings.Fields(unit["Before"]) {
		if slices.Contains(inTime, b) {
			return "", "", false
		}
	}
	what = fmt.Sprintf("at shutdown %s can be unmounted before the last sync, which then does nothing; what is new since the sync before it reaches the exchange after the next start", m.dir)

	fstab, _ := core.ReadFile(fstabFile)
	line, fields := fstabLine(string(fstab), m.dir)
	const reload = "sudo systemctl daemon-reload"
	switch path := unit["FragmentPath"]; {
	case line != "" && slices.Contains(strings.Split(fields[3], ","), "x-systemd.before="+manager):
		return what, "systemd has not read the present " + fstabFile + " yet; run: " + reload, network
	case line != "":
		return what, fmt.Sprintf("in %s, replace the line\n           %s\n         by\n           %s\n         then run: %s",
			fstabFile, line, withOrder(line, fields, m.device, uid), reload), network
	case path != "" && !strings.HasPrefix(path, "/run/"):
		return what, fmt.Sprintf("in the section [Unit] of %s, add the line\n           Before=%s\n         then run: %s", path, manager, reload), network
	}
	fix = "mount it from " + fstabFile + ", with the option x-systemd.before=" + manager
	if _, line := fstabSuggestion(filepath.Join(m.dir, "x"), readText(mountsFile), string(fstab), uuidFromDisk, uid, os.Getgid()); line != "" {
		fix = fmt.Sprintf("it is not mounted from %s; add the line\n           %s\n         then run: %s", fstabFile, line, reload)
	}
	return what, fix, network
}

func readText(path string) string {
	data, _ := core.ReadFile(path)
	return string(data)
}

// properties reads properties of a unit of the system.
func properties(run Runner, unit string, names ...string) map[string]string {
	out := map[string]string{}
	text, err := run("systemctl", "show", "--property="+strings.Join(names, ","), "--", unit)
	if err != nil {
		return out
	}
	for _, l := range strings.Split(text, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok && slices.Contains(names, k) {
			out[k] = v
		}
	}
	return out
}

// fstabLine finds the line that mounts something on dir, with its fields.
func fstabLine(fstab, dir string) (line string, fields []string) {
	for _, l := range strings.Split(fstab, "\n") {
		f := strings.Fields(l)
		if len(f) >= 4 && !strings.HasPrefix(f[0], "#") && filepath.Clean(unescapeOctal(f[1])) == filepath.Clean(dir) {
			line, fields = strings.TrimSpace(l), f
		}
	}
	return line, fields
}

// withOrder is the fstab line with the options of orderOptions. An option that
// it has already stays as it is.
func withOrder(line string, fields []string, device string, uid int) string {
	opts := fields[3]
	for _, o := range strings.Split(orderOptions(device, uid), ",") {
		name, _, _ := strings.Cut(o, "=")
		if name != "x-systemd.before" && strings.Contains(","+opts, ","+name+"=") {
			continue
		}
		opts += "," + o
	}
	// The third field ends where the options begin.
	at := 0
	for _, f := range fields[:3] {
		at += strings.Index(line[at:], f) + len(f)
	}
	return line[:at] + strings.Replace(line[at:], fields[3], opts, 1)
}

// RefreshUnits brings the descriptions in our systemd units up to date after
// an update of the program; only install writes the rest of them. It returns
// lines for the report of the sync.
func RefreshUnits(env *core.Env) []string {
	exe, err := os.Executable()
	if err != nil || !isSameFile(exe, env.LocalBin) || !env.Config.UpdatesItself() {
		return nil
	}
	return refreshUnits(env, ExecRunner)
}

func refreshUnits(env *core.Env, run Runner) []string {
	dir, changed := systemdUnitDir(env), false
	for name, want := range systemdUnits(env.LocalBin) {
		path := filepath.Join(dir, name)
		old, err := core.ReadFile(path)
		if err != nil || string(old) == want || !sameUnit(string(old), want) || unitState(path, env) != mine {
			continue
		}
		if err := core.AtomicWrite(path, []byte(want), 0o644); err != nil {
			return []string{fmt.Sprintf("The systemd units could not be brought up to date: %v", err)}
		}
		changed = true
	}
	if !changed {
		return nil
	}
	if _, err := run("systemctl", "--user", "daemon-reload"); err != nil {
		return []string{fmt.Sprintf("Updated the systemd units; systemd reads them at the next login: %v", err)}
	}
	return []string{"Updated the descriptions of the systemd units."}
}
