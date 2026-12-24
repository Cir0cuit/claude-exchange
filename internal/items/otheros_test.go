package items

import (
	"strings"
	"testing"
)

// Hooks and settings written for Windows are never a question on Linux,
// also when they name no drive path.
func TestWindowsHooksWithoutADrivePathAreNotAsked(t *testing.T) {
	w := newWorld(t)
	w.settings("windows", obj{
		"hooks": obj{
			"Stop":         arr{hook("", `node "%USERPROFILE%\.claude\hooks\done.js"`, 5)},
			"PostToolUse":  arr{hook("Edit", `py -3 %LOCALAPPDATA%\tools\fmt.py`, 5)},
			"Notification": arr{hook("", "msg * done", 5)},
			"PreCompact":   arr{hook("", "node save-state.js", 5)},
		},
		"env": obj{"TOOLS": `%USERPROFILE%\tools`},
	})
	want := map[string]string{"Stop": "hidden other_os", "PostToolUse": "hidden other_os", "Notification": "hidden other_os", "PreCompact": "info written_on_other_os"}
	seen := 0
	for id, it := range w.top() {
		if event, ok := hookEvent(strings.TrimPrefix(id, "setting:")); ok {
			seen++
			if disp(it) != want[event] {
				t.Errorf("%s: %s (%s), want %s", id, disp(it), it.Why, want[event])
			}
			if event == "PreCompact" && it.Why != "a hook written on Windows; check that it runs here before you use it" {
				t.Errorf("sentence = %q", it.Why)
			}
		}
	}
	if seen != 4 {
		t.Errorf("%d hooks listed, want 4", seen)
	}
	w.want("setting:env.TOOLS", "info other_os_only")
	if sum := w.summary(); sum.Total != 0 {
		t.Errorf("summary = %+v, want nothing to review", sum)
	}
	// The same hook from a host with this OS is a question.
	w.settings("fedora", obj{"hooks": obj{"PreCompact": arr{hook("", "node save-state.js", 5)}}})
	if sum := w.summary(); sum.Total != 1 {
		t.Errorf("with the hook on fedora: %+v, want 1 to review", sum)
	}
}

// A hook script from Windows in a language that runs anywhere (Python,
// JavaScript) is still made for Windows when its text shows signs of Windows
// and none of Linux. It is not asked, and neither is the hook that runs it.
func TestWindowsHookScriptsInAnotherLanguageAreNotAsked(t *testing.T) {
	w := newWorld(t)
	w.mirror("windows", "hooks/beep.py", "import winsound, subprocess\nwinsound.Beep(800, 200)\n"+
		"subprocess.run(['powershell', '-File', r'C:\\Users\\wu\\x.ps1'])\n")
	w.mirror("windows", "hooks/launch.js", "const {execSync} = require('child_process');\n"+
		"execSync('cmd /c start \"\" \"%LOCALAPPDATA%\\\\Programs\\\\x\\\\x.exe\"');\n")
	// No sign of either OS in the text.
	w.mirror("windows", "hooks/tool.py", "import json, sys\nprint(json.load(sys.stdin).get('tool_name'))\n")
	w.mirror("windows", "hooks/done.js", "console.log('done');\n")
	w.mirror("windows", "hooks/both.js", "console.log('done');\n")
	// Signs of both: written to run on either OS.
	w.mirror("windows", "hooks/cross.py", "import os\nexe = 'tool.exe' if os.name == 'nt' else '/usr/bin/tool'\n")
	w.settings("windows", obj{"hooks": obj{
		"Stop":         arr{hook("", `python %USERPROFILE%\.claude\hooks\beep.py`, 5)},
		"Notification": arr{hook("", `node "%USERPROFILE%\.claude\hooks\done.js"`, 5)},
		"PostToolUse":  arr{hook("Bash", `node "%USERPROFILE%\.claude\hooks\both.js"`, 5)},
		"PreToolUse":   arr{hook("Bash", "node .claude/hooks/both.js", 5)},
	}})

	beep := w.want("hook_script:beep.py", "hidden other_os")
	if beep.Why != "made for Windows: runs Windows programs or paths" || len(beep.Parts) != 1 || !strings.HasPrefix(beep.Parts[0].ID, "setting:hooks.Stop.") {
		t.Errorf("beep.py: %q with parts %v", beep.Why, partIDs(beep))
	}
	w.want("hook_script:launch.js", "hidden other_os")
	// A script that shows no sign of its OS and has no hook is a question.
	w.want("hook_script:tool.py", "ask new")
	w.want("hook_script:cross.py", "ask new")
	// Its only hook is made for Windows: one line of information.
	done := w.want("hook_script:done.js", "info other_os")
	if done.Why != "the hook that runs it is made for Windows; the script itself may run here" || len(done.Parts) != 1 {
		t.Errorf("done.js: %q with parts %v", done.Why, partIDs(done))
	}
	// One of its hooks could run here: a question, with both hooks.
	if both := w.want("hook_script:both.js", "ask new"); len(both.Parts) != 2 {
		t.Errorf("both.js: parts %v", partIDs(both))
	}
	// No hook is listed on its own, and none is asked.
	for id, it := range w.top() {
		if strings.HasPrefix(id, "setting:hooks.") {
			t.Errorf("%s is listed on its own (%s)", id, disp(it))
		}
	}
	if sum := w.summary(); sum.Total != 3 {
		t.Errorf("summary = %+v, want 3 to review (tool.py, cross.py, both.js)", sum)
	}
}

// The mirror image: this host runs Windows and looks at a Linux host. Hooks
// and hook scripts made for Linux are never a question, also when they name
// no /usr/ or /home/ path.
func TestLinuxHooksAreNotAskedOnWindows(t *testing.T) {
	w := newWorld(t)
	w.env.OS = "windows"
	w.settings("fedora", obj{
		"hooks": obj{
			"PostToolUse": arr{hook("Edit", "sudo systemctl restart foo", 5)},
			"Stop":        arr{hook("", "notify-send done", 5)},
			"PreToolUse":  arr{hook("*", "bash ~/.claude/hooks/plain.sh", 5)},
		},
		// Settings whose value only works on Linux, also without a /usr/ or
		// /home/ path.
		"apiKeyHelper": "~/bin/key.sh",
		"env":          obj{"TILDE": "~/bin", "XDG": "$HOME/.x", "BRACED": "${HOME}/.y", "SCRIPT": "run.sh", "OPT": "/opt/tools", "PLAIN": "fast"},
	})
	w.mirror("fedora", "hooks/plain.sh", "#!/bin/sh\necho ok\n")
	w.mirror("fedora", "hooks/envbash.sh", "#!/usr/bin/env bash\necho ok\n")
	w.mirror("fedora", "hooks/tool.py", "print('ok')\n")
	for _, id := range []string{"setting:apiKeyHelper", "setting:env.TILDE", "setting:env.XDG", "setting:env.BRACED", "setting:env.SCRIPT", "setting:env.OPT"} {
		if it := w.want(id, "info other_os_only"); it.Why != "made for Linux only" {
			t.Errorf("%s: %q", id, it.Why)
		}
	}
	w.want("setting:env.PLAIN", "ask new")
	want := map[string]string{"PostToolUse": "hidden other_os", "Stop": "info written_on_other_os"}
	for id, it := range w.top() {
		if event, ok := hookEvent(strings.TrimPrefix(id, "setting:")); ok && disp(it) != want[event] {
			t.Errorf("%s: %s (%s), want %s", id, disp(it), it.Why, want[event])
		}
	}
	script := w.want("hook_script:plain.sh", "hidden other_os")
	if len(script.Parts) != 1 || script.Why != "made for Linux: runs Linux programs or paths" {
		t.Errorf("plain.sh: %q with parts %v", script.Why, partIDs(script))
	}
	w.want("hook_script:envbash.sh", "hidden other_os")
	// A script that shows no sign of either OS is still a question.
	w.want("hook_script:tool.py", "ask new")
	if sum := w.summary(); sum.Total != 2 {
		t.Errorf("summary = %+v, want only the neutral script and the plain setting to review", sum)
	}
}

// An MCP server that would run here is not called "made for Windows only"
// because Windows starts it through cmd /c or names the program with .exe.
func TestWrappedMCPServerStaysAChoice(t *testing.T) {
	w := newWorld(t)
	w.mcp("windows", obj{
		"wrapped": obj{"command": "cmd", "args": arr{"/c", "npx", "-y", "@scope/mcp@latest"}},
		"exe":     obj{"command": "uvx.exe", "args": arr{"some-mcp"}},
		"plain":   obj{"command": "npx", "args": arr{"-y", "plain-pkg"}},
		"winonly": obj{"command": `C:\Users\wu\tool\srv.exe`},
		"shell":   obj{"command": "powershell", "args": arr{"-File", "srv.ps1"}},
	}, nil)
	it := w.want("mcp:wrapped", "ask new")
	if l, ok := flag(it, FlagLauncher); !ok || l != "the cmd /c launcher" {
		t.Errorf("wrapped: flags %v", it.Flags)
	}
	it = w.want("mcp:exe", "ask new")
	if l, ok := flag(it, FlagLauncher); !ok || l != "the .exe ending of uvx.exe" {
		t.Errorf("exe: flags %v", it.Flags)
	}
	if it := w.want("mcp:plain", "ask new"); len(it.Flags) != 0 {
		t.Errorf("plain: flags %v", it.Flags)
	}
	w.want("mcp:winonly", "info other_os_only")
	w.want("mcp:shell", "info other_os_only")
}
