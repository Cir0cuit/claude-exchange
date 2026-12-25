package install

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/ours"
	"github.com/Cir0cuit/claude-exchange/skill"
)

// releasePrograms are the programs of a release, one for each platform claude-exchange is
// built for, plus the windowless twin that the Windows scheduled task runs.
var releasePrograms = []string{"claude-exchange-linux-amd64", "claude-exchange-linux-arm64", "claude-exchange-windows-amd64.exe", "claude-exchangew-windows-amd64.exe"}

// formerPrograms are the names of releasePrograms before 1.4.0. Hosts that
// still run such a version update themselves from there.
var formerPrograms = map[string]string{
	"claude-exchange-linux-amd64":        "cx-linux-amd64",
	"claude-exchange-windows-amd64.exe":  "cx-windows-amd64.exe",
	"claude-exchangew-windows-amd64.exe": "cxw-windows-amd64.exe",
}

// hasFormerHosts reports whether a host that uses the exchange may still run a
// version from before 1.4.0: such a version put its programs there, and says
// in the mirror which one it is.
func hasFormerHosts(env *core.Env) bool {
	for _, name := range formerPrograms {
		if core.Exists(env.SharePath("bin", name)) {
			return true
		}
	}
	hosts, _ := env.Hosts()
	return slices.ContainsFunc(hosts, func(h core.HostInfo) bool { return hasFormerNames(h.CxVersion) })
}

// releaseDocs go to the top of the exchange when the release has them.
var releaseDocs = []string{"INSTALL.md", "README.md", "LICENSE"}

const deployLock = "deploy"

// highestFile, at the top of the exchange, holds the highest version that the
// exchange ever had. With an earlier one in bin/VERSION the user went back, and
// no host puts the later one there again from its package (wentBack).
const highestFile = ".highest-version"

func highestVersion(env *core.Env) string {
	data, _ := core.ReadFile(env.SharePath(highestFile))
	return strings.TrimSpace(string(data))
}

// noteHighest brings highestFile up to date for a deploy of version over there.
func noteHighest(env *core.Env, version, there string) error {
	was := highestVersion(env)
	highest := was
	for _, v := range []string{there, version} {
		if _, dotted := core.DottedVersion(v); dotted && (highest == "" || core.NewerRelease(v, highest)) {
			highest = v
		}
	}
	if highest == was {
		return nil
	}
	return core.AtomicWrite(env.SharePath(highestFile), []byte(highest+"\n"), 0o666)
}

// release is an unpacked release archive.
type release struct{ dir, version string }

// releaseFiles are the files that every release has, with / between folders.
func releaseFiles() []string {
	return append([]string{"VERSION", "skill/claude-exchange/SKILL.md"}, releasePrograms...)
}

// openRelease checks that dir holds a complete release.
func openRelease(dir string) (release, error) {
	r := release{dir: dir}
	missing := func(name string) error {
		return fmt.Errorf("%s is not a release of claude-exchange: it has no %s; unpack a release archive and run its claude-exchange deploy, or name the unpacked folder with --from DIR", dir, name)
	}
	for _, name := range releaseFiles() {
		if st, err := os.Stat(filepath.Join(dir, filepath.FromSlash(name))); err != nil || !st.Mode().IsRegular() {
			return r, missing(name)
		}
	}
	data, err := core.ReadFile(filepath.Join(dir, "VERSION"))
	if err != nil {
		return r, fmt.Errorf("cannot read the version of the release: %w", err)
	}
	r.version = strings.TrimSpace(string(data))
	if r.version == "" || strings.ContainsAny(r.version, " \t\r\n") {
		return r, fmt.Errorf("%s holds no version", filepath.Join(dir, "VERSION"))
	}
	return r, nil
}

// Deploy runs `claude-exchange deploy` (DESIGN §10): it puts the release that the folder
// from holds ("" means the folder of the running program) onto the exchange.
// The other hosts update themselves from there. With a server it is sent
// there too; when the server does not get it, that is an error after the folder
// has it.
func Deploy(env *core.Env, from string, w io.Writer) error {
	if err := env.EnsureLocalCopy(); err != nil {
		return err
	}
	rel, err := findRelease(env, from, "")
	if err != nil {
		return err
	}
	server := env.HasRemote() || env.RemoteErr != nil
	if server {
		if err := checkServerVersion(env, rel.version); err != nil {
			return err
		}
	}
	if err := deploy(env, rel, w); err != nil {
		return err
	}
	if server {
		if err := sendDeploy(env, rel.version, w); err != nil {
			fmt.Fprintln(w, "The hosts that use this folder update themselves at their next session start or sync, the other ones after the server has it.")
			return err
		}
	}
	fmt.Fprintln(w, "Every host updates itself at its next session start or sync.")
	return nil
}

// errNoRelease is wrapped by the error for a program without a release beside
// it, such as the installed one.
var errNoRelease = errors.New("this program has no release files beside it")

// releaseProgram is the program of a release for this platform.
func releaseProgram() string {
	name := programName + "-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

// noExchangeYet turns errNoRelease of a claude-exchange init into what the user can do.
func (in *installer) noExchangeYet(where string, err error) error {
	if !errors.Is(err, errNoRelease) {
		return err
	}
	return fmt.Errorf("there is no exchange in %s yet; to create one, unpack a release archive and run %s init in it; if it should be there already, mount its disk", where, releaseProgram())
}

// findRelease opens the release in from, or in the folder of the program exe
// ("" means the running one).
func findRelease(env *core.Env, from, exe string) (release, error) {
	if from == "" {
		if exe == "" {
			var err error
			if exe, err = os.Executable(); err != nil {
				return release{}, fmt.Errorf("cannot find the running program: %w", err)
			}
		}
		if r, err := filepath.EvalSymlinks(exe); err == nil {
			exe = r
		}
		from = filepath.Dir(exe)
		if !core.Exists(filepath.Join(from, "VERSION")) && !(env.ShareRoot != "" && runningFrom(env.ShareRoot, from)) {
			return release{}, fmt.Errorf("%w: unpack a release archive and run %s deploy in it, or name the unpacked folder: claude-exchange deploy --from FOLDER", errNoRelease, releaseProgram())
		}
	} else {
		from = userPath(env, from)
	}
	if env.ShareRoot != "" && runningFrom(env.ShareRoot, from) {
		return release{}, fmt.Errorf("%s is on the exchange already; unpack a release elsewhere and run its claude-exchange deploy, or name that folder with --from DIR", from)
	}
	return openRelease(from)
}

// userPath makes a path given on the command line absolute.
func userPath(env *core.Env, p string) string {
	p = core.NativePath(core.ExpandHome(p, env.Home))
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

// deploy copies rel to the exchange. The other hosts update when bin/VERSION
// changes, so that comes last. skill/VERSION is written before the skill:
// from then until bin/VERSION says the same, no host takes the skill, so none
// gets the new skill with the old program. A deploy that stops anywhere
// leaves every host with what it has.
func deploy(env *core.Env, rel release, w io.Writer) error { return deployOver(env, rel, w, nil) }

// deployOver is deploy for a release that goes only over some versions: over is
// asked about the one on the exchange when no other host can change it any more.
func deployOver(env *core.Env, rel release, w io.Writer, over func(there string) bool) error {
	step := func(name, format string, args ...any) {
		fmt.Fprintf(w, "%-10s %s\n", name+":", fmt.Sprintf(format, args...))
	}
	unlock, err := core.ShareLock(env, deployLock)
	if errors.Is(err, core.ErrLocked) {
		return fmt.Errorf("another deploy is running: %w", err)
	}
	if err != nil {
		return err
	}
	defer unlock()
	if over != nil && !over(shareVersion(env)) {
		return errOvertaken
	}

	bin, skillTo := env.SharePath("bin"), env.SharePath("skill", "claude-exchange")
	for _, dir := range []string{bin, skillTo} {
		if err := core.MkdirShare(dir); err != nil {
			return err
		}
	}
	// What a stopped deploy left half written: nobody else writes here now.
	halves, _ := filepath.Glob(filepath.Join(globQuote(bin), ".*.tmp"))
	for _, p := range halves {
		_ = os.Remove(p)
	}
	formerHosts := hasFormerHosts(env)
	for _, name := range releasePrograms {
		names := []string{name}
		if former, ok := formerPrograms[name]; ok && formerHosts {
			names = append(names, former)
		}
		for _, to := range names {
			dst := filepath.Join(bin, to)
			// The Windows program can be the one that runs from the exchange
			// right now; replaceBinary moves it aside.
			if _, err := replaceBinary(filepath.Join(rel.dir, name), dst, runtime.GOOS); err != nil {
				return err
			}
			core.SharePerm(dst)
		}
	}
	step("programs", "%s", bin)

	var docs []string
	for _, name := range releaseDocs {
		src := filepath.Join(rel.dir, name)
		if !core.Exists(src) {
			continue
		}
		if err := core.CopyFile(src, env.SharePath(name)); err != nil {
			return err
		}
		core.SharePerm(env.SharePath(name))
		docs = append(docs, name)
	}
	if len(docs) > 0 {
		step("documents", "%s", strings.Join(docs, ", "))
	}

	version := []byte(rel.version + "\n")
	if err := core.AtomicWrite(env.SharePath("skill", "VERSION"), version, 0o666); err != nil {
		return err
	}
	if _, err := syncDir(filepath.Join(rel.dir, "skill", "claude-exchange"), skillTo, false); err != nil {
		return err
	}
	_ = filepath.WalkDir(skillTo, func(path string, _ fs.DirEntry, err error) error {
		if err == nil {
			core.SharePerm(path)
		}
		return nil
	})
	// A version from before 1.4.0 that still runs somewhere would go on
	// installing the skill under its former name.
	if former := env.SharePath("skill", ours.FormerName); skillState(former) == mine {
		if err := os.RemoveAll(former); err != nil {
			return fmt.Errorf("cannot remove the skill under its former name: %w", err)
		}
	}
	step("skill", "%s", skillTo)

	was := shareVersion(env)
	if err := noteHighest(env, rel.version, was); err != nil {
		return err
	}
	if err := core.AtomicWrite(filepath.Join(bin, "VERSION"), version, 0o666); err != nil {
		return err
	}
	if was != "" && was != rel.version {
		step("version", "%s, before that %s", rel.version, was)
	} else {
		step("version", "%s", rel.version)
	}
	return nil
}

// skillSource is where an install takes the skill from: the exchange, or the
// program itself when the exchange has none.
func skillSource(env *core.Env) (src fs.FS, from string) {
	dir := env.SharePath("skill", "claude-exchange")
	if core.Exists(filepath.Join(dir, "SKILL.md")) {
		return os.DirFS(dir), dir
	}
	return skill.Exchange(), "this program"
}
