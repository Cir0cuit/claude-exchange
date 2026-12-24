package install

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/ours"
)

// mcpName is the user-scope MCP server name, formerMCPName the one that
// versions before 1.4.0 registered.
const (
	mcpName       = ours.Name
	formerMCPName = ours.FormerName
)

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

func mcpRemoveArgs(name string) []string {
	return []string{"mcp", "remove", "--scope", "user", name}
}

// manualMCPRemove is the command that removes the server name, for the user
// to paste.
func manualMCPRemove(env *core.Env, goos, name string) string {
	return claudeDirPrefix(env, goos) + manualCommand(mcpRemoveArgs(name))
}

// foreignMCPFix says how the name gets free for our server.
func foreignMCPFix(env *core.Env, goos string) string {
	return "it is left alone. Register it under another name if you need it, remove it with " +
		manualMCPRemove(env, goos, mcpName) + ", then run claude-exchange install again"
}

// manualMCPCommand is the command that registers the MCP server, for the
// user to paste. On Windows the JSON is written in double quotes with \"
// inside, which cmd.exe and Git Bash read the same way, with forward
// slashes in the path so no backslash needs escaping; PowerShell needs --%
// after claude, which the text says.
func manualMCPCommand(env *core.Env, goos string) string {
	prefix := claudeDirPrefix(env, goos)
	if goos != "windows" {
		return prefix + manualCommand(mcpAddArgs(env.LocalBin))
	}
	def := mcpDefinition(strings.ReplaceAll(env.LocalBin, `\`, "/"))
	args := mcpAddArgs("")
	cmd := "claude " + strings.Join(args[:len(args)-1], " ") + ` "` + strings.ReplaceAll(def, `"`, `\"`) + `"`
	return prefix + cmd + "\n           (in PowerShell type claude --% and the rest of the line)"
}

// claudeDirPrefix sets CLAUDE_CONFIG_DIR in front of a claude command when it
// needs that (claudeCLIEnv).
func claudeDirPrefix(env *core.Env, goos string) string {
	extra := claudeCLIEnv(env)
	switch {
	case len(extra) == 0:
		return ""
	case goos == "windows":
		return "set " + extra[0] + " && "
	}
	return "CLAUDE_CONFIG_DIR=" + core.ShellWord(strings.TrimPrefix(extra[0], "CLAUDE_CONFIG_DIR=")) + " "
}

// claudeCLIEnv is the environment the claude CLI needs to use the same
// Claude dir as claude-exchange: CLAUDE_CONFIG_DIR when that is not ~/.claude.
func claudeCLIEnv(env *core.Env) []string {
	if samePath(env.ClaudeDir, filepath.Join(env.Home, ".claude")) {
		return nil
	}
	return []string{"CLAUDE_CONFIG_DIR=" + env.ClaudeDir}
}

// claudeCLIJSON is the .claude.json that the claude CLI changes.
func claudeCLIJSON(env *core.Env) string {
	if claudeCLIEnv(env) != nil {
		return filepath.Join(env.ClaudeDir, ".claude.json")
	}
	return filepath.Join(env.Home, ".claude.json")
}

// claudeJSONMismatch explains when the claude CLI keeps its user settings
// in another .claude.json than the one claude-exchange reads, "" when they agree.
func claudeJSONMismatch(env *core.Env) string {
	want := claudeCLIJSON(env)
	if samePath(want, env.ClaudeJSON) {
		return ""
	}
	return fmt.Sprintf("Claude Code keeps its MCP servers in %s, but claude-exchange reads %s; set claude_json in the claude-exchange config to %s", want, env.ClaudeJSON, want)
}

// manualCommand renders a claude command for a POSIX shell.
func manualCommand(args []string) string {
	parts := []string{"claude"}
	for _, a := range args {
		parts = append(parts, core.ShellWord(a))
	}
	return strings.Join(parts, " ")
}

// samePath compares two paths, ignoring the slash direction (Windows).
func samePath(a, b string) bool {
	norm := func(p string) string { return filepath.Clean(strings.ReplaceAll(p, `\`, "/")) }
	return a != "" && norm(a) == norm(b)
}
