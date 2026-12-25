package ours

import (
	"strings"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/core/ojson"
)

func TestProgram(t *testing.T) {
	for path, want := range map[string]bool{
		"/home/alex/.local/share/claude-exchange/claude-exchange":          true,
		"/home/alex/.local/share/claude-exchange/cx":                       true,
		`C:\Users\alex\AppData\Local\claude-exchange\claude-exchangew.exe`: true,
		"C:/Users/alex/AppData/Local/claude-exchange/cx.exe":               true,
		"$HOME/.local/share/claude-exchange/claude-exchange":               true,
		"D:/Data/claude-exchange/claude-exchange.exe":                      true, // known
		"/usr/bin/claude-exchange":                                         false,
		"/opt/claude-exchange/claude-exchange":                             false,
		"/home/alex/.local/share/claude-exchange/other":                    false,
		"/home/alex/.local/share/claude-exchange-tools/cx":                 false,
		"claude-exchange": false,
		"cx":              false,
		"":                false,
	} {
		if got := Program(path, `D:\Data\claude-exchange\claude-exchange.exe`, ""); got != want {
			t.Errorf("Program(%q) = %v", path, got)
		}
	}
}

func TestHookCommand(t *testing.T) {
	const bin = "/home/alex/.local/share/claude-exchange/claude-exchange"
	for cmd, want := range map[string]bool{
		bin + " hook session-start":                                      true,
		`"` + bin + `" hook session-end`:                                 true,
		`"/home/a b/.local/share/claude-exchange/cx" hook session-start`: true,
		bin + " hook session-started":                                    false,
		bin + " status":                                                  false,
		`"` + bin:                                                        false,
		"/opt/claude-exchange/cx hook session-start":                     false,
		"python3 /x/claude-exchange/log.py hook session-start":           false,
		"echo " + bin + " hook session-start":                            false,
	} {
		if got := HookCommand(cmd); got != want {
			t.Errorf("HookCommand(%q) = %v", cmd, got)
		}
	}
}

func TestServer(t *testing.T) {
	for text, want := range map[string]bool{
		`{"type":"stdio","command":"/home/alex/.local/share/claude-exchange/claude-exchange","args":["mcp"]}`: true,
		`{"command":"C:\\Users\\alex\\AppData\\Local\\claude-exchange\\cx.exe","args":["mcp"]}`:               true,
		`{"type":"http","url":"https://mail.example.invalid/mcp"}`:                                            false,
		`{"command":"npx","args":["-y","exchange-mail-mcp"]}`:                                                 false,
		`{"command":"/usr/local/bin/claude-exchange","args":["mcp"]}`:                                         false,
		`{"command":"/home/alex/.local/share/claude-exchange/cx","args":["status"]}`:                          false,
		`{}`: false,
	} {
		def, err := ojson.ParseObject([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		if got := Server(def); got != want {
			t.Errorf("Server(%s) = %v", text, got)
		}
	}
	if Server(nil) {
		t.Error("no entry counts as ours")
	}
}

// A copy of the program in any folder counts for an entry with our name only.
func TestEntry(t *testing.T) {
	run := func(command, args string) string {
		return `{"type":"stdio","command":"` + command + `","args":` + args + `}`
	}
	const mcp = `["mcp"]`
	for text, want := range map[string]bool{
		run("/home/alex/dl/claude-exchange/claude-exchange-linux-amd64", mcp):                        true,
		run("/home/alex/dl/claude-exchange-linux-arm64", mcp):                                        true,
		run(`C:\\Users\\alex\\Downloads\\Claude-Exchange-Windows-AMD64.EXE`, mcp):                    true,
		run("D:/dl/claude-exchangew-windows-amd64.exe", mcp):                                         true,
		run("/home/alex/dl/cx-linux-amd64", mcp):                                                     true,
		run("/home/alex/.local/bin/claude-exchange", mcp):                                            true,
		run("claude-exchange", mcp):                                                                  true,
		`{"command":"/opt/x/claude-exchange","args":["mcp"],"env":{"A":"b"}}`:                        true,
		run("uvx", `["claude-exchange","mcp"]`):                                                      true,
		run("/home/alex/.local/bin/uvx", `["claude-exchange@latest","mcp"]`):                         true,
		run("uvx.exe", `["claude-exchange==1.4.5","mcp"]`):                                           true,
		run("uvx", `["--from","claude-exchange","claude-exchange","mcp"]`):                           true,
		run("uvx", `["--python=3.13","-q","--from=claude-exchange@1.4.5","claude-exchange","mcp"]`):  true,
		run("uv", `["tool","run","claude-exchange","mcp"]`):                                          true,
		run("cmd", `["/c","uvx","claude-exchange","mcp"]`):                                           true,
		run("pipx", `["run","claude-exchange","mcp"]`):                                               true,
		run(`C:\\Py\\pipx.exe`, `["run","--spec","claude-exchange==1.4.5","claude-exchange","mcp"]`): true,
		run("python", `["-m","claude_exchange","mcp"]`):                                              true,
		run("/home/alex/venv/bin/python3.13", `["-I","-m","claude_exchange","mcp"]`):                 true,
		run("py.exe", `["-3.13","-m","claude_exchange","mcp"]`):                                      true,
		run("python3", `["-m","pipx","run","claude-exchange","mcp"]`):                                true,
		run("python3", `["-m","coins","mcp"]`):                                                       false,
		run("python3", `["-m","claude_exchange"]`):                                                   false,
		run("python3", `["-m","claude_exchange","sync"]`):                                            false,
		run("python3", `["claude_exchange","mcp"]`):                                                  false,
		run("python-tools", `["-m","claude_exchange","mcp"]`):                                        false,
		run("pipx", `["claude-exchange","mcp"]`):                                                     false,
		run("pipx", `["run","--pip-args=x","claude-exchange","mcp"]`):                                false,
		run("/usr/bin/cx", mcp):                                                                      false,
		run("/home/alex/dl/claude-exchange-tools", mcp):                                              false,
		run("/home/alex/dl/claude-exchange-linux-amd64", `["mcp","--more"]`):                         false,
		run("/home/alex/dl/claude-exchange-linux-amd64", `["status"]`):                               false,
		run("/home/alex/dl/claude-exchange-linux-amd64", `[["mcp"]]`):                                false,
		run("bash", `["-c","claude-exchange mcp"]`):                                                  false,
		run("uvx", `["claude-exchange-tools","mcp"]`):                                                false,
		run("uvx", `["--from","coins","claude-exchange","mcp"]`):                                     false,
		run("uvx", `["--with","coins","claude-exchange","mcp"]`):                                     false,
		run("uvx", `["--from"]`):                                                                     false,
		run("uvx", mcp):                                                                              false,
		run("cmd", `["/c"]`):                                                                         false,
		`{"type":"http","command":"claude-exchange","args":["mcp"]}`:                                 false,
		`{}`: false,
	} {
		def, err := ojson.ParseObject([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		if got := Entry(Name, def); got != want {
			t.Errorf("Entry(%s) = %v", text, got)
		}
		if got := Unpacked(def); got != (want && strings.Contains(strings.ToLower(def.String("command")), "-amd64") || want && strings.Contains(def.String("command"), "-arm64")) {
			t.Errorf("Unpacked(%s) = %v", text, got)
		}
		if Entry(FormerName, def) || Entry("other", def) {
			t.Errorf("%s counts under another name", text)
		}
	}
	if Entry(Name, nil) {
		t.Error("no entry counts as ours")
	}
}

func TestSkill(t *testing.T) {
	const body = "---\nRun `~/.local/share/claude-exchange/cx status`.\n"
	for text, want := range map[string]bool{
		"---\nname: exchange\n" + body: true,
		"---\r\nname: claude-exchange\r\n---\r\n~/.local/share/claude-exchange/claude-exchange\r\n": true,
		"---\nname: mail\n" + body: false,
		"---\nname: exchange\ndescription: Exchange mail\n---\nSend mail.\n":   false,
		"---\nname: claude-exchange\n---\nTrade coins with claude-exchange.\n": false,
		"": false,
	} {
		if got := Skill(text); got != want {
			t.Errorf("Skill(%q) = %v", text, got)
		}
	}
}

func TestUnit(t *testing.T) {
	for text, want := range map[string]bool{
		"[Unit]\nDescription=x\n[Service]\nExecStart=/home/alex/.local/share/claude-exchange/cx sync --quiet\n":                             true,
		"[Unit]\n[Service]\nExecStart=/bin/true\nExecStop=\"/home/a b/.local/share/claude-exchange/claude-exchange\" sync --quiet --wait\n": true,
		"[Unit]\nDescription=claude-exchange: sync every 15 minutes\n\n[Timer]\nOnUnitActiveSec=15min\n":                                    true,
		"[Unit]\n[Service]\nExecStart=\"C:\\a\\.local\\share\\claude-exchange\\cx\" sync --quiet\n":                                         true, // \\ is doubled in units
		"[Unit]\nDescription=claude-exchange: something\n[Service]\nExecStart=/usr/bin/backup\n":                                            false,
		"[Unit]\nDescription=Mail\n[Timer]\nOnUnitActiveSec=15min\n":                                                                        false,
	} {
		if got := Unit(text); got != want {
			t.Errorf("Unit(%q) = %v", text, got)
		}
	}
}

func TestRenamed(t *testing.T) {
	for line, want := range map[string]string{
		"/home/alex/.local/share/claude-exchange/cx hook session-start":                     "/home/alex/.local/share/claude-exchange/claude-exchange hook session-start",
		`"/home/a b/.local/share/claude-exchange/cx" hook session-start --more`:             `"/home/a b/.local/share/claude-exchange/claude-exchange" hook session-start --more`,
		"C:/Users/alex/AppData/Local/claude-exchange/cx.exe hook session-start":             "C:/Users/alex/AppData/Local/claude-exchange/claude-exchange.exe hook session-start",
		`C:\Users\alex\AppData\Local\claude-exchange\CXW.EXE hook session-start`:            `C:\Users\alex\AppData\Local\claude-exchange\claude-exchangew.EXE hook session-start`,
		`"D:\data\cx.exe" hook session-start`:                                               `"D:\data\claude-exchange.exe" hook session-start`, // known
		"/home/alex/.local/share/claude-exchange/claude-exchange hook session-start":        "",
		"/usr/bin/cx hook session-start":                                                    "",
		"/home/alex/.local/share/claude-exchange/cx status":                                 "",
		"echo /home/alex/.local/share/claude-exchange/cx hook session-start && do-the-rest": "",
	} {
		got, ok := Renamed(line, "hook session-start", `D:\data\cx.exe`)
		if want == "" {
			want = line
		}
		if got != want || ok != (want != line) {
			t.Errorf("Renamed(%q) = %q, %v", line, got, ok)
		}
	}
}

func TestNamesFormerProgram(t *testing.T) {
	for text, want := range map[string]bool{
		"/home/alex/.local/share/claude-exchange/cx":                                 true,
		`bash -c "~/.local/share/claude-exchange/cx status | head"`:                  true,
		"$HOME/.local/share/claude-exchange/cx;true":                                 true,
		`C:\Users\alex\AppData\Local\claude-exchange\cxw.exe sync`:                   true,
		`%LOCALAPPDATA%\claude-exchange\cx.exe`:                                      true,
		"${env:LOCALAPPDATA}/claude-exchange/cx status":                              true,
		"/home/alex/.local/share/claude-exchange/claude-exchange hook session-start": false,
		"/mnt/data/claude-exchange/bin/cx-linux-amd64":                               false,
		"/home/alex/.local/share/claude-exchange/cx.old":                             false,
		"/usr/bin/cx status": false,
	} {
		if got := NamesFormerProgram(text); got != want {
			t.Errorf("NamesFormerProgram(%q) = %v", text, got)
		}
	}
}
