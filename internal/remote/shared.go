package remote

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/bank"
	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// side is what the shared areas look like on this side.
type side struct {
	files Listing
	odd   map[string]bool     // see SharedInput.OddHere
	areas map[string][]string // the marks, see markedAreas
}

// listShared lists the shared areas of this side.
func (r *session) listShared() (side, error) {
	s := side{files: Listing{}, odd: map[string]bool{}, areas: map[string][]string{}}
	for _, p := range append([]string{core.SharedFile}, sharedAreas...) {
		if st, err := os.Lstat(r.path(p)); err == nil && isLink(st.Mode()) {
			s.odd[p] = true
		}
	}
	for _, a := range sharedAreas {
		if s.odd[a] {
			continue
		}
		seen, err := listLocal(r.env.ShareRoot, a, s.files)
		if err != nil {
			return side{}, err
		}
		r.leftOut(seen.left)
		for _, p := range seen.odd {
			s.odd[p] = true
		}
		if slices.Contains(markedAreas, a) {
			// Read after the listing: a folder that is made again meanwhile
			// has no mark.
			s.areas[a] = r.readMarks(a)
		}
	}
	if f, ok := statFile(r.path(core.SharedFile)); ok {
		s.files[core.SharedFile] = f
	}
	for p := range generated {
		delete(s.files, p)
	}
	// A disk that went away while it was read would look like deleted files.
	return s, r.ours()
}

func (r *session) readMarks(area string) []string {
	data, _ := core.ReadFile(r.path(area + "/" + areaMark))
	return strings.Fields(string(data))
}

// markArea gives a shared folder of this side a new mark and returns it.
func (r *session) markArea(area string) (string, error) {
	id, err := randomID()
	if err != nil {
		return "", err
	}
	if err := core.MkdirShare(r.path(area)); err != nil {
		return "", err
	}
	all := append(r.readMarks(area), id)
	all = all[max(0, len(all)-maxMarks):]
	return id, core.AtomicWrite(r.path(area+"/"+areaMark), []byte(strings.Join(all, "\n")+"\n"), 0o666)
}

// markAreas gives the shared folders of this side new marks. Whatever the sync
// learns from now on, a folder from an older backup does not have them. One that
// cannot be marked counts as lost, and does not hold up the others.
func (r *session) markAreas() (failed []string) {
	for _, a := range markedAreas {
		if st, err := os.Lstat(r.path(a)); err == nil && isLink(st.Mode()) {
			continue
		}
		if _, err := r.markArea(a); err != nil {
			failed = append(failed, a)
			r.lasting("the folder %s of the exchange here cannot be written, so nothing in it counts as deleted; give this user the right to write there (%v)", a, err)
		}
	}
	return failed
}

// marks joins the latest marks of both sides, "" for an area that lacks one.
func marks(here side, v *seen, area string) string {
	h := here.areas[area]
	if len(h) == 0 || v.Areas[area] == "" {
		return ""
	}
	return h[len(h)-1] + " " + v.Areas[area]
}

// lost names the areas that do not have the marks of the last sync any more.
func (r *session) lost(here side, v *seen) map[string]bool {
	out := map[string]bool{}
	for _, a := range markedAreas {
		mine, _, known := strings.Cut(r.st.Areas[a], " ")
		out[a] = !known || !slices.Contains(here.areas[a], mine) || !v.Keeps[a]
	}
	return out
}

// intact reports whether no shared folder was lost.
func (r *session) intact(here side, v *seen) bool {
	lost := r.lost(here, v)
	return !slices.ContainsFunc(markedAreas, func(a string) bool { return lost[a] && !here.odd[a] && !v.Odd[a] })
}

// learns reports whether the new state knows a version of a file that the old
// one does not, although nothing has to be done for it. The folders get new
// marks with it.
func (r *session) learns(plan SharedPlan) bool {
	for p, f := range plan.Base {
		if old, ok := r.st.Files[p]; (!ok || old != f.triple()) && slices.Contains(markedAreas, areaOf(p)) {
			return true
		}
	}
	return false
}

// planShared makes the plan for the shared areas from one look at the server.
func (r *session) planShared(v *seen, here side, same map[string]bool) SharedPlan {
	if r.folds() {
		r.leftOut(foldNames(here.files, v.Shared, true))
	}
	if v.Folds {
		left := foldNames(v.Shared, here.files, true)
		r.leftOut(left)
		for _, p := range left {
			r.unsent[p] = true
		}
	}
	return PlanShared(SharedInput{
		Host: r.env.Host, Here: here.files, There: v.Shared, OddHere: here.odd, OddThere: v.Odd,
		Lost: r.lost(here, v), Base: r.st.base(v.Known), Same: same,
	})
}

// record takes over what the plan says without doing any of its changes.
func (r *session) record(plan SharedPlan, here side, v *seen) {
	for _, p := range plan.Clash {
		r.lasting("%s is a file on one side and a folder on the other; rename one of them", p)
	}
	for _, l := range plan.Links {
		where := "on the server"
		if l.Here {
			where = "on this computer"
		}
		r.lasting("%s is a link %s; what it stands for is neither synced nor deleted; put the file or folder itself there", l.Path, where)
	}
	r.st.setBase(plan.Base)
	r.st.Token, r.st.Sent = v.Token, nil
	for _, a := range markedAreas {
		if here.odd[a] || v.Odd[a] {
			continue
		}
		if m := marks(here, v, a); m != "" {
			r.st.Areas[a] = m
		} else {
			delete(r.st.Areas, a)
		}
	}
}

// syncShared brings the shared areas and the program together, under the
// lock of the server.
func (r *session) syncShared(ctx context.Context) (err error) {
	wait := lockWait
	if d, ok := ctx.Deadline(); ok {
		wait = min(wait, time.Until(d)/2)
	}
	scp := r.method != core.MethodRsync
	v, err := r.srv.look(ctx, r.st, true, wait, scp)
	if err != nil {
		r.release(serverLock, false)
		return err
	}
	if v.Busy != "" {
		r.held("another computer is syncing with the server right now, so the shared files wait")
		return nil
	}
	stop := r.keepAlive(ctx, serverLock)
	defer func() {
		stop()
		r.release(serverLock, err == nil)
		r.staged = false
	}()
	if v.Unsure != "" {
		return r.partial(readThere, "the folder %s on server %s cannot be read completely, so no shared file was changed", v.Unsure, r.srv.target.Host)
	}
	if err := r.ours(); err != nil {
		return err
	}
	failed := r.markAreas()
	here, lerr := r.listShared()
	if lerr != nil {
		return lerr
	}
	for _, a := range failed {
		delete(here.areas, a)
	}
	for _, a := range markedAreas {
		if v.Areas[a] == "" && !v.Odd[a] {
			r.lasting("the folder %s on server %s cannot be written, so nothing in it counts as deleted; give the login there the right to write to it", a, r.srv.target.Host)
		}
	}
	if v.SentDone && r.st.Sent != nil {
		for p, f := range r.st.Sent.Files {
			if _, known := r.st.Files[p]; !known {
				r.st.Files[p] = f
			}
		}
	}
	switch lost := r.lost(here, v); {
	case r.st.Token == "":
	case !v.Known:
		r.note("the server is not where this host left it: it was restored or made again; nothing counts as deleted, so files that were deleted since can be back")
	default:
		for _, a := range markedAreas {
			if lost[a] && r.st.Areas[a] != "" {
				r.note("the folder %s was lost, made again or restored on one side; nothing in it counts as deleted, so files that were deleted since can be back", a)
			}
		}
	}
	plan := r.planShared(v, here, nil)
	if len(plan.Check) > 0 {
		same, err := r.compare(ctx, plan.Check)
		if err != nil {
			return err
		}
		plan = r.planShared(v, here, same)
	}
	r.record(plan, here, v)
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
	var errs []error
	if n := len(r.problems); n > 0 {
		errs = append(errs, r.partial(remedy(r.problems[0].Error(), false), "%s could not be written on this computer: %v", plural(n, "shared file", "shared files"), r.problems[0]))
	}
	return joinErrors(append(errs, r.stuckErr())...)
}

// stuckErr is the error for the shared files in r.stuck.
func (r *session) stuckErr() error {
	names := sortedKeys(r.stuck)
	if len(names) == 0 {
		return nil
	}
	for _, p := range names {
		if e := failure(r.srv.target, "ssh", Output{Code: 1, Stderr: r.stuck[p].text}); e.Kind == KindFull {
			return e
		}
	}
	first := r.stuck[names[0]]
	return r.partial(first.do, "%s could not be synced (%s)", plural(len(names), "file", "files"), first.text)
}

// change applies steps on the server and gives its change list a new entry for
// each script. news are the files that are new there, by the path of their
// step.
func (r *session) change(ctx context.Context, ops []op, news map[string]File) ([]opDone, error) {
	var done []opDone
	for part := range slices.Chunk(ops, maxOps) {
		word, err := randomID()
		if err != nil {
			return nil, err
		}
		r.st.Sent = &sent{Word: word, Files: map[string][3]int64{}}
		for _, o := range part {
			if f, ok := news[o.path]; ok {
				r.st.Sent.Files[o.path] = f.triple()
			}
		}
		if err := r.saveState(); err != nil {
			return nil, err
		}
		res, marked, err := r.srv.apply(ctx, serverLock, part, word, false)
		if err != nil {
			return nil, err
		}
		for a, ok := range marked {
			if mine, _, known := strings.Cut(r.st.Areas[a], " "); known && ok {
				r.st.Areas[a] = mine + " " + word
			} else {
				delete(r.st.Areas, a)
			}
		}
		if !allDone(res) {
			word += partWord
		}
		r.st.Token, r.st.Sent = word, nil
		done = append(done, res...)
	}
	return done, nil
}

// compare tells for files of the same size whether their content is the same.
func (r *session) compare(ctx context.Context, files []string) (map[string]bool, error) {
	there, _, err := r.srv.sums(ctx, files)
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
	miss := func(i int) { // it changed since the plan, or is stuck
		if _, stuck := r.stuck[part[i].Path]; !stuck {
			r.res.Late = append(r.res.Late, part[i].Path)
		}
	}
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
			miss(i)
		}
	}
	for i := range part {
		if part[i].Act == ActMerge && !dead[i] {
			ok, err := r.mergeLog(&part[i], staged[i])
			if errors.Is(err, fs.ErrPermission) {
				r.stuck[part[i].Path] = trouble{oneLine(err.Error()), writeHere}
			} else if err != nil {
				return err
			}
			if !ok {
				dead[i] = true
				miss(i)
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
			miss(i)
		}
	}

	// Change the server.
	var ops []op
	owner := []int{}
	add := func(i int, o op) { ops, owner = append(ops, o), append(owner, i) }
	news := map[string]File{}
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
			if c.There == nil {
				news[c.Path] = *c.Here
			}
		case ActKeepHere:
			add(i, op{do: "save", path: c.Path, arg: c.Copy, from: c.There})
			add(i, op{do: do, path: c.Path, arg: i2[i], from: c.There})
		case ActKeepThere:
			add(i, op{do: "put", path: c.Copy, arg: i2[i], from: anyFile})
		case ActTrashThere:
			add(i, op{do: "trash", path: c.Path, arg: r.trashPath(c.Path), from: c.There})
		}
	}
	stored := map[string]File{} // what the server has now
	if len(ops) > 0 {
		done, err := r.change(ctx, ops, news)
		if err != nil {
			return err
		}
		for k, d := range done {
			at := ops[k].path
			if ops[k].do == "save" {
				at = ops[k].arg
			}
			stored[at] = d.at
			if i := owner[k]; !d.ok && !dead[i] {
				dead[i] = true
				if d.why != "" {
					t := trouble{text: "server " + r.srv.target.Host + ": " + d.why}
					if denied(d.why) {
						t.do = writeThere
					}
					r.stuck[part[i].Path] = t
				}
				miss(i)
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
	if err := r.changeHere(part, dead, staged, base, stored); err != nil {
		return err
	}
	r.markPart(part, dead)
	r.st.setBase(base)
	return r.saveState()
}

// markPart gives the folders of a batch new marks on this side.
func (r *session) markPart(part []Change, dead []bool) {
	done := map[string]bool{}
	for i, c := range part {
		a := areaOf(c.Path)
		_, there, known := strings.Cut(r.st.Areas[a], " ")
		if dead[i] || done[a] || !known {
			continue
		}
		done[a] = true
		if mine, err := r.markArea(a); err == nil {
			r.st.Areas[a] = mine + " " + there
		} else {
			delete(r.st.Areas, a) // nothing counts as deleted then
		}
	}
}

func (r *session) changeHere(part []Change, dead []bool, staged []string, base, stored Listing) error {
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
			base[c.Path] = joint(*c.Here, stored[c.Path])
			r.res.Sent++
			r.res.BytesSent += c.Here.Size
		case ActTrashThere:
			delete(base, c.Path)
			r.res.Removed++
		case ActFetch:
			if err = r.put(staged[i], c.Path, c.Here, there); err == nil {
				base[c.Path] = joint(r.now(c.Path), there)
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
				base[c.Path] = joint(r.now(c.Path), there)
			}
		case ActKeepHere:
			// The server has our version by now.
			base[c.Path] = joint(*c.Here, stored[c.Path])
			r.res.Sent++
			r.res.BytesSent += c.Here.Size
			if err = r.put(staged[i], c.Copy, anyFile, File{Size: there.Size, Mtime: there.Mtime}); err == nil {
				base[c.Copy] = joint(r.now(c.Copy), stored[c.Copy])
				written = append(written, r.path(c.Copy))
				r.res.Conflicts = append(r.res.Conflicts, c.Copy)
			}
		case ActKeepThere:
			if err = errors.Join(r.expect(c.Path, c.Here), r.noLinks(c.Copy)); err == nil {
				if err = core.MkdirShare(filepath.Dir(r.path(c.Copy))); err == nil {
					err = core.CopyFile(r.path(c.Path), r.path(c.Copy))
				}
			}
			if err == nil {
				core.SharePerm(r.path(c.Copy))
				base[c.Copy] = joint(r.now(c.Copy), stored[c.Copy])
				r.res.Conflicts = append(r.res.Conflicts, c.Copy)
				if err = r.put(staged[i], c.Path, c.Here, there); err == nil {
					base[c.Path] = joint(r.now(c.Path), there)
					written = append(written, r.path(c.Path), r.path(c.Copy))
					r.res.Fetched++
					r.res.BytesFetched += there.Size
				}
			}
		}
		switch {
		case errors.Is(err, errOther):
			r.res.Late = append(r.res.Late, c.Path)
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
			return &Error{Kind: KindFull, Target: r.srv.target, Detail: "the exchange on this computer is full"}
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
	mine, err := core.ReadFile(r.path(c.Path))
	if err != nil {
		return false, fmt.Errorf("cannot read %s: %w", r.path(c.Path), err)
	}
	theirs, err := core.ReadFile(staged)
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

// deployLock is the ShareLock that "claude-exchange deploy" takes.
const deployLock = "deploy"

// localProgram reads the versions and the files of bin/ and skill/ here.
func (r *session) localProgram() (Program, Listing, error) {
	l, versions := Listing{}, map[string]string{}
	for _, d := range []string{"bin", "skill"} {
		if _, err := listLocal(r.env.ShareRoot, d, l); err != nil {
			return Program{}, nil, err
		}
		// Without its version the program would count as none.
		data, err := core.ReadFile(r.path(d + "/VERSION"))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return Program{}, nil, fmt.Errorf("cannot read %s: %w", r.path(d+"/VERSION"), err)
		}
		versions[d] = strings.TrimSpace(string(data))
	}
	return Program{Bin: versions["bin"], Skill: versions["skill"]}, l, nil
}

const (
	binVersion   = "bin/VERSION"
	skillVersion = "skill/VERSION"
	// formerSkill is where the skill was before 1.4.0.
	formerSkill = "skill/exchange/"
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
			if _, ok := from[p]; !ok && (strings.HasPrefix(p, "skill/claude-exchange/") || strings.HasPrefix(p, formerSkill)) {
				del = append(del, p)
			}
		}
	}
	return append(put, binVersion), del
}

// sameBuild compares the files of both sides when they have the same version of
// the program: the server has the same ones, or others. Of two builds of one
// version nobody can tell which is newer, so none of them is sent.
func (r *session) sameBuild(ctx context.Context, v *seen) (same, other bool, err error) {
	here, files, err := r.localProgram()
	if err != nil || !here.ready() || here.Bin != v.Versions.Bin {
		return false, false, err
	}
	put, _ := programSteps(files, nil)
	for _, p := range put {
		if f, ok := v.Program[p]; !ok || f.Size != files[p].Size {
			return false, true, nil
		}
	}
	there, able, err := r.srv.sums(ctx, put)
	if err != nil {
		return false, false, err
	}
	if !able {
		r.note("server %s has no program for checksums, so nobody can tell whether its claude-exchange %s is the build of this side", r.srv.target.Host, here.Bin)
		return false, true, nil
	}
	for _, p := range put {
		sum, err := sumFile(r.path(p))
		if err != nil {
			return false, false, fmt.Errorf("cannot read %s: %w", r.path(p), err)
		}
		switch there[p] {
		case sum:
		case "":
			return false, false, r.partial(readThere, "%s on server %s cannot be read", p, r.srv.target.Host)
		default:
			return false, true, nil
		}
	}
	return true, false, nil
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
			if err := r.stuckErr(); err != nil {
				return err
			}
			return r.partial("", "the program on the exchange changed while it was sent; the next sync goes on")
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
		done, _, err := r.srv.apply(ctx, serverLock, ops, "", true)
		if err != nil {
			return err
		}
		if !allDone(done) {
			return r.fault("server %s could not store claude-exchange %s%s", r.srv.target.Host, here.Bin, reason(done))
		}
		r.res.Program, r.res.Version = "sent claude-exchange "+here.Bin, here.Bin
		r.res.SameBuild = true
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
			if err := r.stuckErr(); err != nil {
				return err
			}
			return r.partial("", "the program on the server changed while it was fetched; the next sync goes on")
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
		r.res.Program = "fetched claude-exchange " + v.Versions.Bin
	}
	return nil
}
