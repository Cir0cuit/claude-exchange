package install

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/core/ojson"
)

// mcpName is the user-scope MCP server name.
const mcpName = "exchange"

// mcpDefinition is the JSON passed to `claude mcp add-json`.
func mcpDefinition(localBin string) string {
	def := struct {
		Type    string   `json:"type"`
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}{"stdio", localBin, []string{"mcp"}}
	data, _ := json.Marshal(def)
	return string(data)
}

func mcpAddArgs(localBin string) []string {
	return []string{"mcp", "add-json", "--scope", "user", mcpName, mcpDefinition(localBin)}
}

func mcpRemoveArgs() []string {
	return []string{"mcp", "remove", "--scope", "user", mcpName}
}

// manualMCPCommand is the command that registers the MCP server, for the
// user to paste. On Windows the JSON is written in double quotes with \"
// inside, which cmd.exe and Git Bash read the same way, with forward
// slashes in the path so no backslash needs escaping; PowerShell needs --%
// after claude, which the text says.
func manualMCPCommand(env *core.Env, goos string) string {
	prefix := ""
	if extra := claudeCLIEnv(env); len(extra) > 0 {
		prefix = "CLAUDE_CONFIG_DIR=" + quoteIfNeeded(strings.TrimPrefix(extra[0], "CLAUDE_CONFIG_DIR=")) + " "
		if goos == "windows" {
			prefix = "set " + extra[0] + " && "
		}
	}
	if goos != "windows" {
		return prefix + manualCommand(mcpAddArgs(env.LocalBin))
	}
	def := mcpDefinition(strings.ReplaceAll(env.LocalBin, `\`, "/"))
	args := mcpAddArgs("")
	cmd := "claude " + strings.Join(args[:len(args)-1], " ") + ` "` + strings.ReplaceAll(def, `"`, `\"`) + `"`
	return prefix + cmd + "\n           (in PowerShell type claude --% and the rest of the line)"
}

func quoteIfNeeded(s string) string {
	if strings.ContainsAny(s, " '\"$`\\") {
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	return s
}

// claudeCLIEnv is the environment the claude CLI needs to use the same
// Claude dir as cx: CLAUDE_CONFIG_DIR when that is not ~/.claude.
func claudeCLIEnv(env *core.Env) []string {
	if samePath(env.ClaudeDir, filepath.Join(env.Home, ".claude")) {
		return nil
	}
	return []string{"CLAUDE_CONFIG_DIR=" + env.ClaudeDir}
}

// claudeJSONMismatch explains when the claude CLI keeps its user settings
// in another .claude.json than the one cx reads, "" when they agree.
func claudeJSONMismatch(env *core.Env) string {
	want := filepath.Join(env.Home, ".claude.json")
	if claudeCLIEnv(env) != nil {
		want = filepath.Join(env.ClaudeDir, ".claude.json")
	}
	if samePath(want, env.ClaudeJSON) {
		return ""
	}
	return fmt.Sprintf("Claude Code keeps its MCP servers in %s, but cx reads %s; set claude_json in the cx config to %s", want, env.ClaudeJSON, want)
}

// manualCommand renders a claude command for a bash shell, with the JSON
// argument in single quotes.
func manualCommand(args []string) string {
	parts := []string{"claude"}
	for _, a := range args {
		if strings.ContainsAny(a, ` "{}'`) {
			a = "'" + strings.ReplaceAll(a, "'", "''") + "'"
		}
		parts = append(parts, a)
	}
	return strings.Join(parts, " ")
}

// mcpRegistered reads .claude.json (never writes it) and reports whether the
// user-scope server "exchange" runs localBin with the argument "mcp".
func mcpRegistered(claudeJSON, localBin string) (bool, error) {
	data, err := core.ReadFileShared(claudeJSON)
	if err != nil {
		return false, err
	}
	root, err := ojson.ParseObject(data)
	if err != nil {
		return false, err
	}
	srv := root.Object("mcpServers").Object(mcpName)
	if srv == nil {
		return false, nil
	}
	args := srv.Array("args")
	if len(args) != 1 || args[0] != "mcp" {
		return false, nil
	}
	if t := srv.String("type"); t != "" && t != "stdio" {
		return false, nil
	}
	return samePath(srv.String("command"), localBin), nil
}

// samePath compares two paths, ignoring the slash direction (Windows).
func samePath(a, b string) bool {
	norm := func(p string) string { return filepath.Clean(strings.ReplaceAll(p, `\`, "/")) }
	return a != "" && norm(a) == norm(b)
}

// mcpPresent reports whether .claude.json has a user-scope server named
// "exchange", whatever its definition.
func mcpPresent(claudeJSON string) (bool, error) {
	data, err := core.ReadFileShared(claudeJSON)
	if err != nil {
		return false, err
	}
	root, err := ojson.ParseObject(data)
	if err != nil {
		return false, err
	}
	return root.Object("mcpServers").Has(mcpName), nil
}
