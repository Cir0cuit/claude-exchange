package mirror

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/derived"
)

// Limits of the scratch archive (DESIGN §3.4). Variables so tests can lower
// them.
var (
	// bulkMax and noteMax are what one session may have in the archive.
	// Small scripts and notes near the top of its folder have a limit of
	// their own, so that bulk data can never crowd them out.
	bulkMax = usage{32 << 20, 2000}
	noteMax = usage{16 << 20, 1000}
	// shareReserve is the free space kept on the exchange for transcripts,
	// memory and settings; scratch files are copied only above it.
	shareReserve uint64 = 1 << 30

	diskFree = core.DiskFree
)

const (
	noteMaxSize  = 256 << 10
	noteMaxDepth = 4 // path components below the session's folder
	// otherUnit stands for what lies in the scratch root outside any
	// session: only scripts and notes at most otherDepth deep are kept.
	otherUnit  = "(other)"
	otherDepth = 2
	// leftOutFile in the state dir says what the last run left out; it is
	// copied to hosts/<host>/state/ for sessions on other hosts.
	leftOutFile = "scratch-left-out.json"
	maxLeftDirs = 500
)

// LeftOut is what the scratch archive does not hold.
type LeftOut struct {
	// Folders maps a folder left out as a whole to the reason.
	Folders     map[string]string `json:"folders,omitempty"`
	MoreFolders int               `json:"more_folders,omitempty"`
	// Files counts single files left out by reason.
	Files map[string]int `json:"files,omitempty"`
	// OverLimit maps a session whose limit is used up to the number of its
	// files that were not copied.
	OverLimit map[string]int `json:"over_limit,omitempty"`
	// LowSpace is true when no scratch was copied, or not all of it,
	// because the exchange is nearly full.
	LowSpace bool `json:"low_space,omitempty"`
}

// Summary is one line about l, or "" when nothing was left out.
func (l LeftOut) Summary() string {
	var parts []string
	if n := len(l.Folders) + l.MoreFolders; n > 0 {
		parts = append(parts, fmt.Sprintf("%s", plural(n, "build, cache or environment folder", "build, cache or environment folders")))
	}
	files := 0
	for _, n := range l.Files {
		files += n
	}
	if files > 0 {
		parts = append(parts, fmt.Sprintf("%s (compiled, keys, account data, over 2 MB or outside a session)", plural(files, "single file", "single files")))
	}
	if len(l.OverLimit) > 0 {
		n := 0
		for _, c := range l.OverLimit {
			n += c
		}
		parts = append(parts, fmt.Sprintf("%s of %s over the limit per session", plural(n, "file", "files"), plural(len(l.OverLimit), "session", "sessions")))
	}
	if l.LowSpace {
		parts = append(parts, "new scratch files, because the exchange is nearly full")
	}
	return strings.Join(parts, "; ")
}

// ReadLeftOut returns what the last sync of this host left out.
func ReadLeftOut(stateDir string) LeftOut {
	var l LeftOut
	if data, err := core.ReadFile(filepath.Join(stateDir, leftOutFile)); err == nil {
		_ = json.Unmarshal(data, &l)
	}
	return l
}

func (l *LeftOut) folder(rel, why string) {
	if len(l.Folders) >= maxLeftDirs {
		l.MoreFolders++
		return
	}
	if l.Folders == nil {
		l.Folders = map[string]string{}
	}
	l.Folders[rel] = why
}

func (l *LeftOut) file(why string) {
	if l.Files == nil {
		l.Files = map[string]int{}
	}
	l.Files[why]++
}

// usage is [bytes, files].
type usage [2]int64

// candidate is a scratch file that may be archived.
type candidate struct {
	src, key string
	info     fs.FileInfo
	depth    int // path components below the session's folder
	siblings int // entries of its folder
	note     bool
}

var hashedProject = regexp.MustCompile(`^[0-9a-f]{16}$`)

// scratchUnit splits a path below a scratch root into the session's folder
// and the rest. Claude Code uses s/<number>/, <project slug>/<session id>/
// and, on Windows, <16 hex digits>/<session id>/.
func scratchUnit(rel string) (unit, rest string) {
	parts := strings.SplitN(rel, "/", 3)
	if len(parts) == 3 && (parts[0] == "s" || strings.HasPrefix(parts[0], "-") || hashedProject.MatchString(parts[0])) {
		return parts[0] + "/" + parts[1], parts[2]
	}
	return otherUnit, rel
}

// harnessDirs are folders Claude Code makes for itself in the scratch root.
var harnessDirs = regexp.MustCompile(`^(bundled-skills|bash-edit-diff|fswatch-probe-.*)$`)

// venvDirs are the generated folders of a Python environment; a script put
// next to them is kept.
var venvDirs = setOf("bin", "Scripts", "lib", "Lib", "lib64", "include", "Include", "share")

// asideSuffix is what keepOldCopy adds to a name.
var asideSuffix = regexp.MustCompile(`\.cx-[0-9]{8}-[0-9]{6}$`)

// isNote reports whether a file is a small script or note near the top of
// its session's folder.
func isNote(unit, rest string, size int64) bool {
	depth := strings.Count(rest, "/") + 1
	if unit == otherUnit && depth > otherDepth {
		return false
	}
	return depth <= noteMaxDepth && size <= noteMaxSize && derived.Text(asideSuffix.ReplaceAllString(rest, ""))
}

// mirrorScratch merges every scratch dir into scratch/, without what a
// program can make again and within a limit per session. When two dirs hold
// the same relative path, the first one listed wins.
func (r *run) mirrorScratch() {
	r.units, r.refused = map[string][]candidate{}, map[string]bool{}
	seen := map[string]bool{}
	for _, dir := range r.env.ScratchDirs {
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			continue
		}
		r.scanScratch(dir, "", "scratch", seen)
	}
	if r.stopped() {
		return // the scan is incomplete
	}
	used := r.archivedScratch(seen)
	names := make([]string, 0, len(r.units))
	for unit := range r.units {
		names = append(names, unit)
	}
	sort.Strings(names)
	for _, unit := range names {
		u := used[unit]
		if u == nil {
			u = &[2]usage{}
		}
		r.archiveUnit(unit, r.units[unit], u)
	}
	r.saveLeftOut()
}

// archivedScratch returns what each session has in the archive, bulk data
// and notes apart, and carries over the entries of files whose source is
// gone: the archive keeps those files, so they go on counting. seen holds
// the keys found in this run.
func (r *run) archivedScratch(seen map[string]bool) map[string]*[2]usage {
	used := map[string]*[2]usage{}
	for key, old := range r.old {
		rel, ok := strings.CutPrefix(key, "scratch/")
		if !ok {
			continue
		}
		if !seen[key] {
			if r.isRefused(key) || !r.trust && !core.Exists(r.dest(key)) {
				continue
			}
			r.files[key] = old
		}
		unit, rest := scratchUnit(rel)
		u := used[unit]
		if u == nil {
			u = &[2]usage{}
			used[unit] = u
		}
		c := class(isNote(unit, rest, old[0]))
		u[c][0] += old[0]
		u[c][1]++
	}
	return used
}

// class is the index of a file's limit: 0 for bulk data, 1 for notes.
func class(note bool) int {
	if note {
		return 1
	}
	return 0
}

// isRefused reports whether the rules leave out key or a folder above it.
func (r *run) isRefused(key string) bool {
	for {
		if r.refused[key] {
			return true
		}
		i := strings.LastIndexByte(key, '/')
		if i < 0 {
			return false
		}
		key = key[:i]
	}
}

// scanScratch collects the files of one folder that may be archived.
func (r *run) scanScratch(path, rel, key string, seen map[string]bool) {
	if r.stopped() {
		return
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		r.rep.Skipped++ // its archived files are carried over
		return
	}
	venv := false
	for _, d := range entries {
		venv = venv || d.Name() == "pyvenv.cfg"
	}
	// The scratch root, a session's folder and its scratchpad are never
	// left out as a whole, whatever a session puts directly into them.
	if !scratchBase(rel) && !venv {
		if why := derived.ScratchDir(filepath.Base(path), entries); why != "" {
			r.refuseDir(rel, key, why)
			return
		}
	}
	for _, d := range entries {
		name := d.Name()
		crel, ckey, cpath := joinRel(rel, name), key+"/"+core.ShareSafeName(name), filepath.Join(path, name)
		switch {
		case d.IsDir():
			switch {
			case scratchSkipDirs[name], cpath == r.shareRoot, rel == "" && harnessDirs.MatchString(name):
				r.rep.Skipped++
				r.refused[ckey] = true
			case venv && venvDirs[name]:
				r.refuseDir(crel, ckey, derived.PythonEnv)
			default:
				r.scanScratch(cpath, crel, ckey, seen)
			}
		case d.Type().IsRegular():
			info, err := d.Info()
			if err != nil {
				continue // vanished since the listing
			}
			unit, rest := scratchUnit(crel)
			note := isNote(unit, rest, info.Size())
			why := ""
			switch {
			case r.jsonInfo != nil && os.SameFile(info, r.jsonInfo):
				why = derived.Account
			case info.Size() > scratchMaxSize:
				why = "over 2 MB"
			case unit == otherUnit && !note:
				why = "outside a session's folder"
			default:
				why = derived.File(cpath, name, info.Size())
			}
			if why != "" {
				r.rep.Skipped++
				// A file that grew too large stays in the archive in its
				// earlier state and goes on counting.
				if !seen[ckey] && info.Size() <= scratchMaxSize {
					r.refused[ckey] = true
				}
				r.left.file(why)
				continue
			}
			if seen[ckey] {
				r.rep.Skipped++
				continue
			}
			seen[ckey] = true
			delete(r.refused, ckey)
			r.units[unit] = append(r.units[unit], candidate{
				src: cpath, key: ckey, info: info, depth: strings.Count(rest, "/"), siblings: len(entries), note: note,
			})
		default:
			r.rep.Skipped++ // links, sockets, pipes, devices
		}
	}
}

func (r *run) refuseDir(rel, key, why string) {
	r.rep.Skipped++
	r.refused[key] = true
	r.left.folder(rel, why)
}

// scratchBase reports whether rel is a folder Claude Code itself makes.
func scratchBase(rel string) bool {
	if rel == "" || rel == "s" {
		return true
	}
	unit, rest := scratchUnit(rel + "/")
	return unit != otherUnit && (rest == "" || rest == "scratchpad/")
}

// archiveUnit copies the files of one session within its limits: first what
// the archive already holds, then files near the top, those in small folders
// before those in large ones. used is what the session has in the archive.
func (r *run) archiveUnit(unit string, files []candidate, used *[2]usage) {
	archived := func(c candidate) bool { _, ok := r.old[c.key]; return ok }
	sort.SliceStable(files, func(i, j int) bool {
		a, b := files[i], files[j]
		if x, y := archived(a), archived(b); x != y {
			return x
		}
		if a.depth != b.depth {
			return a.depth < b.depth
		}
		if a.siblings != b.siblings {
			return a.siblings < b.siblings
		}
		return a.key < b.key
	})
	for _, c := range files {
		if r.stopped() {
			return
		}
		cur := entry{c.info.Size(), c.info.ModTime().UnixNano()}
		old, have := r.old[c.key]
		k, limit := class(c.note), bulkMax
		if c.note {
			limit = noteMax
		}
		// What the archive holds more once this file is copied.
		add := usage{cur[0], 1}
		if have && cur[0] >= old[0] {
			add = usage{cur[0] - old[0], 0}
			if _, rest := scratchUnit(strings.TrimPrefix(c.key, "scratch/")); class(isNote(unit, rest, old[0])) != k {
				add = usage{cur[0], 1} // a note that became too large to be one
			}
		} // a smaller file: mirrorFile keeps the earlier copy next to it
		next := usage{used[k][0] + add[0], used[k][1] + add[1]}
		over := add != usage{} && (next[0] > limit[0] || next[1] > limit[1])
		writes := !have || old != cur || !r.trust && !core.Exists(r.dest(c.key))
		if have && old == cur {
			over = false
		}
		if over || writes && !r.roomFor(cur[0]) {
			if have {
				r.files[c.key] = old // the earlier copy stays
			}
			r.rep.Skipped++
			if over {
				if r.left.OverLimit == nil {
					r.left.OverLimit = map[string]int{}
				}
				r.left.OverLimit[unit]++
			}
			continue
		}
		r.mirrorFile(c.src, c.key, c.info, true)
		if r.files[c.key] == cur {
			used[k] = next
		}
	}
}

// roomFor reports whether size more bytes leave the reserve free. The free
// space is asked once and then counted down. When it cannot be read, the
// copy is allowed: a full exchange still ends in an error.
func (r *run) roomFor(size int64) bool {
	if !r.roomKnown {
		r.roomKnown = true
		r.room = 1 << 62
		if free, err := diskFree(r.shareRoot); err == nil {
			r.room = int64(min(free, 1<<62)) - int64(shareReserve)
		}
	}
	if size > r.room {
		r.left.LowSpace = true
		return false
	}
	r.room -= size
	return true
}

// stopped reports whether the run ends early, and records an interruption.
func (r *run) stopped() bool {
	if r.abort == nil && r.ctx.Err() != nil {
		r.abort = ErrInterrupted
	}
	return r.abort != nil
}

// saveLeftOut records what this run left out, only when that changed.
func (r *run) saveLeftOut() {
	r.rep.LeftOut = r.left
	if r.opts.DryRun || r.stopped() {
		return
	}
	data, err := json.MarshalIndent(r.left, "", "  ")
	if err != nil {
		return
	}
	data = append(data, '\n')
	path := filepath.Join(r.env.StateDir, leftOutFile)
	old, err := core.ReadFile(path)
	if err == nil && string(old) == string(data) || err != nil && r.left.Summary() == "" {
		return
	}
	if err := core.AtomicWrite(path, data, 0o644); err != nil {
		r.detail("error: cannot record what the scratch archive leaves out: %v", err)
	}
}
