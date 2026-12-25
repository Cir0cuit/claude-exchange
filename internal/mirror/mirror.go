// Package mirror copies this host's Claude data one way onto the share
// (DESIGN §3): the Claude dir, a filtered .claude.json, project instruction
// files, session scratch folders and claude-exchange's own state, under hosts/<host>/.
package mirror

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// ErrBusy is returned by Run when another sync holds the lock. Callers treat
// it as success: the other run does the work.
var ErrBusy = errors.New("another sync is already running")

// ErrInterrupted is returned by Run when it was stopped by a signal (Ctrl-C,
// logout, shutdown). It stops between files, so nothing is left half done.
var ErrInterrupted = errors.New("the sync was interrupted; the next sync continues where it stopped")

// Options controls one mirror run.
type Options struct {
	// Verify compares against the share itself instead of trusting the
	// manifest, and rebuilds the manifest.
	Verify bool
	// DryRun reports what would change without writing anything, neither on
	// the share nor in the state dir.
	DryRun bool
	// TakeOver mirrors into hosts/<host>/ even when its host.json describes
	// another install (claude-exchange install --host NAME given explicitly).
	TakeOver bool
	// Background is true for a run of the timer or a session hook.
	Background bool
}

// Report counts what a run did. Details lists errors, deletions and copies,
// cut after maxDetails lines.
type Report struct {
	Copied, Appended, Deleted, Unchanged, Skipped, Errors int
	Bytes                                                 int64
	Duration                                              time.Duration
	Details                                               []string
	// Failed are the files and folders behind Errors, each once.
	Failed []FailedPath
	// LeftOut is what the scratch archive does not hold.
	LeftOut LeftOut
}

const (
	lockName        = "sync"
	maxDetails      = 200
	scratchMaxSize  = 2 << 20
	saveEvery       = 2000
	syncRefresh     = 6 * time.Hour
	tailCompare     = 4096
	verifyTolerance = 2 * time.Second
	mirrorIDFile    = core.MirrorIDFile
	maxEarlier      = 20
	maxWritten      = 2000
	// verifyEvery is how often a run compares against the share itself even
	// when the manifest is trusted, to repair a share damaged behind claude-exchange's
	// back (chkdsk after an unclean shutdown).
	verifyEvery = 24 * time.Hour
	// renewWait is how long Renew waits for a mirror run to end.
	renewWait = 10 * time.Second
	// lockRefresh is how often a long run renews its lock file's mtime.
	lockRefresh = 30 * time.Second
	// tempMinAge protects a temp file that is still being written.
	tempMinAge = time.Minute
	// lastRunFile in the state dir is touched at the end of every run.
	lastRunFile = "last-sync"
)

// tempName matches the temp files of core.AtomicWrite / CopyFile.
var tempName = regexp.MustCompile(`^\..+\.[0-9]+\.tmp$`)

// copyFile is a variable so tests can fill the exchange up.
var copyFile = core.CopyFile

// noDelete are destination prefixes whose files stay on the share even after
// their source is gone (transcripts, file history, scratch archive).
var noDelete = []string{"claude/projects/", "claude/file-history/", "claude/history.jsonl", "scratch/"}

type run struct {
	env       *core.Env
	shared    core.SharedSettings // exchange.json
	opts      Options
	hostDir   string
	shareRoot string
	rep       *Report
	omitted   int

	// trust allows the manifest fast path (mirror id and generation match,
	// no Verify, verified less than a day ago).
	trust bool
	id    string // the mirror id this run ends with
	// fresh is true when the folder had no mirror id: files in it are from
	// before the first run.
	fresh bool
	// foreign is the id of a mirror that this install cannot prove to be its
	// own and takes over; id is a new one then.
	foreign string
	// copied is true when the foreign mirror has the present id of this install:
	// another computer uses it too.
	copied bool
	theirs *core.HostInfo // host.json at the start of the run, nil without one
	// behind is true when the share went back in time: it has an earlier
	// generation than the manifest.
	behind bool
	gen    int64 // generation on the share at the start of the run
	// ownDir is true when hosts/<host>/host.json describes this install or the
	// manifest proves the folder to be its own, so files there that
	// claude-exchange does not mirror may be cleaned up.
	ownDir  bool
	changed bool             // something on the share was written or deleted
	old     map[string]entry // previous manifest, empty when not trusted as ours
	files   map[string]entry // manifest being built
	// claimed holds every destination key handled this run, so two sources
	// (two scratch dirs) never write the same file.
	claimed map[string]bool
	// keep lists destination prefixes whose source could not be read; their
	// old manifest entries are carried over instead of being deleted.
	keep []string

	loaded       manifest // the manifest as read at the start
	writes       int      // files written since the last manifest save
	savedPartial bool     // the manifest file was rewritten during the run
	shareChecked bool     // ShareWritable already consulted after a write error
	abort        error

	ctx         context.Context // cancelled by SIGINT / SIGTERM
	lastTouch   time.Time       // last lock refresh
	jsonInfo    fs.FileInfo     // the configured .claude.json, never copied raw
	started     time.Time
	lockedByRun bool

	units map[string][]candidate // scratch files found, by session
	// refused holds the scratch keys (files and folders) that the rules
	// leave out; their old manifest entries are dropped.
	refused   map[string]bool
	left      LeftOut
	room      int64 // bytes scratch may still use on the share
	roomKnown bool
	full      bool // the exchange ran full during this run

	failing map[string]bool // the paths in rep.Failed
}

// Run mirrors this host's Claude data to hosts/<host>/ on the share.
func Run(env *core.Env, opts Options) (rep Report, err error) {
	start := time.Now()
	if err := env.RequireShare(); err != nil {
		return rep, err
	}
	if opts.DryRun {
		if core.LockHeld(env.StateDir, lockName) {
			return rep, ErrBusy
		}
	} else {
		unlock, lockErr := core.Lock(env.StateDir, lockName)
		if errors.Is(lockErr, core.ErrLocked) {
			return rep, ErrBusy
		}
		if lockErr != nil {
			return rep, lockErr
		}
		defer unlock()
		defer func() { recordOutcome(env, rep, opts.Background, err) }()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	r := &run{
		env:         env,
		shared:      env.Shared(),
		opts:        opts,
		hostDir:     env.HostDir(env.Host),
		shareRoot:   env.ShareRoot,
		rep:         &rep,
		files:       map[string]entry{},
		claimed:     map[string]bool{},
		ctx:         ctx,
		lastTouch:   start,
		started:     start,
		lockedByRun: !opts.DryRun,
	}
	if info, err := os.Stat(env.ClaudeJSON); err == nil {
		r.jsonInfo = info
	}
	if err := r.loadManifest(); err != nil {
		return rep, err
	}
	if err := r.checkOwner(); err != nil {
		return rep, err
	}
	if !opts.DryRun {
		if err := core.MkdirShare(r.hostDir); err != nil {
			return rep, &core.ShareError{Reason: fmt.Sprintf("cannot create %s (%v); it may be mounted read-only", r.hostDir, err)}
		}
		if err := r.takeOver(); err != nil {
			return rep, err
		}
	}

	if r.shared.Problem != "" {
		r.detail("%s %s", env.SharePath(core.SharedFile), r.shared.Problem)
	}
	// First, so that a full exchange gets the space back before anything
	// is copied.
	r.dropSkipped()
	r.mirrorClaudeDir()
	r.mirrorProjects(r.mirrorClaudeJSON())
	r.mirrorScratch()
	r.mirrorState()

	if r.abort != nil {
		r.savePartial()
		rep.Duration = time.Since(start)
		return rep, r.abort
	}
	r.deleteVanished()
	r.sweep()
	if err := r.finish(); err != nil {
		rep.Duration = time.Since(start)
		return rep, err
	}
	if r.omitted > 0 {
		rep.Details = append(rep.Details, fmt.Sprintf("… and %d more", r.omitted))
	}
	rep.Duration = time.Since(start)
	return rep, nil
}

// LastRun returns when a sync last finished on this host (zero if never).
func LastRun(stateDir string) time.Time {
	st, err := os.Stat(filepath.Join(stateDir, lastRunFile))
	if err != nil {
		return time.Time{}
	}
	return st.ModTime()
}

// checkOwner refuses to write into a host folder whose host.json describes
// another install, unless the manifest proves the folder is ours (see also
// checkMoved) or the caller takes the name over. A wrong host name in config.json or CLAUDE_EXCHANGE_HOST
// would otherwise overwrite another host's mirror. A folder that looks like
// ours but has a mirror id that this install never used was taken over by
// another computer of the same kind.
func (r *run) checkOwner() error {
	if r.theirs == nil {
		return nil // no host.json yet: nobody else claims the folder
	}
	theirs := *r.theirs
	same, reason := core.SameInstall(theirs, r.env.LocalHostInfo())
	proven := r.foreign == "" && !r.fresh
	if proven && !same && !r.opts.TakeOver {
		if err := r.checkMoved(theirs); err != nil {
			return err
		}
	}
	r.ownDir = same || proven
	if proven || r.opts.TakeOver || (same && (r.fresh || r.loaded.MirrorID == "")) {
		return nil
	}
	if r.copied {
		return errors.New(core.CopiedMirror("the exchange folder "+r.hostDir, r.env.Host))
	}
	if same {
		reason = "it was set up again or taken over since this host last synced"
	}
	return fmt.Errorf("the exchange folder %s belongs to another install, %s (%s), so this host must not mirror into it; "+
		"give this host its own name with claude-exchange install --host NAME, or take the name over with claude-exchange install --host %s",
		r.hostDir, theirs.Describe(), reason, r.env.Host)
}

// checkMoved tells an install that moved from a second one that uses the state
// of the first: a home folder copied with its state, or another Claude folder
// that only CLAUDE_CONFIG_DIR names. theirs is the host.json of the mirror, which
// the manifest proves to be that of this state.
func (r *run) checkMoved(theirs core.HostInfo) error {
	id, _ := core.ReadMirrorID(r.hostDir)
	switch {
	case r.env.InUseIn(theirs.Home, id):
		return fmt.Errorf("the exchange folder %s belongs to the home folder %s, which is still set up, and the one here, %s, uses a copy of its settings, so it must not mirror into the same folder; "+
			"give this one its own name with claude-exchange install --host NAME, or, when the other one is not used any more, take the name over with claude-exchange install --host %s",
			r.hostDir, theirs.Home, r.env.Home, r.env.Host)
	case r.env.ClaudeFromVar && r.env.Config.ClaudeDir == "" && !core.SameFolder(r.env.OS, theirs.ClaudeDir, r.env.ClaudeDir) && core.Exists(theirs.ClaudeDir):
		return fmt.Errorf("this host mirrors the Claude folder %s, and CLAUDE_CONFIG_DIR names %s, so nothing was mirrored; "+
			"to mirror that one from now on, run claude-exchange install; to go on with the other one, run the command without the variable",
			theirs.ClaudeDir, r.env.ClaudeDir)
	}
	return nil
}

// loadManifest decides between the manifest fast path and verify mode.
func (r *run) loadManifest() error {
	m, err := readManifest(r.manifestPath())
	if err != nil {
		r.detail("the manifest was unreadable and is rebuilt: %v", err)
	}
	r.loaded = m
	shareID, gen := core.ReadMirrorID(r.hostDir)
	r.gen = gen
	info, err := core.ReadHostInfo(filepath.Join(r.hostDir, "host.json"))
	if err == nil {
		r.theirs = &info
	}
	switch {
	case m.own().Has(shareID) && !m.own().Wrote(shareID, gen, info):
		// Another computer has the same state dir, so the id proves nothing.
		r.foreign, r.copied = shareID, shareID == m.MirrorID
	case shareID != "" && shareID == m.MirrorID:
		// Our own mirror: the manifest tells which files we wrote. A
		// generation that differs means the share went back in time
		// (restored image, repaired file system): compare against it.
		r.id, r.old = shareID, m.Files
		r.behind = gen < m.Generation
		r.trust = !r.opts.Verify && gen == m.Generation && !verifyDue(m.LastVerify)
		return nil
	case slices.Contains(m.Earlier, shareID):
		// Ours too, but the manifest belongs to another one by now: compare
		// against the share, and delete nothing this run because we cannot
		// tell which files there are ours.
		r.id, r.old = shareID, map[string]entry{}
		return nil
	case shareID != "":
		// Not provably ours. If checkOwner lets this run have it, the mirror
		// gets a new id: whoever else writes it is refused from then on.
		r.foreign = shareID
	default:
		r.fresh = true
	}
	r.old = map[string]entry{}
	r.id, err = newMirrorID()
	return err
}

// takeOver writes the new id of a foreign mirror before anything else is
// written. The manifest comes first, so that this install knows both ids
// whatever happens next.
func (r *run) takeOver() error {
	if r.foreign == "" {
		return nil
	}
	m := manifest{MirrorID: r.id, Earlier: r.earlier(), Generation: r.gen, Partial: true, Written: r.loaded.Written, Files: map[string]entry{}}
	if len(m.Written) > 0 && r.theirs != nil {
		// A run that is stopped now goes on with the mirror next time.
		m.Written = r.loaded.written(r.theirs.LastSync)
	}
	if err := writeManifest(r.manifestPath(), m); err != nil {
		return err
	}
	r.savedPartial = true
	return r.writeMirrorID(r.gen)
}

// Renew gives the mirror of this host a new id. A sync that takes the name over
// on a server calls it after the mirror run: whoever wrote the server's mirror
// may have taken over the present id before, and would go on with it. theirs is
// the id on the server and lastSync the time in its host.json; both count as
// taken over, so that a sync that is stopped goes on next time.
func Renew(env *core.Env, theirs string, lastSync time.Time) error {
	deadline := time.Now().Add(renewWait)
	unlock, err := core.Lock(env.StateDir, lockName)
	for errors.Is(err, core.ErrLocked) && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
		unlock, err = core.Lock(env.StateDir, lockName)
	}
	if err != nil {
		return fmt.Errorf("cannot take the name %s over on the server: %w", env.Host, err)
	}
	defer unlock()
	path, dir := filepath.Join(env.StateDir, core.ManifestFile), env.HostDir(env.Host)
	m, err := readManifest(path)
	if err != nil {
		return err
	}
	present, gen := core.ReadMirrorID(dir)
	if present == "" || present != m.MirrorID {
		return fmt.Errorf("cannot take the name %s over on the server: %s is not the mirror of this host", env.Host, dir)
	}
	if m.MirrorID, err = newMirrorID(); err != nil {
		return err
	}
	m.Earlier = earlierIDs(m.MirrorID, append([]string{theirs, present}, m.Earlier...))
	m.Written = m.written(lastSync)
	if err := writeManifest(path, m); err != nil {
		return err
	}
	return writeMirrorID(dir, m.MirrorID, gen)
}

// earlier are the ids for the manifest besides the present one.
func (r *run) earlier() []string {
	return earlierIDs(r.id, append([]string{r.foreign, r.loaded.MirrorID}, r.loaded.Earlier...))
}

func earlierIDs(present string, ids []string) []string {
	var out []string
	for _, id := range ids {
		if id != "" && id != present && !slices.Contains(out, id) && len(out) < maxEarlier {
			out = append(out, id)
		}
	}
	return out
}

func (r *run) writeMirrorID(gen int64) error { return writeMirrorID(r.hostDir, r.id, gen) }

func writeMirrorID(dir, id string, gen int64) error {
	err := core.AtomicWrite(filepath.Join(dir, mirrorIDFile), []byte(fmt.Sprintf("%s %d\n", id, gen)), 0o666)
	switch {
	case core.IsNoSpace(err):
		return fullError(err)
	case err != nil:
		return fmt.Errorf("cannot record the mirror id on the exchange: %w", err)
	}
	return nil
}

func fullError(err error) error {
	return fmt.Errorf("the exchange is full; free space on it and sync again: %w", err)
}

func verifyDue(last string) bool {
	t, err := time.Parse(time.RFC3339, last)
	return err != nil || time.Since(t) > verifyEvery
}

func (r *run) manifestPath() string {
	return filepath.Join(r.env.StateDir, core.ManifestFile)
}

func newMirrorID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("cannot create a mirror id: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// dest is the absolute share path of a destination key.
func (r *run) dest(key string) string {
	return filepath.Join(r.hostDir, filepath.FromSlash(key))
}

func (r *run) detail(format string, args ...any) {
	if len(r.rep.Details) >= maxDetails {
		r.omitted++
		return
	}
	r.rep.Details = append(r.rep.Details, fmt.Sprintf(format, args...))
}

// failed counts an error with one file or folder. A path counts once in a run.
func (r *run) failed(path string, folder bool, err error, format string, args ...any) {
	if r.failing[path] {
		return
	}
	if r.failing == nil {
		r.failing = map[string]bool{}
	}
	r.failing[path] = true
	r.rep.Errors++
	text := fmt.Sprintf(format, args...)
	r.detail("error: %s", text)
	r.rep.Failed = append(r.rep.Failed, FailedPath{Path: path, Error: oneLine(text), Folder: folder, Denied: errors.Is(err, fs.ErrPermission)})
}

// gone reports whether err says that a source does not exist. Any other error
// says nothing about it, and what was mirrored from it stays.
func gone(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

func (r *run) keepPrefix(key string) {
	r.keep = append(r.keep, key)
}

func (r *run) kept(key string) bool {
	for _, p := range r.keep {
		if key == p || strings.HasPrefix(key, p+"/") {
			return true
		}
	}
	return false
}

// mirrorFile brings one regular source file to its destination key.
// silent turns failures into skips (scratch: unreadable entries are skipped
// without a word).
func (r *run) mirrorFile(src, key string, info fs.FileInfo, silent bool) {
	if r.abort != nil {
		return
	}
	if r.ctx.Err() != nil {
		r.abort = ErrInterrupted
		return
	}
	if r.lockedByRun && time.Since(r.lastTouch) > lockRefresh {
		core.RefreshLock(r.env.StateDir, lockName)
		r.lastTouch = time.Now()
	}
	if r.claimed[key] {
		r.rep.Skipped++
		return
	}
	r.claimed[key] = true
	cur := entry{info.Size(), info.ModTime().UnixNano()}
	if r.trust {
		if old, ok := r.old[key]; ok && old == cur {
			r.files[key] = cur
			r.rep.Unchanged++
			return
		}
	}

	dst := r.dest(key)
	dstInfo, err := os.Stat(dst)
	haveDst := err == nil && dstInfo.Mode().IsRegular()
	if !haveDst {
		r.makeRoom(key)
	}
	if !r.trust && haveDst && dstInfo.Size() == cur[0] && within(dstInfo.ModTime(), info.ModTime(), verifyTolerance) {
		r.files[key] = cur
		r.rep.Unchanged++
		return
	}

	if haveDst && strings.HasSuffix(key, ".jsonl") && cur[0] > dstInfo.Size() && endsMatch(src, dst, dstInfo.Size()) {
		if r.opts.DryRun {
			r.files[key] = cur
			r.rep.Appended++
			r.rep.Bytes += cur[0] - dstInfo.Size()
			r.detail("would append to %s", key)
			return
		}
		n, err := core.AppendTail(src, dst, dstInfo.Size())
		if err == nil {
			r.files[key] = cur
			r.rep.Appended++
			r.rep.Bytes += n
			r.wrote()
			return
		}
		// A failed append may have left a partial tail: a full copy repairs it.
	}

	// The archive zones keep everything: a source that shrank (a file
	// rewritten smaller) must not replace the larger copy without a trace.
	if haveDst && inNoDelete(key) && dstInfo.Size() > cur[0] {
		r.keepOldCopy(key, dst, dstInfo)
	}
	if r.opts.DryRun {
		r.files[key] = cur
		r.rep.Copied++
		r.rep.Bytes += cur[0]
		r.detail("would copy %s", key)
		return
	}
	err = core.MkdirShare(filepath.Dir(dst))
	if err == nil {
		err = copyFile(src, dst)
	}
	if err != nil {
		r.fail(src, key, err, silent)
		return
	}
	core.SharePerm(dst)
	r.files[key] = cur
	r.rep.Copied++
	r.rep.Bytes += cur[0]
	r.wrote()
}

// keepOldCopy renames the mirrored copy of key aside as <name>.cx-<its
// mtime>, a name the mirror never deletes, before a smaller source replaces
// it.
func (r *run) keepOldCopy(key, dst string, info fs.FileInfo) {
	aside := dst + ".cx-" + info.ModTime().UTC().Format("20060102-150405")
	if r.opts.DryRun {
		r.detail("would keep the earlier, larger copy of %s as %s", key, filepath.Base(aside))
		return
	}
	if core.Exists(aside) {
		return // already kept once; the copy below replaces only the current one
	}
	if err := os.Rename(dst, aside); err != nil {
		r.detail("error: cannot keep the earlier copy of %s: %v", key, err)
		return
	}
	r.changed = true
	if strings.HasPrefix(key, "scratch/") {
		// It counts towards what the session has in the archive.
		r.files[key+strings.TrimPrefix(aside, dst)] = entry{info.Size(), info.ModTime().UnixNano()}
	}
	r.detail("kept the earlier, larger copy of %s as %s", key, filepath.Base(aside))
}

// makeRoom moves away what has another type than the copy of key needs: a
// folder at its place, or a file where one of its folders belongs. The source
// changed from one to the other. In the archive zones the old copy is kept
// under another name.
func (r *run) makeRoom(key string) {
	at := key
	if st, err := os.Lstat(r.dest(key)); err != nil || !st.IsDir() {
		for at = path.Dir(key); ; at = path.Dir(at) {
			if !strings.Contains(at, "/") {
				return
			}
			if st, err := os.Lstat(r.dest(at)); err == nil {
				if st.IsDir() {
					return
				}
				break
			}
		}
	}
	dst := r.dest(at)
	st, err := os.Lstat(dst)
	if err != nil {
		return
	}
	if r.opts.DryRun {
		r.detail("would replace the copy of %s, which was a folder and is a file now, or the other way round", at)
		return
	}
	if !inNoDelete(at) {
		// What this mirror wrote goes; anything else in a folder is kept.
		for old := range r.old {
			if old == at || strings.HasPrefix(old, at+"/") {
				_ = os.Remove(r.dest(old))
			}
		}
		core.RemoveEmptyTree(dst)
		if !core.Exists(dst) {
			r.changed = true
			return
		}
	}
	aside := dst + ".cx-" + st.ModTime().UTC().Format("20060102-150405")
	if err := os.Rename(dst, aside); err != nil {
		r.detail("error: cannot move %s out of the way: %v", at, err)
		return
	}
	r.changed = true
	r.detail("kept the earlier copy of %s as %s", at, filepath.Base(aside))
}

// fail records a failed file. Its old manifest entry is carried over so the
// mirrored copy is not deleted. A failure that is not about reading the
// source triggers one check whether the share is still writable; if it is
// not, the run stops.
func (r *run) fail(src, key string, err error, silent bool) {
	if old, ok := r.old[key]; ok {
		r.files[key] = old
	}
	var pe *fs.PathError
	sourceErr := errors.As(err, &pe) && pe.Path == src
	if silent && sourceErr {
		r.rep.Skipped++
		return
	}
	if core.IsNoSpace(err) {
		// Smaller files may still fit, so the run goes on; one line tells
		// what is wrong instead of one for every file.
		if r.full {
			r.rep.Errors++
			return
		}
		r.full = true
		r.failed(r.shareRoot, true, err, "the exchange is full, so not everything was copied: %v", err)
		return
	}
	at := src
	if !sourceErr {
		at = r.dest(key)
	}
	r.failed(at, false, err, "%v", err)
	if !sourceErr && !r.shareChecked {
		r.shareChecked = true
		if werr := r.env.ShareWritable(); werr != nil {
			r.abort = werr
		}
	}
}

// wrote counts a write and saves the manifest every saveEvery writes, so an
// interrupted first run does not start from zero.
func (r *run) wrote() {
	r.changed = true
	r.writes++
	if r.writes >= saveEvery {
		r.savePartial()
	}
}

// savePartial saves the old manifest overlaid with this run's entries.
func (r *run) savePartial() {
	if r.opts.DryRun || r.writes == 0 {
		return
	}
	merged := make(map[string]entry, len(r.old)+len(r.files))
	for k, v := range r.old {
		merged[k] = v
	}
	for k, v := range r.files {
		merged[k] = v
	}
	m := manifest{MirrorID: r.id, Earlier: r.earlier(), Generation: r.lastGeneration(), Partial: true, LastVerify: r.loaded.LastVerify, Written: r.loaded.Written, Files: merged}
	if err := writeManifest(r.manifestPath(), m); err != nil {
		r.detail("error: %v", err)
	}
	r.writes = 0
	r.savedPartial = true
	core.RefreshLock(r.env.StateDir, lockName)
	r.lastTouch = time.Now()
}

// deleteVanished removes mirrored files whose source is gone, outside the
// no-delete zones. Only keys from our own manifest are ever deleted.
func (r *run) deleteVanished() {
	folded := make(map[string]string, len(r.files))
	for key := range r.files {
		folded[strings.ToLower(key)] = key
	}
	for key, old := range r.old {
		if _, ok := r.files[key]; ok {
			continue
		}
		if r.kept(key) {
			r.files[key] = old
			continue
		}
		// dropSkipped alone decides about the copies of skipped paths.
		if inNoDelete(key) || r.skippedKey(key) {
			continue
		}
		dst := r.dest(key)
		if st, err := os.Lstat(dst); err != nil || st.IsDir() {
			continue // makeRoom removed it, and a folder has its name now
		}
		// A rename that changed only the letter case (Foo.md → foo.md): on
		// a case-insensitive share the old name is the file just written.
		if now, ok := folded[strings.ToLower(key)]; ok && sameFile(dst, r.dest(now)) {
			continue
		}
		// A broken exchange.json does not say which paths it skips, so this
		// may be a last copy. The next run with a correct file decides.
		if r.shared.Problem != "" && strings.HasPrefix(key, "claude/") && !excludedKey(key) {
			r.files[key] = old
			continue
		}
		if r.opts.DryRun {
			r.rep.Deleted++
			r.detail("would delete %s", key)
			continue
		}
		if err := os.Remove(dst); err != nil && !errors.Is(err, fs.ErrNotExist) {
			r.files[key] = old
			r.failed(dst, false, err, "cannot delete %s: %v", dst, err)
			continue
		}
		r.rep.Deleted++
		r.changed = true
		r.detail("deleted %s", key)
		r.removeEmptyParents(filepath.Dir(dst))
	}
}

// sweep runs when the share itself is compared (verify, first run, share
// changed behind claude-exchange's back). It removes temp files left by an interrupted
// copy and, on the first run into a folder or when the share went back in
// time, files that claude-exchange would not mirror: files the skip list excludes (account
// data, backups, credentials) and, when host.json proves the folder is this
// install's, files whose source is gone. Only this host's own folder is
// touched.
func (r *run) sweep() {
	if r.trust {
		return
	}
	_ = filepath.WalkDir(r.hostDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || r.ctx.Err() != nil {
			return nil
		}
		rel, err := filepath.Rel(r.hostDir, path)
		if err != nil {
			return nil
		}
		key := filepath.ToSlash(rel)
		switch {
		case tempName.MatchString(d.Name()):
			if info, err := d.Info(); err == nil && time.Since(info.ModTime()) > tempMinAge {
				r.remove(key, "a temp file left by an interrupted copy")
			}
		case r.fresh && r.leftover(key):
			r.remove(key, "it was in the folder before the first run")
		case r.behind && r.leftover(key):
			r.remove(key, "it is gone here, and came back with an older state of the exchange")
		}
		return nil
	})
}

// leftover reports whether a file found on the share at key is to be
// removed by sweep.
func (r *run) leftover(key string) bool {
	if !strings.HasPrefix(key, "claude/") && !strings.HasPrefix(key, "project-files/") {
		return false
	}
	if key == "project-files/index.json" || r.claimed[key] || r.kept(key) {
		return false
	}
	if excludedKey(key) {
		return true
	}
	if r.skippedKey(key) {
		return false // may be a last copy, see dropSkipped
	}
	// A broken exchange.json does not say which paths it skips.
	return r.ownDir && !inNoDelete(key) && r.shared.Problem == ""
}

func (r *run) remove(key, why string) {
	if r.opts.DryRun {
		r.rep.Deleted++
		r.detail("would remove %s: %s", key, why)
		return
	}
	dst := r.dest(key)
	if err := os.Remove(dst); err != nil && !errors.Is(err, fs.ErrNotExist) {
		r.failed(dst, false, err, "cannot delete %s: %v", dst, err)
		return
	}
	r.rep.Deleted++
	r.changed = true
	r.detail("removed %s: %s", key, why)
	r.removeEmptyParents(filepath.Dir(dst))
}

// removeEmptyParents removes directories left empty by a deletion, up to
// (not including) the top-level area such as hosts/<host>/claude.
func (r *run) removeEmptyParents(dir string) {
	for {
		rel, err := filepath.Rel(r.hostDir, dir)
		if err != nil || !strings.ContainsRune(filepath.ToSlash(rel), '/') {
			return
		}
		if os.Remove(dir) != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}

func inNoDelete(key string) bool {
	for _, p := range noDelete {
		if key == strings.TrimSuffix(p, "/") || strings.HasPrefix(key, p) {
			return true
		}
	}
	return false
}

// lastGeneration is the highest generation this mirror is known to have had.
func (r *run) lastGeneration() int64 {
	if r.loaded.MirrorID == r.id {
		return max(r.gen, r.loaded.Generation)
	}
	return r.gen
}

// finish writes the manifest, host.json and the mirror id (with a new
// generation when the share changed), each only when it changed. The
// generation also rises when an earlier run changed the share and did not get
// here, and when the share has another one than the manifest: a computer that
// has the present number may hold other files. The manifest comes first: a
// generation or a last_sync on the share that is not in it was written by
// another computer.
func (r *run) finish() error {
	if r.opts.DryRun {
		return nil
	}
	gen := r.lastGeneration()
	raised := r.changed || r.fresh || r.foreign != "" || r.loaded.Partial || r.gen != gen ||
		(r.loaded.MirrorID == r.id && r.gen != r.loaded.Generation)
	if raised {
		gen++
	}
	old, info := r.hostInfo(raised)
	written := r.loaded.written(info.LastSync)
	lastVerify := r.loaded.LastVerify
	if !r.trust {
		lastVerify = time.Now().UTC().Format(time.RFC3339)
	}
	if r.savedPartial || r.loaded.Partial || r.loaded.MirrorID != r.id || r.loaded.Generation != gen ||
		r.loaded.LastVerify != lastVerify || !slices.Equal(r.loaded.Written, written) || !maps.Equal(r.loaded.Files, r.files) {
		m := manifest{MirrorID: r.id, Earlier: r.earlier(), Generation: gen, LastVerify: lastVerify, Written: written, Files: r.files}
		if err := writeManifest(r.manifestPath(), m); err != nil {
			return err
		}
	}
	if err := r.writeHostInfo(old, info); err != nil {
		return err
	}
	if raised {
		if err := r.writeMirrorID(gen); err != nil {
			return err
		}
	}
	marker := filepath.Join(r.env.StateDir, lastRunFile)
	now := time.Now()
	if os.Chtimes(marker, now, now) != nil {
		_ = core.AtomicWrite(marker, nil, 0o644)
	}
	return nil
}

// hostInfo is host.json as it is and as it should be: with new last_change and
// last_sync when the mirror changed, with a new last_sync alone when only the
// generation rises or it is older than syncRefresh.
func (r *run) hostInfo(raised bool) (old, info core.HostInfo) {
	old, _ = core.ReadHostInfo(filepath.Join(r.hostDir, "host.json"))
	info = r.env.LocalHostInfo()
	info.LastSync, info.LastChange = old.LastSync, old.LastChange
	now := r.env.Now()
	changed := r.rep.Copied+r.rep.Appended+r.rep.Deleted > 0
	if changed {
		info.LastSync, info.LastChange = now, now
	} else if raised || info.LastSync.IsZero() || now.Sub(info.LastSync) > syncRefresh {
		info.LastSync = now
	}
	return old, info
}

func (r *run) writeHostInfo(old, info core.HostInfo) error {
	path := filepath.Join(r.hostDir, "host.json")
	a, _ := old.MarshalJSON()
	b, _ := info.MarshalJSON()
	if bytes.Equal(a, b) && core.Exists(path) {
		return nil
	}
	switch err := core.WriteHostInfo(path, info); {
	case core.IsNoSpace(err):
		return fullError(err)
	case err != nil:
		return fmt.Errorf("cannot update host.json on the exchange: %w", err)
	}
	return nil
}

func sameFile(a, b string) bool {
	sa, err1 := os.Stat(a)
	sb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(sa, sb)
}

func within(a, b time.Time, d time.Duration) bool {
	diff := a.Sub(b)
	return diff <= d && diff >= -d
}

// endsMatch reports whether the first and the last min(tailCompare, dstSize)
// bytes of dst equal the same byte ranges of src: then dst is taken to be a
// prefix of src and only the rest needs appending. The head check catches a
// file edited in place before it grew.
func endsMatch(src, dst string, dstSize int64) bool {
	n := min(int64(tailCompare), dstSize)
	for _, off := range []int64{0, dstSize - n} {
		a, err := readRange(dst, off, n)
		if err != nil {
			return false
		}
		b, err := readRange(src, off, n)
		if err != nil || !bytes.Equal(a, b) {
			return false
		}
	}
	return true
}

func readRange(path string, off, n int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, n)
	if _, err := f.ReadAt(buf, off); err != nil && !(errors.Is(err, io.EOF) && n == 0) {
		return nil, err
	}
	return buf, nil
}
