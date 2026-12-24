package install

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// A settings.json kept as a link into a dotfiles repository stays a link:
// the hooks go into the file it points to, the backup next to the link.
func TestSettingsSymlinkStaysALink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "dotfiles", "settings.json")
	writeFile(t, target, "{\n  \"theme\": \"dark\"\n}\n")
	link := filepath.Join(dir, "claude", "settings.json")
	must(t, os.MkdirAll(filepath.Dir(link), 0o755))
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if st, err := os.Lstat(link); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Skip("symlinks do not work here")
	}
	res, err := updateSettings(link, "/x/.local/share/claude-exchange/claude-exchange", "linux", testNow, false)
	must(t, err)
	if st, err := os.Lstat(link); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatal("settings.json is no longer a link")
	}
	if got := readFile(t, target); !strings.Contains(got, "hook session-start") || !strings.Contains(got, `"theme": "dark"`) {
		t.Errorf("target not edited:\n%s", got)
	}
	if res.Backup != link+".bak-exchange-20261219" || !fileExists(res.Backup) {
		t.Errorf("backup %q", res.Backup)
	}
	if fileExists(target + ".bak-exchange-20261219") {
		t.Error("backup written into the dotfiles folder")
	}
	// Uninstall edits the target too.
	_, err = updateSettings(link, "", "linux", testNow, false)
	must(t, err)
	if st, _ := os.Lstat(link); st.Mode()&os.ModeSymlink == 0 || strings.Contains(readFile(t, target), "hook session-") {
		t.Error("uninstall broke the link or left the hooks")
	}
}

// Two Linux installs with the same user are told apart by distribution and
// computer name.
func TestHostCollisionComparesDistribution(t *testing.T) {
	te := newTestEnv(t)
	env := te.load(t)
	mine := env.LocalHostInfo()
	other := mine
	other.Host, other.OSPretty, other.Hostname = "fedora", "Other GNU/Linux", ""
	must(t, core.WriteHostInfo(filepath.Join(te.share, "hosts", "fedora", "host.json"), other))
	err := checkHostCollision(env, "fedora")
	if err == nil || !strings.Contains(err.Error(), "Other GNU/Linux") {
		t.Fatalf("collision not refused: %v", err)
	}
	if strings.Contains(err.Error(), "computer )") || strings.Contains(err.Error(), "computer ,") {
		t.Errorf("empty computer name printed: %v", err)
	}
	same := mine
	same.Host = "fedora"
	must(t, core.WriteHostInfo(filepath.Join(te.share, "hosts", "fedora", "host.json"), same))
	must(t, checkHostCollision(env, "fedora"))
}

// An explicit --host takes over a name that belongs to another install,
// including the first sync into its folder.
func TestExplicitHostTakesOver(t *testing.T) {
	te := newTestEnv(t)
	te.fakeClaude(t)
	must(t, core.WriteHostInfo(filepath.Join(te.share, "hosts", "taken", "host.json"), core.HostInfo{Host: "taken", OS: "otheros", User: "x"}))
	out, err := runInstall(t, te, newFakeRunner(), Options{Host: "taken", NoScheduler: true})
	if err != nil || strings.Contains(out, "sync:      FAILED") {
		t.Fatalf("%v\n%s", err, out)
	}
	if info, _ := core.ReadHostInfo(filepath.Join(te.share, "hosts", "taken", "host.json")); info.OS == "otheros" {
		t.Error("the first sync did not take the folder over")
	}
}

// The explicit takeover of a name says from whom, and a rename what is left.
func TestRename(t *testing.T) {
	te := newTestEnv(t)
	te.fakeClaude(t)
	if out, err := runInstall(t, te, newFakeRunner(), Options{Host: "old", NoScheduler: true}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	writeFile(t, filepath.Join(te.share, "inbox", "old", "file.txt"), "x")
	out, err := runInstall(t, te, newFakeRunner(), Options{Host: "new", NoScheduler: true})
	if err != nil || !strings.Contains(out, "hosts/old stays on the exchange") || !strings.Contains(out, "still addressed to old: open handoffs 0, inbox entries 1") {
		t.Errorf("%v\n%s", err, out)
	}
	// Back again: the manifest still proves whose mirror that is.
	if out, err = runInstall(t, te, newFakeRunner(), Options{Host: "old", NoScheduler: true}); err != nil || strings.Contains(out, "taken over") {
		t.Errorf("%v\n%s", err, out)
	}
}

func TestDoctorBeforeSetup(t *testing.T) {
	te := newTestEnv(t)
	t.Setenv("CLAUDE_EXCHANGE_SHARE", "")
	var out bytes.Buffer
	err := doctor(te.load(t), &out, newFakeRunner().run, "linux")
	if err == nil || out.Len() != 0 || !strings.Contains(err.Error(), "not set up on this host yet") || !strings.Contains(err.Error(), "claude-exchange init --remote") {
		t.Errorf("doctor = %v\n%s", err, out.String())
	}
}

// doctor accepts an install without a periodic sync (warning, not problem).
func TestDoctorWithoutScheduler(t *testing.T) {
	te := newTestEnv(t)
	te.fakeClaude(t)
	_, err := runInstall(t, te, newFakeRunner(), Options{NoScheduler: true})
	must(t, err)
	env := te.load(t)
	writeFile(t, te.claudeJSON, `{"mcpServers":{"claude-exchange":{"type":"stdio","command":"`+filepath.ToSlash(env.LocalBin)+`","args":["mcp"]}}}`)

	for name, f := range map[string]*fakeRunner{"no units": newFakeRunner(), "no systemd": func() *fakeRunner {
		f := newFakeRunner()
		f.fail["systemctl --user show-environment"] = true
		return f
	}()} {
		var out bytes.Buffer
		if err := doctor(env, &out, f.run, "linux"); err != nil {
			t.Errorf("%s: doctor failed:\n%s", name, out.String())
		}
		if !strings.Contains(out.String(), "warning") || strings.Contains(out.String(), "PROBLEM") {
			t.Errorf("%s: output:\n%s", name, out.String())
		}
	}
	// A partial set of units is a problem.
	writeFile(t, filepath.Join(systemdUnitDir(env), unitSync), systemdUnits(env.LocalBin)[unitSync])
	var out bytes.Buffer
	if err := doctor(env, &out, newFakeRunner().run, "linux"); err == nil || !strings.Contains(out.String(), "missing") {
		t.Errorf("partial units not reported:\n%s", out.String())
	}
}

// Uninstall removes the links "enable" made even when systemctl cannot run,
// and reports a failed disable.
func TestUninstallRemovesWantsLinks(t *testing.T) {
	te := newTestEnv(t)
	env := te.load(t)
	dir := systemdUnitDir(env)
	for _, name := range unitOrder {
		writeFile(t, filepath.Join(dir, name), systemdUnits(env.LocalBin)[name])
	}
	links := []string{filepath.Join(dir, "timers.target.wants", unitTimer), filepath.Join(dir, "default.target.wants", unitFinal)}
	for _, l := range links {
		must(t, os.MkdirAll(filepath.Dir(l), 0o755))
		if err := os.Symlink(filepath.Join(dir, filepath.Base(l)), l); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}
	f := newFakeRunner()
	f.fail["systemctl --user show-environment"] = true
	in := &installer{opts: Options{}, w: io.Discard, env: env, run: f.run, goos: "linux"}
	in.removeScheduler()
	for _, l := range links {
		if _, err := os.Lstat(l); err == nil {
			t.Errorf("%s left behind", l)
		}
	}

	for _, name := range unitOrder {
		writeFile(t, filepath.Join(dir, name), systemdUnits(env.LocalBin)[name])
	}
	f2 := newFakeRunner()
	f2.fail["systemctl --user disable"] = true
	in2 := &installer{opts: Options{}, w: io.Discard, env: env, run: f2.run, goos: "linux"}
	in2.removeScheduler()
	if len(in2.problems) == 0 {
		t.Error("a failed disable was not reported")
	}
}

// Every <bin>.old and <bin>.<pid>.old left by updates is removed.
func TestRemoveOldCopies(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude-exchange.exe")
	for _, n := range []string{"claude-exchange.exe", "claude-exchange.exe.old", "claude-exchange.exe.1234.old", "claude-exchange.exe.5678.old", "other.old"} {
		writeFile(t, filepath.Join(dir, n), "x")
	}
	if left := removeOldCopies(bin); len(left) != 0 {
		t.Errorf("left %v", left)
	}
	for n, want := range map[string]bool{"claude-exchange.exe": true, "claude-exchange.exe.old": false, "claude-exchange.exe.1234.old": false, "claude-exchange.exe.5678.old": false, "other.old": true} {
		if fileExists(filepath.Join(dir, n)) != want {
			t.Errorf("%s present = %v, want %v", n, !want, want)
		}
	}
}

// With a Claude dir other than ~/.claude, the claude CLI is run with
// CLAUDE_CONFIG_DIR so it registers in the .claude.json claude-exchange reads.
func TestMCPRegistrationUsesConfiguredClaudeDir(t *testing.T) {
	te := newTestEnv(t)
	te.fakeClaude(t)
	other := filepath.Join(te.home, "elsewhere")
	t.Setenv("CLAUDE_EXCHANGE_CLAUDE_DIR", other)
	t.Setenv("CLAUDE_EXCHANGE_CLAUDE_JSON", filepath.Join(other, ".claude.json"))
	var gotEnv []string
	f := newFakeRunner()
	opts := Options{NoScheduler: true, runEnv: func(extra []string) Runner {
		gotEnv = extra
		return f.run
	}}
	out, err := runInstall(t, te, f, opts)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(gotEnv) != 1 || gotEnv[0] != "CLAUDE_CONFIG_DIR="+other {
		t.Errorf("claude CLI environment %q", gotEnv)
	}
	if strings.Contains(out, "note:") {
		t.Errorf("unexpected mismatch note:\n%s", out)
	}
	if f.called("claude mcp add-json") != 1 {
		t.Errorf("calls %q", f.calls)
	}
}

// The session-start hook does not start a sync when any sync finished in
// the last two minutes, not only one a hook started.
func TestSessionStartSkipsAfterRecentSync(t *testing.T) {
	te := newTestEnv(t)
	env := te.load(t)
	writeFile(t, env.LocalBin, "binary v2")
	writeFile(t, filepath.Join(te.stateDir, "last-sync"), "")
	sp := &spawnRecorder{}
	sessionStart(env, nil, io.Discard, nil, testDeps(sp, env.LocalBin))
	if len(sp.calls) != 0 {
		t.Fatalf("synced right after another sync: %q", sp.calls)
	}
	old := time.Now().Add(-3 * time.Minute)
	must(t, os.Chtimes(filepath.Join(te.stateDir, "last-sync"), old, old))
	sessionStart(env, nil, io.Discard, nil, testDeps(sp, env.LocalBin))
	if len(sp.calls) != 1 {
		t.Errorf("no sync after the pause: %q", sp.calls)
	}
}

// Hooks written quoted by earlier versions still count as installed.
func TestHooksInstalledAcceptsQuotedForm(t *testing.T) {
	dir := t.TempDir()
	bin := "/home/u/.local/share/claude-exchange/claude-exchange"
	writeFile(t, filepath.Join(dir, "settings.json"), `{"hooks":{
  "SessionStart":[{"hooks":[{"type":"command","command":"\"`+bin+`\" hook session-start"}]}],
  "SessionEnd":[{"hooks":[{"type":"command","command":"`+bin+` hook session-end"}]}]}}`)
	found, err := hooksInstalled(dir, bin, "linux")
	must(t, err)
	if !found["SessionStart"] || !found["SessionEnd"] {
		t.Errorf("found %v", found)
	}
}

// Units written by an earlier claude-exchange differ only in their description: no
// problem. A unit with another command is one.
func TestDoctorIgnoresUnitDescriptions(t *testing.T) {
	units := systemdUnits("/home/alex/.local/share/claude-exchange/claude-exchange")
	old := strings.Replace(units[unitSync], "Description=claude-exchange: ", "Description=claude-exchange, as before: ", 1)
	if old == units[unitSync] || !sameUnit(old, units[unitSync]) {
		t.Error("another description counts as another unit")
	}
	if sameUnit(strings.Replace(units[unitSync], "sync --quiet", "sync", 1), units[unitSync]) {
		t.Error("another command goes unnoticed")
	}
}

func TestDoctorSharedSettings(t *testing.T) {
	te := newTestEnv(t)
	for text, want := range map[string]string{
		"":                                       "", // no file
		`{"blocked": ["a", "b"], "skip": ["x"]}`: "exchange.json (2 blocked, 1 skipped, 0 tool sections)",
		`{"skip": ["../x"]}`:                     "PROBLEM",
		`{"skip": [}`:                            "PROBLEM",
	} {
		env := te.load(t)
		if text != "" {
			writeFile(t, env.SharePath(core.SharedFile), text)
		}
		var out bytes.Buffer
		c := &checker{w: &out}
		doctorShared(env, c)
		if !strings.Contains(out.String(), want) || want == "" && out.Len() > 0 || (want == "PROBLEM") != (c.problems == 1) {
			t.Errorf("%s: %q, want %q", text, out.String(), want)
		}
		os.Remove(env.SharePath(core.SharedFile))
	}
}
