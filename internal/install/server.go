package install

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/mirror"
	"github.com/Cir0cuit/claude-exchange/internal/remote"
)

// noServer is the value of --remote that ends the use of a server.
const noServer = "none"

// setServer puts --remote and --method into the config, in memory.
func (in *installer) setServer() error {
	if in.opts.Remote == noServer {
		return in.dropServer()
	}
	if in.opts.Remote == "" && in.opts.Method == "" {
		return in.env.RemoteErr
	}
	c := core.RemoteConfig{Method: core.MethodAuto, SkipOnPull: []string{}}
	if old := in.env.Config.Remote; old != nil {
		c = *old
	}
	if in.opts.Remote != "" {
		t, err := core.ParseTarget(in.opts.Remote)
		if err != nil {
			return err
		}
		c.Target = t.String()
	}
	if c.Target == "" {
		return errors.New("--method is for an exchange on a server; name it with --remote, for example --remote nas:/share/claude-exchange")
	}
	if in.opts.Method != "" {
		m, err := core.ParseMethod(in.opts.Method)
		if err != nil {
			return err
		}
		c.Method = m
	}
	in.env.Config.Remote = &c
	in.env.ResolveRemote()
	if in.env.RemoteErr != nil {
		return in.env.RemoteErr
	}
	if in.env.Remote.Target.String() != c.Target {
		return fmt.Errorf("the variable CLAUDE_EXCHANGE_REMOTE is set to %q and overrides the server %s; unset it and try again", os.Getenv("CLAUDE_EXCHANGE_REMOTE"), c.Target)
	}
	return nil
}

// dropServer ends the use of the server. The exchange stays where it is on this
// side, also when that is the local copy, and nothing is deleted anywhere.
func (in *installer) dropServer() error {
	if in.opts.Method != "" {
		return errors.New("--method is for an exchange on a server; leave it out with --remote none")
	}
	was := in.env.Config.Remote
	if in.opts.Share == "" {
		if in.env.LocalCopyMissing() {
			if in.opts.DryRun {
				in.env.ShareRoot, in.env.ShareErr = in.env.LocalCopy(), nil
			} else if err := in.env.EnsureLocalCopy(); err != nil {
				return err
			}
		}
		if err := in.env.RequireShare(); err != nil {
			return err
		}
		in.opts.Share = in.env.ShareRoot
	}
	in.env.Config.Remote = nil
	in.env.ResolveRemote()
	if in.env.HasRemote() || in.env.RemoteErr != nil {
		return fmt.Errorf("the variable CLAUDE_EXCHANGE_REMOTE is set to %q; unset it and try again", os.Getenv("CLAUDE_EXCHANGE_REMOTE"))
	}
	if was == nil {
		in.step("server", "this host uses none")
		return nil
	}
	in.step("server", "this host %s %s any more; nothing is deleted there, and other hosts go on using it", in.verb("does not use", "would not use"), was.Target)
	return nil
}

// syncedWithServer reports whether the exchange at root was ever synced with
// the server of this host, also when that sync broke.
func (in *installer) syncedWithServer(root string) bool {
	return core.Exists(core.RemoteStatePath(root, in.env.Remote.Target))
}

// useFolder makes root the exchange of this host. With a server that the user
// did not name now, a folder that was never synced with it is refused: two
// exchanges would become one.
func (in *installer) useFolder(root string) error {
	if in.env.HasRemote() && in.opts.Remote == "" && root != in.env.LocalCopy() &&
		root != in.env.Config.ShareRoot && !in.syncedWithServer(root) {
		return fmt.Errorf("this host syncs with the server %s, and the exchange in %s never did; to bring the two together, add --remote %s; to leave the server, use --remote none",
			in.env.Remote.Target, root, core.ShellWord(in.env.Remote.Target.String()))
	}
	in.env.ShareRoot, in.env.ShareErr = root, nil
	return nil
}

// localSide finds the folder that is synced with the server when --share does
// not name it: the exchange this program runs from, else the configured one,
// else the local copy.
func (in *installer) localSide() error {
	if up, err := core.FindShareUp(in.exe); err == nil {
		return in.useFolder(up)
	}
	found := in.env.ShareRoot
	if found == "" {
		found = in.env.FoundShare()
	}
	in.env.FindShareAgain()
	if in.env.LocalCopyMissing() {
		if in.opts.DryRun {
			in.env.ShareRoot, in.env.ShareErr = in.env.LocalCopy(), nil
		} else if err := in.env.EnsureLocalCopy(); err != nil {
			return err
		}
	}
	if err := in.env.RequireShare(); err != nil {
		return err
	}
	if found != "" && found != in.env.ShareRoot {
		in.step("exchange", "the one in %s is not used; to sync that one with the server, add --share %s", found, core.ShellWord(found))
	}
	return nil
}

func (in *installer) stepExchange() {
	if in.env.IsLocalCopy() && in.env.HasRemote() {
		in.step("exchange", "%s, the local copy of %s", in.env.ShareRoot, in.env.Remote.Target)
		return
	}
	in.step("exchange", "%s", in.env.ShareRoot)
	if in.opts.Remote == noServer {
		return
	}
	if in.env.HasRemote() {
		in.step("server", "%s", in.env.Remote.Target)
		return
	}
	for _, t := range remote.KnownTargets(in.env.ShareRoot) {
		in.step("server", "this exchange is synced with %s from another host, or was; to do that from this host too, run claude-exchange install --remote %s", t, core.ShellWord(t))
	}
}

// fetchServer is the first sync with the server. It comes before the host name
// is chosen, because the names in use are on the server. What the server cannot
// read holds up nothing else: the install goes on and ends with a problem.
func (in *installer) fetchServer() error {
	if !in.env.HasRemote() || !(remote.Unfinished(in.env.ShareRoot, in.env.Remote.Target) || in.lacksHosts()) {
		return nil
	}
	if in.opts.DryRun {
		in.step("server", "would fetch what is on %s; a dry run does not contact it, so the host name can still change", in.env.Remote.Target)
		return nil
	}
	in.step("server", "getting the exchange from %s; the first time can take a while", in.env.Remote.Target)
	res, err := remote.Fetch(context.Background(), in.env, remote.Options{Progress: in.progress})
	if err != nil && !res.Partial {
		return withFix(err)
	}
	in.serverLines(res)
	if err != nil {
		in.problem("server")
	}
	return nil
}

// lacksHosts reports whether a host that has no name yet would choose it
// without knowing all names: the server has a host that is not in the folder. A
// server that does not answer is told by the first sync.
func (in *installer) lacksHosts() bool {
	if in.opts.DryRun || in.opts.Host != "" || !in.env.HostIsDefault {
		return false
	}
	info, _ := remote.Probe(context.Background(), in.env, remote.Options{})
	return info.HostsShut || slices.ContainsFunc(info.Hosts, func(h core.HostInfo) bool {
		dir := in.env.HostDir(h.Host)
		return !core.Exists(filepath.Join(dir, core.MirrorIDFile)) && !core.Exists(filepath.Join(dir, "host.json"))
	})
}

// problem remembers a step that went wrong, once.
func (in *installer) problem(name string) {
	if !slices.Contains(in.problems, name) {
		in.problems = append(in.problems, name)
	}
}

func (in *installer) progress(line string) { fmt.Fprintf(in.w, "           %s\n", line) }

func (in *installer) serverLines(res remote.Result) {
	if res.Target == "" && res.Err == nil {
		return
	}
	for _, l := range res.Lines() {
		in.step("server", "%s", shortLine(in.env, l))
	}
}

// shortLine leaves out the name of the server where the line has a heading.
func shortLine(env *core.Env, line string) string {
	return strings.TrimPrefix(line, "server "+env.Remote.Target.Host+": ")
}

// withFix adds to a problem with the server what can be done about it.
func withFix(err error) error {
	e := remote.AsError(err)
	switch {
	case e == nil:
	case remote.Fixes(err) != "":
		return fmt.Errorf("%w; %s", err, remote.Fixes(err))
	case e.Kind == remote.KindUnreachable:
		return fmt.Errorf("%w; check the name and that the server is on, and test it with: ssh %s", err, e.Target.Login())
	}
	return err
}

// createWithServer runs the first steps of "claude-exchange init --remote": an exchange on
// the server and its folder on this side. One that exists on either side is
// joined.
func (in *installer) createWithServer() error {
	// All checks come before anything is created.
	is := true
	if in.opts.Share != "" {
		root := userPath(in.env, in.opts.Share)
		var err error
		if is, err = checkFolder(root); err != nil {
			return err
		}
		if err := in.useFolder(root); err != nil {
			return err
		}
	} else if err := in.localSide(); err != nil {
		return err
	}
	bin := in.env.SharePath("bin", "VERSION")
	var rel release
	var noRelease error
	if !core.Exists(bin) {
		rel, noRelease = findRelease(in.env, "", in.exe)
	}
	if in.opts.DryRun {
		if noRelease != nil {
			return noRelease
		}
		in.step("server", "would create an exchange in %s, or join the one that is there; a dry run does not contact the server", in.env.Remote.Target)
		in.step("exchange", "would use %s on this computer", in.env.ShareRoot)
		return nil
	}

	joined := true
	var err error
	if noRelease != nil {
		// Without a release there is no program for a new exchange.
		_, err = remote.Probe(context.Background(), in.env, remote.Options{})
		if e := remote.AsError(err); e != nil && e.Kind == remote.KindNoExchange {
			return in.noExchangeYet(in.env.Remote.Target.String(), noRelease)
		}
	} else {
		joined, err = remote.Create(context.Background(), in.env, remote.Options{})
	}
	if err != nil {
		return withFix(err)
	}
	if joined {
		in.step("server", "%s is an exchange already; this host joins it", in.env.Remote.Target)
	} else {
		in.step("server", "created an exchange in %s", in.env.Remote.Target)
	}
	if !is {
		if err := makeFolder(in.env.ShareRoot); err != nil {
			return err
		}
	}
	if in.env.IsLocalCopy() {
		in.step("exchange", "%s, the local copy of it", in.env.ShareRoot)
	} else {
		in.step("exchange", "%s", in.env.ShareRoot)
	}
	if joined {
		if err := in.fetchServer(); err != nil {
			return err
		}
	}
	if core.Exists(bin) {
		return nil
	}
	if noRelease != nil {
		return noRelease
	}
	return deploy(in.env, rel, in.w)
}

// firstSync mirrors this host and, with a server, sends it there.
func (in *installer) firstSync() {
	if in.opts.DryRun {
		in.step("sync", "would run a first sync")
		return
	}
	// An explicit --host takes the name over even when the exchange's
	// host.json describes another install (see resolveHost).
	takeOver := in.opts.Host != ""
	var rep mirror.Report
	res, err := remote.Sync(context.Background(), in.env, remote.Options{
		Mirror: func() (err error) {
			rep, err = mirror.Run(in.env, mirror.Options{TakeOver: takeOver})
			return err
		},
		Progress: in.progress, TakeOver: takeOver,
	})
	switch {
	case errors.Is(err, mirror.ErrBusy):
		in.step("sync", "another sync is running; skipped")
	case err != nil:
		in.fail("sync", err)
	default:
		in.step("sync", "%d copied, %d appended, %d deleted, %d unchanged, %d errors (%s)",
			rep.Copied, rep.Appended, rep.Deleted, rep.Unchanged, rep.Errors, core.HumanSize(rep.Bytes))
		if rep.Errors > 0 {
			in.problems = append(in.problems, "sync")
		}
	}
	in.serverLines(res)
	if (err == nil || errors.Is(err, mirror.ErrBusy)) && notSent(res) {
		in.problem("server")
	}
}

// notSent reports whether the server lacks something of this host after its
// first sync. A sync that found another one at work has done nothing wrong, but
// the lock can be left over from a run that was killed.
func notSent(res remote.Result) bool {
	return res.Err != nil || ((res.Busy || res.Held != "") && res.Waiting > 0)
}

// checkServerVersion refuses a release that the server would replace again: the
// next sync brings the higher version from there.
func checkServerVersion(env *core.Env, version string) error {
	info, err := remote.Probe(context.Background(), env, remote.Options{})
	if err != nil || !remote.Older(version, info.Version) {
		return nil // a server that does not answer now is told by sendDeploy
	}
	return fmt.Errorf("the server %s has claude-exchange %s, and the next sync would bring that back, so claude-exchange %s was not deployed; to go back to an older program, build it under a higher version number",
		env.Remote.Target.Host, info.Version, version)
}

// sendDeploy sends what a deploy put into the exchange on this side to the
// server. The error says that it did not arrive, and what the user can do.
func sendDeploy(env *core.Env, version string, w io.Writer) error {
	step := func(format string, args ...any) {
		fmt.Fprintf(w, "%-10s %s\n", "server:", fmt.Sprintf(format, args...))
	}
	res, err := remote.Sync(context.Background(), env, remote.Options{
		Wait: 30 * time.Second, CompareProgram: true,
		Progress: func(line string) { fmt.Fprintf(w, "           %s\n", line) },
	})
	if err != nil {
		step("not sent: %v", err)
	} else {
		for _, l := range res.Lines() {
			step("%s", shortLine(env, l))
		}
	}
	name := "the server"
	if env.HasRemote() {
		name = "the server " + env.Remote.Target.Host
	}
	switch {
	case err != nil:
	case res.SameBuild:
		return nil
	case res.OtherBuild:
		return fmt.Errorf("%s has a claude-exchange %s already and keeps it, so this build was not sent; give the build a higher version number, for example with ./build.sh VERSION, and deploy that one", name, version)
	case res.Version == version:
		return fmt.Errorf("%s has a claude-exchange %s already, and it could not be compared with this build; correct what is named above and run the same command again", name, version)
	case res.Version != "" && !remote.Older(res.Version, version):
		return fmt.Errorf("%s has claude-exchange %s and keeps it, so claude-exchange %s was not sent; give the build a higher version number and deploy that one", name, res.Version, version)
	}
	return fmt.Errorf("%s did not get claude-exchange %s; correct what is named above and run the same command again, or wait: the next sync that works sends it", name, version)
}
