package install

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/core/ojson"
	"github.com/Cir0cuit/claude-exchange/internal/ours"
)

// What the user's settings say about our tools, under the names from before
// 1.4.0 and the present ones (DESIGN §10, Former names).

// formerTools are the MCP tools of the versions before 1.4.0, which had
// exchange_ in front.
var formerTools = []string{"status", "sync", "diff", "decide", "search", "sessions", "transcript", "remember", "tools", "tool_save", "handoff", "inbox"}

const (
	formerServerRule = "mcp__" + ours.FormerName
	serverRule       = "mcp__" + ours.Name
)

// formerRule takes a permission rule about our tools under the former server
// name apart: rest is what follows the name of the server, with the present
// name of the tool. The names that began with exchange_ are ours for sure; the
// short ones, which the present program has also while it runs under the former
// server name, and the rules for all tools of the server are it only when that
// server is ours.
func formerRule(rule string, serverIsOurs bool) (rest string, ok bool) {
	after, ok := strings.CutPrefix(rule, formerServerRule)
	if !ok {
		return "", false
	}
	if after == "" {
		return "", serverIsOurs
	}
	tool, ok := strings.CutPrefix(after, "__")
	if !ok {
		return "", false // another server
	}
	tool, former := strings.CutPrefix(tool, "exchange_")
	name, _, _ := strings.Cut(tool, "(")
	if slices.Contains(formerTools, name) {
		return "__" + tool, former || serverIsOurs
	}
	return "__" + tool, serverIsOurs && strings.Contains(name, "*")
}

// presentRules gives the permission rules about our tools their present names.
func presentRules(settings *ojson.Object, serverIsOurs bool) {
	eachRule(settings, func(rule string) []string {
		if rest, ok := formerRule(rule, serverIsOurs); ok {
			return []string{serverRule + rest}
		}
		return []string{rule}
	})
}

// bothRules puts the present names of our tools beside the former ones, for as
// long as our server can have either name: the short ones under the former
// server name and, unless another server has it, those under the present name.
// So a tool that is denied stays denied whatever else goes wrong.
func bothRules(settings *ojson.Object, presentIsFree bool) {
	eachRule(settings, func(rule string) []string {
		out := []string{rule}
		if rest, ok := formerRule(rule, true); ok {
			if short := formerServerRule + rest; short != rule {
				out = append(out, short)
			}
			if presentIsFree {
				out = append(out, serverRule+rest)
			}
		}
		return out
	})
}

// eachRule replaces every rule in the permission lists, at its place, by what
// change makes of it. A rule that is in the list already is not repeated.
func eachRule(settings *ojson.Object, change func(rule string) []string) {
	permissions := settings.Object("permissions")
	for _, name := range permissions.Keys() {
		list := permissions.Array(name)
		if list == nil {
			continue
		}
		out := make([]any, 0, len(list))
		for _, v := range list {
			rule, ok := v.(string)
			if !ok {
				out = append(out, v)
				continue
			}
			for _, r := range change(rule) {
				if r == rule || !(slices.Contains(list, any(r)) || slices.Contains(out, any(r))) {
					out = append(out, r)
				}
			}
		}
		permissions.Set(name, out)
	}
}

// userSettings are the settings files of the user that this program changes.
func (in *installer) userSettings() []string {
	return []string{filepath.Join(in.env.ClaudeDir, "settings.json"), filepath.Join(in.env.ClaudeDir, "settings.local.json")}
}

// editUserSettings applies edit to each of them that exists, and returns those
// that changed.
func (in *installer) editUserSettings(edit func(*ojson.Object)) (changed []string, err error) {
	for _, path := range in.userSettings() {
		res, e := editSettings(path, in.env.Now(), in.opts.DryRun, false, func(s *ojson.Object) error {
			edit(s)
			return nil
		})
		if res.Changed && e == nil {
			changed = append(changed, path)
		}
		if err == nil {
			err = e
		}
	}
	return changed, err
}

// presentProgramRules gives the program its present name in the permission
// rules for a command that runs it.
func presentProgramRules(settings *ojson.Object, known []string) {
	eachRule(settings, func(rule string) []string {
		for _, tool := range []string{"Bash(", "PowerShell("} {
			line, ok := strings.CutPrefix(rule, tool)
			if !ok {
				continue
			}
			program, quoted := strings.CutPrefix(line, `"`)
			if quoted {
				program, _, _ = strings.Cut(program, `"`)
			} else {
				program = strings.TrimSuffix(program, ")")
				program, _, _ = strings.Cut(program, " ")
				program = strings.TrimSuffix(strings.TrimSuffix(program, "*"), ":")
			}
			if present, ok := ours.RenamedProgram(program, known...); ok {
				return []string{strings.Replace(rule, program, present, 1)}
			}
		}
		return []string{rule}
	})
}

// uses names the settings that have the path of the former program in them, and
// the files. Those of the user are not changed: a script or a command line can
// need more than another path.
func (in *installer) uses() []string {
	var out []string
	look := func(path string, find func(root *ojson.Object) []string) {
		data, err := core.ReadFileShared(path)
		if err != nil {
			return
		}
		root, err := ojson.ParseObject(data)
		if err != nil {
			return
		}
		if places := find(root); len(places) > 0 {
			out = append(out, strings.Join(places, ", ")+" in "+path)
		}
	}
	// below names the members of o that have it.
	below := func(o *ojson.Object, prefix string, except ...string) (places []string) {
		for _, key := range o.Keys() {
			if v, _ := o.Get(key); !slices.Contains(except, key) && namesFormerProgram(v) {
				places = append(places, prefix+key)
			}
		}
		return places
	}
	for _, path := range in.userSettings() {
		look(path, func(root *ojson.Object) []string {
			// A permission rule does not need the program.
			return append(below(root, "", "permissions", "hooks"), below(root.Object("hooks"), "hooks.")...)
		})
	}
	look(in.env.ClaudeJSON, func(root *ojson.Object) []string {
		places := below(root.Object("mcpServers"), "mcpServers.", formerMCPName)
		projects := root.Object("projects")
		for _, p := range projects.Keys() {
			places = append(places, below(projects.Object(p).Object("mcpServers"), "projects."+p+".mcpServers.")...)
		}
		return places
	})
	return out
}

func namesFormerProgram(v any) bool {
	switch v := v.(type) {
	case string:
		return ours.NamesFormerProgram(v)
	case []any:
		return slices.ContainsFunc(v, namesFormerProgram)
	case *ojson.Object:
		return slices.ContainsFunc(v.Keys(), func(key string) bool {
			e, _ := v.Get(key)
			return namesFormerProgram(e)
		})
	}
	return false
}

// presentSkill gives our skill its present name in the permission rules and in
// skillOverrides.
func presentSkill(settings *ojson.Object) {
	eachRule(settings, func(rule string) []string {
		if rest, ok := strings.CutPrefix(rule, "Skill("+ours.FormerName); ok && rest != "" && strings.ContainsRune("): ", rune(rest[0])) {
			return []string{"Skill(" + ours.Name + rest}
		}
		return []string{rule}
	})
	if o := settings.Object("skillOverrides"); o.Has(ours.FormerName) {
		settings.Set("skillOverrides", renameKeys(o, func(key string) string {
			if key == ours.FormerName {
				return ours.Name
			}
			return key
		}))
	}
}

// renameKeys is o with other names for its members, in the same order. A name
// that o has already keeps its value.
func renameKeys(o *ojson.Object, name func(string) string) *ojson.Object {
	out := ojson.NewObject()
	for _, key := range o.Keys() {
		if to := name(key); to == key || !(o.Has(to) || out.Has(to)) {
			v, _ := o.Get(key)
			out.Set(to, v)
		}
	}
	return out
}

// skillMoved reports whether our skill has its present name now and the folder
// with the former one was ours: it is in the state dir since.
func (in *installer) skillMoved() bool {
	if skillState(skillDir(in.env)) != mine || skillState(formerSkillDir(in.env)) != absent {
		return false
	}
	kept, _ := filepath.Glob(filepath.Join(globQuote(in.env.StateDir), formerSkill+"*"))
	return slices.ContainsFunc(kept, func(dir string) bool { return skillState(dir) == mine })
}

// serverLists names the lists of MCP servers and the matchers of hooks that have
// the former name of our server and not the present one, and their files. They are the user's or
// belong to Claude Code, which rewrites .claude.json while it runs, so they are
// not changed.
func (in *installer) serverLists() []string {
	names := func(list []any) bool {
		has := func(name string) bool {
			return slices.ContainsFunc(list, func(v any) bool {
				o, _ := v.(*ojson.Object)
				return v == any(name) || o.String("serverName") == name
			})
		}
		return has(formerMCPName) && !has(mcpName)
	}
	read := func(path string) *ojson.Object {
		data, err := core.ReadFileShared(path)
		if err != nil {
			return nil
		}
		root, _ := ojson.ParseObject(data)
		return root
	}
	var out []string
	for _, path := range in.userSettings() {
		root := read(path)
		for _, key := range []string{"allowedMcpServers", "deniedMcpServers"} {
			if names(root.Array(key)) {
				out = append(out, key+" in "+path)
			}
		}
		hooks := root.Object("hooks")
		for _, event := range hooks.Keys() {
			if slices.ContainsFunc(hooks.Array(event), func(v any) bool {
				o, _ := v.(*ojson.Object)
				m := o.String("matcher")
				return strings.Contains(m, formerServerRule+"__") && !strings.Contains(m, serverRule+"__")
			}) {
				out = append(out, "a matcher of hooks."+event+" in "+path)
			}
		}
	}
	projects := read(in.env.ClaudeJSON).Object("projects")
	for _, p := range projects.Keys() {
		for _, key := range []string{"enabledMcpServers", "disabledMcpServers"} {
			if names(projects.Object(p).Array(key)) {
				out = append(out, key+" of the project "+p+" in "+in.env.ClaudeJSON)
			}
		}
	}
	return out
}

// formerVars names the variables from before 1.4.0 that are set here and that
// no part of this version reads.
func formerVars() []string {
	var out []string
	for _, name := range core.FormerVars() {
		present, _ := core.PresentVar(name)
		out = append(out, fmt.Sprintf("the variable %s has no effect any more; it is %s now", name, present))
	}
	return out
}
