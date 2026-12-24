package items

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/core/ojson"
)

// fakeProber plays the file system of another machine.
type fakeProber struct {
	dirs  map[string]bool
	files map[string]bool
	globs map[string][]string
	calls []string
}

func (p *fakeProber) DirExists(path string) bool {
	p.calls = append(p.calls, "dir "+path)
	return p.dirs[path]
}

func (p *fakeProber) Exists(path string) bool {
	p.calls = append(p.calls, "exists "+path)
	return p.files[path] || p.dirs[path]
}

func (p *fakeProber) Glob(pattern string) []string {
	p.calls = append(p.calls, "glob "+pattern)
	return p.globs[pattern]
}

func set(names ...string) map[string]bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	return m
}

func mustJSON(t *testing.T, s string) any {
	t.Helper()
	v, err := ojson.Parse([]byte(s))
	if err != nil {
		t.Fatalf("bad test JSON %s: %v", s, err)
	}
	return v
}

// One line per marker; each line holds exactly one.
var (
	winLines = []string{
		`Open C:\Tools\notes to start.`,      // W1 drive path
		`Run it from PowerShell as admin.`,   // W2
		`Then cmd /c dir shows the result.`,  // W3
		`Double-click setup.msi first.`,      // W4
		`Copies go to %APPDATA% by default.`, // W5
		`Set $env:TEMP before the run.`,      // W6
	}
	unixLines = []string{
		`Binaries live in /usr/local/bin and nowhere else.`, // U1
		`Notes are kept in ~/notes for later.`,              // U2
		`It reads $HOME to find the profile.`,               // U3
		`Start with build.sh to compile.`,                   // U4
		`Use sudo only for the last step.`,                  // U5 word
		"#!/bin/sh",                                         // U5 line start
	}
)

// markerText builds a text shaped like a SKILL.md with exactly win Windows
// markers and unix Unix markers.
func markerText(win, unix int) string {
	var sb strings.Builder
	sb.WriteString("---\nname: demo\ndescription: A demo skill\n---\n# Demo\n\nPlain words that mark nothing: file names, https://example.com/opt/x and 90 % of the rest.\n")
	for i := 0; i < win; i++ {
		sb.WriteString(winLines[i%len(winLines)] + "\n")
	}
	for i := 0; i < unix; i++ {
		sb.WriteString(unixLines[i%len(unixLines)] + "\n")
	}
	return sb.String()
}

func TestForeignCountsOnSkillShapes(t *testing.T) {
	// The shapes of skill the rules have to tell apart: a mixed one
	// that works on both, two made for Windows, one balanced.
	for _, tt := range []struct{ win, unix int }{{12, 26}, {19, 0}, {4, 0}, {3, 3}, {0, 0}} {
		text := markerText(tt.win, tt.unix)
		if f, n := foreignCounts("linux", text); f != tt.win || n != tt.unix {
			t.Errorf("on linux, %d/%d text: foreign %d native %d", tt.win, tt.unix, f, n)
		}
		if f, n := foreignCounts("windows", text); f != tt.unix || n != tt.win {
			t.Errorf("on windows, %d/%d text: foreign %d native %d", tt.win, tt.unix, f, n)
		}
		// CRLF line ends, as a Windows checkout has them, change nothing.
		if f, n := foreignCounts("linux", strings.ReplaceAll(text, "\n", "\r\n")); f != tt.win || n != tt.unix {
			t.Errorf("CRLF %d/%d text: foreign %d native %d", tt.win, tt.unix, f, n)
		}
	}
}

// The two quick questions the rules ask give the answers the full counts
// give, and stop counting as soon as the answer is known.
func TestForeignOnlyAndAny(t *testing.T) {
	for _, tt := range []struct{ win, unix int }{{12, 26}, {19, 0}, {4, 0}, {3, 0}, {2, 0}, {3, 3}, {3, 1}, {0, 0}, {0, 5}, {1, 0}} {
		text := markerText(tt.win, tt.unix)
		for _, selfOS := range []string{"linux", "windows"} {
			foreign, native := foreignCounts(selfOS, text)
			if got, want := foreignOnly(selfOS, text), foreign >= 3 && native == 0; got != want {
				t.Errorf("on %s, %d/%d text: foreignOnly = %v, counts say %v", selfOS, tt.win, tt.unix, got, want)
			}
			if got, want := foreignAny(selfOS, text), foreign > 0; got != want {
				t.Errorf("on %s, %d/%d text: foreignAny = %v, counts say %v", selfOS, tt.win, tt.unix, got, want)
			}
		}
	}
	long := strings.Repeat(winLines[0]+"\n", 500)
	if n := countMarkers(winMarkers, long, 3); n != 3 {
		t.Errorf("counting to 3 gave %d", n)
	}
	if n := countMarkers(winMarkers, long, 0); n != 500 {
		t.Errorf("counting all gave %d", n)
	}
	// Upper case is found by the markers that ignore case.
	if w, _ := foreignCounts("linux", "Run POWERSHELL.EXE, then SETUP.MSI and CMD /C dir; see BUILD.SH"); w != 4 {
		t.Errorf("upper case: %d windows markers, want 4 (the program, its ending, the installer, cmd /c)", w)
	}
	if _, u := foreignCounts("linux", "see BUILD.SH"); u != 1 {
		t.Errorf("upper case: %d unix markers, want 1", u)
	}
}

func TestMarkers(t *testing.T) {
	for _, tt := range []struct {
		text      string
		win, unix int
	}{
		{`C:\Users\wu\x`, 1, 0},
		{`d:/data/x`, 1, 0},
		{`https://example.com/opt/x and http://localhost:1/home/`, 0, 0}, // URLs are not paths
		{`pwsh -NoProfile -File run.ps1`, 2, 0},
		{`powershell.exe`, 2, 0}, // the program name and its .exe ending
		{`cmd.exe /c build.bat`, 3, 0},
		{`the cmd key`, 0, 0},
		{`tool.dll, tool.psm1 and tool.cmd`, 3, 0},
		{`%USERPROFILE%\x and 50% of 20%`, 1, 0},
		{`$env:LOCALAPPDATA`, 1, 0},
		{`/home/u/x and /etc/hosts`, 0, 2},
		{`cd ~/work; ls "~/a" '~/b' (~/c) x=~/d p:~/e ` + "`~/f`", 0, 7},
		{`a~/b and http://x/~/y`, 0, 0},
		{`$HOME/x ${HOME}/y $HOMEWORK`, 0, 2},
		{`run install.sh then ./deploy.sh`, 0, 2},
		{`a shell and file.shx`, 0, 0},
		{`sudo systemctl restart x; apt-get install y; dnf, pacman, xdg-open`, 0, 6},
		{"#!/usr/bin/env python3\nprint(1)\n# not #!/ here", 0, 2}, // the line start and /usr/
		{`nothing special here`, 0, 0},
	} {
		if w, u := foreignCounts("linux", tt.text); w != tt.win || u != tt.unix {
			t.Errorf("%q: windows markers %d, unix markers %d; want %d, %d", tt.text, w, u, tt.win, tt.unix)
		}
	}
}

func TestForeignJSON(t *testing.T) {
	for _, tt := range []struct {
		name           string
		json           string
		linux, windows bool
	}{
		{"hook running PowerShell", `{"matcher": "x", "hooks": [{"type": "command", "command": "pwsh -NoProfile -File ensure.ps1 -Name a"}]}`, true, false},
		{"hook with a drive path", `{"hooks": [{"type": "command", "command": "python -X utf8 \"C:/Users/wu/.claude/skills/gauge/gate.py\""}]}`, true, false},
		{"hook with a quoted .exe", `{"hooks": [{"type": "command", "command": "\"tools/claude-exchange.exe\" hook session-start"}]}`, true, false},
		{"hook with a home path", `{"hooks": [{"type": "command", "command": "python3 /home/u/.claude/skills/gauge/gate.py"}]}`, false, true},
		{"hook that runs anywhere", `{"matcher": "Bash", "hooks": [{"type": "command", "command": "histlog hook claude-code"}]}`, false, false},
		{"MCP through cmd /c", `{"command": "run-mcp", "args": ["--", "cmd", "/c", "npx", "mcp-x"]}`, true, false},
		{"MCP command line in one string", `{"command": "cmd /c npx mcp-x"}`, true, false},
		{"MCP with a .cmd launcher", `{"command": "npx.cmd", "args": ["-y", "server"]}`, true, false},
		{"MCP that runs anywhere", `{"command": "npx", "args": ["-y", "server"]}`, false, false},
		{"cmd without /c is a word", `{"command": "tool", "args": ["cmd", "status"]}`, false, false},
		{"drive path in env", `{"command": "tool", "env": {"DATA": "D:\\data"}}`, true, false},
		{"unix path in args", `{"command": "npx", "args": ["--executable-path", "/opt/browser/bin"]}`, false, true},
		{"URL is not a path", `{"type": "sse", "url": "https://example.com/opt/x"}`, false, false},
		{"plain value", `"dark"`, false, false},
		{"list of names", `["a", "b"]`, false, false},
	} {
		v := mustJSON(t, tt.json)
		if got := foreignJSON("linux", v); got != tt.linux {
			t.Errorf("%s: seen from linux = %v, want %v", tt.name, got, tt.linux)
		}
		if got := foreignJSON("windows", v); got != tt.windows {
			t.Errorf("%s: seen from windows = %v, want %v", tt.name, got, tt.windows)
		}
	}
}

func TestRunsWindowsPrograms(t *testing.T) {
	for def, want := range map[string]bool{
		`{"command": "run-mcp", "args": ["--", "cmd", "/c", "npx", "mcp-x"]}`: true,
		`{"command": "powershell", "args": ["-File", "x"]}`:                   true,
		`{"command": "C:\\Tools\\PWSH.EXE"}`:                                  true,
		`{"command": "run.bat"}`:                                              true,
		`{"command": "tool", "args": ["mod.psm1"]}`:                           true,
		`{"command": "npx", "args": ["-y", "server"]}`:                        false,
		`{"type": "sse", "url": "http://localhost:1/sse"}`:                    false,
		`"not an object"`: false,
	} {
		if got := runsWindowsPrograms(mustJSON(t, def)); got != want {
			t.Errorf("%s = %v, want %v", def, got, want)
		}
	}
}

func hookJSON(matcher, command, extra string) string {
	m := ""
	if matcher != "\x00" {
		m = `"matcher": "` + matcher + `", `
	}
	return `{` + m + `"hooks": [{"type": "command", "command": ` + command + extra + `}]}`
}

func TestHookKey(t *testing.T) {
	key := func(event, js string) string { return hookKey(event, mustJSON(t, js)) }

	// The same script, installed on Windows and on Linux.
	win := key("PreToolUse", hookJSON("*", `"python -X utf8 \"C:/Users/wu/.claude/skills/gauge/scripts/gate.py\" check"`, `, "timeout": 600`))
	lin := key("PreToolUse", hookJSON("*", `"python3 /home/u/.claude/skills/gauge/scripts/gate.py check"`, `, "timeout": 30`))
	if win != lin {
		t.Errorf("same script on two OSes gives two keys:\n%q\n%q", win, lin)
	}
	if !strings.Contains(lin, "skills/gauge/scripts/gate.py check") || strings.Contains(lin, "/home/u") || strings.Contains(lin, "timeout") {
		t.Errorf("key = %q", lin)
	}
	// Backslashes, $HOME and ~ name the same file.
	back := key("PreToolUse", hookJSON("*", `"py C:\\Users\\wu\\.claude\\skills\\gauge\\scripts\\gate.py check"`, ""))
	home := key("PreToolUse", hookJSON("*", `"bash \"$HOME/.claude/skills/gauge/scripts/gate.py\"   check"`, ""))
	tilde := key("PreToolUse", hookJSON("*", `"~/.claude/skills/gauge/scripts/gate.py check"`, ""))
	if back != lin || home != lin || tilde != lin {
		t.Errorf("keys differ:\n%q\n%q\n%q\nwant %q", back, home, tilde, lin)
	}

	// Another event, matcher, script or argument is another hook.
	for name, other := range map[string]string{
		"event":    key("PostToolUse", hookJSON("*", `"python3 /home/u/.claude/skills/gauge/scripts/gate.py check"`, "")),
		"matcher":  key("PreToolUse", hookJSON("Bash", `"python3 /home/u/.claude/skills/gauge/scripts/gate.py check"`, "")),
		"script":   key("PreToolUse", hookJSON("*", `"python3 /home/u/.claude/skills/gauge/scripts/other.py check"`, "")),
		"argument": key("PreToolUse", hookJSON("*", `"python3 /home/u/.claude/skills/gauge/scripts/gate.py save"`, "")),
	} {
		if other == lin {
			t.Errorf("a hook with another %s has the same key", name)
		}
	}

	// Without a path under .claude, the command itself is the key, with its
	// white space normalised; a missing matcher is an empty one.
	a := key("PreToolUse", hookJSON("Bash", `"histlog  hook\tclaude-code"`, ""))
	b := key("PreToolUse", hookJSON("Bash", `"histlog hook claude-code"`, `, "timeout": 5`))
	if a != b {
		t.Errorf("white space or timeout changed the key: %q, %q", a, b)
	}
	if key("SessionStart", hookJSON("\x00", `"tool start"`, "")) != key("SessionStart", hookJSON("", `"tool start"`, "")) {
		t.Error("a missing matcher and an empty one give two keys")
	}
	if key("PreToolUse", hookJSON("Bash", `"histlog hook other"`, "")) == a {
		t.Error("another command has the same key")
	}

	// Two commands in one entry both count, in order.
	two := key("Stop", `{"hooks": [{"type": "command", "command": "a"}, {"type": "command", "command": "b"}]}`)
	if two == key("Stop", `{"hooks": [{"type": "command", "command": "a"}]}`) || two == key("Stop", `{"hooks": [{"type": "command", "command": "b"}, {"type": "command", "command": "a"}]}`) {
		t.Errorf("two-command key = %q", two)
	}
	// Odd shapes still give a stable key.
	if key("Stop", `"text"`) != key("Stop", `"text"`) || key("Stop", `"text"`) == key("Stop", `"other"`) {
		t.Error("key of a value that is not an object is not stable")
	}
	if key("Stop", `{"hooks": [{"type": "prompt", "prompt": "check", "timeout": 3}]}`) != key("Stop", `{"hooks": [{"timeout": 9, "prompt": "check", "type": "prompt"}]}`) {
		t.Error("a hook without a command: key order or timeout changed the key")
	}
}

func TestHomeRefs(t *testing.T) {
	text := strings.Join([]string{
		`Data is in C:\Users\wu\proj\data and in "C:\\Users\\wu\\store\\db.json".`,
		`Also C:/Users/wu/mixed/x, /home/u/work/file, /Users/mac/code/x and /root/tools/run.`,
		`Again C:\Users\wu\proj\other (named once).`,
		// None of these count:
		`C:\Users\<you>\nowhere\x, C:\Users\wu\Downloads\f.zip, C:\Users\wu\AppData\Local\x,`,
		`C:\Users\wu\.claude\skills\x, ~/tilde/x, $HOME/var/x, %USERPROFILE%\prof\x,`,
		`https://example.com/home/u/web/x, C:\Users\wu\leaf (no folder below it), /home/u/.config/x.`,
	}, "\n")
	want := []string{"wu/proj", "wu/store", "wu/mixed", "u/work", "mac/code", "root/tools"}
	if got := homeRefs(text); !reflect.DeepEqual(got, want) {
		t.Errorf("homeRefs = %v, want %v", got, want)
	}
	if got := homeRefs("no paths at all"); got != nil {
		t.Errorf("homeRefs of plain text = %v", got)
	}
	// Placeholder users are kept as written; who counts is decided later.
	if got := homeRefs(`C:\Users\username\proj\x and /home/user/scripts/x`); !reflect.DeepEqual(got, []string{"username/proj", "user/scripts"}) {
		t.Errorf("placeholder users = %v", got)
	}
	var many strings.Builder
	for i := 0; i < 30; i++ {
		many.WriteString("/home/u/dir" + strings.Repeat("x", i) + "/f\n")
	}
	if got := homeRefs(many.String()); len(got) != maxHomeRefs || got[0] != "u/dir" {
		t.Errorf("%d references kept, want %d", len(got), maxHomeRefs)
	}
}

func TestMissingHomeFolders(t *testing.T) {
	refs := []string{"wu/proj", "wu/there", "username/template", "WU/Caps", "user/scripts", "wu/proj"}
	windows := core.HostInfo{Host: "windows", OS: "windows", User: "wu", Home: `C:\Users\wu`}

	// This host is Linux; the skill comes from Windows.
	probe := &fakeProber{dirs: set("/home/u/there")}
	ctx := &triageCtx{selfOS: "linux", home: "/home/u", probe: probe}
	if got := missingHomeFolders(ctx, refs, windows); !reflect.DeepEqual(got, []string{"Caps", "proj"}) {
		t.Errorf("missing = %v, want [Caps proj] (placeholder users ignored, existing folder not named)", got)
	}
	if !reflect.DeepEqual(probe.calls, []string{"dir /home/u/proj", "dir /home/u/there", "dir /home/u/Caps"}) {
		t.Errorf("probes = %v", probe.calls)
	}

	// Playing Windows: the skill comes from Linux and its folder is here.
	probe = &fakeProber{dirs: set(`C:\Users\wu\work`)}
	ctx = &triageCtx{selfOS: "windows", home: `C:\Users\wu`, probe: probe}
	linux := core.HostInfo{Host: "fedora", OS: "linux", User: "u", Home: "/home/u"}
	if got := missingHomeFolders(ctx, []string{"u/work", "u/lab"}, linux); !reflect.DeepEqual(got, []string{"lab"}) {
		t.Errorf("on windows: missing = %v, want [lab]", got)
	}

	// A second Linux user: only the name of the home folder is known.
	probe = &fakeProber{}
	ctx = &triageCtx{selfOS: "linux", home: "/home/u", probe: probe}
	if got := missingHomeFolders(ctx, []string{"other/lab", "u/mine"}, core.HostInfo{Host: "x", Home: "/home/other/"}); !reflect.DeepEqual(got, []string{"lab"}) {
		t.Errorf("home-only source: missing = %v, want [lab]", got)
	}
	// root's folders are named /root/<folder>/.
	if got := missingHomeFolders(ctx, []string{"root/tools"}, core.HostInfo{Host: "fedora-root", User: "root", Home: "/root"}); !reflect.DeepEqual(got, []string{"tools"}) {
		t.Errorf("root source: missing = %v", got)
	}
	// Nothing is known about the source: the rule is skipped.
	probe.calls = nil
	if got := missingHomeFolders(ctx, refs, core.HostInfo{Host: "seed"}); got != nil || len(probe.calls) != 0 {
		t.Errorf("unknown source: missing = %v, probes = %v", got, probe.calls)
	}
}

func TestMissingAbsPath(t *testing.T) {
	fedora := core.HostInfo{Host: "fedora", OS: "linux", User: "u", Home: "/home/u"}
	def := mustJSON(t, `{
  "command": "/home/u/tool/.venv/bin/python",
  "args": ["-m", "server", "--db=/var/lib/tool/x.db", "/c", "https://example.com/opt/x"],
  "env": {"PATH": "/usr/bin:/opt/thing/bin", "MODE": "fast"}
}`)
	all := set("/home/u/tool/.venv/bin/python", "/var/lib/tool/x.db", "/usr/bin", "/opt/thing/bin")
	ctx := func(files map[string]bool) *triageCtx {
		return &triageCtx{selfOS: "linux", home: "/home/u", probe: &fakeProber{files: files}}
	}
	if got := missingAbsPath(ctx(all), def, fedora); got != "" {
		t.Errorf("everything exists, yet missing = %q", got)
	}
	for _, missing := range []string{"/home/u/tool/.venv/bin/python", "/var/lib/tool/x.db", "/opt/thing/bin"} {
		files := set()
		for p := range all {
			files[p] = p != missing
		}
		if got := missingAbsPath(ctx(files), def, fedora); got != missing {
			t.Errorf("without %s: missing = %q", missing, got)
		}
	}
	// The first one in the order of the definition is named.
	if got := missingAbsPath(ctx(set()), def, fedora); got != "/home/u/tool/.venv/bin/python" {
		t.Errorf("nothing exists: missing = %q", got)
	}

	// Another user's home is mapped to this home before looking.
	root := core.HostInfo{Host: "fedora-root", OS: "linux", User: "root", Home: "/root"}
	rootDef := mustJSON(t, `{"command": "/root/tool/run", "args": ["/rootfs/x/y"]}`)
	probe := &fakeProber{files: set("/home/u/tool/run", "/rootfs/x/y")}
	if got := missingAbsPath(&triageCtx{selfOS: "linux", home: "/home/u", probe: probe}, rootDef, root); got != "" {
		t.Errorf("mapped home: missing = %q (probes %v)", got, probe.calls)
	}
	if got := missingAbsPath(ctx(set("/rootfs/x/y")), rootDef, root); got != "/home/u/tool/run" {
		t.Errorf("mapped home, file absent: missing = %q", got)
	}

	// A definition written for the other OS names no path of this OS's form.
	winDef := mustJSON(t, `{"command": "C:\\Tools\\tool.exe", "args": ["/c", "D:/data/x"]}`)
	if got := missingAbsPath(ctx(set()), winDef, core.HostInfo{Host: "windows", OS: "windows", Home: `C:\Users\wu`}); got != "" {
		t.Errorf("windows definition seen from linux: missing = %q", got)
	}
	// Playing Windows: drive paths are looked up, the source home is mapped.
	wctx := &triageCtx{selfOS: "windows", home: `C:\Users\me`, probe: &fakeProber{files: set(`C:\Tools\tool.exe`)}}
	wsrc := core.HostInfo{Host: "other", OS: "windows", Home: `C:\Users\wu`}
	if got := missingAbsPath(wctx, mustJSON(t, `{"command": "C:\\Tools\\tool.exe", "args": ["--data=c:/users/wu/data/x"]}`), wsrc); got != `C:\Users\me/data/x` {
		t.Errorf("on windows: missing = %q", got)
	}
	if got := missingAbsPath(wctx, mustJSON(t, `{"command": "/usr/bin/tool"}`), wsrc); got != "" {
		t.Errorf("unix path seen from windows: missing = %q", got)
	}
}

func TestMemoProberAsksOnce(t *testing.T) {
	inner := &fakeProber{dirs: set("/a"), files: set("/f"), globs: map[string][]string{"/p/*": {"/p/x"}}}
	m := newMemoProber(inner)
	for i := 0; i < 3; i++ {
		if !m.DirExists("/a") || m.DirExists("/b") || !m.Exists("/f") || m.Exists("/g") {
			t.Fatal("wrong answer")
		}
		if got := m.Glob("/p/*"); !reflect.DeepEqual(got, []string{"/p/x"}) {
			t.Fatalf("glob = %v", got)
		}
	}
	if len(inner.calls) != 5 {
		t.Errorf("the file system was asked %d times, want 5: %v", len(inner.calls), inner.calls)
	}
}

func TestOSProber(t *testing.T) {
	f := newFixture(t)
	f.local("plugins/synced/a/b/skills/demo/SKILL.md", "x")
	ctx := newTriageCtx(f.env)
	if ctx.selfOS != f.env.OS || ctx.home != f.env.Home {
		t.Errorf("context = %+v", ctx)
	}
	file := joinPath(f.env.OS, f.claude, "plugins", "synced", "a", "b", "skills", "demo", "SKILL.md")
	if !ctx.probe.Exists(file) || ctx.probe.DirExists(file) || !ctx.probe.DirExists(f.claude) || ctx.probe.Exists(file+".none") {
		t.Error("the real file system is not read correctly")
	}
	if got := ctx.probe.Glob(joinPath(f.env.OS, f.claude, "plugins", "synced", "*", "*", "skills", "demo", "SKILL.md")); len(got) != 1 {
		t.Errorf("glob = %v", got)
	}
}

func TestCompareVersions(t *testing.T) {
	for _, tt := range []struct {
		a, b string
		cmp  int
		ok   bool
	}{
		{"1.4.113", "1.4.102", 1, true},
		{"1.4.102", "1.4.131", -1, true},
		{"0.9.9", "0.9.10", -1, true}, // by number, not by letter
		{"1.2", "1.2.0", 0, true},
		{"1.2", "1.2.1", -1, true},
		{"v2.0", "1.9", 1, true},
		{"49", "50", -1, true},
		{"1.02", "1.2", 0, true},
		{"10000000000000000000000.1", "9.1", 1, true}, // longer than any integer type
		{"1.2-beta", "1.2", 0, false},
		{"", "1.2", 0, false},
		{"latest", "1.0", 0, false},
	} {
		if cmp, ok := compareVersions(tt.a, tt.b); cmp != tt.cmp || ok != tt.ok {
			t.Errorf("compareVersions(%q, %q) = %d, %v; want %d, %v", tt.a, tt.b, cmp, ok, tt.cmp, tt.ok)
		}
	}
}

// foreignCounts counts, in text, the markers of the OS that selfOS is not
// (foreign) and the markers of selfOS's own kind (native), without a limit.
// The program itself only ever counts up to minForeignMarkers.
func foreignCounts(selfOS, text string) (foreign, native int) {
	win, unix := countMarkers(winMarkers, text, 0), countMarkers(unixMarkers, text, 0)
	if selfOS == osWindows {
		return unix, win
	}
	return win, unix
}

// The formats of printf and strftime and URL escapes are no Windows
// variables.
func TestWindowsVariableMarker(t *testing.T) {
	sql := "Find rows with `LIKE '%abc%'`, then `LIKE '%name_part%'` and `LIKE '%DONE%'`."
	tags := "Wrap the page in {%block%} and {%endblock%}; keep code in {%raw%} and {%RAW%}."
	for _, text := range []string{
		"date +%Y%m%d", `printf "%d%%"`, "`%s%s`", "caf%C3%A9", `strftime("%Y%m%d")`, "100% and 50%", "%20and%20",
		// SQL patterns and template tags.
		sql, tags, "WHERE note LIKE '%date%'", "{%date%}", `"%abc%"`, "%word% of %another%",
	} {
		if w, _ := foreignCounts("linux", text); w != 0 {
			t.Errorf("%q counts %d Windows markers, want 0", text, w)
		}
		if hasWinVar(text) {
			t.Errorf("%q is taken to hold a Windows variable", text)
		}
	}
	for _, text := range []string{
		"%TMP%", "%TEMP%\\x", "%APPDATA%", "%USERPROFILE%", "%LOCALAPPDATA%", "%MY_TOOL_HOME%",
		// Small letters count for the variables every Windows has.
		"%windir%", "%AppData%\\tool", `cd "%temp%"`, `node "%USERPROFILE%\.claude\hooks\done.js"`, `'%APPDATA%\tool'`,
	} {
		if w, _ := foreignCounts("linux", text); w != 1 {
			t.Errorf("%q counts %d Windows variables, want 1", text, w)
		}
		if !hasWinVar(text) {
			t.Errorf("%q is not taken to hold a Windows variable", text)
		}
	}
	if n := countMarkers(winMarkers, "%TMP% %TEMP% %APPDATA% %WINDIR%", 2); n != 2 {
		t.Errorf("counting stops at %d, want 2", n)
	}
	for _, text := range []string{sql, tags} {
		if foreignOnly("linux", text) {
			t.Errorf("%q is taken for Windows-only", text)
		}
	}
	body := "Stamp files with strftime(\"%Y%m%d\").\nPrint the share with \"%d%%\".\nJoin two words with \"%s%s\".\n"
	if foreignOnly("linux", body) {
		t.Error("a text that only shows formats is taken for Windows-only")
	}
}

func TestForeignHook(t *testing.T) {
	cmd := func(c string) any { return mustJSON(t, js(obj{"hooks": arr{obj{"type": "command", "command": c}}})) }
	for _, tt := range []struct {
		selfOS, command string
		want            bool
	}{
		// Written for Windows, seen from Linux.
		{"linux", `node "%USERPROFILE%\.claude\hooks\done.js"`, true},
		{"linux", `py -3 %LOCALAPPDATA%\tools\fmt.py`, true},
		{"linux", `py -3 fmt.py`, true},
		{"linux", `msg * done`, true},
		{"linux", `start notepad`, true},
		{"linux", `node $env:APPDATA\tool\run.js`, true},
		{"linux", `node \.claude\hooks\done.js`, true},
		{"linux", `node C:/Users/wu/.claude/hooks/done.js`, true},
		{"linux", `powershell -File x.ps1`, true},
		{"linux", `notify-send done`, false},
		{"linux", `npm start`, false},
		{"linux", `python3 ~/.claude/hooks/x.py --where here`, false},
		{"linux", `date +%Y%m%d >> ~/log`, false},
		// Written for Linux, seen from Windows.
		{"windows", `sudo systemctl restart foo`, true},
		{"windows", `bash ~/.claude/hooks/plain.sh`, true},
		{"windows", `python3 $HOME/x.py`, true},
		{"windows", `/usr/bin/notify-send done`, true},
		{"windows", `xdg-open report.html`, true},
		{"windows", `node done.js`, false},
		{"windows", `notify-send done`, false},
	} {
		if got := foreignHook(tt.selfOS, cmd(tt.command)); got != tt.want {
			t.Errorf("foreignHook(%s, %q) = %v, want %v", tt.selfOS, tt.command, got, tt.want)
		}
	}
}

func TestForeignMCP(t *testing.T) {
	for _, tt := range []struct {
		def      obj
		foreign  bool
		launcher string
	}{
		{obj{"command": "npx", "args": arr{"-y", "plain-pkg"}}, false, ""},
		{obj{"command": "cmd", "args": arr{"/c", "npx", "-y", "@scope/mcp@latest"}}, false, "the cmd /c launcher"},
		{obj{"command": "CMD.EXE", "args": arr{"/C", "npx.cmd", "-y", "pkg"}}, false, "the cmd /c launcher and the .cmd ending of npx.cmd"},
		{obj{"command": "uvx.exe", "args": arr{"some-mcp"}}, false, "the .exe ending of uvx.exe"},
		{obj{"command": "cmd", "args": arr{"/c", `C:\tools\srv.exe`}}, true, ""},
		{obj{"command": `C:\Users\wu\x\python.exe`, "args": arr{"-m", "srv"}}, true, ""},
		{obj{"command": "powershell", "args": arr{"-File", "srv.ps1"}}, true, ""},
		{obj{"command": "cmd", "args": arr{"/c", "start.bat"}}, true, ""},
		{obj{"command": "npx", "args": arr{"-y", "pkg"}, "env": obj{"DATA": `%APPDATA%\pkg`}}, true, ""},
		{obj{"command": "npx", "args": arr{"-y", "pkg", "--helper", "tool.exe"}}, true, ""},
		{obj{"type": "http", "url": "https://mcp.example/x"}, false, ""},
		// Other ways Windows starts a program.
		{obj{"command": "cmd", "args": arr{"/k", "npx", "-y", "pkg"}}, false, "the cmd /k launcher"},
		{obj{"command": "cmd.exe", "args": arr{"/s", "/c", "npx -y pkg"}}, false, "the cmd /s /c launcher"},
		{obj{"command": `cmd.exe /d /s /c "npx -y pkg"`}, false, "the cmd /d /s /c launcher"},
		{obj{"command": "cmd", "args": arr{"/s", "/c", "run.bat --fast"}}, true, ""},
		{obj{"command": "cmd", "args": arr{"/s", "npx"}}, true, ""},
		{obj{"command": "cmd", "args": arr{"/c"}}, true, ""},
		{obj{"command": "pwsh", "args": arr{"-Command", "npx", "-y", "pkg"}}, false, "the pwsh -Command launcher"},
		{obj{"command": "powershell.exe", "args": arr{"-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", "npx -y pkg"}}, false, "the powershell -Command launcher"},
		{obj{"command": "pwsh", "args": arr{"-Command", "npx -y pkg | Out-Null"}}, true, ""},
		{obj{"command": "pwsh", "args": arr{"-Command", "& npx -y $pkg"}}, true, ""},
		{obj{"command": "pwsh", "args": arr{"-Command", "Get-Content", "x"}}, true, ""},
		{obj{"command": "pwsh", "args": arr{"-NoExit", "-Command", "npx"}}, true, ""},
		{obj{"command": "pwsh", "args": arr{"-Command", "./srv.ps1"}}, true, ""},
		{obj{"command": "wsl", "args": arr{"npx", "-y", "pkg"}}, true, ""},
		{obj{"command": "wsl.exe", "args": arr{"-d", "Ubuntu", "node", "srv.js"}}, true, ""},
		{obj{"command": "py", "args": arr{"-3", "-m", "srv"}}, false, "the py launcher (use python3)"},
		{obj{"command": "py.exe", "args": arr{"-m", "srv"}}, false, "the py launcher (use python3)"},
		{obj{"command": "cmd", "args": arr{"/c", "py", "-m", "srv"}}, false, "the cmd /c launcher and the py launcher (use python3)"},
		{obj{"command": "python3", "args": arr{"-m", "py"}}, false, ""},
	} {
		foreign, launcher := foreignMCP("linux", mustJSON(t, js(tt.def)))
		if foreign != tt.foreign || launcher != tt.launcher {
			t.Errorf("foreignMCP(linux, %v) = %v, %q; want %v, %q", tt.def, foreign, launcher, tt.foreign, tt.launcher)
		}
	}
	if foreign, _ := foreignMCP("windows", mustJSON(t, js(obj{"command": "/usr/bin/srv"}))); !foreign {
		t.Error("a Unix path is not foreign on Windows")
	}
	if foreign, _ := foreignMCP("windows", mustJSON(t, js(obj{"command": "npx", "args": arr{"-y", "pkg"}}))); foreign {
		t.Error("npx is foreign on Windows")
	}
	for _, def := range []obj{
		{"command": "~/bin/srv"}, {"command": "node", "args": arr{"$HOME/srv.js"}}, {"command": "bash", "args": arr{"run.sh"}},
	} {
		if foreign, _ := foreignMCP("windows", mustJSON(t, js(def))); !foreign {
			t.Errorf("%v is not foreign on Windows", def)
		}
	}
}
