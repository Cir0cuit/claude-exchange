package install

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// uv, pipx and pip run no code of ours when they install the package, so a sync
// looks for it where they put it (DESIGN §10, Package).

// localPackage is a package on this computer.
type localPackage struct{ dir, version string }

func (p localPackage) String() string {
	return fmt.Sprintf("claude-exchange %s in %s", p.version, filepath.Dir(p.dir))
}

// packages are the packages on this computer, the one with the highest version
// first, and of the same version the one of uv. Development builds and what is only half there do not count. unnoted
// are the folders among them that package.json does not have yet.
func packages(env *core.Env) (all []localPackage, unnoted []string) {
	add := func(dir string) bool {
		if slices.ContainsFunc(all, func(p localPackage) bool { return p.dir == dir || isSameFile(p.dir, dir) }) {
			return false
		}
		data, err := core.ReadFile(filepath.Join(dir, "VERSION"))
		version := strings.TrimSpace(string(data))
		if _, dotted := core.DottedVersion(version); err != nil || !dotted {
			return false
		}
		all = append(all, localPackage{dir, version})
		return true
	}
	for _, folder := range readPackages(env.StateDir).Folders {
		for _, dir := range releasesAt(folder) {
			add(dir)
		}
	}
	for _, dir := range findReleases(env, runtime.GOOS, os.Getenv) {
		if !inCache(dir) && !errors.Is(onlyMine(dir), core.ErrOtherUser) && add(dir) {
			unnoted = append(unnoted, dir)
		}
	}
	slices.SortStableFunc(all, func(a, b localPackage) int {
		va, _ := core.DottedVersion(a.version)
		vb, _ := core.DottedVersion(b.version)
		return cmp.Or(slices.Compare(vb, va), strings.Compare(toolOf(b.dir), toolOf(a.dir))) // uv, pipx, pip
	})
	return all, unnoted
}

// findReleases returns the release folders of the packages in the places where
// uv, pipx and pip --user put them, and behind the commands claude-exchange on
// PATH. Without a package that is a look at a few names.
func findReleases(env *core.Env, goos string, getenv func(string) string) (found []string) {
	for _, dir := range toolEnvironments(env, goos, getenv) {
		found = append(found, releasesIn(dir, goos)...)
	}
	// pip --user
	bins := []string{filepath.Join(env.Home, ".local", "bin")}
	if goos == "windows" {
		user := filepath.Join(roamingDir(env, getenv), "Python")
		pythons, _ := filepath.Glob(filepath.Join(globQuote(user), "Python3*"))
		for _, dir := range pythons {
			found = append(found, releasesIn(dir, goos)...)
		}
	} else {
		found = append(found, releasesIn(filepath.Join(env.Home, ".local"), goos)...)
	}
	if !env.Isolated {
		bins = append(bins, filepath.SplitList(getenv("PATH"))...)
	}
	command := programName
	if goos == "windows" {
		command += ".exe"
	}
	for _, dir := range bins {
		if !filepath.IsAbs(dir) || !isFile(filepath.Join(dir, command)) {
			continue
		}
		real, err := filepath.EvalSymlinks(filepath.Join(dir, command))
		if err != nil {
			continue
		}
		for _, dir := range releasesIn(filepath.Dir(filepath.Dir(real)), goos) {
			// The environment of a project is on PATH only while the user works
			// there. It counts after a command of it ran.
			if environment(dir) == "" || toolOf(dir) != "" {
				found = append(found, dir)
			}
		}
	}
	return found
}

// toolEnvironments are the environments that uv and pipx make for our package,
// there or not. The variables of the user do not count in an isolated
// environment, as for every other path (core.Paths).
func toolEnvironments(env *core.Env, goos string, getenv func(string) string) (out []string) {
	if env.Isolated {
		getenv = func(string) string { return "" }
	}
	tools := []string{core.ExpandHome(getenv("UV_TOOL_DIR"), env.Home)}
	pipx := []string{core.ExpandHome(getenv("PIPX_HOME"), env.Home)}
	if data := getenv("XDG_DATA_HOME"); data != "" {
		tools = append(tools, filepath.Join(data, "uv", "tools"))
		pipx = append(pipx, filepath.Join(data, "pipx"))
	}
	if goos == "windows" {
		roaming := roamingDir(env, getenv)
		local := cmp.Or(getenv("LOCALAPPDATA"), filepath.Join(env.Home, "AppData", "Local"))
		tools = append(tools, filepath.Join(roaming, "uv", "data", "tools"), filepath.Join(roaming, "uv", "tools"))
		pipx = append(pipx, filepath.Join(local, "pipx", "pipx"), filepath.Join(env.Home, "pipx"))
	} else {
		tools = append(tools, filepath.Join(env.Home, ".local", "share", "uv", "tools"))
		pipx = append(pipx, filepath.Join(env.Home, ".local", "share", "pipx"))
	}
	pipx = append(pipx, filepath.Join(env.Home, ".local", "pipx"))
	for _, dir := range tools {
		out = append(out, filepath.Join(dir, programName))
	}
	for _, dir := range pipx {
		out = append(out, filepath.Join(dir, "venvs", programName))
	}
	out = slices.DeleteFunc(out, func(dir string) bool { return !filepath.IsAbs(dir) })
	slices.Sort(out)
	return slices.Compact(out)
}

func roamingDir(env *core.Env, getenv func(string) string) string {
	if dir := getenv("APPDATA"); dir != "" && !env.Isolated {
		return dir
	}
	return filepath.Join(env.Home, "AppData", "Roaming")
}

// releasesIn returns the release folders of our package that belong to the
// Python installation or environment in the folder prefix.
func releasesIn(prefix, goos string) []string {
	layouts := [][]string{{"lib", "python3.0", "site-packages"}, {"lib64", "python3.0", "site-packages"}, {"lib", "python3.0", "dist-packages"}}
	if goos == "windows" {
		layouts = [][]string{{"Lib", "site-packages"}, {"site-packages"}}
	}
	for _, l := range layouts {
		site := filepath.Join(append([]string{prefix}, l...)...)
		if found := releasesAt(filepath.Join(site, packageName, packageRelease)); len(found) > 0 {
			return found
		}
	}
	return nil
}

// removeCommand removes the package in dir, "" when only the user can know how.
func removeCommand(dir string) string {
	switch tool := toolOf(dir); {
	case tool == "uv":
		return "uv tool uninstall claude-exchange"
	case tool != "":
		return tool + " uninstall claude-exchange"
	case environment(dir) == "":
		return "pip uninstall claude-exchange"
	}
	return ""
}

// installCommand installs the package in dir again, "" when only the user can
// know how.
func installCommand(dir string) string {
	switch tool := toolOf(dir); {
	case tool == "uv":
		return "uv tool install --reinstall claude-exchange"
	case tool == "pipx":
		return "pipx reinstall claude-exchange"
	case environment(dir) == "":
		return "pip install --force-reinstall claude-exchange"
	}
	return ""
}

// doctorCommand warns when the command claude-exchange on PATH is an earlier
// copy of the program, which nothing updates. The one of a package answers with
// the version of the installed program.
func doctorCommand(env *core.Env, c *checker, run Runner) {
	command := commandOnPath("")
	if env.Isolated || command == "" || isSameFile(command, env.LocalBin) {
		return
	}
	version := versionOf(run, command)
	if !core.NewerRelease(core.Version, version) {
		return
	}
	instead := env.LocalBin
	if all, _ := packages(env); len(all) > 0 && toolOf(all[0].dir) == "uv" {
		instead = "the command of the package, after uv tool install --force claude-exchange"
	}
	c.warn("the command claude-exchange in a terminal is %s, an earlier copy with version %s; delete it and use %s", command, version, instead)
}

// doctorPackages names the packages on this computer and which one counts.
func doctorPackages(env *core.Env, c *checker) {
	switch text, fine := PackageStatus(env); {
	case text != "" && fine:
		c.ok("package %s", text)
	case text != "":
		c.warn("package %s", text)
	}
	all, _ := packages(env)
	if len(all) < 2 {
		return
	}
	var others, remove []string
	for _, p := range all[1:] {
		others = append(others, p.String())
		if how := removeCommand(p.dir); how != "" && how != removeCommand(all[0].dir) {
			if toolOf(p.dir) == "" { // pip deletes the command, whoever made it
				how += " and then uv tool install --force claude-exchange"
			}
			remove = append(remove, how)
		}
	}
	fix := ""
	if len(remove) > 0 {
		fix = "; if you do not need the others: " + strings.Join(slices.Compact(remove), ", ")
	}
	c.warn("%d packages are installed; the one with the highest version counts, %s. Also there: %s%s", len(all), all[0], strings.Join(others, ", "), fix)
}
