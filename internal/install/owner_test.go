package install

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	mailServer = `{"type":"http","url":"https://mail.example.invalid/mcp"}`
	mailSkill  = "---\nname: exchange\ndescription: Exchange mail\n---\nReads mail.\n"
)

func servers(entries string) string { return `{"mcpServers":{` + entries + `}}` }

// What has one of our names and is not ours stays as it is, in install and in
// uninstall, and doctor says what to do about it.
func TestForeignThingsAreLeftAlone(t *testing.T) {
	te := newTestEnv(t)
	te.fakeClaude(t)
	env := te.load(t)
	unitDir := systemdUnitDir(env)
	foreignFiles := map[string]string{
		te.claudeJSON: servers(`"exchange":` + mailServer + `,"claude-exchange":{"command":"/usr/bin/claude-exchange","args":["mcp"]}`),
		filepath.Join(te.claudeDir, "skills", "exchange", "SKILL.md"):        mailSkill,
		filepath.Join(te.claudeDir, "skills", "claude-exchange", "SKILL.md"): "---\nname: claude-exchange\n---\nTrades coins.\n",
		filepath.Join(te.claudeDir, "skills", "claude-exchange", "coins.md"): "coins\n",
		filepath.Join(unitDir, unitSync):                                     "[Unit]\nDescription=Backup\n[Service]\nExecStart=/usr/bin/backup\n",
	}
	for p, text := range foreignFiles {
		writeFile(t, p, text)
	}
	intact := func(when string) {
		t.Helper()
		for p, text := range foreignFiles {
			if got := readFile(t, p); got != text {
				t.Errorf("%s: %s is now\n%s", when, p, got)
			}
		}
	}

	f := newFakeRunner()
	out, err := runInstall(t, te, f, Options{})
	if err == nil || !strings.Contains(err.Error(), "skill, mcp, scheduler") {
		t.Errorf("install = %v\n%s", err, out)
	}
	for _, want := range []string{
		`another MCP server is registered as "claude-exchange"; it is left alone`,
		"claude mcp remove --scope user claude-exchange",
		"is not the skill of claude-exchange, so it is left alone; rename or move that folder",
		unitSync + " in " + unitDir + " is not made by claude-exchange",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("install does not say %q:\n%s", want, out)
		}
	}
	if f.called("claude") != 0 || f.called("systemctl --user enable") != 0 || fileExists(filepath.Join(unitDir, unitTimer)) {
		t.Errorf("install calls %q", f.calls)
	}
	intact("install")

	// A self-update does not write over the skill either.
	writeFile(t, env.LocalBin, "binary v2")
	if up, err := selfUpdate(env, env.LocalBin, "linux", "amd64"); err != nil || up.Skill {
		t.Errorf("self-update = %+v, %v", up, err)
	}
	intact("self-update")

	var doc bytes.Buffer
	if err := doctor(te.load(t), &doc, newFakeRunner().run, "linux"); err == nil {
		t.Error("doctor found nothing")
	}
	for _, want := range []string{`another MCP server is registered as "claude-exchange"`, "is not the skill of claude-exchange", "is not made by claude-exchange"} {
		if !strings.Contains(doc.String(), want) {
			t.Errorf("doctor does not say %q:\n%s", want, doc.String())
		}
	}

	f = newFakeRunner()
	var uout bytes.Buffer
	if err := Uninstall(Options{run: f.run, exe: env.LocalBin, goos: "linux"}, &uout); err != nil {
		t.Errorf("uninstall: %v", err)
	}
	if f.called("claude") != 0 || f.called("systemctl --user disable") != 0 || strings.Count(uout.String(), "left alone") < 5 {
		t.Errorf("uninstall calls %q\n%s", f.calls, uout.String())
	}
	intact("uninstall")
}

// A mail server called "exchange" does not keep ours from being registered
// under its own name.
func TestInstallBesideAMailServer(t *testing.T) {
	te := newTestEnv(t)
	te.fakeClaude(t)
	writeFile(t, te.claudeJSON, servers(`"exchange":`+mailServer))
	f := newFakeRunner()
	out, err := runInstall(t, te, f, Options{NoScheduler: true})
	if err != nil || f.called("claude mcp add-json --scope user claude-exchange") != 1 || f.called("claude mcp remove") != 0 {
		t.Errorf("%v, calls %q\n%s", err, f.calls, out)
	}
}

// Install replaces what an earlier version of ours made under the former
// names, and uninstall removes it.
func TestFormerNames(t *testing.T) {
	te := newTestEnv(t)
	te.fakeClaude(t)
	env := te.load(t)
	former := env.FormerBins[0]
	formerSkill := filepath.Join(te.claudeDir, "skills", "exchange")
	setUp := func() {
		writeFile(t, former, "old program")
		writeFile(t, te.claudeJSON, servers(`"exchange":{"type":"stdio","command":"`+filepath.ToSlash(former)+`","args":["mcp"]}`))
		writeFile(t, filepath.Join(formerSkill, "SKILL.md"), "---\nname: exchange\n---\n`~/.local/share/claude-exchange/cx`\n")
		writeFile(t, filepath.Join(te.claudeDir, "settings.json"),
			`{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"`+filepath.ToSlash(former)+` hook session-start"}]}]}}`)
	}
	setUp()
	f := newFakeRunner()
	out, err := runInstall(t, te, f, Options{NoScheduler: true})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	calls := strings.Join(f.calls, "\n")
	add, remove := strings.Index(calls, "claude mcp add-json --scope user claude-exchange"), strings.Index(calls, "claude mcp remove --scope user exchange")
	if add < 0 || remove < add {
		t.Errorf("the new server must be there before the old one goes:\n%s", calls)
	}
	settings := readFile(t, filepath.Join(te.claudeDir, "settings.json"))
	if strings.Contains(settings, "/cx hook") || strings.Count(settings, "hook session-start") != 1 || fileExists(formerSkill) {
		t.Errorf("the former hook or skill is still there:\n%s", settings)
	}
	if !fileExists(former) {
		t.Error("open sessions still use the former program")
	}

	// A failed registration keeps the old one.
	setUp()
	f = newFakeRunner()
	f.fail["claude mcp add-json"] = true
	if out, err := runInstall(t, te, f, Options{NoScheduler: true}); err == nil || f.called("claude mcp remove") != 0 {
		t.Errorf("%v, calls %q\n%s", err, f.calls, out)
	}

	setUp()
	f = newFakeRunner()
	var uout bytes.Buffer
	if err := Uninstall(Options{run: f.run, exe: env.LocalBin, goos: "linux"}, &uout); err != nil {
		t.Errorf("uninstall: %v", err)
	}
	if f.called("claude mcp remove --scope user exchange") != 1 || fileExists(former) || fileExists(formerSkill) ||
		readFile(t, filepath.Join(te.claudeDir, "settings.json")) != "{}" {
		t.Errorf("uninstall left something of the former names; calls %q\n%s", f.calls, uout.String())
	}
}

// An unreadable .claude.json proves nothing, so nothing is removed.
func TestBrokenClaudeJSON(t *testing.T) {
	te := newTestEnv(t)
	te.fakeClaude(t)
	writeFile(t, te.claudeJSON, `{"mcpServers": {`)
	f := newFakeRunner()
	if _, err := runInstall(t, te, f, Options{NoScheduler: true}); err == nil || f.called("claude") != 0 {
		t.Errorf("install = %v, calls %q", err, f.calls)
	}
	env := te.load(t)
	if err := Uninstall(Options{run: f.run, exe: env.LocalBin, goos: "linux"}, &bytes.Buffer{}); err == nil || f.called("claude") != 0 {
		t.Errorf("uninstall = %v, calls %q", err, f.calls)
	}
}

func TestScheduledTaskOwner(t *testing.T) {
	te := newTestEnv(t)
	env := te.load(t)
	env.LocalBinW = `D:\A & B\claude-exchange\claude-exchangew.exe`
	const query = "schtasks /Query /TN ClaudeExchangeSync /XML"
	for name, tc := range map[string]struct {
		xml    string
		remove int
	}{
		"ours":                  {string(taskXML(env.LocalBinW, testNow, false)), 1},
		"ours, the former name": {`<Exec><Command>C:\Users\alex\AppData\Local\claude-exchange\cxw.exe</Command><Arguments>sync --quiet</Arguments></Exec>`, 1},
		"another program":       {`<Exec><Command>C:\Tools\backup.exe</Command></Exec>`, 0},
		"ours and another":      {`<Command>C:\Users\alex\AppData\Local\claude-exchange\cxw.exe</Command><Command>C:\Tools\backup.exe</Command>`, 0},
		"nothing to read":       {"", 0},
	} {
		f := newFakeRunner()
		f.outputs[query] = tc.xml
		in := &installer{w: &bytes.Buffer{}, env: env, run: f.run, goos: "windows"}
		in.removeScheduler()
		if got := f.called("schtasks /Delete"); got != tc.remove {
			t.Errorf("%s: deleted %d times", name, got)
		}
		in.installScheduler()
		if got := f.called("schtasks /Create"); got != tc.remove || (len(in.problems) == 0) != (tc.remove == 1) {
			t.Errorf("%s: created %d times, problems %q", name, got, in.problems)
		}
	}
}

func TestSkillState(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "skill")
	if got := skillState(dir); got != absent {
		t.Errorf("no folder: %v", got)
	}
	must(t, os.MkdirAll(dir, 0o755))
	if got := skillState(dir); got != absent {
		t.Errorf("empty folder: %v", got)
	}
	writeFile(t, filepath.Join(dir, "SKILL.md"), "")
	if got := skillState(dir); got != absent {
		t.Errorf("empty SKILL.md: %v", got)
	}
	writeFile(t, filepath.Join(dir, "notes.md"), "mine")
	if got := skillState(dir); got != foreign {
		t.Errorf("notes beside an empty SKILL.md: %v", got)
	}
	writeFile(t, filepath.Join(dir, "SKILL.md"), skillText("v1"))
	if got := skillState(dir); got != mine {
		t.Errorf("our skill: %v", got)
	}
}
