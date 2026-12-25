// Package install installs claude-exchange on this host (config, binary, skill,
// settings.json hooks, MCP registration, scheduler), removes it again,
// updates it from the share, runs the session hooks and checks the setup.
package install

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/bank"
	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/core/ojson"
)

// Options are the flags of `init`, `install` and `uninstall`.
type Options struct {
	Host        string // --host: explicit host name
	Share       string // --share: share root
	Remote      string // --remote: server as [user@]host:path, or "none"
	Method      string // --method: how files go to the server
	NoScheduler bool
	DryRun      bool
	// Status, when set, is printed after the first sync (app's status text).
	Status func(env *core.Env) string

	run    Runner                         // nil: ExecRunner
	runEnv func(extraEnv []string) Runner // tests: runner for the claude CLI with extra environment
	exe    string                         // the running program; "" means os.Executable
	goos   string                         // "" means runtime.GOOS
}

// installer carries one install or uninstall run.
type installer struct {
	opts     Options
	w        io.Writer
	env      *core.Env
	run      Runner
	exe      string
	goos     string
	problems []string
	// configRemote is the server in the config file, before setServer.
	configRemote *core.RemoteConfig
	created      bool // claude-exchange init: the other hosts still have to join
}

func newInstaller(opts Options, w io.Writer) (*installer, error) {
	if w == nil {
		w = io.Discard
	}
	in := &installer{opts: opts, w: w, run: opts.run, exe: opts.exe, goos: opts.goos}
	if in.run == nil {
		in.run = ExecRunner
	}
	if in.goos == "" {
		in.goos = runtime.GOOS
	}
	if in.exe == "" {
		exe, err := runningProgram()
		if err != nil {
			return nil, fmt.Errorf("cannot find the running program: %w", err)
		}
		in.exe = exe
	}
	if abs, err := filepath.Abs(in.exe); err == nil {
		in.exe = abs
	}
	env, err := core.Load()
	if err != nil {
		return nil, err
	}
	in.env, in.configRemote = env, env.Config.Remote
	return in, in.checkOptions()
}

// checkOptions refuses what cannot work before anything is created.
func (in *installer) checkOptions() error {
	if h := in.opts.Host; h != "" && !core.ValidHost(h) {
		return fmt.Errorf("host name %q is not valid: use lower-case letters, digits and '-' only", h)
	}
	if s := in.opts.Share; s != "" {
		if t, err := core.ParseTarget(s); err == nil && !core.Exists(userPath(in.env, s)) {
			return fmt.Errorf("--share takes a folder on this computer, and %s looks like a folder on a server; use --remote %s", s, core.ShellWord(t.String()))
		}
	}
	return nil
}

// step prints one step's result.
func (in *installer) step(name, format string, args ...any) {
	fmt.Fprintf(in.w, "%-10s %s\n", name+":", fmt.Sprintf(format, args...))
}

// fail prints a step that went wrong and remembers it.
func (in *installer) fail(name string, err error) {
	in.step(name, "FAILED: %v", err)
	in.problems = append(in.problems, name)
}

// verb picks the wording for a step: what was done, or in a dry run what
// would be done.
func (in *installer) verb(done, planned string) string {
	if in.opts.DryRun {
		return planned
	}
	return done
}

func (in *installer) result() error {
	if len(in.problems) == 0 {
		return nil
	}
	return fmt.Errorf("finished with problems in: %s (see those steps above)", strings.Join(in.problems, ", "))
}

// Install runs `claude-exchange install` (DESIGN §10). Every step is idempotent and prints
// its result to w. Steps 1 and 2 stop the install on error; the later steps
// are reported and the install goes on.
func Install(opts Options, w io.Writer) error {
	in, err := newInstaller(opts, w)
	if err != nil {
		return err
	}
	return in.install()
}

func (in *installer) install() error {
	in.begin()
	if err := in.setServer(); err != nil {
		return err
	}
	if err := in.resolveShare(); err != nil {
		return err
	}
	if err := in.fetchServer(); err != nil {
		return err
	}
	return in.setUpHost()
}

func (in *installer) begin() {
	if in.opts.DryRun {
		fmt.Fprintln(in.w, "Dry run: nothing is written and no command is run.")
	}
}

// setUpHost is every step after the exchange is known. The step before it,
// resolveShare or createExchange, leaves a usable share root in in.env,
// wherever it takes that from; nothing here asks how it got there.
func (in *installer) setUpHost() error {
	if err := in.resolveHost(); err != nil {
		return err
	}
	if err := in.writeConfig(); err != nil {
		return err
	}
	if err := in.copyBinary(); err != nil {
		return err
	}
	in.notePackage()
	in.copySkill()
	in.installHooks()
	in.registerMCP()
	if in.opts.NoScheduler {
		in.step("scheduler", "skipped (--no-scheduler); the session hooks still sync")
	} else {
		in.installScheduler()
	}
	in.checkFstab()
	in.firstSync()
	if in.opts.Status != nil && !in.opts.DryRun {
		fmt.Fprintln(in.w)
		fmt.Fprintln(in.w, strings.TrimRight(in.opts.Status(in.env), "\n"))
	}
	if !in.opts.DryRun {
		in.next()
	}
	return in.result()
}

// notePackage remembers the package that this program comes from.
func (in *installer) notePackage() {
	dir := packageOf(in.exe)
	if dir == "" || inCache(dir) {
		return
	}
	if !in.opts.DryRun {
		rememberPackage(in.env.StateDir, dir)
	}
	if !in.env.Config.UpdatesItself() {
		in.step("updates", "self_update is off in %s, so an upgraded package replaces nothing here until you run claude-exchange install again", in.env.ConfigPath())
		return
	}
	in.step("updates", "from the package in %s; when it is upgraded, the next sync here brings the new version to every host", filepath.Dir(dir))
	if in.opts.DryRun {
		return
	}
	// Now and not at the first sync: a session that starts before that one would
	// take the earlier release from the exchange.
	switch offer := offerPackage(in.env, false); {
	case offer.done():
		in.step("version", "put claude-exchange %s on the exchange, from the package on this computer", offer.version)
	case offer.problem != "":
		in.step("version", "claude-exchange %s was not put on the exchange: %s; the next sync tries again", offer.version, offer.problem)
	}
}

// next says what is left for the user to do.
func (in *installer) next() {
	fmt.Fprintln(in.w, "\nRestart Claude Code on this host: a session that runs already has neither the hooks nor the MCP server.")
	if in.created {
		fmt.Fprintln(in.w, "On every other host, run:")
		const run, folder = "  claude-exchange install ", "--share FOLDER"
		fmt.Fprintln(in.w, "  uv tool install claude-exchange")
		server := ""
		if in.env.HasRemote() {
			server = "--remote " + core.ShellWord(in.env.Remote.Target.String())
		}
		switch {
		case server == "":
			fmt.Fprintln(in.w, run+folder)
		case in.env.IsLocalCopy():
			fmt.Fprintln(in.w, run+server)
		default:
			fmt.Fprintln(in.w, run+server+" "+folder+"   (a host that reaches the folder)")
			fmt.Fprintln(in.w, run+server+"   (any other host)")
		}
		if !in.env.IsLocalCopy() {
			fmt.Fprintln(in.w, "FOLDER is the folder of the exchange as that host sees it.")
		}
		fmt.Fprintf(in.w, "Without uv, unpack the release there and write its program instead of claude-exchange, here %s.\n", releaseProgram())
	}
	in.sayCommand()
}

// sayCommand says how to run the program in a terminal, unless the command
// claude-exchange does that already.
func (in *installer) sayCommand() {
	dir := packageOf(in.exe)
	program := core.ShellWord(in.env.LocalBin)
	found := commandOnPath(environment(dir))
	notYet := func(how string) {
		fmt.Fprintf(in.w, "A terminal does not find the command claude-exchange yet: run %s and open a new terminal. Until then, run %s\n", how, program)
	}
	switch tool := toolOf(dir); {
	case samePath(found, in.env.LocalBin):
	case dir != "" && inCache(dir):
		fmt.Fprintln(in.w, "To have the command claude-exchange in a terminal, and new versions with uv tool upgrade --all, run this once:\n  uv tool install claude-exchange\n  claude-exchange sync")
	case dir != "" && found != "":
	case tool == "uv":
		notYet("uv tool update-shell")
	case tool == "pipx":
		notYet("pipx ensurepath")
	default:
		fmt.Fprintf(in.w, "In a terminal, run it as %s\n", program)
	}
}

// commandOnPath is the command claude-exchange that a terminal finds, "" for
// none. uvx puts the environment env on PATH only for its own run.
func commandOnPath(env string) string {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if !filepath.IsAbs(dir) || (env != "" && core.InsideDir(env, dir)) {
			continue
		}
		if p, err := exec.LookPath(filepath.Join(dir, programName)); err == nil {
			return p
		}
	}
	return ""
}

// resolveShare: --share, else walk up from the program, else the share
// already known to the config or found on a mounted partition; with a server
// also its local copy (localSide).
func (in *installer) resolveShare() error {
	share := ""
	switch {
	case in.opts.Share != "":
		share = userPath(in.env, in.opts.Share)
		is, answered := core.LookAtShare(share, core.ShareWait)
		if !answered {
			return core.NoAnswer(share)
		}
		if _, err := os.Stat(filepath.Join(share, core.MarkerFile)); errors.Is(err, fs.ErrPermission) {
			return fmt.Errorf("%s belongs to another user and cannot be read; your user needs the same number (id -u) on every system that uses the folder", share)
		}
		if !is {
			return fmt.Errorf("%s is not an exchange: it has no %s file; to create one there, run claude-exchange init --share %s",
				share, core.MarkerFile, core.ShellWord(share))
		}
	case in.env.HasRemote():
		if err := in.localSide(); err != nil {
			return err
		}
		in.stepExchange()
		return nil
	default:
		if s, err := core.FindShareUp(in.exe); err == nil {
			share = s
		} else if in.env.ShareRoot != "" {
			share = in.env.ShareRoot
		} else if share = in.env.FoundShare(); share == "" {
			return fmt.Errorf("cannot find the exchange: run claude-exchange install from <exchange>/bin, pass --share PATH, or --remote SERVER:PATH for one on a server; to create a new one, use claude-exchange init")
		}
	}
	if abs, err := filepath.Abs(share); err == nil {
		share = abs
	}
	if err := in.useFolder(share); err != nil {
		return err
	}
	in.stepExchange()
	return nil
}

// resolveHost: --host, else the configured (or CLAUDE_EXCHANGE_HOST) name, else the first
// default name that is free. A name the share already knows for another host
// or user is refused unless given with --host.
func (in *installer) resolveHost() error {
	host, why := in.env.Host, ""
	switch {
	case in.opts.Host != "":
		host = in.opts.Host
		dir := in.env.HostDir(host)
		theirs, err := core.ReadHostInfo(filepath.Join(dir, "host.json"))
		if err == nil && host != in.env.Config.Host && !core.OwnsMirror(in.env.StateDir, dir) {
			why = fmt.Sprintf(" (taken over from %s, last sync %s; if that install is still in use, give this one another name now: claude-exchange install --host NAME)",
				theirs.Describe(), core.FormatTime(theirs.LastSync))
		}
	case in.env.HostIsDefault:
		host, why = pickHost(in.env)
	default:
		if err := checkHostCollision(in.env, host); err != nil {
			return err
		}
	}
	old := in.env.Config.Host
	in.env.Host = host
	in.step("host", "%s%s", host, why)
	if old != "" && old != host {
		in.leftBehind(old)
	}
	return nil
}

// leftBehind says what is still under the former name of this host.
func (in *installer) leftBehind(old string) {
	if !core.Exists(in.env.HostDir(old)) {
		return
	}
	msg := fmt.Sprintf("hosts/%s stays on the exchange with what this host mirrored so far; delete that folder, on a server too, when you do not need it any more", old)
	open, _ := bank.HandoffList(in.env, bank.StatusOpen, old)
	files, _ := bank.InboxList(in.env, old)
	if len(open)+len(files) > 0 {
		msg += fmt.Sprintf("; still addressed to %s: open handoffs %d, inbox entries %d", old, len(open), len(files))
	}
	in.step("old name", "%s", msg)
}

// pickHost chooses the name of a host that has none yet: the one of a mirror
// that is provably this install's, else the first one that nobody has. An entry
// that only looks the same can be another computer with the same system, user
// and computer name, so it counts as taken. why explains the choice when there
// is something to explain.
func pickHost(env *core.Env) (host, why string) {
	names := env.HostCandidates()
	for _, name := range names {
		if core.OwnsMirror(env.StateDir, env.HostDir(name)) {
			return name, " (this install is on the exchange already)"
		}
	}
	mine := env.LocalHostInfo()
	alike := ""
	for i := 0; ; i++ {
		name := fmt.Sprintf("%s-%d", names[0], i-len(names)+2)
		if i < len(names) {
			name = names[i]
		}
		dir := env.HostDir(name)
		if entries, err := os.ReadDir(dir); len(entries) == 0 && (err == nil || errors.Is(err, os.ErrNotExist)) || i > 200 {
			if why != "" {
				why = " (" + why + alike + ")"
			}
			return name, why
		}
		theirs, err := core.ReadHostInfo(filepath.Join(dir, "host.json"))
		same, reason := core.SameInstall(theirs, mine)
		if why == "" {
			why = fmt.Sprintf("the name %s is taken on the exchange", name)
			if err == nil {
				why += fmt.Sprintf(" by %s, last sync %s", theirs.Describe(), core.FormatTime(theirs.LastSync))
			}
			if err == nil && !same {
				why += "; " + reason
			}
		}
		if err == nil && same && alike == "" {
			alike = fmt.Sprintf("; if hosts/%s is this computer from before a new installation, take it back with: claude-exchange install --host %s", name, name)
		}
	}
}

// checkHostCollision refuses a host name whose host.json on the share
// describes a different install (core.SameInstall).
func checkHostCollision(env *core.Env, host string) error {
	path := filepath.Join(env.SharePath("hosts", host), "host.json")
	theirs, err := core.ReadHostInfo(path)
	if err != nil {
		return nil // no such host yet, or unreadable: nothing to collide with
	}
	same, reason := core.SameInstall(theirs, env.LocalHostInfo())
	if same || core.OwnsMirror(env.StateDir, env.HostDir(host)) {
		return nil
	}
	return fmt.Errorf("the host name %q is already used on the exchange by %s (%s); choose another name with --host NAME, or pass --host %s to take it over",
		host, theirs.Describe(), reason, host)
}

func (in *installer) writeConfig() error {
	cfg := in.env.Config
	// A Claude dir found through CLAUDE_CONFIG_DIR is recorded: the timer
	// and the scheduled task do not see that variable.
	recordClaude := in.env.ClaudeFromVar && cfg.ClaudeDir == ""
	share := in.env.ShareRoot
	if cfg.Remote != nil && in.env.IsLocalCopy() {
		share = "" // means the local copy
	}
	unchanged := core.Exists(in.env.ConfigPath()) && cfg.Host == in.env.Host && cfg.ShareRoot == share && !recordClaude &&
		reflect.DeepEqual(cfg.Remote, in.configRemote)
	if unchanged {
		in.step("config", "%s unchanged", in.env.ConfigPath())
		return nil
	}
	in.env.Config.Host, in.env.Config.ShareRoot = in.env.Host, share
	if !in.opts.DryRun {
		if err := in.env.SaveConfig(); err != nil {
			return err
		}
	}
	msg := fmt.Sprintf("%s %s", in.verb("wrote", "would write"), in.env.ConfigPath())
	if recordClaude {
		msg += fmt.Sprintf(" (with claude_dir %s from CLAUDE_CONFIG_DIR, so scheduled syncs use it too)", in.env.ClaudeDir)
	}
	in.step("config", "%s", msg)
	return nil
}

func (in *installer) copyBinary() error {
	pairs := [][2]string{{in.exe, in.env.LocalBin}}
	if in.goos == "windows" && in.env.LocalBinW != "" {
		src := shareBinary(in.env.ShareRoot, programNameW, in.goos, runtime.GOARCH)
		if !core.Exists(src) { // a dry run of claude-exchange init, or an incomplete exchange
			if beside := filepath.Join(filepath.Dir(in.exe), filepath.Base(src)); core.Exists(beside) {
				src = beside
			}
		}
		pairs = append(pairs, [2]string{src, in.env.LocalBinW})
	}
	for _, p := range pairs {
		src, dst := p[0], p[1]
		if !core.Exists(src) {
			in.step("binary", "%s is missing on the exchange; the scheduled task needs it, copy it there and run claude-exchange install again", src)
			in.problems = append(in.problems, "binary")
			continue
		}
		if sameFile(src, dst) {
			in.step("binary", "%s up to date", dst)
			continue
		}
		if !in.opts.DryRun {
			if _, err := replaceBinary(src, dst, in.goos); err != nil {
				return fmt.Errorf("cannot install the program to %s: %w", dst, err)
			}
		}
		in.step("binary", "%s %s", in.verb("copied to", "would copy to"), dst)
	}
	return nil
}

func (in *installer) copySkill() {
	dir := skillDir(in.env)
	if skillState(dir) == foreign {
		in.fail("skill", fmt.Errorf("%s is not the skill of claude-exchange, so it is left alone; rename or move that folder, then run claude-exchange install again", dir))
		return
	}
	src, from := skillSource(in.env)
	n, err := syncFS(src, from, dir, in.opts.DryRun)
	switch {
	case err != nil:
		in.fail("skill", err)
		return
	case n == 0:
		in.step("skill", "%s up to date", dir)
	default:
		in.step("skill", "%s %s (%s)", in.verb("installed to", "would install to"), dir, plural(n, "file changed", "files changed"))
	}
	former := formerSkillDir(in.env)
	if skillState(former) != mine {
		return
	}
	if in.opts.DryRun {
		in.step("skill", "would move the skill with the former name, %s, to %s", former, in.env.StateDir)
	} else if to, err := setAside(former, in.env.StateDir); err != nil {
		in.fail("skill", err)
	} else {
		in.step("skill", "moved the skill with the former name to %s", to)
		if _, err := in.editUserSettings(presentSkill); err != nil {
			in.fail("skill", fmt.Errorf("its name in the settings: %v", err))
		}
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func (in *installer) installHooks() {
	path := filepath.Join(in.env.ClaudeDir, "settings.json")
	res, err := updateSettings(path, in.env.LocalBin, in.goos, in.env.Now(), in.opts.DryRun, in.env.Programs()...)
	switch {
	case err != nil:
		in.fail("hooks", err)
	case !res.Changed:
		in.step("hooks", "SessionStart and SessionEnd already in %s", path)
	default:
		msg := fmt.Sprintf("%s SessionStart and SessionEnd to %s", in.verb("added", "would add"), path)
		if res.Backup != "" {
			msg += " (backup: " + filepath.Base(res.Backup) + ")"
		}
		in.step("hooks", "%s", msg)
	}
}

// registerMCP registers our MCP server, unless something else has its name,
// and then removes the entry under the former name when that is ours.
func (in *installer) registerMCP() {
	manual := manualMCPCommand(in.env, in.goos)
	read, err := readServers(in.env.ClaudeJSON)
	if err != nil {
		in.fail("mcp", fmt.Errorf("%v; when that is repaired, run claude-exchange install again", err))
		return
	}
	// The file that the claude CLI changes is nearly always the same one.
	written, err := readServers(claudeCLIJSON(in.env))
	if err != nil {
		in.fail("mcp", fmt.Errorf("%v; when that is repaired, run claude-exchange install again", err))
		return
	}
	there, installed := serverState(written, mcpName, in.env)
	state, current := serverState(read, mcpName, in.env)
	if current && (installed || there != mine) {
		in.step("mcp", "server %q already registered at user scope", mcpName)
		in.removeFormerServer(written, read)
		return
	}
	if state == foreign || there == foreign {
		in.fail("mcp", fmt.Errorf("another MCP server is registered as %q; %s", mcpName, foreignMCPFix(in.env, in.goos)))
		return
	}
	claude := findClaude(in.env.Home)
	if there == mine { // with another path of the program
		if in.switchServer(claude, written) {
			in.removeFormerServer(written, read)
		}
		return
	}
	if claude == "" {
		in.step("mcp", "the claude command was not found; register the server by running:\n           %s", manual)
		in.problems = append(in.problems, "mcp")
		return
	}
	if in.opts.DryRun {
		in.step("mcp", "would run: %s", manual)
		in.removeFormerServer(written, read)
		return
	}
	add := mcpAddArgs(in.env.LocalBin)
	kept := readSwitch(in.env).entry(in.env, mcpName)
	if kept != nil { // a switch was stopped half way
		add = mcpAddEntryArgs(mcpName, kept)
	}
	if _, err := in.claudeRunner()(claude, add...); err != nil {
		in.fail("mcp", fmt.Errorf("%v; run it by hand: %s", withoutEntry(err, add), manual))
		return
	}
	if s := readSwitch(in.env); s.Name == "" || s.Name == mcpName {
		dropSwitch(in.env)
	}
	msg := fmt.Sprintf("registered server %q at user scope", mcpName)
	if note := claudeJSONMismatch(in.env); note != "" {
		msg += "; note: " + note
	}
	in.step("mcp", "%s", msg)
	in.removeFormerServer(written, read)
}

// removeFormerServer removes our MCP entry from before 1.4.0, once the present
// one is there, and gives the permission rules for its tools the present names.
func (in *installer) removeFormerServer(written, read *ojson.Object) {
	rec, recorded := readNames(in.env)
	was, _ := serverState(written, formerMCPName, in.env)
	if was == mine {
		// First, so that no tool that is denied is allowed for a moment.
		_, err := in.editUserSettings(func(s *ojson.Object) { bothRules(s, true) })
		if err == nil && !in.opts.DryRun && !rec.Server {
			rec.Server = true
			err = rec.save(in.env)
		}
		if err != nil {
			in.fail("mcp", fmt.Errorf("the server %q stays, because of the permission rules for its tools: %v", formerMCPName, err))
			return
		}
	}
	in.removeServer(written, formerMCPName)
	if !in.opts.DryRun {
		var err error
		if written, err = readServers(claudeCLIJSON(in.env)); err != nil {
			return // the next sync goes on
		}
		if samePath(claudeCLIJSON(in.env), in.env.ClaudeJSON) {
			read = written
		}
		if ownerIn(formerMCPName, in.env, written, read) != absent {
			return
		}
	} else if ownerIn(formerMCPName, in.env, written, read) == foreign {
		return
	}
	changed, err := in.editUserSettings(func(s *ojson.Object) { presentRules(s, was == mine || (recorded && rec.Server)) })
	if err != nil {
		in.fail("mcp", fmt.Errorf("the permission rules for the tools: %v", err))
	}
	for _, p := range changed {
		in.step("mcp", "%s the present names of the tools into the permission rules in %s", in.verb("wrote", "would write"), p)
	}
}

// removeServer removes the MCP server name when servers, the entries that the
// claude CLI would change, prove that it is ours. It reports whether there was
// anything under that name.
func (in *installer) removeServer(servers *ojson.Object, name string) bool {
	switch state, _ := serverState(servers, name, in.env); state {
	case absent:
		return false
	case foreign:
		in.step("mcp", "server %q is not one of claude-exchange, so it is left alone; there is nothing to do", name)
		return true
	}
	manual := manualMCPRemove(in.env, in.goos, name)
	claude := findClaude(in.env.Home)
	switch {
	case claude == "":
		in.step("mcp", "the claude command was not found; remove the server %q by running:\n           %s", name, manual)
		in.problems = append(in.problems, "mcp")
	case in.opts.DryRun:
		in.step("mcp", "would run: %s", manual)
	default:
		if _, err := in.claudeRunner()(claude, mcpRemoveArgs(name)...); err != nil {
			in.fail("mcp", err)
		} else {
			in.step("mcp", "removed server %q", name)
		}
	}
	return true
}

// claudeRunner runs the claude CLI with CLAUDE_CONFIG_DIR set when claude-exchange uses
// a Claude dir other than the default, so the server is registered in the
// same .claude.json that claude-exchange and the sessions read.
func (in *installer) claudeRunner() Runner {
	extra := claudeCLIEnv(in.env)
	switch {
	case in.opts.runEnv != nil && len(extra) > 0:
		return in.opts.runEnv(extra)
	case in.opts.run != nil:
		return in.run
	}
	return claudeExecRunner(extra)
}

func (in *installer) installScheduler() {
	if in.goos == "windows" {
		xmlPath := filepath.Join(in.env.StateDir, "schtask.xml")
		args := schtasksCreateArgs(xmlPath)
		if in.opts.DryRun {
			in.step("scheduler", "would run: schtasks %s (a task that also runs on battery)", strings.Join(args, " "))
			return
		}
		if taskState(in.run, in.env) == foreign {
			in.fail("scheduler", fmt.Errorf("the scheduled task %s does not run claude-exchange, so it is left alone; rename or delete it, then run claude-exchange install again", taskName))
			return
		}
		if err := core.AtomicWrite(xmlPath, taskXML(in.env.LocalBinW, in.env.Now(), in.env.HasRemote()), 0o644); err != nil {
			in.fail("scheduler", err)
			return
		}
		defer os.Remove(xmlPath)
		if _, err := in.run("schtasks", args...); err != nil {
			in.fail("scheduler", err)
			return
		}
		in.step("scheduler", "scheduled task %s runs a sync every 15 minutes, also on battery", taskName)
		return
	}
	if !in.opts.DryRun {
		if _, err := in.run("systemctl", "--user", "show-environment"); err != nil {
			in.step("scheduler", "systemd user services are not available here; skipped (the session hooks still sync)")
			return
		}
	}
	dir := systemdUnitDir(in.env)
	if other := foreignUnits(dir, in.env); len(other) > 0 {
		in.fail("scheduler", fmt.Errorf("%s, so nothing is changed there; rename or remove what is in the way, then run claude-exchange install again",
			notOurUnits(other, dir)))
		return
	}
	units := systemdUnits(in.env.LocalBin)
	changed := 0
	for _, name := range unitOrder {
		path := filepath.Join(dir, name)
		if old, err := core.ReadFile(path); err == nil && string(old) == units[name] {
			continue
		}
		changed++
		if in.opts.DryRun {
			continue
		}
		if err := core.AtomicWrite(path, []byte(units[name]), 0o644); err != nil {
			in.fail("scheduler", err)
			return
		}
	}
	if in.opts.DryRun {
		in.step("scheduler", "would write %d unit files in %s and enable %s and %s (if systemd user services are available)", changed, dir, unitTimer, unitFinal)
		return
	}
	if changed > 0 {
		if _, err := in.run("systemctl", "--user", "daemon-reload"); err != nil {
			in.fail("scheduler", err)
			return
		}
	}
	if _, err := in.run("systemctl", "--user", "enable", "--now", unitTimer, unitFinal); err != nil {
		in.fail("scheduler", err)
		return
	}
	in.step("scheduler", "%s and %s enabled (%d unit files written in %s)", unitTimer, unitFinal, changed, dir)
}

func (in *installer) checkFstab() {
	if in.goos != "linux" || runtime.GOOS != "linux" || in.env.IsLocalCopy() {
		return
	}
	mounts, err := core.ReadFile(mountsFile)
	if err != nil {
		return
	}
	fstab, _ := core.ReadFile(fstabFile)
	share := in.env.ShareRoot
	if r, err := filepath.EvalSymlinks(share); err == nil {
		share = r
	}
	dir, line := fstabSuggestion(share, string(mounts), string(fstab), uuidFromDisk, os.Getuid(), os.Getgid())
	if line != "" {
		in.step("fstab", "%s is not in /etc/fstab, so it may not be mounted after a reboot. Set that up now, not later: ask the user once, then add the mount to /etc/fstab yourself. The line for where it is mounted now:\n           %s%s", dir, line, closeMount(dir, line))
		return
	}
	if !in.opts.NoScheduler && !in.opts.DryRun {
		if what, fix, network := lateLastSync(in.env, in.run, os.Getuid()); what != "" && !network {
			in.step("fstab", "%s. Set that right now: ask the user once, then do it yourself: %s", what, fix)
			return
		}
	}
	if dir != "" {
		in.step("fstab", "%s is mounted from /etc/fstab", dir)
	}
}
