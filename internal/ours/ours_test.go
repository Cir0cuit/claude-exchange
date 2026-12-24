package ours

import (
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
		"[Unit]\n[Service]\nExecStart=\"C:\\\\a\\\\.local\\\\share\\\\claude-exchange\\\\cx\" sync --quiet\n":                               true, // \\ is doubled in units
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
