package install

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/core/ojson"
	"github.com/Cir0cuit/claude-exchange/internal/ours"
	"github.com/Cir0cuit/claude-exchange/skill"
)

// A host that ran a version from before 1.4.0 updates itself like any other:
// the program of this version arrives under the former name. Migrate then
// moves the host to the present names (DESIGN §10).

// formerProgramStays is how long the former program is kept after the last
// thing was moved: sessions that were open have its path in their hooks and
// as their MCP server.
const formerProgramStays = 7 * 24 * time.Hour

const (
	namesLock   = "names"
	namesFile   = "names.json"
	formerSkill = "former-skill" // in the state dir
)

// namesRecord is <state dir>/names.json. It is there from the start of a move
// until the former program is gone and the user was told.
type namesRecord struct {
	Moved time.Time `json:"moved"`          // when something was moved last
	Left  []string  `json:"left,omitempty"` // what could not be moved, and what to do
	Told  bool      `json:"told"`           // a session start named the new names
	// Server is true once the MCP entry with the former name was seen to be
	// ours. After it is gone, nothing else proves whom the rules for all of
	// its tools are about.
	Server bool `json:"server,omitempty"`
	// ByHand is what only the user can change.
	ByHand []string `json:"by_hand,omitempty"`
}

func namesPath(env *core.Env) string { return filepath.Join(env.StateDir, namesFile) }

func readNames(env *core.Env) (rec namesRecord, exists bool) {
	data, err := core.ReadFile(namesPath(env))
	if err != nil {
		return rec, false
	}
	if json.Unmarshal(data, &rec) != nil {
		rec = namesRecord{}
	}
	return rec, true
}

// save writes the record. A session start may have told the names meanwhile.
func (rec *namesRecord) save(env *core.Env) error {
	if latest, ok := readNames(env); ok {
		rec.Told = rec.Told || latest.Told
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return core.AtomicWrite(namesPath(env), append(data, '\n'), 0o644)
}

// Migrate moves what an earlier version installed on this host to the present
// names: program, hooks, permission rules, units or scheduled task, skill and
// MCP server. Each part is moved only when the old one is ours, and nothing
// old goes before the new one is in place. What fails is tried again by the
// next call. It returns lines for the report of the sync, none when there was
// nothing to do. Only the installed program does this, and not while the
// exchange holds a version with the former names.
func Migrate(env *core.Env) []string {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	return (&installer{w: io.Discard, env: env, run: ExecRunner, exe: exe, goos: runtime.GOOS}).migrate()
}

// mover carries one run of Migrate.
type mover struct {
	*installer
	rec                *namesRecord
	done, left, byHand []string
}

func (m *mover) moved(format string, args ...any) {
	m.done = append(m.done, "Moved to the present names: "+fmt.Sprintf(format, args...)+".")
}
func (m *mover) keep(format string, args ...any) {
	m.left = append(m.left, fmt.Sprintf(format, args...))
}

func (in *installer) migrate() []string {
	env := in.env
	former := env.Successor(in.exe) != ""
	if !former && !isSameFile(in.exe, env.LocalBin) && !isSameFile(in.exe, env.LocalBinW) {
		return nil
	}
	if ShareHasFormerNames(env) {
		return nil
	}
	unlock, err := core.Lock(env.StateDir, namesLock)
	if err != nil {
		return nil // another sync is at it
	}
	defer unlock()

	rec, recorded := readNames(env)
	if !recorded && !slices.ContainsFunc(env.FormerBins, core.Exists) {
		return nil // nothing here has the former names
	}
	if former && !core.Exists(env.LocalBin) {
		rec, recorded = namesRecord{}, true
		if err := rec.save(env); err != nil {
			return []string{fmt.Sprintf("Not moved to the present names: %v", err)}
		}
	}
	before := rec
	m := &mover{installer: in, rec: &rec}
	for _, part := range m.parts() {
		if !part() {
			break
		}
	}

	hasFormer := m.hasFormer()
	now := env.Now()
	if len(m.done) > 0 || rec.Moved.IsZero() || rec.Moved.After(now) {
		rec.Moved = now.UTC()
	}
	rec.Left, rec.ByHand = m.left, m.byHand
	if hasFormer && len(m.left) == 0 && now.Sub(rec.Moved) >= formerProgramStays {
		m.dropFormer()
		hasFormer = m.hasFormer()
	}
	if latest, ok := readNames(env); ok { // a session start may have told it meanwhile
		rec.Told = rec.Told || latest.Told
	}
	switch {
	case !hasFormer && len(rec.Left)+len(rec.ByHand) == 0 && rec.Told:
		_ = os.Remove(namesPath(env))
	case !recorded || rec.Server != before.Server || !rec.Moved.Equal(before.Moved) || !slices.Equal(rec.Left, before.Left) || !slices.Equal(rec.ByHand, before.ByHand):
		if err := rec.save(env); err != nil {
			m.keep("%v", err)
		}
	}

	lines := m.done
	for _, l := range m.left {
		lines = append(lines, "Still under the former name: "+l)
	}
	for _, l := range append(m.byHand, formerVars()...) {
		lines = append(lines, "Change by hand: "+l)
	}
	return lines
}

// parts are the steps of a move in their order. A step returns false when
// nothing after it can be done.
func (m *mover) parts() []func() bool {
	part := func(f func()) func() bool { return func() bool { f(); return true } }
	return []func() bool{
		m.moveProgram,
		part(m.moveHooks),
		part(m.moveScheduler),
		part(m.moveSkill),
		part(m.moveSkillSettings),
		part(m.moveServer),
		part(m.findUses),
	}
}

func isSameFile(a, b string) bool {
	sa, err1 := os.Stat(a)
	sb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(sa, sb)
}

// runsAs reports whether the program at path starts and is one with the
// present names.
func (m *mover) runsAs(path string) error {
	out, err := m.run(path, "version")
	if err != nil {
		return err
	}
	if !strings.HasPrefix(out, programName+" ") {
		return fmt.Errorf("%s is not claude-exchange: it answers %q", path, core.Truncate(firstLine(out), 80))
	}
	return nil
}

// moveProgram puts this program, which runs under its former name, in its
// present place. When it runs from there, that is done.
func (m *mover) moveProgram() bool {
	bin := m.env.LocalBin
	if m.env.Successor(m.exe) == "" {
		return true
	}
	existed := core.Exists(bin)
	if existed && m.runsAs(bin) == nil {
		return true
	}
	_, err := replaceBinary(m.env.FormerBins[0], bin, m.goos)
	if err == nil {
		if err = m.runsAs(bin); err != nil {
			_ = os.Remove(bin) // or the former program would hand over to it
		}
	}
	if err != nil {
		m.keep("the program: %v", err)
		return false
	}
	if !existed {
		m.moved("the program is %s", bin)
	}
	return true
}

// moveHooks changes the program in our hooks and in the permission rules for
// commands that run it.
func (m *mover) moveHooks() {
	changed, err := m.editUserSettings(func(s *ojson.Object) {
		renameHooks(s, m.env.FormerBins)
		presentProgramRules(s, m.env.FormerBins)
	})
	if err != nil {
		m.keep("the hooks: %v", err)
	}
	for _, path := range changed {
		m.moved("the program in the hooks and permission rules of %s", path)
	}
}

// findUses keeps the former program for as long as something of the user runs
// it.
func (m *mover) findUses() {
	for _, u := range m.uses() {
		m.keep("the program %s: %s runs it; write %s there", m.env.FormerBins[0], u, m.env.LocalBin)
	}
}

func (m *mover) moveScheduler() {
	if m.goos == "windows" {
		m.moveTask()
	} else {
		m.moveUnits()
	}
}

// moveUnits changes the program in our services and leaves the rest of them,
// and whether they are enabled, as it is.
func (m *mover) moveUnits() {
	dir := systemdUnitDir(m.env)
	type unit struct{ path, old string }
	var changed []unit
	restore := func() {
		for _, u := range changed {
			_ = core.AtomicWrite(u.path, []byte(u.old), 0o644)
		}
	}
	for _, name := range unitOrder {
		path := filepath.Join(dir, name)
		if unitState(path, m.env) != mine {
			continue
		}
		data, err := core.ReadFile(path)
		if err != nil {
			continue
		}
		text := renameUnit(string(data), m.env.FormerBins)
		if text == string(data) {
			continue
		}
		if len(changed) == 0 {
			if _, err := m.run("systemctl", "--user", "show-environment"); err != nil {
				m.keep("the units in %s: systemd user services do not answer", dir)
				return
			}
		}
		if err := core.AtomicWrite(path, []byte(text), 0o644); err != nil {
			restore()
			m.keep("the units: %v", err)
			return
		}
		changed = append(changed, unit{path, string(data)})
	}
	if len(changed) == 0 {
		return
	}
	// Until systemd has read them again it runs the former program, so units
	// that it did not read count as not moved.
	if _, err := m.run("systemctl", "--user", "daemon-reload"); err != nil {
		restore()
		m.keep("the units: %v", err)
		return
	}
	m.moved("the units in %s", dir)
}

func renameUnit(text string, known []string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		key, value, ok := strings.Cut(line, "=")
		if k := strings.TrimSpace(key); !ok || (k != "ExecStart" && k != "ExecStop") {
			continue
		}
		if present, ok := ours.Renamed(value, "sync --quiet", known...); ok {
			lines[i] = key + "=" + present
		}
	}
	return strings.Join(lines, "\n")
}

// moveTask lets our scheduled task run the present windowless program. The
// task is made again as install makes it; one that is switched off stays off.
func (m *mover) moveTask() {
	formerW := m.env.FormerBins[len(m.env.FormerBins)-1]
	if !core.Exists(formerW) {
		return // nothing for a task to run, and no need to ask on every sync
	}
	if !core.Exists(m.env.LocalBinW) {
		if err := m.placeTwin(formerW); err != nil {
			m.keep("the windowless program: %v", err)
			return
		}
	}
	task, err := m.run("schtasks", schtasksQueryXMLArgs()...)
	if err != nil || taskOwner(task, m.env) != mine {
		return
	}
	if !slices.ContainsFunc(taskCommands(task), func(c string) bool {
		_, former := ours.RenamedProgram(c, m.env.FormerBins...)
		return former
	}) {
		return
	}
	if err := m.placeTwin(formerW); err != nil {
		m.keep("the scheduled task %s: %v", taskName, err)
		return
	}
	xmlPath := filepath.Join(m.env.StateDir, "schtask.xml")
	defer os.Remove(xmlPath)
	err = core.AtomicWrite(xmlPath, taskXML(m.env.LocalBinW, m.env.Now(), m.env.HasRemote()), 0o644)
	if err == nil {
		_, err = m.run("schtasks", schtasksCreateArgs(xmlPath)...)
	}
	if err == nil && taskIsOff(task) {
		_, err = m.run("schtasks", "/Change", "/TN", taskName, "/DISABLE")
	}
	if err != nil {
		m.keep("the scheduled task %s: %v", taskName, err)
		return
	}
	m.moved("the scheduled task %s", taskName)
}

// placeTwin puts the windowless program in its present place. The former one
// can still be of the version before, when the update stopped between the two
// programs; then the one on the exchange is taken.
func (m *mover) placeTwin(former string) error {
	bin := m.env.LocalBinW
	if m.runsAs(bin) == nil {
		return nil
	}
	var last error
	for _, src := range []string{shareBinary(m.env.ShareRoot, programNameW, "windows", runtime.GOARCH), former} {
		if !core.Exists(src) {
			continue
		}
		if _, last = replaceBinary(src, bin, m.goos); last == nil {
			if last = m.runsAs(bin); last == nil {
				return nil
			}
			_ = os.Remove(bin)
		}
	}
	if last == nil {
		last = errors.New("there is no windowless program to install")
	}
	return last
}

func (m *mover) moveSkill() {
	former, dir := formerSkillDir(m.env), skillDir(m.env)
	if skillState(former) != mine {
		return
	}
	switch skillState(dir) {
	case foreign:
		m.keep("the skill: %s is not the skill of claude-exchange; rename or move that folder", dir)
		return
	case absent:
		if _, err := syncFS(skill.Exchange(), "this program", dir, false); err != nil {
			m.keep("the skill: %v", err)
			return
		}
	}
	to, err := setAside(former, m.env.StateDir)
	if err != nil {
		m.keep("the skill: %v", err)
		return
	}
	m.moved("the skill is /%s; the folder %s is now %s", ours.Name, former, to)
}

// moveSkillSettings changes the name of the skill in the settings, so that one
// that is denied or switched off stays that.
func (m *mover) moveSkillSettings() {
	if !m.skillMoved() {
		return
	}
	changed, err := m.editUserSettings(presentSkill)
	if err != nil {
		m.keep("the settings about the skill: %v", err)
	}
	for _, path := range changed {
		m.moved("the skill in the settings of %s", path)
	}
}

// setAside moves the skill folder dir into the state dir and returns where it
// is now. Nobody can tell whether the user changed something in it, so it is
// not deleted.
func setAside(dir, stateDir string) (string, error) {
	to := filepath.Join(stateDir, formerSkill)
	for i := 2; core.Exists(to); i++ {
		to = filepath.Join(stateDir, fmt.Sprintf("%s-%d", formerSkill, i))
	}
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return "", err
	}
	if os.Rename(dir, to) == nil {
		return to, nil
	}
	// The state dir is on another file system.
	part := filepath.Join(stateDir, "."+formerSkill+".tmp")
	_ = os.RemoveAll(part)
	if err := os.CopyFS(part, os.DirFS(dir)); err != nil {
		return "", fmt.Errorf("cannot copy %s: %w", dir, err)
	}
	if err := os.Rename(part, to); err != nil {
		return "", err
	}
	return to, os.RemoveAll(dir)
}

// ownerIn says whose the MCP server name is in all of the lists: another
// one's when it is that in any of them.
func ownerIn(name string, env *core.Env, lists ...*ojson.Object) owner {
	out := absent
	for _, l := range lists {
		switch state, _ := serverState(l, name, env); state {
		case foreign:
			return foreign
		case mine:
			out = mine
		}
	}
	return out
}

// moveServer registers our MCP server under its present name, with what else
// the user put into the entry, and then removes the former one. The permission
// rules for its tools have both names meanwhile, and the present ones only when
// the former entry is gone.
func (m *mover) moveServer() {
	path := claudeCLIJSON(m.env)
	servers, err := readServers(path)
	read := servers // the file the sessions of this Claude dir read
	if err == nil && !samePath(path, m.env.ClaudeJSON) {
		read, err = readServers(m.env.ClaudeJSON)
	}
	if err != nil {
		m.keep("the MCP server: %v", err)
		return
	}
	present := ownerIn(mcpName, m.env, servers, read)
	switch ownerIn(formerMCPName, m.env, servers, read) {
	case foreign:
		return // the rules are about that server
	case mine:
		if !m.rec.Server {
			m.rec.Server = true
			if err := m.rec.save(m.env); err != nil {
				m.keep("the MCP server: %v", err)
				return
			}
		}
		added, err := m.editUserSettings(func(s *ojson.Object) { bothRules(s, present != foreign) })
		if err != nil {
			m.keep("the MCP server, because of its permission rules: %v", err)
			return
		}
		if !m.replaceServer(path, servers) {
			if len(added) > 0 {
				m.done = append(m.done, "Added permission rules with the present names of the MCP tools to "+strings.Join(added, " and ")+".")
			}
			return
		}
		present = mine
	}
	if present != mine {
		return // no server has the present names
	}
	changed, err := m.editUserSettings(func(s *ojson.Object) { presentRules(s, m.rec.Server) })
	if err != nil {
		m.keep("the permission rules: %v", err)
	}
	for _, p := range changed {
		m.moved("the permission rules in %s", p)
	}
	if m.rec.Server {
		for _, l := range m.serverLists() {
			m.byHand = append(m.byHand, fmt.Sprintf("%s names the MCP server %q, which is %q now; add the present name there", l, formerMCPName, mcpName))
		}
	}
}

// replaceServer registers our server under its present name in path, whose
// entries are servers, and removes the former entry. It reports whether that is
// done.
func (m *mover) replaceServer(path string, servers *ojson.Object) bool {
	if state, _ := serverState(servers, formerMCPName, m.env); state != mine {
		m.keep("the MCP server: %s", claudeJSONMismatch(m.env))
		return false
	}
	add := mcpAddArgs(m.env.LocalBin)
	def := servers.Object(formerMCPName)
	def.Set("command", m.env.LocalBin)
	if vars := def.Object("env"); vars != nil {
		def.Set("env", renameKeys(vars, func(key string) string {
			if present, ok := core.PresentVar(key); ok {
				return present
			}
			return key
		}))
	}
	if text, err := ojson.MarshalCompact(def); err == nil {
		add[len(add)-1] = string(text)
	}
	state, current := serverState(servers, mcpName, m.env)
	claude := findClaude(m.env.Home)
	switch {
	case state == foreign:
		m.keep("the MCP server: another one is registered as %q; %s", mcpName, foreignMCPFix(m.env, m.goos))
		return false
	case claude == "":
		remove := manualMCPRemove(m.env, m.goos, formerMCPName)
		if !current {
			remove = m.manualAdd(add) + " and then: " + remove
		}
		m.keep("the MCP server: the claude command was not found; run: %s", remove)
		return false
	}
	run := m.claudeRunner()
	if !current {
		if state == mine { // with an earlier path; add-json replaces nothing
			if _, err := run(claude, mcpRemoveArgs(mcpName)...); err != nil {
				m.keep("the MCP server: %v", err)
				return false
			}
		}
		_, err := run(claude, add...)
		if err == nil {
			servers, err = readServers(path)
			if _, current = serverState(servers, mcpName, m.env); err == nil && !current {
				err = fmt.Errorf("the claude command did not register it in %s", path)
			}
		}
		if err != nil {
			m.keep("the MCP server: %v; run it by hand: %s", err, m.manualAdd(add))
			return false
		}
	}
	if _, err := run(claude, mcpRemoveArgs(formerMCPName)...); err != nil {
		m.keep("the MCP server: %v; remove the former entry by hand: %s", err, manualMCPRemove(m.env, m.goos, formerMCPName))
		return false
	}
	m.moved("the MCP server is %q", mcpName)
	return true
}

// manualAdd is the command for the user that registers the server with args.
func (m *mover) manualAdd(args []string) string {
	if m.goos == "windows" {
		return oneLine(manualMCPCommand(m.env, m.goos))
	}
	return claudeDirPrefix(m.env, m.goos) + manualCommand(args)
}

// hasFormer reports whether there is still a file of the former program. On
// Windows that can be a copy that an update moved aside while it ran.
func (m *mover) hasFormer() bool {
	return slices.ContainsFunc(m.env.FormerBins, func(bin string) bool {
		olds, _ := filepath.Glob(globQuote(bin) + ".*old")
		return core.Exists(bin) || (m.goos == "windows" && len(olds) > 0)
	})
}

// dropFormer deletes the former program. What is still there, because a
// program that runs cannot be deleted on Windows, goes at a later sync.
func (m *mover) dropFormer() {
	if m.goos != "windows" {
		// A run that was stopped after it wrote the units has not told
		// systemd, which would go on starting the former program.
		dir := systemdUnitDir(m.env)
		if unitState(filepath.Join(dir, unitSync), m.env) == mine || unitState(filepath.Join(dir, unitFinal), m.env) == mine {
			if _, err := m.run("systemctl", "--user", "daemon-reload"); err != nil {
				return
			}
		}
	}
	for _, bin := range m.env.FormerBins {
		if m.goos == "windows" {
			removeOldCopies(bin)
		}
		_ = os.Remove(bin)
	}
	if !m.hasFormer() {
		m.done = append(m.done, "Deleted the program with the former name.")
	}
}

// namesLine is what one session start says about the present names after a
// move, "" when there is nothing to say. Only a session that has just started
// has the present MCP server.
func namesLine(env *core.Env, source string) string {
	if source != "startup" && source != "resume" {
		return ""
	}
	rec, exists := readNames(env)
	if !exists || rec.Told || rec.Moved.IsZero() || !core.Exists(env.LocalBin) {
		return ""
	}
	rec.Told = true
	if rec.save(env) != nil {
		return "" // it would be said at every start
	}
	line := fmt.Sprintf("[claude-exchange] An update changed the names; tell the user once. The program cx is now %s, the skill /%s is /%s, "+
		"the MCP server %s is %s, and its tools lost the prefix exchange_ (exchange_status is status).",
		core.ShellWord(env.LocalBin), ours.FormerName, ours.Name, formerMCPName, mcpName)
	if len(env.FormerBins) > 0 && core.Exists(env.FormerBins[0]) {
		if len(rec.Left) == 0 {
			line += fmt.Sprintf(" The former path works until %s.", core.FormatTime(rec.Moved.Add(formerProgramStays)))
		} else {
			line += " The former path still works."
		}
	}
	if len(rec.Left) > 0 {
		line += " Not moved yet, tried again at every sync: " + strings.Join(rec.Left, "; ") + "."
	}
	if byHand := append(rec.ByHand, formerVars()...); len(byHand) > 0 {
		line += " To change by hand: " + strings.Join(byHand, "; ") + "."
	}
	return core.Truncate(oneLine(line), 2000)
}
