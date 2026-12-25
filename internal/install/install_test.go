package install

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// runInstall runs Install with a fake runner and the share binary as the
// running program.
func runInstall(t *testing.T, te *testEnv, f *fakeRunner, opts Options) (string, error) {
	t.Helper()
	opts.run = f.run
	if opts.exe == "" {
		opts.exe = filepath.Join(te.share, "bin", "claude-exchange-linux-amd64")
	}
	if opts.goos == "" {
		opts.goos = "linux"
	}
	var out bytes.Buffer
	err := Install(opts, &out)
	return out.String(), err
}

func writeHostJSON(t *testing.T, te *testEnv, host string, h core.HostInfo) {
	t.Helper()
	must(t, core.WriteHostInfo(filepath.Join(te.share, "hosts", host, "host.json"), h))
}

func TestHostSelection(t *testing.T) {
	tests := []struct {
		name     string
		config   string // host in config.json
		flag     string
		existing map[string]func(core.HostInfo) core.HostInfo
		want     string
		wantErr  string
	}{
		{name: "config name", config: "myhost", want: "myhost"},
		{name: "flag beats config", config: "myhost", flag: "other", want: "other"},
		{name: "invalid flag", flag: "Bad_Name", wantErr: "not valid"},
		{name: "same machine re-installs", config: "myhost",
			existing: map[string]func(core.HostInfo) core.HostInfo{"myhost": func(h core.HostInfo) core.HostInfo { return h }},
			want:     "myhost"},
		{name: "collision with another host refused", config: "myhost",
			existing: map[string]func(core.HostInfo) core.HostInfo{"myhost": func(h core.HostInfo) core.HostInfo {
				h.OS, h.OSPretty = "otheros", "Other OS 11"
				return h
			}},
			wantErr: "already used on the exchange by Other OS 11"},
		{name: "collision with another user refused", config: "myhost",
			existing: map[string]func(core.HostInfo) core.HostInfo{"myhost": func(h core.HostInfo) core.HostInfo {
				h.User = "root"
				return h
			}},
			wantErr: "--host myhost"},
		{name: "collision with another home folder refused", config: "myhost",
			existing: map[string]func(core.HostInfo) core.HostInfo{"myhost": func(h core.HostInfo) core.HostInfo {
				h.Home, h.ClaudeDir = "/home/first", "/home/first/.claude"
				return h
			}},
			wantErr: "(its home folder is /home/first, the one here is "},
		{name: "explicit flag takes over", flag: "myhost",
			existing: map[string]func(core.HostInfo) core.HostInfo{"myhost": func(h core.HostInfo) core.HostInfo {
				h.OS = "windows"
				return h
			}},
			want: "myhost (taken over from "},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			te := newTestEnv(t)
			te.fakeClaude(t)
			if tc.config != "" {
				writeFile(t, filepath.Join(te.configDir, "config.json"), `{"host":"`+tc.config+`"}`)
			}
			for host, mod := range tc.existing {
				h := mod(te.load(t).LocalHostInfo())
				h.Host = host
				writeHostJSON(t, te, host, h)
			}
			out, err := runInstall(t, te, newFakeRunner(), Options{Host: tc.flag, DryRun: true, NoScheduler: true})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			must(t, err)
			if !strings.Contains(out, "host:      "+tc.want) {
				t.Fatalf("want host %s in:\n%s", tc.want, out)
			}
		})
	}
}

func TestHostDefaultFromOS(t *testing.T) {
	te := newTestEnv(t)
	te.fakeClaude(t)
	out, err := runInstall(t, te, newFakeRunner(), Options{DryRun: true, NoScheduler: true})
	must(t, err)
	env := te.load(t) // core's default: os-release ID (+ "-root" for uid 0)
	if !strings.Contains(out, "host:      "+env.Host+"\n") {
		t.Fatalf("want default host %s in:\n%s", env.Host, out)
	}
}

// A host without a name takes the first default name that is free.
func TestDefaultHostNames(t *testing.T) {
	te := newTestEnv(t)
	te.fakeClaude(t)
	env := te.load(t)
	names := env.HostCandidates()
	mine := env.LocalHostInfo()
	other := mine
	other.Hostname = mine.Hostname + "-other"
	picks := func(want string, texts ...string) {
		t.Helper()
		out, err := runInstall(t, te, newFakeRunner(), Options{DryRun: true, NoScheduler: true})
		must(t, err)
		for _, w := range append([]string{"host:      " + want}, texts...) {
			if !strings.Contains(out, w) {
				t.Errorf("no %q in:\n%s", w, out)
			}
		}
	}
	picks(names[0] + "\n")

	writeHostJSON(t, te, names[0], other)
	next := names[0] + "-2"
	if len(names) > 1 {
		next = names[1]
	}
	picks(next+" (the name "+names[0]+" is taken on the exchange by ", "computer "+other.Hostname)

	// An entry that looks the same can be another computer. It is only named.
	for _, name := range names {
		writeHostJSON(t, te, name, mine)
	}
	picks(names[0]+"-2 (", "take it back with: claude-exchange install --host "+names[0]+")")
	writeFile(t, filepath.Join(te.share, "hosts", names[0]+"-2", "claude", "x"), "of a broken transfer")
	picks(names[0] + "-3 (")

	// The mirror id in the manifest is a proof.
	last := names[len(names)-1]
	writeFile(t, filepath.Join(te.share, "hosts", last, core.MirrorIDFile), "aaaa 4\n")
	picks(names[0] + "-3 (")
	writeFile(t, filepath.Join(te.stateDir, core.ManifestFile), `{"mirror_id":"bbbb","earlier_ids":["aaaa"],"files":{}}`)
	picks(last + " (this install is on the exchange already)")
	// So is the config.
	writeFile(t, filepath.Join(te.configDir, "config.json"), `{"host":"`+names[0]+`"}`)
	picks(names[0] + "\n")
}

func TestSystemdUnits(t *testing.T) {
	units := systemdUnits("/home/u/.local/share/claude-exchange/claude-exchange")
	want := map[string][]string{
		unitSync: {"Type=oneshot", "ExecStart=/home/u/.local/share/claude-exchange/claude-exchange sync --quiet",
			"Nice=10", "IOSchedulingClass=idle"},
		unitTimer: {"OnStartupSec=2min", "OnUnitActiveSec=15min", "AccuracySec=1min", "WantedBy=timers.target"},
		unitFinal: {"Type=oneshot", "RemainAfterExit=yes", "ExecStart=/bin/true",
			"ExecStop=/home/u/.local/share/claude-exchange/claude-exchange sync --quiet --wait", "TimeoutStopSec=60", "WantedBy=default.target"},
	}
	for name, lines := range want {
		got := strings.Split(units[name], "\n")
		for _, l := range lines {
			if !contains(got, l) {
				t.Errorf("%s lacks line %q:\n%s", name, l, units[name])
			}
		}
	}
	if len(units) != 3 {
		t.Errorf("want 3 units, got %d", len(units))
	}
	spaced := systemdUnits("/home/a b/claude-exchange")[unitSync]
	if !strings.Contains(spaced, `ExecStart="/home/a b/claude-exchange" sync --quiet`) {
		t.Errorf("path with a space not quoted:\n%s", spaced)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestSchtasksArgs(t *testing.T) {
	got := schtasksCreateArgs(`C:\L\state\schtask.xml`)
	want := []string{"/Create", "/F", "/TN", "ClaudeExchangeSync", "/XML", `C:\L\state\schtask.xml`}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

// The task must also run on battery: schtasks /SC MINUTE would create one
// that runs only on mains power.
func TestTaskXML(t *testing.T) {
	program := `C:\Users\A & B\AppData\Local\claude-exchange\claude-exchangew.exe`
	data := taskXML(program, testNow, false)
	if data[0] != 0xFF || data[1] != 0xFE || len(data)%2 != 0 {
		t.Fatal("not UTF-16LE with a byte order mark")
	}
	u := make([]uint16, 0, len(data)/2-1)
	for i := 2; i < len(data); i += 2 {
		u = append(u, uint16(data[i])|uint16(data[i+1])<<8)
	}
	text := string(utf16.Decode(u))
	var task struct {
		Settings struct {
			DisallowStartIfOnBatteries, StopIfGoingOnBatteries, ExecutionTimeLimit, MultipleInstancesPolicy string
		}
		Triggers struct {
			TimeTrigger struct {
				Repetition struct{ Interval string }
			}
		}
		Actions struct {
			Exec struct{ Command, Arguments string }
		}
	}
	// encoding/xml refuses the UTF-16 declaration; the body is what counts.
	body := text[strings.Index(text, "<Task"):]
	must(t, xml.Unmarshal([]byte(body), &task))
	if task.Settings.DisallowStartIfOnBatteries != "false" || task.Settings.StopIfGoingOnBatteries != "false" ||
		task.Settings.ExecutionTimeLimit != "PT10M" || task.Triggers.TimeTrigger.Repetition.Interval != "PT15M" ||
		task.Actions.Exec.Command != program || task.Actions.Exec.Arguments != "sync --quiet" {
		t.Fatalf("task: %+v", task)
	}
	onBattery, right := taskRunsOnBattery(string(data), program)
	if !onBattery || !right {
		t.Errorf("taskRunsOnBattery(own XML) = %v, %v", onBattery, right)
	}
	if server := strings.ReplaceAll(string(taskXML(program, testNow, true)), "\x00", ""); !strings.Contains(server, "<ExecutionTimeLimit>PT6H<") {
		t.Error("with a server the task has too little time for a slow line")
	}
	if ob, _ := taskRunsOnBattery("<DisallowStartIfOnBatteries>true</DisallowStartIfOnBatteries>", program); ob {
		t.Error("an AC-only task counts as running on battery")
	}
}

func TestMCPArgs(t *testing.T) {
	args := mcpAddArgs(`C:\x\claude-exchange.exe`)
	if strings.Join(args[:5], " ") != "mcp add-json --scope user claude-exchange" {
		t.Fatalf("args %q", args)
	}
	var def map[string]any
	must(t, json.Unmarshal([]byte(args[5]), &def))
	if def["type"] != "stdio" || def["command"] != `C:\x\claude-exchange.exe` || def["args"].([]any)[0] != "mcp" {
		t.Fatalf("definition %s", args[5])
	}
	if got := manualCommand(mcpAddArgs("/a/claude-exchange")); got != `claude mcp add-json --scope user claude-exchange '{"type":"stdio","command":"/a/claude-exchange","args":["mcp"]}'` {
		t.Fatalf("manual command %s", got)
	}
	if got := manualCommand(mcpAddArgs("/home/o'brien/claude-exchange")); !strings.Contains(got, `/home/o'\''brien/claude-exchange`) {
		t.Errorf("manual command with an apostrophe: %s", got)
	}
	env := &core.Env{Home: `C:\Users\A B`, ClaudeDir: `C:\Users\A B\.claude`, LocalBin: `C:\Users\A B\AppData\Local\claude-exchange\claude-exchange.exe`}
	win := manualMCPCommand(env, "windows")
	want := `claude mcp add-json --scope user claude-exchange "{\"type\":\"stdio\",\"command\":\"C:/Users/A B/AppData/Local/claude-exchange/claude-exchange.exe\",\"args\":[\"mcp\"]}"`
	if line, _, _ := strings.Cut(win, "\n"); line != want || !strings.Contains(win, "--%") {
		t.Fatalf("windows manual command:\n%s\nwant first line\n%s", win, want)
	}
}

func TestInstallAndUninstall(t *testing.T) {
	te := newTestEnv(t)
	te.fakeClaude(t)
	writeFile(t, filepath.Join(te.claudeDir, "settings.json"), windowsSettings)
	writeFile(t, filepath.Join(te.claudeDir, "skills", "claude-exchange", "SKILL.md"), skillText("v1"))
	writeFile(t, filepath.Join(te.claudeDir, "skills", "claude-exchange", "stale.md"), "old")
	f := newFakeRunner()
	statusCalled := false
	out, err := runInstall(t, te, f, Options{Status: func(env *core.Env) string {
		statusCalled = true
		return "STATUS TEXT"
	}})
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	t.Logf("install output:\n%s", out)
	env := te.load(t)

	// Config, binary, skill.
	cfg := readFile(t, filepath.Join(te.configDir, "config.json"))
	if !strings.Contains(cfg, `"host": "`+env.Host+`"`) || !strings.Contains(strings.ReplaceAll(cfg, `\\`, `\`), te.share) {
		t.Errorf("config: %s", cfg)
	}
	if readFile(t, env.LocalBin) != "binary v2" {
		t.Error("binary not copied")
	}
	if st, _ := os.Stat(env.LocalBin); runtime.GOOS != "windows" && st.Mode().Perm() != 0o755 {
		t.Errorf("binary mode %v", st.Mode())
	}
	if readFile(t, filepath.Join(te.claudeDir, "skills", "claude-exchange", "ref", "notes.md")) != "notes\n" ||
		fileExists(filepath.Join(te.claudeDir, "skills", "claude-exchange", "stale.md")) {
		t.Error("skill not mirrored exactly")
	}
	// Hooks.
	found, err := hooksInstalled(te.claudeDir, env.LocalBin, "linux")
	must(t, err)
	if !found["SessionStart"] || !found["SessionEnd"] {
		t.Errorf("hooks: %v", found)
	}
	// MCP through the CLI, never by editing .claude.json. Nothing was
	// registered, so nothing is removed.
	if f.called("claude mcp remove") != 0 || f.called("claude mcp add-json --scope user claude-exchange") != 1 {
		t.Errorf("claude calls: %q", f.calls)
	}
	if fileExists(te.claudeJSON) {
		t.Error(".claude.json was written")
	}
	// Scheduler.
	unitDir := filepath.Join(te.home, ".config", "systemd", "user")
	for _, name := range unitOrder {
		if readFile(t, filepath.Join(unitDir, name)) != systemdUnits(env.LocalBin)[name] {
			t.Errorf("unit %s wrong", name)
		}
	}
	if f.called("systemctl --user daemon-reload") != 1 || f.called("systemctl --user enable --now "+unitTimer+" "+unitFinal) != 1 {
		t.Errorf("systemctl calls: %q", f.calls)
	}
	// First sync ran and status was printed.
	if !fileExists(filepath.Join(te.share, "hosts", env.Host, "host.json")) {
		t.Error("no first sync")
	}
	if !statusCalled || !strings.Contains(out, "STATUS TEXT") {
		t.Error("status not printed")
	}

	// Second install: idempotent.
	settingsBefore := readFile(t, filepath.Join(te.claudeDir, "settings.json"))
	f2 := newFakeRunner()
	out2, err := runInstall(t, te, f2, Options{})
	if err != nil {
		t.Fatalf("second install: %v\n%s", err, out2)
	}
	if readFile(t, filepath.Join(te.claudeDir, "settings.json")) != settingsBefore {
		t.Error("second install changed settings.json")
	}
	for _, want := range []string{"config unchanged", "up to date", "already in"} {
		if !strings.Contains(strings.ReplaceAll(out2, filepath.Join(te.configDir, "config.json")+" ", "config "), want) {
			t.Errorf("second install output lacks %q:\n%s", want, out2)
		}
	}
	if f2.called("systemctl --user daemon-reload") != 0 {
		t.Error("daemon-reload without unit changes")
	}

	// Doctor is happy once .claude.json has the server (as the CLI would write it).
	writeFile(t, te.claudeJSON, `{"mcpServers":{"claude-exchange":{"type":"stdio","command":"`+filepath.ToSlash(env.LocalBin)+`","args":["mcp"]}}}`)
	var doc bytes.Buffer
	if err := doctor(te.load(t), &doc, newFakeRunner().run, "linux"); err != nil {
		t.Fatalf("doctor after install: %v\n%s", err, doc.String())
	}

	// Uninstall.
	f3 := newFakeRunner()
	var uout bytes.Buffer
	opts := Options{run: f3.run, exe: env.LocalBin, goos: "linux"}
	if err := Uninstall(opts, &uout); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, uout.String())
	}
	t.Logf("uninstall output:\n%s", uout.String())
	if readFile(t, filepath.Join(te.claudeDir, "settings.json")) != windowsSettings {
		t.Error("uninstall did not restore settings.json")
	}
	for _, want := range []string{"the exchange " + te.share, "the settings " + te.configDir, "settings.json" + backupMark} {
		if !strings.Contains(uout.String(), want) {
			t.Errorf("the output does not name what stays: %q", want)
		}
	}
	for _, p := range []string{env.LocalBin, filepath.Join(te.claudeDir, "skills", "claude-exchange"), filepath.Join(unitDir, unitTimer)} {
		if fileExists(p) {
			t.Errorf("%s still there", p)
		}
	}
	if !fileExists(filepath.Join(te.configDir, "config.json")) || !fileExists(filepath.Join(te.share, core.MarkerFile)) {
		t.Error("uninstall removed config or share")
	}
	if f3.called("claude mcp remove --scope user claude-exchange") != 1 || f3.called("systemctl --user disable --now") != 1 {
		t.Errorf("uninstall calls: %q", f3.calls)
	}

	// Doctor now reports problems.
	doc.Reset()
	if err := doctor(te.load(t), &doc, newFakeRunner().run, "linux"); err == nil {
		t.Fatalf("doctor found nothing after uninstall:\n%s", doc.String())
	}
	t.Logf("doctor after uninstall:\n%s", doc.String())
}

func TestInstallDryRunWritesNothing(t *testing.T) {
	te := newTestEnv(t)
	te.fakeClaude(t)
	writeFile(t, filepath.Join(te.claudeDir, "settings.json"), linuxSettings)
	f := newFakeRunner()
	out, err := runInstall(t, te, f, Options{DryRun: true})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if readFile(t, filepath.Join(te.claudeDir, "settings.json")) != linuxSettings {
		t.Error("settings changed")
	}
	for _, p := range []string{te.configDir, filepath.Join(te.home, ".local"), filepath.Join(te.claudeDir, "skills"), filepath.Join(te.share, "hosts")} {
		if fileExists(p) {
			t.Errorf("%s created by a dry run", p)
		}
	}
	for _, c := range f.calls {
		if !strings.HasPrefix(c, "systemctl --user show-environment") {
			t.Errorf("dry run ran %q", c)
		}
	}
	if !strings.Contains(out, "would ") {
		t.Errorf("output:\n%s", out)
	}
}

func TestInstallWithoutClaudeCLI(t *testing.T) {
	te := newTestEnv(t)
	f := newFakeRunner()
	out, err := runInstall(t, te, f, Options{NoScheduler: true})
	if err == nil || !strings.Contains(err.Error(), "mcp") {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(out, "claude mcp add-json --scope user claude-exchange '{") {
		t.Errorf("no manual command:\n%s", out)
	}
	if f.called("claude") != 0 || f.called("systemctl") != 0 {
		t.Errorf("calls: %q", f.calls)
	}
}

func TestInstallSchedulerUnavailable(t *testing.T) {
	te := newTestEnv(t)
	te.fakeClaude(t)
	f := newFakeRunner()
	f.fail["systemctl --user show-environment"] = true
	out, err := runInstall(t, te, f, Options{})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "not available") || fileExists(filepath.Join(te.home, ".config", "systemd")) {
		t.Errorf("output:\n%s", out)
	}
}

func TestInstallWindowsScheduler(t *testing.T) {
	te := newTestEnv(t)
	te.fakeClaude(t)
	f := newFakeRunner()
	f.fail["schtasks /Query"] = true // no such task yet
	env := te.load(t)
	// On Linux core leaves LocalBinW empty; the Windows branch still builds
	// its schtasks call from it.
	in := &installer{opts: Options{}, w: &bytes.Buffer{}, env: env, run: f.run, goos: "windows"}
	env.LocalBinW = `C:\L\claude-exchange\claude-exchangew.exe`
	in.installScheduler()
	xmlPath := filepath.Join(env.StateDir, "schtask.xml")
	if len(f.calls) != 2 || f.calls[0] != "schtasks /Query /TN ClaudeExchangeSync /XML" || f.calls[1] != "schtasks /Create /F /TN ClaudeExchangeSync /XML "+xmlPath {
		t.Fatalf("calls %q", f.calls)
	}
	if fileExists(xmlPath) {
		t.Error("the task XML was left in the state dir")
	}
}

func TestInstallFromLocalCopyFindsShare(t *testing.T) {
	te := newTestEnv(t)
	te.fakeClaude(t)
	// Not under the share: falls back to the share the environment found.
	exe := filepath.Join(t.TempDir(), "claude-exchange")
	writeFile(t, exe, "local build")
	out, err := runInstall(t, te, newFakeRunner(), Options{exe: exe, NoScheduler: true})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "exchange:  "+te.share) {
		t.Errorf("output:\n%s", out)
	}
	// A --share without a marker is refused.
	_, err = runInstall(t, te, newFakeRunner(), Options{Share: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), core.MarkerFile) {
		t.Errorf("err = %v", err)
	}
}

func TestCloseMount(t *testing.T) {
	if got := closeMount("/mnt/My Disk", "UUID=x /mnt/My\\040Disk ntfs3 umask=077 0 0"); !strings.HasSuffix(got, "chmod 700 '/mnt/My Disk'") {
		t.Errorf("ntfs3: %q", got)
	}
	if got := closeMount("/mnt/x", "UUID=x /mnt/x exfat umask=077 0 0"); got != "" {
		t.Errorf("exfat: %q", got)
	}
}

func TestFstabSuggestion(t *testing.T) {
	mounts := "/dev/sda1 / btrfs rw 0 0\ntmpfs /tmp tmpfs rw 0 0\n/dev/sda3 /mnt/exchange ntfs3 rw,uid=1000 0 0\n/dev/sdb1 /media/My\\040Disk exfat rw 0 0\n" +
		"//nas/data /mnt/smb cifs rw 0 0\nnas:/data /mnt/nfs nfs4 rw 0 0\nalex@nas:/data /mnt/ssh fuse.sshfs rw 0 0\n"
	uuid := func(dev string) string {
		if dev == "/dev/sda3" {
			return "ABCD1234"
		}
		return ""
	}
	tests := []struct {
		share, fstab, wantDir, wantLine string
	}{
		{"/mnt/exchange/claude-exchange", "UUID=x / btrfs defaults 0 0\n", "/mnt/exchange",
			"UUID=ABCD1234 /mnt/exchange ntfs3 uid=1000,gid=1000,umask=077,windows_names,noatime,nofail,x-systemd.before=user@1000.service,x-systemd.device-timeout=15s 0 0"},
		{"/mnt/exchange/claude-exchange", "# c\nUUID=ABCD1234 /mnt/exchange ntfs3 rw 0 0\n", "/mnt/exchange", ""},
		{"/media/My Disk/claude-exchange", "", "/media/My Disk",
			`/dev/sdb1 /media/My\040Disk exfat uid=1000,gid=1000,umask=077,noatime,nofail,x-systemd.before=user@1000.service,x-systemd.device-timeout=15s 0 0`},
		{"/home/u/claude-exchange", "", "", ""},
		{"/tmp/x/claude-exchange", "", "", ""},
		{"/mnt/smb/claude-exchange", "", "", ""},
		{"/mnt/nfs/claude-exchange", "nas:/data /mnt/nfs nfs4 rw 0 0\n", "", ""},
		{"/mnt/ssh/claude-exchange", "", "", ""},
	}
	for _, tc := range tests {
		dir, line := fstabSuggestion(tc.share, mounts, tc.fstab, uuid, 1000, 1000)
		if dir != tc.wantDir || line != tc.wantLine {
			t.Errorf("%s: got (%q, %q), want (%q, %q)", tc.share, dir, line, tc.wantDir, tc.wantLine)
		}
	}
}
