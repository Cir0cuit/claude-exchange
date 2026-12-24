package install

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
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
	return root.Object("mcpServers"), nil
}

// serverState says whose the server name is, and whether it runs the program
// that is installed now.
func serverState(servers *ojson.Object, name string, env *core.Env) (o owner, current bool) {
	if !servers.Has(name) {
		return absent, false
	}
	def := servers.Object(name)
	if !ours.Server(def, env.Programs()...) {
		return foreign, false
	}
	return mine, samePath(def.String("command"), env.LocalBin)
}

// skillState says whose the skill folder dir is. An empty folder or an empty
// SKILL.md is what an interrupted copy leaves, and holds nothing to lose.
func skillState(dir string) owner {
	data, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	entries, _ := os.ReadDir(dir)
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
	data, err := os.ReadFile(path)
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
	commands := taskCommandRE.FindAllStringSubmatch(strings.ReplaceAll(out, "\x00", ""), -1)
	for _, c := range commands {
		if !ours.Program(strings.Trim(xmlText(c[1]), `" `), env.Programs()...) {
			return foreign
		}
	}
	return ownerOf(len(commands) > 0)
}

var xmlUnescaper = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&quot;", `"`, "&#34;", `"`, "&apos;", "'", "&#39;", "'", "&amp;", "&")

func xmlText(s string) string { return xmlUnescaper.Replace(s) }
