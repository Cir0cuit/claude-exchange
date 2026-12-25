package core

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// isolate points every CLAUDE_EXCHANGE_* override into fresh temp dirs and returns the
// share root (with marker) and the home dir.
func isolate(t *testing.T) (share, home string) {
	t.Helper()
	home = t.TempDir()
	share = filepath.Join(t.TempDir(), "claude-exchange")
	if err := os.MkdirAll(share, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(share, MarkerFile), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_EXCHANGE_HOME", home)
	t.Setenv("CLAUDE_EXCHANGE_CONFIG_DIR", filepath.Join(home, "cfg"))
	t.Setenv("CLAUDE_EXCHANGE_STATE_DIR", filepath.Join(home, "state"))
	t.Setenv("CLAUDE_EXCHANGE_SHARE", share)
	t.Setenv("CLAUDE_EXCHANGE_HOST", "testhost")
	t.Setenv("CLAUDE_EXCHANGE_CLAUDE_DIR", filepath.Join(home, "claude"))
	t.Setenv("CLAUDE_EXCHANGE_CLAUDE_JSON", filepath.Join(home, "claude.json"))
	t.Setenv("CLAUDE_EXCHANGE_SCRATCH", filepath.Join(home, "scratch1")+string(os.PathListSeparator)+filepath.Join(home, "scratch2"))
	t.Setenv("CLAUDE_EXCHANGE_NOW", "")
	return share, home
}

func mustLoad(t *testing.T) *Env {
	t.Helper()
	e, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return e
}

func TestLoadOverridesIsolateEverything(t *testing.T) {
	share, home := isolate(t)
	e := mustLoad(t)

	if e.Host != "testhost" || e.ShareRoot != share || e.ShareErr != nil {
		t.Fatalf("host/share = %q/%q (%v)", e.Host, e.ShareRoot, e.ShareErr)
	}
	if !e.Isolated {
		t.Error("CLAUDE_EXCHANGE_HOME set but Isolated is false")
	}
	paths := map[string]string{
		"Home": e.Home, "ConfigDir": e.ConfigDir, "StateDir": e.StateDir,
		"LocalBin": e.LocalBin, "ClaudeDir": e.ClaudeDir, "ClaudeJSON": e.ClaudeJSON,
	}
	for i, s := range e.ScratchDirs {
		paths["Scratch"+string(rune('0'+i))] = s
	}
	if e.LocalBinW != "" {
		paths["LocalBinW"] = e.LocalBinW
	}
	for name, p := range paths {
		if p != home && !InsideDir(home, p) {
			t.Errorf("%s = %q is outside the test home %q", name, p, home)
		}
	}
	if len(e.ScratchDirs) != 2 {
		t.Errorf("ScratchDirs = %v, want 2 entries from CLAUDE_EXCHANGE_SCRATCH", e.ScratchDirs)
	}
}

func TestLoadDefaultsUnderCXHome(t *testing.T) {
	home := t.TempDir()
	for _, k := range []string{"CLAUDE_EXCHANGE_CONFIG_DIR", "CLAUDE_EXCHANGE_STATE_DIR", "CLAUDE_EXCHANGE_SHARE", "CLAUDE_EXCHANGE_HOST", "CLAUDE_EXCHANGE_CLAUDE_DIR", "CLAUDE_EXCHANGE_CLAUDE_JSON", "CLAUDE_EXCHANGE_SCRATCH", "CLAUDE_EXCHANGE_NOW"} {
		t.Setenv(k, "")
	}
	t.Setenv("CLAUDE_EXCHANGE_HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "/should/be/ignored")
	t.Setenv("XDG_CONFIG_HOME", "/should/be/ignored")
	t.Setenv("XDG_STATE_HOME", "/should/be/ignored")
	e := mustLoad(t)
	for name, p := range map[string]string{"config": e.ConfigDir, "state": e.StateDir, "bin": e.LocalBin, "claude": e.ClaudeDir, "claude.json": e.ClaudeJSON, "scratch": e.ScratchDirs[0]} {
		if !InsideDir(home, p) {
			t.Errorf("default %s path %q is not under CLAUDE_EXCHANGE_HOME", name, p)
		}
	}
	if e.ClaudeDir != filepath.Join(home, ".claude") || e.ClaudeJSON != filepath.Join(home, ".claude.json") {
		t.Errorf("claude paths = %q, %q", e.ClaudeDir, e.ClaudeJSON)
	}
	// No CLAUDE_EXCHANGE_SHARE and isolated: mounted partitions are not scanned.
	if e.ShareRoot != "" || !errors.Is(e.ShareErr, ErrShareUnavailable) {
		t.Errorf("share = %q, err = %v; want unavailable", e.ShareRoot, e.ShareErr)
	}
	if !ValidHost(e.Host) {
		t.Errorf("default host %q is not valid", e.Host)
	}
}

func TestConfigFileAndSave(t *testing.T) {
	share, home := isolate(t)
	t.Setenv("CLAUDE_EXCHANGE_HOST", "")
	t.Setenv("CLAUDE_EXCHANGE_CLAUDE_DIR", "")
	t.Setenv("CLAUDE_EXCHANGE_SCRATCH", "")
	e := mustLoad(t)

	e.Config.Host = "debian-root"
	e.Config.ClaudeDir = filepath.Join(home, "other-claude")
	e.Config.ScratchDirs = []string{filepath.Join(home, "s")}
	if err := e.SaveConfig(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(e.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"share_root": "`) {
		t.Errorf("saved config lacks share_root:\n%s", data)
	}

	e2 := mustLoad(t)
	if e2.Host != "debian-root" || e2.ClaudeDir != filepath.Join(home, "other-claude") || e2.ScratchDirs[0] != filepath.Join(home, "s") {
		t.Errorf("config not applied: host=%q claude=%q scratch=%v", e2.Host, e2.ClaudeDir, e2.ScratchDirs)
	}
	if e2.Config.ShareRoot != share {
		t.Errorf("saved share_root = %q, want %q", e2.Config.ShareRoot, share)
	}
	// Overrides beat the config file.
	t.Setenv("CLAUDE_EXCHANGE_HOST", "fedora")
	if e3 := mustLoad(t); e3.Host != "fedora" {
		t.Errorf("CLAUDE_EXCHANGE_HOST did not override the config: %q", e3.Host)
	}
}

func TestLoadErrors(t *testing.T) {
	tests := []struct {
		name, env, val, config string
	}{
		{"bad host", "CLAUDE_EXCHANGE_HOST", "Bad Host", ""},
		{"bad now", "CLAUDE_EXCHANGE_NOW", "yesterday", ""},
		{"bad config", "", "", "{not json"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, home := isolate(t)
			if tt.env != "" {
				t.Setenv(tt.env, tt.val)
			}
			if tt.config != "" {
				os.MkdirAll(filepath.Join(home, "cfg"), 0o755)
				os.WriteFile(filepath.Join(home, "cfg", "config.json"), []byte(tt.config), 0o644)
			}
			if _, err := Load(); err == nil {
				t.Error("Load succeeded, want an error")
			}
		})
	}
}

func TestNow(t *testing.T) {
	isolate(t)
	t.Setenv("CLAUDE_EXCHANGE_NOW", "2026-12-19T10:00:00Z")
	e := mustLoad(t)
	if want := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC); !e.Now().Equal(want) {
		t.Errorf("Now = %v, want %v", e.Now(), want)
	}
	t.Setenv("CLAUDE_EXCHANGE_NOW", "")
	e = mustLoad(t)
	if time.Since(e.Now()) > time.Minute {
		t.Errorf("Now without CLAUDE_EXCHANGE_NOW = %v", e.Now())
	}
}

func TestShareMissing(t *testing.T) {
	isolate(t)
	t.Setenv("CLAUDE_EXCHANGE_SHARE", t.TempDir()) // no marker
	e := mustLoad(t)
	err := e.RequireShare()
	if !errors.Is(err, ErrShareUnavailable) {
		t.Fatalf("RequireShare = %v, want ErrShareUnavailable", err)
	}
	if r := ShareReason(err); !strings.Contains(r, "CLAUDE_EXCHANGE_SHARE") || strings.Contains(r, "\n") {
		t.Errorf("reason = %q", r)
	}
	if err := e.ShareWritable(); !errors.Is(err, ErrShareUnavailable) {
		t.Errorf("ShareWritable = %v", err)
	}
	if _, err := e.Hosts(); !errors.Is(err, ErrShareUnavailable) {
		t.Errorf("Hosts = %v", err)
	}
	if e.HostDir("x") != "" {
		t.Errorf("HostDir without share = %q", e.HostDir("x"))
	}
}

func TestShareWritable(t *testing.T) {
	share, _ := isolate(t)
	e := mustLoad(t)
	if err := e.ShareWritable(); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(share, "hosts", "testhost"))
	if err != nil || len(entries) != 0 {
		t.Errorf("host dir after write test: %v, %v", entries, err)
	}
}

func TestHostsAndPaths(t *testing.T) {
	share, home := isolate(t)
	e := mustLoad(t)
	last := time.Date(2026, 12, 18, 22, 37, 0, 0, time.FixedZone("CET", 3600))
	if err := WriteHostInfo(filepath.Join(e.HostDir("debian"), "host.json"), HostInfo{Host: "debian", OS: "linux", User: "alex", LastSync: last}); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(share, "hosts", "windows"), 0o755) // no host.json
	os.MkdirAll(filepath.Join(share, "hosts", "broken"), 0o755)
	os.WriteFile(filepath.Join(share, "hosts", "broken", "host.json"), []byte("{oops"), 0o644)
	os.MkdirAll(filepath.Join(share, "hosts", "testhost"), 0o755)
	os.WriteFile(filepath.Join(share, "hosts", "stray-file"), nil, 0o644)

	hosts, err := e.Hosts()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, h := range hosts {
		names = append(names, h.Host)
	}
	if got := strings.Join(names, ","); got != "broken,debian,testhost,windows" {
		t.Errorf("Hosts = %s", got)
	}
	if !hosts[1].LastSync.Equal(last) || hosts[1].User != "alex" {
		t.Errorf("debian info = %+v", hosts[1])
	}
	others, err := e.OtherHosts()
	if err != nil || len(others) != 3 {
		t.Errorf("OtherHosts = %v, %v", others, err)
	}
	for _, h := range others {
		if h.Host == "testhost" {
			t.Error("OtherHosts contains this host")
		}
	}

	if e.ClaudeDirOf("testhost") != filepath.Join(home, "claude") {
		t.Errorf("own ClaudeDirOf = %q", e.ClaudeDirOf("testhost"))
	}
	if e.ClaudeDirOf("debian") != filepath.Join(share, "hosts", "debian", "claude") {
		t.Errorf("other ClaudeDirOf = %q", e.ClaudeDirOf("debian"))
	}
	if e.ClaudeJSONOf("testhost") != filepath.Join(home, "claude.json") || e.ClaudeJSONOf("debian") != filepath.Join(share, "hosts", "debian", "claude.json") {
		t.Errorf("ClaudeJSONOf = %q / %q", e.ClaudeJSONOf("testhost"), e.ClaudeJSONOf("debian"))
	}
}

func TestHostInfoRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "h", "host.json")
	in := HostInfo{Host: "windows", OS: "windows", OSPretty: "Windows 11", User: "u", Home: `C:\Users\u`,
		ClaudeDir: `C:\Users\u\.claude`, CxVersion: "1.0", LastChange: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	if err := WriteHostInfo(path, in); err != nil {
		t.Fatal(err)
	}
	out, err := ReadHostInfo(path)
	if err != nil {
		t.Fatal(err)
	}
	if out.Host != in.Host || out.Home != in.Home || !out.LastChange.Equal(in.LastChange) || !out.LastSync.IsZero() {
		t.Errorf("round trip: %+v", out)
	}
	data, _ := os.ReadFile(path)
	for _, key := range []string{`"os_pretty"`, `"claude_dir"`, `"cx_version"`, `"last_sync": ""`} {
		if !strings.Contains(string(data), key) {
			t.Errorf("host.json lacks %s:\n%s", key, data)
		}
	}
	// The seed format written by hand on other hosts.
	seed := `{"host":"debian","os":"linux","os_pretty":"Debian GNU/Linux","last_sync":"2026-12-18T22:37:00+01:00","last_change":"garbage"}`
	os.WriteFile(path, []byte(seed), 0o644)
	out, err = ReadHostInfo(path)
	if err != nil || out.LastSync.IsZero() || !out.LastChange.IsZero() {
		t.Errorf("seed read: %+v, %v", out, err)
	}
}

func TestLocalHostInfo(t *testing.T) {
	isolate(t)
	e := mustLoad(t)
	h := e.LocalHostInfo()
	if h.Host != "testhost" || h.OS != e.OS || h.CxVersion != Version || h.OSPretty == "" {
		t.Errorf("LocalHostInfo = %+v", h)
	}
}

func TestSameInstall(t *testing.T) {
	mine := HostInfo{OS: "linux", OSPretty: "Fedora Linux 45 (KDE Plasma)", User: "u", Hostname: "fedora"}
	for _, tc := range []struct {
		name   string
		theirs HostInfo
		same   bool
	}{
		{"identical", mine, true},
		{"upgraded release", HostInfo{OS: "linux", OSPretty: "Fedora Linux 44", User: "u", Hostname: "fedora"}, true},
		{"seed without details", HostInfo{OS: "linux"}, true},
		{"other OS", HostInfo{OS: "windows", User: "u"}, false},
		{"other user", HostInfo{OS: "linux", User: "root"}, false},
		{"other distribution", HostInfo{OS: "linux", OSPretty: "Debian GNU/Linux 13 (trixie)", User: "u"}, false},
		{"other computer name", HostInfo{OS: "linux", User: "u", Hostname: "debian"}, false},
	} {
		same, reason := SameInstall(tc.theirs, mine)
		if same != tc.same || (same == (reason != "")) {
			t.Errorf("%s: SameInstall = %v, %q; want %v", tc.name, same, reason, tc.same)
		}
	}
	if d := (HostInfo{OS: "linux"}).Describe(); d != "linux" {
		t.Errorf("Describe without user and computer = %q", d)
	}
}

// Two home folders of one user on one computer are two installs.
func TestSameInstallComparesFolders(t *testing.T) {
	top := t.TempDir()
	home, link := filepath.Join(top, "home"), filepath.Join(top, "link")
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if os.Symlink(home, link) != nil {
		link = home // no right to make links on Windows
	}
	for _, tc := range []struct {
		name, system                 string
		home, claude, home2, claude2 string
		reason                       string // "" for the same install
	}{
		{"same", "linux", "/home/u", "/home/u/.claude", "/home/u", "/home/u/.claude", ""},
		{"not cleaned", "linux", "/home/u/", "/home/u/../u/.claude", "/home/u", "/home//u/.claude", ""},
		{"another home", "linux", "/home/u", "/home/u/.claude", "/dev/shm/u", "/dev/shm/u/.claude", "its home folder is /home/u, the one here is /dev/shm/u"},
		{"another Claude folder", "linux", "/home/u", "/home/u/.claude", "/home/u", "/home/u/work", "its Claude folder is /home/u/.claude, the one here is /home/u/work"},
		{"letter case counts", "linux", "/home/u", "", "/home/U", "", "its home folder is /home/u, the one here is /home/U"},
		{"unknown there", "linux", "", "", "/home/u", "/home/u/.claude", ""},
		{"unknown here", "linux", "/home/u", "/home/u/.claude", "", "", ""},
		{"Windows, case and slashes", "windows", `C:\Users\U`, `C:\Users\U\.claude`, `c:/users/u/`, `c:\users\u\.Claude\`, ""},
		{"Windows, another home", "windows", `C:\Users\U`, "", `D:\Users\U`, "", `its home folder is C:\Users\U, the one here is D:\Users\U`},
		{"through a link", runtime.GOOS, link, filepath.Join(link, ".claude"), home, filepath.Join(home, ".claude"), ""},
	} {
		theirs := HostInfo{OS: tc.system, User: "u", Hostname: "pc", Home: tc.home, ClaudeDir: tc.claude}
		mine := HostInfo{OS: tc.system, User: "u", Hostname: "pc", Home: tc.home2, ClaudeDir: tc.claude2}
		if same, reason := SameInstall(theirs, mine); same != (tc.reason == "") || reason != tc.reason {
			t.Errorf("%s: SameInstall = %v, %q", tc.name, same, reason)
		}
	}
}

func TestSaveConfigRecordsClaudeConfigDir(t *testing.T) {
	home := t.TempDir()
	share := filepath.Join(home, "share")
	os.MkdirAll(share, 0o755)
	os.WriteFile(filepath.Join(share, MarkerFile), []byte("1"), 0o644)
	for _, k := range []string{"CLAUDE_EXCHANGE_HOME", "CLAUDE_EXCHANGE_HOST", "CLAUDE_EXCHANGE_CLAUDE_DIR", "CLAUDE_EXCHANGE_CLAUDE_JSON", "CLAUDE_EXCHANGE_SCRATCH", "CLAUDE_EXCHANGE_NOW"} {
		t.Setenv(k, "")
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_EXCHANGE_CONFIG_DIR", filepath.Join(home, "config"))
	t.Setenv("CLAUDE_EXCHANGE_STATE_DIR", filepath.Join(home, "state"))
	t.Setenv("CLAUDE_EXCHANGE_SHARE", share)
	ccd := filepath.Join(home, "elsewhere")
	t.Setenv("CLAUDE_CONFIG_DIR", ccd)

	e := mustLoad(t)
	if !e.ClaudeFromVar || e.ClaudeDir != ccd || e.ClaudeJSON != filepath.Join(ccd, ".claude.json") {
		t.Fatalf("ClaudeFromVar=%v ClaudeDir=%q ClaudeJSON=%q", e.ClaudeFromVar, e.ClaudeDir, e.ClaudeJSON)
	}
	if err := e.SaveConfig(); err != nil {
		t.Fatal(err)
	}
	// A timer or scheduled task does not see CLAUDE_CONFIG_DIR.
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	e2 := mustLoad(t)
	if e2.ClaudeDir != ccd || e2.ClaudeJSON != filepath.Join(ccd, ".claude.json") || e2.ClaudeFromVar {
		t.Errorf("without the variable: ClaudeDir=%q ClaudeJSON=%q FromVar=%v", e2.ClaudeDir, e2.ClaudeJSON, e2.ClaudeFromVar)
	}
}

func TestSuccessor(t *testing.T) {
	_, home := isolate(t)
	e := mustLoad(t)
	write := func(path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	other := filepath.Join(home, "cx")
	for _, p := range append([]string{other, e.LocalBin}, e.FormerBins...) {
		write(p)
	}
	if got := Successor(e.FormerBins[0]); got != e.LocalBin {
		t.Errorf("the former program is followed by %q", got)
	}
	if len(e.FormerBins) > 1 {
		if got := Successor(e.FormerBins[1]); got != e.LocalBinW {
			t.Errorf("the former windowless program is followed by %q", got)
		}
	}
	for _, p := range []string{other, e.LocalBin, filepath.Join(home, "missing")} {
		if got := Successor(p); got != "" {
			t.Errorf("%s is followed by %q", p, got)
		}
	}
}
