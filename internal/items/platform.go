package items

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/core/ojson"
)

// This file holds the facts about operating systems that the sorting of
// differences needs: which text or definition is made for the other OS,
// which hooks are the same hook, which home folders a skill names and which
// paths a definition needs. The OS is always passed in, never read from
// runtime.GOOS, and the file system is reached through a prober, so tests
// can play Windows or a second Linux user.

const osWindows = "windows"

// prober answers questions about this host's file system.
type prober interface {
	DirExists(path string) bool
	Exists(path string) bool
	Glob(pattern string) []string
}

// osProber asks the real file system.
type osProber struct{}

func (osProber) DirExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

func (osProber) Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (osProber) Glob(pattern string) []string {
	m, _ := filepath.Glob(pattern)
	sort.Strings(m)
	return m
}

// memoProber remembers every answer of another prober for one run.
type memoProber struct {
	inner prober
	mu    sync.Mutex
	dirs  map[string]bool
	files map[string]bool
	globs map[string][]string
}

func newMemoProber(inner prober) *memoProber {
	return &memoProber{inner: inner, dirs: map[string]bool{}, files: map[string]bool{}, globs: map[string][]string{}}
}

func (m *memoProber) DirExists(path string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.dirs[path]
	if !ok {
		v = m.inner.DirExists(path)
		m.dirs[path] = v
	}
	return v
}

func (m *memoProber) Exists(path string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.files[path]
	if !ok {
		v = m.inner.Exists(path)
		m.files[path] = v
	}
	return v
}

func (m *memoProber) Glob(pattern string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.globs[pattern]
	if !ok {
		v = m.inner.Glob(pattern)
		m.globs[pattern] = v
	}
	return v
}

// joinPath joins path elements the way osName writes paths.
func joinPath(osName string, elem ...string) string {
	sep := "/"
	if osName == osWindows {
		sep = `\`
	}
	return strings.Join(elem, sep)
}

// marker is one sign that a text was written for an OS: an expression, and
// the plain strings one of which every match of it contains. Looking for
// those strings first spares the expression on texts that cannot match,
// which is most of the cost of sorting.
type marker struct {
	re   *regexp.Regexp
	lits []string
	fold bool // lits are lower case and are looked for in any letter case
	// keep, when set, reports whether the match text[start:end] counts.
	keep func(text string, start, end int) bool
}

// Markers of text written for Windows (W1 to W6).
var winMarkers = []marker{
	{re: driveRE, lits: []string{`:\`, ":/"}},
	{re: regexp.MustCompile(`(?i)\b(?:powershell|pwsh)(?:\.exe)?\b`), lits: []string{"powershell", "pwsh"}, fold: true},
	{re: regexp.MustCompile(`(?i)\bcmd(?:\.exe)?\s+/c\b`), lits: []string{"cmd"}, fold: true},
	{re: regexp.MustCompile(`(?i)[A-Za-z0-9_)\]*]\.(?:ps1|psm1|bat|cmd|exe|dll|msi)\b`), lits: []string{".ps1", ".psm1", ".bat", ".cmd", ".exe", ".dll", ".msi"}, fold: true},
	{re: winVarRE, lits: []string{"%"}, keep: isWinVar},
	{re: psEnvRE, lits: []string{"$env:"}},
}

// markerSet names the marker expressions above and below. It is kept with
// the counts in the hash cache: raise it whenever an expression changes, so
// that counts made with the old expressions are made again.
const markerSet = 3

var (
	// winVarRE matches a Windows variable such as %USERPROFILE% or %TMP%.
	// The name has three characters or more, so the formats of printf and
	// strftime ("%d%%", "%Y%m%d", "%s%s") and URL escapes ("caf%C3%A9") do
	// not count.
	// Not every match is a variable: see isWinVar.
	winVarRE = regexp.MustCompile(`%[A-Za-z_][A-Za-z0-9_]{2,}%`)
	// psEnvRE matches a PowerShell variable such as $env:APPDATA.
	psEnvRE = regexp.MustCompile(`\$env:[A-Za-z_]+`)
	// backslashPathRE matches a folder between two backslashes, as in
	// "\.claude\hooks\done.js": a path written for Windows.
	backslashPathRE = regexp.MustCompile(`\\\.?[A-Za-z][A-Za-z0-9_.-]+\\`)
)

// knownWinVars are the variables every Windows has, in lower case. They
// count as Windows variables in any letter case ("%windir%", "%AppData%").
var knownWinVars = map[string]bool{
	"userprofile": true, "appdata": true, "localappdata": true, "programfiles": true, "programdata": true,
	"programw6432": true, "commonprogramfiles": true, "systemroot": true, "systemdrive": true, "windir": true,
	"temp": true, "tmp": true, "homedrive": true, "homepath": true, "username": true, "userdomain": true,
	"computername": true, "comspec": true, "pathext": true, "path": true, "public": true,
	"allusersprofile": true, "onedrive": true, "psmodulepath": true, "errorlevel": true, "date": true,
	"time": true, "random": true, "processor_architecture": true, "number_of_processors": true, "logonserver": true,
}

// isWinVar reports whether the match text[start:end] of winVarRE is a
// Windows variable and not something else between two percent signs:
//
//   - a template tag ("{%block%}") stands directly after a brace;
//   - an SQL pattern ("LIKE '%abc%'") is a whole string in single quotes,
//     which the Windows shell does not have;
//   - any other name with a small letter counts only when it is a variable
//     every Windows has ("%windir%", "%AppData%"). Variables are written in
//     capitals by convention ("%MY_TOOL_HOME%").
func isWinVar(text string, start, end int) bool {
	if start > 0 && text[start-1] == '{' {
		return false
	}
	if start > 0 && text[start-1] == '\'' && end < len(text) && text[end] == '\'' {
		return false
	}
	name := text[start+1 : end-1]
	if strings.ToUpper(name) == name {
		return true
	}
	return knownWinVars[strings.ToLower(name)]
}

// hasWinVar reports whether s holds a Windows variable (winVarRE, isWinVar).
func hasWinVar(s string) bool {
	if !strings.Contains(s, "%") {
		return false
	}
	for _, loc := range winVarRE.FindAllStringIndex(s, -1) {
		if isWinVar(s, loc[0], loc[1]) {
			return true
		}
	}
	return false
}

// Markers of text written for Linux or macOS (U1 to U5; the last two are
// the two halves of U5).
var unixMarkers = []marker{
	{re: unixAbsRE, lits: []string{"/home/", "/usr/", "/root/", "/opt/", "/etc/", "/mnt/", "/media/", "/var/", "/tmp/", "/srv/", "/run/", "/Users/"}},
	{re: regexp.MustCompile("(?m)(?:^|[\\s\"'(=:`])~/"), lits: []string{"~/"}},
	{re: regexp.MustCompile(`\$HOME\b|\$\{HOME\}`), lits: []string{"$HOME", "${HOME}"}},
	{re: regexp.MustCompile(`(?i)[A-Za-z0-9_)\]*]\.sh\b`), lits: []string{".sh"}, fold: true},
	{re: regexp.MustCompile(`\b(?:sudo|systemctl|apt-get|dnf|pacman|xdg-open)\b`), lits: []string{"sudo", "systemctl", "apt-get", "dnf", "pacman", "xdg-open"}},
	{re: regexp.MustCompile(`(?m)^#!/`), lits: []string{"#!/"}},
}

// markedText is a text with its lower-case form, made when first needed.
type markedText struct {
	text, lower string
}

// possible reports whether the text holds one of the marker's plain strings.
func (t *markedText) possible(m marker) bool {
	in := t.text
	if m.fold {
		if t.lower == "" && t.text != "" {
			t.lower = strings.ToLower(t.text)
		}
		in = t.lower
	}
	for _, lit := range m.lits {
		if strings.Contains(in, lit) {
			return true
		}
	}
	return false
}

// countMarkers counts the markers in text. With limit above 0 it stops as
// soon as that many are found.
func countMarkers(ms []marker, text string, limit int) int {
	t := &markedText{text: text}
	n := 0
	for _, m := range ms {
		if !t.possible(m) {
			continue
		}
		want := -1
		if limit > 0 {
			want = limit - n
		}
		if m.keep == nil {
			n += len(m.re.FindAllStringIndex(text, want))
		} else {
			for _, loc := range m.re.FindAllStringIndex(text, -1) {
				if m.keep(text, loc[0], loc[1]) {
					n++
					if want--; want == 0 {
						break
					}
				}
			}
		}
		if limit > 0 && n >= limit {
			return n
		}
	}
	return n
}

// markersFor returns the markers of the other OS and of this one.
func markersFor(selfOS string) (foreign, native []marker) {
	if selfOS == osWindows {
		return unixMarkers, winMarkers
	}
	return winMarkers, unixMarkers
}

// minForeignMarkers is how many markers of the other OS a text needs, with
// none of this OS, to count as made for the other OS only.
const minForeignMarkers = 3

// foreignOnly reports whether text is made for the OS that selfOS is not:
// three or more markers of that OS and none of this one. It counts no
// further than it has to.
func foreignOnly(selfOS, text string) bool {
	foreign, native := markersFor(selfOS)
	return countMarkers(native, text, 1) == 0 && countMarkers(foreign, text, minForeignMarkers) >= minForeignMarkers
}

// markCounts counts the markers of Windows and those of Linux and macOS in
// text, each up to minForeignMarkers: enough to answer foreignOnly for
// either OS later without reading the text again.
func markCounts(text string) []int {
	return []int{countMarkers(winMarkers, text, minForeignMarkers), countMarkers(unixMarkers, text, minForeignMarkers)}
}

// foreignOnlyCounted is foreignOnly on counts made by markCounts.
func foreignOnlyCounted(selfOS string, marks []int) bool {
	foreign, native := marks[0], marks[1]
	if selfOS == osWindows {
		foreign, native = native, foreign
	}
	return native == 0 && foreign >= minForeignMarkers
}

// madeForOtherOS reports whether the text of e (a skill, agent or command)
// is made for the OS that selfOS is not. A skill's markers are counted when
// its file is read and kept with its hash; any other text is searched now.
func madeForOtherOS(selfOS string, e *entry) bool {
	if len(e.marks) == 2 {
		return foreignOnlyCounted(selfOS, e.marks)
	}
	return foreignOnly(selfOS, e.text)
}

// leansForeign reports whether the text of e shows more signs of the OS
// that selfOS is not than of selfOS itself, each counted up to
// minForeignMarkers. A text that names both alike was written for both.
// Like madeForOtherOS it uses the counts kept for a skill.
func leansForeign(selfOS string, e *entry) bool {
	marks := e.marks
	if len(marks) != 2 {
		marks = markCounts(e.text)
	}
	foreign, native := marks[0], marks[1]
	if selfOS == osWindows {
		foreign, native = native, foreign
	}
	return foreign > native
}

// foreignAny reports whether text holds a marker of the OS that selfOS is
// not.
func foreignAny(selfOS, text string) bool {
	foreign, _ := markersFor(selfOS)
	return countMarkers(foreign, text, 1) > 0
}

// winProgramExts are the file endings of programs and scripts that only run
// on Windows.
var winProgramExts = []string{".exe", ".cmd", ".bat", ".ps1", ".psm1"}

// windowsWords reports whether a command, given word by word, starts a
// Windows-only program: PowerShell, cmd /c, or a .exe, .cmd, .bat, .ps1 or
// .psm1 file.
func windowsWords(words []string) bool {
	clean := func(w string) string { return strings.ToLower(strings.Trim(w, `"' `)) }
	for i, w := range words {
		l := clean(w)
		base := l[strings.LastIndexAny(l, `/\`)+1:]
		switch base {
		case "powershell", "pwsh":
			return true
		case "cmd":
			if i+1 < len(words) && clean(words[i+1]) == "/c" {
				return true
			}
		}
		for _, ext := range winProgramExts {
			if strings.HasSuffix(base, ext) {
				return true
			}
		}
	}
	return false
}

// commandLines returns the words of every command inside v: each object
// with a string "command" gives the white-space words of that command,
// followed by its "args" (an MCP definition), one word per argument.
func commandLines(v any) [][]string {
	var out [][]string
	var walk func(any)
	walk = func(v any) {
		switch t := v.(type) {
		case []any:
			for _, x := range t {
				walk(x)
			}
		case *ojson.Object:
			if cmd := t.String("command"); cmd != "" {
				words := strings.Fields(cmd)
				for _, a := range t.Array("args") {
					if s, ok := a.(string); ok {
						words = append(words, s)
					}
				}
				out = append(out, words)
			}
			for _, k := range t.Keys() {
				x, _ := t.Get(k)
				walk(x)
			}
		}
	}
	walk(v)
	return out
}

// runsWindowsPrograms reports whether a definition (an MCP server, a hook
// entry, a status line) starts Windows-only programs: cmd /c, PowerShell,
// or .exe, .cmd, .bat, .ps1 or .psm1 files.
func runsWindowsPrograms(def any) bool {
	for _, words := range commandLines(def) {
		if windowsWords(words) {
			return true
		}
	}
	return false
}

// jsonStringMatches reports whether any string of a JSON value (keys
// included) matches re.
func jsonStringMatches(v any, re *regexp.Regexp) bool {
	return jsonTextHas(v, re.MatchString)
}

// jsonTextHas reports whether test holds for any string of a JSON value,
// keys included.
func jsonTextHas(v any, test func(string) bool) bool {
	switch t := v.(type) {
	case string:
		return test(t)
	case []any:
		for _, x := range t {
			if jsonTextHas(x, test) {
				return true
			}
		}
	case *ojson.Object:
		for _, k := range t.Keys() {
			x, _ := t.Get(k)
			if test(k) || jsonTextHas(x, test) {
				return true
			}
		}
	}
	return false
}

// winPathsOrVars reports whether a JSON value holds a path or a variable
// written for Windows: a drive path, %NAME%, $env:NAME, or a folder between
// backslashes.
func winPathsOrVars(v any) bool {
	return jsonStringMatches(v, driveRE) || jsonTextHas(v, hasWinVar) || jsonStringMatches(v, psEnvRE) || jsonStringMatches(v, backslashPathRE)
}

// unixPathMarkers are the markers of a path or a file written for Linux or
// macOS: a system or home path, "~/", $HOME and a .sh file (U1 to U4).
var unixPathMarkers = unixMarkers[:4]

// foreignJSON reports whether the JSON value v (a setting, a definition) is
// made for the OS that selfOS is not. Seen from Linux or macOS: a string
// holds a Windows path or variable (winPathsOrVars), or a command starts a
// Windows-only program. Seen from Windows: a string holds a Unix system or
// home path, "~/", $HOME or ${HOME}, or names a .sh file.
func foreignJSON(selfOS string, v any) bool {
	if selfOS == osWindows {
		return jsonStringMatches(v, unixAbsRE) ||
			jsonStringHas(v, func(s string) bool { return countMarkers(unixPathMarkers, s, 1) > 0 })
	}
	return winPathsOrVars(v) || runsWindowsPrograms(v)
}

// winOnlyCommands are programs that exist on Windows only, by the name a
// command starts with.
var winOnlyCommands = map[string]bool{"py": true, "msg": true, "start": true, "where": true, "reg": true, "wsl": true}

// foreignHook reports whether a hook entry is made for the OS that selfOS is
// not. On top of foreignJSON it knows, seen from Linux or macOS, the
// commands that exist on Windows only (py, msg, start, where, reg, wsl);
// seen from Windows, every marker of text written for Linux or macOS: "~/",
// $HOME, a .sh file, sudo, systemctl and the like.
func foreignHook(selfOS string, v any) bool {
	if foreignJSON(selfOS, v) {
		return true
	}
	if selfOS == osWindows {
		return jsonStringHas(v, func(s string) bool { return countMarkers(unixMarkers, s, 1) > 0 })
	}
	for _, words := range commandLines(v) {
		if len(words) == 0 {
			continue
		}
		first := strings.ToLower(strings.Trim(words[0], `"' `))
		first = strings.TrimSuffix(first[strings.LastIndexAny(first, `/\`)+1:], ".exe")
		if winOnlyCommands[first] {
			return true
		}
	}
	return false
}

// jsonStringHas reports whether test holds for any string of a JSON value.
func jsonStringHas(v any, test func(string) bool) bool {
	switch t := v.(type) {
	case string:
		return test(t)
	case []any:
		for _, x := range t {
			if jsonStringHas(x, test) {
				return true
			}
		}
	case *ojson.Object:
		for _, k := range t.Keys() {
			x, _ := t.Get(k)
			if jsonStringHas(x, test) {
				return true
			}
		}
	}
	return false
}

// winScriptExts are the endings of scripts that only a Windows shell runs.
var winScriptExts = []string{".ps1", ".psm1", ".bat"}

// foreignMCP judges an MCP server definition from a host with another OS.
// foreign: it cannot run on selfOS as it is, because it names paths,
// variables, PowerShell or script files of the other OS (seen from Windows:
// what foreignJSON finds). launcher: it would
// run here once the way Windows starts programs is taken off, and says
// what to take off ("the cmd /c launcher", "the .exe ending of uvx.exe").
// Such a server is a real choice, with that note.
func foreignMCP(selfOS string, def any) (foreign bool, launcher string) {
	if selfOS == osWindows {
		return foreignJSON(selfOS, def), ""
	}
	if winPathsOrVars(def) {
		return true, ""
	}
	o, ok := def.(*ojson.Object)
	if !ok {
		return runsWindowsPrograms(def), ""
	}
	clean := func(w string) string { return strings.ToLower(strings.Trim(w, `"' `)) }
	// program is the name a word starts a program by: no folder, no ".exe".
	program := func(w string) string {
		l := clean(w)
		return strings.TrimSuffix(l[strings.LastIndexAny(l, `/\`)+1:], ".exe")
	}
	words := strings.Fields(o.String("command"))
	for _, a := range o.Array("args") {
		if s, isStr := a.(string); isStr {
			words = append(words, s)
		}
	}
	if len(words) == 0 {
		return false, ""
	}
	var notes []string
	// A launcher goes, the program it starts stays: cmd /c <program> …, also
	// with /k, /s, /d or /q, and powershell -Command <program> …. The
	// program can be one quoted string with its arguments.
	if rest, note := stripLauncher(words, clean, program); note != "" {
		notes = append(notes, note)
		words = rest
	}
	switch program(words[0]) {
	case "wsl":
		// It starts a program of a Linux that is installed inside Windows.
		return true, ""
	case "py":
		// The Python launcher exists on Windows only.
		if !strings.ContainsAny(clean(words[0]), `/\`) {
			notes = append(notes, "the py launcher (use python3)")
			words = append([]string{"python3"}, words[1:]...)
		}
	}
	// A bare program name with a Windows ending: npx.cmd, uvx.exe.
	prog := clean(words[0])
	for _, ext := range []string{".exe", ".cmd"} {
		if strings.HasSuffix(prog, ext) && !strings.ContainsAny(prog, `/\`) && len(prog) > len(ext) {
			notes = append(notes, fmt.Sprintf("the %s ending of %s", ext, strings.Trim(words[0], `"' `)))
			prog = strings.TrimSuffix(prog, ext)
		}
	}
	rest := append([]string{prog}, words[1:]...)
	for i, w := range rest {
		l := clean(w)
		base := l[strings.LastIndexAny(l, `/\`)+1:]
		if base == "powershell" || base == "pwsh" || base == "cmd" && i == 0 {
			return true, ""
		}
		for _, ext := range append(append([]string{}, winScriptExts...), ".exe", ".cmd") {
			if strings.HasSuffix(base, ext) {
				return true, ""
			}
		}
	}
	return false, strings.Join(notes, " and ")
}

// cmdSwitches are the switches of cmd that say how to run what follows.
// One of /c and /k has to be there.
var cmdSwitches = map[string]bool{"/c": true, "/k": true, "/s": true, "/d": true, "/q": true}

// psSwitches are the switches of PowerShell that may stand before -Command;
// the value says whether the switch takes a value.
var psSwitches = map[string]bool{
	"-noprofile": false, "-nologo": false, "-noninteractive": false, "-nop": false, "-noni": false,
	"-executionpolicy": true, "-ep": true, "-windowstyle": true,
}

// cmdletRE matches the name of a PowerShell command as it is written by
// convention: Get-Content, Start-Process.
var cmdletRE = regexp.MustCompile(`^[A-Z][a-z]+-[A-Z][A-Za-z]*$`)

// stripLauncher takes the Windows launcher off a command given word by
// word: "cmd /c", "cmd.exe /s /c", "cmd /k", "powershell -NoProfile
// -Command". It returns the words of the program that the launcher starts
// and the name of the launcher ("the cmd /s /c launcher"), or note "" when
// the command starts with no launcher or nothing plain follows it. A
// PowerShell command that is more than a program with its arguments (it
// holds $, ;, |, & or brackets, or starts with a command of PowerShell
// itself such as Get-Content) is no launcher.
func stripLauncher(words []string, clean, program func(string) string) (rest []string, note string) {
	first := program(words[0])
	if strings.ContainsAny(clean(words[0]), `/\`) {
		return nil, "" // a launcher named with its folder: a Windows path
	}
	i := 1
	var used []string
	switch first {
	case "cmd":
		run := false
		for ; i < len(words) && cmdSwitches[clean(words[i])]; i++ {
			sw := clean(words[i])
			run = run || sw == "/c" || sw == "/k"
			used = append(used, sw)
		}
		if !run {
			return nil, ""
		}
	case "powershell", "pwsh":
		found := false
		for i < len(words) && !found {
			sw := clean(words[i])
			takesValue, known := psSwitches[sw]
			switch {
			case sw == "-command" || sw == "-c":
				found = true
				i++
			case known && takesValue:
				i += 2
			case known:
				i++
			default:
				return nil, ""
			}
		}
		if !found {
			return nil, ""
		}
		used = []string{"-Command"}
	default:
		return nil, ""
	}
	if i >= len(words) {
		return nil, ""
	}
	rest = append([]string{}, words[i:]...)
	// The program and its arguments as one quoted string.
	if len(rest) == 1 {
		rest = strings.Fields(strings.Trim(rest[0], `"' `))
	}
	if len(rest) == 0 || strings.HasPrefix(clean(rest[0]), "-") || strings.HasPrefix(clean(rest[0]), "/") {
		return nil, ""
	}
	if first != "cmd" {
		if cmdletRE.MatchString(strings.Trim(rest[0], `"' `)) {
			return nil, ""
		}
		for _, w := range rest {
			if strings.ContainsAny(w, "$;|&(){}") {
				return nil, ""
			}
		}
	}
	return rest, fmt.Sprintf("the %s %s launcher", first, strings.Join(used, " "))
}

// hookKey names what a hook entry does, so the same hook written for two
// hosts gives the same key: the event, the matcher, and for each command
// the path after ".claude/" (slashes unified) with the arguments after it.
// A command that names no such path counts with its white space
// normalised. Time limits and other fields are left out.
func hookKey(event string, v any) string {
	o, ok := v.(*ojson.Object)
	if !ok {
		return event + "\n" + canonHash(v)
	}
	parts := []string{event, strings.Join(strings.Fields(o.String("matcher")), " ")}
	inner := o.Array("hooks")
	if inner == nil && o.Has("command") {
		inner = []any{o}
	}
	for _, h := range inner {
		ho, _ := h.(*ojson.Object)
		if cmd := ho.String("command"); cmd != "" {
			parts = append(parts, commandKey(cmd))
			continue
		}
		parts = append(parts, canonHash(withoutKeys(h, "timeout")))
	}
	return strings.Join(parts, "\n")
}

// commandKey is the part of a hook command that does not depend on the
// host: see hookKey.
func commandKey(cmd string) string {
	i := strings.Index(cmd, ".claude/")
	if j := strings.Index(cmd, `.claude\`); j >= 0 && (i < 0 || j < i) {
		i = j
	}
	if i < 0 {
		return strings.Join(strings.Fields(cmd), " ")
	}
	rest := cmd[i+len(".claude/"):]
	path, args := rest, ""
	if end := strings.IndexAny(rest, " \t\r\n\"'"); end >= 0 {
		path, args = rest[:end], rest[end:]
	}
	// The quote that closed the path is not an argument.
	if args != "" && (args[0] == '"' || args[0] == '\'') {
		args = args[1:]
	}
	words := append([]string{strings.ReplaceAll(path, `\`, "/")}, strings.Fields(args)...)
	return strings.Join(words, " ")
}

// Home folder references: X:\Users\<user>\<folder>\, /home/<user>/<folder>/,
// /Users/<user>/<folder>/ and /root/<folder>/. Each expression captures the
// user and the folder; "~/", $HOME and %USERPROFILE% forms never count.
var homeRefREs = []*regexp.Regexp{
	regexp.MustCompile("[A-Za-z]:[\\\\/]+[Uu]sers[\\\\/]+([^\\\\/\\s\"'`<>|:*?]+)[\\\\/]+([^\\\\/\\s\"'`<>|:*?]+)[\\\\/]"),
	regexp.MustCompile("(?:^|[^A-Za-z0-9._~:/-])/(?:home|Users)/([^/\\s\"'`<>]+)/([^/\\s\"'`<>]+)/"),
	regexp.MustCompile("(?:^|[^A-Za-z0-9._~:/-])/(root)/([^/\\s\"'`<>]+)/"),
}

// commonHomeFolders exist in most homes and say nothing about what a skill
// needs.
var commonHomeFolders = map[string]bool{
	"appdata": true, "downloads": true, "desktop": true, "documents": true, "pictures": true,
	"music": true, "videos": true, "onedrive": true, "public": true, "library": true,
}

// maxHomeRefs is the most home folder references kept per file.
const maxHomeRefs = 20

// homeRefs lists the home folders that text names by absolute path, as
// "user/folder", in order of first appearance and at most maxHomeRefs.
// Folders starting with "." and the folders every home has are left out.
//
// A reference never spans two lines, and each expression needs a plain
// string to match ("/home/", "/root/", "sers" after a drive). So only the
// lines that hold such a string are searched, each together with the line
// break before it, which is what the expressions see in the whole text. On
// a cold cache this is asked of every file of every skill.
func homeRefs(text string) []string {
	if !strings.Contains(text, "/home/") && !strings.Contains(text, "/Users/") && !strings.Contains(text, "/root/") && !strings.Contains(text, "sers") {
		return nil
	}
	type hit struct {
		pos int
		ref string
	}
	var hits []hit
	for start := 0; start <= len(text); {
		end := len(text)
		if i := strings.IndexByte(text[start:], '\n'); i >= 0 {
			end = start + i
		}
		line := text[start:end]
		want := [3]bool{
			strings.Contains(line, "sers") && (strings.Contains(line, `:\`) || strings.Contains(line, ":/")),
			strings.Contains(line, "/home/") || strings.Contains(line, "/Users/"),
			strings.Contains(line, "/root/"),
		}
		from := start
		if from > 0 {
			from-- // the line break before the line
		}
		for i, re := range homeRefREs {
			if !want[i] {
				continue
			}
			part := text[from:end]
			for _, m := range re.FindAllStringSubmatchIndex(part, -1) {
				user, folder := part[m[2]:m[3]], part[m[4]:m[5]]
				if strings.HasPrefix(folder, ".") || commonHomeFolders[strings.ToLower(folder)] {
					continue
				}
				hits = append(hits, hit{pos: from + m[0], ref: user + "/" + folder})
			}
		}
		start = end + 1
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].pos < hits[j].pos })
	var out []string
	seen := map[string]bool{}
	for _, h := range hits {
		if seen[h.ref] {
			continue
		}
		seen[h.ref] = true
		out = append(out, h.ref)
		if len(out) == maxHomeRefs {
			break
		}
	}
	return out
}

// baseName is the last element of a path written for any OS.
func baseName(path string) string {
	path = strings.TrimRight(path, `/\`)
	return path[strings.LastIndexAny(path, `/\`)+1:]
}

// missingHomeFolders returns the home folders among refs ("user/folder", as
// homeRefs gives them) that belong to the source host's user and do not
// exist under this host's home, sorted. A reference counts only when its
// user is the source's user or the name of the source's home folder (case
// ignored); when neither is known the answer is nil.
func missingHomeFolders(ctx *triageCtx, refs []string, src core.HostInfo) []string {
	users := map[string]bool{}
	for _, u := range []string{src.User, baseName(src.Home)} {
		if u != "" {
			users[strings.ToLower(u)] = true
		}
	}
	if len(users) == 0 || ctx == nil || ctx.home == "" || ctx.probe == nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, r := range refs {
		user, folder, ok := strings.Cut(r, "/")
		if !ok || folder == "" || !users[strings.ToLower(user)] || seen[folder] {
			continue
		}
		seen[folder] = true
		if !ctx.probe.DirExists(joinPath(ctx.selfOS, ctx.home, folder)) {
			out = append(out, folder)
		}
	}
	sort.Strings(out)
	return out
}

var winAbsStartRE = regexp.MustCompile(`^[A-Za-z]:[\\/].`)

// absPaths returns the absolute paths of osName's form in one word of a
// definition: the word itself, the value of an "--option=value", or the
// members of a path list.
func absPaths(osName, word string) []string {
	word = strings.Trim(word, `"'`)
	if strings.HasPrefix(word, "-") {
		_, value, ok := strings.Cut(word, "=")
		if !ok {
			return nil
		}
		word = strings.Trim(value, `"'`)
	}
	var out []string
	if osName == osWindows {
		for _, p := range strings.Split(word, ";") {
			if winAbsStartRE.MatchString(p) {
				out = append(out, p)
			}
		}
		return out
	}
	if !strings.HasPrefix(word, "/") {
		return nil // a drive path, a URL, host:/path
	}
	for _, p := range strings.Split(word, ":") {
		// At least two levels, so "/c" and other switches do not count.
		if strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") && strings.Count(strings.TrimRight(p, "/"), "/") >= 2 {
			out = append(out, p)
		}
	}
	return out
}

// mapHome rewrites a path under the source host's home to the same path
// under this host's home.
func mapHome(ctx *triageCtx, path, srcHome string) string {
	srcHome = strings.TrimRight(srcHome, `/\`)
	if srcHome == "" || ctx.home == "" || len(path) < len(srcHome) {
		return path
	}
	head, tail := path[:len(srcHome)], path[len(srcHome):]
	same := head == srcHome
	if ctx.selfOS == osWindows {
		same = strings.EqualFold(strings.ReplaceAll(head, "/", `\`), strings.ReplaceAll(srcHome, "/", `\`))
	}
	if !same || (tail != "" && tail[0] != '/' && tail[0] != '\\') {
		return path
	}
	return strings.TrimRight(ctx.home, `/\`) + tail
}

// missingAbsPath returns the first absolute path of this OS's form in the
// strings of the definition v that does not exist here, with the source
// host's home mapped to this host's home. "" when every such path exists or
// there is none.
func missingAbsPath(ctx *triageCtx, v any, src core.HostInfo) string {
	if ctx == nil || ctx.probe == nil {
		return ""
	}
	found := ""
	var walk func(any) bool
	walk = func(v any) bool {
		switch t := v.(type) {
		case string:
			for _, word := range strings.Fields(t) {
				for _, p := range absPaths(ctx.selfOS, word) {
					p = mapHome(ctx, p, src.Home)
					if !ctx.probe.Exists(p) {
						found = p
						return false
					}
				}
			}
		case []any:
			for _, x := range t {
				if !walk(x) {
					return false
				}
			}
		case *ojson.Object:
			for _, k := range t.Keys() {
				x, _ := t.Get(k)
				if !walk(x) {
					return false
				}
			}
		}
		return true
	}
	walk(v)
	return found
}

// Version markers of a skill.
const (
	versionFromFile        = "file"
	versionFromFrontmatter = "frontmatter"
)

var (
	versionFileRE = regexp.MustCompile(`(?i)^\.?[a-z0-9_-]*version[a-z0-9_.-]*$`)
	dottedRE      = regexp.MustCompile(`^[vV]?([0-9]+(?:\.[0-9]+)*)$`)
)

// dottedNumber returns the dotted number in s ("0.9.113", also written
// "v0.9.113") or "" when s is something else.
func dottedNumber(s string) string {
	if m := dottedRE.FindStringSubmatch(strings.TrimSpace(s)); m != nil {
		return m[1]
	}
	return ""
}

// compareVersions compares two dotted numbers number by number: -1 when a
// is older, 1 when it is newer, 0 when they are equal. ok is false when
// either is not a dotted number.
func compareVersions(a, b string) (cmp int, ok bool) {
	a, b = dottedNumber(a), dottedNumber(b)
	if a == "" || b == "" {
		return 0, false
	}
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) || i < len(bs); i++ {
		x, y := "", "" // a missing number counts as 0
		if i < len(as) {
			x = strings.TrimLeft(as[i], "0")
		}
		if i < len(bs) {
			y = strings.TrimLeft(bs[i], "0")
		}
		// Without leading zeros the longer number is the larger one.
		switch {
		case len(x) != len(y):
			if len(x) < len(y) {
				return -1, true
			}
			return 1, true
		case x != y:
			if x < y {
				return -1, true
			}
			return 1, true
		}
	}
	return 0, true
}
