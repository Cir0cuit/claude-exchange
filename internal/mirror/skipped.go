package mirror

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// maxKeptNames is how many kept files a sync names for one skip path.
const maxKeptNames = 5

// claudeRel is the path below the Claude dir that a destination key stands
// for; ok is false for a key outside claude/.
func claudeRel(key string) (rel string, ok bool) {
	rest, ok := strings.CutPrefix(key, "claude/")
	if !ok {
		return "", false
	}
	parts := strings.Split(rest, "/")
	for i, p := range parts {
		parts[i] = core.UnshareName(p)
	}
	return strings.Join(parts, "/"), true
}

// skippedKey reports whether exchange.json leaves out what key stands for.
func (r *run) skippedKey(key string) bool {
	rel, ok := claudeRel(key)
	return ok && r.shared.Skips(rel)
}

// dropSkipped removes the copies of paths that are in "skip" of
// exchange.json and were mirrored before. A copy goes only when its original
// is still on this host and the manifest proves that the folder is this
// mirror's own; any other copy may be the last one and stays, unless the
// built-in lists exclude it.
func (r *run) dropSkipped() {
	if r.loaded.MirrorID != r.id {
		return
	}
	seen := map[string]bool{} // skip paths may overlap
	for _, pattern := range r.shared.Skip {
		var gone int
		var size int64
		var kept []string
		for _, root := range r.expandSkip(pattern) {
			var dirs []string
			_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
				if r.stopped() {
					return filepath.SkipAll
				}
				if err != nil {
					return nil
				}
				if d.IsDir() {
					dirs = append(dirs, path)
					return nil
				}
				rel, err := filepath.Rel(r.hostDir, path)
				if err != nil {
					return nil
				}
				key := filepath.ToSlash(rel)
				if seen[key] || !r.skippedKey(key) {
					return nil
				}
				seen[key] = true
				info, err := d.Info()
				if err != nil {
					return nil
				}
				if !tempName.MatchString(d.Name()) && !r.hasOriginal(key, info) {
					if excludedKey(key) {
						r.remove(key, "claude-exchange never mirrors such files")
						return nil
					}
					kept = append(kept, key)
					return nil
				}
				if !r.opts.DryRun {
					if err := os.Remove(path); err != nil {
						r.rep.Errors++
						r.detail("error: cannot delete %s: %v", path, err)
						return nil
					}
					delete(r.old, key)
					r.wrote()
				}
				gone++
				size += info.Size()
				return nil
			})
			if !r.opts.DryRun {
				for i := len(dirs) - 1; i >= 0; i-- {
					_ = os.Remove(dirs[i]) // only when empty
				}
				if !core.Exists(root) {
					r.removeEmptyParents(filepath.Dir(root))
				}
			}
		}
		r.rep.Deleted += gone
		if gone > 0 {
			verb := "removed"
			if r.opts.DryRun {
				verb = "would remove"
			}
			r.detail("%s %s of claude/%s, %s: exchange.json skips it and the originals are on this host", verb, countFiles(gone), pattern, core.HumanSize(size))
		}
		if len(kept) > 0 {
			sort.Strings(kept)
			names := strings.Join(kept[:min(len(kept), maxKeptNames)], ", ")
			if n := len(kept) - maxKeptNames; n > 0 {
				names += fmt.Sprintf(" and %d more", n)
			}
			r.detail("kept %s of claude/%s, which exchange.json skips: this may be the last copy, the original is gone or smaller now: %s", countFiles(len(kept)), pattern, names)
		}
	}
}

// hasOriginal reports whether the file that key is a copy of is still on
// this host. In the archive zones a larger copy counts as one without an
// original: it holds what the smaller original has lost. A link on the
// exchange that leads to the original itself is no copy.
func (r *run) hasOriginal(key string, dst fs.FileInfo) bool {
	rel, ok := claudeRel(key)
	if !ok {
		return false
	}
	st, err := os.Lstat(filepath.Join(r.env.ClaudeDir, filepath.FromSlash(rel)))
	if err != nil || !st.Mode().IsRegular() || os.SameFile(st, dst) {
		return false
	}
	return !inNoDelete(key) || dst.Size() <= st.Size()
}

// expandSkip lists what is in this host's mirror for one skip path. Every
// name comes from the folder listing: looking a name up would also find one in
// another letter case on Windows, which Skips does not match. Links are not
// followed, they may lead to the originals.
func (r *run) expandSkip(pattern string) []string {
	found := []string{r.dest("claude")}
	for _, el := range strings.Split(pattern, "/") {
		var next []string
		for _, dir := range found {
			if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
				continue
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			for _, d := range entries {
				if core.MatchElement(el, core.UnshareName(d.Name())) {
					next = append(next, filepath.Join(dir, d.Name()))
				}
			}
		}
		found = next
	}
	return found
}

func countFiles(n int) string { return plural(n, "file", "files") }

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
