package items

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/core/ojson"
)

// This file sorts the differences. Every difference gets exactly one
// disposition, a reason code and a plain sentence:
//
//	ask     a real choice for the user
//	info    worth one line, no decision needed
//	hidden  not shown unless asked for
//
// The rules run in a fixed order and the first one that matches wins. They
// annotate and never drop: what no rule can place is asked.

// Dispositions.
const (
	DispAsk    = "ask"
	DispInfo   = "info"
	DispHidden = "hidden"
)

// Reason codes, one per rule.
const (
	ReasonPartOf             = "part_of"
	ReasonBanned             = "banned"
	ReasonMadeByTool         = "made_by_tool"
	ReasonAdaptedThere       = "adapted_there"
	ReasonChangedHere        = "changed_here"
	ReasonHostSetting        = "host_setting"
	ReasonProjectOnly        = "project_only"
	ReasonNothingToMerge     = "nothing_to_merge"
	ReasonOtherOS            = "other_os"
	ReasonSameHookHere       = "same_hook_here"
	ReasonAddsEntries        = "adds_entries"
	ReasonNothingNew         = "nothing_new"
	ReasonNewerThere         = "newer_there"
	ReasonNewerHere          = "newer_here"
	ReasonChangedThere       = "changed_there"
	ReasonExistsHere         = "exists_here"
	ReasonTextNew            = "text_new"
	ReasonTextDiffers        = "text_differs"
	ReasonOtherOSOnly        = "other_os_only"
	ReasonNeedsMissingFolder = "needs_missing_folder"
	ReasonProvidedByPlugin   = "provided_by_plugin"
	ReasonNew                = "new"
	ReasonDeclinedChanged    = "declined_changed"
	ReasonDeclinedBefore     = "declined_before"
	ReasonMarketplaceAlone   = "marketplace_alone"
	ReasonWrittenElsewhere   = "written_on_other_os"
	ReasonOneProject         = "one_project"
	ReasonMemoryNote         = "memory_note"
	ReasonRemovedThere       = "removed_there"
)

// Flags on an item. The three with a colon carry a value after it.
const (
	FlagOtherOSPaths = "other_os_paths" // the text names paths or programs of another OS
	FlagUpdatedThere = "updated_there"  // only the other host changed it since both were the same
	FlagLater        = "later"          // the user left it for later
	FlagOverlaps     = "overlaps:"      // + title of a section here that says much the same
	FlagNeeds        = "needs:"         // + a path the definition names that is not here
	FlagOwnInstaller = "own_installer:" // + relative path of the skill's own installer
	FlagAlsoAs       = "also_as:"       // + "<host>: <title>": that host has the same text under another heading or name
	FlagRemovedOn    = "removed_on:"    // + a host that had it like this one and removed it, on an item that another host offers
	FlagLauncher     = "launcher:"      // + what to take off an MCP definition written for Windows: "the cmd /c launcher"
)

// Memory tiers.
const (
	TierLikely = "likely"  // the user's preferences and feedback
	TierOther  = "other"   // the rest
	TierInBank = "in_bank" // the shared notes have one of this name with another text
)

// NoteInfoOnly is the note of a record that holds no decision, only the
// mark that an information item was shown (see Decision.Seen). Such an item
// is mentioned again when it changes, and it is judged afresh when it stops
// being information.
const NoteInfoOnly = "information only"

// The groups hidden items are counted in.
const (
	HiddenWorksHere  = "other versions of things that already work here"
	HiddenOSSpecific = "specific to one host"
	HiddenNothing    = "nothing to merge"
	HiddenOneProject = "notes of one project"
)

// HiddenGroups lists the groups of hidden config items in display order.
func HiddenGroups() []string {
	return []string{HiddenWorksHere, HiddenOSSpecific, HiddenNothing}
}

// HiddenCount words n hidden items of a group: "2 specific to one host".
func HiddenCount(group string, n int) string {
	if n == 1 && group == HiddenWorksHere {
		group = "other version of something that already works here"
	}
	return fmt.Sprintf("%d %s", n, group)
}

// HiddenGroup names the group a hidden item with this reason is counted in.
func HiddenGroup(reason string) string {
	switch reason {
	case ReasonExistsHere, ReasonNewerHere, ReasonChangedHere, ReasonAdaptedThere, ReasonSameHookHere:
		return HiddenWorksHere
	case ReasonHostSetting, ReasonOtherOS, ReasonProjectOnly:
		return HiddenOSSpecific
	case ReasonOneProject:
		return HiddenOneProject
	}
	return HiddenNothing
}

// kindNouns gives the singular and plural wording of each item kind.
var kindNouns = map[string][2]string{
	KindClaudeMD:    {"CLAUDE.md rule", "CLAUDE.md rules"},
	KindSetting:     {"setting", "settings"},
	KindSkill:       {"skill", "skills"},
	KindAgent:       {"agent", "agents"},
	KindCommand:     {"command", "commands"},
	KindRule:        {"rule file", "rule files"},
	KindPlugin:      {"plugin", "plugins"},
	KindMarketplace: {"marketplace", "marketplaces"},
	KindMCP:         {"MCP server", "MCP servers"},
	KindHookScript:  {"hook script", "hook scripts"},
	KindMemory:      {"memory note", "memory notes"},
}

// KindNoun is the plain word for n items of a kind: KindNoun("mcp", 2) is
// "MCP servers". The number itself is not part of it.
func KindNoun(kind string, n int) string {
	nouns, ok := kindNouns[kind]
	if !ok {
		return kind
	}
	if n == 1 {
		return nouns[0]
	}
	return nouns[1]
}

// triageCtx is what the sorting of differences knows about this host for
// one run.
type triageCtx struct {
	selfOS string // this host's OS, from env.OS
	home   string // this host's home folder
	probe  prober

	self      string    // this host's name
	claudeDir string    // this host's Claude folder
	dx        *decIndex // this host's decisions
	bl        *baseline // settled pairs; nil means none
	// localHooks holds the key (hookKey) of every hook set on this host.
	localHooks map[string]bool
	// localSections are the word sets of this host's CLAUDE.md sections.
	localSections []sectionWords
	// homeSlugs holds the project folder name of every known home folder
	// (every host on the share and this one).
	homeSlugs map[string]bool
}

type sectionWords struct {
	key, title string
	words      map[string]bool
}

// probeFor builds the prober of a run. Tests replace it to play another
// machine.
var probeFor = func(env *core.Env) prober { return newMemoProber(osProber{}) }

// newTriageCtx builds the context of the real host. Tests replace probe (and
// selfOS and home) to play another machine.
func newTriageCtx(env *core.Env) *triageCtx {
	return &triageCtx{
		selfOS: env.OS, home: env.Home, probe: probeFor(env),
		self: env.Host, claudeDir: env.ClaudeDir,
		dx:         newDecIndex(nil),
		localHooks: map[string]bool{}, homeSlugs: map[string]bool{},
	}
}

// cand is one difference from one host while it is being sorted.
type cand struct {
	it       Item
	host     core.HostInfo
	src, loc *entry
	decided  bool // a final decision covers exactly this content
	later    bool // left for later with exactly this content
	// adaptedAt is set when the source host merged this host's current
	// version and adapted it (the date of that decision).
	adaptedAt string
	elems     []string // adds_entries: hashes of the entries offered
	adds      any      // adds_entries: the entries offered, in the order of elems
	seen      seenState
	// declinedElsewhere: the user declined this item with other content
	// from another host; it.Decision is that decision.
	declinedElsewhere bool
	// hookKey names what a hook entry does (the hash of hookKey); "" for
	// anything else.
	hookKey string
	// events are the further events the same hook is set under on this
	// host; those entries are parts of this one.
	events []string
	// removed: the source host had it like this one and has it no longer;
	// src is this host's entry then, and loc is nil. adapted: that host had
	// its own version of it.
	removed, adapted bool

	head  *cand // the item this one is a part of
	parts []*cand
}

// key is the key of its decisions, and of its settled pair unless it is a
// removal.
func (c *cand) key() string { return c.recID() + "@" + c.host.Host }

// node is one listed item after folding: the instance that speaks for it,
// every instance it stands for and every part that comes with them.
type node struct {
	it    Item
	prim  *cand
	insts []*cand // the instances it stands for now
	parts []*cand // the parts that come with those
	all   []*cand // every instance of the item, ones decided earlier included
	// main are the instances with the content that is shown; the others are
	// other versions. Memory notes have none.
	main map[*cand]bool
}

// decIndex is the decisions file with the lookups the sorting needs.
type decIndex struct {
	all     map[string]Decision
	byID    map[string][]string // item id → hosts with a decision on it, sorted
	memHash map[string][]string // memory notes, CLAUDE.md sections and rule files: body hash → decision keys, sorted
	byHook  map[string][]string // hook entries: Decision.Hook → decision keys, sorted
}

func newDecIndex(all map[string]Decision) *decIndex {
	x := &decIndex{all: all, byID: map[string][]string{}, memHash: map[string][]string{}, byHook: map[string][]string{}}
	for key, d := range all {
		i := strings.LastIndexByte(key, '@')
		if i <= 0 {
			continue
		}
		id, host := key[:i], key[i+1:]
		x.byID[id] = append(x.byID[id], host)
		if strings.HasPrefix(id, KindMemory+":") || strings.HasPrefix(id, KindClaudeMD+":") || strings.HasPrefix(id, KindRule+":") {
			x.memHash[d.Hash] = append(x.memHash[d.Hash], key)
		}
		if d.Hook != "" {
			x.byHook[d.Hook] = append(x.byHook[d.Hook], key)
		}
	}
	for _, keys := range x.byHook {
		sort.Strings(keys)
	}
	for _, hosts := range x.byID {
		sort.Strings(hosts)
	}
	for _, keys := range x.memHash {
		sort.Strings(keys)
	}
	return x
}

// isFinal reports whether a record is a final decision of the user. A
// record that only marks an information item as seen never is, whatever it
// says (earlier versions wrote such marks as "declined").
func isFinal(d Decision) bool {
	return (d.Decision == DecisionMerged || d.Decision == DecisionDeclined) && !seenOnly(d)
}

// seenState is what the decisions file says about an information item that
// was noted as seen.
type seenState struct {
	// ok: this content was noted as seen, for reason ("" is any reason) at
	// the time at.
	ok         bool
	reason, at string
	// before is the time other content of the item was noted as seen.
	before string
}

// seen looks for the mark that item id from host was noted as seen with
// content hash: on this host's copy, or on the same item with the same
// content from another host.
func (x *decIndex) seen(id, host, hash string) seenState {
	var st seenState
	own, hasOwn := x.all[id+"@"+host]
	if h, reason, at, ok := seenMark(own); hasOwn && ok {
		if h == hash {
			return seenState{ok: true, reason: reason, at: at}
		}
		st.before = at
	}
	for _, other := range x.byID[id] {
		if other == host {
			continue
		}
		if h, reason, at, ok := seenMark(x.all[id+"@"+other]); ok && h == hash {
			return seenState{ok: true, reason: reason, at: at}
		}
	}
	return st
}

// lookup finds the decision that applies to item id from host with content
// hash. A decision counts when it was made on exactly this content: for
// this host's copy, or for the same item with the same content on another
// host (for memory notes: the same text under any name). When there is
// none, the decision on other content of this item from this host is
// returned; its Hash then differs from hash.
func (x *decIndex) lookup(id, host, hash string) (Decision, bool) {
	own, hasOwn := x.all[id+"@"+host]
	// A record that only marks the item as seen is no decision.
	hasOwn = hasOwn && !seenOnly(own)
	if hasOwn && own.Hash == hash {
		return own, true
	}
	// The same content decided elsewhere: a final decision before one that
	// only left it for later.
	var match *Decision
	consider := func(key string) (final bool) {
		d := x.all[key]
		if d.Hash != hash || seenOnly(d) {
			return false
		}
		if isFinal(d) || match == nil {
			match = &d
		}
		return isFinal(d)
	}
	final := false
	for _, h := range x.byID[id] {
		if final = consider(id + "@" + h); final {
			break
		}
	}
	if !final && (strings.HasPrefix(id, KindMemory+":") || strings.HasPrefix(id, KindClaudeMD+":") || strings.HasPrefix(id, KindRule+":")) {
		// The same text under another name: a memory note, a CLAUDE.md
		// section under another heading, a rule file under another name.
		for _, key := range x.memHash[hash] {
			if strings.HasPrefix(key, id[:strings.IndexByte(id, ':')+1]) && consider(key) {
				break
			}
		}
	}
	if match != nil {
		return *match, true
	}
	return own, hasOwn
}

// partNoteRE finds the note of a record that was written for a part of
// another item.
var partNoteRE = regexp.MustCompile(`(?:^|; )part of [a-z_]+:`)

// declinedElsewhere returns the user's decline of item id from another host
// than host, whatever its content: the newest one. A record that was only
// written for a part of a declined item does not count, and neither does a
// decline that was made for one host's copy alone.
func (x *decIndex) declinedElsewhere(id, host string) (Decision, bool) {
	var best Decision
	found := false
	for _, other := range x.byID[id] {
		if other == host {
			continue
		}
		d := x.all[id+"@"+other]
		if d.Decision != DecisionDeclined || d.Only || seenOnly(d) || partNoteRE.MatchString(d.Note) {
			continue
		}
		if !found || newerThan(d.At, best.At) {
			best, found = d, true
		}
	}
	return best, found
}

// hookDeclined returns the user's decline of a hook entry that does the
// same as the one named by hook (Decision.Hook), whatever its id and its
// host: the newest one. A record written for a part of a declined item does
// not count.
func (x *decIndex) hookDeclined(hook string) (Decision, bool) {
	var best Decision
	found := false
	for _, key := range x.byHook[hook] {
		d := x.all[key]
		if d.Decision != DecisionDeclined || seenOnly(d) || partNoteRE.MatchString(d.Note) {
			continue
		}
		if !found || newerThan(d.At, best.At) {
			best, found = d, true
		}
	}
	return best, found
}

// declinedElems returns the entries of a list setting that were declined
// before, whichever host offered them.
func (x *decIndex) declinedElems(id string) []string {
	var out []string
	for _, h := range x.byID[id] {
		out = mergeElems(out, x.all[id+"@"+h].Elems)
	}
	return out
}

// triage sorts the differences of one run: it attaches parts to their
// heads, judges every remaining instance with the ordered rules, applies
// the rules for earlier decisions and for marketplaces, folds the instances
// of one item together and sorts the result.
func triage(ctx *triageCtx, cands []*cand) []*node {
	var offered []*cand
	for _, c := range cands {
		if !c.removed {
			offered = append(offered, c)
		}
	}
	attachParts(offered)
	attachRemovedTwins(cands)
	for _, c := range cands {
		if c.head == nil && c.removed {
			c.judgeRemoved()
			c.noteSeen()
		} else if c.head == nil {
			ctx.judge(c)
			ctx.afterDecline(c)
			c.noteSeen()
		}
	}
	foldHookEvents(cands)
	attachMarketplaces(cands)
	for _, c := range cands {
		if c.removed {
			c.wordRemoved(&c.it)
		} else {
			c.it.Summary = Printable(summarize(c))
		}
		if c.later {
			c.it.Flags = append(c.it.Flags, FlagLater)
		}
	}
	for _, c := range cands {
		if h := c.head; h != nil {
			c.it.Disposition = h.it.Disposition
			c.it.Reason = ReasonPartOf
			c.it.Why = "part of " + h.it.ID
			c.it.PartOf = h.it.ID
			c.it.Flags = nil
			c.decided, c.later = h.decided, h.later
		}
	}
	nodes := collapse(ctx, cands)
	sortNodes(nodes)
	return nodes
}

// attach makes part a part of head. Parts that part already has move to
// head with it.
func attach(part, head *cand) {
	if part == head || part.head != nil || head.head != nil {
		return
	}
	part.head = head
	head.parts = append(head.parts, part)
	for _, sub := range part.parts {
		sub.head = head
		head.parts = append(head.parts, sub)
	}
	part.parts = nil
}

// foldHookEvents makes one item of a hook that a host has set under several
// events with the same content: the entry with the first id speaks for it,
// the others are its parts, and its summary names every event. Only entries
// that are listed (to review or for information) and not decided are
// folded.
func foldHookEvents(cands []*cand) {
	groups := map[string][]*cand{}
	for _, c := range cands {
		if c.head != nil || c.decided || c.hookKey == "" || c.it.Disposition == DispHidden || len(c.parts) > 0 {
			continue
		}
		key := strings.Join([]string{c.host.Host, c.src.hash, c.it.Disposition, c.it.Reason, fmt.Sprint(c.later)}, "\x00")
		groups[key] = append(groups[key], c)
	}
	for _, g := range groups {
		if len(g) < 2 {
			continue
		}
		sort.Slice(g, func(i, j int) bool { return g[i].it.ID < g[j].it.ID })
		head := g[0]
		for _, c := range g[1:] {
			if event, ok := hookEvent(c.src.key); ok {
				head.events = append(head.events, event)
			}
			attach(c, head)
		}
	}
}

// hostIndex holds, for one source host, the differences other differences
// can be a part of.
type hostIndex struct {
	skills     map[string]*cand // missing here, by name
	skillNames []string
	// skillsHere are the skills that this host has too, with other content.
	// A hook or status line that runs their files follows them.
	skillsHere     map[string]*cand
	skillHereNames []string
	hookScripts    map[string]*cand // missing here, by file
	scriptNames    []string
	plugins        map[string]*cand
	markets        map[string]*cand
}

// attachParts finds, per source host, the differences that only make sense
// together with another one: the setting that switches a plugin on, the
// hooks and status line that run a skill's or a hook script's files, the
// agents and commands a skill carries, and a skill's override setting.
func attachParts(cands []*cand) {
	idx := map[string]*hostIndex{}
	of := func(host string) *hostIndex {
		h := idx[host]
		if h == nil {
			h = &hostIndex{skills: map[string]*cand{}, skillsHere: map[string]*cand{}, hookScripts: map[string]*cand{}, plugins: map[string]*cand{}, markets: map[string]*cand{}}
			idx[host] = h
		}
		return h
	}
	for _, c := range cands {
		h := of(c.host.Host)
		switch c.it.Kind {
		case KindSkill:
			if c.loc == nil {
				h.skills[c.src.key] = c
				h.skillNames = append(h.skillNames, c.src.key)
			} else {
				h.skillsHere[c.src.key] = c
				h.skillHereNames = append(h.skillHereNames, c.src.key)
			}
		case KindHookScript:
			if c.loc == nil {
				h.hookScripts[c.src.key] = c
				h.scriptNames = append(h.scriptNames, c.src.key)
			}
		case KindPlugin:
			h.plugins[c.src.key] = c
		case KindMarketplace:
			h.markets[c.src.key] = c
		}
	}
	for _, h := range idx {
		sort.Strings(h.skillNames)
		sort.Strings(h.skillHereNames)
		sort.Strings(h.scriptNames)
	}
	for _, c := range cands {
		h := of(c.host.Host)
		key := c.src.key
		switch c.it.Kind {
		case KindSetting:
			if name, ok := strings.CutPrefix(key, "enabledPlugins."); ok {
				if head := h.plugins[name]; head != nil {
					attach(c, head)
				}
				continue
			}
			if name, ok := strings.CutPrefix(key, "extraKnownMarketplaces."); ok {
				if head := h.markets[name]; head != nil {
					attach(c, head)
				}
				continue
			}
			if c.it.Class == ClassToolInjected || c.it.Class == ClassBanned {
				continue
			}
			top, rest, _ := strings.Cut(key, ".")
			switch {
			case top == "hooks" || key == "statusLine":
				text := unifiedStrings(c.src.val)
				// A skill that is missing here comes first; then a skill
				// that is here in another version (its installer or update
				// brings its hooks, they are no question of their own);
				// then a hook script.
				if head := firstNamed(text, "skills/", "/", h.skillNames, h.skills); head != nil {
					attach(c, head)
				} else if head := firstNamed(text, "skills/", "/", h.skillHereNames, h.skillsHere); head != nil {
					attach(c, head)
				} else if head := firstNamed(text, "hooks/", "", h.scriptNames, h.hookScripts); head != nil {
					attach(c, head)
				}
			case top == "skillOverrides" && rest != "" && !strings.Contains(rest, ":"):
				if head := h.skills[rest]; head != nil {
					attach(c, head)
				}
			}
		case KindAgent, KindCommand:
			dir := "agents/"
			if c.it.Kind == KindCommand {
				dir = "commands/"
			}
			for _, name := range h.skillNames {
				if _, ok := h.skills[name].src.files[dir+key]; ok {
					attach(c, h.skills[name])
					break
				}
			}
		}
	}
}

// firstNamed returns the first head, by name, whose path prefix+name+suffix
// appears in text.
func firstNamed(text, prefix, suffix string, names []string, heads map[string]*cand) *cand {
	if text == "" {
		return nil
	}
	for _, name := range names {
		if strings.Contains(text, prefix+name+suffix) {
			return heads[name]
		}
	}
	return nil
}

// unifiedStrings joins every string inside a JSON value, one per line, with
// backslashes turned into slashes.
func unifiedStrings(v any) string {
	var sb strings.Builder
	var walk func(any)
	walk = func(v any) {
		switch t := v.(type) {
		case string:
			sb.WriteString(strings.ReplaceAll(t, `\`, "/"))
			sb.WriteByte('\n')
		case []any:
			for _, x := range t {
				walk(x)
			}
		case *ojson.Object:
			for _, k := range t.Keys() {
				x, _ := t.Get(k)
				walk(x)
			}
		}
	}
	walk(v)
	return sb.String()
}

// attachMarketplaces handles a marketplace that is missing here: it comes
// with a plugin from it that is asked, on the same host before any other
// host; when no plugin from it is offered at all it is only worth a line of
// information.
func attachMarketplaces(cands []*cand) {
	asked := map[string][]*cand{} // host → asked plugins, in id order
	var everywhere []*cand        // the same, of every host
	for _, c := range cands {
		if c.it.Kind == KindPlugin && c.head == nil && c.it.Disposition == DispAsk && !c.decided {
			asked[c.host.Host] = append(asked[c.host.Host], c)
			everywhere = append(everywhere, c)
		}
	}
	for _, list := range asked {
		sort.Slice(list, func(i, j int) bool { return list[i].it.ID < list[j].it.ID })
	}
	sort.SliceStable(everywhere, func(i, j int) bool {
		if everywhere[i].host.Host != everywhere[j].host.Host {
			return everywhere[i].host.Host < everywhere[j].host.Host
		}
		return everywhere[i].it.ID < everywhere[j].it.ID
	})
	for _, c := range cands {
		if c.it.Kind != KindMarketplace || c.head != nil || c.it.Reason != ReasonNew {
			continue
		}
		var head *cand
		for _, p := range append(append([]*cand{}, asked[c.host.Host]...), everywhere...) {
			if strings.HasSuffix(p.src.key, "@"+c.src.key) {
				head = p
				break
			}
		}
		if head != nil {
			attach(c, head)
			continue
		}
		c.it.Disposition, c.it.Reason = DispInfo, ReasonMarketplaceAlone
		c.it.Why = fmt.Sprintf("known on %s; no plugin from it is offered", c.host.Host)
		c.it.Flags = nil
	}
}

// osTitle is the name of an OS as people write it.
func osTitle(osName string) string {
	switch osName {
	case osWindows:
		return "Windows"
	case "linux":
		return "Linux"
	case "darwin":
		return "macOS"
	}
	return ""
}

// foreignName names the OS that foreign markers belong to, seen from this
// host: Windows on Linux and macOS; Linux or macOS on Windows.
func (ctx *triageCtx) foreignName(srcOS string) string {
	if ctx.selfOS != osWindows {
		return "Windows"
	}
	if srcOS == "linux" || srcOS == "darwin" {
		return osTitle(srcOS)
	}
	return "Linux or macOS"
}

// bakRE matches the ending ".bak" in a file name: at its end, or followed by
// a date, a number or another ending ("x.md.bak", "x.bak.md",
// "x.md.bak-20261219", "x.bak2"). A name that merely holds the letters, such
// as "team.bakery.md", is no backup.
var bakRE = regexp.MustCompile(`\.bak(?:[._~-]|[0-9]|$)`)

// backupName reports whether a file name says it is a backup copy.
func backupName(name string) bool {
	l := strings.ToLower(baseName(name))
	if bakRE.MatchString(l) {
		return true
	}
	for _, suf := range []string{"~", ".orig", ".old"} {
		if strings.HasSuffix(l, suf) {
			return true
		}
	}
	return false
}

// hookEvent returns the event of a hook entry setting ("hooks.<event>.<id>").
func hookEvent(key string) (string, bool) {
	parts := strings.SplitN(key, ".", 3)
	if len(parts) != 3 || parts[0] != "hooks" {
		return "", false
	}
	return parts[1], true
}

// foreignHooksOnly counts the hook entries among parts when every one of
// them is made for the OS that selfOS is not; 0 when there is none, or when
// one of them could run here.
func foreignHooksOnly(selfOS string, parts []*cand) int {
	hooks := 0
	for _, p := range parts {
		if _, ok := hookEvent(p.src.key); !ok || p.it.Kind != KindSetting {
			continue
		}
		if !foreignHook(selfOS, p.src.val) {
			return 0
		}
		hooks++
	}
	return hooks
}

// judge gives one difference its disposition: rules 1 to 18, first match
// wins.
func (ctx *triageCtx) judge(c *cand) {
	it := &c.it
	src, loc := c.src, c.loc
	host := c.host.Host
	srcOS := c.host.OS
	otherOS := srcOS != ctx.selfOS // an unknown source OS counts as another
	missing := loc == nil
	text := it.Kind == KindClaudeMD || it.Kind == KindRule
	top, _, _ := strings.Cut(src.key, ".")
	pr, hasPair := ctx.bl.get(c.key())
	set := func(disp, reason, why string) {
		it.Disposition, it.Reason, it.Why = disp, reason, why
	}
	unknownOS := func(why string) (string, string) {
		if srcOS == "" {
			return DispInfo, why + " (source OS unknown)"
		}
		return DispHidden, why
	}

	// 1: blocked in exchange.json.
	if it.Class == ClassBanned {
		set(DispInfo, ReasonBanned, fmt.Sprintf("blocked in exchange.json: do not install it; remove it on %s", host))
		return
	}
	// 2: written by a tool.
	if it.Class == ClassToolInjected {
		set(DispHidden, ReasonMadeByTool, "written by a tool; installing that tool here creates it")
		return
	}
	// A skill that is here and has a higher version there is worth one line,
	// also when the other host once took this host's version (rule 3) or the
	// two were the same before (rule 4): it was upgraded there since.
	newer, older := false, false
	if it.Kind == KindSkill && !missing && src.version != "" && loc.version != "" && src.versionKind == loc.versionKind {
		if cmp, ok := compareVersions(src.version, loc.version); ok {
			newer, older = cmp > 0, cmp < 0
		}
	}
	if newer {
		set(DispInfo, ReasonNewerThere, fmt.Sprintf("newer version on %s (%s, here %s); update it with its own installer, do not copy files", host, src.version, loc.version))
		it.Detail = fmt.Sprintf("%s %s, here %s", host, src.version, loc.version)
		return
	}
	// 3: the other host took this host's version and adapted it.
	if c.adaptedAt != "" {
		set(DispHidden, ReasonAdaptedThere, fmt.Sprintf("%s took this host's version and adapted it", host))
		return
	}
	// 4: only this host changed it since both were the same.
	if hasPair && pr.T == src.hash {
		set(DispHidden, ReasonChangedHere, "only this host changed it since both were the same")
		return
	}
	// 5: settings every host keeps for itself. From a host with this OS, for
	// a setting that is not set here at all, it is worth one line: nothing
	// here would be replaced.
	if it.Kind == KindSetting && osSpecificSettings[top] {
		if missing && srcOS != "" && !otherOS {
			set(DispInfo, ReasonHostSetting, fmt.Sprintf("kept per host; set on %s and not set here", host))
			it.Detail = "on " + host
			return
		}
		set(DispHidden, ReasonHostSetting, "kept per host")
		return
	}
	// 6: bound to a project folder that is not here.
	if it.Kind == KindMCP && src.project != "" && !ctx.probe.DirExists(filepath.FromSlash(src.project)) ||
		it.Kind == KindPlugin && src.projectOnly {
		set(DispHidden, ReasonProjectOnly, "belongs to a project folder that is not on this host")
		return
	}
	// 7: nothing to merge.
	if it.Kind == KindPlugin && missing && src.enabled != nil && !*src.enabled {
		set(DispHidden, ReasonNothingToMerge, "switched off there and not installed here")
		return
	}
	switch it.Kind {
	case KindAgent, KindCommand, KindRule, KindHookScript:
		if backupName(src.key) {
			set(DispHidden, ReasonNothingToMerge, "a backup copy")
			return
		}
	}
	// 8: hooks and hook scripts made for the other OS.
	if otherOS {
		foreign := false
		switch {
		case it.Kind == KindSetting && top == "hooks":
			foreign = foreignHook(ctx.selfOS, src.val)
		case it.Kind == KindHookScript && missing && ctx.selfOS != osWindows:
			// A Windows script by its name, or a script in any language
			// (Python, JavaScript) whose text shows signs of Windows and
			// none of Linux or macOS.
			l := strings.ToLower(src.key)
			for _, ext := range winProgramExts {
				foreign = foreign || strings.HasSuffix(l, ext)
			}
			foreign = foreign || countMarkers(winMarkers, src.text, 1) > 0 && countMarkers(unixMarkers, src.text, 1) == 0
		case it.Kind == KindHookScript && missing:
			// Seen from Windows: a shell script by its name, or any sign of
			// Linux or macOS in its text (a "#!/" line, "~/", sudo, …).
			foreign = strings.HasSuffix(strings.ToLower(src.key), ".sh") || countMarkers(unixMarkers, src.text, 1) > 0
		}
		name := ctx.foreignName(srcOS)
		if foreign {
			disp, why := unknownOS(fmt.Sprintf("made for %s: runs %s programs or paths", name, name))
			set(disp, ReasonOtherOS, why)
			return
		}
		// A hook script that shows no sign of its OS, with nothing but hooks
		// made for the other OS to run it: such a hook alone is never asked,
		// so it is not asked as a part either. The script may still run
		// here: one line of information, not out of sight.
		if n := foreignHooksOnly(ctx.selfOS, c.parts); n > 0 && it.Kind == KindHookScript && missing {
			why := fmt.Sprintf("the hook that runs it is made for %s; the script itself may run here", name)
			if n > 1 {
				why = fmt.Sprintf("the hooks that run it are made for %s; the script itself may run here", name)
			}
			if srcOS == "" {
				why += " (source OS unknown)"
			}
			set(DispInfo, ReasonOtherOS, why)
			return
		}
	}
	// 9: the same hook is already set here.
	if it.Kind == KindSetting {
		if event, ok := hookEvent(src.key); ok && ctx.localHooks[hookKey(event, src.val)] {
			set(DispHidden, ReasonSameHookHere, "the same hook is already set here")
			return
		}
	}
	// 10: list settings are compared entry by entry; only additions count.
	if it.Kind == KindSetting && !missing {
		declined := ctx.dx.declinedElems(it.ID)
		adds, hashes, _, ok := settingAdditions(src.key, src.val, loc.val, declined)
		_, isList := src.val.([]any)
		if ok && (len(hashes) > 0 || isList) && c.declinedElsewhere {
			// Entries are judged one by one, whichever host offered them. A
			// decline of another host's list says nothing about this host's
			// list as a whole.
			it.Decision, it.Status, c.declinedElsewhere = nil, StatusDiffers, false
		}
		switch {
		case ok && len(hashes) > 0:
			c.elems, c.adds = hashes, adds
			it.Adds = prettyJSON(adds)
			set(DispAsk, ReasonAddsEntries, fmt.Sprintf("adds %s to %s; nothing here is removed", entries(len(hashes)), src.key))
			return
		case ok && isList:
			n, here := countElements(src.val), countElements(loc.val)
			why := fmt.Sprintf("nothing new: its %s already among the %d here", isAre(n), here)
			// Only when one of its own entries was declined does the line
			// say so.
			if _, missing, _, _ := settingAdditions(src.key, src.val, loc.val, nil); len(declined) > 0 && len(missing) > 0 {
				why = fmt.Sprintf("nothing new: its %s already here or declined before", isAre(n))
			}
			set(DispHidden, ReasonNothingNew, why)
			return
		}
	}
	// 11: a skill with a version on both sides. The higher version there was
	// placed before rule 3.
	if older {
		set(DispHidden, ReasonNewerHere, fmt.Sprintf("this host has the newer version (%s, there %s)", loc.version, src.version))
		return
	}
	// 12: it is here, and only the other host changed it since.
	if !text && !missing && hasPair && pr.M == loc.hash && pr.T != src.hash {
		set(DispInfo, ReasonChangedThere, fmt.Sprintf("changed on %s since both were the same; this host keeps its own", host))
		return
	}
	// 13: it is here. What exists here is never offered for replacement.
	if !text && !missing {
		set(DispHidden, ReasonExistsHere, "already here; this host keeps its own")
		return
	}
	// 14: CLAUDE.md sections and rule files are always a choice.
	if text {
		if missing {
			set(DispAsk, ReasonTextNew, "new, not on this host")
		} else {
			set(DispAsk, ReasonTextDiffers, "differs from the one here")
			if hasPair && pr.M == loc.hash && pr.T != src.hash {
				it.Flags = append(it.Flags, FlagUpdatedThere)
			}
		}
		if foreignAny(ctx.selfOS, src.text) {
			it.Flags = append(it.Flags, FlagOtherOSPaths)
		}
		if it.Kind == KindClaudeMD {
			if title := ctx.overlap(src); title != "" {
				it.Flags = append(it.Flags, FlagOverlaps+title)
			}
		}
		return
	}
	// From here on the item is missing on this host.
	// 15: made for the other OS only. An MCP server that only starts the
	// way Windows starts programs (cmd /c, npx.cmd) would run here without
	// that: it stays a choice, with a note.
	launcher := ""
	if otherOS {
		only := false
		switch it.Kind {
		case KindMCP:
			only, launcher = foreignMCP(ctx.selfOS, src.val)
		case KindSetting:
			// A hook made for the other OS was placed by rule 8.
			only = foreignJSON(ctx.selfOS, src.val)
		case KindSkill, KindAgent, KindCommand:
			only = madeForOtherOS(ctx.selfOS, src)
		}
		if only {
			set(DispInfo, ReasonOtherOSOnly, fmt.Sprintf("made for %s only", ctx.foreignName(srcOS)))
			return
		}
		// A hook written on another OS that shows no sign of either OS may
		// or may not run here. That is worth a line, not a question. (From
		// a host whose OS is not known it stays a question.)
		if it.Kind == KindSetting && top == "hooks" && srcOS != "" {
			from := osTitle(srcOS)
			if from == "" {
				from = "another OS"
			}
			set(DispInfo, ReasonWrittenElsewhere, fmt.Sprintf("a hook written on %s; check that it runs here before you use it", from))
			it.Detail = "on " + host
			return
		}
	}
	if it.Kind == KindSkill {
		// 16: it works on folders of the other host's home.
		if gone := missingHomeFolders(ctx, src.refs, c.host); len(gone) > 0 {
			for i, f := range gone {
				gone[i] = "~/" + f
			}
			why := fmt.Sprintf("needs %s, which is not on this host", gone[0])
			if len(gone) > 1 {
				why = fmt.Sprintf("needs %s, which are not on this host", andList(gone))
			}
			set(DispInfo, ReasonNeedsMissingFolder, why)
			it.Detail = strings.Join(gone, ", ")
			return
		}
		// 17: a plugin here brings a skill of this name.
		if ctx.pluginProvides(src.key) {
			set(DispInfo, ReasonProvidedByPlugin, "a plugin here already provides a skill of this name")
			return
		}
	}
	// 18: new here. What the rules cannot place is asked, never dropped.
	set(DispAsk, ReasonNew, "new, not on this host")
	if launcher != "" {
		it.Flags = append(it.Flags, FlagLauncher+launcher)
	}
	if it.Kind == KindMCP || it.Kind == KindSetting {
		if p := missingAbsPath(ctx, src.val, c.host); p != "" {
			it.Flags = append(it.Flags, FlagNeeds+p)
		}
	}
	if it.Kind == KindSkill && src.installer != "" {
		it.Flags = append(it.Flags, FlagOwnInstaller+src.installer)
	}
	// A text with more signs of the other OS than of this one that is not
	// "made for the other OS only" stays a question, with a note: the paths
	// or programs it names need a look before it is used here. So does a
	// hook script with a hook made for the other OS.
	switch it.Kind {
	case KindSkill, KindAgent, KindCommand, KindHookScript:
		foreign := leansForeign(ctx.selfOS, src)
		for _, p := range c.parts {
			if _, ok := hookEvent(p.src.key); ok && it.Kind == KindHookScript && p.it.Kind == KindSetting {
				foreign = foreign || foreignHook(ctx.selfOS, p.src.val)
			}
		}
		if foreign {
			it.Flags = append(it.Flags, FlagOtherOSPaths)
		}
	}
}

// afterDecline is the rule for an item that was declined and has changed on
// the source since: text is asked again; anything else is one line of
// information, and what was only information stays out of sight.
func (ctx *triageCtx) afterDecline(c *cand) {
	it := &c.it
	d := it.Decision
	if it.Status != StatusChangedSinceDecision || d == nil || d.Decision != DecisionDeclined || d.Took != "" || seenOnly(*d) {
		return
	}
	if it.Kind == KindClaudeMD || it.Kind == KindRule || it.Reason == ReasonAddsEntries {
		return
	}
	switch it.Disposition {
	case DispAsk:
		it.Disposition, it.Reason = DispInfo, ReasonDeclinedChanged
		it.Why = fmt.Sprintf("declined on %s; changed on %s since", dateOnly(d.At), c.host.Host)
		it.Detail = fmt.Sprintf("declined on %s, changed on %s", dateOnly(d.At), c.host.Host)
		if c.declinedElsewhere {
			it.Why = fmt.Sprintf("declined on %s; %s has another version", dateOnly(d.At), c.host.Host)
			it.Detail = fmt.Sprintf("declined on %s, another version on %s", dateOnly(d.At), c.host.Host)
		}
		it.Flags = nil
	case DispInfo:
		it.Disposition, it.Reason = DispHidden, ReasonDeclinedBefore
		it.Why = "declined before; still not for this host"
		it.Detail = ""
		it.Flags = nil
	}
}

// noteSeen applies the mark that an information item was noted as seen. The
// mark counts only while the item is information with the content and for
// the reason it was shown with: then the line is not repeated. An item that
// became a choice, or is information for another reason now, is listed.
func (c *cand) noteSeen() {
	it := &c.it
	if c.decided || it.Disposition != DispInfo {
		return
	}
	switch s := c.seen; {
	case s.ok && (s.reason == "" || s.reason == it.Reason):
		c.decided = true
		it.SeenAt = s.at
	case s.ok:
		it.SeenBefore = s.at
	case s.before != "":
		it.SeenBefore = s.before
	}
}

// pluginProvides reports whether a plugin installed here carries a skill of
// this name.
func (ctx *triageCtx) pluginProvides(name string) bool {
	if ctx.claudeDir == "" || name == "" || strings.ContainsAny(name, `*?[\`) {
		return false
	}
	name = core.ShareSafeName(name)
	for _, pattern := range []string{
		filepath.Join(ctx.claudeDir, "plugins", "synced", "*", "*", "skills", name, "SKILL.md"),
		filepath.Join(ctx.claudeDir, "plugins", "cache", "*", "*", "*", "skills", name, "SKILL.md"),
	} {
		if len(ctx.probe.Glob(pattern)) > 0 {
			return true
		}
	}
	return false
}

// minOverlapWords is the smallest word set the overlap test trusts.
const minOverlapWords = 5

// wordSet returns the distinct words of four or more letters in text, in
// lower case.
func wordSet(text string) map[string]bool {
	set := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if len([]rune(w)) >= 4 {
			set[w] = true
		}
	}
	return set
}

// overlap returns the title of the section here that says much the same as
// the other host's section: of the two word sets, the smaller one is
// contained in the other for 80 % or more. "" when there is none. The
// section of the same name here is not looked at; that one is its
// counterpart.
func (ctx *triageCtx) overlap(src *entry) string {
	theirs := wordSet(src.text)
	best, bestShare := "", 0.0
	for _, sec := range ctx.localSections {
		if sec.key == src.key {
			continue
		}
		small, big := theirs, sec.words
		if len(big) < len(small) {
			small, big = big, small
		}
		if len(small) < minOverlapWords {
			continue
		}
		in := 0
		for w := range small {
			if big[w] {
				in++
			}
		}
		if share := float64(in) / float64(len(small)); share >= 0.8 && share > bestShare {
			best, bestShare = sec.title, share
		}
	}
	return best
}

func entries(n int) string {
	if n == 1 {
		return "1 entry"
	}
	return fmt.Sprintf("%d entries", n)
}

func isAre(n int) string {
	if n == 1 {
		return "1 entry is"
	}
	return fmt.Sprintf("%d entries are", n)
}

// andList joins words as "a", "a and b" or "a, b and c".
func andList(words []string) string {
	switch len(words) {
	case 0:
		return ""
	case 1:
		return words[0]
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

// maxSummaryText is the most of a description a summary shows.
const maxSummaryText = 100

// shortText prepares a title or description for a list line: one line, at
// most 100 characters, with what may be a key hidden. With sentence set, a
// first sentence that fits is all that is kept.
func shortText(s string, sentence bool) string {
	s = Redact(strings.Join(strings.Fields(s), " "))
	if i := strings.Index(s, ". "); sentence && i > 0 && len([]rune(s[:i])) <= maxSummaryText {
		return s[:i] + "…"
	}
	if r := []rune(s); len(r) > maxSummaryText {
		return strings.TrimRight(string(r[:maxSummaryText]), " ") + "…"
	}
	return s
}

// describe says what an entry is, without saying whether it is new:
// `setting worktree = {"baseRef":"fresh"}`, `hook PreToolUse "*"`,
// `skill pdf-tools: Reads PDF files…`. Short values are shown inline;
// anything that may be a secret is hidden.
func describe(kind string, e *entry) string {
	named := func(noun string) string {
		if e.title != "" && e.title != e.key {
			return noun + " " + e.key + ": " + shortText(e.title, true)
		}
		return noun + " " + e.key
	}
	switch kind {
	case KindClaudeMD:
		return fmt.Sprintf("section %q", shortText(e.title, false))
	case KindRule:
		return "rule file " + e.key
	case KindSetting:
		if e.key == "statusLine" {
			return "status line"
		}
		if event, ok := hookEvent(e.key); ok {
			if o, isObj := e.val.(*ojson.Object); isObj && o.String("matcher") != "" {
				return fmt.Sprintf("hook %s %q", event, shortText(o.String("matcher"), false))
			}
			return "hook " + event
		}
		if v := inlineValue(lastKeyPart(e.key), e.val); v != "" {
			return "setting " + e.key + " = " + v
		}
		return "setting " + e.key
	case KindSkill:
		return named("skill")
	case KindAgent:
		return named("agent")
	case KindCommand:
		return named("command")
	case KindPlugin:
		return "plugin " + e.key
	case KindMarketplace:
		return "marketplace " + e.key
	case KindMCP:
		if e.project != "" {
			_, name, _ := strings.Cut(e.key, "/")
			return fmt.Sprintf("MCP server %s for the project %s", name, e.project)
		}
		return "MCP server " + e.key
	case KindHookScript:
		return "hook script " + e.key
	case KindMemory:
		return shortText(e.title, false)
	}
	return kind + " " + e.key
}

// lastKeyPart is the member name of a setting key ("env.API_TOKEN" →
// "API_TOKEN"), which is what tells whether its value is a secret.
func lastKeyPart(key string) string {
	if i := strings.IndexByte(key, '.'); i >= 0 {
		return key[i+1:]
	}
	return key
}

// summarize says what a difference is, for its list line: `new section
// "Research Discipline"`, `section "X" differs from the one here`, `new
// setting worktree = {"baseRef":"fresh"}`, `adds 2 entries to
// deniedMcpServers; nothing here is removed`.
func summarize(c *cand) string {
	what := describe(c.it.Kind, c.src)
	if event, ok := hookEvent(c.src.key); ok && len(c.events) > 0 {
		// One hook set under several events.
		all := append([]string{event}, c.events...)
		sort.Strings(all)
		what = strings.Replace(what, "hook "+event, "hook "+andList(all), 1)
	}
	switch {
	case c.it.Kind == KindMemory:
		return what
	case c.it.Reason == ReasonAddsEntries:
		return c.it.Why
	case c.loc == nil:
		return "new " + what
	case c.it.Kind == KindClaudeMD || c.it.Kind == KindRule:
		return what + " differs from the one here"
	}
	return what
}

var dispRank = map[string]int{DispAsk: 0, DispInfo: 1, DispHidden: 2}

// better reports whether instance a speaks for an item before b: ask before
// information before hidden, a fresh one before one left for later, a host
// with this host's OS before the others, then by host name.
func (ctx *triageCtx) better(a, b *cand) bool {
	if ra, rb := dispRank[a.it.Disposition], dispRank[b.it.Disposition]; ra != rb {
		return ra < rb
	}
	if a.later != b.later {
		return !a.later
	}
	if a.removed != b.removed {
		return !a.removed // first what a host offers, then what one removed
	}
	if sa, sb := a.host.OS == ctx.selfOS, b.host.OS == ctx.selfOS; sa != sb {
		return sa
	}
	if a.host.Host != b.host.Host {
		return a.host.Host < b.host.Host
	}
	return a.it.ID < b.it.ID
}

// collapse folds the instances of one item into one listed item. Instances
// with the content of the one that speaks for the item are its sources;
// instances with other content are its other versions, which are shown with
// it as one question (versions.go). Lists that only gain entries are the
// exception: the entries of every host are shown together, each once. An item
// is decided when every instance is; instances decided earlier are left out
// of an item that has undecided ones.
func collapse(ctx *triageCtx, cands []*cand) []*node {
	// The same text under two headings (a CLAUDE.md section) or two file
	// names (a rule file) on two hosts is one question: the instances to
	// review with the same body are grouped under the id of the one that
	// speaks for them.
	sameText := map[string]*cand{}
	for _, c := range cands {
		if !textAsk(c) {
			continue
		}
		key := c.it.Kind + "\x00" + c.it.Hash
		if best := sameText[key]; best == nil || ctx.better(c, best) {
			sameText[key] = c
		}
	}
	// A heading of which one host's text is grouped under another heading
	// takes the other hosts' versions of it along.
	moved := map[string]string{}
	home := func(id string) string {
		for moved[id] != "" {
			id = moved[id]
		}
		return id
	}
	for _, c := range cands {
		if textAsk(c) {
			from, to := home(c.it.ID), home(sameText[c.it.Kind+"\x00"+c.it.Hash].it.ID)
			if from != to {
				moved[from] = to
			}
		}
	}
	groups := map[string][]*cand{}
	var order []string
	for _, c := range cands {
		if c.head != nil {
			continue
		}
		id := c.it.ID
		if textAsk(c) {
			id = home(id)
		}
		if _, ok := groups[id]; !ok {
			order = append(order, id)
		}
		groups[id] = append(groups[id], c)
	}
	var nodes []*node
	for _, id := range order {
		nodes = append(nodes, ctx.fold(groups[id]))
	}
	return nodes
}

// textAsk reports whether c is a CLAUDE.md section or rule file that is to
// review and not decided.
func textAsk(c *cand) bool {
	return c.head == nil && !c.decided && c.it.Disposition == DispAsk && (c.it.Kind == KindClaudeMD || c.it.Kind == KindRule)
}

// fold builds the listed item of one group of instances.
func (ctx *triageCtx) fold(all []*cand) *node {
	var live []*cand
	for _, c := range all {
		if !c.decided {
			live = append(live, c)
		}
	}
	decided := len(live) == 0
	if decided {
		live = all
	}
	sort.SliceStable(live, func(i, j int) bool { return ctx.better(live[i], live[j]) })
	prim := live[0]
	n := &node{it: prim.it, prim: prim, insts: live, all: all, main: map[*cand]bool{}}
	it := &n.it
	it.Decided = decided
	it.Sources, it.Variants, it.Parts, it.Records = nil, nil, nil, nil
	// The entries that several hosts would add to one list (or the members
	// they would add to a setting that is compared member by member) are
	// shown together: the item is their union, every entry once. A host
	// whose member has another value than the one already shown stays
	// another version.
	type element struct {
		hash, key string
		val       any
	}
	elements := func(c *cand) ([]element, bool) {
		if c.it.Reason != ReasonAddsEntries {
			return nil, false
		}
		var out []element
		switch t := c.adds.(type) {
		case []any:
			for i, x := range t {
				if i < len(c.elems) {
					out = append(out, element{hash: c.elems[i], val: x})
				}
			}
		case *ojson.Object:
			for i, k := range t.Keys() {
				if i < len(c.elems) {
					x, _ := t.Get(k)
					out = append(out, element{hash: c.elems[i], key: k, val: x})
				}
			}
		}
		return out, len(out) > 0 && len(out) == len(c.elems)
	}
	primElems, union := elements(prim)
	_, primIsList := prim.adds.([]any)
	var joinedElems []element
	var from []string
	offered := map[string]bool{}
	memberHash := map[string]string{}
	joined := map[*cand]bool{}
	if union {
		for _, c := range live {
			els, ok := elements(c)
			if _, isList := c.adds.([]any); !ok || isList != primIsList {
				continue
			}
			fits := true
			for _, e := range els {
				if h, has := memberHash[e.key]; e.key != "" && has && h != e.hash {
					fits = false
				}
			}
			if !fits {
				continue
			}
			joined[c] = true
			for _, e := range els {
				if !offered[e.hash] {
					offered[e.hash] = true
					joinedElems = append(joinedElems, e)
					if e.key != "" {
						memberHash[e.key] = e.hash
					}
				}
			}
			from = append(from, fmt.Sprintf("%s from %s", entries(len(els)), c.host.Host))
		}
	}
	shown := func(c *cand) bool {
		if c.it.Hash == prim.it.Hash || joined[c] {
			return true
		}
		// Lists of several hosts that have nothing to add are one line too.
		return prim.it.Reason == ReasonNothingNew && c.it.Reason == ReasonNothingNew
	}
	for _, c := range live {
		isShown := shown(c)
		n.main[c] = isShown
		// What would be hidden on its own is no part of a question, except
		// next to a removal: when the item is removed here, it would be new.
		aside := !isShown && it.Disposition == DispAsk && !prim.removed && c.it.Disposition == DispHidden
		if isShown {
			if !contains(it.Sources, c.host.Host) {
				it.Sources = append(it.Sources, c.host.Host)
			}
			if c.it.ID != prim.it.ID && !c.removed {
				it.Flags = append(it.Flags, FlagAlsoAs+c.host.Host+": "+c.src.title)
			}
		} else if c.removed {
			it.Flags = append(it.Flags, FlagRemovedOn+c.host.Host)
		} else if !(union && c.it.Reason == ReasonNothingNew) {
			// A list of another host that has nothing to add is no
			// "other version" worth a note.
			it.addVersion(c, aside)
		}
		for _, r := range c.records() {
			r.Variant, r.Aside = !isShown, aside
			it.Records = append(it.Records, r)
		}
		for _, p := range c.parts {
			n.parts = append(n.parts, p)
			if isShown {
				// The parts of another version are listed with that version.
				it.Parts = append(it.Parts, p.asPart())
			}
		}
	}
	if union && len(joinedElems) > len(primElems) {
		if primIsList {
			list := make([]any, 0, len(joinedElems))
			for _, e := range joinedElems {
				list = append(list, e.val)
			}
			it.Adds = prettyJSON(list)
		} else {
			members := ojson.NewObject()
			for _, e := range joinedElems {
				members.Set(e.key, e.val)
			}
			it.Adds = prettyJSON(members)
		}
		it.Why = fmt.Sprintf("adds %s to %s; nothing here is removed", entries(len(joinedElems)), prim.src.key)
		it.Summary = Printable(it.Why)
		it.Note = joinNotes(it.Note, strings.Join(from, ", "))
	}
	it.Source = it.Sources[0]
	if prim.removed {
		prim.wordRemoved(it)
	}
	return n
}

func kindRank(kind string) int {
	for i, k := range AllKinds() {
		if k == kind {
			return i
		}
	}
	return len(AllKinds())
}

var tierRank = map[string]int{TierLikely: 0, TierOther: 1, TierInBank: 2}

// sortNodes orders the list: ask, information, hidden; then by kind (memory
// notes by tier and host); then by id.
func sortNodes(nodes []*node) {
	sort.SliceStable(nodes, func(i, j int) bool {
		a, b := &nodes[i].it, &nodes[j].it
		if ra, rb := dispRank[a.Disposition], dispRank[b.Disposition]; ra != rb {
			return ra < rb
		}
		if ra, rb := kindRank(a.Kind), kindRank(b.Kind); ra != rb {
			return ra < rb
		}
		if a.Kind == KindMemory {
			if ra, rb := tierRank[a.Tier], tierRank[b.Tier]; ra != rb {
				return ra < rb
			}
			if a.Source != b.Source {
				return a.Source < b.Source
			}
		}
		return a.ID < b.ID
	})
}

// memTriage sorts the memory notes of other hosts. Nothing here is ever a
// question for the user: a note that belongs to one project is hidden, the
// others are listed in tiers for the model to sort, and the same text from
// several hosts is one line.
func memTriage(ctx *triageCtx, cands []*cand) []*node {
	for _, c := range cands {
		it := &c.it
		typ := strings.ToLower(strings.TrimSpace(c.src.memType))
		personal := typ == "feedback" || typ == "user"
		homeProject := ctx.homeSlugs[c.src.memProject]
		it.MemType = typ
		switch {
		case typ != "" && !personal && c.host.Home != "" && !homeProject:
			it.Disposition, it.Reason, it.Why = DispHidden, ReasonOneProject, "a note of one project"
		case c.loc != nil:
			it.Disposition, it.Reason, it.Tier = DispInfo, ReasonMemoryNote, TierInBank
			it.Why = "the shared notes have one of this name with another text"
		case personal && homeProject:
			it.Disposition, it.Reason, it.Tier = DispInfo, ReasonMemoryNote, TierLikely
			it.Why = "a preference or feedback of the user; likely worth sharing"
		default:
			it.Disposition, it.Reason, it.Tier = DispInfo, ReasonMemoryNote, TierOther
			it.Why = "a memory note of another host"
		}
		it.Summary = Printable(summarize(c))
		if c.later {
			it.Flags = append(it.Flags, FlagLater)
		}
	}
	// The same text is one note, whatever its name and host.
	groups := map[string][]*cand{}
	var order []string
	for _, c := range cands {
		if _, ok := groups[c.it.Hash]; !ok {
			order = append(order, c.it.Hash)
		}
		groups[c.it.Hash] = append(groups[c.it.Hash], c)
	}
	rank := func(c *cand) int {
		if c.it.Disposition == DispHidden {
			return 3
		}
		return map[string]int{TierInBank: 0, TierLikely: 1, TierOther: 2}[c.it.Tier]
	}
	var nodes []*node
	for _, hash := range order {
		all := groups[hash]
		var live []*cand
		for _, c := range all {
			if !c.decided {
				live = append(live, c)
			}
		}
		decided := len(live) == 0
		if decided {
			live = all
		}
		sort.SliceStable(live, func(i, j int) bool {
			a, b := live[i], live[j]
			if ra, rb := rank(a), rank(b); ra != rb {
				return ra < rb
			}
			if a.later != b.later {
				return !a.later
			}
			if a.host.Host != b.host.Host {
				return a.host.Host < b.host.Host
			}
			return a.it.ID < b.it.ID
		})
		prim := live[0]
		// Hidden instances are not part of a listed note: they are neither
		// shown nor recorded.
		if prim.it.Disposition != DispHidden {
			shown := live[:0:0]
			for _, c := range live {
				if c.it.Disposition != DispHidden {
					shown = append(shown, c)
				}
			}
			live = shown
		}
		n := &node{it: prim.it, prim: prim, insts: live, all: all}
		n.it.Decided = decided
		n.it.Sources, n.it.Records = nil, nil
		for _, c := range live {
			if !contains(n.it.Sources, c.host.Host) {
				n.it.Sources = append(n.it.Sources, c.host.Host)
			}
			n.it.Records = append(n.it.Records, Record{ID: c.it.ID, Host: c.host.Host, Hash: c.it.Hash})
		}
		n.it.Source = n.it.Sources[0]
		nodes = append(nodes, n)
	}
	sortNodes(nodes)
	return nodes
}
