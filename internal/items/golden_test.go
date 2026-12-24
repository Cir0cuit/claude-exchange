package items

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// goldenDecisions is a decisions file in the form earlier versions of claude-exchange wrote it: every
// difference of goldenWorld, declined, with the ids and content hashes of
// those versions. Ids and hashes must never change, or the decisions of
// existing installs are lost. Do not write this file again to make a failing
// test pass; only a change of goldenWorld itself calls for new hashes.
const goldenDecisions = "testdata/decisions-earlier.json"

// goldenWorld is a made-up setup with every kind of item in it. Its content
// is fixed: no temp path is part of anything that is hashed.
func goldenWorld(w *world) {
	// This host.
	w.local("CLAUDE.md", "# Instructions\n\n## Local rule\n\nKeep it local.\n\n## Test on a copy\n\nNever touch the original.\n\n# graphify\n- Written by the tool itself.\n")
	w.settings("", obj{
		"model": "opus", "effortLevel": "medium",
		"env":            obj{"SHARED": "1", "CHANGED": "a"},
		"deniedServers":  arr{obj{"serverName": "a"}, obj{"serverName": "b"}},
		"modelSettings":  obj{"big": obj{"effort": "high"}},
		"skillOverrides": obj{"pack:web": "on"},
		"enabledPlugins": obj{"poplar@poplar": true},
		"statusLine":     obj{"type": "command", "command": "sh ~/.claude/statusline.sh"},
		"hooks":          obj{"PreToolUse": arr{hook("Bash", "true", 5)}},
	})
	w.local("plugins/installed_plugins.json", js(obj{"version": 2, "plugins": obj{"poplar@poplar": arr{obj{"scope": "user", "version": "1.0.0"}}}}))
	w.local("plugins/known_marketplaces.json", js(obj{"poplar": obj{"source": obj{"source": "github", "repo": "someone/poplar"}}}))
	w.skill("", "garden", "Garden plans, the shell edition.", map[string]string{".garden_version": "1.4.102\n"})
	w.skill("", "same", "The same skill.", map[string]string{"scripts/run.sh": "echo same\n"})
	w.local("agents/judge.md", "---\nname: judge\ndescription: Judges things\n---\nbody\n")
	w.local("commands/git/ship.md", "ship v1\n")
	w.local("rules/style.md", "Be brief.\n")
	w.mcp("", obj{
		"crate": obj{"command": "uvx", "args": arr{"crate"}},
		"relay": obj{"command": "/usr/local/bin/relay"},
		"same":  obj{"type": "stdio", "command": "npx", "args": arr{"same"}},
	}, nil)

	// fedora, another Linux.
	w.mirror("fedora", "CLAUDE.md", "# Instructions\n\n## Local rule\n\nKeep it local.\n\n## Test on a copy\n\nNever touch the original, ever.\n\n## Check the units\n\nMetric only.\n\n# graphify\n- Written by the tool itself. (fedora)\n")
	w.settings("fedora", obj{
		"model": "opus", "effortLevel": "high", "enableWorkflows": true, "feedbackDrafts": "notify",
		"env":            obj{"SHARED": "1", "CHANGED": "b", "NEW_VAR": "x"},
		"deniedServers":  arr{obj{"serverName": "b"}, obj{"serverName": "z"}},
		"modelSettings":  obj{"big": obj{"effort": "medium"}, "small": obj{"effort": "low"}},
		"skillOverrides": obj{"pack:web": "off", "garden": "user-invocable-only"},
		"enabledPlugins": obj{"poplar@poplar": true, "nectar@synced": false},
		"statusLine":     obj{"type": "command", "command": "sh ~/.claude/other-statusline.sh"},
		"hooks": obj{
			"PreToolUse": arr{hook("Bash", "true", 5), hook("*", "python3 ~/.claude/hooks/gate.py", 600)},
			"Stop":       arr{hook("", "sh ~/.claude/hooks/notify.sh", 5)},
		},
	})
	w.mirror("fedora", "plugins/installed_plugins.json", js(obj{"version": 2, "plugins": obj{
		"poplar@poplar": arr{obj{"scope": "user", "version": "1.0.0"}},
		"tool@market":   arr{obj{"scope": "user", "version": "2.1.0"}},
	}}))
	w.mirror("fedora", "plugins/known_marketplaces.json", js(obj{
		"poplar": obj{"source": obj{"source": "github", "repo": "someone/poplar"}},
		"market": obj{"source": obj{"source": "github", "repo": "x/market"}},
	}))
	w.skill("fedora", "garden", "Garden plans, the shell edition, older.", map[string]string{".garden_version": "1.4.99\n"})
	w.skill("fedora", "same", "The same skill.", map[string]string{"scripts/run.sh": "echo same\n"})
	w.skill("fedora", "pdf-tools", "Reads PDF files with pdftotext.", map[string]string{"scripts/read.sh": "#!/bin/sh\npdftotext \"$1\" -\n", "install.sh": "#!/bin/sh\necho install\n"})
	w.mirror("fedora", "agents/judge.md", "---\nname: judge\ndescription: Judges things\n---\nbody, changed\n")
	w.mirror("fedora", "agents/web.md", "---\nname: web\ndescription: Browses\n---\nbody\n")
	w.mirror("fedora", "commands/git/ship.md", "ship v2\n")
	w.mirror("fedora", "commands/review.md", "review it\n")
	w.mirror("fedora", "rules/style.md", "Be brief and plain.\n")
	w.mirror("fedora", "rules/tests.md", "Test first.\n")
	w.mirror("fedora", "hooks/notify.sh", "#!/bin/sh\nnotify-send done\n")
	w.mirror("fedora", "hooks/gate.py", "print('gate')\n")
	w.mcp("fedora", obj{
		"crate":   obj{"command": "uvx", "args": arr{"crate", "--fast"}},
		"relay":   obj{"command": "/opt/relay/bin/relay"},
		"same":    obj{"args": arr{"same"}, "command": "npx", "type": "stdio"},
		"flatbed": obj{"command": "/home/u/Flatbed/.venv/bin/python", "args": arr{"-m", "flatbed"}, "env": obj{"FLATBED_MODE": "usb"}},
	}, obj{"/home/u/dev/app": obj{"db": obj{"command": "db-mcp", "args": arr{"--local"}}}})
	w.note("fedora", "-home-u", "tone", "feedback", "Prefers short answers.")
	w.note("fedora", "-home-u-dev-app", "build", "project", "The build needs 8 GB.")

	// windows.
	w.mirror("windows", "CLAUDE.md", "# Code Comments (MANDATORY)\r\n\r\nFull sentences.\r\n\r\n# Test on a copy\r\nNever touch the original.\r\n\r\n# Backup jobs\r\nCopies go to C:\\Windows\\Temp\\jobs.\r\n")
	gauge := func(arg string) string { return `python "C:\Users\wu\.claude\skills\gauge\scripts\hook.py" ` + arg }
	w.settings("windows", obj{
		"model": "sonnet", "effortLevel": "high", "enableWorkflows": true,
		"env":                    obj{"SHARED": "1", "TOOL_PATH": `C:\Tools\bin`},
		"worktree":               obj{"baseRef": "fresh"},
		"deniedServers":          arr{obj{"serverName": "b"}},
		"modelSettings":          obj{"big": obj{"effort": "max"}},
		"enabledPlugins":         obj{"poplar@poplar": false, "nectar@synced": false, "suspect@suspect-marketplace": true},
		"extraKnownMarketplaces": obj{"extra": obj{"source": obj{"source": "github", "repo": "x/extra"}}},
		"permissions":            obj{"allow": arr{"PowerShell(Get-ChildItem:*)"}},
		"autoUpdatesChannel":     "latest",
		"statusLine":             obj{"type": "command", "command": "python C:/Users/wu/.claude/skills/gauge/scripts/status.py"},
		"hooks": obj{
			"PreToolUse":   arr{hook("*", gauge("pre"), 10), hook("mcp__seeker__.*", `powershell -NoProfile -File "C:\Users\wu\.claude\hooks\start-engine.ps1"`, 30)},
			"SessionStart": arr{hook("startup", gauge("start"), 10), hook("", `"C:/Users/wu/AppData/Local/claude-exchange/cx.exe" hook session-start`, 15)},
		},
	})
	w.mirror("windows", "plugins/installed_plugins.json", js(obj{"version": 2, "plugins": obj{
		"poplar@poplar":               arr{obj{"scope": "user", "version": "1.0.0"}},
		"cobalt@official":             arr{obj{"scope": "project", "projectPath": `C:\Users\wu\dev`}},
		"suspect@suspect-marketplace": arr{obj{"scope": "user"}},
	}}))
	w.mirror("windows", "plugins/known_marketplaces.json", js(obj{
		"poplar":              obj{"source": obj{"source": "github", "repo": "someone/poplar"}},
		"suspect-marketplace": obj{"source": obj{"source": "github", "repo": "someone/suspect-marketplace"}},
	}))
	w.skill("windows", "gauge", "Install with `python scripts/install.py`. State is kept in %LOCALAPPDATA%\\gauge on Windows and in ~/.cache/gauge on Linux.",
		map[string]string{"scripts/install.py": "print('install')\n", "scripts/hook.py": "print('hook')\n", "scripts/status.py": "print('status')\n"})
	w.skill("windows", "garden", "Garden plans, the PowerShell edition.", map[string]string{".garden_version": "1.4.113\n"})
	w.skill("windows", "same", "The same skill.\r", map[string]string{"scripts/run.sh": "echo same\r\n"})
	w.skill("windows", "wintidy", strings.Join(winLines, "\n"), map[string]string{"agents/wintidy-judge.md": "judge\n"})
	w.skill("windows", "regatta", "Reads C:\\Users\\wu\\orchard\\journal\\x; scripts also run from ~/bin and /usr/local/bin.", nil)
	w.skill("windows", "suspect-helper", "A banned skill.", nil)
	w.skill("windows", "exchange", "Installed by cx itself.", nil)
	w.mirror("windows", "agents/wintidy-judge.md", "judge\n")
	w.mirror("windows", "agents/web.md", "---\r\nname: web\r\ndescription: Browses\r\n---\r\nbody\r\n")
	w.mirror("windows", "commands/review.md.bak", "an old copy\n")
	w.mirror("windows", "hooks/start-engine.ps1", "Start-Process engine\n")
	w.mcp("windows", obj{
		"crate":    obj{"command": "uvx", "args": arr{"crate", "--slow"}},
		"relay":    obj{"command": `C:\Tools\relay\relay.exe`},
		"same":     obj{"type": "stdio", "command": "npx", "args": arr{"same"}},
		"winpanel": obj{"command": "uvx", "args": arr{"--directory", `C:\Users\wu\tools\winpanel`, "run"}},
		"flatbed":  obj{"command": `C:\Users\wu\Flatbed\.venv\Scripts\python.exe`, "args": arr{"-m", "flatbed"}},
		"exchange": obj{"type": "stdio", "command": "C:/Users/wu/AppData/Local/claude-exchange/cx.exe", "args": arr{"mcp"}},
	}, obj{"C:/Users/wu/dev": obj{"db": obj{"command": "db-mcp"}}})
	w.note("windows", "C--Users-wu", "tone-copy", "feedback", "Prefers short answers.")
	w.note("windows", "C--Users-wu", "locker", "project", "The locker has two shelves.")
	w.note("windows", "C--Users-wu", "Stair_Notes", "", "The stair has ten steps.")
	writeFile(w.t, filepath.Join(w.share, "memory", "locker.md"), "---\nname: locker\ndescription: In the bank\n---\nThe locker has one shelf.\n")
}

// The ids and content hashes are those of earlier versions: every decision
// they recorded still names a difference with exactly that content, there
// is no difference they did not know, and with their file in place nothing is
// left to review. An upgrade asks nothing again.
func TestDecisionsOfEarlierVersions(t *testing.T) {
	w := newWorld(t)
	goldenWorld(w)
	data, err := os.ReadFile(goldenDecisions)
	if err != nil {
		t.Fatal(err)
	}
	golden := map[string]earlierDecision{}
	if err := json.Unmarshal(data, &golden); err != nil {
		t.Fatal(err)
	}
	if len(golden) < 60 {
		t.Fatalf("%s holds %d decisions; the fixture has more differences than that", goldenDecisions, len(golden))
	}
	writeFile(t, decisionsPath(w.env), string(data))

	now := map[string]string{} // "<id>@<host>" → content hash, as this version sees it
	for _, memory := range []bool{false, true} {
		p, err := run(w.env, nil, memory)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range p.nodes {
			for _, c := range n.all {
				now[c.key()] = c.it.Hash
				for _, part := range c.parts {
					now[part.key()] = part.it.Hash
				}
			}
			if !n.it.Decided {
				t.Errorf("%s from %v is not decided by the earlier file (%s)", n.it.ID, n.it.Sources, disp(n.it))
			}
		}
	}
	var keys []string
	for key := range golden {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	kinds := map[string]bool{}
	for _, key := range keys {
		kind, _, _ := strings.Cut(key, ":")
		kinds[kind] = true
		switch hash, ok := now[key]; {
		case !ok:
			t.Errorf("the earlier file decides %s; this version has no such difference", key)
		case hash != golden[key].Hash:
			t.Errorf("%s: content hash %s, the earlier file has %s", key, hash, golden[key].Hash)
		}
	}
	for key := range now {
		if _, ok := golden[key]; !ok {
			t.Errorf("%s is a difference the earlier file does not list", key)
		}
	}
	for _, kind := range AllKinds() {
		if !kinds[kind] {
			t.Errorf("the fixture has no item of kind %s", kind)
		}
	}

	// Nothing is left: nothing to review, nothing for information, nothing
	// hidden, no memory note to sort.
	if sum := w.summary(); sum.Total != 0 || sum.Later != 0 || sum.Info != 0 || sum.Hidden != 0 {
		t.Errorf("summary with the earlier decisions = %+v", sum)
	}
	if list := w.diff(Filter{}); len(list) != 0 {
		t.Errorf("still listed: %v", ids(list))
	}
	if n, _, err := PendingMemories(w.env); err != nil || n != 0 {
		t.Errorf("%d memory notes still to sort, %v", n, err)
	}
	// And the other way: what this version records, earlier ones can read.
	if err := Decide(w.env, "setting:worktree", "", DecisionMerged, "now wanted"); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(decisionsPath(w.env))
	if err != nil {
		t.Fatal(err)
	}
	old := map[string]earlierDecision{}
	if err := json.Unmarshal(after, &old); err != nil || len(old) != len(golden) || old["setting:worktree@windows"].Decision != DecisionMerged {
		t.Errorf("an earlier version reads this file as %d decisions (%v), worktree = %+v", len(old), err, old["setting:worktree@windows"])
	}
}
