// Package items compares this host's Claude setup with the mirrors of the
// other hosts on the share, item by item, and records the user's decision on
// each difference. It never applies a merge itself.
package items

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// Kinds of items, in the order they are listed.
const (
	KindClaudeMD    = "claude_md"
	KindSetting     = "setting"
	KindSkill       = "skill"
	KindAgent       = "agent"
	KindCommand     = "command"
	KindRule        = "rule"
	KindPlugin      = "plugin"
	KindMarketplace = "marketplace"
	KindMCP         = "mcp"
	KindHookScript  = "hook_script"
	KindMemory      = "memory"
)

// Item statuses.
const (
	StatusMissingHere          = "missing_here"
	StatusDiffers              = "differs"
	StatusChangedSinceDecision = "changed_since_decision"
	StatusRemovedThere         = "removed_there"
)

// Item classes.
const (
	ClassPortable     = "portable"
	ClassOSSpecific   = "os_specific"
	ClassToolInjected = "tool_injected"
	ClassBanned       = "banned"
)

// Decisions.
const (
	DecisionMerged   = "merged"
	DecisionDeclined = "declined"
	DecisionLater    = "later"
)

// Content limits for Theirs / Mine / Diff, so one item fits in a tool result.
const (
	maxSkillText = 4000
	maxText      = 6000
	maxDiff      = 8000
)

// AllKinds lists every kind in display order. Memory is last; it is only
// diffed when asked for by name.
func AllKinds() []string {
	return []string{KindClaudeMD, KindSetting, KindSkill, KindAgent, KindCommand, KindRule,
		KindPlugin, KindMarketplace, KindMCP, KindHookScript, KindMemory}
}

// Filter narrows Diff. Empty Kinds means every kind except memory ("all" is
// accepted with the same meaning); empty Hosts means every other host.
type Filter struct {
	Kinds          []string
	Hosts          []string
	IncludeDecided bool
}

// Item is one difference between the other hosts and this one. After
// sorting there is one Item per id: the same content on several hosts is
// one item with several Sources, other content of the same item is folded
// in as Variants, and what only makes sense together with it is in Parts.
type Item struct {
	ID         string // "<kind>:<key>", stable
	Kind       string
	Source     string // the other host; Sources[0]
	Status     string // missing_here | differs | changed_since_decision | removed_there
	Title      string
	Class      string // portable | os_specific | tool_injected | banned; kept for compatibility, it no longer decides what is listed
	Theirs     string // content / definition on the source host (possibly truncated, see Truncated)
	Mine       string // local counterpart, when one exists
	Diff       string // unified line diff (Mine → Theirs) when both sides exist
	SourcePath string // absolute path of the source inside the share mirror
	LocalPath  string // where it lives / would live locally
	Hash       string // hash of Theirs (normalised)
	Decision   *Decision
	Note       string
	Truncated  bool // Theirs, Mine or Diff was shortened

	Disposition string    // ask | info | hidden
	Reason      string    // the code of the rule that placed it
	Why         string    // the same in one plain sentence
	Detail      string    // the particulars of Why, for a line that names several items with one reason: "windows 0.9.113, here 0.9.102", "~/harbour"
	Summary     string    // what it is, for the list line; short values inline, secrets hidden
	Sources     []string  // hosts with exactly this content
	Variants    []Variant // the same item with other content on other hosts
	Parts       []Part    // what comes with it and is decided with it
	PartOf      string    // head id, only on an item that Find returned for a part
	Adds        string    // adds_entries: pretty JSON of only the entries missing here
	Flags       []string  // other_os_paths, overlaps:<title>, needs:<path>, own_installer:<rel>, updated_there, later
	Decided     bool      // a final decision covers it, or it is information that was noted as seen; only listed with IncludeDecided
	// SeenAt is set on an information item that was noted as seen with
	// exactly this content and for this reason (the time it was noted).
	// SeenBefore is set instead when it was noted as seen earlier and has
	// changed since, or is listed for another reason now.
	SeenAt, SeenBefore string
	Tier               string // memory notes: likely | other | in_bank
	MemType            string // memory notes: the type the note names (user, feedback, project, reference), lower case; "" when it names none
	// Removed marks an item that this host has and that Sources had like it
	// and removed: Mine holds it, Theirs is empty, and to apply it is to
	// remove it here. StillOn are the further hosts that have it.
	Removed bool
	StillOn []string
	// Records is what one decision on this item writes: every host that has
	// it with the content shown, and the parts that come with that content.
	// The records of its other versions are marked Variant.
	Records []Record
}

// Variant is another version of an item: the same item with other content on
// another host.
type Variant struct {
	Host, Hash               string
	Hosts                    []string // every host with this content; Host is the first
	Disposition, Reason, Why string   // what the rules say about this version alone
	// Aside marks a version that is no part of the question, because it
	// would be hidden on its own (what this host had before it changed the
	// item, for example). It is not shown, and only "later" records it.
	Aside bool
	Parts []Part // what comes with this version
	// Diff is how it differs from the version that is shown ("-"); Files names
	// the files of a skill that differ. Only items to review have them, and
	// an item from Find.
	Diff, Files string
	Truncated   bool // Diff was shortened

	c *cand
}

// Part is a difference that comes with another one and is decided with it:
// a hook that runs a skill's file, the setting that switches a plugin on.
type Part struct {
	ID, Source, Hash string
	Title            string // what it is, as in a Summary
	ExistsHere       bool   // this host has its own (a status line, for example)
}

// Record is one line a decision on an item writes to the decisions file.
type Record struct {
	ID, Host, Hash string
	Part           bool     // it is a part of the item, not the item itself
	Elems          []string // adds_entries: hashes of the entries offered
	// Variant marks another version of the item (or a part of one). Aside
	// marks one that is no part of the question (Variant.Aside).
	Variant, Aside bool
	// Took is set when another version was brought here: the host it is from.
	// This version is settled with that choice.
	Took string
	// Hook is set for a hook entry: see Decision.Hook.
	Hook string
	// Removed marks a record about the removal of the item on Host.
	Removed bool
}

// Decision is the user's last decision on an item from one source host.
type Decision struct {
	Decision string `json:"decision"` // merged | declined | later
	Hash     string `json:"hash"`
	At       string `json:"at"`
	Note     string `json:"note"`
	// Elems are the element hashes that were offered when a list setting
	// was decided ("adds N entries"), so a declined entry is not offered
	// again. Earlier versions of claude-exchange ignore the field.
	Elems []string `json:"elems,omitempty"`
	// Seen, SeenHash and SeenAt mark an item that was listed for information
	// and noted as seen (dismiss_info): the reason code it was listed under,
	// the hash of the content that was shown and the time. The mark is no
	// decision. It keeps the line from being repeated while the item has
	// that content and is information for that reason; when the reason
	// goes away the item is judged afresh. A record that holds nothing but
	// the mark has the decision "later" and the note "information only":
	// an item the user never said no to is never written as declined.
	// Hook names what a hook entry does (the hash of its hookKey: event,
	// matcher and command, without time limits). The id of a hook entry
	// holds the hash of its whole content, so an edited hook has a new id;
	// Hook is how a decline is found again for it.
	Hook string `json:"hook,omitempty"`
	// Only marks a decision that was made for this host's copy alone (the
	// caller named the host). It says nothing about the item on other
	// hosts.
	Only bool `json:"only,omitempty"`
	// Took marks a version that was settled because the user chose the one
	// of another host, which it names. Such a record says "declined" and
	// "only": never "merged", because the host it is from would conclude
	// that its version is the one that is here now.
	Took     string `json:"took,omitempty"`
	Seen     string `json:"seen,omitempty"`
	SeenHash string `json:"seen_hash,omitempty"`
	SeenAt   string `json:"seen_at,omitempty"`
}

// seenOnly reports whether a record holds no decision of the user, only the
// mark that an information item was shown.
func seenOnly(d Decision) bool {
	return d.Note == NoteInfoOnly
}

// seenMark returns the mark of a record: the hash of the content that was
// noted as seen, the reason it was listed under ("" in a record written
// before reasons were kept: any reason) and the time.
func seenMark(d Decision) (hash, reason, at string, ok bool) {
	switch {
	case d.Seen != "" || d.SeenHash != "":
		hash, reason, at = d.SeenHash, d.Seen, d.SeenAt
	case seenOnly(d):
	default:
		return "", "", "", false
	}
	if hash == "" {
		hash = d.Hash
	}
	if at == "" {
		at = d.At
	}
	return hash, reason, at, true
}

// Summary counts what a review holds, after sorting and folding. The
// session-start digest and the status line use it.
type Summary struct {
	// Ask maps a kind to the number of items to review: asked, not decided
	// and not left for later.
	Ask map[string]int
	// Total is the sum of Ask. Info and Hidden count the undecided items of
	// those dispositions; Later the asked items left for later.
	Total, Info, Hidden, Later int
	// Raw is the number of differences found before anything was sorted.
	// Decided counts the items a final decision covers, Parts the
	// differences that come with an item, Folded the further copies of an
	// item (the same content on another host, another version). Nothing is
	// ever dropped: Total + Later + Info + Hidden + Decided + Parts + Folded
	// equals Raw.
	Raw, Decided, Parts, Folded int
	// Hosts are the hosts the items to review come from, sorted.
	Hosts []string
	// Fingerprint changes whenever the set of items to review or their
	// content changes; "" when there is nothing to review.
	Fingerprint string
	// Keys are the items to review as "<id> <hash>", sorted, so the digest
	// can tell new items from ones that were only removed.
	Keys []string
}

// KindCounts words the items to review by kind, in display order:
// "2 CLAUDE.md rules, 1 setting". "" when there are none.
func (s Summary) KindCounts() string {
	var parts []string
	for _, kind := range AllKinds() {
		if n := s.Ask[kind]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, KindNoun(kind, n)))
		}
	}
	return strings.Join(parts, ", ")
}

// Diff lists the differences between the other hosts' mirrors and this
// host: one item per id, of every disposition, sorted ask, information,
// hidden, then by kind and id. Callers filter by Disposition. Decided items
// are listed only with IncludeDecided.
func Diff(env *core.Env, f Filter) ([]Item, error) {
	kinds, err := selectKinds(f.Kinds)
	if err != nil {
		return nil, err
	}
	var out []Item
	for _, memory := range []bool{false, true} {
		if memory && !contains(kinds, KindMemory) || !memory && !wantsConfig(kinds) {
			continue
		}
		p, err := run(env, f.Hosts, memory)
		if err != nil {
			return nil, err
		}
		for _, n := range p.nodes {
			if !contains(kinds, n.it.Kind) || n.it.Decided && !f.IncludeDecided {
				continue
			}
			it := n.it
			fillContent(&it, n.prim)
			if it.Disposition == DispAsk {
				fillVersions(&it, n.prim)
			}
			out = append(out, it)
		}
	}
	return out, nil
}

// wantsConfig reports whether kinds holds a kind other than memory.
func wantsConfig(kinds []string) bool {
	for _, k := range kinds {
		if k != KindMemory {
			return true
		}
	}
	return false
}

// Find returns the item with this id, decided ones included. host, when not
// empty, limits it to that host's copy. The id of a part gives the part,
// with PartOf naming the item it belongs to.
func Find(env *core.Env, id, host string) (Item, error) {
	_, n, part, err := locate(env, id, host)
	if err != nil {
		return Item{}, err
	}
	if part == nil {
		it := n.it
		fillContent(&it, n.prim)
		fillVersions(&it, n.prim)
		return it, nil
	}
	it := part.it
	it.Decided = n.it.Decided
	for _, other := range n.parts {
		if other.it.ID == it.ID && other.it.Hash == it.Hash && !contains(it.Sources, other.host.Host) {
			it.Sources = append(it.Sources, other.host.Host)
		}
	}
	it.Source = it.Sources[0]
	it.Records = n.it.Records
	fillContent(&it, part)
	return it, nil
}

// locate runs the comparison and finds the listed item that id belongs to:
// the item itself, or the item that has it as a part (part is then set).
func locate(env *core.Env, id, host string) (*pass, *node, *cand, error) {
	kind, _, ok := strings.Cut(id, ":")
	if !ok || !validKind(kind) {
		return nil, nil, nil, fmt.Errorf("%q is not an item id; ids look like \"skill:name\" (kinds: %s)", id, strings.Join(AllKinds(), ", "))
	}
	var hosts []string
	if host != "" {
		if !core.ValidHost(host) {
			return nil, nil, nil, fmt.Errorf("%q is not a host name", host)
		}
		hosts = []string{host}
	}
	p, err := run(env, hosts, kind == KindMemory)
	if err != nil {
		return nil, nil, nil, err
	}
	// The same lookup as a decision uses: the item, the item that has id as
	// a part, the memory note with the same text under this name; each also
	// by the id as it is printed.
	if n := p.find(id); n != nil {
		if n.isPart(id) {
			for _, part := range n.parts {
				if part.it.ID == id || Printable(part.it.ID) == id {
					return p, n, part, nil
				}
			}
		}
		return p, n, nil, nil
	}
	from := "any other host"
	if host != "" {
		from = host
	}
	return nil, nil, nil, fmt.Errorf("%s is not (or no longer) a difference from %s; list the current items with the diff tool", id, from)
}

// fillContent adds what the item's detail shows: their content, this
// host's, and the diff between them.
func fillContent(it *Item, c *cand) {
	limit := maxText
	if it.Kind == KindSkill {
		limit = maxSkillText
	}
	if c.removed {
		it.Mine = clip(c.src.text, limit, &it.Truncated)
		return
	}
	it.Theirs = clip(c.src.text, limit, &it.Truncated)
	if c.loc != nil {
		it.Mine = clip(c.loc.text, limit, &it.Truncated)
		it.Diff = clip(core.UnifiedDiff(c.loc.text, c.src.text, 3), maxDiff, &it.Truncated)
	}
}

// Pending counts what there is to review: the asked items after folding
// (memory notes excluded, items left for "later" counted apart), and how
// many items are only information or hidden.
func Pending(env *core.Env) (Summary, error) {
	sum := Summary{Ask: map[string]int{}}
	p, err := run(env, nil, false)
	if err != nil {
		return sum, err
	}
	hosts := map[string]bool{}
	sum.Raw = p.raw
	for _, n := range p.nodes {
		it := &n.it
		sum.Folded += len(n.all) - 1
		for _, c := range n.all {
			sum.Parts += len(c.parts)
		}
		switch {
		case it.Decided:
			sum.Decided++
		case it.Disposition == DispInfo:
			sum.Info++
		case it.Disposition == DispHidden:
			sum.Hidden++
		case n.prim.later:
			sum.Later++
		default:
			sum.Ask[it.Kind]++
			sum.Total++
			sum.Keys = append(sum.Keys, it.ID+" "+it.Hash)
			for _, h := range it.VersionHosts() {
				hosts[h] = true
			}
		}
	}
	for h := range hosts {
		sum.Hosts = append(sum.Hosts, h)
	}
	sort.Strings(sum.Hosts)
	if len(sum.Keys) > 0 {
		sort.Strings(sum.Keys)
		sum.Fingerprint = core.HashString(strings.Join(sum.Keys, "\n"))
	}
	return sum, nil
}

// PendingMemories counts the memory notes of other hosts that are still to
// sort: the ones diff kind=memory lists, the same text from several
// hosts counted once, without the hidden ones and without those decided or
// left for "later". keys are "<id>@<host> <hash>" of each.
func PendingMemories(env *core.Env) (count int, keys []string, err error) {
	p, err := run(env, nil, true)
	if err != nil {
		return 0, nil, err
	}
	for _, n := range p.nodes {
		if n.it.Decided || n.it.Disposition == DispHidden || n.prim.later {
			continue
		}
		count++
		keys = append(keys, n.it.ID+"@"+n.it.Source+" "+n.it.Hash)
	}
	sort.Strings(keys)
	return count, keys, nil
}

// NewestMemory is the modification time of the newest auto-memory file in
// host's mirror (zero when there is none).
func NewestMemory(env *core.Env, host string) time.Time {
	var newest time.Time
	src := side{env: env, host: host, dir: env.ClaudeDirOf(host), mirror: host != env.Host}
	for _, e := range memoryEntries(src, time.Time{}) {
		if info, err := os.Stat(e.path); err == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
	}
	return newest
}

// Decide records the user's decision on one item: DecideMany with a single
// choice. source, when not empty, limits the decision to that host's copy.
func Decide(env *core.Env, id, source, decision, note string) error {
	_, err := DecideMany(env, []Choice{{ID: id, Host: source, Decision: decision, Note: note}}, DecideOptions{})
	return err
}

// decisionRecords builds what one decision on a listed item writes: one
// line per record, the parts with a note naming the item they belong to.
//
// A record with Took is a version that was settled because the one of
// another host was brought here. "merged" is not written for a host whose
// list still has entries that are missing here, and such a list is not
// settled either; incomplete reports that this happened.
func decisionRecords(dx *decIndex, head string, records []Record, decision, note, at string, only bool) (updates map[string]Decision, written []Record, incomplete bool) {
	updates = map[string]Decision{}
	merged := false
	for _, r := range records {
		if decision == DecisionMerged && len(r.Elems) > 0 {
			incomplete = true
			continue
		}
		written = append(written, r)
		d := Decision{Decision: decision, Hash: r.Hash, At: at, Note: note, Only: only, Hook: r.Hook}
		if r.Took != "" {
			d.Decision, d.Only, d.Took = DecisionDeclined, true, r.Took
		} else {
			merged = true
		}
		if r.Part {
			d.Note = joinNotes(note, "part of "+head)
		}
		// Entries of a list that were declined stay declined, whatever is
		// decided about the list later.
		d.Elems = dx.declinedElems(r.ID)
		if decision == DecisionDeclined {
			d.Elems = mergeElems(d.Elems, r.Elems)
		}
		updates[r.ID+"@"+r.Host] = d
	}
	if incomplete && !merged {
		return nil, nil, true // nothing was brought here yet
	}
	return updates, written, incomplete
}

// twinID returns the id of the item that describes the same change in
// another kind: setting:enabledPlugins.X ↔ plugin:X and
// setting:extraKnownMarketplaces.X ↔ marketplace:X. "" when there is none.
func twinID(id string) string {
	kind, key, _ := strings.Cut(id, ":")
	switch kind {
	case KindSetting:
		if m, ok := strings.CutPrefix(key, "enabledPlugins."); ok {
			return KindPlugin + ":" + m
		}
		if m, ok := strings.CutPrefix(key, "extraKnownMarketplaces."); ok {
			return KindMarketplace + ":" + m
		}
	case KindPlugin:
		return KindSetting + ":enabledPlugins." + key
	case KindMarketplace:
		return KindSetting + ":extraKnownMarketplaces." + key
	}
	return ""
}

func validKind(k string) bool {
	for _, x := range AllKinds() {
		if x == k {
			return true
		}
	}
	return false
}

func selectKinds(kinds []string) ([]string, error) {
	if len(kinds) == 0 {
		return AllKinds()[:len(AllKinds())-1], nil
	}
	seen := map[string]bool{}
	for _, k := range kinds {
		k = strings.TrimSpace(k)
		switch {
		case k == "all":
			for _, x := range AllKinds()[:len(AllKinds())-1] {
				seen[x] = true
			}
		case validKind(k):
			seen[k] = true
		default:
			return nil, fmt.Errorf("unknown item kind %q; use one of: all, %s", k, strings.Join(AllKinds(), ", "))
		}
	}
	var out []string
	for _, k := range AllKinds() {
		if seen[k] {
			out = append(out, k)
		}
	}
	return out, nil
}

// selectHosts returns the other hosts to compare with, each with what its
// host.json says (OS, user, home; only Host is set when that file is missing
// or damaged). want narrows the list and keeps its order.
func selectHosts(env *core.Env, want []string) ([]core.HostInfo, error) {
	others, err := env.OtherHosts()
	if err != nil {
		return nil, err
	}
	if len(want) == 0 {
		return others, nil
	}
	byName := map[string]core.HostInfo{}
	var names []string
	for _, h := range others {
		byName[h.Host] = h
		names = append(names, h.Host)
	}
	var out []core.HostInfo
	picked := map[string]bool{}
	for _, w := range want {
		w = strings.TrimSpace(w)
		h, known := byName[w]
		switch {
		case w == env.Host:
			return nil, fmt.Errorf("%q is this host; name another host to compare with", w)
		case !known:
			list := "none yet"
			if len(names) > 0 {
				list = strings.Join(names, ", ")
			}
			return nil, fmt.Errorf("there is no mirror of host %q on the exchange (other hosts: %s)", w, list)
		case !picked[w]:
			picked[w] = true
			out = append(out, h)
		}
	}
	return out, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// pass is the result of one comparison run: the listed items, decided ones
// included, and how many differences they were folded from.
type pass struct {
	nodes []*node
	raw   int // differences before parts were attached and instances folded
	dx    *decIndex
	hosts []string // the hosts it compared with, sorted
	// same holds what another host has and this host has too, with the same
	// content: "<id>" and "<id>@<host>" → its hash. Such an entry is no
	// difference.
	same map[string]string
	// gone holds, in the same form, what both hosts had and neither has now.
	gone map[string]bool
	byID map[string]*node // built by find
}

// find returns the listed item that id names: the item itself, the item
// that has it as a part, or (memory notes) the note that has the same text
// under this name.
func (p *pass) find(id string) *node {
	if p.byID == nil {
		p.byID = map[string]*node{}
		for _, n := range p.nodes {
			p.byID[n.it.ID] = n
		}
		for _, n := range p.nodes {
			for _, part := range n.parts {
				if p.byID[part.it.ID] == nil {
					p.byID[part.it.ID] = n
				}
			}
		}
		for _, n := range p.nodes {
			for _, c := range n.all {
				if p.byID[c.it.ID] == nil {
					p.byID[c.it.ID] = n
				}
			}
		}
	}
	if n := p.byID[id]; n != nil {
		return n
	}
	// An id as it is printed (Printable), for a name that holds control
	// characters.
	for real, n := range p.byID {
		if real != id && Printable(real) == id {
			return n
		}
	}
	return nil
}

// run compares this host with the other hosts (all of them, or only the
// ones named) and sorts what differs. A config run always looks at every
// config kind, because an item of one kind can be a part of an item of
// another; a memory run looks at the memory notes only.
func run(env *core.Env, wantHosts []string, memory bool) (*pass, error) {
	if err := env.RequireShare(); err != nil {
		return nil, err
	}
	hosts, err := selectHosts(env, wantHosts)
	if err != nil {
		return nil, err
	}
	p := &pass{dx: newDecIndex(nil), same: map[string]string{}, gone: map[string]bool{}}
	if len(hosts) == 0 {
		return p, nil
	}
	for _, h := range hosts {
		p.hosts = append(p.hosts, h.Host)
	}
	sort.Strings(p.hosts)
	decisions, err := loadDecisions(env)
	if err != nil {
		return nil, err
	}
	p.dx = newDecIndex(decisions)
	ctx := newTriageCtx(env)
	ctx.dx = p.dx
	if memory {
		return p, runMemory(env, ctx, hosts, p)
	}

	cache := loadHashCache(env)
	settled := &settling{bl: loadBaseline(env), seen: map[string]bool{}}
	ctx.bl = settled.bl
	complete := len(wantHosts) == 0
	local := side{env: env, host: env.Host, dir: env.ClaudeDir, json: env.ClaudeJSON, cache: cache, shared: env.Shared()}
	kinds := AllKinds()[:len(AllKinds())-1]
	localInv := map[string]*inventory{}
	for _, kind := range kinds {
		entries, err := collect(local, kind)
		if err != nil {
			return nil, err
		}
		localInv[kind] = newInventory(entries)
	}
	for _, e := range localInv[KindSetting].entries {
		if event, ok := hookEvent(e.key); ok {
			ctx.localHooks[hookKey(event, e.val)] = true
		}
	}
	for _, e := range localInv[KindClaudeMD].entries {
		ctx.localSections = append(ctx.localSections, sectionWords{key: e.key, title: e.title, words: wordSet(e.text)})
	}

	var cands []*cand
	read := &compared{env: env, inv: map[string]map[string]*inventory{}}
	perHost := map[string][]*cand{} // only the hosts that were read completely
	for _, h := range hosts {
		var unread atomic.Bool
		src := side{env: env, host: h.Host, dir: env.ClaudeDirOf(h.Host), json: env.ClaudeJSONOf(h.Host), mirror: true, cache: cache, shared: env.Shared(), unread: &unread}
		read.inv[h.Host] = map[string]*inventory{}
		var own []*cand
		theirDecisions := loadHostDecisions(env, h.Host)
		for _, kind := range kinds {
			// Another host's mirror that is incomplete or damaged simply
			// has nothing to offer for that kind. Its settled pairs are
			// kept: what could not be read is not gone.
			entries, err := collect(src, kind)
			if err != nil {
				unread.Store(true)
			}
			read.inv[h.Host][kind] = newInventory(entries)
			own = append(own, compare(kind, h, env.Host, entries, localInv[kind], p, theirDecisions, settled)...)
		}
		cands = append(cands, own...)
		if unread.Load() {
			complete = false
		} else {
			perHost[h.Host] = own
		}
	}
	others, err := env.OtherHosts()
	if err != nil {
		return nil, err
	}
	for _, h := range hosts {
		if own, ok := perHost[h.Host]; ok {
			cands = append(cands, removedThere(read, h, others, localInv, own, p, settled)...)
		}
	}
	p.raw = len(cands)
	p.nodes = triage(ctx, cands)
	settled.bl.save(settled.seen, complete)
	cache.save(len(wantHosts) == 0)
	return p, nil
}

// runMemory compares the memory notes of the other hosts with the shared
// bank.
func runMemory(env *core.Env, ctx *triageCtx, hosts []core.HostInfo, p *pass) error {
	seenMem := loadSeenMemory(env)
	bank := bankEntries(env)
	inv := newInventory(bank)
	// A note is also the bank's note when only the spelling of its name
	// differs (upper case, "_" for "-").
	for i := range bank {
		if k := normMemoryName(bank[i].key); inv.byKey[k] == nil {
			inv.byKey[k] = &bank[i]
		}
	}
	if all, err := env.Hosts(); err == nil {
		for _, h := range all {
			if h.Home != "" {
				ctx.homeSlugs[core.Slug(h.Home)] = true
			}
		}
	}
	if env.Home != "" {
		ctx.homeSlugs[core.Slug(env.Home)] = true
	}
	var cands []*cand
	for _, h := range hosts {
		src := side{env: env, host: h.Host, dir: env.ClaudeDirOf(h.Host), json: env.ClaudeJSONOf(h.Host), mirror: true}
		cands = append(cands, compare(KindMemory, h, env.Host, memoryEntries(src, seenMem[h.Host]), inv, p, nil, nil)...)
	}
	p.raw = len(cands)
	p.nodes = memTriage(ctx, cands)
	return nil
}

// normMemoryName is the name of a memory note as the bank spells names:
// lower case, "-" for "_".
func normMemoryName(name string) string {
	return strings.ReplaceAll(strings.ToLower(name), "_", "-")
}

// settling collects what one run learns for the baseline: the pairs seen
// settled, and the key of every source entry it looked at.
type settling struct {
	bl   *baseline
	seen map[string]bool
}

// saw notes that the source entry behind key ("<id>@<host>") exists.
func (s *settling) saw(key string) {
	if s != nil {
		s.seen[key] = true
	}
}

// settle records that key was seen settled with these two hashes.
func (s *settling) settle(key, theirs, mine string) {
	if s != nil {
		s.bl.settle(key, theirs, mine)
	}
}

type inventory struct {
	entries []entry
	byKey   map[string]*entry
	hashes  map[string]bool
}

func newInventory(entries []entry) *inventory {
	inv := &inventory{entries: entries, byKey: map[string]*entry{}, hashes: map[string]bool{}}
	for i := range entries {
		e := &entries[i]
		if _, dup := inv.byKey[e.key]; !dup {
			inv.byKey[e.key] = e
		}
		inv.hashes[e.hash] = true
	}
	return inv
}

// compare turns the entries of host h that differ from this host (self)
// into candidates, decided ones included, and notes in p.same what does not
// differ. theirs are h's own decisions, mirrored to its state/ folder.
//
// st, when not nil, learns the settled pairs for the baseline: an item that
// is equal on both hosts, a CLAUDE.md section whose body is here under
// another heading, and an item h adapted from this host's version. Memory
// notes have no baseline.
func compare(kind string, h core.HostInfo, self string, entries []entry, inv *inventory, p *pass, theirs map[string]Decision, st *settling) []*cand {
	host := h.Host
	dx := p.dx
	same := func(src *entry) {
		id := kind + ":" + src.key
		p.same[id], p.same[id+"@"+host] = src.hash, src.hash
	}
	if kind == KindMemory {
		st = nil
	}
	var out []*cand
	for i := range entries {
		src := &entries[i]
		lk := src.key
		if src.localKey != "" {
			lk = src.localKey
		}
		pairKey := kind + ":" + src.key + "@" + host
		st.saw(pairKey)
		loc := inv.byKey[lk]
		if loc == nil && kind == KindMemory {
			loc = inv.byKey[normMemoryName(lk)]
		}
		if loc != nil && loc.hash == src.hash {
			st.settle(pairKey, src.hash, loc.hash)
			same(src)
			continue
		}
		// A CLAUDE.md section moved under another heading is the same rule.
		if kind == KindClaudeMD && inv.hashes[src.hash] {
			st.settle(pairKey, src.hash, src.hash)
			same(src)
			continue
		}
		c := &cand{host: h, src: src, loc: loc}
		if kind == KindSetting {
			if event, ok := hookEvent(src.key); ok {
				c.hookKey = core.HashString(hookKey(event, src.val))
			}
		}
		c.it = Item{
			ID:         kind + ":" + src.key,
			Kind:       kind,
			Source:     host,
			Sources:    []string{host},
			Status:     StatusMissingHere,
			Title:      src.title,
			Class:      src.class,
			SourcePath: src.path,
			LocalPath:  src.localPath,
			Hash:       src.hash,
			Note:       src.note,
		}
		it := &c.it
		if it.Class == "" {
			it.Class = ClassPortable
		}
		if loc != nil {
			it.Status = StatusDiffers
			it.LocalPath = loc.path
			if kind == KindSkill {
				it.Note = joinNotes(it.Note, skillFileNote(loc.files, src.files, "here"))
			}
			// host merged this host's current version and adapted it: its
			// copy is that adaptation, not news for this host.
			if d, ok := theirs[it.ID+"@"+self]; ok && d.Decision == DecisionMerged && d.Hash == loc.hash {
				st.settle(pairKey, src.hash, loc.hash)
				c.adaptedAt = dateOnly(d.At)
				if it.Class == ClassPortable {
					it.Class = ClassOSSpecific
					it.Note = joinNotes(fmt.Sprintf("%s merged this host's version on %s and adapted it there", host, c.adaptedAt), it.Note)
				}
			}
		}
		if d, ok := dx.lookup(it.ID, host, it.Hash); ok {
			d := d
			it.Decision = &d
			switch {
			case d.Hash != it.Hash:
				it.Status = StatusChangedSinceDecision
			case d.Decision == DecisionLater:
				c.later = true
			case isFinal(d):
				c.decided = true
			}
		}
		// Declined with other content on another host: that no was about
		// this item. Text is asked on its own; anything else follows the
		// rule for a declined item that changed.
		if it.Decision == nil && kind != KindClaudeMD && kind != KindRule && kind != KindMemory {
			if d, ok := dx.declinedElsewhere(it.ID, host); ok {
				it.Decision = &d
				it.Status = StatusChangedSinceDecision
				c.declinedElsewhere = true
			}
		}
		// A hook that was declined and edited since has a new id: the
		// decline is found by what the hook does.
		if it.Decision == nil && c.hookKey != "" {
			if d, ok := dx.hookDeclined(c.hookKey); ok {
				it.Decision = &d
				it.Status = StatusChangedSinceDecision
			}
		}
		c.seen = dx.seen(it.ID, host, it.Hash)
		out = append(out, c)
	}
	return out
}

func dateOnly(rfc string) string {
	if t, err := time.Parse(time.RFC3339, rfc); err == nil {
		return t.UTC().Format("2006-01-02")
	}
	return rfc
}

func clip(s string, n int, truncated *bool) string {
	c := core.Truncate(s, n)
	if c != s {
		*truncated = true
	}
	return c
}

func joinNotes(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + "; " + b
}

// skillFileNote names the files that differ between two skill directories;
// where says in which one a file is that the other lacks: "here".
func skillFileNote(mine, theirs map[string]string, where string) string {
	var diffs []string
	for rel, h := range theirs {
		if mine[rel] != h {
			diffs = append(diffs, rel)
		}
	}
	for rel := range mine {
		if _, ok := theirs[rel]; !ok {
			diffs = append(diffs, rel+" (only "+where+")")
		}
	}
	if len(diffs) == 0 {
		return ""
	}
	sort.Strings(diffs)
	const show = 8
	note := "files differ: " + strings.Join(diffs[:min(show, len(diffs))], ", ")
	if len(diffs) > show {
		note += fmt.Sprintf(" (+%d more)", len(diffs)-show)
	}
	return note
}
