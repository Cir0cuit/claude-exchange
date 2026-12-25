package install

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// newPackage installs a made-up package in the environment venv, as uv and pip
// do, and returns its release folder.
func newPackage(t *testing.T, venv, python, version string) string {
	t.Helper()
	site := filepath.Join(venv, "lib", python, "site-packages")
	if olds, _ := filepath.Glob(filepath.Join(site, packageName+"*")); len(olds) > 0 {
		for _, p := range olds {
			must(t, os.RemoveAll(p))
		}
	}
	dir := filepath.Join(site, packageName, packageRelease)
	must(t, os.CopyFS(dir, os.DirFS(newRelease(t, version))))
	writeFile(t, filepath.Join(venv, "pyvenv.cfg"), "version = 3.13\n")
	writeFile(t, filepath.Join(venv, "CACHEDIR.TAG"), "Signature: 8a477f597d28d172789f06886806bc55\n")
	list := "../../../bin/claude-exchange,sha256=x,1\n"
	must(t, fs.WalkDir(os.DirFS(dir), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		sum := sha256.Sum256([]byte(readFile(t, filepath.Join(dir, filepath.FromSlash(p)))))
		list += fmt.Sprintf("%s/%s/%s,sha256=%s,1\n", packageName, packageRelease, p, base64.RawURLEncoding.EncodeToString(sum[:]))
		return nil
	}))
	writeFile(t, recordOf(dir, version), list+packageName+"-"+version+".dist-info/RECORD,,\n")
	return dir
}

func recordOf(dir, version string) string {
	return filepath.Join(filepath.Dir(filepath.Dir(dir)), packageName+"-"+version+".dist-info", "RECORD")
}

// packageHost is a host whose exchange has the version there and that knows the
// package in the returned environment.
func packageHost(t *testing.T, there, version string) (env *core.Env, venv, dir string) {
	t.Helper()
	te := newTestEnv(t)
	writeFile(t, filepath.Join(te.share, "bin", "VERSION"), there+"\n")
	env = te.load(t)
	if err := core.OnlyMine(te.home); err != nil && runtime.GOOS == "windows" {
		// The folders above the ones of a test are not always closed there.
		t.Log(err)
		onlyMine = func(string) error { return nil }
		t.Cleanup(func() { onlyMine = core.OnlyMine })
	}
	venv = filepath.Join(te.home, ".local", "share", "uv", "tools", "claude-exchange")
	dir = newPackage(t, venv, "python3.13", version)
	rememberPackage(env.StateDir, dir)
	if got := readPackages(env.StateDir).Folders; len(got) != 1 || got[0] != dir {
		t.Fatalf("remembered %q", got)
	}
	return env, venv, dir
}

// offer is what a sync without a server says about the packages.
func offer(env *core.Env) string { return OfferPackage(env).Line(env, "") }

func TestOfferPackage(t *testing.T) {
	env, venv, _ := packageHost(t, "3.0.0", "3.0.0")
	half := env.SharePath("bin", "."+releasePrograms[0]+".123.tmp")
	writeFile(t, half, "3.")
	if line := offer(env); line != "" || shareVersion(env) != "3.0.0" {
		t.Fatalf("the same version: %q", line)
	}
	newPackage(t, venv, "python3.13", "3.1.0")
	if text, _ := PackageStatus(env); !strings.Contains(text, "claude-exchange 3.1.0 in ") || !strings.Contains(text, "the next sync puts it on the exchange") {
		t.Errorf("status: %s", text)
	}
	if line := offer(env); !strings.Contains(line, "Put claude-exchange 3.1.0 on the exchange") {
		t.Fatalf("after the upgrade: %q", line)
	}
	for _, name := range releasePrograms {
		if got := readFile(t, env.SharePath("bin", name)); got != "3.1.0 "+name {
			t.Errorf("%s holds %q", name, got)
		}
	}
	if shareVersion(env) != "3.1.0" || readFile(t, env.SharePath("skill", "VERSION")) != "3.1.0\n" ||
		readFile(t, env.SharePath("skill", "claude-exchange", "SKILL.md")) != skillText("3.1.0") {
		t.Error("the exchange has not all of the release")
	}
	if fileExists(half) {
		t.Error("half a file of a deploy that was stopped stays")
	}
	before, err := os.Stat(filepath.Join(env.StateDir, packageFile))
	must(t, err)
	if line := offer(env); line != "" {
		t.Errorf("the second time: %q", line)
	}
	if after, _ := os.Stat(filepath.Join(env.StateDir, packageFile)); !os.SameFile(before, after) {
		t.Error("a sync without news writes")
	}
	if fileExists(filepath.Join(env.StateDir, packageStaged)) || fileExists(env.SharePath(core.LocksDir, deployLock)) || core.LockHeld(env.StateDir, packageLock) {
		t.Error("something is left behind")
	}

	// The environment moved to another version of Python.
	must(t, os.RemoveAll(filepath.Join(venv, "lib")))
	newPackage(t, venv, "python3.14", "3.2.0")
	if line := offer(env); !strings.Contains(line, "3.2.0") || shareVersion(env) != "3.2.0" {
		t.Errorf("with another Python: %q", line)
	}
	// The package was removed.
	must(t, os.RemoveAll(venv))
	if text, _ := PackageStatus(env); offer(env) != "" || text != "" {
		t.Errorf("a removed package: %q", text)
	}
}

func TestOfferPackageOnlyForLaterReleases(t *testing.T) {
	for _, tt := range []struct{ there, version, status string }{
		{"3.0.0", "2.9.9", "the exchange has a later version"},
		{"3.0.0", "3.0", ""},
		{"3.0.0", "3.0.1-dev.202612251900", ""},
		{"3.0.1-dev.202612251900", "3.0.0", ""},
		{"v2", "3.0.0", ""},
		{"", "3.0.0", ""},
	} {
		env, _, _ := packageHost(t, tt.there, tt.version)
		text, _ := PackageStatus(env)
		if line := offer(env); line != "" || shareVersion(env) != tt.there || !strings.Contains(text, tt.status) || strings.Contains(text, "next sync") {
			t.Errorf("%s over %s: %q, status %q", tt.version, tt.there, line, text)
		}
	}
	env, _, _ := packageHost(t, "3.0.1-dev.202612251900", "3.0.1")
	if offer(env); shareVersion(env) != "3.0.1" {
		t.Error("the release does not follow its development build")
	}

	env, _, _ = packageHost(t, "3.0.0", "3.1.0")
	no := false
	env.Config.SelfUpdate = &no
	if line := offer(env); line != "" || shareVersion(env) != "3.0.0" {
		t.Errorf("with self_update off: %q", line)
	}
	if text, fine := PackageStatus(env); !fine || !strings.Contains(text, "self_update is off") {
		t.Errorf("status with self_update off: %s", text)
	}
}

// What an upgrade that is running leaves for a moment does not go out, and
// neither does a damaged package.
func TestOfferPackageThatIsNotComplete(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, dir string){
		"a program is missing": func(t *testing.T, dir string) { must(t, os.Remove(filepath.Join(dir, releasePrograms[1]))) },
		"a program is half there": func(t *testing.T, dir string) {
			must(t, os.WriteFile(filepath.Join(dir, releasePrograms[2]), []byte("3.1"), 0o644))
		},
		"a program of another version": func(t *testing.T, dir string) {
			writeFile(t, filepath.Join(dir, releasePrograms[0]), "3.0.0 "+releasePrograms[0])
		},
		"no list":      func(t *testing.T, dir string) { must(t, os.Remove(recordOf(dir, "3.1.0"))) },
		"a short list": func(t *testing.T, dir string) { writeFile(t, recordOf(dir, "3.1.0"), "") },
		"another VERSION": func(t *testing.T, dir string) {
			must(t, os.Rename(filepath.Dir(recordOf(dir, "3.1.0")), filepath.Dir(recordOf(dir, "3.2.0"))))
			writeFile(t, filepath.Join(dir, "VERSION"), "3.2.0\n")
		},
	} {
		t.Run(name, func(t *testing.T) {
			env, venv, dir := packageHost(t, "3.0.0", "3.1.0")
			spoil(t, dir)
			if line := offer(env); !strings.Contains(line, "it is not complete") || shareVersion(env) != "3.0.0" ||
				readFile(t, env.SharePath("bin", "claude-exchange-linux-amd64")) != "binary v2" {
				t.Errorf("%q", line)
			}
			// One sync may have met a running upgrade; after two the next
			// session start says it, once.
			if news := packageNews(env, "startup"); news != "" {
				t.Errorf("after one sync: %s", news)
			}
			offer(env)
			if news := packageNews(env, "compact"); news != "" {
				t.Errorf("in a session that goes on: %s", news)
			}
			if news := packageNews(env, "startup"); !strings.Contains(news, "could not be put on the exchange") {
				t.Errorf("after two syncs: %q", news)
			}
			offer(env)
			if news := packageNews(env, "startup"); news != "" {
				t.Errorf("said again: %s", news)
			}
			if text, fine := PackageStatus(env); fine || !strings.Contains(text, "it is not complete") {
				t.Errorf("status: %s", text)
			}
			newPackage(t, venv, "python3.13", "3.2.0")
			if offer(env); shareVersion(env) != "3.2.0" || readPackages(env.StateDir).Problem != nil {
				t.Error("a complete package does not settle it")
			}
		})
	}
}

func TestOfferPackageThatOthersCanChange(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("see TestSDDLOnlyMine")
	}
	for _, open := range []string{".", "..", releasePrograms[0], "skill/claude-exchange", "../../claude_exchange-3.1.0.dist-info/RECORD", "../../../../.."} {
		env, venv, dir := packageHost(t, "3.0.0", "3.1.0")
		// Nobody else gets into the folder of a test, so it is opened too.
		for p := venv; p != filepath.Dir(os.TempDir()) && p != os.TempDir(); p = filepath.Dir(p) {
			must(t, os.Chmod(p, 0o755))
		}
		p := filepath.Join(dir, open)
		must(t, os.Chmod(p, 0o777))
		if line := offer(env); !strings.Contains(line, "other users can write to "+p) || shareVersion(env) != "3.0.0" {
			t.Errorf("%s: %q", open, line)
		}
		must(t, os.Chmod(p, 0o755))
		if offer(env); shareVersion(env) != "3.1.0" {
			t.Errorf("%s: closed again, it still does not go out", open)
		}
	}
}

// Going back to an earlier release is what the user wants, although a package
// has the later one.
func TestOfferPackageAfterGoingBack(t *testing.T) {
	env, venv, _ := packageHost(t, "3.0.0", "3.1.0")
	offer(env)
	must(t, Deploy(env, newRelease(t, "3.0.0"), &bytes.Buffer{}))
	if line := offer(env); line != "" || shareVersion(env) != "3.0.0" {
		t.Errorf("the package came back: %q", line)
	}
	if text, _ := PackageStatus(env); !strings.Contains(text, "the exchange went back to 3.0.0") {
		t.Errorf("status: %s", text)
	}
	newPackage(t, venv, "python3.13", "3.1.1")
	if offer(env); shareVersion(env) != "3.1.1" {
		t.Error("the next release does not go out")
	}
	// A host that was off meanwhile and never saw 3.1.1 does not undo it either.
	// The exchange can have got 3.1.1 from a version that kept no such note.
	must(t, os.Remove(env.SharePath(highestFile)))
	must(t, Deploy(env, newRelease(t, "3.0.0"), &bytes.Buffer{}))
	two := *env
	two.Home, two.StateDir = t.TempDir(), filepath.Join(t.TempDir(), "state")
	rememberPackage(two.StateDir, newPackage(t, filepath.Join(t.TempDir(), "venv"), "python3.13", "3.1.1"))
	if line := offer(&two); line != "" || shareVersion(env) != "3.0.0" {
		t.Errorf("another host brings the package back: %q", line)
	}
	// Another exchange has its own history.
	other := filepath.Join(t.TempDir(), "other")
	writeFile(t, filepath.Join(other, "bin", "VERSION"), "3.0.0\n")
	env.ShareRoot = other
	if offer(env); shareVersion(env) != "3.1.1" {
		t.Error("another exchange does not get the package")
	}
}

// Of two hosts with packages the later release stays, whoever syncs last.
func TestOfferPackageFromTwoHosts(t *testing.T) {
	env, _, _ := packageHost(t, "3.0.0", "3.1.0")
	two := *env
	two.Home, two.StateDir = t.TempDir(), filepath.Join(t.TempDir(), "state")
	rememberPackage(two.StateDir, newPackage(t, filepath.Join(t.TempDir(), "venv"), "python3.12", "3.2.0"))
	for range 2 {
		offer(&two)
		if line := offer(env); line != "" || shareVersion(env) != "3.2.0" {
			t.Fatalf("%q, the exchange has %s", line, shareVersion(env))
		}
	}
	// One host has both.
	rememberPackage(env.StateDir, readPackages(two.StateDir).Folders[0])
	if all, _ := packages(env); len(all) != 2 || all[0].version != "3.2.0" {
		t.Errorf("the packages are %v", all)
	}
}

func TestOfferPackageWhileAnotherHostDeploys(t *testing.T) {
	env, _, _ := packageHost(t, "3.0.0", "3.1.0")
	if err := deployOver(env, release{newRelease(t, "3.1.0"), "3.1.0"}, &bytes.Buffer{}, func(string) bool { return false }); err != errOvertaken || shareVersion(env) != "3.0.0" {
		t.Errorf("an overtaken deploy: %v", err)
	}
	unlock, err := core.Lock(env.StateDir, packageLock)
	must(t, err)
	if line := offer(env); line != "" || shareVersion(env) != "3.0.0" {
		t.Errorf("two syncs of this host at once: %q", line)
	}
	unlock()
	unlock, err = core.ShareLock(env, deployLock)
	must(t, err)
	defer unlock()
	if line := offer(env); line != "" || shareVersion(env) != "3.0.0" || readPackages(env.StateDir).Problem != nil {
		t.Errorf("while another deploy runs: %q", line)
	}
}

func TestRememberPackage(t *testing.T) {
	te := newTestEnv(t)
	cache := filepath.Join(te.home, ".cache", "uv")
	writeFile(t, filepath.Join(cache, "CACHEDIR.TAG"), "Signature\n")
	run := newPackage(t, filepath.Join(cache, "archive-v0", "abc"), "python3.13", "3.0.0")
	rememberPackage(te.stateDir, run)
	rememberPackage(te.stateDir, "")
	if fileExists(te.stateDir) {
		t.Error("a package in a cache is remembered")
	}
	gone, kept, latest := filepath.Join(t.TempDir(), "gone"), filepath.Join(t.TempDir(), "kept"), filepath.Join(t.TempDir(), "[new] tool")
	for _, venv := range []string{gone, kept, kept} {
		rememberPackage(te.stateDir, newPackage(t, venv, "python3.13", "3.0.0"))
	}
	must(t, os.RemoveAll(gone))
	want := newPackage(t, latest, "python3.13", "3.0.0")
	rememberPackage(te.stateDir, want)
	got := readPackages(te.stateDir).Folders
	if len(got) != 2 || got[0] != want || !strings.HasPrefix(got[1], kept) {
		t.Errorf("remembered %q", got)
	}
	if found := releasesAt(want); len(found) != 1 || found[0] != want {
		t.Errorf("a path with special characters gives %q", found)
	}

	for exe, want := range map[string]string{
		filepath.Join(run, "claude-exchange-linux-amd64"):                          run,
		filepath.Join(filepath.Dir(run), "claude-exchange-linux-amd64"):            "",
		filepath.Join(newRelease(t, "3.0.0"), "claude-exchange-linux-amd64"):       "",
		filepath.Join(te.home, packageName, packageRelease, "claude-exchange.exe"): "",
	} {
		if got := packageOf(exe); got != want {
			t.Errorf("packageOf(%s) = %q", exe, got)
		}
	}
}

// Install remembers the package that it runs from, and says how the command
// gets into a terminal.
func TestInstallFromPackage(t *testing.T) {
	te := newTestEnv(t)
	te.fakeClaude(t)
	cache := filepath.Join(te.home, ".cache", "uv")
	writeFile(t, filepath.Join(cache, "CACHEDIR.TAG"), "Signature\n")
	venv := filepath.Join(te.home, ".local", "share", "uv", "tools", "claude-exchange")
	install := func(dir string, opts Options) string {
		t.Helper()
		opts.run, opts.exe, opts.goos, opts.NoScheduler = newFakeRunner().run, filepath.Join(dir, "claude-exchange-linux-amd64"), "linux", true
		var out bytes.Buffer
		if err := Install(opts, &out); err != nil {
			t.Fatalf("%v\n%s", err, out.String())
		}
		return out.String()
	}
	run := newPackage(t, filepath.Join(cache, "archive-v0", "abc"), "python3.13", "3.0.0")
	if out := install(run, Options{}); !strings.Contains(out, "uv tool install claude-exchange\n") || strings.Contains(out, "updates:") || len(readPackages(te.stateDir).Folders) != 0 {
		t.Errorf("from the cache of uvx:\n%s", out)
	}
	dir := newPackage(t, venv, "python3.13", "3.0.0")
	if out := install(dir, Options{}); !strings.Contains(out, "In a terminal, run it as ") || strings.Contains(out, "uv ") {
		t.Errorf("from a virtual environment:\n%s", out)
	}
	must(t, os.Remove(filepath.Join(te.stateDir, packageFile)))
	writeFile(t, filepath.Join(venv, "uv-receipt.toml"), "[tool]\n")
	if out := install(dir, Options{DryRun: true}); !strings.Contains(out, "updates:") || len(readPackages(te.stateDir).Folders) != 0 {
		t.Errorf("dry run:\n%s", out)
	}
	if out := install(dir, Options{}); !strings.Contains(out, "uv tool update-shell") || len(readPackages(te.stateDir).Folders) != 1 {
		t.Errorf("from a tool of uv:\n%s", out)
	}
	tool := filepath.Join(te.home, ".local", "share", "pipx", "venvs", "claude-exchange")
	pipx := newPackage(t, tool, "python3.13", "3.0.0")
	writeFile(t, filepath.Join(tool, "pipx_metadata.json"), "{}\n")
	if out := install(pipx, Options{}); !strings.Contains(out, "pipx ensurepath") {
		t.Errorf("from pipx:\n%s", out)
	}
	command := filepath.Join(te.pathDir, "claude-exchange")
	if runtime.GOOS == "windows" {
		command += ".exe"
	}
	writeFile(t, command, "#!/bin/sh\n")
	must(t, os.Chmod(command, 0o755))
	if out := install(dir, Options{}); strings.Contains(out, "terminal") {
		t.Errorf("the command is on PATH:\n%s", out)
	}

	var out bytes.Buffer
	must(t, Uninstall(Options{run: newFakeRunner().run, goos: "linux"}, &out))
	if fileExists(filepath.Join(te.stateDir, packageFile)) {
		t.Error("uninstall leaves the note about the package")
	}
}
