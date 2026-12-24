package digest

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/bank"
	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/items"
)

// news is everything another host offers this one, gathered from small
// files only (no transcripts).
type news struct {
	// pending counts the config items to review; info and hidden items are
	// never news.
	pending items.Summary
	// memNotes counts the memory notes of other hosts that are still to
	// sort, the same text from several hosts once.
	memNotes int
	memKeys  []string

	newTools, updatedTools       []string
	newMemories, updatedMemories []string
	toolStamps, memoryStamps     map[string]string

	handoffs []bank.Handoff
	inbox    []string // entry names
	inboxKey []string // name + mtime, for the fingerprint
}

func gatherNews(env *core.Env, seen seenFile) *news {
	n := &news{toolStamps: map[string]string{}, memoryStamps: map[string]string{}}

	// A damaged local settings file must not silence the rest of the digest.
	if sum, err := items.Pending(env); err == nil {
		n.pending = sum
	}
	// The memory notes counted are the ones diff kind=memory lists
	// and that are not decided yet: a note identical to a shared memory,
	// one that belongs to a single project, or one already declined, is no
	// news.
	if count, keys, err := items.PendingMemories(env); err == nil {
		n.memNotes, n.memKeys = count, keys
	}

	if tools, err := bank.Tools(env, ""); err == nil {
		for _, t := range tools {
			stamp := t.Updated
			if info, err := os.Stat(filepath.Join(t.Dir, "tool.json")); err == nil {
				stamp = stampOf(info.ModTime())
			}
			n.toolStamps[t.Name] = stamp
			if t.OriginHost == env.Host {
				continue
			}
			classify(t.Name, stamp, seen.ToolsSeen, &n.newTools, &n.updatedTools)
		}
	}
	if mems, err := bank.Memories(env); err == nil {
		for _, m := range mems {
			stamp := stampOf(m.Modified)
			n.memoryStamps[m.Name] = stamp
			// origin_host names the host that wrote the current version.
			if m.OriginHost == env.Host {
				continue
			}
			classify(m.Name, stamp, seen.MemoriesSeen, &n.newMemories, &n.updatedMemories)
		}
	}

	if hs, err := bank.HandoffList(env, bank.StatusOpen, env.Host); err == nil {
		for _, h := range hs {
			// A broadcast sent from here is not a task for this host.
			if h.To == bank.ToAll && h.From == env.Host {
				continue
			}
			n.handoffs = append(n.handoffs, h)
		}
	}
	n.scanInbox(env)
	return n
}

func stampOf(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func classify(name, stamp string, seen map[string]string, added, updated *[]string) {
	old, ok := seen[name]
	switch {
	case !ok:
		*added = append(*added, name)
	case old != stamp:
		*updated = append(*updated, name)
	}
}

// scanInbox lists inbox/<this host>/ by name only; bank.InboxList would
// also walk every folder for its size.
func (n *news) scanInbox(env *core.Env) {
	entries, err := os.ReadDir(env.SharePath("inbox", env.Host))
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue // .log and temp files
		}
		n.inbox = append(n.inbox, name)
		stamp := ""
		if info, err := e.Info(); err == nil {
			stamp = stampOf(info.ModTime())
		}
		n.inboxKey = append(n.inboxKey, name+" "+stamp)
	}
}

// keys lists every piece of news, one string each, sorted. withShared=false
// leaves out new and updated shared tools and memories: that is what the
// list becomes once they have been marked as seen.
func (n *news) keys(withShared bool) []string {
	var parts []string
	parts = append(parts, prefixed(askPrefix, n.pending.Keys)...)
	parts = append(parts, prefixed("memfile ", n.memKeys)...)
	if withShared {
		parts = append(parts, prefixed("tool+ ", n.newTools)...)
		parts = append(parts, prefixed("tool~ ", stamped(n.updatedTools, n.toolStamps))...)
		parts = append(parts, prefixed("mem+ ", n.newMemories)...)
		parts = append(parts, prefixed("mem~ ", stamped(n.updatedMemories, n.memoryStamps))...)
	}
	for _, h := range n.handoffs {
		parts = append(parts, "handoff "+h.ID)
	}
	parts = append(parts, prefixed("inbox ", n.inboxKey)...)
	sort.Strings(parts)
	return parts
}

// fingerprint is a hash of keys, "" when there is nothing at all.
func (n *news) fingerprint(withShared bool) string {
	k := n.keys(withShared)
	if len(k) == 0 {
		return ""
	}
	return core.HashString(strings.Join(k, "\n"))
}

// fresh returns the keys that were not part of the last announcement.
func (n *news) fresh(seen seenFile) []string {
	stored := map[string]bool{}
	for _, k := range seen.AnnouncedKeys {
		stored[currentKey(k)] = true
	}
	// seen.json written before announced_keys existed: an unchanged
	// fingerprint means everything current was announced.
	if seen.AnnouncedKeys == nil && seen.Announced != "" && seen.Announced == n.fingerprint(false) {
		for _, k := range n.keys(false) {
			stored[k] = true
		}
	}
	var out []string
	for _, k := range n.keys(true) {
		if !stored[k] {
			out = append(out, k)
		}
	}
	return out
}

// askPrefix starts the key of an item to review: "ask <id> <hash>".
const askPrefix = "ask "

// currentKey reads a key stored by an earlier version as today's key. Those
// versions announced config items per host, as "pending <id>@<host> <hash>";
// the same item is now "ask <id> <hash>", whichever host has it. The host
// is what follows the last "@" before the last space.
func currentKey(k string) string {
	rest, ok := strings.CutPrefix(k, "pending ")
	if !ok {
		return k
	}
	sp := strings.LastIndexByte(rest, ' ')
	if sp < 0 {
		return k
	}
	at := strings.LastIndexByte(rest[:sp], '@')
	if at < 0 {
		return k
	}
	return askPrefix + rest[:at] + rest[sp:]
}

func prefixed(prefix string, list []string) []string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = prefix + s
	}
	return out
}

func stamped(names []string, stamps map[string]string) []string {
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = name + " " + stamps[name]
	}
	return out
}

// markSeen records the current shared tools and memories and the
// announced news.
func (n *news) markSeen(s *seenFile) {
	s.ToolsSeen = n.toolStamps
	s.MemoriesSeen = n.memoryStamps
	n.markAnnounced(s)
}

// markAnnounced records the current news as announced, without touching
// the shared tools and memories seen.
func (n *news) markAnnounced(s *seenFile) {
	s.Announced = n.fingerprint(false)
	s.AnnouncedKeys = n.keys(false)
	if s.AnnouncedKeys == nil {
		s.AnnouncedKeys = []string{}
	}
}

func count(n int, singular, plural string) string {
	if n == 1 {
		return "1 " + singular
	}
	return fmt.Sprintf("%d %s", n, plural)
}

// nameList shows up to three names: " (a, b, c, …)".
func nameList(names []string, quote bool) string {
	const show = 3
	var shown []string
	for i, s := range names {
		if i == show {
			shown = append(shown, "…")
			break
		}
		s = cut(s, 80)
		if quote {
			s = `"` + s + `"`
		}
		shown = append(shown, s)
	}
	return " (" + strings.Join(shown, ", ") + ")"
}

// reviewParts words what there is to review: one part for the config items
// ("3 to review (2 CLAUDE.md rules, 1 setting; from fedora, windows)") and
// one for the memory notes of other hosts ("30 memory notes to sort").
func (n *news) reviewParts() []string {
	var out []string
	if p := n.pending; p.Total > 0 {
		out = append(out, fmt.Sprintf("%d to review (%s; from %s)", p.Total, p.KindCounts(), strings.Join(p.Hosts, ", ")))
	}
	if n.memNotes > 0 {
		out = append(out, count(n.memNotes, "memory note to sort", "memory notes to sort"))
	}
	return out
}

func (n *news) sharedParts() []string {
	var out []string
	add := func(names []string, singular, plural string) {
		if len(names) > 0 {
			out = append(out, count(len(names), singular, plural)+nameList(names, false))
		}
	}
	add(n.newTools, "new shared tool", "new shared tools")
	add(n.updatedTools, "updated shared tool", "updated shared tools")
	add(n.newMemories, "new shared memory", "new shared memories")
	add(n.updatedMemories, "updated shared memory", "updated shared memories")
	return out
}

func (n *news) taskParts() []string {
	var out []string
	if len(n.handoffs) > 0 {
		titles := make([]string, len(n.handoffs))
		for i, h := range n.handoffs {
			titles[i] = h.Title
		}
		out = append(out, count(len(n.handoffs), "open handoff", "open handoffs")+" for this host"+nameList(titles, true))
	}
	if len(n.inbox) > 0 {
		out = append(out, count(len(n.inbox), "entry", "entries")+" in the inbox")
	}
	return out
}

// newsLine is the full announcement, "" when there is nothing to say.
func (n *news) newsLine() string {
	parts := append(n.reviewParts(), n.sharedParts()...)
	parts = append(parts, n.taskParts()...)
	if len(parts) == 0 {
		return ""
	}
	return "New from other hosts since this host last looked: " + strings.Join(parts, "; ") +
		". Mention this to the user once, in one line; /claude-exchange handles it in one grouped prompt and applies nothing without the user's approval."
}

// reminderLine repeats open handoffs and inbox entries, which are tasks
// rather than news, at every startup.
func (n *news) reminderLine() string {
	parts := n.taskParts()
	if len(parts) == 0 {
		return ""
	}
	return "Waiting for this host: " + strings.Join(parts, "; ") +
		". Mention this to the user; handle it with the claude-exchange tools handoff and inbox."
}
