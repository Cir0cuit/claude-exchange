package bank

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

const (
	inboxArea = "inbox"
	inboxLog  = ".log"
)

// skipInboxDirs are the scratch mirror's skipped folders (DESIGN §3.4) minus
// .git, which the inbox keeps.
var skipInboxDirs = map[string]bool{
	"node_modules": true, "__pycache__": true, "Cache": true, "Code Cache": true,
	"GPUCache": true, "Service Worker": true, "ShaderCache": true,
	"GrShaderCache": true, "Crashpad": true,
}

// InboxEntry is one top-level entry of inbox/<host>/. From, Note and Time
// come from the last .log line for the name; without one, Time is the mtime.
type InboxEntry struct {
	Name  string
	Path  string
	IsDir bool
	Size  int64
	Files int
	Time  time.Time
	From  string
	Note  string
}

// InboxPut copies files or whole folders to inbox/<toHost>/<base name> and
// logs each one in inbox/<toHost>/.log. An existing entry is replaced only
// with overwrite; otherwise nothing is copied at all.
func InboxPut(env *core.Env, toHost string, paths []string, note string, overwrite bool) (CopyReport, error) {
	var rep CopyReport
	root, err := areaDir(env, inboxArea)
	if err != nil {
		return rep, err
	}
	to := strings.ToLower(strings.TrimSpace(toHost))
	if !core.ValidHost(to) {
		return rep, fmt.Errorf("%q is not a host name; use one such as fedora or windows", toHost)
	}
	if len(paths) == 0 {
		return rep, errors.New("no paths given to put in the inbox")
	}
	dir := filepath.Join(root, to)

	var jobs []*inboxJob
	names := map[string]bool{}
	for _, p := range paths {
		src, _, err := sourcePath(env, p)
		if err != nil {
			return rep, err
		}
		name := core.ShareSafeName(filepath.Base(src))
		if name == "" || name == "." || name == ".." || name == inboxLog || strings.ContainsAny(name, `/\`) {
			return rep, fmt.Errorf("cannot put %s in the inbox: unusable name %q", src, name)
		}
		if names[name] {
			return rep, fmt.Errorf("two of the paths are named %q; put them separately", name)
		}
		names[name] = true
		dst, err := childPath(dir, name)
		if err != nil {
			return rep, err
		}
		if src == dst || core.InsideDir(src, dst) || core.InsideDir(dst, src) {
			return rep, fmt.Errorf("cannot put %s in the inbox: it overlaps with %s", src, dst)
		}
		jobs = append(jobs, &inboxJob{src: src, name: name, dst: dst,
			fresh: filepath.Join(dir, "."+name+"."+env.Host+".cx-new.tmp"),
			old:   filepath.Join(dir, "."+name+"."+env.Host+".cx-old.tmp")})
	}
	free := func() error {
		for _, j := range jobs {
			if core.Exists(j.dst) && !overwrite {
				return fmt.Errorf("the inbox of %s already has %q; pass overwrite to replace it", to, j.name)
			}
		}
		return nil
	}
	if err := free(); err != nil {
		return rep, err
	}

	// The hidden names belong to this host; this keeps a second session of
	// this host from using the same ones at the same time.
	unlockHost, err := core.Lock(env.StateDir, "inbox-put")
	if errors.Is(err, core.ErrLocked) {
		return rep, errors.New("another session of this host is putting something in an inbox right now; try again when it is done")
	}
	if err != nil {
		return rep, err
	}
	defer unlockHost()

	if err := core.MkdirShare(dir); err != nil {
		return rep, err
	}
	// The copies can take minutes, so they are made under hidden names before
	// the lock on the exchange is taken: other hosts can go on writing.
	defer func() {
		for _, j := range jobs {
			_ = os.RemoveAll(j.fresh)
		}
	}()
	c := copier{skipDir: func(n string) bool { return skipInboxDirs[n] }, rep: &rep}
	for _, j := range jobs {
		_ = os.RemoveAll(j.fresh)
		core.RefreshLock(env.StateDir, "inbox-put")
		if err := c.copy(j.src, j.fresh, true); err != nil {
			return rep, fmt.Errorf("cannot put %s in the inbox of %s: %w", j.src, to, err)
		}
	}

	unlock, err := core.ShareLock(env, core.BankLock)
	if err != nil {
		return rep, err
	}
	defer unlock()
	if err := free(); err != nil { // somebody was faster
		return rep, err
	}
	stamp := env.Now().Format(time.RFC3339)
	for _, j := range jobs {
		if err := j.place(); err != nil {
			return rep, fmt.Errorf("cannot put %s in the inbox of %s: %w", j.src, to, err)
		}
		rep.Items = append(rep.Items, j.dst)
		line := strings.Join([]string{stamp, env.Host, j.name, singleLine(note)}, "\t")
		if err := appendShareLine(filepath.Join(dir, inboxLog), line); err != nil {
			return rep, err
		}
	}
	return rep, nil
}

// inboxJob is one entry on its way into an inbox. It is copied to fresh, a
// hidden sibling, and an entry it replaces stays in place until that copy is
// complete: a failed copy (unreadable source, full share) leaves the old one
// untouched. The hidden names start with a dot and end in .tmp, which
// InboxList leaves out.
type inboxJob struct{ src, name, dst, fresh, old string }

// place moves the finished copy to its name.
func (j *inboxJob) place() error {
	if core.Exists(j.dst) {
		_ = os.RemoveAll(j.old)
		if err := os.Rename(j.dst, j.old); err != nil {
			return fmt.Errorf("cannot replace %s: %w", j.dst, err)
		}
	}
	if err := os.Rename(j.fresh, j.dst); err != nil {
		_ = os.Rename(j.old, j.dst)
		return fmt.Errorf("cannot replace %s: %w", j.dst, err)
	}
	if err := os.RemoveAll(j.old); err != nil && core.Exists(j.old) {
		return fmt.Errorf("the new %s is in place, but the old copy %s could not be removed: %w", j.name, j.old, err)
	}
	return nil
}

// InboxList lists the top-level entries of inbox/<host>/ ("" = this host),
// newest first.
func InboxList(env *core.Env, host string) ([]InboxEntry, error) {
	root, err := areaDir(env, inboxArea)
	if err != nil {
		return nil, err
	}
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		host = env.Host
	}
	if !core.ValidHost(host) {
		return nil, fmt.Errorf("%q is not a host name", host)
	}
	dir := filepath.Join(root, host)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot list the inbox %s: %w", dir, err)
	}
	logs := readInboxLog(filepath.Join(dir, inboxLog))
	var out []InboxEntry
	for _, e := range entries {
		name := e.Name()
		if name == inboxLog || (strings.HasPrefix(name, ".") && strings.HasSuffix(name, ".tmp")) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		ent := InboxEntry{Name: name, Path: filepath.Join(dir, name), IsDir: e.IsDir(), Time: info.ModTime()}
		if e.IsDir() {
			ent.Size, ent.Files = treeSize(ent.Path)
		} else {
			ent.Size, ent.Files = info.Size(), 1
		}
		if l, ok := logs[name]; ok {
			ent.Time, ent.From, ent.Note = l.Time, l.From, l.Note
		}
		out = append(out, ent)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Time.Equal(out[j].Time) {
			return out[i].Time.After(out[j].Time)
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// InboxRemove deletes an entry from this host's own inbox.
func InboxRemove(env *core.Env, name string) error {
	root, err := areaDir(env, inboxArea)
	if err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	if err := core.ValidateName(name); err != nil {
		return fmt.Errorf("invalid inbox entry name: %w", err)
	}
	if name == inboxLog {
		return errors.New("the inbox log cannot be removed")
	}
	dir := filepath.Join(root, env.Host)
	path, err := childPath(dir, name)
	if err != nil {
		return err
	}
	unlock, err := core.ShareLock(env, core.BankLock)
	if err != nil {
		return err
	}
	defer unlock()
	if !core.Exists(path) {
		return fmt.Errorf("the inbox of %s has no entry %q", env.Host, name)
	}
	if err := os.RemoveAll(path); err != nil {
		return fmt.Errorf("cannot remove %s: %w", path, err)
	}
	return nil
}

// readInboxLog returns the last log line per entry name. A missing or
// damaged log only loses the sender and note, so errors are ignored.
func readInboxLog(path string) map[string]InboxEntry {
	out := map[string]InboxEntry{}
	f, err := os.Open(path)
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		parts := strings.SplitN(strings.TrimRight(sc.Text(), "\r"), "\t", 4)
		if len(parts) < 3 {
			continue
		}
		t, err := time.Parse(time.RFC3339, parts[0])
		if err != nil {
			continue
		}
		e := InboxEntry{Time: t, From: parts[1]}
		if len(parts) == 4 {
			e.Note = parts[3]
		}
		out[parts[2]] = e
	}
	return out
}
