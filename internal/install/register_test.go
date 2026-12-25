package install

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// handHost is a host with the present names whose .claude.json has def as our
// server. claude is played as in earlierHost.
func handHost(t *testing.T, goos, def string) *earlierHost {
	t.Helper()
	h := newEarlierHost(t, goos)
	for _, p := range h.env.FormerBins {
		must(t, os.Remove(p))
	}
	must(t, os.RemoveAll(formerSkillDir(h.env)))
	writeFile(t, h.env.LocalBin, "claude-exchange 1.4.0")
	writeFile(t, h.claudeJSON, servers(`"other":`+mailServer+`,"claude-exchange":`+def))
	return h
}

func (h *earlierHost) installer(w io.Writer) *installer {
	return &installer{opts: Options{run: h.run}, w: w, env: h.env, run: h.run, exe: h.env.LocalBin, goos: h.goos}
}

func (h *earlierHost) repair() (line string, stopped bool) {
	defer func() {
		if r := recover(); r == errStopped {
			stopped = true
		} else if r != nil {
			panic(r)
		}
	}()
	return strings.Join(h.installer(io.Discard).repairServer(), "\n"), false
}

func (h *earlierHost) present() string {
	return servers(`"other":` + mailServer + `,"claude-exchange":` + entry(h.env.LocalBin))
}

const goneCopy = "/home/u/dl/claude-exchange/claude-exchange-linux-amd64"

// Install and a sync switch an entry of the user to the installed program, say
// from where, and keep its variables.
func TestSwitchServer(t *testing.T) {
	for name, tc := range map[string]struct{ goos, def, from string }{
		"a copy that is gone": {"linux", entry(goneCopy), goneCopy},
		"on Windows":          {"windows", entry(`D:\DL\Claude-Exchange-Windows-amd64.exe`), `D:\DL\Claude-Exchange-Windows-amd64.exe`},
		"uvx":                 {"linux", `{"type":"stdio","command":"uvx","args":["claude-exchange@latest","mcp"],"env":{"A":"b"}}`, "uvx claude-exchange@latest mcp"},
	} {
		t.Run(name, func(t *testing.T) {
			h := handHost(t, tc.goos, tc.def)
			before := h.read(h.claudeJSON)
			var out bytes.Buffer
			in := h.installer(&out)
			in.opts.DryRun = true
			in.registerMCP()
			if h.read(h.claudeJSON) != before || !strings.Contains(out.String(), "would switch") {
				t.Errorf("dry run: %s", out.String())
			}
			out.Reset()
			h.installer(&out).registerMCP()
			if h.read(h.claudeJSON) != h.present() || !strings.Contains(out.String(), "from "+tc.from+" to "+h.env.LocalBin) {
				t.Errorf("install: %s\n%s", out.String(), h.read(h.claudeJSON))
			}
			writeFile(t, h.claudeJSON, before)
			if line, _ := h.repair(); h.read(h.claudeJSON) != h.present() || !strings.Contains(line, "from "+tc.from+" to ") {
				t.Errorf("sync: %s\n%s", line, h.read(h.claudeJSON))
			}
			h.calls = nil
			if line, _ := h.repair(); line != "" || len(h.calls) > 0 || fileExists(filepath.Join(h.stateDir, switchFile)) {
				t.Errorf("second sync: %q, calls %q", line, h.calls)
			}
		})
	}
}

// A sync leaves alone what is not ours, what is not there, and the entry of a
// host that does not update itself.
func TestRepairServerLeavesAlone(t *testing.T) {
	for name, text := range map[string]string{
		"another program": servers(`"claude-exchange":{"command":"/usr/bin/coins","args":["mcp"]}`),
		"none":            servers(`"other":` + mailServer),
		"broken":          `{"mcpServers":{`,
	} {
		h := handHost(t, "linux", entry(goneCopy))
		writeFile(t, h.claudeJSON, text)
		h.calls = nil
		if line, _ := h.repair(); line != "" || len(h.calls) > 0 {
			t.Errorf("%s: %q, calls %q", name, line, h.calls)
		}
	}
	h := handHost(t, "linux", entry(goneCopy))
	no := false
	h.env.Config.SelfUpdate = &no
	if line, _ := h.repair(); line != "" || len(h.calls) > 0 {
		t.Errorf("self_update false: %q, calls %q", line, h.calls)
	}
	h.env.Config.SelfUpdate = nil
	in := h.installer(io.Discard)
	in.exe = filepath.Join(h.share, "bin", "claude-exchange-linux-amd64")
	if lines := in.repairServer(); lines != nil || len(h.calls) > 0 {
		t.Errorf("not the installed program: %q, calls %q", lines, h.calls)
	}
}

// Whatever fails, the entry with its variables is not lost, and a sync does not
// try again at once.
func TestSwitchServerFails(t *testing.T) {
	for _, fail := range []string{"claude mcp remove", "claude mcp add-json"} {
		h := handHost(t, "linux", entry(goneCopy))
		before := h.read(h.claudeJSON)
		h.fail = fail
		if fail == "claude mcp add-json" { // only the new entry is refused
			program, _ := json.Marshal(h.env.LocalBin)
			h.fail += ` --scope user claude-exchange {"type":"stdio","command":` + string(program)
		}
		line, _ := h.repair()
		if !strings.Contains(line, "could not be switched") || strings.Contains(line, `"env"`) || h.read(h.claudeJSON) != before {
			t.Errorf("%s: %q\n%s", fail, line, h.read(h.claudeJSON))
		}
		h.fail, h.calls = "", nil
		if line, _ := h.repair(); line != "" || len(h.calls) > 0 {
			t.Errorf("%s, next sync: %q, calls %q", fail, line, h.calls)
		}
		t.Setenv("CLAUDE_EXCHANGE_NOW", testNow.Add(25*time.Hour).Format(time.RFC3339))
		later := h.load(t)
		later.LocalBin, later.LocalBinW = h.env.LocalBin, h.env.LocalBinW // of the system that is played
		h.env = later
		if h.repair(); h.read(h.claudeJSON) != h.present() {
			t.Errorf("%s, a day later: %s", fail, h.read(h.claudeJSON))
		}
		t.Setenv("CLAUDE_EXCHANGE_NOW", testNow.Format(time.RFC3339))
	}
}

// A run that is stopped after any call is finished by the next one, or by an
// install.
func TestSwitchServerStopped(t *testing.T) {
	for _, by := range []string{"sync", "install"} {
		for stopAt := 1; stopAt <= 2; stopAt++ {
			h := handHost(t, "linux", entry(goneCopy))
			h.stopAt = stopAt
			if _, stopped := h.repair(); !stopped {
				t.Fatal("it was not stopped")
			}
			h.stopAt = 0
			if by == "sync" {
				if line, _ := h.repair(); line == "" {
					t.Error("the sync says nothing")
				}
			} else {
				h.installer(io.Discard).registerMCP()
			}
			if h.read(h.claudeJSON) != h.present() || fileExists(filepath.Join(h.stateDir, switchFile)) {
				t.Errorf("stopped at %d, then %s: %s", stopAt, by, h.read(h.claudeJSON))
			}
		}
	}
}

// An entry under another name that runs an earlier unpacked release is switched
// too, whatever stops the first try. One that runs a later program, one that is
// gone or something else stays.
func TestSwitchOtherServers(t *testing.T) {
	dl := t.TempDir()
	older, later := filepath.Join(dl, "claude-exchange-linux-amd64"), filepath.Join(dl, "new", "claude-exchange-linux-amd64")
	writeFile(t, older, "claude-exchange 1.3.9")
	writeFile(t, later, "claude-exchange 1.4.1-dev.202612251900")
	file := func(second string) string {
		return servers(`"claude-exchange":` + entry("LOCAL") + `,"exchange2":` + entry(second) + `,"dev":` + entry(later) + `,"gone":` + entry(goneCopy) + `,"other":` + mailServer)
	}
	for stopAt := 0; stopAt <= 4; stopAt++ {
		h := handHost(t, "linux", entry(goneCopy))
		text := strings.ReplaceAll(file(older), "LOCAL", filepath.ToSlash(h.env.LocalBin))
		writeFile(t, h.claudeJSON, text)
		h.calls, h.stopAt = nil, stopAt
		line, stopped := h.repair()
		if stopped != (stopAt > 0) {
			t.Fatalf("stopped at %d: %v", stopAt, stopped)
		}
		if h.stopAt = 0; stopped {
			line, _ = h.repair()
		}
		list, err := readServers(h.claudeJSON)
		must(t, err)
		def := list.Object("exchange2")
		if !strings.Contains(line, `the MCP server "exchange2"`) || !samePath(def.String("command"), h.env.LocalBin) || def.Object("env").String("A") != "b" || fileExists(filepath.Join(h.stateDir, switchFile)) {
			t.Errorf("stopped at %d: %q\n%s", stopAt, line, h.read(h.claudeJSON))
		}
		for _, name := range []string{"dev", "gone", "other", mcpName} {
			if before, err := readServers(h.claudeJSON); err != nil || before.Object(name) == nil {
				t.Errorf("%s is gone", name)
			}
		}
		if got := list.Object("dev").String("command"); got != later {
			t.Errorf("a later program was switched to %s", got)
		}
		if line, _ := h.repair(); line != "" {
			t.Errorf("the next sync: %s", line)
		}
	}
}

// The former entry and one that the user registered: the variables of both
// stay.
func TestMigrateBesideHandEntry(t *testing.T) {
	h := newEarlierHost(t, "linux")
	writeFile(t, h.claudeJSON, servers(`"exchange":`+entry(h.env.FormerBins[0])+
		`,"claude-exchange":{"type":"stdio","command":"`+goneCopy+`","args":["mcp"],"env":{"MINE":"1"}}`))
	h.sync()
	list, err := readServers(h.claudeJSON)
	must(t, err)
	def := list.Object(mcpName)
	if vars := def.Object("env"); list.Has(formerMCPName) || !samePath(def.String("command"), h.env.LocalBin) || vars.String("MINE") != "1" || vars.String("A") != "b" {
		t.Errorf(".claude.json is %s", h.read(h.claudeJSON))
	}
}

// Doctor names an entry that runs another copy with the command that repairs
// it, and each further registration once with the command that removes it.
func TestDoctorServers(t *testing.T) {
	h := handHost(t, "linux", entry(goneCopy))
	project := filepath.Join(h.home, "proj")
	must(t, os.MkdirAll(project, 0o755))
	key, _ := json.Marshal(project)
	text := strings.TrimSuffix(servers(`"claude-exchange":`+entry(goneCopy)+`,"my cx":`+entry("/opt/x/claude-exchange")+`,"other":`+mailServer), "}") +
		`,"projects":{` + string(key) + `:{"mcpServers":{"claude-exchange":` + entry(h.env.LocalBin) + `,"coins":{"command":"/usr/bin/coins","args":["mcp"]}}},` +
		`"/gone/proj":{"mcpServers":{"cx9":` + entry(goneCopy) + `}}}}`
	writeFile(t, h.claudeJSON, text)
	var out bytes.Buffer
	if err := doctor(h.env, &out, h.run, "linux"); err == nil {
		t.Error("doctor found nothing")
	}
	for _, want := range []string{
		`MCP server "claude-exchange" runs ` + goneCopy + `, not the installed program ` + h.env.LocalBin + "\n         fix: run claude-exchange install\n",
		`as "my cx" at user scope, and runs /opt/x/claude-exchange; if you do not need that, run: claude mcp remove --scope user 'my cx'`,
		`as "claude-exchange" for the project ` + project + `, and runs ` + h.env.LocalBin + `; if you do not need that, run in the folder ` + project + `: claude mcp remove --scope local claude-exchange`,
	} {
		if strings.Count(out.String(), want) != 1 {
			t.Errorf("doctor does not say once %q:\n%s", want, out.String())
		}
	}
	if n := strings.Count(out.String(), "a second time"); n != 2 {
		t.Errorf("%d further registrations:\n%s", n, out.String())
	}
	if h.read(h.claudeJSON) != text {
		t.Error("doctor changed .claude.json")
	}
	if got := manualScopeRemove(h.env, "windows", "user", "my cx"); got != `claude mcp remove --scope user "my cx"` {
		t.Errorf("on Windows: %s", got)
	}
}
