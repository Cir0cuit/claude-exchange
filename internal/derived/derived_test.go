package derived

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func folder(t *testing.T, names ...string) []os.DirEntry {
	t.Helper()
	dir := t.TempDir()
	for _, n := range names {
		var err error
		if strings.HasSuffix(n, "/") {
			err = os.Mkdir(filepath.Join(dir, n), 0o755)
		} else {
			err = os.WriteFile(filepath.Join(dir, n), nil, 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func TestDirs(t *testing.T) {
	for _, c := range []struct {
		name         string
		holds        []string
		dir, scratch string
	}{
		{"out", []string{"CMakeCache.txt", "Makefile"}, BuildFolder, BuildFolder},
		{"out", []string{"meson-private/", "build.ninja"}, BuildFolder, BuildFolder},
		{"src", []string{"CMakeCache.txt", "CMakeLists.txt", "main.cpp"}, "", ""}, // configured in place
		{"env", []string{"pyvenv.cfg", "bin/"}, PythonEnv, PythonEnv},
		{"python3.14", []string{"os.py", "site.py", "this.py"}, "", PythonEnv}, // may belong to a sent program,
		{"target", []string{"CACHEDIR.TAG", "debug/"}, Cache, Cache},
		{"gobuild", []string{"00/", "ff/", "trim.txt"}, Cache, Cache},
		{"prof", []string{"Local State", "Default/"}, "", BrowserProfile},
		{"ff", []string{"places.sqlite", "prefs.js"}, "", BrowserProfile},
		{"hist", []string{"places.sqlite", "query.py"}, "", ""}, // a copied database being studied
		{"ls", []string{"Local State", "read.py"}, "", ""},
		{"cpython-3.14.1-linux", []string{"bin/", "lib/"}, "", PythonEnv},
		{".cargo", []string{"config.toml"}, "", ""},
		{".cargo", []string{"registry/"}, "", Cache},
		{"cache", []string{"mesa_shader_cache/", "fish/"}, "", Cache},
		{"wp", []string{"system.reg", "drive_c/"}, "", WinePrefix},
		{"site-packages", []string{"x.py"}, "", PythonEnv},
		// Names alone prove nothing: a hand-written build folder stays.
		{"build", []string{"build.sh", "notes.md"}, "", ""},
		{"cache", []string{"cache.go"}, "", ""},
		{"work", []string{"os.py"}, "", ""},
	} {
		entries := folder(t, c.holds...)
		if got := Dir(entries); got != c.dir {
			t.Errorf("Dir(%v) = %q, want %q", c.holds, got, c.dir)
		}
		if got := ScratchDir(c.name, entries); got != c.scratch {
			t.Errorf("ScratchDir(%s, %v) = %q, want %q", c.name, c.holds, got, c.scratch)
		}
	}
}

func TestFiles(t *testing.T) {
	dir := t.TempDir()
	pad := strings.Repeat("x", sniffFrom)
	for _, c := range []struct{ name, content, want string }{
		{"a.o", "x", Compiled},
		{"libz.so.1.3", "x", Compiled},
		{"Tool.AppImage", "x", Compiled},
		{"tool", "\x7fELF" + pad, Compiled},
		{"setup.bin", "MZ" + pad, Compiled},
		{"make_images.py", "MZ" + pad, ""}, // text by name: not opened
		{"run", "#!/bin/sh\n" + pad, ""},
		{"shot.png", "\x89PNG\r\n" + pad, ""},
		{"notes.so.md", "x", ""},
		{"cube.obj", "v 0 0 0", ""},
		{"unit.obj", "L\x01\x00\x00", Compiled},
		{"claude.json.bak", `{"oauthAccount": {"emailAddress": "x"}}`, Account},
		{"data.json", `{"account": 1}`, ""},
		{".credentials.json", "{}", Account},
		{".claude.json", "{}", Account},
		{".claude.json.backup", "{}", Account},
		{"claude.json", "{}", ""},
	} {
		path := filepath.Join(dir, c.name)
		if err := os.WriteFile(path, []byte(c.content), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := File(path, c.name, int64(len(c.content))); got != c.want {
			t.Errorf("File(%s) = %q, want %q", c.name, got, c.want)
		}
	}
}
