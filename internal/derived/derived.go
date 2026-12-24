// Package derived recognises files that a program made or downloaded and
// can make again: build folders, Python environments, package caches,
// browser profiles, compiled files. They are large, they usually work only
// on the OS they were made on, and nothing in them was written by hand, so
// they do not belong on the share.
package derived

import (
	"bytes"
	"io/fs"
	"os"
	"path"
	"regexp"
	"strings"
)

// Reasons returned by the functions of this package, as shown to the user.
const (
	BuildFolder    = "build folder"
	PythonEnv      = "Python environment"
	Cache          = "cache"
	BrowserProfile = "browser profile"
	WinePrefix     = "Wine prefix"
	Compiled       = "compiled or packaged file"
	Account        = "account file"
	Key            = "key file"
)

// Dir looks at what a folder holds and returns why the whole folder is
// derived, or "". The reasons are those that hold wherever the folder is: a
// build folder, a Python environment or a cache made on one OS is of no use
// on another.
func Dir(entries []fs.DirEntry) string {
	has := names(entries)
	// A project configured in its own source folder also holds the cache
	// file; there only the compiled files are left out, not the sources.
	source := has["CMakeLists.txt"] || has["meson.build"] || has[".git"]
	switch {
	case !source && (has["CMakeCache.txt"] || has["meson-private"]):
		return BuildFolder
	case has["pyvenv.cfg"]:
		return PythonEnv
	case has["CACHEDIR.TAG"]:
		return Cache
	case has["trim.txt"] && has["00"] && has["ff"]: // Go's build cache
		return Cache
	}
	return ""
}

// ScratchDir is Dir plus what is derived only in a session's scratch
// folder: caches known by name and the profiles of test browsers and Wine.
func ScratchDir(name string, entries []fs.DirEntry) string {
	if why := scratchNames[name]; why != "" {
		return why
	}
	if why := Dir(entries); why != "" {
		return why
	}
	has := names(entries)
	switch {
	case has["os.py"] && has["site.py"] && has["this.py"],
		strings.HasPrefix(name, "cpython-") && (has["bin"] || has["python.exe"]):
		return PythonEnv
	case has["registry"] && name == ".cargo", has[".package-cache"]:
		return Cache
	case name == "cache" && cacheHolds(entries):
		return Cache
	case has["Local State"] && (has["Default"] || has["Last Version"]),
		(has["places.sqlite"] || has["cookies.sqlite"]) && (has["prefs.js"] || has["times.json"] || has["compatibility.ini"]):
		return BrowserProfile
	case has["system.reg"] && has["drive_c"]:
		return WinePrefix
	}
	return ""
}

// scratchNames are folders derived whatever they hold.
var scratchNames = map[string]string{
	"CMakeFiles": BuildFolder, ".godot": Cache,
	"site-packages": PythonEnv, "dist-packages": PythonEnv, ".venv": PythonEnv, ".tox": PythonEnv,
	".cache": Cache, ".ccache": Cache, ".mypy_cache": Cache, ".pytest_cache": Cache, ".ruff_cache": Cache,
	".npm": Cache, "_cacache": Cache, "http-v2": Cache, ".gradle": Cache, ".rustup": Cache,
	"qmlcache": Cache, "generated_completions": Cache, "mesa_shader_cache": Cache, "mesa_shader_cache_db": Cache,
}

// cacheHolds recognises a redirected XDG_CACHE_HOME by what programs put
// into it.
func cacheHolds(entries []fs.DirEntry) bool {
	for _, e := range entries {
		switch n := e.Name(); {
		case n == "qmlcache", n == "fontconfig", strings.HasPrefix(n, "mesa_shader_cache"), strings.HasPrefix(n, "ksycoca"):
			return true
		}
	}
	return false
}

func names(entries []fs.DirEntry) map[string]bool {
	m := make(map[string]bool, len(entries))
	for _, e := range entries {
		m[e.Name()] = true
	}
	return m
}

// compiledExt are extensions of files made by compilers and packagers.
var compiledExt = set(
	".o", ".lo", ".a", ".la", ".so", ".dll", ".dylib", ".lib", ".exe", ".pdb", ".ilk", ".ko",
	".gch", ".pch", ".gcda", ".gcno", ".rlib", ".rmeta", ".class", ".pyc", ".pyo",
	".qmlc", ".jsc", ".gmo", ".kcache",
	".whl", ".rpm", ".deb", ".apk", ".msi", ".appimage", ".flatpak", ".iso",
)

// ambiguousExt are also extensions of text files (3D models, Modelica, Jest
// snapshots); the content decides.
var ambiguousExt = set(".obj", ".mo", ".snap")

// textExt are extensions of what a session writes itself: scripts, notes,
// patches, data in text form.
var textExt = set(
	".md", ".txt", ".log", ".csv", ".tsv", ".json", ".jsonl", ".yml", ".yaml", ".toml", ".ini", ".conf", ".cfg",
	".patch", ".diff", ".sh", ".bash", ".fish", ".ps1", ".bat", ".cmd", ".py", ".js", ".mjs", ".cjs", ".ts", ".tsx",
	".jsx", ".go", ".rs", ".c", ".h", ".cc", ".cpp", ".hpp", ".cs", ".java", ".kt", ".rb", ".pl", ".lua", ".sql",
	".qml", ".html", ".css", ".svg", ".xml", ".cmake", ".awk", ".sed", ".service", ".desktop", ".rules",
)

func set(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

// soVersion matches a versioned shared library such as libfoo.so.6.1.
var soVersion = regexp.MustCompile(`\.so(\.[0-9]+)+$`)

// sniffFrom is the size below which a file is not opened to look for a
// program: no compiled program is smaller.
const sniffFrom = 4096

// Text reports whether name has the extension of a script, a note or other
// text a session writes.
func Text(name string) bool {
	return textExt[strings.ToLower(path.Ext(name))]
}

// File returns why a file in a scratch folder is derived, or "". It reads
// the first bytes only of files whose name says nothing about them.
func File(full, name string, size int64) string {
	if name == ".credentials.json" || strings.HasPrefix(name, ".claude.json") {
		return Account
	}
	ext := strings.ToLower(path.Ext(name))
	if ext == ".key" {
		return Key
	}
	if ambiguousExt[ext] {
		if hasNUL(full) {
			return Compiled
		}
		return ""
	}
	if ext != ".jsonl" && (ext == ".bak" || strings.Contains(strings.ToLower(name), "json")) && holdsAccount(full) {
		return Account
	}
	if compiledExt[ext] || soVersion.MatchString(name) {
		return Compiled
	}
	if size >= sniffFrom && !textExt[ext] && isProgram(full) {
		return Compiled
	}
	return ""
}

// accountData matches the account and login fields of Claude Code's files.
var accountData = regexp.MustCompile(`"(oauthAccount|claudeAiOauth)"\s*:\s*\{`)

// holdsAccount reports whether a JSON file, whatever it was renamed to, is a
// copy of Claude Code's account or login data. Files here are at most 2 MB.
func holdsAccount(full string) bool {
	data, err := os.ReadFile(full)
	return err == nil && accountData.Match(data)
}

func hasNUL(full string) bool {
	f, err := os.Open(full)
	if err != nil {
		return false
	}
	defer f.Close()
	b := make([]byte, 512)
	n, _ := f.Read(b)
	return bytes.IndexByte(b[:n], 0) >= 0
}

// isProgram reports whether a file starts like an ELF, Windows or macOS
// program or a static library.
func isProgram(full string) bool {
	f, err := os.Open(full)
	if err != nil {
		return false
	}
	defer f.Close()
	var b [8]byte
	if n, _ := f.Read(b[:]); n < len(b) {
		return false
	}
	head := string(b[:])
	for _, magic := range []string{"\x7fELF", "MZ", "!<arch>\n", "\xcf\xfa\xed\xfe", "\xca\xfe\xba\xbe"} {
		if strings.HasPrefix(head, magic) {
			return true
		}
	}
	return false
}
