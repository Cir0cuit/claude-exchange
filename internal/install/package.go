package install

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// The Python package of claude-exchange holds a whole release. When it was
// installed with uv, pipx or pip, the upgrades of that tool bring new releases
// to this computer, and a sync puts them on the exchange (DESIGN §10, Package).
// Such a package is in <site>/claude_exchange/release, and the list of its
// files with their checksums in <site>/claude_exchange-<version>.dist-info/RECORD.

const (
	packageName    = "claude_exchange" // its folder, and the start of the name of its list
	packageRelease = "release"
	packageFile    = "package.json" // in the state dir
	packageLock    = "package"
	packageStaged  = "package-release" // in the state dir, only while a sync works on it
	maxPackages    = 8
	// packageDone is set for the installed program when the one of the package
	// has looked after the package already in this sync.
	packageDone = "CLAUDE_EXCHANGE_PACKAGE_DONE"
)

// packageState is <state dir>/package.json.
type packageState struct {
	// Folders are the release folders of the packages on this computer.
	Folders []string `json:"folders"`
	// Seen is the highest version that this host saw on the exchange in SeenOn.
	// An exchange with a lower one went back to it because the user wanted that.
	Seen   string `json:"seen,omitempty"`
	SeenOn string `json:"seen_on,omitempty"`
	// Problem is why the package could not be put on the exchange.
	Problem *packageProblem `json:"problem,omitempty"`
}

type packageProblem struct {
	Version string `json:"version"`
	Text    string `json:"text"`
	Syncs   int    `json:"syncs"` // that failed in a row
	Told    bool   `json:"told"`  // a session start named it
}

// onlyMine is a variable for tests.
var onlyMine = core.OnlyMine

func readPackages(stateDir string) (st packageState) {
	data, err := core.ReadFile(filepath.Join(stateDir, packageFile))
	if err != nil || json.Unmarshal(data, &st) != nil {
		return packageState{}
	}
	return st
}

func (st packageState) save(stateDir string) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return core.AtomicWrite(filepath.Join(stateDir, packageFile), append(data, '\n'), 0o644)
}

// runningProgram is the path of this program as the starter of the package calls
// it. os.Executable follows symlinks, and uv can make the files of a package
// links into its cache.
func runningProgram() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if named := os.Args[0]; filepath.IsAbs(named) && isSameFile(named, exe) {
		return named, nil
	}
	return exe, nil
}

// packageOf is the release folder of the package that the program exe belongs
// to, "" when it is in none.
func packageOf(exe string) string {
	dir := filepath.Dir(exe)
	if filepath.Base(dir) != packageRelease || filepath.Base(filepath.Dir(dir)) != packageName || !isFile(filepath.Join(dir, "VERSION")) {
		return ""
	}
	return dir
}

// environment is the virtual environment that holds dir, "" without one.
func environment(dir string) string {
	for ; filepath.Dir(dir) != dir; dir = filepath.Dir(dir) {
		if isFile(filepath.Join(dir, "pyvenv.cfg")) {
			return dir
		}
	}
	return ""
}

// toolOf names the tool that made the environment of the package in dir and puts
// its command into the terminal: uv or pipx. It is "" for pip.
func toolOf(dir string) string {
	env := environment(dir)
	switch {
	case env == "":
	case isFile(filepath.Join(env, "uv-receipt.toml")):
		return "uv"
	case isFile(filepath.Join(env, "pipx_metadata.json")):
		return "pipx"
	}
	return ""
}

// inCache reports whether dir is in a cache, where uvx and pipx run put a
// package that they start once. Every cache has the file CACHEDIR.TAG at its
// top. A virtual environment has one too, wherever it is.
func inCache(dir string) bool {
	for ; filepath.Dir(dir) != dir; dir = filepath.Dir(dir) {
		if isFile(filepath.Join(dir, "CACHEDIR.TAG")) && !isFile(filepath.Join(dir, "pyvenv.cfg")) {
			return true
		}
	}
	return false
}

// rememberPackage notes that dir is the release folder of a package. The first
// sync after an upgrade of it looks there. One of another user, whose command
// root runs for example, is none of this host.
func rememberPackage(stateDir, dir string) {
	if dir == "" || inCache(dir) || slices.Contains(readPackages(stateDir).Folders, dir) {
		return
	}
	if err := onlyMine(dir); errors.Is(err, core.ErrOtherUser) {
		return
	}
	unlock, err := core.Lock(stateDir, packageLock)
	if err != nil {
		return // the next command tries again
	}
	defer unlock()
	st := readPackages(stateDir)
	folders := []string{dir}
	for _, f := range st.Folders {
		if f != dir && len(folders) < maxPackages && len(releasesAt(f)) > 0 {
			folders = append(folders, f)
		}
	}
	st.Folders = folders
	_ = st.save(stateDir)
}

var pythonFolder = regexp.MustCompile(`^python\d+\.\d+t?$`)

// releasesAt returns folder, when it is there, and what took its place when the
// environment moved to another version of Python:
// lib/python3.13/site-packages/… became lib/python3.14/site-packages/….
func releasesAt(folder string) []string {
	parts := strings.Split(folder, string(filepath.Separator))
	for i, p := range parts {
		if pythonFolder.MatchString(p) {
			parts[i] = "python*"
		} else {
			parts[i] = globQuote(p)
		}
	}
	found, _ := filepath.Glob(strings.Join(append(parts, "VERSION"), string(filepath.Separator)))
	for i, p := range found {
		found[i] = filepath.Dir(p)
	}
	return found
}

// localPackage is a package on this computer.
type localPackage struct{ dir, version string }

// newest is the package with the highest version. Development builds and what
// is only half there do not count.
func (st packageState) newest() (best localPackage, ok bool) {
	for _, folder := range st.Folders {
		for _, dir := range releasesAt(folder) {
			data, err := core.ReadFile(filepath.Join(dir, "VERSION"))
			version := strings.TrimSpace(string(data))
			if _, dotted := core.DottedVersion(version); err != nil || !dotted {
				continue
			}
			if !ok || core.NewerRelease(version, best.version) {
				best, ok = localPackage{dir, version}, true
			}
		}
	}
	return best, ok
}

// shareVersion is the version of the program on the exchange, "" for none.
func shareVersion(env *core.Env) string {
	data, _ := core.ReadFile(env.SharePath("bin", "VERSION"))
	return strings.TrimSpace(string(data))
}

// wentBack reports whether the exchange had version, or a later one, before it
// got the one that it has now.
func (st packageState) wentBack(env *core.Env, version string) bool {
	return st.Seen != "" && st.SeenOn == env.ShareRoot && !core.NewerRelease(version, st.Seen)
}

var (
	// errOvertaken: the exchange got this version, or a later one, meanwhile.
	errOvertaken = errors.New("the exchange has this version already")
	// errIncomplete is wrapped by what a running upgrade explains.
	errIncomplete = errors.New("it is not complete")
)

// OfferPackage puts the release of a package on this computer onto the
// exchange, when it is a later one than the exchange has. It returns one line
// for the report of the sync, "" when there was nothing to do; a failure is no
// reason for the sync to fail. A host with "self_update": false offers nothing.
func OfferPackage(env *core.Env) string {
	if os.Getenv(packageDone) != "" {
		return ""
	}
	return offerPackage(env)
}

func offerPackage(env *core.Env) string {
	if env.ShareRoot == "" || !env.Config.UpdatesItself() {
		return ""
	}
	st := readPackages(env.StateDir)
	if len(st.Folders) == 0 {
		return ""
	}
	there := shareVersion(env)
	pkg, ok := st.newest()
	offer := ok && core.NewerRelease(pkg.version, there) && !st.wentBack(env, pkg.version)
	_, dotted := core.DottedVersion(there)
	news := dotted && (st.SeenOn != env.ShareRoot || core.NewerRelease(there, st.Seen))
	staged := filepath.Join(env.StateDir, packageStaged) // there now: its sync was stopped
	if !offer && !news && st.Problem == nil && !core.Exists(staged) {
		return ""
	}
	unlock, err := core.Lock(env.StateDir, packageLock)
	if err != nil {
		return "" // another sync is at it
	}
	defer unlock()
	defer os.RemoveAll(staged)
	st = readPackages(env.StateDir)
	if news {
		st.Seen, st.SeenOn = there, env.ShareRoot
	}
	line := ""
	if offer {
		err = offerRelease(env, pkg, staged)
	}
	switch {
	case errors.Is(err, core.ErrLocked):
		return "" // another host deploys; the next sync looks again
	case !offer || errors.Is(err, errOvertaken):
		st.Problem = nil
	case err != nil:
		p := packageProblem{Version: pkg.version, Text: err.Error(), Syncs: 1}
		if old := st.Problem; old != nil && old.Version == pkg.version {
			p.Syncs, p.Told = old.Syncs+1, old.Told
		}
		st.Problem = &p
		line = "The package of claude-exchange " + pkg.version + " on this computer was not put on the exchange: " + p.Text + ". The next sync tries again."
	default:
		st.Seen, st.SeenOn, st.Problem = pkg.version, env.ShareRoot, nil
		line = "Put claude-exchange " + pkg.version + " on the exchange, from the package on this computer; every host updates itself."
	}
	_ = st.save(env.StateDir)
	return line
}

// offerRelease deploys pkg. It first makes a copy of it in the folder staged: an
// upgrade can replace the package at any moment.
func offerRelease(env *core.Env, pkg localPackage, staged string) error {
	if err := os.RemoveAll(staged); err != nil {
		return err
	}
	if err := stagePackage(pkg, staged); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			err = fmt.Errorf("%w: %v", errIncomplete, err)
		}
		if errors.Is(err, errIncomplete) {
			err = fmt.Errorf("%w. If no upgrade is running right now, install the package again", err)
		}
		return err
	}
	rel, err := openRelease(staged)
	if err != nil {
		return fmt.Errorf("%w: a program, the skill or VERSION is not in it. If no upgrade is running right now, install the package again", errIncomplete)
	}
	return deployOver(env, rel, io.Discard, func(there string) bool { return core.NewerRelease(rel.version, there) })
}

// stagePackage copies the release in pkg to the folder to. Every file must have
// the checksum in the list of the package, and nobody but this user and the
// administrator may be able to change any of them.
func stagePackage(pkg localPackage, to string) error {
	site := filepath.Dir(filepath.Dir(pkg.dir))
	list := filepath.Join(site, packageName+"-"+pkg.version+".dist-info", "RECORD")
	for _, p := range []string{pkg.dir, list} {
		if err := onlyMine(p); err != nil {
			return err
		}
	}
	data, err := core.ReadFile(list)
	if err != nil {
		return err
	}
	r := csv.NewReader(strings.NewReader(string(data)))
	r.FieldsPerRecord = -1
	rows, err := r.ReadAll()
	if err != nil {
		return fmt.Errorf("%w: %s cannot be read (%v)", errIncomplete, list, err)
	}
	for _, row := range rows {
		name, ok := strings.CutPrefix(strings.ReplaceAll(row[0], `\`, "/"), packageName+"/"+packageRelease+"/")
		if !ok {
			continue
		}
		rel := filepath.FromSlash(name)
		if !filepath.IsLocal(rel) || len(row) < 2 {
			return fmt.Errorf("%w: %s names %q", errIncomplete, list, row[0])
		}
		if err := stageFile(filepath.Join(pkg.dir, rel), filepath.Join(to, rel), row[1]); err != nil {
			return err
		}
	}
	if data, err := core.ReadFile(filepath.Join(to, "VERSION")); err != nil || strings.TrimSpace(string(data)) != pkg.version {
		return fmt.Errorf("%w: its VERSION is not %s", errIncomplete, pkg.version)
	}
	return nil
}

func stageFile(src, dst, sum string) error {
	if err := onlyMine(src); err != nil {
		return err
	}
	in, err := core.OpenShared(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	perm := fs.FileMode(0o600)
	if slices.Contains(releasePrograms, filepath.Base(dst)) {
		perm = 0o700
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	hash := sha256.New()
	_, err = io.Copy(io.MultiWriter(out, hash), in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if sum != "sha256="+base64.RawURLEncoding.EncodeToString(hash.Sum(nil)) {
		return fmt.Errorf("%w: %s is not the file of this version", errIncomplete, src)
	}
	return nil
}

// PackageStatus describes the package on this computer with its version, "" when
// there is none. fine is false when the user has to do something.
func PackageStatus(env *core.Env) (text string, fine bool) {
	st := readPackages(env.StateDir)
	pkg, ok := st.newest()
	if !ok {
		return "", true
	}
	text = fmt.Sprintf("claude-exchange %s in %s", pkg.version, filepath.Dir(pkg.dir))
	there := shareVersion(env)
	switch {
	case env.ShareRoot == "" || there == "":
	case core.NewerRelease(there, pkg.version):
		text += "; the exchange has a later version, which this host uses"
	case !core.NewerRelease(pkg.version, there):
	case !env.Config.UpdatesItself():
		text += "; the exchange has " + there + ". self_update is off, so no sync puts the package there; claude-exchange deploy does"
	case st.wentBack(env, pkg.version):
		text += "; the exchange went back to " + there + ", so no sync puts the package there again; claude-exchange deploy does"
	case st.Problem != nil && st.Problem.Version == pkg.version:
		return text + "; it was not put on the exchange: " + st.Problem.Text + ". The next sync tries again", false
	default:
		text += "; the next sync puts it on the exchange"
	}
	return text, true
}

// packageNews tells a session start once about a package that more than one
// sync could not put on the exchange. After one an upgrade may just be running.
func packageNews(env *core.Env, source string) string {
	if source != "startup" && source != "resume" {
		return ""
	}
	st := readPackages(env.StateDir)
	p := st.Problem
	if p == nil || p.Told || p.Syncs < 2 {
		return ""
	}
	p.Told = true
	if st.save(env.StateDir) != nil {
		return "" // it would be said at every start
	}
	return core.Truncate(oneLine(fmt.Sprintf("[claude-exchange] The package of claude-exchange %s on this computer could not be put on the exchange, so the hosts do not get this version; tell the user once. %s.",
		p.Version, p.Text)), 1000)
}

// setupCommands need the release files beside the program, so the program of the
// package runs them itself.
var setupCommands = []string{"init", "install", "deploy", "uninstall"}

// handOverPackage runs the installed program in place of the one of a package:
// the exchange keeps the installed one up to date, on every host alike. Before
// that it remembers the package, and at a sync puts a later release on the
// exchange itself, because the installed program can be from before 1.4.5 and
// know nothing about packages.
func handOverPackage(exe string, args []string) (code int, done bool) {
	dir := packageOf(exe)
	env, err := core.Paths()
	if dir == "" || err != nil || !isFile(env.LocalBin) {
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
	if cmd == "sync" && !slices.ContainsFunc(args, func(a string) bool { return a == "--wait" || a == "--help" || a == "-h" }) {
		if env, err := core.Load(); err == nil {
			line := offerPackage(env)
			_ = os.Setenv(packageDone, "1")
			if line != "" && !slices.Contains(args, "--quiet") {
				fmt.Println(line)
			}
		}
	}
	return runInstead(env.LocalBin, args)
}
