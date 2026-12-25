package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/install"
	"github.com/Cir0cuit/claude-exchange/internal/items"
	"github.com/Cir0cuit/claude-exchange/internal/mirror"
	"github.com/Cir0cuit/claude-exchange/internal/remote"
)

// syncMode is how much time a sync has. It depends on who asks.
type syncMode struct {
	// limit is the time for the transfer with the server, 0 for no limit.
	limit time.Duration
	// deadline is when the sync must be over, zero for no such time.
	deadline time.Time
	// again is how long to wait for the server part when another sync is at
	// it: what this host just mirrored may have come too late for that one.
	again    time.Duration
	progress func(string)
	// migrate moves a host from the names before 1.4.0 (install.Migrate), lets
	// the MCP entry run the installed program (install.RepairServer) and brings
	// its systemd units up to date (install.RefreshUnits).
	migrate bool
	// background is true for the timer and the session hooks.
	background bool
}

// toolSync is the mode of the MCP tool, whose caller waits for the answer.
// What does not fit is left to the next sync of the timer.
var toolSync = syncMode{limit: 10 * time.Minute, again: 30 * time.Second}

const (
	// syncWait bounds how long "claude-exchange sync --wait" waits for a running sync.
	syncWait = 40 * time.Second
	// lastSyncTime and lastSyncServer bound the last sync: systemd stops
	// it after 60 seconds, and giving back the locks needs some of them.
	lastSyncTime   = 46 * time.Second
	lastSyncServer = 40 * time.Second
)

// Sync runs "claude-exchange sync" with the options of the command line. progress gets a
// line now and then during a long transfer; nil prints nothing.
func Sync(env *core.Env, c CLIArgs, progress func(string)) (string, error) {
	mode := syncMode{again: 30 * time.Second, progress: progress, migrate: !c.Wait, background: c.Quiet}
	switch {
	case c.Wait:
		mode.deadline = time.Now().Add(lastSyncTime)
		mode.limit, mode.again = lastSyncServer, lastSyncTime
		waitForSync(env)
	case c.Quiet:
		mode.again = 2 * time.Minute
	}
	return call(env, lookup("sync"), c.Args, fromTerminal, func(env *core.Env, a request) (string, error) {
		return syncNow(env, a.args, mode)
	})
}

// waitForSync waits until no other mirror run holds the lock, or syncWait
// passed.
func waitForSync(env *core.Env) {
	deadline := time.Now().Add(syncWait)
	for core.LockHeld(env.StateDir, "sync") && time.Now().Before(deadline) {
		time.Sleep(250 * time.Millisecond)
	}
}

func runSync(env *core.Env, a request) (string, error) { return syncNow(env, a.args, toolSync) }

func syncNow(env *core.Env, a args, mode syncMode) (string, error) {
	var rep mirror.Report
	ran := false
	run := func() (err error) {
		ran = true
		rep, err = mirror.Run(env, mirror.Options{Verify: a.flag("verify"), Background: mode.background})
		return err
	}
	// Before the server part, so that this sync sends the new program too. The
	// last sync has no time for it.
	var offered install.Offer
	if mode.deadline.IsZero() {
		offered = install.OfferPackage(env)
	}
	res, err := syncBoth(env, run, a.flag("local"), mode)
	if err != nil && !ran {
		mirror.RecordFailure(env, mode.background, err)
	}
	busy := errors.Is(err, mirror.ErrBusy)
	if err != nil && !busy {
		if errors.Is(err, core.ErrShareUnavailable) {
			return "", err
		}
		return "", fmt.Errorf("sync failed: %w", err)
	}
	var b strings.Builder
	if line := offered.Line(env, res.Version); line != "" {
		b.WriteString(line + "\n")
	}
	if busy {
		b.WriteString("Another sync is already running; it brings the mirror up to date.\n")
	} else {
		fmt.Fprintf(&b, "Synced %s to the exchange in %s: %d copied, %d appended, %d deleted, %d unchanged, %d skipped, %d errors (%s written).\n",
			env.Host, rep.Duration.Round(time.Millisecond), rep.Copied, rep.Appended, rep.Deleted, rep.Unchanged, rep.Skipped, rep.Errors, core.HumanSize(rep.Bytes))
	}
	if res.Target != "" || res.Err != nil {
		for _, l := range res.Lines() {
			b.WriteString("- " + l + "\n")
		}
	}
	if busy && res.Program == "" {
		return b.String(), nil
	}
	for _, d := range rep.Details {
		b.WriteString("- " + d + "\n")
	}
	if s := rep.LeftOut.Summary(); s != "" {
		fmt.Fprintf(&b, "Left out of the scratch archive: %s.\n", s)
	}
	updated, err := install.SelfUpdate(env)
	if updated.Binary {
		b.WriteString("Updated the local claude-exchange binary from the exchange; new sessions use it.\n")
	}
	if updated.Skill {
		b.WriteString("Refreshed the /claude-exchange skill from the exchange; new sessions use it.\n")
	}
	if err != nil {
		fmt.Fprintf(&b, "Self-update from the exchange failed: %v\n", err)
	}
	if mode.migrate {
		for _, l := range slices.Concat(install.Migrate(env), install.RepairServer(env), install.RefreshUnits(env)) {
			b.WriteString(l + "\n")
		}
	}
	// Fill the skill hash cache now, in the background sync, so the next
	// session start finds it warm.
	_, _ = items.Pending(env)
	if rep.Errors > 0 {
		return "", errors.New(strings.TrimRight(errorReport(b.String()), "\n"))
	}
	return b.String(), nil
}

// syncBoth runs the mirror run and, unless local is set, the sync with the
// server around it (DESIGN §12). The error is one of this host; what is wrong
// with the server is in the result.
func syncBoth(env *core.Env, run func() error, local bool, mode syncMode) (remote.Result, error) {
	if local || (!env.HasRemote() && env.RemoteErr == nil) {
		if err := env.EnsureLocalCopy(); err != nil {
			return remote.Result{}, err
		}
		return remote.Result{}, run()
	}
	opts := remote.Options{Mirror: run, Limit: mode.limit, Deadline: mode.deadline, Progress: mode.progress}
	res, err := remote.Sync(context.Background(), env, opts)
	until := time.Now().Add(mode.again)
	if !mode.deadline.IsZero() && until.After(mode.deadline) {
		until = mode.deadline
	}
	opts.Mirror = nil
	for res.Busy && (err == nil || errors.Is(err, mirror.ErrBusy)) && time.Now().Before(until) {
		// The lock of this host is waited for in Sync; the one of the
		// exchange, held by another host, is not.
		time.Sleep(min(time.Second, time.Until(until)))
		opts.Wait = time.Until(until)
		next, nerr := remote.Sync(context.Background(), env, opts)
		if nerr != nil {
			return next, nerr
		}
		res = next
	}
	return res, err
}
