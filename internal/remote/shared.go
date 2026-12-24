package remote

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/bank"
	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// listShared lists the shared areas of this side.
func (r *session) listShared() (l Listing, missing map[string]bool, err error) {
	l, missing = Listing{}, map[string]bool{}
	for _, a := range sharedAreas {
		found, left, err := listLocal(r.env.ShareRoot, a, l)
		if err != nil {
			return nil, nil, err
		}
		r.leftOut(left)
		if !found {
			missing[a] = true
		}
	}
	if f, ok := statFile(r.path(core.SharedFile)); ok {
		l[core.SharedFile] = f
	}
	for p := range generated {
		delete(l, p)
	}
	// A disk that went away while it was read would look like deleted files.
	return l, missing, r.ours()
}

// planShared makes the plan for the shared areas from one look at the server.
func (r *session) planShared(v *seen, here Listing, missing map[string]bool, same map[string]bool) SharedPlan {
	if runtime.GOOS == "windows" {
		r.leftOut(foldNames(here, v.Shared))
	}
	return PlanShared(SharedInput{
		Host: r.env.Host, Here: here, There: v.Shared, NoHere: missing, NoThere: v.Missing,
		Base: r.st.base(v.Known), Same: same,
	})
}

// syncShared brings the shared areas and the program together, under the
// lock of the server.
func (r *session) syncShared(ctx context.Context) (err error) {
	wait := lockWait
	if d, ok := ctx.Deadline(); ok {
		wait = min(wait, time.Until(d)/2)
	}
	scp := r.method != core.MethodRsync
	v, err := r.srv.look(ctx, r.st.Token, true, wait, scp)
	if err != nil {
		r.release(serverLock, false)
		return err
	}
	if v.Busy != "" {
		r.note("another computer is syncing with the server right now; the shared files wait for the next sync")
		return nil
	}
	stop := r.keepAlive(ctx, serverLock)
	defer func() {
		stop()
		r.release(serverLock, err == nil)
		r.staged = false
	}()
	if v.Unsure != "" {
		return r.fault("the folder %s on server %s cannot be read completely, so no shared file was changed", v.Unsure, r.srv.target.Host)
	}
	here, missing, lerr := r.listShared()
	if lerr != nil {
		return lerr
	}
	plan := r.planShared(v, here, missing, nil)
	if len(plan.Check) > 0 {
		same, err := r.compare(ctx, plan.Check)
		if err != nil {
			return err
		}
		plan = r.planShared(v, here, missing, same)
	}
	for _, p := range plan.Clash {
		r.lasting("%s is a file on one side and a folder on the other; rename one of them", p)
	}
	r.st.setBase(plan.Base)
	r.st.Token = v.Token
	if v.Token == "" {
		if _, err := r.change(ctx, nil); err != nil {
			return err
		}
	}
	if err := r.saveState(); err != nil {
		return err
	}
	r.free = v.Free

	// What goes to the trash goes first: a file that was renamed in letter
	// case only is one file where names are not kept apart.
	changes := slices.Clone(plan.Changes)
	slices.SortStableFunc(changes, func(a, b Change) int {
		trash := func(c Change) int {
			if c.Act == ActTrashHere || c.Act == ActTrashThere {
				return 0
			}
			return 1
		}
		return trash(a) - trash(b)
	})
	var upload, download int64
	for _, c := range changes {
		switch c.Act {
		case ActPush:
			upload += c.bytes()
		case ActFetch:
			download += c.bytes()
		default:
			upload += c.bytes()
			download += c.bytes()
		}
	}
	if err := errors.Join(r.room(upload, false), r.room(download, true)); err != nil {
		return err
	}
	done := 0
	for _, part := range batches(changes, Change.bytes) {
		if err := r.sharedPart(ctx, part); err != nil {
			return err
		}
		done += len(part)
		if len(changes) > 1 {
			r.progress("synced %d of %d shared files", done, len(changes))
		}
	}
	if len(changes) > 0 {
		r.purgeTrash()
	}
	if err := r.syncProgram(ctx, v); err != nil {
		return err
	}
	if n := len(r.problems); n > 0 {
		return r.fault("%s could not be written on this side: %v", plural(n, "shared file", "shared files"), r.problems[0])
	}
	return nil
}

// change applies steps on the server and gives its change list a new entry.
func (r *session) change(ctx context.Context, ops []op) ([]bool, error) {
	token, err := randomID()
	if err != nil {
		return nil, err
	}
	var done []bool
	for {
		n := min(len(ops), maxOps)
		part, err := r.srv.apply(ctx, serverLock, ops[:n], token, false)
		if err != nil {
			return nil, err
		}
		r.st.Token = token
		done = append(done, part...)
		if ops = ops[n:]; len(ops) == 0 {
			return done, nil
		}
	}
}

// compare tells for files of the same size whether their content is the same.
func (r *session) compare(ctx context.Context, files []string) (map[string]bool, error) {
	there, err := r.srv.sums(ctx, files)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, p := range files {
		sum, err := sumFile(r.path(p))
		// A server that cannot tell gets both versions kept.
		out[p] = err == nil && sum == there[p]
	}
	return out, nil
}

func sumFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// sharedPart carries out one batch: fetch, send, change the server, change
// this side, record. The losing version of a conflict is stored before
// anything replaces it.
func (r *session) sharedPart(ctx context.Context, part []Change) error {
	late := 0 // files that changed since the plan
	// Fetch.
	staged := make([]string, len(part))
	pick := func(use func(Change) *File) (idx []int, files []string, want []File) {
		for i, c := range part {
			if f := use(c); f != nil {
				idx, files, want = append(idx, i), append(files, c.Path), append(want, *f)
			}
		}
		return
	}
	dead := make([]bool, len(part))
	idx, files, want := pick(func(c Change) *File {
		switch c.Act {
		case ActFetch, ActKeepHere, ActKeepThere, ActMerge:
			return c.There
		}
		return nil
	})
	paths, err := r.down(ctx, files, want)
	if err != nil {
		return err
	}
	for k, i := range idx {
		if staged[i] = paths[k]; paths[k] == "" {
			dead[i] = true
			late++
		}
	}
	for i := range part {
		if part[i].Act == ActMerge && !dead[i] {
			ok, err := r.mergeLog(&part[i], staged[i])
			if err != nil {
				return err
			}
			if !ok {
				dead[i] = true
				late++
			}
		}
	}

	// Send.
	i2 := map[int]string{}
	idx, files, want = pick(func(c Change) *File {
		switch c.Act {
		case ActPush, ActKeepHere, ActKeepThere, ActMerge:
			return c.Here
		}
		return nil
	})
	names, err := r.up(ctx, files, want)
	if err != nil {
		return err
	}
	for k, i := range idx {
		if i2[i] = names[k]; names[k] == "" && !dead[i] {
			dead[i] = true
			late++
		}
	}

	// Change the server.
	var ops []op
	owner := []int{}
	add := func(i int, o op) { ops, owner = append(ops, o), append(owner, i) }
	for i, c := range part {
		if dead[i] {
			continue
		}
		do := "put"
		if areaOf(c.Path) == "tools" && ((c.Here != nil && c.Here.Exec) || (c.There != nil && c.There.Exec)) {
			do = "putx"
		}
		switch c.Act {
		case ActPush, ActMerge:
			add(i, op{do: do, path: c.Path, arg: i2[i], from: c.There})
		case ActKeepHere:
			add(i, op{do: "save", path: c.Path, arg: c.Copy, from: c.There})
			add(i, op{do: do, path: c.Path, arg: i2[i], from: c.There})
		case ActKeepThere:
			add(i, op{do: "put", path: c.Copy, arg: i2[i], from: anyFile})
		case ActTrashThere:
			add(i, op{do: "trash", path: c.Path, arg: r.trashPath(c.Path), from: c.There})
		}
	}
	if len(ops) > 0 {
		done, err := r.change(ctx, ops)
		if err != nil {
			return err
		}
		for k, ok := range done {
			if i := owner[k]; !ok && !dead[i] {
				dead[i] = true
				late++
			}
		}
	}

	// Change this side. From here on nothing waits for the network.
	if err := r.ours(); err != nil {
		return err
	}
	base := r.st.base(true)
	if base == nil {
		base = Listing{}
	}
	if err := r.changeHere(part, dead, staged, base, &late); err != nil {
		return err
	}
	r.st.setBase(base)
	if late > 0 {
		r.res.Late += late
	}
	return r.saveState()
}

func (r *session) changeHere(part []Change, dead []bool, staged []string, base Listing, late *int) error {
	needLock := slices.ContainsFunc(part, func(c Change) bool { return c.Act != ActPush && c.Act != ActTrashThere })
	if needLock {
		// The sessions of every host write here too.
		unlock, err := core.ShareLock(r.env, core.BankLock)
		if err != nil {
			return err
		}
		defer unlock()
	}
	var written []string
	reindex := false
	var problems []error
	for i, c := range part {
		if dead[i] {
			continue
		}
		var there File
		if c.There != nil {
			there = *c.There
			// Windows knows no such permission; an edit there keeps ours.
			there.Exec = areaOf(c.Path) == "tools" && (there.Exec || (c.Here != nil && c.Here.Exec))
		}
		var err error
		switch c.Act {
		case ActPush, ActMerge:
			base[c.Path] = *c.Here
			r.res.Sent++
			r.res.BytesSent += c.Here.Size
		case ActTrashThere:
			delete(base, c.Path)
			r.res.Removed++
		case ActFetch:
			if err = r.put(staged[i], c.Path, c.Here, there); err == nil {
				base[c.Path] = there
				written = append(written, r.path(c.Path))
				r.res.Fetched++
				r.res.BytesFetched += there.Size
			}
		case ActTrashHere:
			if err = r.trash(c.Path, c.Here); err == nil {
				delete(base, c.Path)
				r.res.Removed++
			}
		case ActTouch:
			if err = r.touch(c.Path, c.Here, there); err == nil {
				base[c.Path] = there
			}
		case ActKeepHere:
			// The server has our version by now.
			base[c.Path] = *c.Here
			r.res.Sent++
			r.res.BytesSent += c.Here.Size
			if err = r.put(staged[i], c.Copy, anyFile, File{Size: there.Size, Mtime: there.Mtime}); err == nil {
				base[c.Copy] = there
				written = append(written, r.path(c.Copy))
				r.res.Conflicts = append(r.res.Conflicts, c.Copy)
			}
		case ActKeepThere:
			if err = r.expect(c.Path, c.Here); err == nil {
				if err = core.MkdirShare(filepath.Dir(r.path(c.Copy))); err == nil {
					err = core.CopyFile(r.path(c.Path), r.path(c.Copy))
				}
			}
			if err == nil {
				core.SharePerm(r.path(c.Copy))
				base[c.Copy] = *c.Here
				r.res.Conflicts = append(r.res.Conflicts, c.Copy)
				if err = r.put(staged[i], c.Path, c.Here, there); err == nil {
					base[c.Path] = there
					written = append(written, r.path(c.Path), r.path(c.Copy))
					r.res.Fetched++
					r.res.BytesFetched += there.Size
				}
			}
		}
		switch {
		case errors.Is(err, errOther):
			*late++
		case err != nil:
			problems = append(problems, err)
		case c.Act != ActPush && c.Act != ActTrashThere && (areaOf(c.Path) == "memory" || areaOf(c.Path) == "tools"):
			reindex = true
		}
	}
	if reindex {
		if err := bank.Reindex(r.env); err != nil {
			r.note("%v", err)
		}
	}
	if len(written) > 0 {
		if err := flush(r.env.ShareRoot, written); err != nil {
			return fmt.Errorf("cannot write to the exchange: %w", err)
		}
	}
	for _, p := range problems {
		if core.IsNoSpace(p) {
			return &Error{Kind: KindFull, Target: r.srv.target, Detail: p.Error()}
		}
	}
	// One file that cannot be written does not hold up the others.
	r.problems = append(r.problems, problems...)
	return nil
}

// mergeLog writes the lines of both versions of an inbox log to the file here,
// which is then sent. It reports false when the file changed meanwhile.
func (r *session) mergeLog(c *Change, staged string) (bool, error) {
	unlock, err := core.ShareLock(r.env, core.BankLock)
	if err != nil {
		return false, err
	}
	defer unlock()
	if r.expect(c.Path, c.Here) != nil {
		return false, nil
	}
	mine, err := os.ReadFile(r.path(c.Path))
	if err != nil {
		return false, fmt.Errorf("cannot read %s: %w", r.path(c.Path), err)
	}
	theirs, err := os.ReadFile(staged)
	if err != nil {
		return false, fmt.Errorf("cannot read %s: %w", staged, err)
	}
	if merged := mergeLogs(mine, theirs); !bytes.Equal(merged, mine) {
		if err := core.AtomicWrite(r.path(c.Path), merged, 0o666); err != nil {
			return false, err
		}
	}
	f, ok := statFile(r.path(c.Path))
	c.Here = &f
	return ok, nil
}

// --- program and skill ---

// deployLock is the ShareLock that "cx deploy" takes.
const deployLock = "deploy"

// localProgram reads the versions and the files of bin/ and skill/ here.
func (r *session) localProgram() (Program, Listing, error) {
	read := func(dir string) string {
		data, _ := os.ReadFile(r.path(dir + "/VERSION"))
		return strings.TrimSpace(string(data))
	}
	l := Listing{}
	for _, d := range []string{"bin", "skill"} {
		if _, _, err := listLocal(r.env.ShareRoot, d, l); err != nil {
			return Program{}, nil, err
		}
	}
	return Program{Bin: read("bin"), Skill: read("skill")}, l, nil
}

const (
	binVersion   = "bin/VERSION"
	skillVersion = "skill/VERSION"
)

// programSteps is what brings a program and skill to the other side, in the
// order of a deploy: the programs, skill/VERSION, the skill, bin/VERSION. Every
// file goes, also one of the same size and time: two builds of one commit have
// such files.
func programSteps(from, to Listing) (put, del []string) {
	var bin, skill []string
	for _, p := range sortedKeys(from) {
		switch {
		case p == binVersion || p == skillVersion:
		case strings.HasPrefix(p, "bin/"):
			bin = append(bin, p)
		default:
			skill = append(skill, p)
		}
	}
	put = bin
	if _, ok := from[skillVersion]; ok {
		put = append(put, skillVersion)
		put = append(put, skill...)
		for _, p := range sortedKeys(to) {
			if _, ok := from[p]; !ok && strings.HasPrefix(p, "skill/exchange/") {
				del = append(del, p)
			}
		}
	}
	return append(put, binVersion), del
}

func isProgram(p string) bool { return path.Dir(p) == "bin" && p != binVersion }

// syncProgram brings the newer program and skill to the other side.
func (r *session) syncProgram(ctx context.Context, v *seen) error {
	here, _, err := r.localProgram()
	if err != nil {
		return err
	}
	if PlanProgram(here, v.Versions) == ProgramNone {
		return nil
	}
	// No deploy may run here meanwhile.
	unlock, err := core.ShareLock(r.env, deployLock)
	if err != nil {
		return err
	}
	defer unlock()
	here, files, err := r.localProgram()
	if err != nil {
		return err
	}
	sum := func(l Listing, names []string) (n int64, want []File) {
		for _, p := range names {
			n += l[p].Size
			want = append(want, l[p])
		}
		return
	}
	switch PlanProgram(here, v.Versions) {
	case ProgramPush:
		put, del := programSteps(files, v.Program)
		size, want := sum(files, put)
		if err := r.room(size, false); err != nil {
			return err
		}
		names, err := r.up(ctx, put, want)
		if err != nil {
			return err
		}
		if slices.Contains(names, "") {
			return r.fault("the program on the exchange changed while it was sent; the next sync goes on")
		}
		var ops []op
		for i, p := range put {
			do := "put"
			if isProgram(p) {
				do = "putx"
			}
			if p == binVersion {
				for _, d := range del {
					ops = append(ops, op{do: "del", path: d, from: anyFile})
				}
			}
			ops = append(ops, op{do: do, path: p, arg: names[i], from: anyFile})
		}
		done, err := r.srv.apply(ctx, serverLock, ops, "", true)
		if err != nil {
			return err
		}
		if slices.Contains(done, false) {
			return r.fault("server %s could not store cx %s", r.srv.target.Host, here.Bin)
		}
		r.res.Program, r.res.Version = "sent cx "+here.Bin, here.Bin
	case ProgramFetch:
		put, del := programSteps(v.Program, files)
		size, want := sum(v.Program, put)
		if err := r.room(size, true); err != nil {
			return err
		}
		paths, err := r.down(ctx, put, want)
		if err != nil {
			return err
		}
		if slices.Contains(paths, "") {
			return r.fault("the program on the server changed while it was fetched; the next sync goes on")
		}
		if err := r.ours(); err != nil {
			return err
		}
		var written []string
		for i, p := range put {
			if p == binVersion {
				for _, d := range del {
					if err := os.Remove(r.path(d)); err != nil {
						return fmt.Errorf("cannot delete %s: %w", r.path(d), err)
					}
					r.pruneAbove(d)
				}
				if err := flush(r.env.ShareRoot, written); err != nil {
					return fmt.Errorf("cannot write to the exchange: %w", err)
				}
			}
			f := want[i]
			f.Exec = isProgram(p)
			if err := r.put(paths[i], p, anyFile, f); err != nil {
				return err
			}
			written = append(written, r.path(p))
		}
		r.res.Program = "fetched cx " + v.Versions.Bin
	}
	return nil
}
