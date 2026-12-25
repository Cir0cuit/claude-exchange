//go:build !windows

package install

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// These tests run the real build.sh on a small made-up tree.

// buildTree is a copy of build.sh with just enough around it to build and
// deploy, plus stand-ins for the programs whose calls the tests watch.
type buildTree struct {
	dir   string // the source tree with build.sh
	share string // a share root
	log   string // one line per watched call
	env   []string
}

// stub writes a stand-in program into dir.
func stub(t *testing.T, dir, name, script string) {
	t.Helper()
	path := filepath.Join(dir, name)
	writeFile(t, path, "#!/bin/sh\n"+script)
	must(t, os.Chmod(path, 0o755))
}

func newBuildTree(t *testing.T) *buildTree {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is not installed")
	}
	for _, tool := range []string{"tar", "gzip", "zip", "unzip", "sha256sum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	script, err := os.ReadFile(filepath.Join("..", "..", "build.sh"))
	must(t, err)

	root := t.TempDir()
	bt := &buildTree{
		dir:   filepath.Join(root, "tree"),
		share: filepath.Join(root, "share", "claude-exchange"),
		log:   filepath.Join(root, "calls.log"),
	}
	writeFile(t, filepath.Join(bt.dir, "build.sh"), string(script))
	for path, content := range map[string]string{
		"go.mod":                         "module github.com/Cir0cuit/claude-exchange\n",
		"cmd/claude-exchange/main.go":    "package main\n",
		"internal/core/x.go":             "package core\n",
		"LICENSE":                        "licence\n",
		"README.md":                      "readme\n",
		"docs/INSTALL.md":                "install v2\n",
		"test/e2e.sh":                    "test\n",
		"skill/claude-exchange/SKILL.md": "skill v2\n",
	} {
		writeFile(t, filepath.Join(bt.dir, filepath.FromSlash(path)), content)
	}
	for path, content := range map[string]string{
		".cx-root":                        "1",
		"bin/VERSION":                     "1.1.1\n",
		"bin/claude-exchange-linux-amd64": "binary v1",
		"skill/claude-exchange/SKILL.md":  "skill v1\n",
		"skill/claude-exchange/gone.md":   "removed upstream\n",
		"hosts/other/host.json":           "{}\n",
	} {
		writeFile(t, filepath.Join(bt.share, filepath.FromSlash(path)), content)
	}

	bin := filepath.Join(root, "stubs")
	// go: "version" prints a line; "build" notes its arguments and whether
	// the release has a VERSION at that moment, then creates the output file:
	// a program that notes how it is called.
	stub(t, bin, "go", `if [ "$1" = version ]; then echo "go version stand-in"; exit 0; fi
out=
prev=
for a; do
    if [ "$prev" = "-o" ]; then out=$a; fi
    prev=$a
done
state=absent
if [ -e dist/claude-exchange/VERSION ]; then state=present; fi
echo "go VERSION-$state $*" >>"$CLAUDE_EXCHANGE_TEST_LOG"
if [ -n "$CLAUDE_EXCHANGE_TEST_FAIL_GO" ] && [ "$out" = "$CLAUDE_EXCHANGE_TEST_FAIL_GO" ]; then
    echo "go: made to fail for $out" >&2
    exit 1
fi
printf '#!/bin/sh\necho "claude-exchange share=$CLAUDE_EXCHANGE_SHARE $0 $*" >>"$CLAUDE_EXCHANGE_TEST_LOG"\n' >"$out"
`)
	// The computer that builds is an ARM one, whatever runs the test.
	stub(t, bin, "uname", `case $1 in -s) echo Linux ;; -m) echo aarch64 ;; esac
`)
	bt.env = append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"CLAUDE_EXCHANGE_TEST_LOG="+bt.log,
		"GO=", // the stand-in on PATH, whatever this shell has set
		"SOURCE_DATE_EPOCH=1700000000",
	)
	return bt
}

// run runs build.sh with args; extra are more environment settings.
func (bt *buildTree) run(t *testing.T, extra []string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("bash", append([]string{filepath.Join(bt.dir, "build.sh")}, args...)...)
	cmd.Dir = t.TempDir() // build.sh must not depend on the working folder
	cmd.Env = append(append([]string{}, bt.env...), extra...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// calls returns the logged calls that start with prefix, without it.
func (bt *buildTree) calls(t *testing.T, prefix string) []string {
	t.Helper()
	data, err := os.ReadFile(bt.log)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		if rest, ok := strings.CutPrefix(line, prefix); ok {
			out = append(out, rest)
		}
	}
	return out
}

// build.sh deploy adds the source snapshot and leaves the rest to the
// program it has built.
func TestBuildDeploy(t *testing.T) {
	bt := newBuildTree(t)
	refused := func(what, want string, args ...string) {
		t.Helper()
		out, err := bt.run(t, nil, args...)
		if err == nil || !strings.Contains(out, want) {
			t.Errorf("%s: %v\n%s", what, err, out)
		}
		if fileExists(filepath.Join(bt.share, "src")) || len(bt.calls(t, "claude-exchange ")) != 0 {
			t.Errorf("%s: something was deployed", what)
		}
	}
	refused("no build yet", "run ./build.sh first", "deploy", bt.share)
	if out, err := bt.run(t, nil, "1.1.2"); err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}
	other := t.TempDir()
	refused("a folder that is no exchange", ".cx-root", "deploy", other)
	if entries, _ := os.ReadDir(other); len(entries) != 0 {
		t.Errorf("deploy wrote into a folder it refused: %v", entries)
	}
	version := filepath.Join(bt.dir, "dist", "claude-exchange", "VERSION")
	must(t, os.Remove(version))
	refused("an unfinished build", "VERSION is missing", "deploy", bt.share)
	writeFile(t, version, "1.1.2\n")

	if out, err := bt.run(t, nil, "deploy", bt.share); err != nil {
		t.Fatalf("deploy failed: %v\n%s", err, out)
	}
	for path, want := range map[string]string{
		"src/build.sh":                       readFile(t, filepath.Join(bt.dir, "build.sh")),
		"src/LICENSE":                        "licence\n",
		"src/skill/claude-exchange/SKILL.md": "skill v2\n",
		"hosts/other/host.json":              "{}\n",
	} {
		if got := readFile(t, filepath.Join(bt.share, filepath.FromSlash(path))); got != want {
			t.Errorf("%s holds %q, want %q", path, got, want)
		}
	}
	calls := bt.calls(t, "claude-exchange ")
	want := "share=" + bt.share + " dist/claude-exchange/claude-exchange-linux-arm64 deploy"
	if len(calls) != 1 || calls[0] != want {
		t.Errorf("calls of claude-exchange: %q, want %q", calls, want)
	}
}

// The archives hold the whole release in one folder, and a second build of
// the same source gives the same bytes.
func TestReleaseArchives(t *testing.T) {
	bt := newBuildTree(t)
	dist := filepath.Join(bt.dir, "dist")
	writeFile(t, filepath.Join(dist, "claude-exchange-0.9.9.tar.gz"), "of an earlier build")
	build := func() string {
		t.Helper()
		if out, err := bt.run(t, nil, "1.1.2"); err != nil {
			t.Fatalf("build failed: %v\n%s", err, out)
		}
		return readFile(t, filepath.Join(dist, "SHA256SUMS"))
	}
	sums := build()
	var names []string
	for _, line := range strings.Split(strings.TrimSpace(sums), "\n") {
		sum, name, _ := strings.Cut(line, "  ")
		if got := fmt.Sprintf("%x", sha256.Sum256([]byte(readFile(t, filepath.Join(dist, name))))); got != sum {
			t.Errorf("%s: sum %s, want %s", name, got, sum)
		}
		names = append(names, name)
	}
	if got := strings.Join(names, " "); got != "claude-exchange-1.1.2.tar.gz claude-exchange.tar.gz claude-exchange-1.1.2.zip claude-exchange.zip" {
		t.Errorf("SHA256SUMS names %s", got)
	}

	want := []string{
		"claude-exchange/", "claude-exchange/INSTALL.md", "claude-exchange/LICENSE", "claude-exchange/README.md", "claude-exchange/VERSION",
		"claude-exchange/claude-exchange-linux-amd64", "claude-exchange/claude-exchange-linux-arm64",
		"claude-exchange/claude-exchange-windows-amd64.exe", "claude-exchange/claude-exchangew-windows-amd64.exe",
		"claude-exchange/skill/", "claude-exchange/skill/claude-exchange/", "claude-exchange/skill/claude-exchange/SKILL.md",
	}
	list := func(name string, args ...string) {
		t.Helper()
		out, err := exec.Command(name, args...).Output()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := strings.Fields(string(out)); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("%s lists\n  %s\nwant\n  %s", name, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
		}
	}
	list("tar", "-tzf", filepath.Join(dist, "claude-exchange.tar.gz"))
	list("unzip", "-Z1", filepath.Join(dist, "claude-exchange.zip"))

	if again := build(); again != sums {
		t.Errorf("a second build differs:\n%s\nfirst:\n%s", again, sums)
	}
	// Documents never fail a build: without them it only warns.
	must(t, errors.Join(os.Remove(filepath.Join(bt.dir, "README.md")), os.Remove(filepath.Join(bt.dir, "LICENSE")), os.RemoveAll(filepath.Join(bt.dir, "docs"))))
	out, err := bt.run(t, nil, "2.0.0")
	if err != nil || !strings.Contains(out, "warning: README.md is missing") || !strings.Contains(out, "warning: docs/INSTALL.md is missing") {
		t.Errorf("build without documents: %v\n%s", err, out)
	}
	if got := readFile(t, filepath.Join(dist, "claude-exchange", "VERSION")); got != "2.0.0\n" || !fileExists(filepath.Join(dist, "claude-exchange-2.0.0.zip")) {
		t.Errorf("the build without documents is not complete, VERSION %q", got)
	}
	if out, err := bt.run(t, nil, "deploy", bt.share); err != nil {
		t.Errorf("deploy without documents: %v\n%s", err, out)
	}
}

func TestBuildVersion(t *testing.T) {
	var binaries []string
	for _, name := range releasePrograms {
		binaries = append(binaries, "dist/claude-exchange/"+name)
	}

	t.Run("default", func(t *testing.T) {
		bt := newBuildTree(t)
		// A VERSION left by an earlier build must not survive into this one.
		writeFile(t, filepath.Join(bt.dir, "dist", "claude-exchange", "VERSION"), "0.9.9\n")
		out, err := bt.run(t, nil)
		if err != nil {
			t.Fatalf("build failed: %v\n%s", err, out)
		}
		version := strings.TrimSpace(readFile(t, filepath.Join(bt.dir, "dist", "claude-exchange", "VERSION")))
		if !regexp.MustCompile(`^[0-9]+(\.[0-9]+)+-dev\.[0-9]{12}$`).MatchString(version) {
			t.Fatalf("default version is %q, want <version>-dev.<date and time>", version)
		}
		builds := bt.calls(t, "go ")
		if len(builds) != len(binaries) {
			t.Fatalf("%d builds, want %d:\n%s", len(builds), len(binaries), strings.Join(builds, "\n"))
		}
		for i, call := range builds {
			if !strings.HasPrefix(call, "VERSION-absent ") {
				t.Errorf("VERSION existed while %s was being built", binaries[i])
			}
			if !strings.Contains(call, "-X github.com/Cir0cuit/claude-exchange/internal/core.Version="+version+" ") {
				t.Errorf("build of %s does not carry version %s: %s", binaries[i], version, call)
			}
			if !strings.Contains(call, "-o "+binaries[i]+" ") {
				t.Errorf("build %d is not %s: %s", i+1, binaries[i], call)
			}
		}
	})

	t.Run("given", func(t *testing.T) {
		bt := newBuildTree(t)
		if out, err := bt.run(t, nil, "2.0.0-rc1"); err != nil {
			t.Fatalf("build failed: %v\n%s", err, out)
		}
		if got := readFile(t, filepath.Join(bt.dir, "dist", "claude-exchange", "VERSION")); got != "2.0.0-rc1\n" {
			t.Errorf("VERSION is %q", got)
		}
		for _, call := range bt.calls(t, "go ") {
			if !strings.Contains(call, "github.com/Cir0cuit/claude-exchange/internal/core.Version=2.0.0-rc1") {
				t.Errorf("build without the given version: %s", call)
			}
		}
	})

	t.Run("bad version", func(t *testing.T) {
		bt := newBuildTree(t)
		if out, err := bt.run(t, nil, "1.1 beta"); err == nil {
			t.Errorf("a version with a space was accepted:\n%s", out)
		}
		if len(bt.calls(t, "go ")) != 0 {
			t.Error("something was built for a refused version")
		}
	})

	// VERSION is written after the last binary, so a build that failed
	// half way has none and cannot be deployed.
	t.Run("failed build", func(t *testing.T) {
		bt := newBuildTree(t)
		writeFile(t, filepath.Join(bt.dir, "dist", "claude-exchange", "VERSION"), "0.9.9\n")
		out, err := bt.run(t, []string{"CLAUDE_EXCHANGE_TEST_FAIL_GO=" + binaries[3]})
		if err == nil {
			t.Fatalf("build succeeded although a step failed:\n%s", out)
		}
		if fileExists(filepath.Join(bt.dir, "dist", "claude-exchange", "VERSION")) {
			t.Error("a failed build left a VERSION")
		}
		if out, err := bt.run(t, nil, "deploy", bt.share); err == nil {
			t.Errorf("a failed build could be deployed:\n%s", out)
		}
		if got := readFile(t, filepath.Join(bt.share, "bin", "VERSION")); got != "1.1.1\n" {
			t.Errorf("VERSION on the share is %q", got)
		}
	})
}
