package items

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// One item is one question, also when hosts have different versions of it.
// The list, the detail and the review page show the versions next to each
// other, and one answer covers every version that was shown: a no declines
// them all, and bringing one here settles the others, because the user chose
// between them. What was shown is kept in <state dir>/shown.json, so that a
// version that arrives between the question and the answer stays a question.

// Versions are the other versions of the item that are part of the question.
func (it Item) Versions() []Variant {
	var out []Variant
	for _, v := range it.Variants {
		if !v.Aside {
			out = append(out, v)
		}
	}
	return out
}

// VersionHosts lists every host that has a version of the item that is part
// of the question: first the ones with the version that is shown in full.
func (it Item) VersionHosts() []string {
	hosts := append([]string{}, it.Sources...)
	for _, v := range it.Versions() {
		for _, h := range v.Hosts {
			if !contains(hosts, h) {
				hosts = append(hosts, h)
			}
		}
	}
	return hosts
}

// addVersion adds the instance c, whose content is not the one shown, to the
// item's other versions; the same content on several hosts is one version.
func (it *Item) addVersion(c *cand, aside bool) {
	for i := range it.Variants {
		if v := &it.Variants[i]; v.Hash == c.it.Hash {
			if !contains(v.Hosts, c.host.Host) {
				v.Hosts = append(v.Hosts, c.host.Host)
			}
			return
		}
	}
	v := Variant{Host: c.host.Host, Hosts: []string{c.host.Host}, Hash: c.it.Hash,
		Disposition: c.it.Disposition, Reason: c.it.Reason, Why: c.it.Why, Aside: aside, c: c}
	for _, p := range c.parts {
		v.Parts = append(v.Parts, p.asPart())
	}
	it.Variants = append(it.Variants, v)
}

// asPart describes a difference that comes with an item.
func (c *cand) asPart() Part {
	return Part{ID: c.it.ID, Source: c.host.Host, Hash: c.it.Hash, Title: describe(c.it.Kind, c.src), ExistsHere: c.loc != nil}
}

// fillVersions adds to each other version how it differs from the one shown,
// whose instance is prim. Lists that only gain entries are compared by the
// entries they would add.
func fillVersions(it *Item, prim *cand) {
	it.Variants = append([]Variant(nil), it.Variants...)
	for i := range it.Variants {
		v := &it.Variants[i]
		shown, other := prim.src.text, v.c.src.text
		if it.Reason == ReasonAddsEntries && v.c.adds != nil {
			shown, other = it.Adds, prettyJSON(v.c.adds)
		}
		v.Diff = clip(core.UnifiedDiff(shown, other, 1), maxDiff, &v.Truncated)
		if it.Kind == KindSkill {
			v.Files = skillFileNote(prim.src.files, v.c.src.files, "on "+prim.host.Host)
		}
	}
}

// Parts of a long line that both versions have are cut to this many
// characters next to what differs.
const diffContext = 40

// BriefDiff shortens the long lines of a line diff: where a removed and an
// added line differ only in part, what both have is cut to a few words
// around it. Text for the screen is redacted first: a name that tells a
// secret may be cut off.
func BriefDiff(diff string) string {
	lines := strings.Split(diff, "\n")
	for i := 0; i < len(lines); {
		from := i
		for i < len(lines) && strings.HasPrefix(lines[i], "-") {
			i++
		}
		mid := i
		for i < len(lines) && strings.HasPrefix(lines[i], "+") {
			i++
		}
		for a, b := from, mid; a < mid && b < i; a, b = a+1, b+1 {
			lines[a], lines[b] = briefPair(lines[a], lines[b])
		}
		if i == from {
			i++
		}
	}
	return strings.Join(lines, "\n")
}

func briefPair(a, b string) (string, string) {
	x, y := []rune(a[1:]), []rune(b[1:])
	if string(x) == string(y) {
		return a, b
	}
	pre := 0
	for pre < len(x) && pre < len(y) && x[pre] == y[pre] {
		pre++
	}
	suf := 0
	for suf < len(x)-pre && suf < len(y)-pre && x[len(x)-1-suf] == y[len(y)-1-suf] {
		suf++
	}
	cut := func(sign string, r []rune) string {
		head, tail := "", ""
		from, to := 0, len(r)
		if pre > diffContext+20 {
			head, from = "…", pre-diffContext
		}
		if suf > diffContext+20 {
			tail, to = "…", len(r)-suf+diffContext
		}
		return sign + head + string(r[from:to]) + tail
	}
	return cut("-", x), cut("+", y)
}

// shownKeep is how long shown.json remembers a version that is no longer
// shown.
const shownKeep = 30 * 24 * time.Hour

func shownPath(env *core.Env) string { return filepath.Join(env.StateDir, "shown.json") }

func shownKey(id, hash string) string { return id + " " + hash }

// loadShown reads which versions were shown: "<id> <hash>" → the time. A
// file that cannot be read says that nothing was.
func loadShown(env *core.Env) map[string]string {
	shown := map[string]string{}
	data, err := os.ReadFile(shownPath(env))
	if err != nil || json.Unmarshal(data, &shown) != nil || shown == nil {
		return map[string]string{}
	}
	return shown
}

// MarkShown notes that the user was shown these items with all their
// versions. It is best effort: a version without the mark is asked again.
func MarkShown(env *core.Env, list []Item) {
	shown := loadShown(env)
	now := env.Now().UTC()
	at, changed := now.Format(time.RFC3339), false
	for _, it := range list {
		if it.PartOf != "" || it.Kind == KindMemory {
			continue
		}
		for _, r := range it.Records {
			key := shownKey(r.ID, r.Hash)
			if r.Part || r.Aside || !newerThan(now.Add(-time.Hour).Format(time.RFC3339), shown[key]) && shown[key] != "" {
				continue
			}
			shown[key], changed = at, true
		}
	}
	if !changed {
		return
	}
	old := now.Add(-shownKeep).Format(time.RFC3339)
	for key, t := range shown {
		if !newerThan(t, old) {
			delete(shown, key)
		}
	}
	if data, err := json.MarshalIndent(shown, "", "  "); err == nil {
		_ = core.AtomicWrite(shownPath(env), append(data, '\n'), 0o600)
	}
}

// versionID splits "<id>@<host>", which names the version of one host. ok is
// false for anything else, also for an id that itself holds an "@".
func (p *pass) versionID(name string) (id, host string, ok bool) {
	i := strings.LastIndexByte(name, '@')
	if i < 0 || !contains(p.hosts, name[i+1:]) {
		return name, "", false
	}
	id, host = name[:i], name[i+1:]
	return id, host, p.find(id) != nil || p.same[id] != "" || p.gone[id]
}

// answer returns what one answer on the item writes. version is the host
// whose version was brought here, "" when the caller named none.
//
// "later" decides nothing and covers everything. "declined" covers every
// version that was shown. "merged" covers the version that was taken, and
// settles the others that were shown. When none of them was, as they are now,
// nothing is written and unshown is true; where mustShow does not ask for
// that, the version that speaks for the item counts as shown.
func (n *node) answer(p *pass, id, version, decision string, shown map[string]string) (out []Record, unshown bool) {
	if decision == DecisionLater {
		return n.it.Records, false
	}
	var first *cand // the first instance that was shown
	mainSeen := false
	for _, c := range n.insts {
		if c.wasShown(shown) {
			mainSeen = mainSeen || n.main[c]
			if first == nil {
				first = c
			}
		}
	}
	unshown = first == nil && n.mustShow(shown)
	covers := func(c *cand) bool { return first == nil || c.wasShown(shown) }
	add := func(c *cand, took string) {
		for _, r := range c.records() {
			r.Took = took
			out = append(out, r)
		}
	}
	if decision == DecisionDeclined {
		for _, c := range n.insts {
			if !unshown && covers(c) && (first != nil || n.main[c]) {
				add(c, "")
			}
		}
		return out, unshown
	}

	host, applied := version, false
	if version == "" {
		host = n.takenHost(p, id, shown)
		applied = host != ""
	} else {
		applied = p.same[id+"@"+version] != "" || p.gone[id+"@"+version]
	}
	if unshown && !applied {
		return nil, true
	}
	taken := map[*cand]bool{}
	if !applied {
		same := func(c *cand) { // c and every instance with the same content
			for _, o := range n.insts {
				if o == c || o.it.Hash == c.it.Hash || n.main[c] && n.main[o] {
					taken[o] = true
				}
			}
			taken[c] = true
			host = c.host.Host
		}
		switch {
		case version != "":
			for _, c := range append(append([]*cand{}, n.insts...), n.all...) {
				if c.host.Host == version {
					same(c)
					break
				}
			}
			if len(taken) == 0 {
				return nil, false
			}
			host = version
		case mainSeen || first == nil:
			same(n.prim)
		default:
			same(first)
		}
	}
	for _, c := range n.insts {
		if taken[c] && covers(c) {
			add(c, "")
		}
	}
	if len(out) == 0 {
		for c := range taken {
			if c.decided {
				add(c, "")
			}
		}
	}
	// The entries of another list are settled only when the caller named the
	// version: without that, the user may have approved those of every host.
	_, isList := n.prim.src.val.([]any)
	for _, c := range n.insts {
		if !taken[c] && c.wasShown(shown) {
			took := host
			if len(c.elems) > 0 && !(isList && version != "") {
				took = "" // not merged while its entries are missing here
			}
			add(c, took)
		}
	}
	return out, false
}

// wasShown reports whether the user was shown c with the content it has now.
// What was decided was shown then.
func (c *cand) wasShown(shown map[string]string) bool {
	return c.decided || shown[shownKey(c.recID(), c.it.Hash)] != ""
}

// mustShow reports whether an answer needs a version that was shown: for an
// item to review, unless nothing was ever noted as shown (the list came from
// an earlier version of claude-exchange, or there was none), and for any item
// of which some version was shown.
func (n *node) mustShow(shown map[string]string) bool {
	if n.it.Disposition == DispAsk && len(shown) > 0 {
		return true
	}
	for key := range shown {
		id := key[:strings.LastIndexByte(key, ' ')+1]
		for _, c := range n.all {
			if id == c.recID()+" " {
				return true
			}
		}
	}
	return false
}

// takenHost names the host whose version was brought here when that shows by
// itself: a version that was shown is now the one here, or is gone here as it
// is there. "" when it does not show. Lists have no versions to choose from.
func (n *node) takenHost(p *pass, id string, shown map[string]string) string {
	if _, isList := n.prim.src.val.([]any); isList {
		return ""
	}
	removalShown := func() bool {
		for key := range shown {
			if strings.HasPrefix(key, removedPrefix+id+" ") {
				return true
			}
		}
		return false
	}
	for _, h := range p.hosts {
		key := id + "@" + h
		if hash := p.same[key]; hash != "" && shown[shownKey(id, hash)] != "" || p.gone[key] && removalShown() {
			return h
		}
	}
	return ""
}

// unseen lists the hosts whose version of the item is to review and was not
// covered by an answer that wrote recs.
func (n *node) unseen(recs []Record) []string {
	covered := map[string]bool{} // the same text under another heading too
	for _, r := range recs {
		covered[r.Hash] = true
	}
	var hosts []string
	for _, c := range n.insts {
		if c.it.Disposition == DispAsk && !covered[c.it.Hash] && !contains(hosts, c.host.Host) {
			hosts = append(hosts, c.host.Host)
		}
	}
	sort.Strings(hosts)
	return hosts
}

// records is what a decision on this instance alone writes: itself and its
// parts.
func (c *cand) records() []Record {
	out := []Record{{ID: c.recID(), Host: c.host.Host, Hash: c.it.Hash, Elems: c.elems, Hook: c.hookKey, Removed: c.removed}}
	for _, p := range c.parts {
		out = append(out, Record{ID: p.recID(), Host: p.host.Host, Hash: p.it.Hash, Part: true, Hook: p.hookKey, Removed: p.removed})
	}
	return out
}
