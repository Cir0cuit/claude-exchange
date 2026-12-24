package search

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// tfile is one transcript file under <claude dir>/projects.
type tfile struct {
	path     string
	project  string // the project folder name (a slug of the project path)
	session  string // file name without .jsonl: a session id or agent-<id>
	parent   string // for a subagent transcript: the session it belongs to
	mtime    time.Time
	size     int64
	subagent bool
}

// listTranscripts lists the top-level session transcripts of a Claude dir
// and, when subagents is true, the subagent transcripts below
// projects/<slug>/<session>/subagents/. Unreadable folders are skipped.
func listTranscripts(claudeDir string, subagents bool) []tfile {
	root := filepath.Join(claudeDir, "projects")
	projects, _ := os.ReadDir(root)
	var out []tfile
	for _, p := range projects {
		if !p.IsDir() {
			continue
		}
		pdir := filepath.Join(root, p.Name())
		entries, _ := os.ReadDir(pdir)
		for _, ent := range entries {
			name := ent.Name()
			switch {
			case ent.Type().IsRegular() && strings.HasSuffix(name, ".jsonl"):
				if info, err := ent.Info(); err == nil {
					out = append(out, tfile{
						path: filepath.Join(pdir, name), project: p.Name(),
						session: strings.TrimSuffix(name, ".jsonl"),
						mtime:   info.ModTime(), size: info.Size(),
					})
				}
			case ent.IsDir() && subagents:
				out = append(out, listSubagents(filepath.Join(pdir, name, "subagents"), p.Name(), name)...)
			}
		}
	}
	return out
}

func listSubagents(dir, project, parent string) []tfile {
	var out []tfile
	walkFiles(dir, nil, func(path string, info fs.FileInfo) {
		name := info.Name()
		if strings.HasPrefix(name, "agent-") && strings.HasSuffix(name, ".jsonl") {
			out = append(out, tfile{
				path: path, project: project, parent: parent,
				session: strings.TrimSuffix(name, ".jsonl"),
				mtime:   info.ModTime(), size: info.Size(), subagent: true,
			})
		}
	})
	return out
}

// countSubagents counts the subagent transcripts of one session.
func countSubagents(claudeDir, project, session string) int {
	return len(listSubagents(filepath.Join(claudeDir, "projects", project, session, "subagents"), project, session))
}

// walkFiles calls fn for every regular file below root, skipping folders
// for which skipDir returns true. Errors and symlinks are skipped silently.
func walkFiles(root string, skipDir func(name string) bool, fn func(path string, info fs.FileInfo)) {
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() && path != root {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if path != root && skipDir != nil && skipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			fn(path, info)
		}
		return nil
	})
}

// projectMatches reports whether a project folder name (a slug) belongs to
// the project filter, which may be a path or a part of one.
func projectMatches(folder, filter string) bool {
	if filter == "" {
		return true
	}
	return strings.Contains(strings.ToLower(folder), strings.ToLower(core.Slug(filter)))
}

func skipScratchDir(name string) bool {
	switch name {
	case ".git", "node_modules", "__pycache__", "Cache", "Code Cache", "GPUCache",
		"Service Worker", "ShaderCache", "GrShaderCache", "Crashpad":
		return true
	}
	return false
}

func skipToolDir(name string) bool {
	return name == ".prev" || name == ".git" || name == "node_modules" || name == "__pycache__"
}

func skipConfigDir(name string) bool {
	return name == ".git" || name == "node_modules" || name == "__pycache__"
}
