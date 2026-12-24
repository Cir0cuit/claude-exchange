package remote

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// File is what a comparison knows about a file.
type File struct {
	Size  int64
	Mtime int64 // seconds since 1970
	Exec  bool  // the owner may run it; never compared
}

// Listing maps slash-separated paths to files.
type Listing map[string]File

// mtimeSlack is how far two modification times of one version may differ:
// some file systems store only every second second.
const mtimeSlack = 2

// same reports whether two files count as one version: DESIGN §12 compares
// size and time, not the content.
func same(a, b File) bool {
	d := a.Mtime - b.Mtime
	return a.Size == b.Size && d <= mtimeSlack && d >= -mtimeSlack
}

// The shared areas: many hosts write them, so they are compared file by file
// with the state after the last sync.
const (
	conflictDir = ".conflicts"
	trashDir    = ".remote-trash"
)

// sharedAreas are the shared folders in the share root. exchange.json is the
// one shared file beside them.
var sharedAreas = []string{"memory", "tools", "handoffs", "inbox", conflictDir}

// areaOf is the first element of a path.
func areaOf(p string) string {
	a, _, _ := strings.Cut(p, "/")
	return a
}

// generated are the indexes cx writes itself on every host.
var generated = map[string]bool{"memory/MEMORY.md": true, "tools/INDEX.md": true}

// neverSent reports whether a file or folder name stays on its side: files of
// a running transfer, locks and temp files.
func neverSent(name string) bool {
	return strings.HasPrefix(name, ".cx-") ||
		(strings.HasPrefix(name, ".") && strings.HasSuffix(name, ".tmp"))
}

// usable reports whether p can be a path on both sides. It also guards this
// host against a listing that points outside its folder.
func usable(p string, windows bool) bool {
	if p == "" || len(p) > 4000 || !utf8.ValidString(p) || strings.ContainsRune(p, '\\') {
		return false
	}
	for i := 0; i < len(p); i++ {
		if p[i] < 0x20 || p[i] == 0x7f {
			return false
		}
	}
	for _, el := range strings.Split(p, "/") {
		if el == "" || el == "." || el == ".." || neverSent(el) {
			return false
		}
		if windows {
			// A literal % is fine, everything else that ShareSafeName
			// changes is a name Windows does not take.
			plain := strings.ReplaceAll(el, "%", "_")
			if core.ShareSafeName(plain) != plain {
				return false
			}
		}
	}
	return true
}

// listLocal lists the regular files below root/<rel> as <rel>/<path>. found is
// false when the folder does not exist. Any other problem is an error: a
// listing that is not complete would look like deleted files. left counts
// names that cannot be transferred.
func listLocal(root, rel string, into Listing) (found bool, left []string, err error) {
	top := filepath.Join(root, filepath.FromSlash(rel))
	st, err := os.Stat(top)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil, nil
	}
	if err != nil {
		return false, nil, fmt.Errorf("cannot read %s: %w", top, err)
	}
	if !st.IsDir() {
		return false, nil, fmt.Errorf("%s is not a folder", top)
	}
	var walk func(dir, rel string) error
	walk = func(dir, rel string) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && dir != top {
				return nil // removed just now
			}
			return fmt.Errorf("cannot read %s: %w", dir, err)
		}
		for _, e := range entries {
			name := e.Name()
			if neverSent(name) {
				continue
			}
			p := rel + "/" + name
			full := filepath.Join(dir, name)
			switch {
			case e.IsDir():
				if !usable(name, runtime.GOOS == "windows") {
					left = append(left, p)
					continue
				}
				if err := walk(full, p); err != nil {
					return err
				}
			case e.Type().IsRegular():
				if !usable(name, runtime.GOOS == "windows") {
					left = append(left, p)
					continue
				}
				info, err := e.Info()
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				if err != nil {
					return fmt.Errorf("cannot read %s: %w", full, err)
				}
				into[p] = fileOf(info)
			}
		}
		return nil
	}
	err = walk(top, rel)
	return true, left, err
}

func fileOf(info fs.FileInfo) File {
	return File{Size: info.Size(), Mtime: info.ModTime().Unix(), Exec: info.Mode().Perm()&0o100 != 0}
}

// statFile looks at one file; ok is false when it is not a regular file.
func statFile(p string) (File, bool) {
	info, err := os.Lstat(p)
	if err != nil || !info.Mode().IsRegular() {
		return File{}, false
	}
	return fileOf(info), true
}

// foldNames removes from there the names that differ from another one only in
// letter case, for a host whose file system does not keep them apart. The
// name this side has wins, then the first one. Without that, one file here
// would stand for two on the server, and the missing one would count as
// deleted.
func foldNames(here, there Listing) (left []string) {
	keep := map[string]string{}
	for p := range here {
		keep[strings.ToLower(p)] = p
	}
	var names []string
	for p := range there {
		names = append(names, p)
	}
	sort.Strings(names)
	taken := map[string]bool{}
	for _, p := range names {
		low := strings.ToLower(p)
		if h, ok := keep[low]; ok {
			if _, both := there[h]; both && h != p {
				delete(there, p)
				left = append(left, p)
			}
			continue
		}
		if taken[low] {
			delete(there, p)
			left = append(left, p)
			continue
		}
		taken[low] = true
	}
	return left
}

// archive reports whether a path below hosts/<host>/ is in a zone from which
// nothing is ever deleted (DESIGN §3).
func archive(p string) bool {
	return p == "claude/history.jsonl" || strings.HasPrefix(p, "claude/projects/") ||
		strings.HasPrefix(p, "claude/file-history/") || strings.HasPrefix(p, "scratch/")
}

// keptCopy reports whether p is a copy the mirror set aside
// (<name>.cx-<date>), which is never deleted.
func keptCopy(p string) bool { return strings.Contains(path.Base(p), ".cx-") }
