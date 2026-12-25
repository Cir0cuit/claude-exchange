package install

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/skill"
)

// newRelease unpacks a made-up release and returns its folder.
func newRelease(t *testing.T, version string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "claude-exchange")
	for _, name := range releasePrograms {
		writeFile(t, filepath.Join(dir, name), version+" "+name)
	}
	writeFile(t, filepath.Join(dir, "VERSION"), version+"\n")
	writeFile(t, filepath.Join(dir, "skill", "claude-exchange", "SKILL.md"), skillText(version))
	writeFile(t, filepath.Join(dir, "INSTALL.md"), "install "+version+"\n")
	writeFile(t, filepath.Join(dir, "LICENSE"), "licence\n")
	return dir
}

func TestDeploy(t *testing.T) {
	te := newTestEnv(t)
	env := te.load(t)
	writeFile(t, filepath.Join(te.share, "skill", "claude-exchange", "gone.md"), "removed upstream\n")
	writeFile(t, filepath.Join(te.share, "README.md"), "older readme\n")
	var out bytes.Buffer
	must(t, Deploy(env, newRelease(t, "3.0.0"), &out))
	for path, want := range map[string]string{
		"bin/VERSION":                            "3.0.0\n",
		"bin/claude-exchange-linux-amd64":        "3.0.0 claude-exchange-linux-amd64",
		"bin/claude-exchange-linux-arm64":        "3.0.0 claude-exchange-linux-arm64",
		"bin/claude-exchange-windows-amd64.exe":  "3.0.0 claude-exchange-windows-amd64.exe",
		"bin/claude-exchangew-windows-amd64.exe": "3.0.0 claude-exchangew-windows-amd64.exe",
		"skill/VERSION":                          "3.0.0\n",
		"skill/claude-exchange/SKILL.md":         skillText("3.0.0"),
		"INSTALL.md":                             "install 3.0.0\n",
		"LICENSE":                                "licence\n",
		"README.md":                              "older readme\n", // this release has none
	} {
		if got := readFile(t, filepath.Join(te.share, filepath.FromSlash(path))); got != want {
			t.Errorf("%s holds %q, want %q", path, got, want)
		}
	}
	if fileExists(filepath.Join(te.share, "skill", "claude-exchange", "gone.md")) {
		t.Error("a file the new skill no longer has was left on the exchange")
	}
	if !strings.Contains(out.String(), "3.0.0, before that v2") {
		t.Errorf("output:\n%s", out.String())
	}

	// Another host takes program and skill.
	setVersion(t, "v2")
	installed(t, te, env)
	got, err := selfUpdate(env, env.LocalBin, "linux", "arm64")
	must(t, err)
	if !got.Binary || !got.Skill || readFile(t, env.LocalBin) != "3.0.0 claude-exchange-linux-arm64" {
		t.Errorf("updated = %+v, program %q", got, readFile(t, env.LocalBin))
	}
}

// Hosts from before 1.4.0 look for the programs under the former names. An
// exchange that never had such a host does not get them.
func TestDeployForEarlierHosts(t *testing.T) {
	te := newTestEnv(t)
	env := te.load(t)
	bin := func(name string) string { return filepath.Join(te.share, "bin", name) }
	must(t, Deploy(env, newRelease(t, "3.0.0"), &bytes.Buffer{}))
	if fileExists(bin("cx-linux-amd64")) {
		t.Error("a new exchange has the former names")
	}
	formerSkillHere := filepath.Join(te.share, "skill", "exchange", "SKILL.md")
	writeFile(t, formerSkillHere, "---\nname: exchange\n---\n`~/.local/share/claude-exchange/cx`\n")
	writeHostJSON(t, te, "debian", core.HostInfo{Host: "debian", OS: "linux", CxVersion: "1.2.2"})
	must(t, Deploy(env, newRelease(t, "3.0.1"), &bytes.Buffer{}))
	must(t, os.RemoveAll(filepath.Join(te.share, "hosts", "debian")))
	for _, version := range []string{"3.0.1", "3.0.2"} {
		for former, name := range map[string]string{
			"cx-linux-amd64":        "claude-exchange-linux-amd64",
			"cx-windows-amd64.exe":  "claude-exchange-windows-amd64.exe",
			"cxw-windows-amd64.exe": "claude-exchangew-windows-amd64.exe",
		} {
			if got := readFile(t, bin(former)); got != version+" "+name {
				t.Errorf("%s holds %q", former, got)
			}
		}
		must(t, Deploy(env, newRelease(t, "3.0.2"), &bytes.Buffer{}))
	}
	if fileExists(formerSkillHere) || fileExists(bin("cx-linux-arm64")) {
		t.Error("the former skill, or a program that no earlier version had, is on the exchange")
	}
}

// Two builds of one commit have files of the same time and size.
func TestDeployComparesContent(t *testing.T) {
	te := newTestEnv(t)
	env := te.load(t)
	commit := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	for _, version := range []string{"3.0.1", "3.0.2"} {
		rel := newRelease(t, version)
		for _, name := range releasePrograms {
			must(t, os.Chtimes(filepath.Join(rel, name), commit, commit))
		}
		must(t, Deploy(env, rel, &bytes.Buffer{}))
		if got := readFile(t, env.SharePath("bin", "claude-exchange-linux-amd64")); got != version+" claude-exchange-linux-amd64" {
			t.Errorf("after the deploy of %s the exchange has %q", version, got)
		}
	}
}

// A deploy that fails anywhere leaves the old bin/VERSION, so no host updates
// itself to an exchange that holds only part of the new version.
func TestFailedDeployKeepsOldVersion(t *testing.T) {
	for _, target := range []string{"bin/claude-exchangew-windows-amd64.exe", "INSTALL.md", "skill/VERSION", "skill/claude-exchange/SKILL.md"} {
		t.Run(target, func(t *testing.T) {
			if runtime.GOOS == "windows" && strings.HasPrefix(target, "bin/") {
				t.Skip("on Windows a program is moved aside, whatever it is")
			}
			te := newTestEnv(t)
			env := te.load(t)
			// A folder where the file belongs cannot be replaced by a file.
			p := filepath.Join(te.share, filepath.FromSlash(target))
			_ = os.Remove(p)
			writeFile(t, filepath.Join(p, "in-the-way"), "x")
			if err := Deploy(env, newRelease(t, "3.0.0"), &bytes.Buffer{}); err == nil {
				t.Fatal("deploy succeeded although a step failed")
			}
			if got := readFile(t, filepath.Join(te.share, "bin", "VERSION")); got != "v2\n" {
				t.Errorf("VERSION is %q after a failed deploy, want the old v2", got)
			}
			if entries, _ := os.ReadDir(filepath.Join(te.share, core.LocksDir)); len(entries) != 0 {
				t.Errorf("locks left behind: %v", entries)
			}
		})
	}
}

func TestDeployRefuses(t *testing.T) {
	te := newTestEnv(t)
	env := te.load(t)
	for _, name := range append([]string{"VERSION", "skill/claude-exchange/SKILL.md"}, releasePrograms...) {
		rel := newRelease(t, "3.0.0")
		must(t, os.Remove(filepath.Join(rel, filepath.FromSlash(name))))
		if err := Deploy(env, rel, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "it has no "+name) {
			t.Errorf("without %s: err = %v", name, err)
		}
	}
	if err := Deploy(env, filepath.Join(te.share, "bin"), &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "on the exchange already") {
		t.Errorf("from the exchange itself: err = %v", err)
	}
	if got := readFile(t, filepath.Join(te.share, "bin", "claude-exchange-linux-amd64")); got != "binary v2" {
		t.Errorf("a refused deploy changed the program to %q", got)
	}
}

func TestInitCreatesAnExchange(t *testing.T) {
	te := newTestEnv(t)
	te.fakeClaude(t)
	t.Setenv("CLAUDE_EXCHANGE_SHARE", "")
	rel := newRelease(t, "3.0.0")
	exe := filepath.Join(rel, "claude-exchange-linux-amd64")
	root := filepath.Join(t.TempDir(), "new exchange")
	run := func(opts Options) (string, error) {
		t.Helper()
		opts.run, opts.exe, opts.goos, opts.NoScheduler = newFakeRunner().run, exe, "linux", true
		var out bytes.Buffer
		err := Init(opts, &out)
		return out.String(), err
	}

	out, err := run(Options{Share: root, DryRun: true})
	if err != nil || !strings.Contains(out, "would create") {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	if fileExists(root) || fileExists(te.configDir) {
		t.Fatal("a dry run created something")
	}

	out, err = run(Options{Share: root})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	env := te.load(t) // found through the config that init wrote
	if env.ShareRoot != root {
		t.Fatalf("share root %q (%v), want %q", env.ShareRoot, env.ShareErr, root)
	}
	if readFile(t, filepath.Join(root, core.MarkerFile)) != "1" ||
		readFile(t, filepath.Join(root, "bin", "VERSION")) != "3.0.0\n" ||
		readFile(t, env.LocalBin) != "3.0.0 claude-exchange-linux-amd64" ||
		readFile(t, filepath.Join(te.claudeDir, "skills", "claude-exchange", "SKILL.md")) != skillText("3.0.0") ||
		!fileExists(filepath.Join(root, "hosts", env.Host, "host.json")) {
		t.Errorf("incomplete setup:\n%s", out)
	}
	for _, want := range []string{"Restart Claude Code", "uv tool install claude-exchange", "claude-exchange install --share FOLDER", "In a terminal, run it as " + core.ShellWord(env.LocalBin)} {
		if !strings.Contains(out, want) {
			t.Errorf("the output does not say %q:\n%s", want, out)
		}
	}
	if dir := core.OpenToOthers(root); dir != "" {
		t.Errorf("other users can write to %s", dir)
	}

	// The second time it is joined, not made anew.
	writeFile(t, filepath.Join(root, "bin", "VERSION"), "3.0.1\n")
	out, err = run(Options{Share: root})
	if err != nil || !strings.Contains(out, "is an exchange already") || readFile(t, filepath.Join(root, "bin", "VERSION")) != "3.0.1\n" {
		t.Errorf("second init: %v\n%s", err, out)
	}
	// One that stopped before its program was there is completed.
	must(t, os.Remove(filepath.Join(root, "bin", "VERSION")))
	if out, err = run(Options{Share: root}); err != nil || readFile(t, filepath.Join(root, "bin", "VERSION")) != "3.0.0\n" {
		t.Errorf("init after a broken one: %v\n%s", err, out)
	}
}

func TestInitRefuses(t *testing.T) {
	te := newTestEnv(t)
	t.Setenv("CLAUDE_EXCHANGE_SHARE", "")
	exe := filepath.Join(newRelease(t, "3.0.0"), "claude-exchange-linux-amd64")
	full := t.TempDir()
	writeFile(t, filepath.Join(full, "photo.jpg"), "x")
	missing := filepath.Join(t.TempDir(), "not-mounted", "claude-exchange")
	empty := t.TempDir()
	tests := []struct{ name, share, exe, want string }{
		{"no folder named", "", exe, "--share PATH"},
		{"folder with files", full, exe, "is not empty"},
		{"folder above is missing", missing, exe, "mount the drive"},
		{"program without its release", empty, filepath.Join(te.pathDir, "claude-exchange"), "there is no exchange in " + empty + " yet"},
		{"a server's address as a folder", "nas:claude-exchange", exe, "use --remote nas:claude-exchange"},
		{"a file", filepath.Join(full, "photo.jpg"), exe, "is a file, not a folder"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeRunner()
			var out bytes.Buffer
			err := Init(Options{Share: tt.share, exe: tt.exe, run: f.run, goos: "linux"}, &out)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if len(f.calls) != 0 || fileExists(te.configDir) {
				t.Error("something was set up")
			}
		})
	}
	fresh := filepath.Join(t.TempDir(), "new")
	if err := Init(Options{Share: fresh, Host: "Bad_Name", exe: exe, run: newFakeRunner().run, goos: "linux"}, nil); err == nil || fileExists(fresh) {
		t.Errorf("a bad host name: err = %v, the exchange was created: %v", err, fileExists(fresh))
	}
	if fileExists(filepath.Join(full, core.MarkerFile)) || fileExists(filepath.Join(empty, core.MarkerFile)) || fileExists(filepath.Dir(missing)) {
		t.Error("a refused init created something")
	}
}

// The skill comes from the program when the exchange has none.
func TestInstallUsesEmbeddedSkill(t *testing.T) {
	te := newTestEnv(t)
	te.fakeClaude(t)
	must(t, os.RemoveAll(filepath.Join(te.share, "skill")))
	out, err := runInstall(t, te, newFakeRunner(), Options{NoScheduler: true})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want, err := os.ReadFile(filepath.Join("..", "..", "skill", "claude-exchange", "SKILL.md"))
	must(t, err)
	if got := readFile(t, filepath.Join(te.claudeDir, "skills", "claude-exchange", "SKILL.md")); got != string(want) {
		t.Errorf("the installed skill is not the one of the source tree (%d bytes, want %d)", len(got), len(want))
	}
	if n, err := syncFS(skill.Exchange(), "", filepath.Join(te.claudeDir, "skills", "claude-exchange"), true); n != 0 || err != nil {
		t.Errorf("a second look finds %d changes (%v)", n, err)
	}
}

func TestDoctorOnDeadShare(t *testing.T) {
	te := newTestEnv(t)
	err := error(core.NoAnswer(te.share))
	env := te.load(t)
	env.ShareRoot, env.ShareErr = "", err
	var out bytes.Buffer
	if doctor(env, &out, newFakeRunner().run, "linux") == nil ||
		!strings.Contains(out.String(), "does not answer") || !strings.Contains(out.String(), "check the network and the server") {
		t.Errorf("doctor says:\n%s", out.String())
	}
}
