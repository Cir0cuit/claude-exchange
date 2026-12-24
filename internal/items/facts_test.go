package items

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/core/ojson"
)

// mirrorSide is host's mirror as Diff reads it.
func (f *fixture) mirrorSide(host string) side {
	return side{env: f.env, host: host, dir: f.env.ClaudeDirOf(host), json: f.env.ClaudeJSONOf(host), mirror: true, cache: loadHashCache(f.env)}
}

func entriesByKey(t *testing.T, s side, kind string) map[string]entry {
	t.Helper()
	list, err := collect(s, kind)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]entry{}
	for _, e := range list {
		m[e.key] = e
	}
	return m
}

func TestSettingEntriesKeepTheValue(t *testing.T) {
	f := newFixture(t)
	f.mirror("windows", "settings.json", `{
  "theme": "dark",
  "deniedMcpServers": [{"serverName": "a"}, {"serverName": "b"}],
  "worktree": {"baseRef": "fresh"},
  "env": {"TOOL_MODE": "off"},
  "hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "tool check"}]}]}
}`)
	got := entriesByKey(t, f.mirrorSide("windows"), KindSetting)
	if v := got["theme"].val; v != "dark" {
		t.Errorf("theme value = %#v", v)
	}
	if list, ok := got["deniedMcpServers"].val.([]any); !ok || len(list) != 2 {
		t.Errorf("list value = %#v", got["deniedMcpServers"].val)
	}
	if o, ok := got["worktree"].val.(*ojson.Object); !ok || o.String("baseRef") != "fresh" {
		t.Errorf("record value = %#v", got["worktree"].val)
	}
	if v := got["env.TOOL_MODE"].val; v != "off" {
		t.Errorf("env member value = %#v", v)
	}
	hooks := 0
	for key, e := range got {
		if strings.HasPrefix(key, "hooks.PreToolUse.") {
			hooks++
			if hookKey("PreToolUse", e.val) != "PreToolUse\nBash\ntool check" {
				t.Errorf("hook value = %#v", e.val)
			}
		}
		// The value is what the hash was made of.
		if e.hash != canonHash(e.val) {
			t.Errorf("%s: value and hash do not belong together", key)
		}
	}
	if hooks != 1 || len(got) != 5 {
		t.Errorf("entries = %d, hook entries = %d", len(got), hooks)
	}
}

func TestMCPEntriesKeepDefinitionAndProject(t *testing.T) {
	f := newFixture(t)
	writeFile(t, f.env.ClaudeJSONOf("windows"), `{
  "mcpServers": {"tool": {"command": "npx", "args": ["-y", "tool"]}},
  "projects": {"C:/Users/wu/dev": {"mcpServers": {"db": {"command": "db-mcp"}}}}
}`)
	got := entriesByKey(t, f.mirrorSide("windows"), KindMCP)
	tool, db := got["tool"], got["C--Users-wu-dev/db"]
	if o, ok := tool.val.(*ojson.Object); !ok || o.String("command") != "npx" || tool.project != "" {
		t.Errorf("user server = %#v, project %q", tool.val, tool.project)
	}
	if o, ok := db.val.(*ojson.Object); !ok || o.String("command") != "db-mcp" || db.project != "C:/Users/wu/dev" {
		t.Errorf("project server = %#v, project %q", db.val, db.project)
	}
	if len(got) != 2 {
		t.Errorf("entries = %v", got)
	}
}

func TestPluginEntriesKeepTheFacts(t *testing.T) {
	f := newFixture(t)
	f.mirror("windows", "settings.json", `{"enabledPlugins": {"on@m": true, "off@m": false, "listed-off@m": false, "odd@m": "yes"}}`)
	f.mirror("windows", "plugins/installed_plugins.json", `{"version": 2, "plugins": {
  "on@m": [{"scope": "user"}],
  "off@m": [{"scope": "user"}],
  "odd@m": [{"scope": "user"}],
  "unlisted@m": [{"scope": "user"}],
  "project@m": [{"scope": "project", "projectPath": "C:/Users/wu/dev"}]
}}`)
	got := entriesByKey(t, f.mirrorSide("windows"), KindPlugin)
	state := func(b *bool) string {
		switch {
		case b == nil:
			return "unset"
		case *b:
			return "on"
		}
		return "off"
	}
	for id, want := range map[string]struct {
		installed, projectOnly bool
		enabled                string
	}{
		"on@m":         {true, false, "on"},
		"off@m":        {true, false, "off"},
		"listed-off@m": {false, false, "off"},
		"odd@m":        {true, false, "unset"}, // not a yes or no
		"unlisted@m":   {true, false, "unset"},
		"project@m":    {true, true, "unset"},
	} {
		e, ok := got[id]
		if !ok || e.installed != want.installed || e.projectOnly != want.projectOnly || state(e.enabled) != want.enabled {
			t.Errorf("%s: installed %v, project only %v, enabled %s (present %v); want %+v", id, e.installed, e.projectOnly, state(e.enabled), ok, want)
		}
		if o, isObj := e.val.(*ojson.Object); !isObj || o.Has("installed") != want.installed {
			t.Errorf("%s: value = %#v", id, e.val)
		}
	}
	if len(got) != 6 {
		t.Errorf("entries = %d", len(got))
	}
}

func TestSkillEntriesKeepVersionInstallerAndFolders(t *testing.T) {
	f := newFixture(t)
	skill := func(name, frontmatter string, files map[string]string) {
		f.mirror("windows", "skills/"+name+"/SKILL.md", "---\nname: "+name+"\n"+frontmatter+"---\nbody\n")
		for rel, content := range files {
			f.mirror("windows", "skills/"+name+"/"+rel, content)
		}
	}
	skill("by-file", "version: 9.9\n", map[string]string{".tool_version": "1.4.113", "docs/VERSION": "7.7"})
	skill("by-file-v", "", map[string]string{"VERSION": "v2.10.0\r\nbuilt today\r\n"})
	skill("by-frontmatter", "version: 1.4\n", nil)
	skill("by-metadata", "metadata:\n  version: 3\n", nil)
	skill("bad-file", "version: 1.0.1\n", map[string]string{"version.txt": "nightly build\n"})
	skill("no-version", "", map[string]string{"versions.md": "# Versions\n1.0\n", "conversion.py": "import os\n"})
	skill("installer-in-scripts", "", map[string]string{"scripts/install.py": "print(1)\n", "scripts/install.ps1": "Write-Host 1\n", "docs/install.sh": "x\n", "scripts/sub/install.sh": "x\n", "INSTALL.md": "how to install\n", "install.txt": "notes\n"})
	skill("installer-in-root", "", map[string]string{"install.sh": "echo 1\n", "scripts/install.py": "print(1)\n"})
	skill("installer-windows-only", "", map[string]string{"install.ps1": "Write-Host 1\n", "installer.py": "x\n", "reinstall.sh": "x\n"})
	skill("folders", "", map[string]string{
		"README.md":      "Data is in C:\\Users\\wu\\proj\\data and C:\\Users\\wu\\Downloads\\x.\n",
		"scripts/run.py": "ROOT = r'C:\\Users\\wu\\proj\\x'\nOTHER = 'C:/Users/wu/store/y'\nTEMPLATE = 'C:/Users/username/sample/z'\n",
		"state/log.json": "C:\\Users\\wu\\working-data\\x", // working data is not read
	})

	s := f.mirrorSide("windows")
	got := entriesByKey(t, s, KindSkill)
	for name, want := range map[string][2]string{
		"by-file":        {"1.4.113", versionFromFile}, // the root file wins over the frontmatter and over docs/
		"by-file-v":      {"2.10.0", versionFromFile},
		"by-frontmatter": {"1.4", versionFromFrontmatter},
		"by-metadata":    {"3", versionFromFrontmatter},
		"bad-file":       {"1.0.1", versionFromFrontmatter},
		"no-version":     {"", ""},
	} {
		if e := got[name]; e.version != want[0] || e.versionKind != want[1] {
			t.Errorf("%s: version %q from %q, want %q from %q", name, e.version, e.versionKind, want[0], want[1])
		}
	}
	for name, want := range map[string]string{
		"installer-in-scripts":   "scripts/install.py", // this fixture host is not Windows
		"installer-in-root":      "install.sh",
		"installer-windows-only": "install.ps1",
		"folders":                "",
	} {
		if e := got[name]; e.installer != want {
			t.Errorf("%s: installer %q, want %q", name, e.installer, want)
		}
	}
	if e := got["folders"]; !reflect.DeepEqual(e.refs, []string{"username/sample", "wu/proj", "wu/store"}) {
		t.Errorf("home folders = %v", e.refs)
	}
	if e := got["by-file"]; e.refs != nil {
		t.Errorf("a skill without paths has folders %v", e.refs)
	}

	// On Windows the PowerShell installer is the one to name.
	if got := pickInstaller("windows", []string{"scripts/install.py", "scripts/install.ps1", "install.sh"}); got != "scripts/install.ps1" {
		t.Errorf("on windows: installer %q", got)
	}
	if got := pickInstaller("windows", []string{"install.sh"}); got != "install.sh" {
		t.Errorf("on windows, only a shell installer: %q", got)
	}

	// None of this is part of the hash: the skill is the same skill.
	before := got["folders"].hash
	s.cache.save(false)
	if again := entriesByKey(t, f.mirrorSide("windows"), KindSkill)["folders"]; again.hash != before || !reflect.DeepEqual(again.refs, got["folders"].refs) {
		t.Errorf("with a warm cache: hash %s refs %v, cold: hash %s refs %v", again.hash, again.refs, before, got["folders"].refs)
	}
}

func TestHashCacheFile(t *testing.T) {
	f := newFixture(t)
	f.mirror("windows", "skills/s/SKILL.md", "---\nname: s\n---\nUses C:\\Users\\wu\\proj\\x and /home/u/lab/y.\n")
	oldCache := filepath.Join(f.env.StateDir, "hash-cache.json")
	writeFile(t, oldCache, `{"/some/file": {"s": 1, "m": 2, "h": "1:abc"}}`)

	if _, err := Pending(f.env); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(f.env.StateDir, "hash-cache-2.json"))
	if err != nil {
		t.Fatal(err)
	}
	cache := map[string]cachedFile{}
	if err := json.Unmarshal(data, &cache); err != nil || len(cache) != 1 {
		t.Fatalf("cache = %s (%v)", data, err)
	}
	for path, c := range cache {
		if !strings.HasSuffix(path, "SKILL.md") || !reflect.DeepEqual(c.X, []string{"wu/proj", "u/lab"}) || !c.Abs || c.Sum == "" {
			t.Errorf("cached %s = %+v", path, c)
		}
	}
	// The cache of the older format is removed once the new one is saved,
	// and its entries were not taken over.
	if _, err := os.Stat(oldCache); !os.IsNotExist(err) {
		t.Error("hash-cache.json is still there")
	}
	if strings.Contains(string(data), "/some/file") {
		t.Error("entries of the old cache were taken over")
	}

	// A warm cache answers without reading the file: same size and time,
	// other content, and the cached folders are still returned.
	skillMD := filepath.Join(f.env.ClaudeDirOf("windows"), "skills", "s", "SKILL.md")
	// The cache holds resolved paths; the temp folder may be a link or, on
	// Windows, a short name.
	skillMD, err = filepath.EvalSymlinks(skillMD)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(skillMD)
	content, _ := os.ReadFile(skillMD)
	if err := os.WriteFile(skillMD, []byte(strings.Repeat("x", len(content))), 0o644); err != nil {
		t.Fatal(err)
	}
	os.Chtimes(skillMD, st.ModTime(), st.ModTime())
	sum, abs, refs, ok := loadHashCache(f.env).fileSum(skillMD)
	if !ok || !abs || !reflect.DeepEqual(refs, []string{"wu/proj", "u/lab"}) || sum != cache[skillMD].Sum {
		t.Errorf("warm cache: sum %q abs %v refs %v ok %v", sum, abs, refs, ok)
	}
	// A file that changed is read again.
	later := st.ModTime().Add(time.Minute)
	os.Chtimes(skillMD, later, later)
	if _, abs, refs, _ := loadHashCache(f.env).fileSum(skillMD); abs || refs != nil {
		t.Errorf("changed file answered from the cache: abs %v refs %v", abs, refs)
	}
	// Binary and very large files give no folders.
	bin := filepath.Join(t.TempDir(), "blob")
	os.WriteFile(bin, []byte("/home/u/lab/y\x00\x01"), 0o644)
	if _, abs, refs, ok := loadHashCache(f.env).fileSum(bin); !ok || abs || refs != nil {
		t.Errorf("binary file: abs %v refs %v ok %v", abs, refs, ok)
	}
	big := filepath.Join(t.TempDir(), "big.txt")
	os.WriteFile(big, []byte("/home/u/lab/y\n"+strings.Repeat("word ", 220000)), 0o644)
	if _, abs, refs, ok := loadHashCache(f.env).fileSum(big); !ok || abs || refs != nil {
		t.Errorf("file over 1 MiB: abs %v refs %v ok %v", abs, refs, ok)
	}
	if _, _, _, ok := loadHashCache(f.env).fileSum(filepath.Join(t.TempDir(), "none")); ok {
		t.Error("a missing file has a sum")
	}
}

func TestMemoryEntriesKeepTypeAndProject(t *testing.T) {
	f := newFixture(t)
	f.mirror("windows", "projects/C--Users-wu/memory/pref.md", "---\ndescription: A preference\nmetadata:\n  type: feedback\n---\nbody one\n")
	f.mirror("windows", "projects/C--Users-wu-dev-app/memory/fact.md", "---\ndescription: A fact\ntype: project\n---\nbody two\n")
	f.mirror("windows", "projects/C--Users-wu-dev-app/memory/both.md", "---\ntype: user\nmetadata:\n  type: reference\n---\nbody three\n")
	f.mirror("windows", "projects/a%3Ab/memory/plain.md", "no frontmatter\n")
	writeFile(t, filepath.Join(f.share, "memory", "banked.md"), "---\ndescription: In the bank\nmetadata:\n  type: user\n---\nbody\n")

	got := map[string]entry{}
	for _, e := range memoryEntries(f.mirrorSide("windows"), time.Time{}) {
		got[e.key] = e
	}
	for key, want := range map[string][2]string{
		"C--Users-wu/pref":         {"feedback", "C--Users-wu"},
		"C--Users-wu-dev-app/fact": {"project", "C--Users-wu-dev-app"},
		"C--Users-wu-dev-app/both": {"reference", "C--Users-wu-dev-app"}, // metadata.type first
		"a:b/plain":                {"", "a:b"},                          // the folder name as it is on the host
	} {
		e, ok := got[key]
		if !ok || e.memType != want[0] || e.memProject != want[1] {
			t.Errorf("%s: type %q project %q (present %v), want %v", key, e.memType, e.memProject, ok, want)
		}
	}
	if len(got) != 4 {
		t.Errorf("entries = %d", len(got))
	}
	bank := bankEntries(f.env)
	if len(bank) != 1 || bank[0].memType != "user" || bank[0].memProject != "" {
		t.Errorf("bank entries = %+v", bank)
	}
}

func TestSelectHostsKeepsHostInfo(t *testing.T) {
	f := newFixture(t)
	f.hostInfo("windows", "windows", "wu", `C:\Users\wu`)
	f.hostInfo("fedora-root", "linux", "root", "/root")
	f.hostInfo("fedora", "linux", "u", f.env.Home) // this host
	f.mirror("seed", "CLAUDE.md", "# A\nx\n")      // a mirror without host.json
	writeFile(t, filepath.Join(f.share, "hosts", "broken", "host.json"), "{")

	all, err := selectHosts(f.env, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	byName := map[string]core.HostInfo{}
	for _, h := range all {
		names = append(names, h.Host)
		byName[h.Host] = h
	}
	if !reflect.DeepEqual(names, []string{"broken", "fedora-root", "seed", "windows"}) {
		t.Fatalf("hosts = %v", names)
	}
	if w := byName["windows"]; w.OS != "windows" || w.User != "wu" || w.Home != `C:\Users\wu` {
		t.Errorf("windows = %+v", w)
	}
	if r := byName["fedora-root"]; r.OS != "linux" || r.User != "root" || r.Home != "/root" {
		t.Errorf("fedora-root = %+v", r)
	}
	// Nothing is known about these two: the OS stays empty, never guessed.
	for _, name := range []string{"seed", "broken"} {
		if h := byName[name]; h.OS != "" || h.User != "" || h.Home != "" {
			t.Errorf("%s = %+v", name, h)
		}
	}

	// A chosen list keeps its order, drops repeats and keeps the facts.
	some, err := selectHosts(f.env, []string{" windows ", "fedora-root", "windows"})
	if err != nil || len(some) != 2 || some[0].Host != "windows" || some[0].OS != "windows" || some[1].Host != "fedora-root" || some[1].Home != "/root" {
		t.Errorf("chosen hosts = %+v, %v", some, err)
	}
	if _, err := selectHosts(f.env, []string{"fedora"}); err == nil || !strings.Contains(err.Error(), "this host") {
		t.Errorf("this host: %v", err)
	}
	if _, err := selectHosts(f.env, []string{"nowhere"}); err == nil || !strings.Contains(err.Error(), "broken, fedora-root, seed, windows") {
		t.Errorf("unknown host: %v", err)
	}
}
