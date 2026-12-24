package install

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/core/ojson"
)

// earlierHost is a host that version 1.3.0 set up and that has the program of
// 1.4.0 at the former path, as the self-update of 1.3.0 leaves it. claude,
// systemctl and schtasks are played by run.
type earlierHost struct {
	*testEnv
	env       *core.Env
	goos      string
	calls     []string
	fail      string // the command line that begins so fails
	stopAt    int    // the call that ends the program, 0 for none
	task      string // the XML of the scheduled task
	taskIsOff bool
	loaded    string // the services as systemd read them last
}

var errStopped = errors.New("the program was stopped")

// settingsWith is a settings.json with our hooks for program and with rules
// that begin with tool; everything else must survive as it is.
func settingsWith(program, tool string) string {
	return `{
  "zeta": 1.50,
  "permissions": {
    "allow": [
      "Bash(ls *)",
      "` + tool + `diff",
      "WebSearch"
    ],
    "deny": [
      "` + tool + `sync"
    ]
  },
  "hooks": {
    "SessionStart": [
      {
        "matcher": "startup",
        "hooks": [
          {
            "type": "command",
            "command": "/usr/bin/true"
          },
          {
            "type": "command",
            "command": "` + program + ` hook session-start",
            "timeout": 20
          }
        ]
      }
    ],
    "SessionEnd": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "` + program + ` hook session-end",
            "timeout": 15
          }
        ]
      }
    ]
  }
}`
}

func newEarlierHost(t *testing.T, goos string) *earlierHost {
	t.Helper()
	te := newTestEnv(t)
	setVersion(t, "1.4.0")
	writeFile(t, filepath.Join(te.share, "bin", "VERSION"), "1.4.0\n")
	te.fakeClaude(t)
	h := &earlierHost{testEnv: te, env: te.load(t), goos: goos}
	dir := filepath.Join(te.home, ".local", "share", "claude-exchange")
	h.env.LocalBin, h.env.LocalBinW, h.env.FormerBins = filepath.Join(dir, "claude-exchange"), "", []string{filepath.Join(dir, "cx")}
	if goos == "windows" {
		dir = filepath.Join(te.home, "AppData", "Local", "claude-exchange")
		h.env.LocalBin, h.env.LocalBinW = filepath.Join(dir, "claude-exchange.exe"), filepath.Join(dir, "claude-exchangew.exe")
		h.env.FormerBins = []string{filepath.Join(dir, "cx.exe"), filepath.Join(dir, "cxw.exe")}
		h.task = strings.ReplaceAll(string(taskXML(h.env.FormerBins[1], testNow, false)), "\x00", "")
		writeFile(t, h.env.FormerBins[1], "claude-exchange 1.4.0")
	} else {
		for name, text := range systemdUnits(h.env.FormerBins[0]) {
			writeFile(t, filepath.Join(systemdUnitDir(h.env), name), strings.Replace(text, "Nice=10", "Nice=12", 1))
		}
	}
	writeFile(t, h.env.FormerBins[0], "claude-exchange 1.4.0")
	writeFile(t, filepath.Join(te.claudeDir, "settings.json"), settingsWith(filepath.ToSlash(h.env.FormerBins[0]), "mcp__exchange__exchange_"))
	writeFile(t, te.claudeJSON, servers(`"other":`+mailServer+`,"exchange":`+entry(h.env.FormerBins[0])))
	writeFile(t, filepath.Join(formerSkillDir(h.env), "SKILL.md"), "---\nname: exchange\n---\n`~/.local/share/claude-exchange/cx`, changed by the user\n")
	return h
}

// entry is an MCP entry of ours with something that the user added.
func entry(program string) string {
	text, _ := json.Marshal(program)
	return `{"type":"stdio","command":` + string(text) + `,"args":["mcp"],"env":{"A":"b"}}`
}

func (h *earlierHost) run(name string, args ...string) (string, error) {
	line := strings.Join(append([]string{strings.TrimSuffix(filepath.Base(name), ".exe")}, args...), " ")
	h.calls = append(h.calls, line)
	if len(h.calls) == h.stopAt {
		panic(errStopped)
	}
	if h.fail != "" && strings.HasPrefix(line, h.fail) {
		return "", errors.New("it does not work")
	}
	switch {
	case slices.Equal(args, []string{"version"}):
		data, err := os.ReadFile(name)
		return string(data), err
	case line == "systemctl --user daemon-reload":
		h.loaded = h.services()
	case strings.HasPrefix(line, "schtasks /Query"):
		if h.taskIsOff {
			i := strings.LastIndex(h.task, "<Enabled>true</Enabled>")
			return h.task[:i] + "<Enabled>false</Enabled>" + h.task[i+len("<Enabled>true</Enabled>"):], nil
		}
		return h.task, nil
	case strings.HasPrefix(line, "schtasks /Create"):
		data, err := os.ReadFile(args[len(args)-1])
		h.task, h.taskIsOff = strings.ReplaceAll(string(data), "\x00", ""), false
		return "", err
	case strings.HasPrefix(line, "schtasks /Change"):
		h.taskIsOff = args[len(args)-1] == "/DISABLE"
	case strings.HasPrefix(line, "claude mcp"):
		root, err := ojson.ParseObject([]byte(h.read(h.claudeJSON)))
		if err != nil {
			return "", err
		}
		list := root.Object("mcpServers")
		if args[1] == "remove" {
			if !list.Delete(args[4]) {
				return "", errors.New("no such server")
			}
		} else {
			def, err := ojson.ParseObject([]byte(args[5]))
			if err != nil || list.Has(args[4]) {
				return "", errors.New("cannot add " + args[4])
			}
			list.Set(args[4], def)
		}
		out, _ := ojson.MarshalCompact(root)
		return "", os.WriteFile(h.claudeJSON, out, 0o644)
	}
	return "", nil
}

func (h *earlierHost) read(path string) string {
	data, _ := os.ReadFile(path)
	return string(data)
}

func (h *earlierHost) services() string {
	dir := systemdUnitDir(h.env)
	return h.read(filepath.Join(dir, unitSync)) + h.read(filepath.Join(dir, unitFinal))
}

// sync does what the sync of the installed program does about the names: the
// former program hands over to the present one as soon as that is there.
func (h *earlierHost) sync() (lines []string, stopped bool) {
	defer func() {
		if r := recover(); r == errStopped {
			stopped = true
		} else if r != nil {
			panic(r)
		}
	}()
	exe := h.env.LocalBin
	if !fileExists(exe) {
		exe = h.env.FormerBins[0]
	}
	in := &installer{opts: Options{run: h.run}, w: io.Discard, env: h.env, run: h.run, exe: exe, goos: h.goos}
	return in.migrate(), false
}

// checkMoved compares everything with what it must be after the move.
func (h *earlierHost) checkMoved(t *testing.T, when string) {
	t.Helper()
	eq := func(what, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s: %s is\n%s\nwant\n%s", when, what, got, want)
		}
	}
	eq("the program", h.read(h.env.LocalBin), "claude-exchange 1.4.0")
	eq("settings.json", h.read(filepath.Join(h.claudeDir, "settings.json")), settingsWith(filepath.ToSlash(h.env.LocalBin), "mcp__claude-exchange__"))
	eq(".claude.json", h.read(h.claudeJSON), servers(`"other":`+mailServer+`,"claude-exchange":`+entry(h.env.LocalBin)))
	if skillState(skillDir(h.env)) != mine || fileExists(formerSkillDir(h.env)) ||
		!strings.Contains(h.read(filepath.Join(h.stateDir, formerSkill, "SKILL.md")), "changed by the user") {
		t.Errorf("%s: the skill is not moved", when)
	}
	if h.goos == "windows" {
		eq("the windowless program", h.read(h.env.LocalBinW), "claude-exchange 1.4.0")
		eq("the scheduled task", strings.Join(taskCommands(h.task), " "), h.env.LocalBinW)
		return
	}
	units := systemdUnits(h.env.LocalBin)
	eq("the services", h.services(), strings.Replace(units[unitSync], "Nice=10", "Nice=12", 1)+units[unitFinal])
}

func bothSystems(t *testing.T, f func(t *testing.T, goos string)) {
	for _, goos := range []string{"linux", "windows"} {
		t.Run(goos, func(t *testing.T) { f(t, goos) })
	}
}

func TestMigrate(t *testing.T) {
	bothSystems(t, func(t *testing.T, goos string) {
		h := newEarlierHost(t, goos)
		h.taskIsOff = true
		if line := namesLine(h.env, "startup"); line != "" {
			t.Errorf("before the move a session is told %q", line)
		}
		lines, _ := h.sync()
		if len(lines) != 6 || strings.Contains(strings.Join(lines, ""), "Still") {
			t.Errorf("lines %q", lines)
		}
		h.checkMoved(t, "after the sync")
		if goos == "windows" && !h.taskIsOff {
			t.Error("a task that was switched off is on")
		}
		if goos == "linux" && h.loaded != h.services() {
			t.Error("systemd did not read the units again")
		}
		if slices.ContainsFunc(h.calls, func(c string) bool { return strings.Contains(c, "enable") }) {
			t.Errorf("calls %q", h.calls)
		}

		for _, source := range []string{"compact", "clear"} { // the same process as before the move
			if line := namesLine(h.env, source); line != "" {
				t.Errorf("%s is told %q", source, line)
			}
		}
		line := namesLine(h.env, "startup")
		for _, want := range []string{"/claude-exchange", "exchange_status is status", "The former path works until"} {
			if !strings.Contains(line, want) || strings.Contains(line, "\n") {
				t.Errorf("the line does not say %q: %q", want, line)
			}
		}
		if again := namesLine(h.env, "startup"); again != "" {
			t.Errorf("told twice: %q", again)
		}

		later := func(days int) {
			t.Helper()
			t.Setenv("CLAUDE_EXCHANGE_NOW", testNow.AddDate(0, 0, days).Format(time.RFC3339))
			env := h.load(t)
			env.LocalBin, env.LocalBinW, env.FormerBins = h.env.LocalBin, h.env.LocalBinW, h.env.FormerBins
			h.env = env
			h.sync()
		}
		later(6)
		if !fileExists(h.env.FormerBins[0]) {
			t.Error("the former program is gone after 6 days")
		}
		later(8)
		for _, p := range h.env.FormerBins {
			if fileExists(p) {
				t.Errorf("%s is still there after 8 days", p)
			}
		}
		h.checkMoved(t, "after 8 days")
		h.sync()
		if fileExists(namesPath(h.env)) {
			t.Error("the record stays")
		}
		h.calls = nil
		if lines, _ := h.sync(); len(lines) > 0 || len(h.calls) > 0 {
			t.Errorf("a host without former names: %q, calls %q", lines, h.calls)
		}
	})
}

// A program that is stopped at any command leaves a host that works, and the
// next sync goes on.
func TestMigrateStopped(t *testing.T) {
	bothSystems(t, func(t *testing.T, goos string) {
		for at := 1; ; at++ {
			h := newEarlierHost(t, goos)
			h.stopAt = at
			_, stopped := h.sync()
			if !stopped {
				if at < 5 {
					t.Errorf("only %d commands", at-1)
				}
				return
			}
			last := h.calls[len(h.calls)-1]
			list, err := readServers(h.claudeJSON)
			must(t, err)
			former, _ := serverState(list, formerMCPName, h.env)
			present, _ := serverState(list, mcpName, h.env)
			if former != mine && present != mine {
				t.Errorf("stopped at %q: no MCP server is left", last)
			}
			h.stopAt = 0
			h.sync()
			h.checkMoved(t, "stopped at "+last)
		}
	})
}

// What fails keeps its former name and the former program, and is named.
func TestMigrateFailures(t *testing.T) {
	bothSystems(t, func(t *testing.T, goos string) {
		for _, fail := range []string{"claude-exchange version", "claude mcp add-json", "claude mcp remove", "systemctl --user show-environment", "systemctl --user daemon-reload", "schtasks /Create"} {
			if strings.HasPrefix(fail, "systemctl") == (goos == "windows") && !strings.HasPrefix(fail, "claude") {
				continue
			}
			h := newEarlierHost(t, goos)
			h.fail = fail
			lines, _ := h.sync()
			if !strings.Contains(strings.Join(lines, "\n"), "Still under the former name: ") {
				t.Errorf("%s fails: %q", fail, lines)
			}
			if fail == "claude-exchange version" && (fileExists(h.env.LocalBin) || strings.Contains(h.read(filepath.Join(h.claudeDir, "settings.json")), "claude-exchange/claude-exchange")) {
				t.Error("something was moved to a program that does not work")
			}
			if goos == "linux" && strings.HasPrefix(fail, "systemctl") && !strings.Contains(h.services(), "cx") {
				t.Errorf("%s fails: the units are changed and systemd does not know it", fail)
			}
			rec, _ := readNames(h.env)
			rec.Moved = testNow.AddDate(0, 0, -20)
			must(t, rec.save(h.env))
			h.sync()
			if !fileExists(h.env.FormerBins[0]) {
				t.Errorf("%s fails: the former program is gone", fail)
			}
			h.fail = ""
			h.sync()
			h.checkMoved(t, fail+" works again")
		}
	})
}

// Without the claude command the session start and doctor name what to run.
func TestMigrateWithoutClaude(t *testing.T) {
	h := newEarlierHost(t, "linux")
	must(t, os.RemoveAll(h.pathDir))
	h.sync()
	const add, remove = "claude mcp add-json --scope user claude-exchange", "claude mcp remove --scope user exchange"
	line := namesLine(h.env, "startup")
	if !strings.Contains(line, add) || !strings.Contains(line, remove) {
		t.Errorf("the session is told %q", line)
	}
	var out bytes.Buffer
	if err := doctor(h.env, &out, h.run, "linux"); err == nil || !strings.Contains(out.String(), add) || !strings.Contains(out.String(), remove) {
		t.Errorf("doctor: %v\n%s", err, out.String())
	}
	h.fakeClaude(t)
	h.sync()
	h.checkMoved(t, "with claude")
}

func TestMigrateLeavesForeignThings(t *testing.T) {
	h := newEarlierHost(t, "linux")
	unit := filepath.Join(systemdUnitDir(h.env), unitFinal)
	foreignThings := map[string]string{
		h.claudeJSON: servers(`"exchange":` + mailServer),
		filepath.Join(formerSkillDir(h.env), "SKILL.md"): mailSkill,
		unit: "[Service]\nExecStart=/usr/bin/backup /home/alex/.local/share/claude-exchange/cx\n",
	}
	for p, text := range foreignThings {
		writeFile(t, p, text)
	}
	h.sync()
	for p, text := range foreignThings {
		if h.read(p) != text {
			t.Errorf("%s is now\n%s", p, h.read(p))
		}
	}
	settings := h.read(filepath.Join(h.claudeDir, "settings.json"))
	if !strings.Contains(settings, "mcp__exchange__exchange_diff") || strings.Contains(settings, "/cx hook") {
		t.Errorf("the rules are about the mail server, the hooks are ours:\n%s", settings)
	}

	// Somebody else's server has the present name: ours keeps the former one.
	h = newEarlierHost(t, "linux")
	both := servers(`"exchange":` + entry(h.env.FormerBins[0]) + `,"claude-exchange":{"command":"/usr/bin/coins"}`)
	writeFile(t, h.claudeJSON, both)
	lines, _ := h.sync()
	if h.read(h.claudeJSON) != both || !strings.Contains(strings.Join(lines, "\n"), `another one is registered as "claude-exchange"`) {
		t.Errorf("%q\n%s", lines, h.read(h.claudeJSON))
	}
	if !strings.Contains(h.read(filepath.Join(h.claudeDir, "settings.json")), "mcp__exchange__exchange_diff") {
		t.Error("the rules for our tools were given to another server")
	}
}

func TestMigrateOnlyWhereItBelongs(t *testing.T) {
	h := newEarlierHost(t, "linux")
	before := h.read(filepath.Join(h.claudeDir, "settings.json"))
	from := func(exe string) []string {
		return (&installer{opts: Options{run: h.run}, w: io.Discard, env: h.env, run: h.run, exe: exe, goos: "linux"}).migrate()
	}
	if lines := from(filepath.Join(h.share, "bin", "claude-exchange-linux-amd64")); len(lines) > 0 {
		t.Errorf("a program that is not the installed one: %q", lines)
	}
	writeFile(t, filepath.Join(h.share, "bin", "VERSION"), "1.3.0\n")
	if lines := from(h.env.FormerBins[0]); len(lines) > 0 {
		t.Errorf("the exchange went back to 1.3.0: %q", lines)
	}
	if fileExists(h.env.LocalBin) || h.read(filepath.Join(h.claudeDir, "settings.json")) != before || len(h.calls) > 0 {
		t.Errorf("something changed; calls %q", h.calls)
	}
}

// The exchange went back to a version with the former names.
func TestExchangeWithEarlierVersion(t *testing.T) {
	h := newEarlierHost(t, "linux")
	writeFile(t, filepath.Join(h.share, "bin", "VERSION"), "1.3.0\n")
	writeFile(t, filepath.Join(h.share, "bin", "cx-linux-amd64"), "cx 1.3.0")
	writeFile(t, filepath.Join(h.share, "bin", "claude-exchange-linux-amd64"), "claude-exchange 1.4.0")

	// Not moved yet: the program goes back by itself.
	up, err := selfUpdate(h.env, h.env.FormerBins[0], "linux", "amd64")
	if err != nil || !up.Binary || h.read(h.env.FormerBins[0]) != "cx 1.3.0" {
		t.Errorf("%+v, %v, program %q", up, err, h.read(h.env.FormerBins[0]))
	}
	// Moved: it stays, and doctor says how to go back.
	writeFile(t, h.env.LocalBin, "claude-exchange 1.4.0")
	if up, err := selfUpdate(h.env, h.env.LocalBin, "linux", "amd64"); err != nil || up.Binary || up.Skill {
		t.Errorf("%+v, %v", up, err)
	}
	var out bytes.Buffer
	_ = doctor(h.env, &out, h.run, "linux")
	if !strings.Contains(out.String(), "the exchange went back to version 1.3.0") {
		t.Errorf("doctor:\n%s", out.String())
	}
}

// A host that has not moved yet still gets the next version.
func TestSelfUpdateBeforeMigrate(t *testing.T) {
	h := newEarlierHost(t, "windows")
	writeFile(t, filepath.Join(h.share, "bin", "VERSION"), "1.4.1\n")
	up, err := selfUpdate(h.env, h.env.FormerBins[0], "windows", "amd64")
	if err != nil || !up.Binary || up.Skill || h.read(h.env.FormerBins[0]) != "binary v2 windows" ||
		h.read(h.env.FormerBins[1]) != "binary v2 windowless" || fileExists(h.env.LocalBin) {
		t.Errorf("%+v, %v", up, err)
	}
}

// An update of 1.3.0 that stopped between its two programs leaves the old
// windowless one; the task must not get that under the present name.
func TestMigrateOldTwin(t *testing.T) {
	h := newEarlierHost(t, "windows")
	writeFile(t, h.env.FormerBins[1], "cx 1.3.0")
	lines, _ := h.sync()
	if !strings.Contains(strings.Join(lines, "\n"), "is not claude-exchange") || fileExists(h.env.LocalBinW) || !strings.Contains(h.task, "cxw.exe") {
		t.Errorf("%q, task %q", lines, taskCommands(h.task))
	}
	writeFile(t, h.env.FormerBins[1], "claude-exchange 1.4.0")
	h.sync()
	h.checkMoved(t, "with the new twin")
}

func TestFormerRule(t *testing.T) {
	for rule, want := range map[string][2]string{ // the server is not known to be ours, is ours
		"mcp__exchange__exchange_diff":       {"mcp__claude-exchange__diff", "mcp__claude-exchange__diff"},
		"mcp__exchange__exchange_tool_save":  {"mcp__claude-exchange__tool_save", "mcp__claude-exchange__tool_save"},
		"mcp__exchange__exchange_search(x)":  {"mcp__claude-exchange__search(x)", "mcp__claude-exchange__search(x)"},
		"mcp__exchange__exchange_*":          {"", "mcp__claude-exchange__*"},
		"mcp__exchange__*":                   {"", "mcp__claude-exchange__*"},
		"mcp__exchange__sync":                {"", "mcp__claude-exchange__sync"},
		"mcp__exchange":                      {"", "mcp__claude-exchange"},
		"mcp__exchange__exchange_mail":       {"", ""},
		"mcp__exchange__send":                {"", ""},
		"mcp__exchange2__exchange_diff":      {"", ""},
		"mcp__claude-exchange__diff":         {"", ""},
		"Bash(echo mcp__exchange__exchange)": {"", ""},
	} {
		for i, isOurs := range []bool{false, true} {
			got := ""
			if rest, ok := formerRule(rule, isOurs); ok {
				got = serverRule + rest
			}
			if got != want[i] {
				t.Errorf("formerRule(%q, %v) gives %q, want %q", rule, isOurs, got, want[i])
			}
		}
	}
	rules := func(edit func(*ojson.Object), list string) string {
		s, err := ojson.ParseObject([]byte(`{"permissions":{"allow":[` + list + `],"defaultMode":"default"}}`))
		must(t, err)
		edit(s)
		out, _ := ojson.MarshalCompact(s.Object("permissions").Array("allow"))
		return strings.Trim(string(out), "[]")
	}
	present := func(s *ojson.Object) { presentRules(s, true) }
	if got := rules(present, `"mcp__exchange__exchange_diff",7,"mcp__claude-exchange__diff"`); got != `7,"mcp__claude-exchange__diff"` {
		t.Errorf("a rule that is there already: %s", got)
	}
	both := rules(func(s *ojson.Object) { bothRules(s, true) }, `"mcp__exchange__exchange_diff","mcp__exchange","Read"`)
	if both != `"mcp__exchange__exchange_diff","mcp__exchange__diff","mcp__claude-exchange__diff","mcp__exchange","mcp__claude-exchange","Read"` {
		t.Errorf("rules for both names: %s", both)
	}
	if again := rules(func(s *ojson.Object) { bothRules(s, true) }, both); again != both {
		t.Errorf("the second time: %s", again)
	}
	if got := rules(present, both); got != `"mcp__claude-exchange__diff","mcp__claude-exchange","Read"` {
		t.Errorf("after both: %s", got)
	}
}

// compact is a JSON file without its white space.
func (h *earlierHost) compact(t *testing.T, path string) string {
	t.Helper()
	root, err := ojson.ParseObject([]byte(h.read(path)))
	must(t, err)
	out, err := ojson.MarshalCompact(root)
	must(t, err)
	return string(out)
}

// rules are the entries of a permission list in settings.json.
func (h *earlierHost) rules(t *testing.T, list string) string {
	t.Helper()
	s, err := ojson.ParseObject([]byte(h.read(filepath.Join(h.claudeDir, "settings.json"))))
	must(t, err)
	var out []string
	for _, r := range s.Object("permissions").Array(list) {
		out = append(out, r.(string))
	}
	return strings.Join(out, " ")
}

// As long as our server has its former name, its tools have the short names
// there, so a tool that is denied must be denied under both.
func TestDeniedToolsStayDenied(t *testing.T) {
	const former, both, present = "mcp__exchange__exchange_sync",
		"mcp__exchange__exchange_sync mcp__exchange__sync mcp__claude-exchange__sync", "mcp__claude-exchange__sync"
	for _, fail := range []string{"no claude", "claude mcp add-json", "claude mcp remove"} {
		h := newEarlierHost(t, "linux")
		h.fail = fail
		if fail == "no claude" {
			must(t, os.RemoveAll(h.pathDir))
		}
		for range 2 {
			h.sync()
			if got := h.rules(t, "deny"); got != both {
				t.Errorf("%s: denied is %s", fail, got)
			}
		}
		// The user runs the commands that the message names.
		h.fail = ""
		h.fakeClaude(t)
		list, err := readServers(h.claudeJSON)
		must(t, err)
		if state, _ := serverState(list, mcpName, h.env); state == absent {
			_, err = h.run("claude", mcpAddArgs(h.env.LocalBin)...)
			must(t, err)
		}
		_, err = h.run("claude", mcpRemoveArgs(formerMCPName)...)
		must(t, err)
		h.sync()
		if got := h.rules(t, "deny"); got != present {
			t.Errorf("%s, then by hand: denied is %s", fail, got)
		}
	}
	// Another server has the present name.
	h := newEarlierHost(t, "linux")
	writeFile(t, h.claudeJSON, servers(`"exchange":`+entry(h.env.FormerBins[0])+`,"claude-exchange":{"command":"/usr/bin/coins"}`))
	h.sync()
	if got := h.rules(t, "deny"); got != former+" mcp__exchange__sync" {
		t.Errorf("beside another server: denied is %s", got)
	}
}

// The user installs the new version by hand over the earlier one, before that
// updated itself.
func TestInstallOverEarlierVersion(t *testing.T) {
	h := newEarlierHost(t, "linux")
	path := filepath.Join(h.claudeDir, "settings.json")
	writeFile(t, path, `{"permissions":{"allow":["mcp__exchange__*","mcp__exchange__exchange_remember"],"deny":["mcp__exchange"]}}`)
	install := func(dryRun bool) string {
		t.Helper()
		var out bytes.Buffer
		if err := Install(Options{run: h.run, exe: filepath.Join(h.share, "bin", "claude-exchange-linux-amd64"), goos: "linux", DryRun: dryRun}, &out); err != nil {
			t.Fatalf("%v\n%s", err, out.String())
		}
		return out.String()
	}
	before := h.read(path)
	if out := install(true); !strings.Contains(out, "would write the present names of the tools") || h.read(path) != before || fileExists(namesPath(h.env)) {
		t.Errorf("dry run:\n%s\n%s", out, h.read(path))
	}
	out := install(false)
	if got := h.rules(t, "allow") + ", " + h.rules(t, "deny"); got != "mcp__claude-exchange__* mcp__claude-exchange__remember, mcp__claude-exchange" {
		t.Errorf("rules are %s\n%s", got, out)
	}
	if list, err := readServers(h.claudeJSON); err != nil || list.Has(formerMCPName) || !list.Has(mcpName) {
		t.Errorf("servers: %v, %v", list.Keys(), err)
	}
}

func TestRenameHooksBesidePresentOnes(t *testing.T) {
	const cx, present = "/home/alex/.local/share/claude-exchange/cx", "/home/alex/.local/share/claude-exchange/claude-exchange"
	hook := func(cmd string) string { return `{"type":"command","command":"` + cmd + `"}` }
	s, err := ojson.ParseObject([]byte(`{"hooks":{"SessionStart":[{"hooks":[` + hook(cx+" hook session-start") + `]},{"hooks":[` + hook(present+" hook session-start") + `]}],` +
		`"SessionEnd":[{"matcher":"a","hooks":[` + hook(cx+" hook session-end") + `]},{"matcher":"b","hooks":[` + hook(cx+" hook session-end") + `,` + hook(cx+" status") + `]}]}}`))
	must(t, err)
	renameHooks(s, nil)
	want := `{"hooks":{"SessionStart":[{"hooks":[` + hook(present+" hook session-start") + `]}],` +
		`"SessionEnd":[{"matcher":"a","hooks":[` + hook(present+" hook session-end") + `]},{"matcher":"b","hooks":[` + hook(present+" hook session-end") + `,` + hook(cx+" status") + `]}]}}`
	if out, _ := ojson.MarshalCompact(s); string(out) != want {
		t.Errorf("hooks are\n%s\nwant\n%s", out, want)
	}
}

// A hook of ours in settings.local.json moves too. What the user runs himself
// is named, and the former program stays until that is changed.
func TestFormerProgramStaysWhileItIsUsed(t *testing.T) {
	bothSystems(t, func(t *testing.T, goos string) {
		h := newEarlierHost(t, goos)
		former, local := filepath.ToSlash(h.env.FormerBins[0]), filepath.Join(h.claudeDir, "settings.local.json")
		settings := func(program, own string) string {
			return `{"permissions":{"allow":["Bash(` + program + ` diff:*)","Bash(` + program + `)","Bash(cx diff)"]},` +
				`"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"` + program + ` hook session-start"}]}],` +
				`"Stop":[{"hooks":[{"type":"command","command":"sh -c '` + own + ` status >/dev/null'"}]}]}}`
		}
		writeFile(t, local, settings(former, former))
		after := func(days int) string {
			t.Helper()
			t.Setenv("CLAUDE_EXCHANGE_NOW", testNow.AddDate(0, 0, days).Format(time.RFC3339))
			env := h.load(t)
			env.LocalBin, env.LocalBinW, env.FormerBins = h.env.LocalBin, h.env.LocalBinW, h.env.FormerBins
			h.env = env
			lines, _ := h.sync()
			return strings.Join(lines, "\n")
		}
		present := filepath.ToSlash(h.env.LocalBin)
		if out := after(0); !strings.Contains(out, "hooks.Stop in "+local) || h.compact(t, local) != settings(present, former) {
			t.Errorf("%s\n%s", out, h.read(local))
		}
		var doc bytes.Buffer
		_ = doctor(h.env, &doc, h.run, goos)
		if out := after(8); !fileExists(h.env.FormerBins[0]) || !strings.Contains(out+doc.String(), "hooks.Stop in "+local) {
			t.Errorf("after 8 days: %s\ndoctor:\n%s", out, doc.String())
		}
		writeFile(t, local, settings(present, present))
		if out := after(9); fileExists(h.env.FormerBins[0]) || !strings.Contains(out, "Deleted the program") {
			t.Errorf("nothing uses it: %s", out)
		}
	})
}

// Settings that name the skill or the server keep their meaning, or the user is
// told what to change.
func TestMigrateSettingsWithTheNames(t *testing.T) {
	h := newEarlierHost(t, "linux")
	path := filepath.Join(h.claudeDir, "settings.json")
	settings := func(skill, serverList string) string {
		return `{"permissions":{"deny":["Skill(` + skill + `)","Skill(` + skill + `:*)","Skill(exchange-rates)"]},` +
			`"skillOverrides":{"a":"on","` + skill + `":"off","b":"on"},"allowedMcpServers":[{"serverName":"other"},` + serverList + `}`
	}
	const former = `{"serverName":"exchange"}],"hooks":{"PreToolUse":[{"matcher":"mcp__exchange__.*","hooks":[]}]}`
	const both = `{"serverName":"exchange"},{"serverName":"claude-exchange"}],"hooks":{"PreToolUse":[{"matcher":"mcp__claude-exchange__.*","hooks":[]}]}`
	projects := func(list string) string { return `,"projects":{"/x":{"disabledMcpServers":[` + list + `]}}}` }
	writeFile(t, path, settings("exchange", former))
	writeFile(t, h.claudeJSON, strings.TrimSuffix(servers(`"exchange":`+entry(h.env.FormerBins[0])), "}")+projects(`"exchange"`))
	report := func() (sync, doc, session string) {
		lines, _ := h.sync()
		var out bytes.Buffer
		_ = doctor(h.env, &out, h.run, "linux")
		return strings.Join(lines, "\n"), out.String(), namesLine(h.env, "startup")
	}
	sync, doc, session := report()
	if got := h.compact(t, path); got != settings("claude-exchange", former) {
		t.Errorf("settings are %s", got)
	}
	for _, where := range []string{"allowedMcpServers in " + path, "a matcher of hooks.PreToolUse in " + path, "disabledMcpServers of the project /x in " + h.claudeJSON} {
		for what, text := range map[string]string{"sync": sync, "doctor": doc, "session": session} {
			if !strings.Contains(text, where) {
				t.Errorf("%s does not name %s:\n%s", what, where, text)
			}
		}
	}
	writeFile(t, path, settings("claude-exchange", both))
	writeFile(t, h.claudeJSON, strings.TrimSuffix(servers(`"claude-exchange":`+entry(h.env.LocalBin)), "}")+projects(`"exchange","claude-exchange"`))
	if sync, doc, _ := report(); strings.Contains(sync+doc, "McpServers") || strings.Contains(sync+doc, "matcher") {
		t.Errorf("after the change:\n%s\n%s", sync, doc)
	}

	// The skill and the server are somebody else's.
	h = newEarlierHost(t, "linux")
	writeFile(t, filepath.Join(formerSkillDir(h.env), "SKILL.md"), mailSkill)
	writeFile(t, h.claudeJSON, strings.TrimSuffix(servers(`"exchange":`+mailServer), "}")+projects(`"exchange"`))
	path = filepath.Join(h.claudeDir, "settings.json")
	writeFile(t, path, settings("exchange", former))
	if lines, _ := h.sync(); h.read(path) != settings("exchange", former) || strings.Contains(strings.Join(lines, ""), "McpServers") {
		t.Errorf("%q\n%s", lines, h.read(path))
	}
}

// The variables from before 1.4.0 do nothing; those in our MCP entry move, the
// others are named.
func TestMigrateVariables(t *testing.T) {
	h := newEarlierHost(t, "linux")
	writeFile(t, h.claudeJSON, servers(`"exchange":`+strings.Replace(entry(h.env.FormerBins[0]), `"A":"b"`, `"CX_CLAUDE_DIR":"/other","CX_APIKEY":"k","A":"b"`, 1)))
	t.Setenv("CX_HOST", "laptop")
	t.Setenv("CX_CLAUDE_DIR", "/other") // the test sets the present one
	const told = "the variable CX_HOST has no effect any more; it is CLAUDE_EXCHANGE_HOST now"
	lines, _ := h.sync()
	var out bytes.Buffer
	_ = doctor(h.env, &out, h.run, "linux")
	for what, text := range map[string]string{"sync": strings.Join(lines, "\n"), "doctor": out.String(), "session": namesLine(h.env, "startup")} {
		if !strings.Contains(text, told) || strings.Contains(text, "CX_CLAUDE_DIR") {
			t.Errorf("%s:\n%s", what, text)
		}
	}
	if got := h.read(h.claudeJSON); !strings.Contains(got, `"env":{"CLAUDE_EXCHANGE_CLAUDE_DIR":"/other","CX_APIKEY":"k","A":"b"}`) {
		t.Errorf("the entry is %s", got)
	}
}
