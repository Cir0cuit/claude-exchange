package install

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/core/ojson"
	"github.com/Cir0cuit/claude-exchange/internal/ours"
)

// The entry of our MCP server can run another copy of the program: the user
// registered one in a downloaded or self-built folder, or with uvx. Install
// and a sync switch such an entry to the installed program (DESIGN §10).

// switchFile, in the state dir, is there from the removal of an entry until
// the new one is registered, and after a switch that failed.
const switchFile = "mcp-entry.json"

// switchAgain is how long a sync waits after a switch that failed.
const switchAgain = 24 * time.Hour

// serverSwitch is <state dir>/mcp-entry.json.
type serverSwitch struct {
	Name   string          `json:"name,omitempty"`  // of the entry, "" for mcpName
	Entry  json.RawMessage `json:"entry,omitempty"` // to register, when none is there
	Failed time.Time       `json:"failed,omitzero"`
}

func readSwitch(env *core.Env) (s serverSwitch) {
	data, err := core.ReadFile(filepath.Join(env.StateDir, switchFile))
	if err != nil || json.Unmarshal(data, &s) != nil {
		return serverSwitch{}
	}
	return s
}

// save writes the file for the user alone: an entry can hold keys.
func (s serverSwitch) save(env *core.Env) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return core.AtomicWrite(filepath.Join(env.StateDir, switchFile), append(data, '\n'), 0o600)
}

func dropSwitch(env *core.Env) { _ = os.Remove(filepath.Join(env.StateDir, switchFile)) }

// entry is the entry name that a switch removed and did not register again, for
// the installed program; nil for none.
func (s serverSwitch) entry(env *core.Env, name string) *ojson.Object {
	def, err := ojson.ParseObject(s.Entry)
	if err != nil || cmp.Or(s.Name, mcpName) != name || !ours.Entry(mcpName, def, env.Programs()...) {
		return nil
	}
	return presentEntry(def, env.LocalBin)
}

// presentEntry is the entry def for the program bin. What else the user put
// into it stays; variables from before 1.4.0 get their present names.
func presentEntry(def *ojson.Object, bin string) *ojson.Object {
	out := ojson.NewObject()
	out.Set("type", "stdio")
	for _, key := range def.Keys() {
		v, _ := def.Get(key)
		out.Set(key, v)
	}
	out.Set("command", bin)
	out.Set("args", []any{"mcp"})
	if vars := out.Object("env"); vars != nil {
		out.Set("env", renameKeys(vars, func(key string) string {
			if present, ok := core.PresentVar(key); ok {
				return present
			}
			return key
		}))
	}
	return out
}

// addVars gives def the variables of the entry old, which win.
func addVars(def, old *ojson.Object) {
	vars := presentEntry(old, "").Object("env")
	if vars.Len() == 0 {
		return
	}
	all := ojson.NewObject()
	for _, o := range []*ojson.Object{def.Object("env"), vars} {
		for _, key := range o.Keys() {
			v, _ := o.Get(key)
			all.Set(key, v)
		}
	}
	def.Set("env", all)
}

// mcpAddEntryArgs are the arguments of claude that register def as the server
// name.
func mcpAddEntryArgs(name string, def *ojson.Object) []string {
	args := mcpAddArgs("")
	args[len(args)-2] = name
	text, _ := ojson.MarshalCompact(def)
	args[len(args)-1] = string(text)
	return args
}

// withoutEntry is err without the entry that args register: a message can be
// written to a log, and the entry can hold keys.
func withoutEntry(err error, args []string) error {
	return errors.New(strings.ReplaceAll(err.Error(), args[len(args)-1], "…"))
}

// putServer registers def as the server name in the .claude.json path, in place of
// the entry old (nil: there is none). add-json replaces nothing, so old goes
// first. It comes back when def cannot be registered, and a run that is
// stopped in between leaves def in switchFile.
func (in *installer) putServer(claude, path, name string, old, def *ojson.Object) error {
	run := in.claudeRunner()
	registered := func() (*ojson.Object, error) {
		servers, err := readServers(path)
		return servers.Object(name), err
	}
	add := mcpAddEntryArgs(name, def)
	if old != nil {
		if err := (serverSwitch{Name: name, Entry: json.RawMessage(add[len(add)-1])}).save(in.env); err != nil {
			return err
		}
		if _, err := run(claude, mcpRemoveArgs(name)...); err != nil {
			if now, rerr := registered(); rerr == nil && now != nil {
				dropSwitch(in.env)
			}
			return err
		}
	}
	_, err := run(claude, add...)
	if err != nil {
		err = withoutEntry(err, add)
	}
	now, rerr := registered()
	if err == nil {
		switch {
		case rerr != nil:
			return rerr
		case now == nil || !samePath(now.String("command"), in.env.LocalBin):
			err = fmt.Errorf("the claude command did not register it in %s", path)
		default:
			dropSwitch(in.env)
			return nil
		}
	}
	if old != nil && rerr == nil {
		if now == nil {
			_, _ = run(claude, mcpAddEntryArgs(name, old)...)
			now, rerr = registered()
		}
		if rerr == nil && now != nil {
			dropSwitch(in.env)
		}
	}
	return err
}

// runsWhat says for a message what the entry def starts.
func runsWhat(def *ojson.Object) string {
	what := def.String("command")
	if args := def.Array("args"); len(args) != 1 {
		for _, a := range args {
			what += fmt.Sprintf(" %v", a)
		}
	}
	return core.NoControls(what)
}

// switchServer is the step of install that lets our entry in servers, which
// runs another copy of the program, run the installed one. It reports whether
// that is done.
func (in *installer) switchServer(claude string, servers *ojson.Object) bool {
	old := servers.Object(mcpName)
	from := runsWhat(old)
	switch {
	case claude == "":
		in.step("mcp", "server %q runs %s, and the claude command was not found; run claude-exchange install again in a terminal where claude works", mcpName, from)
		in.problems = append(in.problems, "mcp")
		return false
	case in.opts.DryRun:
		in.step("mcp", "would switch server %q from %s to %s", mcpName, from, in.env.LocalBin)
		return true
	}
	if err := in.putServer(claude, claudeCLIJSON(in.env), mcpName, old, presentEntry(old, in.env.LocalBin)); err != nil {
		in.fail("mcp", fmt.Errorf("server %q could not be switched from %s to %s: %v; run claude-exchange install again", mcpName, from, in.env.LocalBin, err))
		return false
	}
	msg := fmt.Sprintf("switched server %q from %s to %s", mcpName, from, in.env.LocalBin)
	if note := claudeJSONMismatch(in.env); note != "" {
		msg += "; note: " + note
	}
	in.step("mcp", "%s", msg)
	return true
}

// RepairServer lets our MCP entry run the installed program when it runs
// another copy of it, and ends a switch that was stopped half way. Like Migrate
// it uses the claude command and is called by claude-exchange sync only. A host
// with "self_update": false keeps its entry. It returns lines for the report of
// the sync. An entry under another name that runs an earlier unpacked release is
// switched too.
func RepairServer(env *core.Env) []string {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	return (&installer{w: io.Discard, env: env, run: ExecRunner, exe: exe, goos: runtime.GOOS}).repairServer()
}

func (in *installer) repairServer() []string {
	env := in.env
	installed := isSameFile(in.exe, env.LocalBin) || isSameFile(in.exe, env.LocalBinW)
	if !installed || !isFile(env.LocalBin) || !env.Config.UpdatesItself() {
		return nil
	}
	return append(in.repairOwnServer(), in.repairOtherServers()...)
}

func (in *installer) repairOwnServer() []string {
	env := in.env
	path := claudeCLIJSON(env)
	look := func() (old, def *ojson.Object) {
		servers, err := readServers(path)
		if err != nil {
			return nil, nil
		}
		s := readSwitch(env)
		switch state, current := serverState(servers, mcpName, env); {
		case state == absent:
			return nil, s.entry(env, mcpName)
		case state == mine && !current:
			if since := env.Now().Sub(s.Failed); since >= 0 && since < switchAgain {
				return nil, nil
			}
			old = servers.Object(mcpName)
			return old, presentEntry(old, env.LocalBin)
		case s.entry(env, mcpName) != nil:
			dropSwitch(env) // the user registered one meanwhile
		}
		return nil, nil
	}
	if _, def := look(); def == nil {
		return nil
	}
	claude := findClaude(env.Home)
	if claude == "" {
		return nil // doctor says it
	}
	unlock, err := core.Lock(env.StateDir, namesLock)
	if err != nil {
		return nil // another sync is at it
	}
	defer unlock()
	old, def := look()
	if def == nil {
		return nil
	}
	if err := in.putServer(claude, path, mcpName, old, def); err != nil {
		if s := readSwitch(env); len(s.Entry) == 0 {
			_ = serverSwitch{Failed: env.Now().UTC()}.save(env)
		}
		return []string{fmt.Sprintf("The MCP server %q could not be switched to %s: %v. Run claude-exchange install.", mcpName, env.LocalBin, err)}
	}
	if old == nil {
		return []string{fmt.Sprintf("Registered the MCP server %q again; a switch to the installed program had stopped half way.", mcpName)}
	}
	return []string{fmt.Sprintf("Switched the MCP server %q from %s to %s; new sessions use it.", mcpName, runsWhat(old), env.LocalBin)}
}

// repairOtherServers switches the entries under other names that run the program
// of an earlier unpacked release to the installed one. An entry whose program is
// gone, is a later one or a development build after this release stays, and
// doctor names it.
func (in *installer) repairOtherServers() (lines []string) {
	env, path := in.env, claudeCLIJSON(in.env)
	look := func() (names []string, servers *ojson.Object) {
		servers, err := readServers(path)
		if err != nil {
			return nil, nil
		}
		s := readSwitch(env)
		if since := env.Now().Sub(s.Failed); since >= 0 && since < switchAgain {
			return nil, nil
		}
		if s.Name != "" && !servers.Has(s.Name) && s.entry(env, s.Name) != nil {
			names = append(names, s.Name)
		}
		for _, name := range servers.Keys() {
			if name != mcpName && ours.Unpacked(servers.Object(name)) {
				names = append(names, name)
			}
		}
		return names, servers
	}
	if names, _ := look(); len(names) == 0 {
		return nil
	}
	claude, version := findClaude(env.Home), versionOf(in.run, env.LocalBin)
	if claude == "" {
		return nil
	}
	unlock, err := core.Lock(env.StateDir, namesLock)
	if err != nil {
		return nil // another sync is at it
	}
	defer unlock()
	names, servers := look()
	for _, name := range names {
		old, was := servers.Object(name), ""
		def := readSwitch(env).entry(env, name) // a switch had stopped half way
		if old != nil {
			if was = versionOf(in.run, old.String("command")); !core.NewerRelease(version, was) {
				continue
			}
			def = presentEntry(old, env.LocalBin)
		}
		if err := in.putServer(claude, path, name, old, def); err != nil {
			if s := readSwitch(env); len(s.Entry) == 0 {
				_ = serverSwitch{Failed: env.Now().UTC()}.save(env)
			}
			return append(lines, fmt.Sprintf("The MCP server %q could not be switched to %s: %v.", core.NoControls(name), env.LocalBin, err))
		}
		if old == nil {
			lines = append(lines, fmt.Sprintf("Registered the MCP server %q again; a switch to the installed program had stopped half way.", core.NoControls(name)))
		} else {
			lines = append(lines, fmt.Sprintf("Switched the MCP server %q from %s (version %s) to %s; new sessions use it.", core.NoControls(name), runsWhat(old), was, env.LocalBin))
		}
	}
	return lines
}

// doctorRegistration checks the MCP entries for our program in .claude.json.
func doctorRegistration(env *core.Env, c *checker, goos string) {
	root, err := readClaudeJSON(env.ClaudeJSON)
	servers := root.Object("mcpServers")
	switch state, current := serverState(servers, mcpName, env); {
	case current:
		c.ok("MCP server %q registered at user scope", mcpName)
	case state == foreign:
		c.bad(fmt.Sprintf("another MCP server is registered as %q", mcpName), foreignMCPFix(env, goos))
	case state == mine:
		c.bad(fmt.Sprintf("MCP server %q runs %s, not the installed program %s", mcpName, runsWhat(servers.Object(mcpName)), env.LocalBin), "run claude-exchange install")
	default:
		what := fmt.Sprintf("MCP server %q is not registered at user scope with %s", mcpName, env.LocalBin)
		if err != nil {
			what += fmt.Sprintf(" (cannot read %s: %v)", env.ClaudeJSON, err)
		}
		c.bad(what, "run claude-exchange install again, or: "+manualMCPCommand(env, goos))
	}
	former, _ := serverState(servers, formerMCPName, env)
	if former == mine {
		c.warn("the MCP server is also registered under its former name %q; run claude-exchange install again, or: %s", formerMCPName, manualMCPRemove(env, goos, formerMCPName))
	}

	// The same program a second time. Such an entry can have settings of its
	// own, so nothing here removes it.
	second := func(servers *ojson.Object, scope, where, from string, skip func(name string) bool) {
		for _, name := range servers.Keys() {
			def := servers.Object(name)
			if skip(name) || !ours.Server(def, env.Programs()...) && !ours.Copy(def) {
				continue
			}
			c.warn("claude-exchange is registered as an MCP server a second time, as %q %s, and runs %s; if you do not need that, run%s: %s",
				core.NoControls(name), where, runsWhat(def), from, manualScopeRemove(env, goos, scope, name))
		}
	}
	second(servers, "user", "at user scope", "", func(name string) bool {
		return name == mcpName || name == formerMCPName && former == mine
	})
	projects := root.Object("projects")
	for _, p := range projects.Keys() {
		if _, err := os.Stat(filepath.FromSlash(p)); errors.Is(err, fs.ErrNotExist) {
			continue // no session starts there
		}
		dir := core.NoControls(p)
		second(projects.Object(p).Object("mcpServers"), "local", "for the project "+dir, " in the folder "+dir, func(string) bool { return false })
	}
}

// manualScopeRemove is the command that removes the server name from scope, for
// the user to paste.
func manualScopeRemove(env *core.Env, goos, scope, name string) string {
	word := core.ShellWord(core.NoControls(name))
	if goos == "windows" && word != name {
		word = `"` + core.NoControls(name) + `"`
	}
	return claudeDirPrefix(env, goos) + "claude mcp remove --scope " + scope + " " + word
}
