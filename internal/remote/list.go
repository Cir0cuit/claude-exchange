package remote

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// File is what a comparison knows about a file.
type File struct {
	Size  int64
	Mtime int64 // seconds since 1970
	// Nanos is the exact time on this side, 0 when it is not known. In the
	// state of the last sync Mtime is the server's time and Nanos ours.
	Nanos int64
	Exec  bool // the owner may run it; never compared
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

// still reports whether f, a file on this side, is the version that this side
// had at the last sync. A side is compared with its own time then, to the
// last digit: an edit can come within the slack of the version before it.
func (f File) still(last File) bool {
	if f.Nanos != 0 && last.Nanos != 0 {
		return f.Size == last.Size && f.Nanos == last.Nanos
	}
	return same(f, last)
}

// stillThere is still for a file on the server.
func (f File) stillThere(last File) bool {
	if last.Nanos != 0 {
		return f.Size == last.Size && f.Mtime == last.Mtime
	}
	return same(f, last)
}

// joint is the state of a file that both sides have.
func joint(here, there File) File {
	return File{Size: here.Size, Mtime: there.Mtime, Nanos: here.Nanos, Exec: here.Exec}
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

// markedAreas are the shared folders that hold marks: a file with a random word
// for every sync that worked on the folder, on each side, the latest last. The
// state keeps the last one of each side. A folder that is lost loses the file
// too, also when a session or another computer makes the folder again before
// the next sync, and one from an older backup lacks the latest words. That
// tells a loss from a deletion of files. In .conflicts it does not matter:
// removing the folder is a way to say "done with them".
var markedAreas = []string{"memory", "tools", "handoffs", "inbox"}

const areaMark = ".cx-area"

// maxMarks is how many words the file holds on this side, where only the
// states of this folder look for theirs. The server keeps far more.
const maxMarks = 1000

// areaOf is the first element of a path.
func areaOf(p string) string {
	a, _, _ := strings.Cut(p, "/")
	return a
}

// generated are the indexes claude-exchange writes itself on every host.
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

// found is what listLocal saw besides the files.
type found struct {
	exists bool
	left   []string // names that cannot be transferred
	// odd are links and other things that are neither a file nor a folder.
	odd []string
}

// isLink reports whether a mode is one of a symbolic link or of a Windows
// junction.
func isLink(m fs.FileMode) bool { return m&(fs.ModeSymlink|fs.ModeIrregular) != 0 }

// listLocal lists the regular files below root/<rel> as <rel>/<path>. exists is
// false when the folder is missing. Any other problem is an error: a listing
// that is not complete would look like deleted files.
func listLocal(root, rel string, into Listing) (f found, err error) {
	top := filepath.Join(root, filepath.FromSlash(rel))
	st, err := os.Stat(top)
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, fmt.Errorf("cannot read %s: %w", top, err)
	}
	if !st.IsDir() {
		return f, fmt.Errorf("%s is not a folder", top)
	}
	f.exists = true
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
			if !usable(name, runtime.GOOS == "windows") {
				f.left = append(f.left, p)
				continue
			}
			switch {
			case e.IsDir():
				if err := walk(full, p); err != nil {
					return err
				}
			case e.Type().IsRegular():
				info, err := e.Info()
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				if err != nil {
					return fmt.Errorf("cannot read %s: %w", full, err)
				}
				into[p] = fileOf(info)
			default:
				f.odd = append(f.odd, p)
			}
		}
		return nil
	}
	return f, walk(top, rel)
}

func fileOf(info fs.FileInfo) File {
	return File{Size: info.Size(), Mtime: info.ModTime().Unix(), Nanos: info.ModTime().UnixNano(), Exec: info.Mode().Perm()&0o100 != 0}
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
// letter case, for a file system on the side of here that does not keep them
// apart. The name that is in here wins, then the first one. Without that, one
// file would stand for two of the other side, and the missing one would count
// as deleted. With dirs, the names of folders count too: files of two such
// folders would end up in one.
func foldNames(here, there Listing, dirs bool) (left []string) {
	// names calls f for the path and, with dirs, every folder above it.
	names := func(p string, f func(string)) {
		f(p)
		for d := path.Dir(p); dirs && d != "."; d = path.Dir(d) {
			f(d)
		}
	}
	keep, theirs := map[string]string{}, map[string]bool{}
	for p := range here {
		names(p, func(n string) { keep[strings.ToLower(n)] = n })
	}
	for p := range there {
		names(p, func(n string) { theirs[n] = true })
	}
	for low, n := range keep {
		if !theirs[n] {
			delete(keep, low) // renamed there
		}
	}
	for _, p := range sortedKeys(there) {
		other := false
		names(p, func(n string) {
			k, ok := keep[strings.ToLower(n)]
			other = other || (ok && k != n)
		})
		if other {
			delete(there, p)
			left = append(left, p)
			continue
		}
		names(p, func(n string) { keep[strings.ToLower(n)] = n })
	}
	return left
}

// likeHere gives the archived files in there, the listing of a file system that
// does not keep letter case apart, the names they have in here. Files of two
// folders are in one there, under the name of the first.
func likeHere(here, there Listing) {
	low := map[string]string{}
	for p := range here {
		if archive(p) {
			low[strings.ToLower(p)] = p
		}
	}
	for _, p := range sortedKeys(there) {
		if _, same := here[p]; same {
			continue
		}
		if h, ok := low[strings.ToLower(p)]; ok {
			if _, taken := there[h]; !taken {
				there[h] = there[p]
				delete(there, p)
			}
		}
	}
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
