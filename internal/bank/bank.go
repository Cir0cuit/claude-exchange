// Package bank manages the shared areas of the share (DESIGN §6): the memory
// bank, the tools registry, task handoffs and the per-host inbox. Every file
// and folder written here gets the share permissions of DESIGN §2.
package bank

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/derived"
)

// CopyReport says what a copy onto the share did.
type CopyReport struct {
	Items     []string // destination path of every top-level source
	Files     int      // files written
	Bytes     int64    // bytes written
	Unchanged int      // files already identical on the share
	BackedUp  int      // overwritten files saved under .prev/ first
	Skipped   []string // source paths left out (symlinks, skipped or derived folders, unreadable entries)
}

// areaDir returns <share>/<area>, or the share-unavailable error.
func areaDir(env *core.Env, area string) (string, error) {
	if err := env.RequireShare(); err != nil {
		return "", err
	}
	return env.SharePath(area), nil
}

// Every function that changes something here holds core.BankLock while it
// does: another computer may write to the same exchange at this moment.

// checkName validates a name that comes from a tool argument.
func checkName(kind, name string) error {
	if err := core.ValidateName(name); err != nil {
		return fmt.Errorf("invalid %s name: %w", kind, err)
	}
	if strings.HasPrefix(name, ".") {
		return fmt.Errorf("invalid %s name %q: it must not start with a dot", kind, name)
	}
	return nil
}

// childPath joins dir and name and makes sure the result stays inside dir.
func childPath(dir, name string) (string, error) {
	p := filepath.Join(dir, name)
	if !core.InsideDir(dir, p) {
		return "", fmt.Errorf("%q would resolve outside %s", name, dir)
	}
	return p, nil
}

// writeShareFile writes a whole file atomically with share permissions,
// creating missing parent folders with share permissions too.
func writeShareFile(path string, data []byte) error {
	if err := core.MkdirShare(filepath.Dir(path)); err != nil {
		return err
	}
	return core.AtomicWrite(path, data, 0o666)
}

// writeIfChanged is writeShareFile that skips identical content, so a
// regenerated index does not touch the share needlessly.
func writeIfChanged(path string, data []byte) error {
	if old, err := core.ReadFile(path); err == nil && string(old) == string(data) {
		return nil
	}
	return writeShareFile(path, data)
}

func copyShareFile(src, dst string) error {
	if err := core.MkdirShare(filepath.Dir(dst)); err != nil {
		return err
	}
	if err := core.CopyFile(src, dst); err != nil {
		return err
	}
	core.SharePerm(dst)
	return nil
}

// appendShareLine appends one line to a log file on the share.
func appendShareLine(path, line string) error {
	if err := core.MkdirShare(filepath.Dir(path)); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o666)
	if err != nil {
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	_, err = f.WriteString(line + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	core.SharePerm(path)
	return nil
}

// singleLine folds whitespace, including newlines, into single spaces.
func singleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// sourcePath turns a path given by the caller into a clean absolute path
// that exists. Relative paths are refused: the MCP server's working folder
// is not the session's, so they would be ambiguous.
func sourcePath(env *core.Env, p string) (string, fs.FileInfo, error) {
	p = core.NativePath(core.ExpandHome(strings.TrimSpace(p), env.Home))
	if p == "" {
		return "", nil, errors.New("an empty path was given")
	}
	if !filepath.IsAbs(p) {
		return "", nil, fmt.Errorf("%q is not an absolute path; give the full path", p)
	}
	p = filepath.Clean(p)
	st, err := os.Stat(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil, fmt.Errorf("%s does not exist", p)
		}
		return "", nil, fmt.Errorf("cannot read %s: %w", p, err)
	}
	if !st.IsDir() && !st.Mode().IsRegular() {
		return "", nil, fmt.Errorf("%s is neither a file nor a folder", p)
	}
	return p, st, nil
}

// copier copies files and folder trees onto the share.
type copier struct {
	skipDir func(name string) bool         // folders left out by name
	skip    func(dst string) bool          // destinations left out (reserved paths)
	backup  func(dst string) (bool, error) // called before an existing file is overwritten
	rep     *CopyReport
}

// copy copies src (a file or folder) to dst. top marks a path given by the
// caller: its errors fail the copy, while unreadable entries further down
// are skipped and reported.
func (c *copier) copy(src, dst string, top bool) error {
	var st fs.FileInfo
	var err error
	if top {
		st, err = os.Stat(src)
	} else {
		st, err = os.Lstat(src)
	}
	if err != nil {
		if top {
			return fmt.Errorf("cannot read %s: %w", src, err)
		}
		c.rep.Skipped = append(c.rep.Skipped, src)
		return nil
	}
	if c.skip != nil && c.skip(dst) {
		c.rep.Skipped = append(c.rep.Skipped, src)
		return nil
	}
	switch {
	case st.IsDir():
		return c.copyDir(src, dst, top)
	case st.Mode().IsRegular():
		return c.copyFile(src, dst, st)
	default: // symlinks below the top, devices, sockets
		c.rep.Skipped = append(c.rep.Skipped, src)
		return nil
	}
}

func (c *copier) copyDir(src, dst string, top bool) error {
	if src == dst {
		return nil
	}
	if core.InsideDir(src, dst) {
		return fmt.Errorf("cannot copy %s into itself (%s)", src, dst)
	}
	if st, err := os.Stat(dst); err == nil && !st.IsDir() {
		return fmt.Errorf("cannot copy the folder %s: %s already exists as a file", src, dst)
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		if top {
			return fmt.Errorf("cannot read the folder %s: %w", src, err)
		}
		c.rep.Skipped = append(c.rep.Skipped, src)
		return nil
	}
	// A build folder, a Python environment or a cache made here does not
	// work on another host. A folder the caller names itself is copied.
	if why := derived.Dir(entries); why != "" && !top {
		c.rep.Skipped = append(c.rep.Skipped, fmt.Sprintf("%s (%s)", src, why))
		return nil
	}
	if err := core.MkdirShare(dst); err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() && c.skipDir != nil && c.skipDir(e.Name()) {
			c.rep.Skipped = append(c.rep.Skipped, filepath.Join(src, e.Name()))
			continue
		}
		if err := c.copy(filepath.Join(src, e.Name()), filepath.Join(dst, core.ShareSafeName(e.Name())), false); err != nil {
			return err
		}
	}
	return nil
}

func (c *copier) copyFile(src, dst string, st fs.FileInfo) error {
	if src == dst {
		c.rep.Unchanged++
		return nil
	}
	if old, err := os.Stat(dst); err == nil {
		if old.IsDir() {
			return fmt.Errorf("cannot copy the file %s: %s already exists as a folder", src, dst)
		}
		if old.Size() == st.Size() && sameContent(src, dst) {
			c.rep.Unchanged++
			return nil
		}
		if c.backup != nil {
			saved, err := c.backup(dst)
			if err != nil {
				return err
			}
			if saved {
				c.rep.BackedUp++
			}
		}
	}
	if err := copyShareFile(src, dst); err != nil {
		return err
	}
	c.rep.Files++
	c.rep.Bytes += st.Size()
	return nil
}

func sameContent(a, b string) bool {
	ha, err := core.HashFile(a)
	if err != nil {
		return false
	}
	hb, err := core.HashFile(b)
	return err == nil && ha == hb
}

// treeSize returns the total size and number of regular files under path.
func treeSize(path string) (int64, int) {
	var size int64
	files := 0
	_ = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			size += info.Size()
			files++
		}
		return nil
	})
	return size, files
}
