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

// copyName matches the file names, without .exe, that our program has in a
// release and as the command of the Python package, now and before 1.4.0. cx
// alone is not among them: other programs are called that.
var copyName = regexp.MustCompile(`(?i)^(?:claude-exchangew?|(?:claude-exchangew?|cxw?)-(?:linux|windows)-(?:amd64|arm64))$`)

// unpackedName matches those of a release.
var unpackedName = regexp.MustCompile(`(?i)-(?:linux|windows)-(?:amd64|arm64)$`)

// packageSpec matches our Python package as uvx and pipx take it, with or
// without a version.
var packageSpec = regexp.MustCompile(`(?i)^claude[-_]exchange(?:(?:@|[=~<>!]=|[<>])[\w.*+!-]+)?$`)

// pythonName matches the file names of Python, without .exe, and pythonVersion
// the option of the launcher py that chooses one.
var (
	pythonName    = regexp.MustCompile(`^(?:pythonw?(?:\d+(?:\.\d+)?t?)?|pyw?)$`)
	pythonVersion = regexp.MustCompile(`^-\d+(?:\.\d+)?t?(?:-\d+)?$`)
)

// Copy reports whether def, an entry of mcpServers, starts our MCP server from
// a copy of the program in any folder, there or not, or from our Python package.
// The name of a file proves less than its place, so this counts only for an
// entry that has our name too, or where nothing is changed.
func Copy(def *ojson.Object) bool {
	if t := def.String("type"); t != "" && t != "stdio" {
		return false
	}
	var args []string
	for _, v := range def.Array("args") {
		s, ok := v.(string)
		if !ok {
			return false
		}
		args = append(args, s)
	}
	name := baseName(def.String("command"))
	if copyName.MatchString(name) {
		return slices.Equal(args, []string{"mcp"})
	}
	return packageRuns(strings.ToLower(name), args)
}

// Unpacked reports whether def is a Copy that starts the program of an unpacked
// release, whose file name says the platform. No other program is called that,
// so it counts under any name.
func Unpacked(def *ojson.Object) bool {
	return unpackedName.MatchString(baseName(def.String("command"))) && Copy(def)
}

// baseName is the file name of a program without .exe.
func baseName(path string) string {
	p := slashed(path)
	name := p[strings.LastIndexByte(p, '/')+1:]
	if n := len(name) - len(".exe"); n > 0 && strings.EqualFold(name[n:], ".exe") {
		name = name[:n]
	}
	return name
}

// packageRuns reports whether the program name with args starts our MCP server
// from our package: uvx or uv tool run, pipx run, or python -m.
func packageRuns(name string, args []string) bool {
	if name == "cmd" && len(args) > 1 && strings.EqualFold(args[0], "/c") {
		name, args = strings.ToLower(baseName(args[1])), args[2:]
	}
	if pythonName.MatchString(name) {
		for len(args) > 0 && (slices.Contains([]string{"-I", "-E", "-s", "-u", "-B", "-P"}, args[0]) || pythonVersion.MatchString(args[0])) {
			args = args[1:]
		}
		if len(args) < 2 || args[0] != "-m" {
			return false
		}
		if args[1] == "claude_exchange" {
			return slices.Equal(args[2:], []string{"mcp"})
		}
		name, args = args[1], args[2:]
	}
	switch {
	case name == "uvx":
	case name == "uv" && len(args) > 1 && args[0] == "tool" && args[1] == "run":
		args = args[2:]
	case name == "pipx" && len(args) > 0 && args[0] == "run":
		args = args[1:]
	default:
		return false
	}
	from := ""
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		option, value, joined := strings.Cut(args[0], "=")
		args = args[1:]
		switch option {
		case "--from", "--spec", "--python", "-p":
			if !joined {
				if len(args) == 0 {
					return false
				}
				value, args = args[0], args[1:]
			}
			if option == "--from" || option == "--spec" {
				from = value
			}
		case "-q", "--quiet", "--refresh", "--isolated", "--no-cache", "-n", "--offline":
		default:
			return false // it can bring in another program
		}
	}
	if len(args) != 2 || args[1] != "mcp" {
		return false
	}
	if from != "" {
		return packageSpec.MatchString(from) && args[0] == Name
	}
	return packageSpec.MatchString(args[0])
}

// Entry reports whether def, the entry name of mcpServers, is ours: it starts
// the installed program, or it has our present name and starts a copy of it.
func Entry(name string, def *ojson.Object, known ...string) bool {
	return Server(def, known...) || (name == Name && Copy(def))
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
