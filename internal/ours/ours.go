// Package ours tells what an install of claude-exchange made on a host: its
// program, hooks, MCP entry, skill and units, under the present names and the
// former ones. Something else can carry the same name (a mail server called
// "exchange", another tool called "claude-exchange"), so a name alone never
// counts. Install, uninstall and doctor change only what is ours.
package ours

import (
	"regexp"
	"slices"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core/frontmatter"
	"github.com/Cir0cuit/claude-exchange/internal/core/ojson"
)

// The name of the skill folder and of the MCP entry, now and formerly.
const (
	Name       = "claude-exchange"
	FormerName = "exchange"
)

// Names are both names, the present one first.
var Names = []string{Name, FormerName}

// programs are the file names of the installed program, without .exe.
var programs = []string{"claude-exchange", "claude-exchangew", "cx", "cxw"}

// installDirs are the folders the program is installed in, below the home of
// a user: on Linux, and on Windows where %LOCALAPPDATA% usually is.
var installDirs = []string{"/.local/share/claude-exchange/", "/appdata/local/claude-exchange/"}

// Program reports whether path is the installed program of this host or of
// another one. known are further paths of it on this host.
func Program(path string, known ...string) bool {
	p := slashed(path)
	if p == "" {
		return false
	}
	for _, k := range known {
		if p == slashed(k) {
			return true
		}
	}
	low := strings.ToLower(p)
	i := strings.LastIndexByte(low, '/')
	dir, name := low[:i+1], strings.TrimSuffix(low[i+1:], ".exe")
	return slices.Contains(programs, name) &&
		slices.ContainsFunc(installDirs, func(d string) bool { return strings.HasSuffix(dir, d) })
}

// slashed writes path with / between folders. In a unit file every \ is
// doubled.
func slashed(p string) string {
	return strings.NewReplacer(`\\`, "/", `\`, "/").Replace(strings.TrimSpace(p))
}

// Command splits a command line at the arguments args: the program before
// them, without quotes, and whether they are there. More arguments may follow.
func Command(line, args string) (program string, ok bool) {
	line = strings.TrimSpace(line)
	var rest string
	if q, isQuoted := strings.CutPrefix(line, `"`); isQuoted {
		if program, rest, ok = strings.Cut(q, `"`); !ok {
			return "", false
		}
	} else {
		i := strings.Index(line, " "+args)
		if i < 0 || strings.ContainsAny(line[:i], " \t") { // more than a program: somebody's own command
			return "", false
		}
		program, rest = line[:i], line[i:]
	}
	after, ok := strings.CutPrefix(rest, " "+args)
	return program, ok && (after == "" || after[0] == ' ')
}

// formerNames are the file names of the program before 1.4.0, with the
// present ones.
var formerNames = map[string]string{"cx": "claude-exchange", "cxw": "claude-exchangew"}

// Renamed returns the command line with the present name of our program, when
// it runs our program under its former name with the arguments args. The rest
// of the line stays as it is.
func Renamed(line, args string, known ...string) (string, bool) {
	program, ok := Command(line, args)
	if !ok {
		return line, false
	}
	present, ok := RenamedProgram(program, known...)
	if !ok {
		return line, false
	}
	i := strings.Index(line, program)
	return line[:i] + present + line[i+len(program):], true
}

// RenamedProgram is the present path of our program when path has its former
// name.
func RenamedProgram(path string, known ...string) (string, bool) {
	if !Program(path, known...) {
		return path, false
	}
	i := strings.LastIndexAny(path, `/\`) + 1
	name, ext := path[i:], ""
	if n := len(name) - len(".exe"); n > 0 && strings.EqualFold(name[n:], ".exe") {
		name, ext = name[:n], name[n:]
	}
	present, ok := formerNames[strings.ToLower(name)]
	if !ok {
		return path, false
	}
	return path[:i] + present + ext, true
}

// formerPath matches the program under its former name in a text with / between
// folders. ~, $HOME or %LOCALAPPDATA% can stand for the first ones.
var formerPath = regexp.MustCompile(`(?i)(?:/\.local/share|/appdata/local|localappdata[%}]?)/claude-exchange/cxw?(?:\.exe)?(?:$|[^\w.-])`)

// NamesFormerProgram reports whether text, for example a command of the user,
// has the path of our program under its former name in it.
func NamesFormerProgram(text string) bool { return formerPath.MatchString(slashed(text)) }

// HookCommand reports whether cmd is a session hook of ours.
func HookCommand(cmd string, known ...string) bool {
	for _, args := range []string{"hook session-start", "hook session-end"} {
		if program, ok := Command(cmd, args); ok && Program(program, known...) {
			return true
		}
	}
	return false
}

// Server reports whether def, an entry of mcpServers, starts our MCP server.
func Server(def *ojson.Object, known ...string) bool {
	if def == nil {
		return false
	}
	args := def.Array("args")
	t := def.String("type")
	return len(args) == 1 && args[0] == "mcp" && (t == "" || t == "stdio") && Program(def.String("command"), known...)
}

// Skill reports whether text is a SKILL.md of ours: it has one of our names
// and says where our program is, as every version of the skill does.
func Skill(text string) bool {
	fields, body := frontmatter.Parse(strings.ReplaceAll(text, "\r\n", "\n"))
	return slices.Contains(Names, fields.Get("name")) &&
		(strings.Contains(body, "/.local/share/claude-exchange/cx") || strings.Contains(body, "/.local/share/claude-exchange/claude-exchange"))
}

// Unit reports whether text is a systemd unit of ours: a service that syncs
// with our program, or the timer, which names no program, by the description
// every version gave it.
func Unit(text string, known ...string) bool {
	described, runs, service := false, false, false
	for _, line := range strings.Split(text, "\n") {
		key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch key {
		case "[Service]":
			service = true
		case "Description":
			described = strings.HasPrefix(value, "claude-exchange: ")
		case "ExecStart", "ExecStop":
			if program, ok := Command(value, "sync --quiet"); ok && Program(program, known...) {
				runs = true
			}
		}
	}
	if service {
		return runs
	}
	return described
}
