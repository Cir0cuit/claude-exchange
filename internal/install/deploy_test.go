//go:build !windows

package install

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// These tests run the real build.sh on a small made-up tree. Self-update
// depends on what it promises: the other hosts update when bin/VERSION
// changes, so VERSION must be the last thing a deploy writes.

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
	realMv, err := exec.LookPath("mv")
	if err != nil {
		t.Skip("mv is not installed")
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
		"go.mod":                  "module github.com/Cir0cuit/claude-exchange\n",
		"cmd/cx/main.go":          "package main\n",
		"internal/core/x.go":      "package core\n",
		"LICENSE":                 "licence\n",
		"docs/INSTALL.md":         "install v2\n",
		"docs/README.md":          "readme v2\n",
		"skill/exchange/SKILL.md": "skill v2\n",
	} {
		writeFile(t, filepath.Join(bt.dir, filepath.FromSlash(path)), content)
	}
	for path, content := range map[string]string{
		".cx-root":                "1",
		"bin/VERSION":             "1.1.1\n",
		"bin/cx-linux-amd64":      "binary v1",
		"skill/exchange/SKILL.md": "skill v1\n",
		"skill/exchange/gone.md":  "removed upstream\n",
		"hosts/other/host.json":   "{}\n",
	} {
		writeFile(t, filepath.Join(bt.share, filepath.FromSlash(path)), content)
	}

	// mv is how every file and folder reaches its place on the share. The
	// stand-in notes each call, can be told to fail for one target, and
	// then does the real move.
	bin := filepath.Join(root, "stubs")
	stub(t, bin, "mv", `for last; do :; done
echo "mv $last" >>"$CX_TEST_LOG"
if [ -n "$CX_TEST_FAIL_MV" ] && [ "$last" = "$CX_TEST_FAIL_MV" ]; then
    echo "mv: made to fail for $last" >&2
    exit 1
fi
exec "`+realMv+`" "$@"
`)
	// go: "version" prints a line; "build" notes its arguments and whether
	// dist/VERSION exists at that moment, then creates the output file.
	stub(t, bin, "go", `if [ "$1" = version ]; then echo "go version stand-in"; exit 0; fi
out=
prev=
for a; do
    if [ "$prev" = "-o" ]; then out=$a; fi
    prev=$a
done
state=absent
if [ -e dist/VERSION ]; then state=present; fi
echo "go VERSION-$state $*" >>"$CX_TEST_LOG"
if [ -n "$CX_TEST_FAIL_GO" ] && [ "$out" = "$CX_TEST_FAIL_GO" ]; then
    echo "go: made to fail for $out" >&2
    exit 1
fi
echo "built" >"$out"
`)
	bt.env = append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"CX_TEST_LOG="+bt.log,
		"GO=", // the stand-in on PATH, whatever this shell has set
	)
	return bt
}

// dist puts a finished build of the given version into the tree.
func (bt *buildTree) dist(t *testing.T, version string) {
	t.Helper()
	for _, f := range []string{"cx-linux-amd64", "cx-windows-amd64.exe", "cxw-windows-amd64.exe"} {
		writeFile(t, filepath.Join(bt.dir, "dist", f), "binary v2 "+f)
	}
	writeFile(t, filepath.Join(bt.dir, "dist", "VERSION"), version+"\n")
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

func TestDeployWritesVersionLast(t *testing.T) {
	bt := newBuildTree(t)
	bt.dist(t, "1.1.2")
	out, err := bt.run(t, nil, "deploy", bt.share)
	if err != nil {
		t.Fatalf("deploy failed: %v\n%s", err, out)
	}

	for path, want := range map[string]string{
		"bin/VERSION":                 "1.1.2\n",
		"bin/cx-linux-amd64":          "binary v2 cx-linux-amd64",
		"bin/cx-windows-amd64.exe":    "binary v2 cx-windows-amd64.exe",
		"bin/cxw-windows-amd64.exe":   "binary v2 cxw-windows-amd64.exe",
		"skill/exchange/SKILL.md":     "skill v2\n",
		"skill/VERSION":               "1.1.2\n",
		"INSTALL.md":                  "install v2\n",
		"README.md":                   "readme v2\n",
		"src/build.sh":                readFile(t, filepath.Join(bt.dir, "build.sh")),
		"src/LICENSE":                 "licence\n",
		"src/skill/exchange/SKILL.md": "skill v2\n",
		"hosts/other/host.json":       "{}\n",
	} {
		if got := readFile(t, filepath.Join(bt.share, filepath.FromSlash(path))); got != want {
			t.Errorf("%s holds %q, want %q", path, got, want)
		}
	}
	if fileExists(filepath.Join(bt.share, "skill", "exchange", "gone.md")) {
		t.Error("a file the new skill no longer has was left on the share")
	}

	// Everything reaches the share through a move. The move of VERSION
	// must be the last one, and the skill's the one before it.
	moved := bt.calls(t, "mv ")
	var onShare []string
	for _, target := range moved {
		if rel, err := filepath.Rel(bt.share, target); err == nil && !strings.HasPrefix(rel, "..") {
			onShare = append(onShare, filepath.ToSlash(rel))
		}
	}
	want := []string{
		"bin/cx-linux-amd64", "bin/cx-windows-amd64.exe", "bin/cxw-windows-amd64.exe",
		"INSTALL.md", "README.md", "src", "skill/VERSION", "skill/exchange", "bin/VERSION",
	}
	if strings.Join(onShare, " ") != strings.Join(want, " ") {
		t.Errorf("deploy wrote in this order:\n  %s\nwant:\n  %s", strings.Join(onShare, " "), strings.Join(want, " "))
	}
}

// A deploy that fails anywhere leaves the old VERSION, so no host updates
// itself to a share that holds only part of the new version.
func TestFailedDeployKeepsOldVersion(t *testing.T) {
	for _, target := range []string{
		"bin/cx-windows-amd64.exe", "README.md", "src", "skill/exchange",
	} {
		t.Run(target, func(t *testing.T) {
			bt := newBuildTree(t)
			bt.dist(t, "1.1.2")
			fail := filepath.Join(bt.share, filepath.FromSlash(target))
			out, err := bt.run(t, []string{"CX_TEST_FAIL_MV=" + fail}, "deploy", bt.share)
			if err == nil {
				t.Fatalf("deploy succeeded although a step failed:\n%s", out)
			}
			if got := readFile(t, filepath.Join(bt.share, "bin", "VERSION")); got != "1.1.1\n" {
				t.Errorf("VERSION is %q after a failed deploy, want the old 1.1.1", got)
			}
		})
	}
}

func TestDeployRefusesWrongPlaces(t *testing.T) {
	bt := newBuildTree(t)
	// No build yet.
	if out, err := bt.run(t, nil, "deploy", bt.share); err == nil || !strings.Contains(out, "run ./build.sh first") {
		t.Errorf("deploy without a build: %v\n%s", err, out)
	}
	bt.dist(t, "1.1.2")
	// A build without VERSION is a build that did not finish.
	must(t, os.Remove(filepath.Join(bt.dir, "dist", "VERSION")))
	if out, err := bt.run(t, nil, "deploy", bt.share); err == nil || !strings.Contains(out, "dist/VERSION is missing") {
		t.Errorf("deploy of an unfinished build: %v\n%s", err, out)
	}
	bt.dist(t, "1.1.2")
	// A folder that is not a share root.
	other := t.TempDir()
	if out, err := bt.run(t, nil, "deploy", other); err == nil || !strings.Contains(out, ".cx-root") {
		t.Errorf("deploy into a folder without .cx-root: %v\n%s", err, out)
	}
	if entries, _ := os.ReadDir(other); len(entries) != 0 {
		t.Errorf("deploy wrote into a folder it refused: %v", entries)
	}
	if got := readFile(t, filepath.Join(bt.share, "bin", "VERSION")); got != "1.1.1\n" {
		t.Errorf("a refused deploy changed VERSION to %q", got)
	}
	if moved := bt.calls(t, "mv "); len(moved) != 0 {
		t.Errorf("a refused deploy moved files: %v", moved)
	}
}

func TestBuildVersion(t *testing.T) {
	binaries := []string{"dist/cx-linux-amd64", "dist/cx-windows-amd64.exe", "dist/cxw-windows-amd64.exe"}

	t.Run("default", func(t *testing.T) {
		bt := newBuildTree(t)
		// A VERSION left by an earlier build must not survive into this one.
		writeFile(t, filepath.Join(bt.dir, "dist", "VERSION"), "0.9.9\n")
		out, err := bt.run(t, nil)
		if err != nil {
			t.Fatalf("build failed: %v\n%s", err, out)
		}
		version := strings.TrimSpace(readFile(t, filepath.Join(bt.dir, "dist", "VERSION")))
		if !regexp.MustCompile(`^1\.4\.0-dev\.[0-9]{12}$`).MatchString(version) {
			t.Fatalf("default version is %q, want 1.4.0-dev.<date and time>", version)
		}
		builds := bt.calls(t, "go ")
		if len(builds) != len(binaries) {
			t.Fatalf("%d builds, want %d:\n%s", len(builds), len(binaries), strings.Join(builds, "\n"))
		}
		for i, call := range builds {
			if !strings.HasPrefix(call, "VERSION-absent ") {
				t.Errorf("dist/VERSION existed while %s was being built", binaries[i])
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
		if got := readFile(t, filepath.Join(bt.dir, "dist", "VERSION")); got != "2.0.0-rc1\n" {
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
		writeFile(t, filepath.Join(bt.dir, "dist", "VERSION"), "0.9.9\n")
		out, err := bt.run(t, []string{"CX_TEST_FAIL_GO=" + binaries[2]})
		if err == nil {
			t.Fatalf("build succeeded although a step failed:\n%s", out)
		}
		if fileExists(filepath.Join(bt.dir, "dist", "VERSION")) {
			t.Error("a failed build left a dist/VERSION")
		}
		if out, err := bt.run(t, nil, "deploy", bt.share); err == nil {
			t.Errorf("a failed build could be deployed:\n%s", out)
		}
		if got := readFile(t, filepath.Join(bt.share, "bin", "VERSION")); got != "1.1.1\n" {
			t.Errorf("VERSION on the share is %q", got)
		}
	})
}
