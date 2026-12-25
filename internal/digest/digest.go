// Package digest builds the text the SessionStart hook gives a new Claude
// session: where the share is, the shared memory index and, at startup, what
// the other hosts have to offer. It reads only small files, never
// transcripts.
package digest

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Cir0cuit/claude-exchange/internal/bank"
	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/mirror"
	"github.com/Cir0cuit/claude-exchange/internal/remote"
)

// MaxChars is the most the digest ever prints, in characters.
const MaxChars = 9000

const prefix = "[claude-exchange] "

// maxDescription caps one description in the memory index, so one runaway
// description cannot crowd out the others.
const maxDescription = 400

// newsBudget bounds the time spent gathering the "New …" line, so a cold or
// slow share cannot hold up the session start (DESIGN §10: well under 200 ms).
const newsBudget = 150 * time.Millisecond

// SessionStart returns the text for the SessionStart hook. source is the
// hook's "source" field (startup, resume, clear, compact, fork); an empty
// source counts as startup. cwd is the session's working directory: shared
// memories that its project has a memory of its own for are left out. At
// startup it may update seen.json.
func SessionStart(env *core.Env, source, cwd string) string {
	return sessionStart(env, source, cwd, newsBudget)
}

func sessionStart(env *core.Env, source, cwd string, budget time.Duration) string {
	source = strings.ToLower(strings.TrimSpace(source))
	startup := source == "startup" || source == ""

	if err := env.RequireShare(); err != nil {
		if !startup {
			return ""
		}
		return cut(prefix+"Exchange not available ("+oneLine(core.ShareReason(err))+
			"); the claude-exchange tools will not work in this session.", MaxChars)
	}

	hostInfos, _ := env.OtherHosts()
	header := headerLine(env, hostInfos)
	if s := remote.Summary(env); s != "" {
		header += "\n" + s
	}
	if s := mirror.Problem(env); s != "" {
		header += "\nPROBLEM, tell the user: " + s
	}
	if s := mirror.FileProblem(env); s != "" {
		header += "\nPROBLEM, tell the user: " + s
	}

	tail := ""
	if startup {
		tail = startupNews(env, budget)
	}

	memHeader := "Shared notes (each is " + filepath.Join(env.ShareRoot, "memory", "<name>.md") +
		" — read a file when it is relevant; save facts that hold on every host with the claude-exchange tool remember):"

	fixed := []string{header, memHeader}
	if tail != "" {
		fixed = append(fixed, tail)
	}
	room := MaxChars
	for _, s := range fixed {
		room -= utf8.RuneCountInString(s) + 1
	}
	memBlock := memoryIndex(env, cwd, room)

	parts := []string{header, memHeader}
	parts = append(parts, memBlock...)
	if tail != "" {
		parts = append(parts, tail)
	}
	return cut(strings.Join(parts, "\n"), MaxChars)
}

// headerLine is "[claude-exchange] Exchange <root> — this host: x.
// Other hosts: y (synced …), …".
func headerLine(env *core.Env, hosts []core.HostInfo) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%sExchange %s — this host: %s. Other hosts: ", prefix, env.ShareRoot, env.Host)
	if len(hosts) == 0 {
		b.WriteString("none yet.")
		return b.String()
	}
	for i, h := range hosts {
		if i > 0 {
			b.WriteString(", ")
		}
		if h.LastSync.IsZero() {
			fmt.Fprintf(&b, "%s (never synced)", h.Host)
		} else {
			fmt.Fprintf(&b, "%s (synced %s)", h.Host, core.FormatTime(h.LastSync))
		}
	}
	b.WriteString(".")
	return b.String()
}

// startupNews returns the "New …" line when there is news that was not
// announced before, otherwise the shorter reminder of open tasks (or "").
// News that only went away (an item decided, a handoff closed) is recorded
// quietly. When gathering takes longer than budget, nothing is said and
// seen.json is left alone, so the news comes at a later start; a marker
// (core.NewsLateMarker) is left for the hook.
func startupNews(env *core.Env, budget time.Duration) string {
	seen := loadSeen(env)
	ch := make(chan *news, 1)
	late := time.Now().Add(budget)
	go func() { ch <- gatherNews(env, seen) }()
	var n *news
	select {
	case n = <-ch:
	case <-time.After(budget):
	}
	// When both are ready, select picks either: the clock decides.
	if n == nil || !time.Now().Before(late) {
		// Tell the hook that this start ran out of time: it then starts a
		// background sync at once, which warms the cache for the next one.
		_ = core.AtomicWrite(filepath.Join(env.StateDir, core.NewsLateMarker), []byte("1\n"), 0o644)
		return ""
	}
	if len(n.keys(true)) == 0 {
		if seen.Announced != "" || len(seen.AnnouncedKeys) > 0 {
			// Nothing left: forget the old announcement, so the same news
			// is shown again if it ever comes back.
			seen.Announced, seen.AnnouncedKeys = "", nil
			_ = saveSeen(env, seen)
		}
		return ""
	}
	if len(n.fresh(seen)) == 0 {
		if seen.Announced != n.fingerprint(false) {
			n.markAnnounced(&seen)
			_ = saveSeen(env, seen)
		}
		return n.reminderLine()
	}
	line := n.newsLine()
	n.markSeen(&seen)
	// Best effort: if the state dir is not writable the news is simply
	// shown again next time.
	_ = saveSeen(env, seen)
	return line
}

// memoryIndex returns one line per shared memory, "- name: description", in
// at most budget characters: the user's rules (type feedback) first, then
// the others, each part by name. When the lines do not fit, all descriptions
// are shortened to one common length. Only when even the names alone do not
// fit are memories left out, and the last line is "(N more in MEMORY.md)".
func memoryIndex(env *core.Env, cwd string, budget int) []string {
	all, _ := bank.Memories(env)
	if len(all) == 0 {
		return []string{"(no shared memories yet)"}
	}
	mems := withoutLocal(env, cwd, all)
	if len(mems) == 0 {
		return []string{"(this project's own memory has all of them)"}
	}
	sort.SliceStable(mems, func(i, j int) bool { return isRule(mems[i]) && !isRule(mems[j]) })

	// The smallest limit that is too long; the one below it fits.
	limit := sort.Search(maxDescription+1, func(n int) bool { return size(memoryLines(mems, n)) > budget }) - 1
	if limit >= 0 {
		return memoryLines(mems, limit)
	}

	names := memoryLines(mems, 0)
	var out []string
	used := 0
	for i, l := range names {
		need := utf8.RuneCountInString(l) + 1
		reserve := 0
		if rest := len(names) - i - 1; rest > 0 {
			// Room for the "more" line in case the next one does not fit.
			reserve = len(moreLine(rest)) + 1
		}
		if used+need+reserve > budget {
			return append(out, moreLine(len(names)-i))
		}
		out = append(out, l)
		used += need
	}
	return out
}

func isRule(m bank.Memory) bool { return strings.EqualFold(m.Type, "feedback") }

func moreLine(n int) string { return fmt.Sprintf("(%d more in MEMORY.md)", n) }

// withoutLocal leaves out the shared memories that the project of cwd has a
// note of the same name for in its own memory folder: Claude Code loads that
// folder's index itself. '_' and '-' count as the same character.
func withoutLocal(env *core.Env, cwd string, mems []bank.Memory) []bank.Memory {
	if cwd == "" {
		return mems
	}
	entries, err := os.ReadDir(filepath.Join(env.ClaudeDir, "projects", core.Slug(cwd), "memory"))
	if err != nil {
		return mems
	}
	key := func(name string) string { return strings.ReplaceAll(name, "_", "-") }
	local := map[string]bool{}
	for _, e := range entries {
		local[key(e.Name())] = true
	}
	var out []bank.Memory
	for _, m := range mems {
		if !local[key(m.Name+".md")] {
			out = append(out, m)
		}
	}
	return out
}

// memoryLines are the index lines with every description cut to at most
// limit characters.
func memoryLines(mems []bank.Memory, limit int) []string {
	out := make([]string, len(mems))
	for i, m := range mems {
		out[i] = "- " + m.Name
		if d := shorten(m.Description, limit); d != "" {
			out[i] += ": " + d
		}
	}
	return out
}

// size is the length of lines in characters, line ends included.
func size(lines []string) int {
	n := 0
	for _, l := range lines {
		n += utf8.RuneCountInString(l) + 1
	}
	return n
}

// shorten cuts s to at most n characters after a whole word, ending in "…"
// when it was cut. A first word longer than that is cut itself; "" when
// nothing of s fits. A larger n never gives a shorter text.
func shorten(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n < 2 {
		return ""
	}
	end := n - 1
	for i := end; i > 0; i-- {
		if r[i] == ' ' {
			end = i
			break
		}
	}
	head := strings.TrimRight(string(r[:end]), " ,;:.(—–-")
	if head == "" {
		return ""
	}
	return head + "…"
}

// cut shortens s to at most n characters, ending in "…" when it was cut.
func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
