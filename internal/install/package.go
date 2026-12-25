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

// shareVersion is the version of the program on the exchange, "" for none.
func shareVersion(env *core.Env) string {
	data, _ := core.ReadFile(env.SharePath("bin", "VERSION"))
	return strings.TrimSpace(string(data))
}

// wentBack reports whether the exchange had version, or a later one, before it
// got the one that it has now. Then the user went back on purpose.
func wentBack(env *core.Env, version string) bool {
	highest := highestVersion(env)
	return core.NewerRelease(highest, shareVersion(env)) && !core.NewerRelease(version, highest)
}

var (
	// errOvertaken: the exchange got this version, or a later one, meanwhile.
	errOvertaken = errors.New("the exchange has this version already")
	// errIncomplete is wrapped by what a running upgrade explains.
	errIncomplete = errors.New("it is not complete")
)

// Offer is what a look at the packages did for the exchange.
type Offer struct {
	version string // the release that this is about, "" when there was nothing to do
	busy    string // who else is at it, so that it waits
	problem string // why it could not be put on the exchange
}

// done reports whether the exchange on this side has the release of the package
// now, and had an earlier one before.
func (o Offer) done() bool { return o.version != "" && o.busy == "" && o.problem == "" }

// Line is what the report of the sync says, "" when there is nothing to say.
// server is the version on the server of the exchange after the sync, "" when
// there is no server or it did not answer.
func (o Offer) Line(env *core.Env, server string) string {
	switch {
	case o.version == "" || o.busy != "":
		return ""
	case o.problem != "":
		return "The package of claude-exchange " + o.version + " on this computer was not put on the exchange: " + o.problem + ". The next sync tries again."
	case core.NewerRelease(shareVersion(env), o.version), core.NewerRelease(server, o.version):
		return "" // the server had a later one, which every host takes
	case server != o.version && (env.HasRemote() || env.RemoteErr != nil):
		return "Put claude-exchange " + o.version + " from the package on this computer into the exchange here; the server gets it when a sync reaches it."
	}
	return "Put claude-exchange " + o.version + " on the exchange, from the package on this computer; every host updates itself."
}

// OfferPackage puts the release of a package on this computer onto the
// exchange, when it is a later one than the exchange has. A failure is no
// reason for the sync to fail. A host with "self_update": false offers nothing.
func OfferPackage(env *core.Env) Offer {
	if os.Getenv(packageDone) != "" {
		return Offer{}
	}
	return offerPackage(env, true)
}

// offerPackage is OfferPackage. Only a sync counts a failure: a session start
// tells the user when more than one failed.
func offerPackage(env *core.Env, sync bool) Offer {
	if env.ShareRoot == "" || !env.Config.UpdatesItself() {
		return Offer{}
	}
	all, unnoted := packages(env)
	for _, dir := range unnoted {
		rememberPackage(env.StateDir, dir)
	}
	st := readPackages(env.StateDir)
	var pkg localPackage
	if len(all) > 0 {
		pkg = all[0]
	}
	offer := len(all) > 0 && core.NewerRelease(pkg.version, shareVersion(env)) && !wentBack(env, pkg.version)
	staged := filepath.Join(env.StateDir, packageStaged) // there now: its sync was stopped
	if !offer && st.Problem == nil && !core.Exists(staged) {
		return Offer{}
	}
	unlock, err := core.Lock(env.StateDir, packageLock)
	switch {
	case !offer && err != nil:
		return Offer{}
	case errors.Is(err, core.ErrLocked):
		return Offer{version: pkg.version, busy: "Another command is putting claude-exchange " + pkg.version + " in place right now"}
	case err != nil:
		return Offer{version: pkg.version, problem: err.Error()} // PackageStatus finds it too
	}
	defer unlock()
	defer os.RemoveAll(staged)
	st = readPackages(env.StateDir)
	res := Offer{}
	if offer {
		res.version = pkg.version
		err = offerRelease(env, pkg, staged)
	}
	switch {
	case errors.Is(err, core.ErrLocked):
		res.busy = "Another host is putting a version of claude-exchange on the exchange right now"
		return res
	case errors.Is(err, errOvertaken):
		st.Problem, res = nil, Offer{}
	case err != nil:
		p := packageProblem{Version: pkg.version, Text: err.Error()}
		if old := st.Problem; old != nil && old.Version == pkg.version {
			p.Syncs, p.Told = old.Syncs, old.Told
		}
		if sync {
			p.Syncs++
		}
		st.Problem = &p
		res.problem = p.Text
	default:
		st.Problem = nil
	}
	_ = st.save(env.StateDir)
	return res
}

// offerRelease deploys pkg. It first makes a copy of it in the folder staged: an
// upgrade can replace the package at any moment.
func offerRelease(env *core.Env, pkg localPackage, staged string) error {
	if err := os.RemoveAll(staged); err != nil {
		return err
	}
	if err := checkPackage(pkg, staged); err != nil {
		return err
	}
	rel, err := openRelease(staged)
	if err != nil {
		return err
	}
	return deployOver(env, rel, io.Discard, func(there string) bool {
		return core.NewerRelease(rel.version, there) && !wentBack(env, rel.version)
	})
}

// checkPackage returns why the release in pkg cannot be put on the exchange, nil
// when it can. With a folder to, it also makes a copy of it there.
func checkPackage(pkg localPackage, to string) error {
	err := stagePackage(pkg, to)
	if errors.Is(err, fs.ErrNotExist) {
		err = fmt.Errorf("%w: %v", errIncomplete, err)
	}
	if errors.Is(err, errIncomplete) {
		again := "install the package again"
		if how := installCommand(pkg.dir); how != "" {
			again = "run " + how
		}
		err = fmt.Errorf("%w. If no upgrade is running right now, %s", err, again)
	}
	return err
}

// stagePackage copies the release in pkg to the folder to, "" for none. Every file must have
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
	missing := releaseFiles()
	for _, row := range rows {
		name, ok := strings.CutPrefix(strings.ReplaceAll(row[0], `\`, "/"), packageName+"/"+packageRelease+"/")
		if !ok {
			continue
		}
		rel := filepath.FromSlash(name)
		if !filepath.IsLocal(rel) || len(row) < 2 {
			return fmt.Errorf("%w: %s names %q", errIncomplete, list, row[0])
		}
		dst := ""
		if to != "" {
			dst = filepath.Join(to, rel)
		}
		if err := stageFile(filepath.Join(pkg.dir, rel), dst, row[1]); err != nil {
			return err
		}
		missing = slices.DeleteFunc(missing, func(m string) bool { return m == name })
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: %s does not name %s", errIncomplete, list, missing[0])
	}
	// The file has the checksum of the list, so it is the same in the copy.
	if data, err := core.ReadFile(filepath.Join(pkg.dir, "VERSION")); err != nil || strings.TrimSpace(string(data)) != pkg.version {
		return fmt.Errorf("%w: its VERSION is not %s", errIncomplete, pkg.version)
	}
	return nil
}

// stageFile checks the file src and copies it to dst, unless that is "".
func stageFile(src, dst, sum string) error {
	if err := onlyMine(src); err != nil {
		return err
	}
	in, err := core.OpenShared(src)
	if err != nil {
		return err
	}
	defer in.Close()
	hash := sha256.New()
	if dst == "" {
		_, err = io.Copy(hash, in)
	} else {
		err = copyHashed(dst, in, hash)
	}
	if err != nil {
		return err
	}
	if sum != "sha256="+base64.RawURLEncoding.EncodeToString(hash.Sum(nil)) {
		return fmt.Errorf("%w: %s is not the file of this version", errIncomplete, src)
	}
	return nil
}

func copyHashed(dst string, in io.Reader, hash io.Writer) error {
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
	_, err = io.Copy(io.MultiWriter(out, hash), in)
	return errors.Join(err, out.Close())
}

// PackageStatus describes the package on this computer with its version, "" when
// there is none. fine is false when the user has to do something.
func PackageStatus(env *core.Env) (text string, fine bool) {
	all, _ := packages(env)
	if len(all) == 0 {
		return "", true
	}
	pkg, st := all[0], readPackages(env.StateDir)
	text = pkg.String()
	there := shareVersion(env)
	switch {
	case env.ShareRoot == "" || there == "":
	case core.NewerRelease(there, pkg.version):
		text += "; the exchange has a later version, which this host uses"
	case !core.NewerRelease(pkg.version, there):
	case !env.Config.UpdatesItself():
		text += "; the exchange has " + there + "; no sync puts the package there, because " + UpdatesOff(env) + "; claude-exchange deploy puts it there once"
	case wentBack(env, pkg.version):
		text += "; the exchange went back to " + there + ", so no sync puts the package there again; claude-exchange deploy does"
	case st.Problem != nil && st.Problem.Version == pkg.version:
		return text + "; it was not put on the exchange: " + st.Problem.Text + ". The next sync tries again", false
	default:
		// A sync that could not write to the state dir left no note.
		if err := offerFails(env, pkg); err != nil {
			return text + "; it cannot be put on the exchange: " + err.Error(), false
		}
		text += "; the next sync puts it on the exchange"
	}
	return text, true
}

// offerFails looks for what would stop the next sync from putting pkg on the
// exchange.
func offerFails(env *core.Env, pkg localPackage) error {
	unlock, err := core.Lock(env.StateDir, packageLock)
	if errors.Is(err, core.ErrLocked) {
		return nil // one is at it
	}
	if err != nil {
		return err
	}
	unlock()
	return checkPackage(pkg, "")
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
	return core.Truncate(oneLine(fmt.Sprintf("[claude-exchange] The package of claude-exchange %s on this computer could not be put on the exchange, so the hosts do not get this version; tell the user once: %s.",
		p.Version, p.Text)), 1000)
}
