// Package remote syncs the exchange with a folder on a server that is reached
// over SSH (DESIGN §12). Every host works on its own copy; this package brings
// the copy and the server together, with rsync, or with scp where rsync is
// missing.
//
//	Probe       one look at the server: its hosts, version, free space
//	Create      makes a folder on the server an exchange
//	Fetch       the first sync of a host that joins, in the foreground
//	Sync        one whole "cx sync": own copy back if lost, mirror run, transfer
//	ReadStatus  the outcome of the last sync, without the network
//
// plan.go decides and is pure; server.go and transfer.go do.
package remote

import (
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
	// TakeOver sends the own mirror over that of another install (cx
	// install --host given by the user).
	TakeOver bool
	// Runner starts ssh, scp and rsync; nil means the real ones.
	Runner Runner
}

// Info is what Probe found on the server.
type Info struct {
	Target string
	// Method is what a sync would use: "rsync" or "scp".
	Method string
	// Version is the cx version on the server's exchange, "" for none.
	Version string
	Hosts   []core.HostInfo // sorted by name
	Free    int64           // bytes, -1 when unknown
	// ClockOff is the server's clock minus this host's.
	ClockOff time.Duration
}

// Result is what a sync did.
type Result struct {
	Target string
	Method string
	// Reached is true when the server answered.
	Reached bool
	// Busy is true when another sync is at work; the server part was left
	// to it.
	Busy bool
	// Err is what went wrong with the server, nil when the server part
	// worked. It is no reason for a failed "cx sync".
	Err error

	Sent, Fetched, Removed  int
	BytesSent, BytesFetched int64
	// Late counts files that changed during the sync; the next one looks
	// at them again.
	Late    int
	Hosts   []string // "sent fedora", "fetched windows"
	Program string   // "sent cx 1.4.0" or "fetched cx 1.4.0"
	// Version is the cx version on the server after the sync, "" when it has
	// none or did not answer.
	Version   string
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
	problems []error  // shared files that could not be written here

	locked  bool            // the ShareLock "remote" is ours
	unlock  func()          // gives it back
	stopped func() bool     // the user or the system ended this run
	settled map[string]bool // hosts that are not to be sent
	cancel  context.CancelCauseFunc
	clock   int64 // the server's clock minus ours, in seconds
}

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
		return "", &Error{Kind: KindMethod, Target: srv.target, Detail: why + `; set the method to "auto" or "scp"`}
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
	v, err := srv.look(ctx, "", false, 0, false)
	if err != nil {
		return Info{Target: srv.target.String()}, err
	}
	info := Info{Target: srv.target.String(), Version: v.Versions.Bin, Free: v.Free, ClockOff: clockOff(v)}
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
// its error.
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
	return res, err
}

// Sync is one whole "cx sync" of a host with a server. The error is one of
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

	unlock, err := lockHere(ctx, env, opts.Wait)
	if errors.Is(err, core.ErrLocked) {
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
	r := &session{env: env, opts: opts, srv: srv, st: st, res: &res, joining: joining, cancel: cancel, free: -1, settled: map[string]bool{}}
	defer r.unlockShare()

	r.stopped = func() bool { return errors.Is(sig.Err(), context.Canceled) }
	mirrorErr := r.run(ctx, runMirror)
	switch {
	case r.stopped():
		mirrorErr, res.Err = mirror.ErrInterrupted, mirror.ErrInterrupted
	case errors.Is(res.Err, context.DeadlineExceeded):
		res.Err = &Error{Kind: KindServer, Target: srv.target, Detail: "there was not enough time to finish the sync with server " + srv.target.Host + "; the next sync goes on"}
	}
	r.finish()
	return res, mirrorErr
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
	v, err := r.srv.look(early, r.st.Token, false, 0, false)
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
		return runMirror()
	}

	// The copy of this host is gone here, or older than the server's: bring
	// it back before the mirror run starts a new one.
	own := r.env.Host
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
			res.Err = r.fetchHost(fetch, own, true)
			stop()
		}
	}
	if r.stopped() {
		return nil
	}
	mirrorErr := runMirror()
	if errors.Is(mirrorErr, mirror.ErrBusy) {
		// That run does the server part as well.
		res.Busy = true
		return mirrorErr
	}
	if ctx.Err() != nil || res.Err != nil || res.Busy || errors.Is(mirrorErr, mirror.ErrInterrupted) ||
		errors.Is(mirrorErr, core.ErrShareUnavailable) {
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
	if err := r.transfer(ctx, v); err != nil {
		if ctx.Err() != nil {
			err = context.Cause(ctx)
		}
		res.Err = err
	}
	return mirrorErr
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
	here, missing, err := r.listShared()
	if err != nil {
		return err
	}
	program, _, err := r.localProgram()
	if err != nil {
		return err
	}
	hosts, err := r.planHosts(v.Hosts)
	if err != nil {
		return err
	}
	work := false
	for _, p := range hosts {
		work = work || p.Act == HostPush || p.Act == HostFetch
	}
	shared := true
	client, _, _ := strings.Cut(r.srv.owner, " ")
	holder, _, _ := strings.Cut(v.Holder, " ")
	// A lock or files that a broken sync of ours left are cleaned up under the
	// lock: that spares the other computers a wait of 10 minutes.
	if holder != client && !v.Left && v.Unsure == "" && v.Known {
		plan := r.planShared(v, here, missing, nil)
		if len(plan.Changes)+len(plan.Clash) == 0 && PlanProgram(program, v.Versions) == ProgramNone {
			shared = false
			r.st.setBase(plan.Base)
			r.st.Token = v.Token
		}
	}
	if !work && !shared {
		for _, p := range hosts {
			_ = r.syncHost(ctx, p, v.Hosts[p.Host]) // only notes
		}
		return r.saveState()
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
	} else if fresh.saved != nil {
		r.st = fresh
	}
	var errs []error
	// One part that cannot be synced does not stop the others; a server that
	// is gone does.
	gone := func(err error) bool {
		if err == nil {
			return false
		}
		errs = append(errs, err)
		e := AsError(err)
		return ctx.Err() != nil || (e != nil && e.Kind != KindServer && e.Kind != KindFull)
	}
	if shared && gone(r.syncShared(ctx)) {
		return errors.Join(errs...)
	}
	// The own mirror first: it may be the only copy.
	sort.SliceStable(hosts, func(i, j int) bool { return hosts[i].Host == r.env.Host && hosts[j].Host != r.env.Host })
	for _, p := range hosts {
		if gone(r.syncHost(ctx, p, v.Hosts[p.Host])) {
			break
		}
	}
	return errors.Join(append(errs, r.saveState())...)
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
// When the lock is not ours any more, it ends the sync.
func (r *session) keepAlive(ctx context.Context, lock string) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(lockBeat)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				err := r.srv.beat(ctx, lock)
				if e := AsError(err); e != nil && ctx.Err() == nil && e.Kind == KindServer {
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

// finish cleans up and records the outcome.
func (r *session) finish() {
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
		Waiting: res.Waiting, Conflicts: r.conflicts(), Notes: compact(r.lasts), ClockOff: r.clock}
	if s.Method == "" {
		s.Method = old.Method
	}
	switch {
	case res.Err != nil:
		s.LastError = oneLine(res.Err.Error())
		if e := AsError(res.Err); e != nil {
			s.Kind, s.Fix = e.Kind, e.Fix()
		}
	case res.Busy:
		s.LastError, s.Kind, s.Fix = old.LastError, old.Kind, old.Fix
	default:
		s.LastSuccess = now
	}
	if err := writeStatus(r.env, s); err != nil {
		res.Notes = append(res.Notes, err.Error())
	}
}

// waiting counts the changes of this side that the server does not have.
func (r *session) waiting() int {
	here, missing, err := r.listShared()
	if err != nil {
		return 0
	}
	n := 0
	for p, f := range here {
		if b, ok := r.st.Files[p]; !ok || !same(f, File{Size: b[0], Mtime: b[1]}) {
			n++
		}
	}
	for p := range r.st.Files {
		if _, ok := here[p]; !ok && !missing[areaOf(p)] {
			n++
		}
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
	if _, _, err := listLocal(r.env.ShareRoot, conflictDir, l); err != nil {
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
		where = "the exchange on this side"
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

func (r *session) progress(format string, args ...any) {
	if r.opts.Progress != nil {
		r.opts.Progress(fmt.Sprintf(format, args...))
	}
}

// note is for the report of this run, lasting also for the status.
func (r *session) note(format string, args ...any) {
	r.res.Notes = append(r.res.Notes, fmt.Sprintf(format, args...))
}

func (r *session) lasting(format string, args ...any) {
	r.lasts = append(r.lasts, fmt.Sprintf(format, args...))
}

func (r *session) leftOut(names []string) { r.res.LeftOut = append(r.res.LeftOut, names...) }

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
		if e := AsError(res.Err); e != nil && e.Fix() != "" {
			line += "; " + e.Fix()
		}
		if res.Waiting > 0 {
			line += fmt.Sprintf("; %s here", plural(res.Waiting, "change waits", "changes wait"))
		}
		out = append(out, line)
	}
	switch moved := res.Sent + res.Fetched + res.Removed; {
	case moved > 0:
		add("server %s: sent %s (%s), fetched %s (%s), removed %d, with %s", host,
			plural(res.Sent, "file", "files"), core.HumanSize(res.BytesSent),
			plural(res.Fetched, "file", "files"), core.HumanSize(res.BytesFetched), res.Removed, res.Method)
	case res.Busy:
		add("server %s: another sync is at work", host)
	case res.Err == nil && res.Program == "" && res.Target != "":
		add("server %s: nothing to do", host)
	}
	if res.Program != "" {
		add("server %s: %s", host, res.Program)
	}
	for _, c := range res.Conflicts {
		add("changed on both sides: %s; the other version is %s", ConflictOf(c), c)
	}
	if res.Late > 0 {
		add("%s during the sync; the next one looks again", plural(res.Late, "file changed", "files changed"))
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
