package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// localMirror reads the head of hosts/<host>/ here.
func (r *session) localMirror(host string) (m Mirror, idLine string, info []byte) {
	return readMirror(r.env.ShareRoot, host)
}

func readMirror(root, host string) (m Mirror, idLine string, info []byte) {
	dir := filepath.Join(root, "hosts", host)
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return m, "", nil
	}
	m.Exists = true
	if data, err := core.ReadFile(filepath.Join(dir, core.MirrorIDFile)); err == nil {
		idLine, _, _ = strings.Cut(string(data), "\n")
		idLine = strings.TrimSpace(idLine)
		m.ID, m.Gen = core.ParseMirrorID(idLine)
	}
	if data, err := core.ReadFile(filepath.Join(dir, "host.json")); err == nil {
		info = data
		m.HasInfo = json.Unmarshal(data, &m.Info) == nil
	}
	return m, idLine, info
}

// takenFile stands in hosts/<host>/ here for a mirror that the server has and
// that could not be fetched, so that a host that chooses its name sees that this
// one is taken. Like every .cx- file it is never sent.
const takenFile = ".cx-taken"

// markTaken writes and removes these files after everything else was done.
func (r *session) markTaken(v *seen) error {
	if v.HostsShut {
		return nil
	}
	names, err := r.localHosts()
	if err != nil {
		return err
	}
	for _, h := range names {
		mark := r.path("hosts/" + h + "/" + takenFile)
		if here, _, _ := r.localMirror(h); core.Exists(mark) && (here.complete() || !v.Hosts[h].Exists) {
			if err := os.Remove(mark); err != nil {
				return fmt.Errorf("cannot delete %s: %w", mark, err)
			}
			_ = os.Remove(filepath.Dir(mark)) // when nothing else is in it
		}
	}
	if !r.joining {
		return nil
	}
	for h, there := range v.Hosts {
		here, _, _ := r.localMirror(h)
		if here.complete() || !(there.Shut || there.complete()) || r.mine().Has(there.ID) {
			continue
		}
		mark := "hosts/" + h + "/" + takenFile
		if err := errors.Join(r.ours(), r.noLinks(mark)); err != nil {
			return err
		}
		if err := core.MkdirShare(r.path("hosts/" + h)); err != nil {
			return err
		}
		if err := core.AtomicWrite(r.path(mark), []byte("The server has this host, and it could not be fetched yet.\n"), 0o666); err != nil {
			return err
		}
	}
	return nil
}

// localHosts lists the folders in hosts/.
func (r *session) localHosts() ([]string, error) {
	entries, err := os.ReadDir(r.path("hosts"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot list the hosts on the exchange: %w", err)
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() && core.ValidHost(e.Name()) {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

// mine is what this install remembers of its mirrors, read once before the
// mirror run and once after it.
func (r *session) mine() core.OwnMirrors {
	if r.own == nil {
		own := core.ReadOwnMirrors(r.env.StateDir)
		r.own = &own
	}
	return *r.own
}

// planHost asks PlanHost about one host. A folder that is a link is left alone:
// its files are outside the exchange.
func (r *session) planHost(host string, there Mirror, before bool) HostPlan {
	for _, d := range []string{"hosts", "hosts/" + host} {
		if st, err := os.Lstat(r.path(d)); err == nil && isLink(st.Mode()) {
			return HostPlan{Host: host, Act: HostRefuse,
				Why: fmt.Sprintf("%s on this computer is a link, so the host %s is not synced; put the folder itself there", d, host)}
		}
	}
	here, _, _ := r.localMirror(host)
	in := HostInput{
		Host: host, Own: host == r.env.Host, Me: r.env.LocalHostInfo(), Mine: r.mine(),
		Here: here, There: there, SkipOnPull: r.env.Remote.SkipOnPull,
		BeforeMirror: before, TakeOver: r.opts.TakeOver,
	}
	if k := r.st.Hosts[host]; k != nil {
		in.Known = *k
	}
	if in.Own && r.joining && !here.complete() && there.HasInfo {
		// This install has no mirror and may not even have its name yet:
		// what another install left under it comes along like any host.
		in.Own = in.Mine.Has(there.ID)
	}
	if in.Own && !before && here.ID != "" && len(in.Mine.IDs) > 0 && !in.Mine.Has(here.ID) {
		// The mirror run was refused: another install uses this name in the
		// same folder.
		in.Own = false
	}
	return PlanHost(in)
}

// planHosts plans every host of both sides.
func (r *session) planHosts(there map[string]Mirror) ([]HostPlan, error) {
	names, err := r.localHosts()
	if err != nil {
		return nil, err
	}
	for h := range there {
		names = append(names, h)
	}
	slices.Sort(names)
	var out []HostPlan
	for _, h := range slices.Compact(names) {
		out = append(out, r.planHost(h, there[h], false))
	}
	return out, nil
}

// syncHost carries out the plan for one host.
func (r *session) syncHost(ctx context.Context, p HostPlan, there Mirror) error {
	switch p.Act {
	case HostPush:
		return r.pushHost(ctx, p.Host)
	case HostFetch:
		return r.fetchHost(ctx, p.Host, false)
	}
	r.settle(p, there)
	return nil
}

// settle records a plan that moves nothing.
func (r *session) settle(p HostPlan, there Mirror) {
	switch p.Act {
	case HostNone:
		here, _, _ := r.localMirror(p.Host)
		if there.complete() && here.Gen >= there.Gen {
			k := r.st.host(p.Host)
			k.ID, k.Gen = there.ID, there.Gen
		}
	case HostRefuse, HostGone:
		r.settled[p.Host] = true
		if p.Act == HostRefuse && p.Host == r.env.Host {
			r.refused = core.NoControls(p.Why)
			r.note("%s", p.Why)
		} else {
			r.lasting("%s", p.Why)
		}
	}
}

// replanned takes over the plan of the second look at a host, which is another
// one than that of the first. When the host now goes the other way, that is
// left to the next sync.
func (r *session) replanned(p HostPlan, there Mirror) error {
	if p.Act == HostPush || p.Act == HostFetch {
		r.held("another computer changed the host %s on the server during the sync", p.Host)
		return nil
	}
	r.settle(p, there)
	return nil
}

func (r *session) listHost(host string) (Listing, error) {
	raw := Listing{}
	prefix := "hosts/" + host
	seen, err := listLocal(r.env.ShareRoot, prefix, raw)
	if err != nil {
		return nil, err
	}
	r.leftOut(seen.left)
	out := make(Listing, len(raw))
	for p, f := range raw {
		out[strings.TrimPrefix(p, prefix+"/")] = f
	}
	return out, nil
}

// pushHost sends a mirror to the server: files, then host.json, then
// .mirror-id.
func (r *session) pushHost(ctx context.Context, host string) (err error) {
	// The id is read before the files are listed. A mirror run that comes in
	// between makes the server's copy newer than its id says, never older.
	_, idLine, info := r.localMirror(host)
	v, err := r.srv.lookHost(ctx, host, true, r.method != core.MethodRsync)
	if err != nil {
		r.release(hostLock(host), false)
		return err
	}
	if v.Busy != "" {
		r.held("another computer is sending the host %s right now", host)
		return nil
	}
	finished := false
	stop := r.keepAlive(ctx, hostLock(host))
	defer func() {
		stop()
		if !finished {
			r.release(hostLock(host), false)
		}
	}()
	plan := r.planHost(host, v.Mirror, false)
	if plan.Act != HostPush {
		return r.replanned(plan, v.Mirror) // another computer was faster
	}
	if info == nil {
		return r.partial("", "the host %s is not sent, because %s cannot be read", host, r.path("hosts/"+host+"/host.json"))
	}
	r.leftOut(v.Left)
	here, err := r.listHost(host)
	if err != nil {
		return err
	}
	if r.folds() {
		r.leftOut(foldNames(here, v.Files, false))
	}
	if v.Folds {
		likeHere(here, v.Files)
		r.leftOut(foldNames(v.Files, here, false))
	}
	if plan.Union {
		skip := plan.Skip
		if host != r.env.Host {
			skip = append(slices.Clone(skip), r.env.Remote.SkipOnPull...)
		}
		if err := r.bring(ctx, host, PlanUnion(here, v.Files, skip), v.Files); err != nil {
			return err
		}
	}
	files := PlanFiles(here, v.Files, plan.Delete, plan.Skip)
	if err := r.room(files.Bytes, false); err != nil {
		return err
	}
	var ops []op
	prefix := "hosts/" + host + "/"
	for _, p := range sortedKeys(files.Aside) {
		ops = append(ops, op{do: "aside", path: prefix + p, arg: prefix + files.Aside[p], from: anyFile})
	}
	for _, p := range files.Delete {
		ops = append(ops, op{do: "del", path: prefix + p, from: anyFile})
	}
	for part := range slices.Chunk(ops, maxOps) {
		done, _, err := r.srv.apply(ctx, hostLock(host), part, "", false)
		if err != nil {
			return err
		}
		if !allDone(done) {
			return r.fault("server %s could not delete or rename files of the host %s%s", r.srv.target.Host, host, reason(done))
		}
	}
	r.res.Removed += len(files.Delete)
	sent := 0
	for _, part := range batches(files.Copy, func(p string) int64 { return here[p].Size }) {
		if err := r.sendPart(ctx, host, part, here); err != nil {
			return err
		}
		sent += len(part)
		r.res.Sent += len(part)
		for _, p := range part {
			r.res.BytesSent += here[p].Size
		}
		r.progress("sent %d of %s of the host %s", sent, countFiles(len(files.Copy)), host)
	}
	if err := r.srv.finishHost(ctx, host, info, idLine); err != nil {
		return err
	}
	finished = true
	k := r.st.host(host)
	k.ID, k.Gen = core.ParseMirrorID(idLine)
	if host == r.env.Host {
		k.Fetched, k.Skipped = false, nil
	}
	r.res.Hosts = append(r.res.Hosts, "sent "+host)
	return r.saveState()
}

func (r *session) sendPart(ctx context.Context, host string, part []string, here Listing) error {
	full := make([]string, len(part))
	bytes := int64(0)
	for i, p := range part {
		full[i] = "hosts/" + host + "/" + p
		bytes += here[p].Size
	}
	if r.method == core.MethodRsync {
		// Straight into the mirror: rsync then sends only the new end of a
		// transcript. Every file arrives under a temp name.
		partial, err := r.rsync(ctx, []string{"--chmod=D700,F600", "--temp-dir=" + tmpDir}, full, bytes,
			r.env.ShareRoot+"/", r.srv.place("", false))
		if err != nil {
			return err
		}
		if partial != "" {
			return r.notAll(remedy(partial, true), partial, "not all files of the host %s were sent", host)
		}
		return nil
	}
	want := make([]File, len(part))
	for i, p := range part {
		// A transcript that grew since is as good.
		want[i] = here[p]
		if f, ok := statFile(r.path(full[i])); ok {
			want[i] = f
		}
	}
	names, err := r.up(ctx, full, want)
	if err != nil {
		return err
	}
	var ops []op
	for i, n := range names {
		if why, ok := r.stuck[full[i]]; ok {
			delete(r.stuck, full[i])
			return r.notAll(why.do, why.text, "not all files of the host %s were sent", host)
		}
		if n == "" {
			return r.partial("", "files of the host %s changed while they were sent; the next sync goes on", host)
		}
		ops = append(ops, op{do: "put", path: full[i], arg: n, from: anyFile})
	}
	done, _, err := r.srv.apply(ctx, hostLock(host), ops, "", false)
	if err != nil {
		return err
	}
	if !allDone(done) {
		return r.fault("server %s could not store all files of the host %s%s", r.srv.target.Host, host, reason(done))
	}
	return nil
}

// fetchHost brings a mirror from the server. .mirror-id gets the value it had
// before the files were listed, so a mirror that changed meanwhile is fetched
// again.
func (r *session) fetchHost(ctx context.Context, host string, before bool) error {
	v, err := r.srv.lookHost(ctx, host, false, false)
	if err != nil {
		return err
	}
	plan := r.planHost(host, v.Mirror, before)
	if plan.Act != HostFetch {
		if before {
			return nil // the mirror run and the transfer after it look again
		}
		return r.replanned(plan, v.Mirror)
	}
	r.leftOut(v.Left)
	here, err := r.listHost(host)
	if err != nil {
		return err
	}
	if r.folds() {
		r.leftOut(foldNames(here, v.Files, false))
	}
	k := r.st.host(host)
	if host != r.env.Host || r.joining {
		// Recorded first: a fetch that breaks must not make this look like
		// a host of our own.
		k.Fetched = true
		if err := r.saveState(); err != nil {
			return err
		}
	}
	files := PlanFiles(v.Files, here, plan.Delete, plan.Skip)
	if err := r.room(files.Bytes, true); err != nil {
		return err
	}
	if err := r.ours(); err != nil {
		return err
	}
	prefix := "hosts/" + host + "/"
	for _, p := range sortedKeys(files.Aside) {
		if aside := r.path(prefix + files.Aside[p]); !core.Exists(aside) {
			if err := r.noLinks(prefix + p); err != nil {
				return err
			}
			if err := os.Rename(r.path(prefix+p), aside); err != nil {
				return fmt.Errorf("cannot keep the earlier copy of %s: %w", p, err)
			}
		}
	}
	for _, p := range files.Delete {
		if err := r.noLinks(prefix + p); err != nil {
			return err
		}
		if err := os.Remove(r.path(prefix + p)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("cannot delete %s: %w", r.path(prefix+p), err)
		}
		r.pruneAbove(prefix + p)
		r.res.Removed++
	}
	if err := r.noLinks(prefix + "host.json"); err != nil {
		return err
	}
	if err := core.MkdirShare(r.path("hosts/" + host)); err != nil {
		return err
	}
	if err := r.bring(ctx, host, files.Copy, v.Files); err != nil {
		return err
	}
	if err := r.noLinks(prefix + "host.json"); err != nil {
		return err
	}
	if v.Mirror.HasInfo {
		if err := core.AtomicWrite(r.path(prefix+"host.json"), v.JSON, 0o666); err != nil {
			return err
		}
	}
	if v.Mirror.ID != "" {
		if err := core.AtomicWrite(r.path(prefix+".mirror-id"), []byte(v.IDLine+"\n"), 0o666); err != nil {
			return err
		}
	}
	k.ID, k.Gen, k.Skipped = v.Mirror.ID, v.Mirror.Gen, plan.Skip
	r.res.Hosts = append(r.res.Hosts, "fetched "+host)
	return r.saveState()
}

// bring fetches files of a host mirror and puts them in place. It returns
// without an error only when all of them are there and on the disk.
func (r *session) bring(ctx context.Context, host string, files []string, there Listing) error {
	prefix := "hosts/" + host + "/"
	got := 0
	for _, part := range batches(files, func(p string) int64 { return there[p].Size }) {
		if err := r.ours(); err != nil {
			return err
		}
		full := make([]string, len(part))
		want := make([]File, len(part))
		for i, p := range part {
			full[i], want[i] = prefix+p, there[p]
			want[i].Exec = false
		}
		missing, why := 0, trouble{}
		if r.method == core.MethodRsync {
			for _, d := range []string{tmpDir, "hosts/" + host} {
				if err := core.MkdirShare(r.path(d)); err != nil {
					return err
				}
			}
			partial, err := r.rsync(ctx, []string{"--chmod=D755,F644", "--temp-dir=" + tmpDir}, full, total(want),
				r.srv.place("", false), r.env.ShareRoot+"/")
			if err != nil {
				return err
			}
			why = trouble{partial, remedy(partial, false)}
			dirs := map[string]bool{}
			for i, p := range full {
				if f, ok := statFile(r.path(p)); !ok || !same(f, want[i]) {
					missing++
					continue
				}
				r.res.BytesFetched += want[i].Size
				core.SharePerm(r.path(p))
				for d := filepath.Dir(r.path(p)); !dirs[d] && core.InsideDir(r.path("hosts/"+host), d); d = filepath.Dir(d) {
					dirs[d] = true
					core.SharePerm(d)
				}
			}
		} else {
			paths, err := r.down(ctx, full, want)
			if err != nil {
				return err
			}
			if err := r.ours(); err != nil {
				return err
			}
			for i, p := range paths {
				if p == "" {
					missing++
					if t, ok := r.stuck[full[i]]; ok {
						why = t
						delete(r.stuck, full[i])
					}
					continue
				}
				if err := r.put(p, full[i], anyFile, want[i]); err != nil {
					return err
				}
				r.res.BytesFetched += want[i].Size
			}
		}
		abs := make([]string, len(full))
		for i, p := range full {
			abs[i] = r.path(p)
		}
		if err := flush(r.env.ShareRoot, abs); err != nil {
			return fmt.Errorf("cannot write to the exchange: %w", err)
		}
		got += len(part) - missing
		r.res.Fetched += len(part) - missing
		r.progress("fetched %d of %s of the host %s", got, countFiles(len(files)), host)
		if missing > 0 && why.text != "" {
			return r.notAll(why.do, why.text, "%s of the host %s did not arrive", countFiles(missing), host)
		}
		if missing > 0 {
			return r.partial("", "%s of the host %s changed on the server while they were fetched; the next sync goes on", countFiles(missing), host)
		}
	}
	return nil
}

// notAll is the error for a host of which some files are not there: what
// happened, why, and what the user can do, "" when nobody knows. The next sync
// changes something only when the files were gone.
func (r *session) notAll(do, why, format string, args ...any) error {
	text := fmt.Sprintf(format, args...) + " (" + why + ")"
	if isGone(why) {
		text += "; the next sync goes on"
	}
	return r.partial(do, "%s", text)
}

func countFiles(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}
