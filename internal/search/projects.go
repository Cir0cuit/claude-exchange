package search

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/core/ojson"
)

// The instruction and config files of a project, as the mirror copies them
// into project-files/ (DESIGN §3.3).
var (
	projectFileNames = []string{"CLAUDE.md", "CLAUDE.local.md", ".mcp.json",
		".claude/CLAUDE.md", ".claude/settings.json", ".claude/settings.local.json"}
	projectTreeNames = []string{".claude/rules", ".claude/agents", ".claude/commands", ".claude/skills"}
)

// walkLocalProjectFiles calls fn for the live project files of this host:
// the counterpart of another host's mirrored project-files/. Only the
// project paths are read from the live .claude.json; its content is never
// searched.
func walkLocalProjectFiles(claudeJSON, claudeDir string, fn func(string, fs.FileInfo)) {
	data, err := core.ReadFileShared(claudeJSON)
	if err != nil {
		return
	}
	obj, err := ojson.ParseObject(data)
	if err != nil {
		return
	}
	projects := obj.Object("projects")
	if projects == nil {
		return
	}
	claudeDir = resolvePath(claudeDir)
	seen := map[string]bool{}
	for _, p := range projects.Keys() {
		dir := filepath.FromSlash(p)
		// Windows lists one folder under several spellings (C:/x, C:\x,
		// c:/x): search each folder once.
		key := filepath.Clean(dir)
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			continue
		}
		// A project in the home folder has the Claude dir itself as its
		// .claude, which the config area already covers.
		ownClaude := resolvePath(filepath.Join(dir, ".claude")) != claudeDir
		for _, f := range projectFileNames {
			if !ownClaude && strings.HasPrefix(f, ".claude/") {
				continue
			}
			path := filepath.Join(dir, filepath.FromSlash(f))
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
				fn(path, info)
			}
		}
		if ownClaude {
			for _, t := range projectTreeNames {
				walkFiles(filepath.Join(dir, filepath.FromSlash(t)), skipConfigDir, fn)
			}
		}
	}
}

func resolvePath(path string) string {
	if p, err := filepath.EvalSymlinks(path); err == nil {
		return p
	}
	return filepath.Clean(path)
}
