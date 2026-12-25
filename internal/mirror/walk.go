package mirror

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// claudeTopSkip are entries at the top of the Claude dir that are never
// mirrored: secrets, caches and runtime state of Claude Code. What other
// programs keep there is left out with "skip" in exchange.json.
var claudeTopSkip = setOf(
	".credentials.json", "backups", "cache", "mcp-discovery-cache",
	"mcp-needs-auth-cache.json", "paste-cache", "sessions", "session-env",
	"shell-snapshots", "daemon", "daemon.lock", "daemon.log",
	"daemon.status.json", "daemon-auth-status.json", "daemon-auth-cooldown",
	"jobs", "state", "telemetry", "usage", "stats-cache.json", "statsig",
	"ide", "chrome", "debug", "downloads", "feedback", ".last-cleanup",
	".last-update-result.json", "scheduled_tasks.lock",
)

// pluginKeep are the only files mirrored under plugins/.
var pluginKeep = setOf("plugins/installed_plugins.json", "plugins/known_marketplaces.json")

// followParents are the Claude dir folders whose directly contained
// directory symlinks are followed.
var followParents = setOf("skills", "agents", "commands")

var setupDirs = setOf("skills", "agents", "commands", "rules", "hooks")

var anywhereSkipDirs = setOf("node_modules", "__pycache__", ".git")

var anywhereSkipSuffixes = []string{".lock", ".key", ".tmp", ".sock"}

var scratchSkipDirs = setOf(".git", "node_modules", "__pycache__", "Cache",
	"Code Cache", "GPUCache", "Service Worker", "ShaderCache",
	"GrShaderCache", "Crashpad")

func setOf(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

// setupLink reports whether rel, in the Claude dir, is part of the setup that
// other hosts compare: a file at the top, one of these folders, or an entry
// directly in it.
func setupLink(rel string) bool {
	top, rest, below := strings.Cut(rel, "/")
	if below {
		return setupDirs[top] && !strings.Contains(rest, "/")
	}
	return setupDirs[top] || strings.HasSuffix(top, ".md") || strings.HasSuffix(top, ".json")
}

// skipAnywhere applies the rules that hold at any depth of the Claude dir
// and of project folders.
func skipAnywhere(name string, isDir bool) bool {
	if isDir {
		return anywhereSkipDirs[name]
	}
	for _, s := range anywhereSkipSuffixes {
		if strings.HasSuffix(name, s) {
			return true
		}
	}
	return false
}

// claudeSkip is the built-in skip list of DESIGN §3.1; rel uses forward slashes.
func claudeSkip(rel, name string, isDir bool) bool {
	top := !strings.Contains(rel, "/")
	if top && claudeTopSkip[name] {
		return true
	}
	// With CLAUDE_CONFIG_DIR set, .claude.json and its backups live in the
	// Claude dir; they hold account data and go only through the filter.
	if top && strings.HasPrefix(name, ".claude.json") {
		return true
	}
	if rel == "skills/synced" {
		return true
	}
	if strings.HasPrefix(rel, "plugins/") && !pluginKeep[rel] {
		return true
	}
	return skipAnywhere(name, isDir)
}

// excludedKey reports whether a destination key names something the built-in
// skip lists exclude (checked component by component, unescaped), so a copy of
// it found on the share was not made by this mirror.
func excludedKey(key string) bool {
	area, rest, ok := strings.Cut(key, "/")
	if !ok {
		return false
	}
	parts := strings.Split(rest, "/")
	for i, p := range parts {
		name := core.UnshareName(p)
		isDir := i < len(parts)-1
		switch area {
		case "claude":
			rel := core.UnshareName(parts[0])
			for _, q := range parts[1 : i+1] {
				rel += "/" + core.UnshareName(q)
			}
			if claudeSkip(rel, name, isDir) {
				return true
			}
		case "project-files":
			if i > 0 && skipAnywhere(name, isDir) {
				return true
			}
		}
	}
	return false
}

// walker mirrors one source tree to a destination prefix.
type walker struct {
	r *run
	// skip decides by the path relative to the tree root (forward slashes).
	skip func(rel, name string, isDir bool) bool
	// follow reports whether directory symlinks directly in the folder
	// parentRel are followed; nil follows none.
	follow func(parentRel string) bool
}

// tree mirrors root to the destination key prefix. A missing root mirrors
// nothing, so files mirrored from it earlier are deleted when allowed.
func (w *walker) tree(root, prefix string) {
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		resolved = root
	}
	w.dir(root, "", prefix, []string{resolved})
}

// dir walks one directory. rel is its path below the tree root, key its
// destination key, and stack the resolved paths from the root down to it,
// used as the symlink loop guard.
func (w *walker) dir(path, rel, key string, stack []string) {
	r := w.r
	if r.abort != nil {
		return
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return
		}
		r.keepPrefix(key)
		r.failed(path, true, err, "cannot read the folder %s: %v", path, err)
		return
	}
	for _, d := range entries {
		name := d.Name()
		crel := joinRel(rel, name)
		ckey := key + "/" + core.ShareSafeName(name)
		cpath := filepath.Join(path, name)
		typ := d.Type()

		if w.skip(crel, name, d.IsDir()) {
			r.rep.Skipped++
			continue
		}
		switch {
		case typ&(fs.ModeSymlink|fs.ModeIrregular) != 0:
			// Symlinks, and Windows junctions (reported as irregular).
			w.link(cpath, rel, crel, ckey, stack)
		case d.IsDir():
			if cpath == r.shareRoot {
				r.rep.Skipped++
				continue
			}
			w.dir(cpath, crel, ckey, append(stack, filepath.Join(stack[len(stack)-1], name)))
		case typ.IsRegular():
			info, err := d.Info()
			if err != nil {
				if !gone(err) { // the folder can be listed, but not entered
					r.keepPrefix(ckey)
					r.failed(path, true, err, "cannot read the files in %s: %v", path, err)
				}
				continue // vanished since the listing
			}
			if r.jsonInfo != nil && os.SameFile(info, r.jsonInfo) {
				r.rep.Skipped++ // the configured .claude.json: filtered copy only
				continue
			}
			r.mirrorFile(cpath, ckey, info, false)
		default:
			r.rep.Skipped++ // sockets, pipes, devices
		}
	}
}

// link follows a directory symlink where allowed, else skips it.
func (w *walker) link(path, parentRel, rel, key string, stack []string) {
	r := w.r
	skip := func() {
		r.rep.Skipped++
		// Whoever keeps the setup elsewhere and links it from here would not
		// notice that it is missing on the exchange.
		if w.follow != nil && setupLink(rel) {
			r.detail("skipped %s: it is a link; put the file or folder itself there to have it on the exchange", path)
		}
	}
	if w.follow == nil || !w.follow(parentRel) {
		skip()
		return
	}
	target, err := filepath.EvalSymlinks(path)
	if errors.Is(err, fs.ErrPermission) {
		r.keepPrefix(key)
		r.failed(path, true, err, "cannot read what the link %s leads to: %v", path, err)
		return
	}
	if err != nil {
		if !gone(err) {
			r.keepPrefix(key)
		}
		skip()
		return
	}
	st, err := os.Stat(target)
	if err != nil || !st.IsDir() {
		skip()
		return
	}
	for _, s := range stack {
		if target == s || core.InsideDir(target, s) {
			r.rep.Skipped++
			r.detail("skipped %s: the link points back into a folder being mirrored", rel)
			return
		}
	}
	w.dir(target, rel, key, append(stack, target))
}

func joinRel(rel, name string) string {
	if rel == "" {
		return name
	}
	return rel + "/" + name
}

func (r *run) mirrorClaudeDir() {
	root := r.env.ClaudeDir
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		// Keep the existing mirror: a missing Claude dir is a setup problem,
		// not a reason to delete everything mirrored so far.
		r.keepPrefix("claude")
		r.failed(root, true, err, "the Claude folder %s is missing; set claude_dir in %s", root, r.env.ConfigPath())
		return
	}
	w := &walker{
		r: r,
		skip: func(rel, name string, isDir bool) bool {
			return claudeSkip(rel, name, isDir) || r.shared.Skips(rel)
		},
		follow: func(parentRel string) bool { return followParents[parentRel] },
	}
	w.tree(root, "claude")
}

// mirrorState copies claude-exchange's own seen.json and decisions.json for inspection,
// and the list of what the scratch archive leaves out.
func (r *run) mirrorState() {
	for _, name := range []string{"seen.json", "decisions.json", leftOutFile} {
		path := filepath.Join(r.env.StateDir, name)
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		r.mirrorFile(path, "state/"+name, info, false)
	}
}
