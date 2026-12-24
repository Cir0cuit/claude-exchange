package install

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/core/ojson"
	"github.com/Cir0cuit/claude-exchange/internal/ours"
)

// hookEvents maps the settings.json hook event to the claude-exchange hook argument.
var hookEvents = []struct{ event, arg string }{
	{"SessionStart", "session-start"},
	{"SessionEnd", "session-end"},
}

const hookTimeout = "15"

// hookCommand builds the hook command line for the local binary. On Windows
// the path is written with forward slashes. A path without spaces or shell
// characters (the usual case) is written bare, which bash, cmd.exe and
// PowerShell all run; only an unusual path is quoted, which bash and cmd.exe
// accept but PowerShell would not.
func hookCommand(localBin, goos, arg string) string {
	if goos == "windows" {
		localBin = strings.ReplaceAll(localBin, `\`, "/")
	}
	if strings.ContainsAny(localBin, " \t\"'`$&|;<>()[]{}*?!#%^,=~") {
		localBin = `"` + localBin + `"`
	}
	return localBin + ` hook ` + arg
}

func hookEntry(command string) *ojson.Object {
	h := ojson.NewObject()
	h.Set("type", "command")
	h.Set("command", command)
	h.Set("timeout", json.Number(hookTimeout))
	entry := ojson.NewObject()
	entry.Set("hooks", []any{h})
	return entry
}

// stripOurs removes claude-exchange's hook commands from one event's entry list. An entry
// left without hooks is dropped. It returns the new list and the position
// (in the new list) of the first entry that held one of ours, or -1.
func stripOurs(entries []any, known []string) ([]any, int) {
	out := make([]any, 0, len(entries))
	first := -1
	for _, e := range entries {
		obj, ok := e.(*ojson.Object)
		if !ok {
			out = append(out, e)
			continue
		}
		hooks, isArr := obj.Get("hooks")
		list, _ := hooks.([]any)
		if !isArr || list == nil {
			out = append(out, e)
			continue
		}
		kept := make([]any, 0, len(list))
		removed := false
		for _, h := range list {
			if ho, ok := h.(*ojson.Object); ok && ours.HookCommand(ho.String("command"), known...) {
				removed = true
				continue
			}
			kept = append(kept, h)
		}
		if !removed {
			out = append(out, e)
			continue
		}
		if first < 0 {
			first = len(out)
		}
		if len(kept) > 0 {
			obj.Set("hooks", kept)
			out = append(out, obj)
		}
	}
	return out, first
}

// editHooks removes every claude-exchange hook from settings and, when localBin is not
// empty, adds the two entries for it. Our entry replaces the first old one
// in place; otherwise it is appended. Event lists and the hooks object that
// become empty only because ours were removed are deleted, so uninstall
// restores what was there before install.
func editHooks(settings *ojson.Object, localBin, goos string, known []string) error {
	v, present := settings.Get("hooks")
	if v == nil && localBin == "" {
		return nil
	}
	if v != nil {
		if _, ok := v.(*ojson.Object); !ok {
			return errors.New(`"hooks" in settings.json is not an object; fix it by hand, then run claude-exchange install again`)
		}
	}
	hooks, err := settings.Ensure("hooks")
	if err != nil {
		return err
	}
	lenBefore := hooks.Len()
	positions := map[string]int{}
	for _, event := range hooks.Keys() {
		val, _ := hooks.Get(event)
		list, ok := val.([]any)
		if !ok {
			continue
		}
		stripped, first := stripOurs(list, known)
		positions[event] = first
		if first >= 0 && len(stripped) == 0 {
			hooks.Delete(event)
			continue
		}
		hooks.Set(event, stripped)
	}
	if localBin != "" {
		for _, he := range hookEvents {
			entry := hookEntry(hookCommand(localBin, goos, he.arg))
			val, ok := hooks.Get(he.event)
			if ok && val != nil {
				if _, isArr := val.([]any); !isArr {
					return fmt.Errorf(`"hooks.%s" in settings.json is not a list; fix it by hand, then run claude-exchange install again`, he.event)
				}
			}
			list, _ := val.([]any)
			pos, had := positions[he.event]
			if !had || pos < 0 || pos > len(list) {
				pos = len(list)
			}
			list = append(list[:pos], append([]any{entry}, list[pos:]...)...)
			hooks.Set(he.event, list)
		}
	}
	// Drop the hooks object when removing ours emptied it.
	if hooks.Len() == 0 && (lenBefore > 0 || !present) {
		settings.Delete("hooks")
	}
	return nil
}

// settingsResult says what updateSettings did.
type settingsResult struct {
	Changed bool
	Backup  string // backup written this time, "" if none
}

// renameHooks gives our hooks the present name of the program where they have
// the former one, and changes nothing else about them. A former hook beside a
// present one for the same event is dropped.
func renameHooks(settings *ojson.Object, known []string) {
	hooks := settings.Object("hooks")
	for _, he := range hookEvents {
		list := hooks.Array(he.event)
		present := map[string]bool{}
		for _, e := range list {
			entry, _ := e.(*ojson.Object)
			for _, h := range entry.Array("hooks") {
				if ho, ok := h.(*ojson.Object); ok {
					present[ho.String("command")] = true
				}
			}
		}
		var out []any
		for _, e := range list {
			entry, _ := e.(*ojson.Object)
			var kept []any
			dropped := false
			for _, h := range entry.Array("hooks") {
				if ho, ok := h.(*ojson.Object); ok {
					if cmd, ok := ours.Renamed(ho.String("command"), "hook "+he.arg, known...); ok {
						if present[cmd] {
							dropped = true
							continue
						}
						ho.Set("command", cmd)
					}
				}
				kept = append(kept, h)
			}
			if dropped {
				if len(kept) == 0 {
					continue
				}
				entry.Set("hooks", kept)
			}
			out = append(out, e)
		}
		if len(out) != len(list) {
			hooks.Set(he.event, out)
		}
	}
}

// formerTools are the MCP tools of the versions before 1.4.0, which had
// formerToolPrefix in front.
var formerTools = []string{"status", "sync", "diff", "decide", "search", "sessions", "transcript", "remember", "tools", "tool_save", "handoff", "inbox"}

const (
	formerToolRule = "mcp__" + ours.FormerName + "__exchange_"
	toolRule       = "mcp__" + ours.Name + "__"
)

// renameRule returns a permission rule for a tool of ours under its present
// name. wholeServer says that the server with our former name is ours, so
// that a rule for all of its tools is about them too.
func renameRule(rule string, wholeServer bool) string {
	if tool, ok := strings.CutPrefix(rule, formerToolRule); ok {
		name, _, _ := strings.Cut(tool, "(")
		if slices.Contains(formerTools, name) || (wholeServer && strings.Contains(name, "*")) {
			return toolRule + tool
		}
	}
	if wholeServer {
		switch rule {
		case "mcp__" + ours.FormerName:
			return "mcp__" + ours.Name
		case "mcp__" + ours.FormerName + "__*":
			return toolRule + "*"
		}
	}
	return rule
}

// renamePermissions applies renameRule to the permission lists, each rule at
// its place. A rule that is in the list already is not repeated.
func renamePermissions(settings *ojson.Object, wholeServer bool) {
	permissions := settings.Object("permissions")
	for _, name := range permissions.Keys() {
		list := permissions.Array(name)
		var out []any
		changed := false
		for _, v := range list {
			if rule, ok := v.(string); ok {
				if present := renameRule(rule, wholeServer); present != rule {
					changed = true
					if slices.Contains(list, any(present)) || slices.Contains(out, any(present)) {
						continue
					}
					v = present
				}
			}
			out = append(out, v)
		}
		if changed {
			permissions.Set(name, out)
		}
	}
}

// updateSettings applies editHooks to <claude dir>/settings.json. With
// localBin == "" our hooks are removed. known are the paths of our program on
// this host, besides localBin. The file is written only when its
// content changes, after a once-per-day backup.
func updateSettings(path, localBin, goos string, now time.Time, dryRun bool, known ...string) (settingsResult, error) {
	return editSettings(path, now, dryRun, localBin != "", func(settings *ojson.Object) error {
		return editHooks(settings, localBin, goos, append([]string{localBin}, known...))
	})
}

// editSettings changes the settings file path with edit, as updateSettings
// says. A file that does not exist is only made with create.
func editSettings(path string, now time.Time, dryRun, create bool, edit func(*ojson.Object) error) (settingsResult, error) {
	var res settingsResult
	// A settings.json that is a link (into a dotfiles repository) is edited
	// where it points, so the link stays a link; the backup stays next to
	// the link, out of the repository.
	link := path
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	}
	orig, err := core.ReadFileShared(path)
	exists := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return res, fmt.Errorf("cannot read %s: %w", path, err)
	}
	if !exists && !create {
		return res, nil
	}
	settings := ojson.NewObject()
	if exists && len(bytes.TrimSpace(orig)) > 0 {
		settings, err = ojson.ParseObject(orig)
		if err != nil {
			return res, fmt.Errorf("%s cannot be read as JSON (%v); fix it by hand, then run claude-exchange install again", path, err)
		}
	}
	before, err := ojson.ParseObject(mustMarshal(settings))
	if err != nil {
		return res, err
	}
	if err := edit(settings); err != nil {
		return res, fmt.Errorf("cannot edit %s: %w", path, err)
	}
	if exists && ojson.Equal(before, settings) {
		return res, nil
	}
	res.Changed = true
	if dryRun {
		return res, nil
	}
	out, err := ojson.Marshal(settings)
	if err != nil {
		return res, fmt.Errorf("cannot encode %s: %w", path, err)
	}
	// Keep the file's own ending: Claude Code writes no final newline in
	// some files.
	if exists && len(orig) > 0 && !bytes.HasSuffix(orig, []byte("\n")) {
		out = bytes.TrimSuffix(out, []byte("\n"))
	}
	perm := os.FileMode(0o644)
	if exists {
		if st, err := os.Stat(path); err == nil {
			perm = st.Mode().Perm()
		}
		backup := link + ".bak-exchange-" + now.Format("20060102")
		if !core.Exists(backup) {
			if err := core.AtomicWrite(backup, orig, perm); err != nil {
				return res, fmt.Errorf("cannot back up %s: %w", path, err)
			}
			res.Backup = backup
		}
	}
	if err := core.AtomicWrite(path, out, perm); err != nil {
		return res, err
	}
	return res, nil
}

func mustMarshal(v any) []byte {
	data, err := ojson.MarshalCompact(v)
	if err != nil {
		return []byte("{}")
	}
	return data
}

// hooksInstalled reports which of our two hook entries settings.json holds
// with exactly the expected command, for doctor.
func hooksInstalled(claudeDir, localBin, goos string) (map[string]bool, error) {
	found := map[string]bool{}
	data, err := core.ReadFileShared(filepath.Join(claudeDir, "settings.json"))
	if err != nil {
		return found, err
	}
	settings, err := ojson.ParseObject(data)
	if err != nil {
		return found, err
	}
	hooks := settings.Object("hooks")
	for _, he := range hookEvents {
		want := hookCommand(localBin, goos, he.arg)
		// Earlier versions always quoted the path; that form still works.
		bare := strings.Trim(strings.TrimSuffix(want, " hook "+he.arg), `"`)
		legacy := `"` + bare + `" hook ` + he.arg
		for _, e := range hooks.Array(he.event) {
			obj, _ := e.(*ojson.Object)
			for _, h := range obj.Array("hooks") {
				if ho, ok := h.(*ojson.Object); ok && (ho.String("command") == want || ho.String("command") == legacy) {
					found[he.event] = true
				}
			}
		}
	}
	return found, nil
}
