package app

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/bank"
	"github.com/Cir0cuit/claude-exchange/internal/core"
)

var kebabRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func checkKebab(what, name string) error {
	if !kebabRe.MatchString(name) || len(name) > 80 {
		return fmt.Errorf("%s %q must be kebab-case (lower-case letters, digits and single dashes, at most 80 characters), e.g. %q", what, name, core.KebabSlug(name))
	}
	return nil
}

// only refuses arguments that do not belong to the chosen action.
func only(a args, what string, allowed ...string) error {
	for k := range a {
		if !contains(allowed, k) {
			return fmt.Errorf("argument %q is not used with %s; it takes: %s", k, what, strings.Join(allowed, ", "))
		}
	}
	return nil
}

func runRemember(env *core.Env, a request) (string, error) {
	if a.has("forget") {
		if err := only(a.args, "forget", "forget"); err != nil {
			return "", err
		}
		name := a.str("forget")
		if err := core.ValidateName(name); err != nil {
			return "", err
		}
		if err := bank.Forget(env, name); err != nil {
			return "", err
		}
		return fmt.Sprintf("Forgot shared memory %q (moved to memory/.trash/; the index no longer lists it).\n", name), nil
	}
	for _, k := range []string{"name", "description", "body"} {
		if a.str(k) == "" {
			return "", fmt.Errorf("remember needs name, description and body (or forget=<name>); %s is missing", k)
		}
	}
	if err := checkKebab("name", a.str("name")); err != nil {
		return "", err
	}
	m, err := bank.Remember(env, bank.Memory{
		Name: a.str("name"), Description: a.str("description"), Type: a.str("type"), Body: a.raw("body"),
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Saved shared memory %q (%s, %s); every host's next session lists it in its memory index.\n", m.Name, m.Type, m.Path), nil
}

func runTools(env *core.Env, a request) (string, error) {
	q := a.str("query")
	list, err := bank.Tools(env, q)
	if err != nil {
		return "", err
	}
	if len(list) == 0 {
		if q == "" {
			return "No shared tools yet. Save what you build with tool_save.\n", nil
		}
		return fmt.Sprintf("No shared tool matches %q. Before building it, look with the search tool; save what you build with tool_save.\n", q), nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s:\n", plural(len(list), "shared tool", "shared tools"))
	for _, m := range list {
		b.WriteString(toolLines(m))
	}
	b.WriteString("Read tool.json and the files in the tool's dir before running it; check that its os list and deps fit this host.\n")
	return b.String(), nil
}

func toolLines(m bank.Manifest) string {
	var meta []string
	if m.Language != "" {
		meta = append(meta, m.Language)
	}
	if len(m.OS) > 0 {
		meta = append(meta, strings.Join(m.OS, ", "))
	}
	if m.Status != "" && m.Status != "reusable" {
		meta = append(meta, m.Status)
	}
	head := "- " + m.Name
	if len(meta) > 0 {
		head += " (" + strings.Join(meta, "; ") + ")"
	}
	lines := []string{head + " — " + oneLine(m.Description, 200), "  dir: " + m.Dir}
	if m.Run != "" {
		lines = append(lines, "  run: "+oneLine(m.Run, 200))
	} else if m.Entry != "" {
		lines = append(lines, "  entry: "+m.Entry)
	}
	var deps []string
	for _, d := range []struct {
		k string
		v []string
	}{{"python", m.Deps.Python}, {"npm", m.Deps.Npm}, {"programs", m.Deps.Programs}} {
		if len(d.v) > 0 {
			deps = append(deps, d.k+": "+strings.Join(d.v, ", "))
		}
	}
	if m.Interpreter != "" {
		deps = append([]string{"interpreter: " + m.Interpreter}, deps...)
	}
	if len(deps) > 0 {
		lines = append(lines, "  needs: "+strings.Join(deps, "; "))
	}
	if m.SideEffects != "" {
		lines = append(lines, "  side effects: "+oneLine(m.SideEffects, 200))
	}
	var tested []string
	for _, t := range m.TestedOn {
		tested = append(tested, t.Host+" "+t.Date)
	}
	origin := m.OriginHost
	if origin == "" {
		origin = "unknown"
	}
	tl := "  from " + origin
	if m.Updated != "" {
		tl += ", updated " + m.Updated
	}
	if len(tested) > 0 {
		tl += "; tested on " + strings.Join(tested, ", ")
	}
	lines = append(lines, tl)
	if m.Notes != "" {
		lines = append(lines, "  notes: "+oneLine(m.Notes, 300))
	}
	return strings.Join(lines, "\n") + "\n"
}

func runToolSave(env *core.Env, a request) (string, error) {
	name := a.str("name")
	if err := checkKebab("tool name", name); err != nil {
		return "", err
	}
	m := bank.Manifest{
		Name: name, Description: a.str("description"), Entry: a.str("entry"), Language: a.str("language"),
		Run: a.str("run"), OS: a.list("os"), Interpreter: a.str("interpreter"), Params: a.raw("params"),
		SideEffects: a.raw("side_effects"), Notes: a.raw("notes"), OriginSession: a.str("origin_session"),
		Status: a.str("status"),
	}
	if deps, ok := a.args["deps"].(map[string]any); ok {
		d := args(deps)
		m.Deps = bank.Deps{Python: d.list("python"), Npm: d.list("npm"), Programs: d.list("programs")}
	}
	var files []bank.FileSpec
	if list, ok := a.args["files"].([]map[string]any); ok {
		for _, f := range list {
			fa := args(f)
			files = append(files, bank.FileSpec{Src: fa.str("src"), Dest: fa.str("dest")})
		}
	}
	saved, rep, err := bank.ToolSave(env, m, files, a.flag("tested"))
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Saved tool %q in %s: %s written (%s), %d unchanged", saved.Name, saved.Dir, plural(rep.Files, "file", "files"), core.HumanSize(rep.Bytes), rep.Unchanged)
	if rep.BackedUp > 0 {
		fmt.Fprintf(&b, ", %s kept in .prev/", plural(rep.BackedUp, "previous version", "previous versions"))
	}
	b.WriteString(".\n")
	if len(rep.Skipped) > 0 {
		fmt.Fprintf(&b, "Skipped: %s\n", strings.Join(rep.Skipped, ", "))
	}
	if saved.Description == "" || (saved.Run == "" && saved.Entry == "") {
		b.WriteString("The manifest lacks a description or run/entry; add them with " + a.from.call("tool_save", "name", saved.Name) + " so other hosts know how to use it.\n")
	}
	b.WriteString("Sessions on every host find it in the list of shared tools.\n")
	return b.String(), nil
}

func runHandoff(env *core.Env, a request) (string, error) {
	next := func(action string, kv ...string) string {
		return a.from.call("handoff", append([]string{"action", action}, kv...)...)
	}
	switch a.str("action") {
	case "create":
		if err := only(a.args, next("create"), "action", "title", "to", "body"); err != nil {
			return "", err
		}
		if a.str("title") == "" || a.str("body") == "" {
			return "", fmt.Errorf("%s needs title and body (the brief: goal, what was done, procedure, rules, lessons)", next("create"))
		}
		to := a.str("to")
		if to != "" && to != bank.ToAll && !core.ValidHost(to) {
			return "", fmt.Errorf("to %q is not a host name; use a host that the status tool lists, or all", to)
		}
		h, err := bank.HandoffCreate(env, bank.Handoff{Title: a.str("title"), To: to, Body: a.raw("body")})
		if err != nil {
			return "", err
		}
		out := fmt.Sprintf("Created handoff %s for %s (%s). A session there sees it at startup.\n", h.ID, h.To, h.Path)
		if h.To != bank.ToAll && !hostKnown(env, h.To) {
			out += fmt.Sprintf("Note: no host named %q has synced to the exchange yet; check the name with the status tool.\n", h.To)
		}
		return out, nil
	case "list":
		if err := only(a.args, next("list"), "action", "status", "to"); err != nil {
			return "", err
		}
		status := a.str("status")
		if status == "" {
			status = bank.StatusOpen
		}
		list, err := bank.HandoffList(env, status, a.str("to"))
		if err != nil {
			return "", err
		}
		if len(list) == 0 {
			if status == "all" {
				return "No handoffs.\n", nil
			}
			return fmt.Sprintf("No %s handoffs.\n", status), nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%s, newest first:\n", plural(len(list), "handoff", "handoffs"))
		for _, h := range list {
			mark := ""
			if h.From != env.Host && (h.To == env.Host || h.To == bank.ToAll) && h.Status == bank.StatusOpen {
				mark = " ← for this host"
			}
			fmt.Fprintf(&b, "- %s [%s] %s → %s, %s: %s%s\n", h.ID, h.Status, h.From, h.To, dateOf(h.Created), h.Title, mark)
		}
		fmt.Fprintf(&b, "Read one with %s; when its task is done, close it with %s.\n", next("show", "id", "<id>"), next("close", "id", "<id>", "note", "<outcome>"))
		return b.String(), nil
	case "show":
		if err := only(a.args, next("show"), "action", "id"); err != nil {
			return "", err
		}
		if a.str("id") == "" {
			return "", fmt.Errorf("%s needs id (from %s)", next("show"), next("list"))
		}
		h, err := bank.HandoffGet(env, a.str("id"))
		if err != nil {
			return "", err
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Handoff %s [%s]: %s\nFrom %s to %s, created %s", h.ID, h.Status, h.Title, h.From, h.To, dateOf(h.Created))
		if h.Status == bank.StatusDone {
			fmt.Fprintf(&b, ", closed %s by %s", dateOf(h.Closed), h.ClosedBy)
		}
		fmt.Fprintf(&b, ".\nFile: %s\n---\n%s\n---\n", h.Path, strings.TrimRight(h.Body, "\n"))
		if h.Status == bank.StatusOpen {
			fmt.Fprintf(&b, "When the task is done, close it with %s.\n", next("close", "id", h.ID, "note", "<outcome>"))
		}
		return b.String(), nil
	case "close":
		if err := only(a.args, next("close"), "action", "id", "note"); err != nil {
			return "", err
		}
		if a.str("id") == "" {
			return "", fmt.Errorf("%s needs id (from %s) and a note with the outcome", next("close"), next("list"))
		}
		h, err := bank.HandoffClose(env, a.str("id"), a.raw("note"))
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Closed handoff %s; the outcome is recorded in %s.\n", h.ID, h.Path), nil
	}
	return "", fmt.Errorf("unknown action %q; use one of: create, list, show, close", a.str("action"))
}

func hostKnown(env *core.Env, name string) bool {
	hosts, err := env.Hosts()
	if err != nil {
		return true // cannot tell; do not warn
	}
	for _, h := range hosts {
		if h.Host == name {
			return true
		}
	}
	return false
}

func runInbox(env *core.Env, a request) (string, error) {
	next := func(action string, kv ...string) string {
		return a.from.call("inbox", append([]string{"action", action}, kv...)...)
	}
	switch a.str("action") {
	case "list":
		if err := only(a.args, next("list"), "action", "to"); err != nil {
			return "", err
		}
		host := a.str("to")
		if host != "" && !core.ValidHost(host) {
			return "", fmt.Errorf("to %q is not a host name", host)
		}
		if host == "" {
			host = env.Host
		}
		list, err := bank.InboxList(env, host)
		if err != nil {
			return "", err
		}
		if len(list) == 0 {
			return fmt.Sprintf("The inbox of %s is empty.\n", host), nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Inbox of %s: %s, newest first:\n", host, plural(len(list), "entry", "entries"))
		for _, e := range list {
			kind := core.HumanSize(e.Size)
			if e.IsDir {
				kind = fmt.Sprintf("folder, %s, %s", plural(e.Files, "file", "files"), core.HumanSize(e.Size))
			}
			fmt.Fprintf(&b, "- %s (%s) from %s, %s", e.Name, kind, orUnknown(e.From), core.FormatTime(e.Time))
			if e.Note != "" {
				b.WriteString(" — " + oneLine(e.Note, 200))
			}
			fmt.Fprintf(&b, "\n  %s\n", e.Path)
		}
		if host == env.Host {
			fmt.Fprintf(&b, "Copy what you need from the paths shown, then remove each handled entry with %s.\n", next("remove", "name", "<name>"))
		}
		return b.String(), nil
	case "put":
		if err := only(a.args, next("put"), "action", "to", "paths", "note", "overwrite"); err != nil {
			return "", err
		}
		to := a.str("to")
		if to == "" || len(a.list("paths")) == 0 {
			return "", fmt.Errorf("action put needs \"to\" (a host name) and \"paths\" (files or folders on this host)")
		}
		if !core.ValidHost(to) {
			return "", fmt.Errorf("to %q is not a host name; use a host that the status tool lists", to)
		}
		rep, err := bank.InboxPut(env, to, a.list("paths"), a.raw("note"), a.flag("overwrite"))
		if err != nil {
			return "", err
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Put %s into the inbox of %s: %s, %s.\n", plural(len(rep.Items), "entry", "entries"), to, plural(rep.Files, "file", "files"), core.HumanSize(rep.Bytes))
		for _, it := range rep.Items {
			b.WriteString("- " + it + "\n")
		}
		if len(rep.Skipped) > 0 {
			fmt.Fprintf(&b, "Skipped: %s\n", strings.Join(rep.Skipped, ", "))
		}
		if !hostKnown(env, to) {
			fmt.Fprintf(&b, "Note: no host named %q has synced to the exchange yet; check the name with the status tool.\n", to)
		}
		return b.String(), nil
	case "remove":
		if err := only(a.args, next("remove"), "action", "name"); err != nil {
			return "", err
		}
		name := a.str("name")
		if name == "" {
			return "", fmt.Errorf("%s needs name (as listed by %s)", next("remove"), next("list"))
		}
		if err := bank.InboxRemove(env, name); err != nil {
			return "", err
		}
		return fmt.Sprintf("Removed %q from the inbox of %s.\n", name, env.Host), nil
	}
	return "", fmt.Errorf("unknown action %q; use one of: list, put, remove", a.str("action"))
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}
