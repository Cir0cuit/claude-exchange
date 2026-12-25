// Command claude plays the Claude Code command line for tests: it adds MCP
// servers to .claude.json and removes them, and knows nothing else.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "claude:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		var err error
		if dir, err = os.UserHomeDir(); err != nil {
			return err
		}
	}
	path := filepath.Join(dir, ".claude.json")
	root := map[string]any{}
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &root)
	}
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	servers, _ := root["mcpServers"].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
		root["mcpServers"] = servers
	}
	if len(args) < 5 || args[0] != "mcp" || !slices.Equal(args[2:4], []string{"--scope", "user"}) {
		return fmt.Errorf("not played: %q", args)
	}
	name := args[4]
	switch _, there := servers[name]; {
	case args[1] == "add-json" && len(args) == 6 && !there:
		var def map[string]any
		if err := json.Unmarshal([]byte(args[5]), &def); err != nil {
			return err
		}
		servers[name] = def
	case args[1] == "remove" && len(args) == 5 && there:
		delete(servers, name)
	default:
		return fmt.Errorf("not played, or the server is there already or missing: %q", args)
	}
	if data, err = json.Marshal(root); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}
