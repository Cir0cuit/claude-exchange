package install

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/core/ojson"
	"github.com/Cir0cuit/claude-exchange/internal/ours"
)

// owner says whose a thing under one of our names is. Only what is proven to
// be ours (package ours) is ever replaced or removed.
type owner int

const (
	absent  owner = iota
	mine          // made by an install of claude-exchange
	foreign       // something else with the same name
)

// ownerOf turns the proof for something that exists into an owner.
func ownerOf(proven bool) owner {
	if proven {
		return mine
	}
	return foreign
}

// readServers reads the user-scope MCP servers of a .claude.json, which this
// program never writes. A file that does not exist has none.
func readServers(claudeJSON string) (*ojson.Object, error) {
	root, err := readClaudeJSON(claudeJSON)
	return root.Object("mcpServers"), err
}

// readClaudeJSON reads a .claude.json, nil when it does not exist.
func readClaudeJSON(claudeJSON string) (*ojson.Object, error) {
	data, err := core.ReadFileShared(claudeJSON)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	root, err := ojson.ParseObject(data)
	if err != nil {
		return nil, fmt.Errorf("%s cannot be read as JSON: %w", claudeJSON, err)
	}
	return root, nil
}

// serverState says whose the server name is, and whether it runs the program
// that is installed now.
func serverState(servers *ojson.Object, name string, env *core.Env) (o owner, current bool) {
	if !servers.Has(name) {
		return absent, false
	}
	def := servers.Object(name)
	if !ours.Entry(name, def, env.Programs()...) {
		return foreign, false
	}
	return mine, ours.Server(def, env.Programs()...) && samePath(def.String("command"), env.LocalBin)
}

// skillState says whose the skill folder dir is. An empty folder or an empty
// SKILL.md is what an interrupted copy leaves, and holds nothing to lose.
func skillState(dir string) owner {
	data, err := core.ReadFile(filepath.Join(dir, "SKILL.md"))
	entries, _ := os.ReadDir(dir)
	entries = slices.DeleteFunc(entries, func(e os.DirEntry) bool { // of AtomicWrite
		return strings.HasPrefix(e.Name(), ".") && strings.HasSuffix(e.Name(), ".tmp")
	})
	switch {
	case err == nil && (len(data) > 0 || len(entries) > 1):
		return ownerOf(ours.Skill(string(data)))
	case err == nil:
		return absent
	case len(entries) == 0 && !isFile(dir):
		return absent
	}
	return foreign
}

// unitState says whose the unit file path is.
func unitState(path string, env *core.Env) owner {
	data, err := core.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return absent
	}
	return ownerOf(err == nil && ours.Unit(string(data), env.Programs()...))
}

// foreignUnits names the unit files in dir that have our names and are not
// ours.
func foreignUnits(dir string, env *core.Env) []string {
	var out []string
	for _, name := range unitOrder {
		if unitState(filepath.Join(dir, name), env) == foreign {
			out = append(out, name)
		}
	}
	return out
}

// notOurUnits says so about what foreignUnits found.
func notOurUnits(names []string, dir string) string {
	verb := "is"
	if len(names) > 1 {
		verb = "are"
	}
	return fmt.Sprintf("%s in %s %s not made by claude-exchange", strings.Join(names, ", "), dir, verb)
}

var taskCommandRE = regexp.MustCompile(`(?s)<Command>(.*?)</Command>`)

// taskState says whose the scheduled task is, from the XML that schtasks
// /Query /XML prints: ours runs nothing but our program.
func taskState(run Runner, env *core.Env) owner {
	out, err := run("schtasks", schtasksQueryXMLArgs()...)
	if err != nil {
		return absent
	}
	return taskOwner(out, env)
}

// taskOwner is taskState for the XML task.
func taskOwner(task string, env *core.Env) owner {
	commands := taskCommands(task)
	for _, c := range commands {
		if !ours.Program(c, env.Programs()...) {
			return foreign
		}
	}
	return ownerOf(len(commands) > 0)
}

// taskCommands are the programs that the XML task runs.
func taskCommands(task string) []string {
	var out []string
	for _, c := range taskCommandRE.FindAllStringSubmatch(strings.ReplaceAll(task, "\x00", ""), -1) {
		out = append(out, strings.Trim(xmlText(c[1]), `" `))
	}
	return out
}

var taskSettingsRE = regexp.MustCompile(`(?s)<Settings>.*?</Settings>`)

// taskIsOff reports whether the user switched off the task that the XML is
// about. Its triggers have an Enabled of their own.
func taskIsOff(task string) bool {
	return strings.Contains(taskSettingsRE.FindString(strings.ReplaceAll(task, "\x00", "")), "<Enabled>false</Enabled>")
}

var xmlUnescaper = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&quot;", `"`, "&#34;", `"`, "&apos;", "'", "&#39;", "'", "&amp;", "&")

func xmlText(s string) string { return xmlUnescaper.Replace(s) }
