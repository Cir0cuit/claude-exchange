package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

const (
	stageDir   = ".cx-stage"   // in the share root: files on their way in or out
	tmpDir     = ".cx-tmp"     // where rsync writes before it renames
	partialDir = ".cx-partial" // where rsync keeps the part of a broken transfer
)

// One batch is one transfer. What it brought is recorded before the next one
// starts, so a sync that breaks goes on where it stopped. Tests change these.
var (
	batchFiles       = 500
	batchBytes int64 = 256 << 20
)

// batches splits items so that no part has more than batchFiles of them or,
// unless it is a single one, more than batchBytes.
func batches[T any](items []T, size func(T) int64) [][]T {
	var out [][]T
	start, bytes := 0, int64(0)
	for i, it := range items {
		n := size(it)
		if i > start && (i-start >= batchFiles || bytes+n > batchBytes) {
			out = append(out, items[start:i])
			start, bytes = i, 0
		}
		bytes += n
	}
	if start < len(items) {
		out = append(out, items[start:])
	}
	return out
}

// path is the absolute path of rel, which uses slashes, in the share root.
func (r *session) path(rel string) string {
	return filepath.Join(r.env.ShareRoot, filepath.FromSlash(rel))
}

// place is host:path for rsync and scp. rel is below the exchange.
func (s *server) place(rel string, quoted bool) string {
	host := s.target.Host
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if s.target.User != "" {
		host = s.target.User + "@" + host
	}
	p := s.target.Path + "/" + rel
	// The old protocol of scp hands the path to the login shell; single
	// quotes mean the same in sh, fish and csh, and a path has none.
	if quoted {
		p = core.ShellQuote(p)
	}
	return host + ":" + p
}

// rsync runs one transfer of the listed files. partial is what rsync said
// when it left some of them out; isGone tells whether they are only not there
// any more.
func (r *session) rsync(ctx context.Context, args []string, files []string, bytes int64, from, to string) (partial string, err error) {
	shell := []string{"ssh"}
	for _, o := range r.srv.sshOptions() {
		if strings.ContainsAny(o, " '\"\\") {
			// rsync splits this text itself and knows both quotes.
			q := "'"
			if strings.Contains(o, q) {
				q = `"`
			}
			o = q + o + q
		}
		shell = append(shell, o)
	}
	all := append([]string{"-rtz", "--partial-dir=" + partialDir, "--files-from=-", "--from0",
		"--protect-args", "--timeout=120", "-e", strings.Join(shell, " ")}, args...)
	all = append(all, "--", from, to)
	out, err := r.srv.run(ctx, Command{Name: "rsync", Args: all, Stdin: []byte(strings.Join(files, "\x00") + "\x00")}, bytes)
	if err != nil {
		return "", err
	}
	switch out.Code {
	case 0:
		return "", nil
	case 23, 24: // some files could not be read, or are gone
		e := failure(r.srv.target, "rsync", out)
		if e.Kind != KindServer {
			return "", e
		}
		return e.Detail, nil
	}
	return "", failure(r.srv.target, "rsync", out)
}

// scp copies a whole folder between the sides, in the mode the server knows.
func (r *session) scp(ctx context.Context, upload bool, bytes int64, local, remote string, again func() error) error {
	run := func(old bool) (Output, error) {
		args := []string{"-q", "-r", "-p"}
		if old {
			args = append(args, "-O")
		}
		args = append(args, r.srv.sshOptions()...)
		args = append(args, "--")
		if upload {
			args = append(args, local, r.srv.place(remote, old))
		} else {
			args = append(args, r.srv.place(remote, old), local)
		}
		return r.srv.run(ctx, Command{Name: "scp", Args: args}, bytes)
	}
	out, err := run(r.oldScp)
	if err != nil {
		return err
	}
	if out.Code == 0 {
		return nil
	}
	first := failure(r.srv.target, "scp", out)
	noSFTP := strings.Contains(out.Stderr, "subsystem") || strings.Contains(out.Stderr, "scp: Connection closed")
	if r.oldScp || !(noSFTP || first.Kind == KindServer) {
		return first
	}
	// The server has no SFTP, or shows other paths over it.
	if err := again(); err != nil {
		return err
	}
	out, err = run(true)
	if err != nil {
		return err
	}
	if out.Code == 0 {
		r.oldScp = true
		return nil
	}
	if strings.Contains(out.Stderr, "option") { // an scp that has no -O
		return first
	}
	return failure(r.srv.target, "scp", out)
}

func total(files []File) (n int64) {
	for _, f := range files {
		n += f.Size
	}
	return n
}

// toStage are the options of rsync for a staging folder. A sync that broke can
// have left another version of the same size and time there, as two builds of one
// commit are, so rsync must not go by those.
var toStage = []string{"--chmod=D700,F600", "--ignore-times"}

// up brings files of this side, paths in the share root, into our staging
// folder on the server. It returns the name of each there, "" when it is
// another version than want by now or did not arrive; the reason for that is in
// r.stuck.
func (r *session) up(ctx context.Context, files []string, want []File) ([]string, error) {
	names := make([]string, len(files))
	if len(files) == 0 {
		return names, nil
	}
	if r.method == core.MethodRsync {
		send := func() (partial string, err error) {
			partial, err = r.rsync(ctx, toStage, files, total(want), r.env.ShareRoot+"/", r.srv.place(r.srv.stage+"/in/", false))
			for i, p := range files {
				names[i] = ""
				if f, ok := statFile(r.path(p)); ok && f.Size == want[i].Size && f.Nanos == want[i].Nanos {
					names[i] = p
				}
			}
			return partial, err
		}
		partial, err := send()
		if err != nil {
			return nil, err
		}
		if partial != "" && !isGone(partial) {
			return names, r.arrived(ctx, files, names, want, partial, send)
		}
		return names, nil
	}
	dir := r.path(stageDir + "/in")
	defer os.RemoveAll(dir)
	err := r.twice(func(whole bool) error {
		if err := r.pack(dir, files, names, want, whole); err != nil {
			return err
		}
		return r.scp(ctx, true, total(want), dir, r.srv.stage+"/", func() error { return nil })
	})
	return names, err
}

// twice runs a transfer with scp, and once more when scp failed over a file:
// it does not say which ones arrived. With whole, the files are read to their
// end before the transfer, and those where that fails are left out.
func (r *session) twice(try func(whole bool) error) error {
	err := try(false)
	if e := AsError(err); e != nil && e.Kind == KindServer {
		return try(true)
	}
	return err
}

// pack puts files of this side together in dir under the numbers 1, 2, …. names
// gets the number of each, "" for one that is another version than want or
// cannot be read; the reason for that is in r.stuck.
func (r *session) pack(dir string, files, names []string, want []File, whole bool) error {
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("cannot empty %s: %w", dir, err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("cannot create %s: %w", dir, err)
	}
	for i, p := range files {
		names[i] = ""
		delete(r.stuck, p)
		name := strconv.Itoa(i + 1)
		err := readable(r.path(p), whole)
		if err == nil {
			if cerr := linkOrCopy(r.path(p), filepath.Join(dir, name)); cerr != nil {
				if err = readable(r.path(p), true); err == nil {
					return cerr
				}
				_ = os.Remove(filepath.Join(dir, name))
			}
		}
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			t := trouble{text: oneLine(err.Error())}
			if errors.Is(err, fs.ErrPermission) {
				t.do = readHere
			}
			r.stuck[p] = t
			continue
		}
		// The link is the version that goes out, also when the file is
		// replaced meanwhile.
		if f, ok := statFile(filepath.Join(dir, name)); ok && same(f, want[i]) {
			names[i] = name
		}
	}
	return nil
}

// readable tries to open a file, and with whole to read all of it.
func readable(p string, whole bool) error {
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	if whole {
		_, err = io.Copy(io.Discard, f)
	}
	return err
}

// arrived looks which files of a transfer that rsync did not finish are in our
// staging folder on the server. An earlier sync that broke can have left
// another version of a file there, so the content decides. When the server
// cannot tell that, the files are sent again into an empty folder: rsync gives
// a file its name only when it is complete, so size and time are enough then.
func (r *session) arrived(ctx context.Context, files, names []string, want []File, why string, again func() (string, error)) error {
	in := r.srv.stage + "/in/"
	var ask []string
	for i, p := range files {
		if names[i] != "" {
			ask = append(ask, in+p)
		}
	}
	there, able, err := r.srv.sums(ctx, ask)
	if err != nil {
		return err
	}
	is := func(i int) bool {
		sum, err := sumFile(r.path(files[i]))
		return err == nil && there[in+files[i]] == sum
	}
	if !able {
		if err := r.srv.emptyIn(ctx); err != nil {
			return err
		}
		partial, err := again()
		if err != nil {
			return err
		}
		if partial != "" && !isGone(partial) {
			why = partial
		}
		list, err := r.srv.listIn(ctx)
		if err != nil {
			return err
		}
		is = func(i int) bool {
			f, ok := list[files[i]]
			return ok && f.Size == want[i].Size && f.Mtime == want[i].Mtime
		}
	}
	for i, p := range files {
		if names[i] != "" && !is(i) {
			names[i], r.stuck[p] = "", trouble{why, remedy(why, true)}
		}
	}
	return nil
}

// down brings files from the server, paths in the exchange, into the staging
// folder here. It returns where each of them is, "" when it is another version
// than want by now or did not arrive; the reason for that is in r.stuck.
func (r *session) down(ctx context.Context, files []string, want []File) ([]string, error) {
	paths := make([]string, len(files))
	if len(files) == 0 {
		return paths, nil
	}
	dir := r.path(stageDir + "/out")
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return nil, fmt.Errorf("cannot create %s: %w", dir, err)
	}
	at, why := func(i int) string { return filepath.Join(dir, strconv.Itoa(i+1)) }, ""
	if r.method == core.MethodRsync {
		partial, err := r.rsync(ctx, toStage, files, total(want), r.srv.place("", false), dir+"/")
		if err != nil {
			return nil, err
		}
		if !isGone(partial) {
			why = partial
		}
		at = func(i int) string { return filepath.Join(dir, filepath.FromSlash(files[i])) }
	} else {
		empty := func() error {
			if err := os.RemoveAll(dir); err != nil {
				return fmt.Errorf("cannot empty %s: %w", dir, err)
			}
			return nil
		}
		r.staged = true
		var cannot map[string]string
		err := r.twice(func(whole bool) (err error) {
			if err := empty(); err != nil {
				return err
			}
			if cannot, err = r.srv.gather(ctx, files, whole); err != nil {
				return err
			}
			return r.scp(ctx, false, total(want), filepath.Dir(dir), r.srv.stage+"/out", empty)
		})
		if err != nil {
			return nil, err
		}
		for p, why := range cannot {
			t := trouble{text: "server " + r.srv.target.Host + ": " + why}
			if denied(why) {
				t.do = readThere
			}
			r.stuck[p] = t
		}
	}
	for i := range files {
		if f, ok := statFile(at(i)); ok && same(f, want[i]) {
			paths[i] = at(i)
		} else if why != "" {
			r.stuck[files[i]] = trouble{why, remedy(why, false)}
		}
	}
	return paths, nil
}

// linkOrCopy puts src at dst, as a hard link where the file system has them.
func linkOrCopy(src, dst string) error {
	if err := os.Link(src, dst); err == nil {
		return nil
	} else if errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return core.CopyFile(src, dst)
}

// errOther is returned for a file that is not the planned version any more;
// the next sync looks at it again.
var errOther = errors.New("the file changed during the sync")

// expect checks that the file at rel is the one the plan was made from.
func (r *session) expect(rel string, from *File) error {
	if from == anyFile {
		return nil
	}
	info, err := os.Lstat(r.path(rel))
	if from == nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return errOther
	}
	if err != nil || !info.Mode().IsRegular() || !fileOf(info).still(*from) {
		return errOther
	}
	return nil
}

// now is the file at rel as it is on this side after a change.
func (r *session) now(rel string) File {
	f, _ := statFile(r.path(rel))
	return f
}

// noLinks checks that no folder above rel is a link. The folder can be written
// by other hosts, and a file that is put through a link lands outside it.
func (r *session) noLinks(rel string) error {
	for d := path.Dir(rel); d != "."; d = path.Dir(d) {
		if st, err := os.Lstat(r.path(d)); err == nil && isLink(st.Mode()) {
			return fmt.Errorf("%s is a link, so nothing is written below it", r.path(d))
		}
	}
	return nil
}

// put moves a staged file to rel with the time and the permissions of files
// in the exchange.
func (r *session) put(staged, rel string, from *File, f File) error {
	if err := r.noLinks(rel); err != nil {
		return err
	}
	// Folders without a file in them are not listed and are in the way of a
	// file only here.
	if st, err := os.Lstat(r.path(rel)); err == nil && st.IsDir() {
		core.RemoveEmptyTree(r.path(rel))
	}
	if err := r.expect(rel, from); err != nil {
		return err
	}
	dst := r.path(rel)
	if err := core.MkdirShare(filepath.Dir(dst)); err != nil {
		return err
	}
	mt := time.Unix(f.Mtime, 0)
	if err := os.Chtimes(staged, mt, mt); err != nil {
		return fmt.Errorf("cannot set the time of %s: %w", rel, err)
	}
	if f.Exec && runtime.GOOS != "windows" {
		_ = os.Chmod(staged, 0o700)
	}
	core.SharePermIn(staged, filepath.Dir(dst))
	if err := core.RenameOver(staged, dst); err != nil {
		return fmt.Errorf("cannot write %s: %w", dst, err)
	}
	return nil
}

// trash moves the file at rel to .remote-trash/<date>/<time>/.
func (r *session) trash(rel string, from *File) error {
	if err := errors.Join(r.noLinks(rel), r.noLinks(r.trashPath(rel))); err != nil {
		return err
	}
	if err := r.expect(rel, from); err != nil {
		return err
	}
	dst := r.path(r.trashPath(rel))
	if core.Exists(dst) {
		dst += "." + r.env.Now().Format("150405.000")
	}
	if err := core.MkdirShare(filepath.Dir(dst)); err != nil {
		return err
	}
	if err := core.RenameOver(r.path(rel), dst); err != nil {
		return fmt.Errorf("cannot move %s to %s: %w", rel, trashDir, err)
	}
	r.pruneAbove(rel)
	return nil
}

// trashPath is the place for the file at rel. Each sync has a folder of its
// own: a path can be a file in one and a folder in the next.
func (r *session) trashPath(rel string) string {
	if r.trashed == "" {
		r.trashed = trashDir + "/" + r.env.Now().Format("2006-01-02/150405")
	}
	return r.trashed + "/" + rel
}

// pruneAbove removes the folders above rel that are empty now, but not the
// first one.
func (r *session) pruneAbove(rel string) {
	for d := filepath.Dir(filepath.FromSlash(rel)); strings.ContainsRune(filepath.ToSlash(d), '/'); d = filepath.Dir(d) {
		if os.Remove(filepath.Join(r.env.ShareRoot, d)) != nil {
			return
		}
	}
}

// touch gives the file at rel the time of f, which has the same content.
func (r *session) touch(rel string, from *File, f File) error {
	if err := errors.Join(r.noLinks(rel), r.expect(rel, from)); err != nil {
		return err
	}
	mt := time.Unix(f.Mtime, 0)
	if err := os.Chtimes(r.path(rel), mt, mt); err == nil {
		return nil
	}
	// Only its owner may set the time of a file; a copy is ours.
	tmp := r.path(stageDir + "/touch")
	if err := os.MkdirAll(filepath.Dir(tmp), 0o700); err != nil {
		return err
	}
	if err := core.CopyFile(r.path(rel), tmp); err != nil {
		return err
	}
	return r.put(tmp, rel, from, f)
}

// purgeTrash deletes what is in .remote-trash for more than 30 days, by the
// name of its folder.
func (r *session) purgeTrash() {
	entries, err := os.ReadDir(r.path(trashDir))
	if err != nil {
		return
	}
	for _, e := range entries {
		day, err := time.Parse("2006-01-02", e.Name())
		if err == nil && e.IsDir() && r.env.Now().Sub(day) > 31*24*time.Hour {
			_ = os.RemoveAll(r.path(trashDir + "/" + e.Name()))
		}
	}
}
