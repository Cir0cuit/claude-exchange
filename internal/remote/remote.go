// Package remote syncs the exchange with a folder on a server that is reached
// over SSH (DESIGN §12). Every host works on its own copy; this package brings
// the copy and the server together, with rsync, or with scp where rsync is
// missing.
//
//	Probe       one look at the server: its hosts, version, free space
//	Create      makes a folder on the server an exchange
//	Fetch       the first sync of a host that joins, in the foreground
//	Sync        one whole "claude-exchange sync": own copy back if lost, mirror run, transfer
//	ReadStatus  the outcome of the last sync, without the network
//
// plan.go decides and is pure; server.go and transfer.go do.
package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path"
	"runtime"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/mirror"
)

// Options controls one call.
type Options struct {
	// Mirror is the mirror run of this host (mirror.Run). Sync calls it
	// after a lost copy came back and before anything is sent, also when the
	// server does not answer. Its error is returned by Sync.
	Mirror func() error
	// Progress gets a line now and then during a long transfer.
	Progress func(line string)
	// Limit is how long the transfer after the mirror run may take, 0 for as
	// long as it needs (the sync at logout has little time).
	Limit time.Duration
	// Deadline is when everything must be done, zero for no such time. The
	// steps before the mirror run then leave most of the time to it.
	Deadline time.Time
	// Wait is how long Sync waits for another sync of this host to end.
	Wait time.Duration
	// TakeOver sends the own mirror over that of another install (claude-exchange
	// install --host given by the user).
	TakeOver bool
	// CompareProgram asks whether the server has this build of the program
	// when both sides name the same version; see Result.SameBuild.
	CompareProgram bool
	// Runner starts ssh, scp and rsync; nil means the real ones.
	Runner Runner
}

// Info is what Probe found on the server.
type Info struct {
	Target string
	// Method is what a sync would use: "rsync" or "scp".
	Method string
	// Version is the claude-exchange version on the server's exchange, "" for none.
	Version string
	Hosts   []core.HostInfo // sorted by name
	// HostsShut is true when the folder of the hosts cannot be read.
	HostsShut bool
	Free      int64 // bytes, -1 when unknown
	// ClockOff is the server's clock minus this host's.
	ClockOff time.Duration
	// Open is true when other accounts of the server can write to it.
	Open bool
}

// Result is what a sync did. When Err is nil and neither Busy nor Held is set,
// everything that was planned is done, but for the files in Late.
type Result struct {
	Target string
	Method string
	// Reached is true when the server answered.
	Reached bool
	// Busy is true when another sync is at work; the server part was left
	// to it.
	Busy bool
	// Err is what went wrong with the server, nil when the server part
	// worked. It is no reason for a failed "claude-exchange sync".
	Err error

	Sent, Fetched, Removed  int
	BytesSent, BytesFetched int64
	// Late are files that changed during the sync; the next one looks at them
	// again.
	Late []string
	// Held says why a part of the work was left to the next sync: another
	// computer has the lock on the server or changed something there.
	Held    string
	Hosts   []string // "sent fedora", "fetched windows"
	Program string   // "sent claude-exchange 1.4.0" or "fetched claude-exchange 1.4.0"
	// Version is the claude-exchange version on the server after the sync, "" when it has
	// none or did not answer.
	Version string
	// SameBuild is true when the server has the very program of this side: this
	// sync sent it, or Options.CompareProgram found it there. OtherBuild is true
	// when that found another one under the same version, or could not tell; no
	// sync sends this side's then.
	SameBuild, OtherBuild bool
	// Partial is true when Err is only about files or hosts that could not be
	// synced and everything else is done. The names of all hosts on the server
	// are in hosts/ then.
	Partial   bool
	Conflicts []string // new copies in .conflicts/
	Notes     []string
	// LeftOut are files whose names cannot be used on both sides.
	LeftOut []string
	// Waiting is how many changes of this side are not on the server.
	Waiting int
}

// session is one call of Sync or Fetch.
type session struct {
	env      *core.Env
	opts     Options
	srv      *server
	st       *state
	res      *Result
	method   string
	joining  bool // Fetch: this host may not have its name yet
	oldScp   bool // the server has no SFTP
	staged   bool // there may be a staging folder of ours on the server
	free     int64
	lasts    []string // notes for the status
	refused  string   // why the mirror of this host is not sent
	problems []error  // shared files that could not be written here
	// stuck are shared and program files that could not be brought to the other
	// side, with the reason. A file that changed meanwhile is in Result.Late.
	stuck map[string]trouble

	locked  bool             // the ShareLock "remote" is ours
	unlock  func()           // gives it back
	stopped func() bool      // the user or the system ended this run
	settled map[string]bool  // hosts that are not to be sent
	unsent  map[string]bool  // shared files whose names do not work on the server
	done    bool             // the transfer ran to its end
	trashed string           // see trashPath
	own     *core.OwnMirrors // see mine
	cancel  context.CancelCauseFunc
	clock   int64 // the server's clock minus ours, in seconds
}

// trouble is why a file could not be brought to the other side, and what the
// user can do about it, "" when nobody knows.
type trouble struct{ text, do string }

// remoteLock is the name of both locks of a sync: in the state dir and, for
// the other hosts that use the same folder, in the exchange.
const remoteLock = "remote"

func newServer(env *core.Env, opts Options) (*server, error) {
	if env.RemoteErr != nil {
		return nil, &Error{Kind: KindConfig, Detail: env.RemoteErr.Error()}
	}
	if !env.HasRemote() {
		return nil, &Error{Kind: KindConfig, Detail: "no server is configured"}
	}
	run := opts.Runner
	if run == nil {
		run = ExecRunner{}
	}
	id, err := randomID()
	if err != nil {
		return nil, err
	}
	return &server{runner: run, target: env.Remote.Target, config: env.Remote.SSHConfig,
		stage: ".cx-stage-" + id, owner: env.Host + " " + id}, nil
}

// chooseMethod settles "auto" once the server answered.
func chooseMethod(env *core.Env, srv *server, serverHasRsync bool) (string, error) {
	here := runtime.GOOS != "windows" && srv.runner.Has("rsync")
	switch env.Remote.Method {
	case core.MethodScp:
		return core.MethodScp, nil
	case core.MethodRsync:
		why := ""
		switch {
		case runtime.GOOS == "windows":
			why = "rsync is not used on Windows"
		case !here:
			why = "rsync is not installed on this host"
		case !serverHasRsync:
			why = "rsync is not installed on server " + srv.target.Host
		default:
			return core.MethodRsync, nil
		}
		return "", &Error{Kind: KindMethod, Target: srv.target, Detail: why}
	}
	if here && serverHasRsync {
		return core.MethodRsync, nil
	}
	return core.MethodScp, nil
}

// Probe looks at the server once and changes nothing.
func Probe(ctx context.Context, env *core.Env, opts Options) (Info, error) {
	srv, err := newServer(env, opts)
	if err != nil {
		return Info{}, err
	}
	v, err := srv.look(ctx, nil, false, 0, false)
	if err != nil {
		return Info{Target: srv.target.String()}, err
	}
	info := Info{Target: srv.target.String(), Version: v.Versions.Bin, Free: v.Free, ClockOff: clockOff(v), Open: v.Open, HostsShut: v.HostsShut}
	for name, m := range v.Hosts {
		h := m.Info
		h.Host = name
		info.Hosts = append(info.Hosts, h)
	}
	sort.Slice(info.Hosts, func(i, j int) bool { return info.Hosts[i].Host < info.Hosts[j].Host })
	info.Method, err = chooseMethod(env, srv, v.HasRsync)
	return info, err
}

func clockOff(v *seen) time.Duration {
	if v.Now == 0 {
		return 0
	}
	return time.Until(time.Unix(v.Now, 0)).Round(time.Second)
}

// Create makes the configured folder on the server an exchange. The folder
// must be empty or missing, and the folder above it must exist: a missing one
// usually means that a disk is not mounted. joined is true when it is an
// exchange already; that is left as it is. The program and the skill get there
// with the next Sync, once they are in the local copy.
func Create(ctx context.Context, env *core.Env, opts Options) (joined bool, err error) {
	srv, err := newServer(env, opts)
	if err != nil {
		return false, err
	}
	return srv.create(ctx)
}

// Fetch is the first sync of a host that joins an exchange. It makes the
// local copy when there is none and brings it and the server together,
// without a mirror run. Unlike Sync it returns a problem with the server as
// its error, also when another computer kept it from a part of the work: without
// an error everything is here but for the files in Result.Late, and with
// Result.Partial the error names all that is missing. One that broke goes on
// where it stopped; until then Unfinished is true.
//
// The host may not have its final name yet: when env.Host names another
// install on the server, that mirror is fetched like any other, so the caller
// finds the name taken in hosts/.
func Fetch(ctx context.Context, env *core.Env, opts Options) (Result, error) {
	opts.Mirror = nil
	res, err := syncAll(ctx, env, opts, true)
	if err == nil {
		err = res.Err
	}
	if err == nil && res.Busy {
		err = errors.New("another sync is running; try again when it is done")
	}
	if err == nil && res.Held != "" {
		err = &Error{Kind: KindBusy, Target: env.Remote.Target, Detail: res.Held + "; try again when it is done"}
	}
	return res, err
}

// Sync is one whole "claude-exchange sync" of a host with a server. The error is one of
// this host: of the mirror run, of the local exchange, or
// mirror.ErrInterrupted. Everything about the server is in Result.Err.
// Without a server it only calls opts.Mirror.
func Sync(ctx context.Context, env *core.Env, opts Options) (Result, error) {
	return syncAll(ctx, env, opts, false)
}

func syncAll(ctx context.Context, env *core.Env, opts Options, joining bool) (res Result, err error) {
	runMirror := func() error {
		if opts.Mirror == nil {
			return nil
		}
		return opts.Mirror()
	}
	if !env.HasRemote() && env.RemoteErr == nil {
		if joining {
			_, err := newServer(env, opts)
			return res, err
		}
		return res, runMirror()
	}
	if err := env.EnsureLocalCopy(); err != nil {
		return res, err
	}
	srv, err := newServer(env, opts)
	if err != nil {
		res.Err = err
		return res, runMirror()
	}
	res.Target = srv.target.String()

	sig, stopSignals := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	ctx, cancel := context.WithCancelCause(sig)
	defer cancel(nil)

	stopped := func() bool { return errors.Is(sig.Err(), context.Canceled) }
	unlock, err := lockHere(ctx, env, opts.Wait)
	if errors.Is(err, core.ErrLocked) {
		if stopped() {
			return res, mirror.ErrInterrupted
		}
		res.Busy = true
		return res, runMirror()
	}
	if err != nil {
		return res, err
	}
	defer unlock()

	st, err := loadState(env)
	if err != nil {
		return res, err
	}
	srv.owner = env.Host + "-" + st.Client + " " + strings.TrimPrefix(srv.stage, ".cx-stage-")
	srv.stage = ".cx-stage-" + env.Host + "-" + st.Client
	srv.joining = joining
	r := &session{env: env, opts: opts, srv: srv, st: st, res: &res, joining: joining, cancel: cancel, free: -1, settled: map[string]bool{}, unsent: map[string]bool{}, stuck: map[string]trouble{}}
	defer r.unlockShare()

	r.stopped = stopped
	mirrorErr := r.run(ctx, runMirror)
	switch {
	case r.stopped():
		mirrorErr, res.Err = mirror.ErrInterrupted, mirror.ErrInterrupted
	case errors.Is(res.Err, context.DeadlineExceeded):
		res.Err = &Error{Kind: KindServer, Target: srv.target, Detail: "there was not enough time to finish the sync with server " + srv.target.Host + "; " + srv.next()}
	case !r.done && res.Err == nil && !res.Busy && mirrorErr == nil:
		res.Err = r.fault("the sync with server %s ended before its work was done; %s", srv.target.Host, srv.next())
	}
	if res.Held != "" && !joining {
		res.Held += "; " + srv.next()
	}
	res.Partial = r.done && !res.Busy && res.Held == "" && mirrorErr == nil && onlyParts(res.Err)
	r.finish(mirrorErr)
	return res, mirrorErr
}

// foldsCase is a variable for tests.
var foldsCase = core.FoldsCase

// folds reports whether the exchange on this side does not keep names apart
// that differ only in letter case. That depends on its file system: Linux
// mounts such ones too.
func (r *session) folds() bool { return foldsCase(r.env.ShareRoot) }

// held notes that another computer kept this sync from a part of its work.
func (r *session) held(format string, args ...any) {
	if r.res.Held != "" {
		r.res.Held += "; "
	}
	r.res.Held += fmt.Sprintf(format, args...)
}

// lockHere takes the lock of this host's state dir.
func lockHere(ctx context.Context, env *core.Env, wait time.Duration) (func(), error) {
	deadline := time.Now().Add(wait)
	for {
		unlock, err := core.Lock(env.StateDir, remoteLock)
		if err == nil || !errors.Is(err, core.ErrLocked) || !time.Now().Before(deadline) {
			return unlock, err
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// run is the order of DESIGN §12. What goes wrong with the server ends up in
// res.Err; the mirror run happens in any case.
func (r *session) run(ctx context.Context, runMirror func() error) error {
	res := r.res
	// The mirror run must not wait for a server that accepts the connection
	// and then says nothing.
	early, stopEarly := r.early(ctx)
	v, err := r.srv.look(early, r.st, false, 0, false)
	stopEarly()
	if err != nil && ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
		err = &Error{Kind: KindUnreachable, Target: r.srv.target, Detail: "it did not answer in time"}
	}
	if err == nil {
		res.Reached, res.Version = true, v.Versions.Bin
		r.free, r.clock = v.Free, int64(clockOff(v)/time.Second)
		r.method, err = chooseMethod(r.env, r.srv, v.HasRsync)
		res.Method = r.method
	}
	if err != nil {
		res.Err = err
		if r.stopped() {
			return nil
		}
		return r.runOwn(runMirror)
	}

	// The copy of this host is gone here, or older than the server's: bring
	// it back before the mirror run starts a new one.
	own := r.env.Host
	var back error
	if r.planHost(own, v.Hosts[own], true).Act == HostFetch {
		if err := r.lockShare(); errors.Is(err, core.ErrLocked) {
			res.Busy = true
		} else if err != nil {
			res.Err = err
		} else {
			fetch, stop := ctx, func() {}
			if !r.opts.Deadline.IsZero() {
				fetch, stop = r.early(ctx)
			}
			back = r.fetchHost(fetch, own, true)
			stop()
			// Whatever is wrong with this mirror, the shared files still go.
			if r.gone(ctx, back) || errors.Is(back, context.DeadlineExceeded) {
				res.Err = back
			}
		}
	}
	if r.stopped() {
		return nil
	}
	mirrorErr := r.runOwn(runMirror)
	r.own = nil
	if t := v.Hosts[own]; r.opts.TakeOver && mirrorErr == nil && t.ID != "" && !(r.mine().Has(t.ID) && r.mine().Wrote(t.ID, t.Gen, t.Info)) {
		if err := mirror.Renew(r.env, t.ID, t.Info.LastSync); err != nil {
			back = joinErrors(back, err)
			r.opts.TakeOver = false
		}
		r.own = nil
	}
	if errors.Is(mirrorErr, mirror.ErrBusy) {
		// That run does the server part as well.
		res.Busy = true
	}
	if ctx.Err() != nil && res.Err == nil {
		// The time was over, or the lock was lost, between two commands.
		res.Err = context.Cause(ctx)
	}
	if res.Err != nil || res.Busy || errors.Is(mirrorErr, mirror.ErrInterrupted) ||
		errors.Is(mirrorErr, core.ErrShareUnavailable) {
		res.Err = joinErrors(res.Err, back)
		return mirrorErr
	}
	if r.opts.Limit > 0 {
		short, cancel := context.WithTimeout(ctx, r.opts.Limit)
		defer cancel()
		ctx = short
	}
	if !r.opts.Deadline.IsZero() {
		short, cancel := context.WithDeadline(ctx, r.opts.Deadline)
		defer cancel()
		ctx = short
	}
	err = r.transfer(ctx, v)
	if err != nil && ctx.Err() != nil {
		res.Err = context.Cause(ctx)
	} else {
		res.Err = joinErrors(back, err)
	}
	return mirrorErr
}

// runOwn does the mirror run. When the own mirror here is still lost or older
// than the last sync left it, the archive on the server has files that are
// missing here, and the mirror run hides that: it starts a new mirror or raises
// the generation. So what the state knows of the server's mirror is forgotten
// first, and the next push fetches those files.
func (r *session) runOwn(runMirror func() error) error {
	here, _, _ := r.localMirror(r.env.Host)
	k := r.st.Hosts[r.env.Host]
	if k == nil || k.ID == "" || (here.complete() && here.ID == k.ID && here.Gen >= k.Gen) {
		return runMirror()
	}
	err := r.lockShare()
	if errors.Is(err, core.ErrLocked) {
		return runMirror() // that sync has the state; a new mirror has another id anyway
	}
	if err == nil {
		k.ID, k.Gen = "", 0
		err = r.saveState()
	}
	if err != nil {
		r.note("%v", err)
	}
	return runMirror()
}

// gone reports whether err means that nothing more can be done with the
// server. One part that cannot be synced does not stop the others.
func (r *session) gone(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}
	e := AsError(err)
	return ctx.Err() != nil || (e != nil && e.Kind != KindServer && e.Kind != KindFull)
}

// joined is several errors in one line.
type joined struct{ errs []error }

func (j joined) Error() string {
	var texts []string
	for _, e := range j.errs {
		texts = append(texts, e.Error())
	}
	return strings.Join(texts, "; ")
}

// Unwrap makes errors.Is and errors.As look at each of them.
func (j joined) Unwrap() []error { return j.errs }

// joinErrors joins the errors of the parts of a sync, each text once. When a
// side is full, everything after that fails for the same reason.
func joinErrors(errs ...error) error {
	var out []error
	seen, full := map[string]bool{}, false
	for _, err := range errs {
		if err == nil || seen[err.Error()] {
			continue
		}
		e := AsError(err)
		isFull := core.IsNoSpace(err) || (e != nil && e.Kind == KindFull)
		if isFull && full {
			continue
		}
		full = full || isFull
		seen[err.Error()] = true
		out = append(out, err)
	}
	switch len(out) {
	case 0:
		return nil
	case 1:
		return out[0]
	}
	return joined{out}
}

// lookLimit is how long the first look at the server may take.
const lookLimit = time.Minute

// early limits a step before the mirror run: to lookLimit, and with a deadline
// to a third of the time that is left.
func (r *session) early(ctx context.Context) (context.Context, context.CancelFunc) {
	d := lookLimit
	if !r.opts.Deadline.IsZero() {
		d = min(d, time.Until(r.opts.Deadline)/3)
	}
	return context.WithTimeout(ctx, d)
}

// transfer plans from the first look and does what the plan says. When there
// is nothing to do, that look was the only connection.
func (r *session) transfer(ctx context.Context, v *seen) error {
	r.leftOut(v.LeftOut)
	here, err := r.listShared()
	if err != nil {
		return err
	}
	program, _, err := r.localProgram()
	if err != nil {
		return err
	}
	if r.st.Token != "" && !v.Known {
		// The server was restored or made again: a mirror that is missing there
		// was not removed by somebody.
		for h, k := range r.st.Hosts {
			if !v.Hosts[h].Exists && !v.HostsShut {
				k.ID, k.Gen = "", 0
			}
		}
	}
	hosts, err := r.planHosts(v.Hosts)
	if err != nil {
		return err
	}
	// What cannot be read on the server says nothing about what is there.
	var errs []error
	if v.HostsShut {
		hosts = nil
		err := &Error{Kind: KindServer, Target: r.srv.target, Do: readThere, Part: !r.joining,
			Detail: fmt.Sprintf("the folder hosts on server %s cannot be read, so no host was synced", r.srv.target.Host)}
		if r.joining { // the names in use are not known
			err.Do = "make it readable for the login on the server, then " + againTheRun
		}
		errs = append(errs, err)
	}
	hosts = slices.DeleteFunc(hosts, func(p HostPlan) bool {
		shut := v.Hosts[p.Host].Shut
		if shut {
			errs = append(errs, r.unreadable(p.Host))
		}
		return shut
	})
	work := false
	for _, p := range hosts {
		work = work || p.Act == HostPush || p.Act == HostFetch
	}
	shared := true
	var plan SharedPlan
	client, _, _ := strings.Cut(r.srv.owner, " ")
	holder, _, _ := strings.Cut(v.Holder, " ")
	// A lock or files that a broken sync of ours left are cleaned up under the
	// lock: that spares the other computers a wait of 10 minutes.
	if holder != client && !v.Left && v.Unsure == "" && v.Known && r.intact(here, v) {
		plan = r.planShared(v, here, nil)
		shared = len(plan.Changes) > 0 || r.learns(plan) || PlanProgram(program, v.Versions) != ProgramNone
	}
	if !work && !shared {
		r.record(plan, here, v)
		for _, p := range hosts {
			r.settle(p, v.Hosts[p.Host])
		}
		return r.complete(ctx, v, errs)
	}
	if err := r.lockShare(); err != nil {
		if errors.Is(err, core.ErrLocked) {
			r.res.Busy = true
			return nil
		}
		return err
	}
	// Another host with the same folder may have synced meanwhile.
	if fresh, err := loadState(r.env); err != nil {
		return err
	} else if fresh.saved != nil && !bytes.Equal(fresh.saved, r.st.saved) {
		r.st = fresh
	} else if !shared {
		r.record(plan, here, v)
	}
	if shared {
		err := r.syncShared(ctx)
		if errs = append(errs, err); r.gone(ctx, err) {
			return joinErrors(errs...)
		}
	}
	// The own mirror first: it may be the only copy.
	sort.SliceStable(hosts, func(i, j int) bool { return hosts[i].Host == r.env.Host && hosts[j].Host != r.env.Host })
	for _, p := range hosts {
		err := r.syncHost(ctx, p, v.Hosts[p.Host])
		if errs = append(errs, err); r.gone(ctx, err) {
			return joinErrors(errs...)
		}
	}
	return r.complete(ctx, v, errs)
}

// complete ends a transfer that got to its last step. errs are the parts that
// did not work.
func (r *session) complete(ctx context.Context, v *seen, errs []error) error {
	if r.opts.CompareProgram && r.res.Program == "" {
		var err error
		r.res.SameBuild, r.res.OtherBuild, err = r.sameBuild(ctx, v)
		errs = append(errs, err)
	}
	errs = append(errs, r.markTaken(v))
	if joinErrors(errs...) == nil && r.res.Held == "" && len(r.res.Late) == 0 {
		r.st.setUnfinished(false)
	}
	r.done = true
	return joinErrors(append(errs, r.saveState())...)
}

func (r *session) unreadable(host string) error {
	return r.partial(readThere, "the folder hosts/%s on server %s, or a file in it, cannot be read, so the host %s was not synced", host, r.srv.target.Host, host)
}

// lockShare takes the ShareLock of the sync for the rest of the session.
func (r *session) lockShare() error {
	if r.locked {
		return nil
	}
	unlock, err := core.ShareLock(r.env, remoteLock)
	if err != nil {
		return err
	}
	r.locked = true
	// Our own folders are never links; one that is would lead files out of the
	// exchange.
	for _, d := range []string{stageDir, tmpDir, trashDir} {
		if st, err := os.Lstat(r.path(d)); err == nil && isLink(st.Mode()) {
			_ = os.Remove(r.path(d))
		}
	}
	stop := make(chan struct{})
	go func() {
		t := time.NewTicker(lockCheck)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				// ShareLock renews its own file. A computer that slept for a
				// while may have lost it to another one.
				core.RefreshLock(r.env.StateDir, remoteLock)
				if err := r.ours(); err != nil {
					r.cancel(err)
				}
			}
		}
	}()
	r.unlock = func() {
		close(stop)
		unlock()
	}
	return nil
}

// lockCheck is how often a running sync looks after its locks.
const lockCheck = 30 * time.Second

func (r *session) unlockShare() {
	if r.unlock != nil {
		r.unlock()
		r.unlock = nil
	}
}

// ours checks before every change here that the exchange is still there and
// that this process still holds the lock on it.
func (r *session) ours() error {
	if !core.IsShareRoot(r.env.ShareRoot) {
		return &core.ShareError{Reason: r.env.ShareRoot + " went away during the sync"}
	}
	if !r.locked {
		return nil
	}
	data, err := core.ReadFileShared(r.path(core.LocksDir + "/" + remoteLock))
	if err != nil {
		return fmt.Errorf("the lock of this sync is gone: %w", err)
	}
	if !strings.HasPrefix(string(data), fmt.Sprintf("%s\n%d\n", r.env.Host, os.Getpid())) {
		return errors.New("another host took over the sync of this exchange")
	}
	return nil
}

// keepAlive shows the server a sign of life for a lock until stop is called.
// When the lock is not ours any more, or the server stopped answering, it ends
// the sync.
func (r *session) keepAlive(ctx context.Context, lock string) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(lockBeat)
		defer t.Stop()
		failed := 0
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				one, cancel := context.WithTimeout(ctx, lockBeat)
				err := r.srv.beat(one, lock)
				cancel()
				if err == nil || ctx.Err() != nil {
					failed = 0
					continue
				}
				// A lock without a sign of life is taken over after 10
				// minutes; this sync must have ended by then.
				failed++
				if e := AsError(err); (e != nil && e.Kind == KindServer) || failed >= maxBeats {
					if e == nil {
						err = &Error{Kind: KindUnreachable, Target: r.srv.target, Detail: "it stopped answering during the sync"}
					}
					r.cancel(err)
				}
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

// release gives a lock on the server back and removes the staging folder,
// without tidy only when nothing waits in it. It also runs after the sync was
// stopped, so it has its own time limit; a lock that stays is taken over by
// the next sync of this host, or by any other after 10 minutes.
func (r *session) release(lock string, tidy bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_ = r.srv.release(ctx, lock, tidy)
}

// finish cleans up and records the outcome. mirrorErr is what ended the mirror
// run, if anything did.
func (r *session) finish(mirrorErr error) {
	res := r.res
	if r.locked && r.ours() == nil {
		// After a break, rsync goes on with what is there; scp cannot.
		if res.Err == nil || r.method != core.MethodRsync {
			_ = os.RemoveAll(r.path(stageDir))
			_ = os.Remove(r.path(tmpDir))
		}
	}
	if r.staged && AsError(res.Err) == nil {
		r.release("", true)
	}
	res.Waiting = r.waiting()
	res.LeftOut = compact(res.LeftOut)
	if n := len(res.LeftOut); n > 0 {
		r.lasting("%d files are left out, because their names do not work on every system, for example %s", n, res.LeftOut[0])
	}
	res.Notes = compact(append(r.lasts, res.Notes...))

	old, _ := ReadStatus(r.env)
	now := r.env.Now()
	s := Status{Target: res.Target, Method: res.Method, LastTry: now, LastSuccess: old.LastSuccess,
		Waiting: res.Waiting, Late: len(compact(res.Late)), Conflicts: r.conflicts(), Notes: compact(r.lasts), Refused: r.refused, ClockOff: r.clock}
	if !r.done && s.Refused == "" {
		s.Refused = old.Refused // nobody looked
	}
	if s.Method == "" {
		s.Method = old.Method
	}
	switch {
	case res.Err != nil:
		s.LastError = oneLine(res.Err.Error())
		if e := AsError(res.Err); e != nil {
			s.Kind, s.Fix = e.Kind, Fixes(res.Err)
		}
	case res.Busy:
		s.LastError, s.Kind, s.Fix = old.LastError, old.Kind, old.Fix
	case res.Held != "":
		s.LastError, s.Kind = res.Held, KindBusy
	case !r.done:
		s.LastError = "the sync ended before the server's part"
		if mirrorErr != nil {
			s.LastError += ": " + oneLine(mirrorErr.Error())
		}
	default:
		s.LastSuccess = now
	}
	if err := writeStatus(r.env, s); err != nil {
		res.Notes = append(res.Notes, err.Error())
	}
}

// waiting counts the changes of this side that the server does not have.
func (r *session) waiting() int {
	here, err := r.listShared()
	if err != nil {
		return 0
	}
	n := 0
	links := SharedInput{OddHere: here.odd}
	for p, f := range here.files {
		if r.unsent[p] {
			continue
		}
		if b, ok := r.st.Files[p]; !ok || !f.still(untriple(b)) {
			n++
		}
	}
	for p := range r.st.Files {
		a := areaOf(p)
		if _, ok := here.files[p]; ok {
			continue
		}
		mine, _, _ := strings.Cut(r.st.Areas[a], " ")
		if _, link := links.link(p); link || (slices.Contains(markedAreas, a) && !slices.Contains(here.areas[a], mine)) {
			continue // not a deletion
		}
		n++
	}
	hosts, _ := r.localHosts()
	for _, h := range hosts {
		m, _, _ := r.localMirror(h)
		k := r.st.Hosts[h]
		switch {
		case !m.complete(), r.settled[h]:
		case k == nil:
			n++
		case k.Fetched && h != r.env.Host:
		case k.ID != m.ID || k.Gen < m.Gen:
			n++
		}
	}
	return n
}

// conflicts lists the copies in .conflicts/.
func (r *session) conflicts() []string {
	l := Listing{}
	if _, err := listLocal(r.env.ShareRoot, conflictDir, l); err != nil {
		return nil
	}
	return sortedKeys(l)
}

func (r *session) saveState() error { return r.st.save(r.env) }

// room refuses a transfer that does not fit.
func (r *session) room(need int64, here bool) error {
	const reserve = 16 << 20
	free, where := r.free, "server "+r.srv.target.Host
	if here {
		where = "the exchange on this computer"
		n, err := core.DiskFree(r.env.ShareRoot)
		if err != nil {
			return nil
		}
		free = int64(min(n, 1<<62))
	}
	if free < 0 || need == 0 || need+reserve <= free {
		return nil
	}
	return &Error{Kind: KindFull, Target: r.srv.target,
		Detail: fmt.Sprintf("%s has %s free, but the sync needs %s", where, core.HumanSize(free), core.HumanSize(need+reserve))}
}

// fault is a problem that ends this part of the sync.
func (r *session) fault(format string, args ...any) error {
	return &Error{Kind: KindServer, Target: r.srv.target, Detail: fmt.Sprintf(format, args...)}
}

// partial is a problem with some files or one host; do is what the user can do.
func (r *session) partial(do, format string, args ...any) error {
	return &Error{Kind: KindServer, Target: r.srv.target, Detail: fmt.Sprintf(format, args...), Do: do, Part: true}
}

func (r *session) progress(format string, args ...any) {
	if r.opts.Progress != nil {
		r.opts.Progress(fmt.Sprintf(format, args...))
	}
}

// note is for the report of this run, lasting also for the status.
func (r *session) note(format string, args ...any) {
	r.res.Notes = append(r.res.Notes, core.NoControls(fmt.Sprintf(format, args...)))
}

func (r *session) lasting(format string, args ...any) {
	r.lasts = append(r.lasts, core.NoControls(fmt.Sprintf(format, args...)))
}

// leftOut remembers names that are not transferred, some of them because of
// control characters in them.
func (r *session) leftOut(names []string) {
	for _, n := range names {
		r.res.LeftOut = append(r.res.LeftOut, core.NoControls(n))
	}
}

// compact sorts and removes doubles.
func compact(l []string) []string {
	l = slices.Clone(l)
	slices.Sort(l)
	return slices.Compact(l)
}

// Lines is the report of a sync for the user.
func (res Result) Lines() []string {
	var out []string
	add := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	host := res.Target
	if t, err := core.ParseTarget(res.Target); err == nil {
		host = t.Host
	}
	if res.Err != nil {
		line := res.Err.Error()
		if fix := Fixes(res.Err); fix != "" {
			line += "; " + fix
		}
		if res.Waiting > 0 {
			line += fmt.Sprintf("; %s here", plural(res.Waiting, "change waits", "changes wait"))
		}
		out = append(out, line)
	}
	if res.Busy {
		add("server %s: another sync is at work", host)
	}
	switch moved := res.Sent + res.Fetched + res.Removed; {
	case moved > 0:
		add("server %s: sent %s (%s), fetched %s (%s), removed %d, with %s", host,
			plural(res.Sent, "file", "files"), core.HumanSize(res.BytesSent),
			plural(res.Fetched, "file", "files"), core.HumanSize(res.BytesFetched), res.Removed, res.Method)
	case res.Busy, res.Held != "", res.Waiting > 0, len(res.Late) > 0:
	case res.Err == nil && res.Program == "" && res.Target != "":
		add("server %s: nothing to do", host)
	}
	if res.Program != "" {
		add("server %s: %s", host, res.Program)
	}
	for _, c := range res.Conflicts {
		add("changed on both sides: %s; the later version is in use, the other one is kept in %s", ConflictOf(c), c)
	}
	if res.Held != "" {
		add("server %s: %s", host, res.Held)
	}
	if late := compact(res.Late); len(late) > 0 {
		names := late[0]
		if len(late) > 1 {
			names += fmt.Sprintf(" and %d more", len(late)-1)
		}
		add("%s during the sync; the next one looks again: %s", plural(len(late), "file changed", "files changed"), names)
	}
	if res.Err == nil && res.Waiting > 0 {
		add("server %s: %s here for the next sync", host, plural(res.Waiting, "change waits", "changes wait"))
	}
	return append(out, res.Notes...)
}

// ConflictOf is the path a conflict copy was made from.
func ConflictOf(c string) string {
	p := strings.TrimPrefix(c, conflictDir+"/")
	if ext := path.Ext(p); len(ext) == len(conflictLayout)+1 {
		p = strings.TrimSuffix(p, ext)
		p = strings.TrimSuffix(p, path.Ext(p))
	}
	return p
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
