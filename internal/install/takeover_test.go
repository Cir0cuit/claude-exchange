package install

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// packageAt makes a package with uv's place for tools on the host h.
func (h *earlierHost) packageAt(t *testing.T, version string) string {
	t.Helper()
	if err := core.OnlyMine(h.home); err != nil && runtime.GOOS == "windows" {
		onlyMine = func(string) error { return nil }
		t.Cleanup(func() { onlyMine = core.OnlyMine })
	}
	return newPackage(t, filepath.Join(h.home, ".local", "share", "uv", "tools", "claude-exchange"), "python3.13", version)
}

// takeOver runs a command of the package, sync or another one.
func (h *earlierHost) takeOver(sync bool) (out string, replaced bool) {
	var w bytes.Buffer
	in := &installer{w: &bytes.Buffer{}, env: h.env, run: h.run, goos: h.goos, opts: Options{run: h.run}}
	replaced = in.takeOver(installedProgram(h.env), sync, func() (*core.Env, error) { return h.env, nil }, &w)
	return w.String(), replaced
}

func newTakeOverHost(t *testing.T) *earlierHost {
	t.Helper()
	if runtime.GOOS == "windows" || runtime.GOARCH != "amd64" {
		t.Skip("the host is a Linux one on x86-64")
	}
	h := handHost(t, "linux", entry(goneCopy))
	other := "/home/before/.local/share/claude-exchange/claude-exchange"
	writeFile(t, filepath.Join(h.claudeDir, "settings.json"), settingsWith(other, "Bash(ls "))
	return h
}

// A command of the package replaces an earlier program, also one that knows
// nothing about packages, with everything around it.
func TestTakeOver(t *testing.T) {
	h := newTakeOverHost(t)
	dir := h.packageAt(t, "3.0.0")
	out, replaced := h.takeOver(false)
	if !replaced || !strings.HasPrefix(out, "claude-exchange 3.0.0 has replaced 1.4.0 on this host; the config stays. It is on the exchange") ||
		!strings.Contains(out, `Switched the MCP server "claude-exchange" from `+goneCopy) {
		t.Errorf("%v: %s", replaced, out)
	}
	if got := h.read(h.env.LocalBin); got != "3.0.0 claude-exchange-linux-amd64" || shareVersion(h.env) != "3.0.0" {
		t.Errorf("installed %q, the exchange has %s", got, shareVersion(h.env))
	}
	settings := h.read(filepath.Join(h.claudeDir, "settings.json"))
	if strings.Contains(settings, "/home/before/") || strings.Count(settings, h.env.LocalBin+" hook session-") != 2 || !strings.Contains(settings, `"timeout": 20`) {
		t.Errorf("settings.json:\n%s", settings)
	}
	if h.read(h.claudeJSON) != h.present() || h.read(filepath.Join(skillDir(h.env), "SKILL.md")) != skillText("3.0.0") {
		t.Errorf("the MCP entry or the skill is not the present one:\n%s", h.read(h.claudeJSON))
	}
	if got := readPackages(h.stateDir).Folders; !slices.Equal(got, []string{dir}) {
		t.Errorf("remembered %q", got)
	}
	writeFile(t, h.env.LocalBin, "claude-exchange 3.0.0")
	h.calls = nil
	if out, replaced := h.takeOver(false); out != "" || replaced || len(h.calls) != 1 {
		t.Errorf("the next command: %q, calls %q", out, h.calls)
	}
}

// What the exchange has decides: a later version comes from there, and an
// earlier one that the user went back to stays.
func TestTakeOverFollowsTheExchange(t *testing.T) {
	h := newTakeOverHost(t)
	h.packageAt(t, "3.0.0")
	must(t, Deploy(h.env, newRelease(t, "3.2.0"), &bytes.Buffer{}))
	if out, _ := h.takeOver(true); !strings.HasPrefix(out, "claude-exchange 3.2.0 has replaced 1.4.0") || strings.Contains(out, "is on the exchange") || !strings.HasPrefix(h.read(h.env.LocalBin), "3.2.0 ") {
		t.Errorf("a later version there: %s", out)
	}
	writeFile(t, h.env.LocalBin, "claude-exchange 2.0.0")
	must(t, Deploy(h.env, newRelease(t, "2.0.0"), &bytes.Buffer{}))
	if out, replaced := h.takeOver(true); out != "" || replaced || shareVersion(h.env) != "2.0.0" {
		t.Errorf("after going back: %s", out)
	}
}

func TestTakeOverWaits(t *testing.T) {
	for name, tc := range map[string]struct {
		spoil func(t *testing.T, h *earlierHost, dir string)
		want  string
	}{
		"the exchange is away": {func(t *testing.T, h *earlierHost, _ string) {
			h.env.ShareRoot, h.env.ShareErr = "", &core.ShareError{Reason: "the disk is away"}
		}, "waits, and 1.4.0 goes on: the disk is away. When that is settled, run claude-exchange sync."},
		"another host deploys": {func(t *testing.T, h *earlierHost, _ string) {
			unlock, err := core.ShareLock(h.env, deployLock)
			must(t, err)
			t.Cleanup(unlock)
		}, "Another host is putting a version of claude-exchange on the exchange right now, so this command still runs 1.4.0; the next one looks again.\n"},
		"a sync is at it": {func(t *testing.T, h *earlierHost, _ string) {
			unlock, err := core.Lock(h.stateDir, packageLock)
			must(t, err)
			t.Cleanup(unlock)
		}, "Another command is putting claude-exchange 3.0.0 in place right now, so this command still runs 1.4.0; the next one looks again.\n"},
		"half a package": {func(t *testing.T, h *earlierHost, dir string) {
			must(t, os.Remove(filepath.Join(dir, releasePrograms[1])))
		}, "it is not complete"},
		"self_update is off": {func(t *testing.T, h *earlierHost, _ string) {
			no := false
			h.env.Config.SelfUpdate = &no
		}, ""},
		"it belongs to another user": {func(t *testing.T, h *earlierHost, _ string) {
			onlyMine = func(string) error { return core.ErrOtherUser }
			t.Cleanup(func() { onlyMine = core.OnlyMine })
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTakeOverHost(t)
			tc.spoil(t, h, h.packageAt(t, "3.0.0"))
			before := h.read(h.claudeJSON)
			out, replaced := h.takeOver(false)
			if replaced || (out == "") != (tc.want == "") || !strings.Contains(out, tc.want) || strings.Count(out, "\n") > 1 {
				t.Errorf("%v: %q", replaced, out)
			}
			if h.read(h.env.LocalBin) != "claude-exchange 1.4.0" || h.read(h.claudeJSON) != before || h.read(filepath.Join(h.share, "bin", "VERSION")) != "1.4.0\n" {
				t.Error("something changed")
			}
			// Commands are no syncs in a row.
			if p := readPackages(h.stateDir).Problem; p != nil && p.Syncs != 0 {
				t.Errorf("counted %d syncs", p.Syncs)
			}
		})
	}
}

// A host that does not update itself says so when the user asks for a sync.
func TestTakeOverWithoutSelfUpdate(t *testing.T) {
	h := newTakeOverHost(t)
	h.packageAt(t, "3.0.0")
	no := false
	h.env.Config.SelfUpdate = &no
	out, replaced := h.takeOver(true)
	if replaced || !strings.HasSuffix(out, "does not replace 1.4.0: self_update is off in "+h.env.ConfigPath()+". claude-exchange install replaces it once.\n") {
		t.Errorf("%v: %q", replaced, out)
	}
}

// A program that does not start is replaced too, with what the exchange has.
func TestTakeOverOfBrokenProgram(t *testing.T) {
	h := newTakeOverHost(t)
	h.packageAt(t, "3.0.0")
	must(t, Deploy(h.env, newRelease(t, "3.0.0"), &bytes.Buffer{}))
	writeFile(t, h.env.LocalBin, "")
	if out, replaced := h.takeOver(false); !replaced || !strings.HasPrefix(out, "claude-exchange 3.0.0 has replaced the installed program, which does not start, on this host") || !strings.HasPrefix(h.read(h.env.LocalBin), "3.0.0 ") {
		t.Errorf("%v: %q", replaced, out)
	}
	writeFile(t, h.env.LocalBin, "")
	h.env.ShareRoot, h.env.ShareErr = "", &core.ShareError{Reason: "the disk is away"}
	if out, replaced := h.takeOver(false); replaced || !strings.Contains(out, "waits, and the installed program does not start: the disk is away.") {
		t.Errorf("without the exchange: %v: %q", replaced, out)
	}
}

func TestTakeOverFormerNames(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOARCH != "amd64" {
		t.Skip("the host is a Linux one on x86-64")
	}
	h := newEarlierHost(t, "linux")
	writeFile(t, h.env.FormerBins[0], "cx 1.3.0 (linux/amd64)")
	writeFile(t, filepath.Join(h.share, "bin", "VERSION"), "1.3.0\n")
	// The program of the release must answer to its name.
	dir := h.packageAt(t, "3.0.0")
	run := h.run
	in := &installer{w: &bytes.Buffer{}, env: h.env, goos: h.goos, opts: Options{run: h.run}, run: func(name string, args ...string) (string, error) {
		out, err := run(name, args...)
		if v, ok := strings.CutSuffix(out, " claude-exchange-linux-amd64"); ok {
			out = "claude-exchange " + v
		}
		return out, err
	}}
	var out bytes.Buffer
	if !in.takeOver(installedProgram(h.env), false, func() (*core.Env, error) { return h.env, nil }, &out) ||
		!strings.Contains(out.String(), "claude-exchange 3.0.0 has replaced 1.3.0") || !strings.HasPrefix(h.read(h.env.LocalBin), "3.0.0 ") {
		t.Errorf("from %s: %s", dir, out.String())
	}
	list, err := readServers(h.claudeJSON)
	must(t, err)
	if list.Has(formerMCPName) || !samePath(list.Object(mcpName).String("command"), h.env.LocalBin) || strings.Contains(h.services(), "/cx ") {
		t.Errorf("still under the former name:\n%s\n%s", h.read(h.claudeJSON), h.services())
	}
}

func TestFindReleases(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir()) // without the short names of Windows
	must(t, err)
	slash := func(paths []string) (out []string) {
		for _, p := range paths {
			rel, err := filepath.Rel(home, p)
			must(t, err)
			out = append(out, filepath.ToSlash(rel))
		}
		return out
	}
	vars := map[string]string{
		"UV_TOOL_DIR": filepath.Join(home, "uvtools"), "PIPX_HOME": "~/pipxhome", "XDG_DATA_HOME": filepath.Join(home, "data"),
		"APPDATA": filepath.Join(home, "Roaming"), "LOCALAPPDATA": filepath.Join(home, "Local"), "PATH": "bin" + string(filepath.ListSeparator) + filepath.Join(home, "bin"),
	}
	getenv := func(name string) string { return vars[name] }
	env := &core.Env{Home: home}
	for goos, want := range map[string][]string{
		"linux": {".local/pipx/venvs/claude-exchange", ".local/share/pipx/venvs/claude-exchange", ".local/share/uv/tools/claude-exchange",
			"data/pipx/venvs/claude-exchange", "data/uv/tools/claude-exchange", "pipxhome/venvs/claude-exchange", "uvtools/claude-exchange"},
		"windows": {".local/pipx/venvs/claude-exchange", "Local/pipx/pipx/venvs/claude-exchange", "Roaming/uv/data/tools/claude-exchange", "Roaming/uv/tools/claude-exchange",
			"data/pipx/venvs/claude-exchange", "data/uv/tools/claude-exchange", "pipx/venvs/claude-exchange", "pipxhome/venvs/claude-exchange", "uvtools/claude-exchange"},
	} {
		if got := slash(toolEnvironments(env, goos, getenv)); !slices.Equal(got, want) {
			t.Errorf("on %s:\n%q, want\n%q", goos, got, want)
		}
	}
	isolated := &core.Env{Home: home, Isolated: true}
	if got := toolEnvironments(isolated, "linux", getenv); len(got) != 3 {
		t.Errorf("isolated: %q", got)
	}

	// pip --user, and commands on PATH.
	release := func(site string) string {
		dir := filepath.Join(home, filepath.FromSlash(site), packageName, packageRelease)
		writeFile(t, filepath.Join(dir, "VERSION"), "3.0.0\n")
		return dir
	}
	want := []string{release(".local/lib/python3.13/site-packages"), release("opt/lib64/python3.14/site-packages")}
	writeFile(t, filepath.Join(home, "opt", "bin", "claude-exchange"), "")
	must(t, os.MkdirAll(filepath.Join(home, "bin"), 0o755))
	link := func(to string) {
		t.Helper()
		_ = os.Remove(filepath.Join(home, "bin", "claude-exchange"))
		if err := os.Symlink(filepath.Join(home, filepath.FromSlash(to)), filepath.Join(home, "bin", "claude-exchange")); err != nil {
			t.Skip(err)
		}
	}
	link("opt/bin/claude-exchange")
	if got := findReleases(env, "linux", getenv); !slices.Equal(got, want) {
		t.Errorf("found %q, want %q", got, want)
	}
	// An environment of a project counts only as a tool of uv or pipx.
	release("project/lib/python3.13/site-packages")
	writeFile(t, filepath.Join(home, "project", "bin", "claude-exchange"), "")
	writeFile(t, filepath.Join(home, "project", "pyvenv.cfg"), "")
	link("project/bin/claude-exchange")
	if got := findReleases(env, "linux", getenv); len(got) != 1 {
		t.Errorf("the environment of a project: %q", got)
	}
	writeFile(t, filepath.Join(home, "project", "uv-receipt.toml"), "")
	if got := findReleases(env, "linux", getenv); len(got) != 2 {
		t.Errorf("a tool in an unusual place: %q", got)
	}
	if got := findReleases(isolated, "linux", getenv); len(got) != 1 {
		t.Errorf("isolated: %q", got)
	}
	user := release("Roaming/Python/Python313/site-packages")
	tool := release("Roaming/uv/tools/claude-exchange/Lib/site-packages")
	if got := findReleases(env, "windows", getenv); !slices.Equal(got, []string{tool, user}) {
		t.Errorf("on Windows: %q", got)
	}
}

// A package that nobody ran a command of is found by the sync.
func TestOfferPackageThatNobodyRan(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the package is where uv puts it on Linux; test/upgrade/run.sh covers Windows")
	}
	env, _, dir := packageHost(t, "3.0.0", "3.1.0")
	must(t, os.Remove(filepath.Join(env.StateDir, packageFile)))
	if text, _ := PackageStatus(env); !strings.Contains(text, "3.1.0") || !strings.Contains(text, "the next sync puts it") {
		t.Errorf("status: %s", text)
	}
	if line := offer(env); !strings.Contains(line, "Put claude-exchange 3.1.0") || !slices.Equal(readPackages(env.StateDir).Folders, []string{dir}) {
		t.Errorf("%q, remembered %q", line, readPackages(env.StateDir).Folders)
	}
}

func TestOfferLine(t *testing.T) {
	env, _, _ := packageHost(t, "3.1.0", "3.1.0")
	o := Offer{version: "3.1.0"}
	if got := o.Line(env, ""); !strings.Contains(got, "every host updates itself") {
		t.Errorf("a folder: %s", got)
	}
	env.Remote.Target.Host = "nas"
	for server, want := range map[string]string{"3.1.0": "every host updates itself", "": "the server gets it when", "3.0.0": "the server gets it when"} {
		if got := o.Line(env, server); !strings.Contains(got, want) {
			t.Errorf("the server has %q: %s", server, got)
		}
	}
	if got := o.Line(env, "3.2.0"); got != "" {
		t.Errorf("a later version on the server: %s", got)
	}
	writeFile(t, env.SharePath("bin", "VERSION"), "3.2.0\n")
	if got := o.Line(env, "3.2.0"); got != "" {
		t.Errorf("a later version from the server: %s", got)
	}
}

// Without the note of the sync, status finds out by itself why a package does
// not go to the exchange.
func TestPackageStatusWithoutNote(t *testing.T) {
	env, venv, dir := packageHost(t, "3.0.0", "3.1.0")
	must(t, os.Remove(filepath.Join(dir, releasePrograms[1])))
	if text, fine := PackageStatus(env); fine || !strings.Contains(text, "it cannot be put on the exchange: it is not complete") {
		t.Errorf("a package that is not complete: %s", text)
	}
	writeFile(t, filepath.Join(venv, "uv-receipt.toml"), "")
	if text, _ := PackageStatus(env); !strings.HasSuffix(text, "If no upgrade is running right now, run uv tool install --reinstall claude-exchange") {
		t.Errorf("a tool of uv: %s", text)
	}
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		return
	}
	env, _, _ = packageHost(t, "3.0.0", "3.1.0")
	must(t, os.Chmod(env.StateDir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(env.StateDir, 0o700) })
	if line := offer(env); !strings.Contains(line, "was not put on the exchange: cannot create the lock file") {
		t.Errorf("sync: %q", line)
	}
	if text, fine := PackageStatus(env); fine || !strings.Contains(text, "permission denied") {
		t.Errorf("a state folder that cannot be written: %s", text)
	}
}

func TestDoctorPackages(t *testing.T) {
	env, venv, dir := packageHost(t, "3.1.0", "3.1.0")
	writeFile(t, filepath.Join(venv, "uv-receipt.toml"), "")
	pipx := filepath.Join(env.Home, ".local", "share", "pipx", "venvs", "claude-exchange")
	check := func() string {
		var out bytes.Buffer
		doctorPackages(env, &checker{w: &out})
		return out.String()
	}
	if out := check(); strings.Contains(out, "warning") || !strings.Contains(out, "claude-exchange 3.1.0 in "+filepath.Dir(dir)) {
		t.Errorf("one package: %s", out)
	}
	earlier := newPackage(t, pipx, "python3.13", "3.0.0")
	writeFile(t, filepath.Join(pipx, "pipx_metadata.json"), "{}")
	rememberPackage(env.StateDir, earlier)
	want := "2 packages are installed; the one with the highest version counts, claude-exchange 3.1.0 in " + filepath.Dir(dir) +
		". Also there: claude-exchange 3.0.0 in " + filepath.Dir(earlier) + "; if you do not need the others: pipx uninstall claude-exchange\n"
	if out := check(); !strings.Contains(out, want) {
		t.Errorf("two packages: %s", out)
	}
}

// Of the same version the one of uv counts, and pip takes the command away.
func TestDoctorPackagesOfOneVersion(t *testing.T) {
	env, venv, dir := packageHost(t, "3.1.0", "3.1.0")
	writeFile(t, filepath.Join(venv, "uv-receipt.toml"), "")
	pip := newPackage(t, filepath.Join(env.Home, "opt"), "python3.13", "3.1.0")
	must(t, os.Remove(filepath.Join(env.Home, "opt", "pyvenv.cfg")))
	must(t, os.Remove(filepath.Join(env.Home, "opt", "CACHEDIR.TAG")))
	rememberPackage(env.StateDir, pip)
	var out bytes.Buffer
	doctorPackages(env, &checker{w: &out})
	if !strings.Contains(out.String(), "counts, claude-exchange 3.1.0 in "+filepath.Dir(dir)+".") ||
		!strings.Contains(out.String(), "if you do not need the others: pip uninstall claude-exchange and then uv tool install --force claude-exchange\n") {
		t.Errorf("%s", out.String())
	}
}

// An earlier copy of the program that comes first on PATH.
func TestDoctorCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the command is a file with a mode")
	}
	env, venv, _ := packageHost(t, "3.1.0", "3.1.0")
	bin := filepath.Join(env.Home, "bin")
	command := filepath.Join(bin, "claude-exchange")
	writeFile(t, command, "")
	must(t, os.Chmod(command, 0o755))
	t.Setenv("PATH", bin)
	before := core.Version
	core.Version = "3.1.0"
	t.Cleanup(func() { core.Version = before })
	env.Isolated = false
	check := func(version string) string {
		var out bytes.Buffer
		doctorCommand(env, &checker{w: &out}, func(name string, args ...string) (string, error) {
			return "claude-exchange " + version + " (linux/amd64)", nil
		})
		return out.String()
	}
	if out := check("3.1.0"); out != "" {
		t.Errorf("the present version: %s", out)
	}
	if out := check("3.0.0"); !strings.Contains(out, "is "+command+", an earlier copy with version 3.0.0; delete it and use "+env.LocalBin+"\n") {
		t.Errorf("a copy: %s", out)
	}
	writeFile(t, filepath.Join(venv, "uv-receipt.toml"), "")
	if out := check("3.0.0"); !strings.Contains(out, "delete it and use the command of the package, after uv tool install --force claude-exchange") {
		t.Errorf("a copy and a package of uv: %s", out)
	}
	must(t, os.Remove(command))
	must(t, os.Symlink(env.LocalBin, command))
	writeFile(t, env.LocalBin, "")
	if out := check("3.0.0"); out != "" {
		t.Errorf("a link to the installed program: %s", out)
	}
}

// An install from a package that is later than the exchange brings it there, so
// that no session start takes the earlier one.
func TestInstallPutsPackageOnExchange(t *testing.T) {
	env, _, dir := packageHost(t, "3.0.0", "3.1.0")
	opts := Options{run: newFakeRunner().run, exe: filepath.Join(dir, "claude-exchange-linux-amd64"), goos: "linux", NoScheduler: true, DryRun: true}
	var out bytes.Buffer
	if _ = Install(opts, &out); shareVersion(env) != "3.0.0" {
		t.Error("a dry run writes")
	}
	opts.DryRun = false
	out.Reset()
	if err := Install(opts, &out); err != nil && !strings.Contains(err.Error(), "in: mcp") {
		t.Error(err)
	}
	if shareVersion(env) != "3.1.0" || !strings.Contains(out.String(), "put claude-exchange 3.1.0 on the exchange") {
		t.Errorf("the exchange has %s\n%s", shareVersion(env), out.String())
	}
	writeFile(t, env.ConfigPath(), strings.Replace(readFile(t, env.ConfigPath()), "{", `{"self_update": false,`, 1))
	out.Reset()
	if _ = Install(opts, &out); !strings.Contains(out.String(), "self_update is off") || strings.Contains(out.String(), "the next sync here brings") {
		t.Errorf("with self_update off:\n%s", out.String())
	}
}

func TestVersionOf(t *testing.T) {
	for out, want := range map[string]string{"claude-exchange 1.4.2 (linux/amd64)": "1.4.2", "cx 1.3.0 (linux/amd64)": "1.3.0", "": "", "what": ""} {
		if got := versionOf(func(string, ...string) (string, error) { return out, nil }, "x"); got != want {
			t.Errorf("%q gives %q", out, got)
		}
	}
	if got := versionOf(func(string, ...string) (string, error) { return "a b", errors.New("no") }, "x"); got != "" {
		t.Errorf("a program that fails gives %q", got)
	}
}
