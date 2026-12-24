package bank

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestToolSaveFilesAndDirectories(t *testing.T) {
	newShare(t)
	env := envAs(t, "fedora", "2026-12-01T10:00:00Z")
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "title.py"), "print('v1')\n")
	writeFile(t, filepath.Join(src, "assets", "logo.svg"), "<svg/>")
	writeFile(t, filepath.Join(src, "assets", "sub", "a.txt"), "a")
	writeFile(t, filepath.Join(src, "assets", "node_modules", "x.js"), "x")
	writeFile(t, filepath.Join(src, "assets", ".git", "HEAD"), "ref")
	if err := os.Symlink(filepath.Join(src, "title.py"), filepath.Join(src, "assets", "link.py")); err != nil {
		t.Logf("no symlink support: %v", err)
	}
	writeFile(t, filepath.Join(src, "README.md"), "readme")

	m, rep, err := ToolSave(env, Manifest{
		Name: "title-card", Description: "Render a title card", Language: "python",
		OS: []string{"linux", "windows"}, Deps: Deps{Python: []string{"pillow"}}, OriginSession: "s1",
	}, []FileSpec{
		{Src: filepath.Join(src, "title.py")},
		{Src: filepath.Join(src, "assets")},
		{Src: filepath.Join(src, "README.md"), Dest: "docs/README.md"},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	dir := env.SharePath("tools", "title-card")
	if m.Dir != dir || rep.Files != 4 || len(rep.Items) != 3 {
		t.Errorf("Dir %q, report %+v", m.Dir, rep)
	}
	for _, rel := range []string{"title.py", "assets/logo.svg", "assets/sub/a.txt", "docs/README.md", "tool.json"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
			t.Errorf("missing %s: %v", rel, err)
		}
	}
	for _, rel := range []string{"assets/node_modules", "assets/.git", "assets/link.py"} {
		if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel))); err == nil {
			t.Errorf("%s should have been skipped", rel)
		}
	}

	var stored map[string]any
	if err := json.Unmarshal([]byte(readFile(t, filepath.Join(dir, "tool.json"))), &stored); err != nil {
		t.Fatal(err)
	}
	if stored["created"] != "2026-12-01" || stored["origin_host"] != "fedora" || stored["status"] != "reusable" {
		t.Errorf("tool.json = %v", stored)
	}
	if _, ok := stored["Dir"]; ok {
		t.Error("tool.json must not store Dir")
	}
	if !strings.HasPrefix(readFile(t, filepath.Join(dir, "tool.json")), "{\n  \"name\": \"title-card\",\n  \"description\"") {
		t.Error("tool.json does not follow the DESIGN field order")
	}

	// Second save from another host: overwrite one file, keep created,
	// merge empty fields, no tested entry.
	env = envAs(t, "windows", "2026-12-19T10:00:00Z")
	writeFile(t, filepath.Join(src, "title.py"), "print('v2')\n")
	m, rep, err = ToolSave(env, Manifest{Name: "title-card", Notes: "now with v2"},
		[]FileSpec{{Src: filepath.Join(src, "title.py")}, {Src: filepath.Join(src, "README.md"), Dest: `docs\README.md`}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Files != 1 || rep.Unchanged != 1 || rep.BackedUp != 1 {
		t.Errorf("second save report = %+v", rep)
	}
	if got := readFile(t, filepath.Join(dir, ".prev", "title.py")); got != "print('v1')\n" {
		t.Errorf(".prev/title.py = %q", got)
	}
	if got := readFile(t, filepath.Join(dir, "title.py")); got != "print('v2')\n" {
		t.Errorf("title.py = %q", got)
	}
	if m.Created != "2026-12-01" || m.Updated != "2026-12-19" || m.OriginHost != "fedora" || m.OriginSession != "s1" ||
		m.Description != "Render a title card" || m.Notes != "now with v2" || len(m.Deps.Python) != 1 {
		t.Errorf("merged manifest = %+v", m)
	}
	if len(m.TestedOn) != 1 || m.TestedOn[0] != (Tested{"fedora", "2026-12-01"}) {
		t.Errorf("tested_on = %v", m.TestedOn)
	}
	m, _, err = ToolSave(env, Manifest{Name: "title-card"}, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.TestedOn) != 2 || m.TestedOn[1] != (Tested{"windows", "2026-12-19"}) {
		t.Errorf("tested_on after test = %v", m.TestedOn)
	}
	m, _, _ = ToolSave(env, Manifest{Name: "title-card"}, nil, true)
	if len(m.TestedOn) != 2 {
		t.Errorf("same host and day was appended twice: %v", m.TestedOn)
	}
	assertSharePerms(t, env.ShareRoot)
}

func TestToolSaveDotDestCopiesFolderContents(t *testing.T) {
	env := newEnv(t)
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "run.sh"), "echo hi\n")
	writeFile(t, filepath.Join(src, "tool.json"), `{"name":"evil"}`)
	m, rep, err := ToolSave(env, Manifest{Name: "greeter", Description: "Say hi"}, []FileSpec{{Src: src, Dest: "."}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(m.Dir, "run.sh")); got != "echo hi\n" {
		t.Errorf("run.sh = %q", got)
	}
	if !strings.Contains(readFile(t, filepath.Join(m.Dir, "tool.json")), `"greeter"`) || len(rep.Skipped) != 1 {
		t.Errorf("a source tool.json replaced the manifest (skipped %v)", rep.Skipped)
	}
}

func TestToolSaveRefusesEscapes(t *testing.T) {
	env := newEnv(t)
	src := t.TempDir()
	file := filepath.Join(src, "a.txt")
	writeFile(t, file, "a")
	cases := []struct {
		spec FileSpec
		want string
	}{
		{FileSpec{Src: file, Dest: "../a.txt"}, "leaves the tool folder"},
		{FileSpec{Src: file, Dest: "x/../../a.txt"}, "leaves the tool folder"},
		{FileSpec{Src: file, Dest: `..\a.txt`}, "leaves the tool folder"},
		{FileSpec{Src: file, Dest: "/etc/a.txt"}, "relative"},
		{FileSpec{Src: file, Dest: `\a.txt`}, "relative"},
		{FileSpec{Src: file, Dest: "."}, "needs a file name"},
		{FileSpec{Src: file, Dest: "tool.json"}, "reserved"},
		{FileSpec{Src: file, Dest: ".prev/a.txt"}, "reserved"},
		{FileSpec{Src: file, Dest: "sub/a:b.txt"}, "must not contain"},
		{FileSpec{Src: "a.txt"}, "not an absolute path"},
		{FileSpec{Src: filepath.Join(src, "missing")}, "does not exist"},
	}
	for _, c := range cases {
		_, _, err := ToolSave(env, Manifest{Name: "t1", Description: "d"}, []FileSpec{c.spec}, false)
		wantErr(t, err, c.want)
	}
	if _, err := os.Stat(env.SharePath("tools", "t1")); err == nil {
		t.Error("a refused save still created the tool folder")
	}
	_, _, err := ToolSave(env, Manifest{Name: "t2"}, nil, false)
	wantErr(t, err, "needs a description")
}

func TestToolsIndexAndQuery(t *testing.T) {
	env := newEnv(t)
	save := func(m Manifest) {
		t.Helper()
		if _, _, err := ToolSave(env, m, nil, false); err != nil {
			t.Fatal(err)
		}
	}
	save(Manifest{Name: "zip-it", Description: "Pack folders", Language: "go", OS: []string{"linux", "windows"}})
	save(Manifest{Name: "alpha", Description: "First tool", Language: "python", OS: []string{"linux"}, Notes: "needs FFMPEG"})
	if err := os.MkdirAll(env.SharePath("tools", "broken"), 0o777); err != nil {
		t.Fatal(err)
	}
	save(Manifest{Name: "mid", Description: "Middle", OS: []string{"linux"}})

	want := "- **alpha** (python; linux) — First tool\n" +
		"- **broken** () — (no usable tool.json: " // prefix; the rest is the error
	got := readFile(t, env.SharePath("tools", "INDEX.md"))
	if !strings.HasPrefix(got, want) || !strings.HasSuffix(got, "- **mid** (linux) — Middle\n- **zip-it** (go; linux, windows) — Pack folders\n") {
		t.Errorf("INDEX.md =\n%s", got)
	}

	cases := []struct {
		query string
		want  []string
	}{
		{"", []string{"alpha", "broken", "mid", "zip-it"}},
		{"ffmpeg", []string{"alpha"}},
		{"PACK", []string{"zip-it"}},
		{"zip", []string{"zip-it"}},
		{"nothing-matches", nil},
	}
	for _, c := range cases {
		tools, err := Tools(env, c.query)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, m := range tools {
			names = append(names, m.Name)
			if m.Dir != env.SharePath("tools", m.Name) {
				t.Errorf("Dir of %s = %q", m.Name, m.Dir)
			}
		}
		if strings.Join(names, ",") != strings.Join(c.want, ",") {
			t.Errorf("Tools(%q) = %v, want %v", c.query, names, c.want)
		}
	}
}
