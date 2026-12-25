package items

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// hashCache remembers the normalised size:hash of skill files by path, size
// and mtime in <state dir>/hash-cache-2.json, so a session start does not
// read every file of every host's skills again (the mirror keeps source
// mtimes, so mirrored files stay cached too). The file has its own name per
// format: earlier versions keep hash-cache.json, which is removed here after the
// first successful save.
type hashCache struct {
	path  string
	stale string // the cache file of an older format, removed after a save
	mu    sync.Mutex
	old   map[string]cachedFile
	used  map[string]cachedFile
	dirty bool
}

type cachedFile struct {
	Size  int64  `json:"s"`
	Mtime int64  `json:"m"`
	Sum   string `json:"h"`
	Abs   bool   `json:"a,omitempty"`
	// X are the home folders the text names, as "user/folder" (homeRefs).
	X []string `json:"x,omitempty"`
	// K counts the OS markers in a skill's SKILL.md: those of Windows, then
	// those of Linux and macOS, each counted up to minForeignMarkers. Empty
	// when they were not counted. Counting them is most of the cost of
	// sorting, so it is done once per version of the file.
	K []int `json:"k,omitempty"`
	// KV is the marker set (markerSet) the counts in K were made with.
	// Counts made with another set are made again.
	KV int `json:"kv,omitempty"`
}

// skillFile is the file of a skill whose text says which OS it is made for.
const skillFile = "SKILL.md"

// maxFactsSize is the size up to which a text file is searched for paths,
// home folders and OS markers.
const maxFactsSize = 1 << 20

// wantsMarks reports whether the OS markers of this file are counted.
func wantsMarks(path string, size int64) bool {
	return size <= maxFactsSize && filepath.Base(path) == skillFile
}

const (
	hashCacheName    = "hash-cache-2.json"
	oldHashCacheName = "hash-cache.json"
)

func loadHashCache(env *core.Env) *hashCache {
	c := &hashCache{
		path:  filepath.Join(env.StateDir, hashCacheName),
		stale: filepath.Join(env.StateDir, oldHashCacheName),
		old:   map[string]cachedFile{},
		used:  map[string]cachedFile{},
	}
	if data, err := core.ReadFile(c.path); err == nil {
		if json.Unmarshal(data, &c.old) != nil {
			c.old = map[string]cachedFile{}
		}
	}
	return c
}

// fileSum returns "size:hash" of a file's content, with text line ends
// normalised (a CRLF checkout equals an LF one), whether the text mentions
// an absolute path, and the home folders it names (homeRefs; text files of
// 1 MiB or less). ok is false when the file cannot be read.
func (c *hashCache) fileSum(path string) (sum string, abs bool, refs []string, ok bool) {
	st, err := os.Stat(path)
	if err != nil {
		return "", false, nil, false
	}
	c.mu.Lock()
	e, hit := c.old[path]
	c.mu.Unlock()
	// An entry written before the markers were counted, or counted with
	// other marker expressions, is read again.
	if hit && (len(e.K) != 2 || e.KV != markerSet) && wantsMarks(path, st.Size()) {
		hit = false
	}
	if !hit || e.Size != st.Size() || e.Mtime != st.ModTime().UnixNano() {
		data, err := core.ReadFile(path)
		if err != nil {
			return "", false, nil, false
		}
		e = cachedFile{Size: st.Size(), Mtime: st.ModTime().UnixNano()}
		norm := ""
		if isBinary(data) {
			e.Sum = fmt.Sprintf("%d:%s", len(data), core.HashBytes(data))
		} else {
			norm = normText(string(data))
			e.Sum = fmt.Sprintf("%d:%s", len(norm), core.HashString(norm))
			if len(data) <= maxFactsSize {
				e.Abs = hasAbsPath(norm)
				e.X = homeRefs(norm)
			}
		}
		if wantsMarks(path, int64(len(data))) {
			// The text a skill is judged by is its SKILL.md as skillEntry
			// reads it, whatever the file holds.
			if norm == "" {
				norm = normText(string(data))
			}
			e.K, e.KV = markCounts(norm), markerSet
		}
		c.mu.Lock()
		c.dirty = true
		c.mu.Unlock()
	}
	c.mu.Lock()
	c.used[path] = e
	c.mu.Unlock()
	return e.Sum, e.Abs, e.X, true
}

// marks returns the OS marker counts of a SKILL.md that fileSum looked at in
// this run (markCounts), nil when they were not counted.
func (c *hashCache) marks(path string) []int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if k := c.used[path].K; len(k) == 2 {
		return k
	}
	return nil
}

// save writes the cache when it changed. complete means every host was
// looked at, so entries not used any more can be dropped.
func (c *hashCache) save(complete bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.dirty && (!complete || len(c.used) == len(c.old)) {
		return
	}
	out := c.used
	if !complete {
		out = make(map[string]cachedFile, len(c.old)+len(c.used))
		for k, v := range c.old {
			out[k] = v
		}
		for k, v := range c.used {
			out[k] = v
		}
	}
	data, err := json.Marshal(out)
	if err != nil {
		return
	}
	// Best effort: without the cache the next run only reads more.
	if core.AtomicWrite(c.path, data, 0o644) == nil && c.stale != "" {
		_ = os.Remove(c.stale)
	}
}
