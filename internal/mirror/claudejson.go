package mirror

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/core/ojson"
)

// claudeJSONKeep are the top-level keys of .claude.json that are mirrored;
// everything else (account, OAuth, ids, caches) is dropped.
var claudeJSONKeep = setOf("mcpServers", "skillUsage", "pluginUsage",
	"githubRepoPaths", "claudeAiMcpEverConnected", "installMethod",
	"autoUpdates", "projects")

// projectKeep are the keys kept for each entry of "projects".
var projectKeep = setOf("mcpServers", "enabledMcpjsonServers",
	"disabledMcpjsonServers", "allowedTools")

// projectFiles are the single files mirrored from a project folder.
var projectFiles = []string{"CLAUDE.md", "CLAUDE.local.md", ".mcp.json",
	".claude/CLAUDE.md", ".claude/settings.json", ".claude/settings.local.json"}

// projectTrees are the project folders mirrored whole.
var projectTrees = []string{".claude/rules", ".claude/agents", ".claude/commands", ".claude/skills"}

const claudeJSONKey = "claude.json"

// filterClaudeJSON reduces .claude.json to the allowlist, keeping key order.
func filterClaudeJSON(src *ojson.Object) *ojson.Object {
	out := ojson.NewObject()
	for _, k := range src.Keys() {
		if !claudeJSONKeep[k] {
			continue
		}
		v, _ := src.Get(k)
		if k == "projects" {
			if p, ok := v.(*ojson.Object); ok {
				v = filterProjects(p)
			}
		}
		out.Set(k, v)
	}
	return out
}

func filterProjects(src *ojson.Object) *ojson.Object {
	out := ojson.NewObject()
	for _, path := range src.Keys() {
		p := src.Object(path)
		if p == nil {
			continue
		}
		kept := ojson.NewObject()
		for _, k := range p.Keys() {
			if projectKeep[k] {
				v, _ := p.Get(k)
				kept.Set(k, v)
			}
		}
		out.Set(path, kept)
	}
	return out
}

// mirrorClaudeJSON writes the filtered claude.json and returns the project
// paths listed in .claude.json. ok is false when .claude.json exists but
// cannot be read, so the project files on the share must be kept as they are.
func (r *run) mirrorClaudeJSON() (projects []string, ok bool) {
	src := r.env.ClaudeJSON
	info, err := os.Stat(src)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, true
	}
	fail := func(err error) ([]string, bool) {
		r.claimed[claudeJSONKey] = true
		if old, ok := r.old[claudeJSONKey]; ok {
			r.files[claudeJSONKey] = old
		}
		r.failed(src, false, err, "%v", err)
		return nil, false
	}
	if err != nil {
		return fail(fmt.Errorf("cannot read %s: %w", src, err))
	}
	data, err := core.ReadFileShared(src)
	if err != nil {
		return fail(fmt.Errorf("cannot read %s: %w", src, err))
	}
	obj, err := ojson.ParseObject(data)
	if err != nil {
		return fail(fmt.Errorf("%s cannot be mirrored: %w", src, err))
	}
	if p := obj.Object("projects"); p != nil {
		projects = p.Keys()
	}

	r.claimed[claudeJSONKey] = true
	cur := entry{info.Size(), info.ModTime().UnixNano()}
	if old, ok := r.old[claudeJSONKey]; r.trust && ok && old == cur {
		r.files[claudeJSONKey] = cur
		r.rep.Unchanged++
		return projects, true
	}
	out, err := ojson.Marshal(filterClaudeJSON(obj))
	if err != nil {
		return fail(fmt.Errorf("cannot encode the filtered %s: %w", src, err))
	}
	if r.writeIfChanged(claudeJSONKey, out) {
		r.files[claudeJSONKey] = cur
	} else if old, ok := r.old[claudeJSONKey]; ok {
		r.files[claudeJSONKey] = old
	}
	return projects, true
}

// writeIfChanged writes a generated file unless the share already holds the
// same bytes. It reports false when the write failed.
func (r *run) writeIfChanged(key string, data []byte) bool {
	dst := r.dest(key)
	if cur, err := core.ReadFile(dst); err == nil && bytes.Equal(cur, data) {
		r.rep.Unchanged++
		return true
	}
	if r.opts.DryRun {
		r.rep.Copied++
		r.rep.Bytes += int64(len(data))
		r.detail("would write %s", key)
		return true
	}
	if err := core.MkdirShare(filepath.Dir(dst)); err != nil {
		r.fail("", key, err, false)
		return false
	}
	if err := core.AtomicWrite(dst, data, 0o666); err != nil {
		r.fail("", key, err, false)
		return false
	}
	r.rep.Copied++
	r.rep.Bytes += int64(len(data))
	r.wrote()
	return true
}

// mirrorProjects copies the instruction and config files of every known
// project whose folder exists, and writes project-files/index.json.
func (r *run) mirrorProjects(projects []string, ok bool) {
	if !ok {
		r.keepPrefix("project-files")
		return
	}
	index := map[string]string{}
	seen := map[string]bool{}
	claudeDir := resolve(r.env.ClaudeDir)
	for _, p := range projects {
		dir := filepath.FromSlash(p)
		slug := core.Slug(p)
		st, err := os.Stat(dir)
		if err != nil && !gone(err) {
			// A drive that is locked or not connected is no error.
			r.keepPrefix("project-files/" + slug)
			index[slug] = p
			if errors.Is(err, fs.ErrPermission) {
				r.failed(dir, true, err, "cannot read the project folder %s: %v", dir, err)
			}
			continue
		}
		if err != nil || !st.IsDir() {
			continue
		}
		// Windows paths are case-insensitive: C:/Users/x and c:/users/x
		// are one project (C:\Users\x has the same slug already).
		dedup := slug
		if runtime.GOOS == "windows" {
			dedup = strings.ToLower(slug)
		}
		if seen[dedup] {
			continue
		}
		seen[dedup] = true
		index[slug] = p
		prefix := "project-files/" + slug
		// For a project in the home folder, .claude is the Claude dir itself,
		// which is mirrored under claude/ with its own skip list.
		isClaudeDir := resolve(filepath.Join(dir, ".claude")) == claudeDir
		for _, f := range projectFiles {
			if isClaudeDir && strings.HasPrefix(f, ".claude/") {
				continue
			}
			key := prefix + "/" + filepath.ToSlash(core.ShareSafeRel(f))
			path, ok := r.inProject(dir, f, key)
			if !ok {
				continue
			}
			info, err := os.Stat(path)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			r.mirrorFile(path, key, info, false)
		}
		w := &walker{r: r, skip: func(_, name string, isDir bool) bool { return skipAnywhere(name, isDir) }}
		for _, t := range projectTrees {
			if isClaudeDir {
				break
			}
			if root, ok := r.inProject(dir, t, prefix+"/"+t); ok {
				w.tree(root, prefix+"/"+t)
			}
		}
	}
	const indexKey = "project-files/index.json"
	if len(index) == 0 && !core.Exists(r.dest(indexKey)) {
		return
	}
	data, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		r.fail("", indexKey, err, false)
		return
	}
	r.writeIfChanged(indexKey, append(data, '\n'))
}

// inProject resolves the path rel of a project. A project can be a cloned
// repository, and a link in it can point at any file of the user, such as a
// login token or a key. So a link is followed only to something of the same
// name inside the project, and from an instruction file to another .md file
// (a linked CLAUDE.md is still the project's instructions). ok is false for
// any other link, which the report names, and for a missing path. The copy at
// key stays when a folder on the way cannot be read.
func (r *run) inProject(dir, rel, key string) (path string, ok bool) {
	path = filepath.Join(dir, filepath.FromSlash(rel))
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		if !gone(err) {
			r.keepPrefix(key)
			at := filepath.Dir(path)
			r.failed(at, true, err, "cannot read the folder %s: %v", at, err)
		}
		return "", false
	}
	project := resolve(dir)
	if target == filepath.Join(project, filepath.FromSlash(rel)) {
		return target, true
	}
	isMD := func(p string) bool { return strings.EqualFold(filepath.Ext(p), ".md") }
	if core.InsideDir(project, target) && strings.EqualFold(filepath.Base(target), filepath.Base(path)) ||
		isMD(path) && isMD(target) {
		return target, true
	}
	r.rep.Skipped++
	r.detail("skipped %s: it is a link to %s", path, target)
	return "", false
}

// resolve returns path with symlinks resolved, or cleaned when that fails.
func resolve(path string) string {
	if p, err := filepath.EvalSymlinks(path); err == nil {
		return p
	}
	return filepath.Clean(path)
}
