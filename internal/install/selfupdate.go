package install

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/ours"
)

// The names of the program and of its windowless twin for Windows.
const (
	programName  = "claude-exchange"
	programNameW = "claude-exchangew"
)

// shareBinary is <exchange>/bin/<prefix>-<goos>-<goarch>[.exe]; prefix is
// programName or programNameW.
func shareBinary(shareRoot, prefix, goos, goarch string) string {
	name := prefix + "-" + goos + "-" + goarch
	if goos == "windows" {
		name += ".exe"
	}
	return filepath.Join(shareRoot, "bin", name)
}

// HasProgram reports whether the exchange holds a program for this platform.
func HasProgram(env *core.Env) bool {
	return core.Exists(shareBinary(env.ShareRoot, programName, runtime.GOOS, runtime.GOARCH))
}

// hasFormerNames reports whether version has the names from before 1.4.0. A
// version that is no dotted number is a development build of a later one.
func hasFormerNames(version string) bool { return core.VersionBefore(version, core.PresentNames) }

// ShareHasFormerNames reports whether the exchange went back to a version from
// before 1.4.0. Its programs have other names, so this host does not take it.
func ShareHasFormerNames(env *core.Env) bool {
	data, err := core.ReadFile(env.SharePath("bin", "VERSION"))
	return err == nil && hasFormerNames(strings.TrimSpace(string(data)))
}

// Updated says what a self-update brought from the share.
type Updated struct {
	Binary bool // the local binary was replaced
	Skill  bool // the installed skill was refreshed
}

// SelfUpdate keeps the local install in step with the share. It replaces
// the local binary with the share's when <exchange>/bin/VERSION differs from
// the running version and the share holds a binary for this OS. Then it
// refreshes the installed skill whenever that differs from the share's,
// also when the binary was already current, but only when the share says
// its skill belongs to that version (<share>/skill/VERSION). It does nothing when running
// from the share, when claude-exchange is not installed locally, when the share is
// unavailable or when the config has "self_update": false.
func SelfUpdate(env *core.Env) (Updated, error) {
	exe, err := os.Executable()
	if err != nil {
		return Updated{}, fmt.Errorf("cannot find the running program: %w", err)
	}
	return selfUpdate(env, exe, runtime.GOOS, runtime.GOARCH)
}

func selfUpdate(env *core.Env, exe, goos, goarch string) (Updated, error) {
	return updateInstalled(env, exe, core.Version, goos, goarch)
}

// updateInstalled is selfUpdate for the program exe, which has the version
// running.
func updateInstalled(env *core.Env, exe, running, goos, goarch string) (Updated, error) {
	var up Updated
	if env.ShareRoot == "" || !env.Config.UpdatesItself() {
		return up, nil
	}
	data, err := core.ReadFile(env.SharePath("bin", "VERSION"))
	if err != nil {
		return up, nil
	}
	version := strings.TrimSpace(string(data))
	if version == "" {
		return up, nil
	}
	if runningFrom(env.ShareRoot, exe) {
		return up, nil
	}
	bin, binW, name, nameW := env.LocalBin, env.LocalBinW, programName, programNameW
	former := !core.Exists(bin) && env.Successor(exe) != ""
	if former { // Migrate has not moved this host to the present names yet
		bin = env.FormerBins[0]
		if len(env.FormerBins) > 1 {
			binW = env.FormerBins[1]
		}
	}
	if !core.Exists(bin) {
		return up, nil
	}
	if hasFormerNames(version) {
		if !former {
			return up, nil // doctor says how to go back
		}
		name, nameW = "cx", "cxw"
	}
	if version != running {
		src := shareBinary(env.ShareRoot, name, goos, goarch)
		if !core.Exists(src) {
			// No binary of that version for this OS: its skill is not for
			// the program installed here either.
			return up, nil
		}
		// "Not replaced" without an error means the local binary already
		// is a copy of the share's: an earlier run updated it and this
		// process is still the old program.
		up.Binary, err = replaceBinary(src, bin, goos)
		if err != nil {
			return up, fmt.Errorf("cannot update claude-exchange to version %s: %w", version, err)
		}
		if goos == "windows" && binW != "" {
			if srcW := shareBinary(env.ShareRoot, nameW, goos, goarch); core.Exists(srcW) {
				if _, err := replaceBinary(srcW, binW, goos); err != nil {
					return up, fmt.Errorf("cannot update claude-exchangew to version %s: %w", version, err)
				}
			}
		}
	}
	if former {
		return up, nil // the skill is one of the things that Migrate moves
	}
	// The installed program now has the share's version. The share's skill
	// belongs to it when skill/VERSION says the same: a deploy that stopped
	// between the skill and bin/VERSION, or is at that point right now, must
	// not give this host the new skill with the old program.
	up.Skill, err = refreshSkill(env, version)
	if err != nil {
		if up.Binary {
			return up, fmt.Errorf("claude-exchange was updated to %s but the skill was not: %w", version, err)
		}
		return up, fmt.Errorf("the skill could not be refreshed from the exchange: %w", err)
	}
	return up, nil
}

// refreshSkill makes the installed skill a copy of the share's when the two
// differ and the share's skill is the one of version (the content of
// <share>/skill/VERSION), and reports whether it changed anything. The
// check reads without writing, so a skill that is up to date costs no
// write.
func refreshSkill(env *core.Env, version string) (bool, error) {
	src := env.SharePath("skill", "claude-exchange")
	if !core.Exists(filepath.Join(src, "SKILL.md")) {
		return false, nil
	}
	if data, err := core.ReadFile(env.SharePath("skill", "VERSION")); err != nil || strings.TrimSpace(string(data)) != version {
		return false, nil
	}
	dst := skillDir(env)
	if skillState(dst) == foreign {
		return false, nil // doctor names it
	}
	if n, err := syncDir(src, dst, true); err != nil || n == 0 {
		return false, err
	}
	if _, err := syncDir(src, dst, false); err != nil {
		return false, err
	}
	return true, nil
}

func skillDir(env *core.Env) string {
	return filepath.Join(env.ClaudeDir, "skills", ours.Name)
}

func formerSkillDir(env *core.Env) string {
	return filepath.Join(env.ClaudeDir, "skills", ours.FormerName)
}

// runningFrom reports whether exe lies inside the share root, with symlinks
// resolved on both sides.
func runningFrom(shareRoot, exe string) bool {
	resolve := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return p
	}
	return core.InsideDir(resolve(shareRoot), resolve(exe)) || core.InsideDir(shareRoot, exe)
}

// sameFile reports whether dst already is a copy of src: the very same file,
// or same modification time (CopyFile keeps it) and content. The time alone
// says too little: every file of a release has the time of its commit.
func sameFile(src, dst string) bool {
	s, err1 := os.Stat(src)
	d, err2 := os.Stat(dst)
	if err1 != nil || err2 != nil {
		return false
	}
	return os.SameFile(s, d) || (s.ModTime().Equal(d.ModTime()) && sameContent(src, dst))
}

// replaceBinary copies src over dst unless dst already is a copy. On Windows
// a running program cannot be overwritten but can be renamed, so dst is
// first moved to dst.old; stale .old files are removed best effort.
func replaceBinary(src, dst, goos string) (bool, error) {
	if sameFile(src, dst) {
		return false, nil
	}
	if goos == "windows" {
		old := dst + ".old"
		removeOldCopies(dst)
		if core.Exists(dst) {
			if core.Exists(old) {
				// The old copy is still running; keep a second one aside.
				old = fmt.Sprintf("%s.%d.old", dst, os.Getpid())
			}
			if err := os.Rename(dst, old); err != nil {
				return false, fmt.Errorf("cannot move the old %s aside: %w", dst, err)
			}
			if err := core.CopyFile(src, dst); err != nil {
				_ = os.Rename(old, dst)
				return false, err
			}
			_ = os.Remove(old) // works when the old one is not running
			return true, nil
		}
	}
	if err := core.CopyFile(src, dst); err != nil {
		return false, err
	}
	if goos != "windows" {
		if err := os.Chmod(dst, 0o755); err != nil {
			return true, fmt.Errorf("cannot make %s executable: %w", dst, err)
		}
	}
	return true, nil
}

// removeOldCopies deletes, best effort, the <bin>.old and <bin>.<pid>.old
// files earlier updates left on Windows (a running program can be renamed
// but not deleted). It returns the ones still in use.
func removeOldCopies(bin string) (left []string) {
	olds, _ := filepath.Glob(globQuote(bin) + ".*old")
	for _, p := range olds {
		if !strings.HasSuffix(p, ".old") {
			continue
		}
		if err := os.Remove(p); err != nil && core.Exists(p) {
			left = append(left, p)
		}
	}
	return left
}

// globQuote escapes the glob metacharacters of a literal path.
func globQuote(p string) string {
	return strings.NewReplacer("[", "[[]", "*", "[*]", "?", "[?]").Replace(p)
}

// syncDir is syncFS for a folder on disk.
func syncDir(src, dst string, dryRun bool) (int, error) {
	return syncFS(os.DirFS(src), src, dst, dryRun)
}

// syncFS makes dst an exact copy of the regular files in src: new or changed
// files are written, files and folders that src does not have are removed.
// It returns the number of files written or removed. from names src in
// errors.
func syncFS(src fs.FS, from, dst string, dryRun bool) (int, error) {
	want := map[string]bool{}
	changes := 0
	err := fs.WalkDir(src, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := filepath.FromSlash(path)
		if d.IsDir() || !d.Type().IsRegular() {
			if d.IsDir() {
				want[rel] = true
			}
			return nil
		}
		want[rel] = true
		data, err := fs.ReadFile(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if st, err := os.Lstat(target); err == nil && st.Mode().IsRegular() && st.Size() == int64(len(data)) {
			if old, err := core.ReadFile(target); err == nil && bytes.Equal(old, data) {
				return nil
			}
		}
		changes++
		if dryRun {
			return nil
		}
		perm := fs.FileMode(0o644)
		if info, err := d.Info(); err == nil {
			perm |= info.Mode().Perm() & 0o111
		}
		return core.AtomicWrite(target, data, perm)
	})
	if err != nil {
		return changes, fmt.Errorf("cannot copy the skill from %s: %w", from, err)
	}
	var extra []string
	_ = filepath.WalkDir(dst, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dst, path)
		if rel != "." && !want[rel] {
			extra = append(extra, path)
			if d.IsDir() {
				return filepath.SkipDir
			}
		}
		return nil
	})
	for _, p := range extra {
		changes++
		if dryRun {
			continue
		}
		if err := os.RemoveAll(p); err != nil {
			return changes, fmt.Errorf("cannot remove %s: %w", p, err)
		}
	}
	return changes, nil
}

func sameContent(a, b string) bool {
	sa, err1 := os.Stat(a)
	sb, err2 := os.Stat(b)
	if err1 != nil || err2 != nil || sa.Size() != sb.Size() || !sb.Mode().IsRegular() {
		return false
	}
	da, err1 := core.ReadFile(a)
	db, err2 := core.ReadFile(b)
	return err1 == nil && err2 == nil && bytes.Equal(da, db)
}

// removeIfEmpty removes dir when it holds nothing.
func removeIfEmpty(dir string) {
	if entries, err := os.ReadDir(dir); err == nil && len(entries) == 0 {
		_ = os.Remove(dir)
	}
}

// UpdatesOff says that this host does not update itself, and where to switch
// that on again.
func UpdatesOff(env *core.Env) string {
	return "self_update is off; to switch updates on, set it to true in " + env.ConfigPath()
}
