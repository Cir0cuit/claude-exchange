package items

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// Choice is one decision of a review: what was chosen for one item.
type Choice struct {
	// ID is the id of a listed item. The id of a part (a hook of a skill,
	// an agent a skill carries) is not recorded: it goes to
	// DecideResult.Parts, because a decision on a part would decide the
	// whole item without the user having been asked about it. Only an id
	// that names the same change in another kind or under another event
	// (the setting that switches a plugin on, the same hook under a second
	// event) decides the item it belongs to. With "@<host>" at the end, a
	// merged item names the host whose version was brought here.
	ID string
	// Host, when not empty, limits the decision to that host's copy.
	Host     string
	Decision string // merged | declined | later
	Note     string
}

// DecideOptions is what DecideMany records besides the choices.
type DecideOptions struct {
	// MemoryRest, when "declined" or "later", records every listed memory
	// note that no choice names with that decision. Hidden notes are never
	// recorded.
	MemoryRest string
	// DismissInfo notes every undecided information item as seen
	// (Decision.Seen). It is no decision: an earlier decision of the user
	// on the item is kept as it is, and an item without one gets a record
	// "later" with the note "information only", never "declined". The item
	// is mentioned again when it changes, and it is listed again when it is
	// no longer information for the same reason.
	DismissInfo bool
}

// Recorded is one item a DecideMany call recorded.
type Recorded struct {
	ID       string   // the listed item; for the id of a part, the item it belongs to
	Kind     string   // its kind
	Decision string   // merged | declined | later
	Sources  []string // the hosts whose copies were recorded; merged: the ones with the version that was taken
	Settled  []string // merged: the hosts whose other versions were settled with it
	Unseen   []string // the hosts whose version was not shown and is not decided
	Records  int      // lines written for it: every host, other version and part
}

// NotFound is an id a DecideMany call could not record, with the reason in
// plain words.
type NotFound struct {
	ID, Why string
	Version bool // the id names one version, where a decision covers them all
}

// PartNamed is an id a DecideMany call did not record, because it names a
// part: Head is the item it comes with and is decided with.
type PartNamed struct {
	ID, Head string
}

// DecideResult says what one DecideMany call did.
type DecideResult struct {
	// Items are the recorded items, in the order they were named; memory
	// notes recorded through MemoryRest follow.
	Items []Recorded
	// Records is the number of lines written to the decisions file.
	Records int
	// InfoNoted are the information items noted as seen (DismissInfo).
	InfoNoted []string
	// AlreadySame are the ids that are no difference (any more): another
	// host has the item and this host has it with the same content. There
	// is nothing to record for them.
	AlreadySame []string
	// NotFound are the ids that name nothing on any host.
	NotFound []NotFound
	// Parts are the ids that name a part of an item. Nothing is recorded
	// for them, whatever was recorded for the item itself.
	Parts []PartNamed
	// MemoryDone lists the hosts whose listed memory notes are now all
	// decided, when the call recorded memory notes.
	MemoryDone []string
	// Incomplete are the ids that could not be recorded as merged, or not
	// for every host: the list of a host still has entries that are missing
	// here.
	Incomplete []string
	// StillHere are the removals that could not be recorded as merged,
	// because this host still has the item.
	StillHere []string
	// Unshown are the items of which the user was not shown any version as it
	// is now. Nothing is recorded for them.
	Unshown []string
	// Open are the items still to review that the call did not name. An id
	// in Incomplete, StillHere or Unshown was named and is not repeated here.
	Open []string
}

func validDecision(d string) bool {
	return d == DecisionMerged || d == DecisionDeclined || d == DecisionLater
}

// records returns what a decision on the item writes. host, when not empty,
// limits it to that host's copy and the parts that came with that copy.
func (n *node) records(host string) []Record {
	if host == "" {
		return n.it.Records
	}
	pick := func(list []*cand) []Record {
		var own, parts []Record
		for _, c := range list {
			if c.host.Host != host || c.it.Kind == KindMemory && c.it.Disposition == DispHidden {
				continue
			}
			recs := c.records()
			own = append(own, recs[0])
			parts = append(parts, recs[1:]...)
		}
		return append(own, parts...)
	}
	if recs := pick(n.insts); len(recs) > 0 {
		return recs
	}
	return pick(n.all)
}

// hostUnshown reports whether the copy of host, as it is now, has yet to be
// shown to the user. Memory notes never are.
func (n *node) hostUnshown(host string, shown map[string]string) bool {
	if n.main == nil || !n.mustShow(shown) {
		return false
	}
	for _, c := range n.all {
		if c.host.Host == host && !c.wasShown(shown) {
			return true
		}
	}
	return false
}

// recordHosts lists the hosts of the item's own records, in order: the ones
// the decision is about, and the ones whose version was settled because the
// version of took was brought here.
func recordHosts(records []Record) (hosts, settled []string, took string) {
	for _, r := range records {
		switch {
		case r.Part:
		case r.Took != "":
			took = r.Took
			if !contains(settled, r.Host) {
				settled = append(settled, r.Host)
			}
		case !contains(hosts, r.Host):
			hosts = append(hosts, r.Host)
		}
	}
	return hosts, settled, took
}

// DecideMany records a whole review in one call: one comparison with the
// other hosts, then one locked write of the decisions file.
//
// Each choice covers every version of the item that was shown (MarkShown),
// on every host that has it, and the parts that come with them: declined
// declines them all, and merged settles the ones that were not taken. A
// version that was not shown is not recorded (Unseen, Unshown), except by
// "later". An id that is no difference any more because this host now has the
// same content goes to AlreadySame; an id that names nothing
// goes to NotFound; an id that names a part of an item goes to Parts and is
// not recorded. None of these fails the call. It fails only when a decision
// or host name is not valid, or when nothing in it could be recorded.
func DecideMany(env *core.Env, choices []Choice, opt DecideOptions) (DecideResult, error) {
	var res DecideResult
	switch opt.MemoryRest {
	case "", DecisionDeclined, DecisionLater:
	default:
		return res, fmt.Errorf("the rest of the memory notes can be recorded as declined or later, not as %q", opt.MemoryRest)
	}
	if len(choices) == 0 && !opt.DismissInfo && opt.MemoryRest == "" {
		return res, fmt.Errorf("nothing to record: name at least one item")
	}
	needConfig, needMemory := opt.DismissInfo, opt.MemoryRest != ""
	kinds := make([]string, len(choices))
	for i := range choices {
		c := &choices[i]
		c.ID, c.Host = strings.TrimSpace(c.ID), strings.TrimSpace(c.Host)
		if !validDecision(c.Decision) {
			return res, fmt.Errorf("decision %q is not valid: use merged, declined or later", c.Decision)
		}
		if c.Host != "" && !core.ValidHost(c.Host) {
			return res, fmt.Errorf("%q is not a host name", c.Host)
		}
		kind, _, ok := strings.Cut(c.ID, ":")
		if !ok || !validKind(kind) {
			res.NotFound = append(res.NotFound, NotFound{ID: c.ID,
				Why: fmt.Sprintf("%q is not an item id; ids look like \"skill:name\" (kinds: %s)", c.ID, strings.Join(AllKinds(), ", "))})
			continue
		}
		kinds[i] = kind
		if kind == KindMemory {
			needMemory = true
		} else {
			needConfig = true
		}
	}
	if !needConfig && !needMemory {
		return res, nothingValid(res.NotFound)
	}
	if err := env.RequireShare(); err != nil {
		return res, err
	}
	checked := map[string]bool{}
	for _, c := range choices {
		if c.Host == "" || checked[c.Host] {
			continue
		}
		checked[c.Host] = true
		if _, err := selectHosts(env, []string{c.Host}); err != nil {
			return res, err
		}
	}

	var cfg, mem *pass
	var err error
	if needConfig {
		if cfg, err = run(env, nil, false); err != nil {
			return res, err
		}
	}
	if needMemory {
		if mem, err = run(env, nil, true); err != nil {
			return res, err
		}
	}

	at := env.Now().UTC().Format(time.RFC3339)
	updates := map[string]Decision{}
	named := map[*node]bool{}
	tried := map[*node]bool{}    // named, but not recorded, or not for every host (Incomplete, StillHere, Unshown)
	final := map[*node]bool{}    // memory notes that got a final decision in this call
	touched := map[string]bool{} // hosts whose memory notes were recorded in this call
	record := func(p *pass, n *node, recs []Record, decision, note string, only bool) {
		if decision == DecisionMerged && slices.ContainsFunc(recs, func(r Record) bool { return r.Removed && r.Took == "" }) {
			res.StillHere = append(res.StillHere, n.it.ID)
			tried[n] = true
			return
		}
		ups, written, incomplete := decisionRecords(p.dx, n.it.ID, recs, decision, note, at, only)
		if incomplete {
			res.Incomplete = append(res.Incomplete, n.it.ID)
			tried[n] = true
		}
		if len(written) == 0 {
			return
		}
		named[n] = true
		for key, d := range ups {
			updates[key] = d
		}
		item := Recorded{ID: n.it.ID, Kind: n.it.Kind, Decision: decision, Records: len(written)}
		var took string
		if item.Sources, item.Settled, took = recordHosts(written); len(item.Sources) == 0 {
			item.Sources = []string{took} // its version is the one that is here now
		}
		if n.it.Kind != KindMemory && decision != DecisionLater && !only {
			item.Unseen = n.unseen(recs)
		}
		res.Items = append(res.Items, item)
		if n.it.Kind == KindMemory {
			final[n] = decision != DecisionLater
			for _, r := range written {
				touched[r.Host] = true
			}
		}
	}
	shown := loadShown(env)
	valid := opt.DismissInfo || opt.MemoryRest != ""
	for i, c := range choices {
		if kinds[i] == "" {
			continue
		}
		p := cfg
		if kinds[i] == KindMemory {
			p = mem
		}
		from := "any other host"
		sameKey, id, version := c.ID, c.ID, ""
		if c.Host != "" {
			from, sameKey = c.Host, c.ID+"@"+c.Host
		}
		n := p.find(id)
		if n == nil && c.Host == "" && kinds[i] != KindMemory {
			if base, h, ok := p.versionID(c.ID); ok {
				n, id, version, from = p.find(base), base, h, h
			}
		}
		if version != "" && c.Decision != DecisionMerged && !(n != nil && named[n]) {
			res.NotFound = append(res.NotFound, NotFound{ID: c.ID, Version: true,
				Why: fmt.Sprintf("%s names one version, and %s covers every version: name %s", c.ID, c.Decision, id)})
			continue
		}
		if c.Decision == DecisionMerged && p.gone[sameKey] && (n == nil || n.it.Decided || n.it.Disposition != DispAsk) {
			// Removed here too, as the user approved.
			res.AlreadySame = append(res.AlreadySame, c.ID)
			valid = true
			continue
		}
		if n != nil && n.isPart(id) && !sameChange(id, n.it.ID) {
			res.Parts = append(res.Parts, PartNamed{ID: c.ID, Head: n.it.ID})
			continue
		}
		var recs []Record
		unshown := false
		switch {
		case n == nil:
		case c.Host != "" || n.main == nil:
			if unshown = c.Decision != DecisionLater && n.hostUnshown(c.Host, shown); !unshown {
				recs = n.records(c.Host)
			}
		default:
			recs, unshown = n.answer(p, id, version, c.Decision, shown)
		}
		switch {
		case n != nil && named[n]:
			// Named twice, or named by one of its parts as well: the first
			// choice stands.
			valid = true
		case len(recs) > 0:
			record(p, n, recs, c.Decision, c.Note, c.Host != "")
			valid = true
		case unshown:
			res.Unshown = append(res.Unshown, n.it.ID)
			tried[n], valid = true, true
		case p.same[sameKey] != "" || p.gone[sameKey]:
			res.AlreadySame = append(res.AlreadySame, c.ID)
			valid = true
		default:
			res.NotFound = append(res.NotFound, NotFound{ID: c.ID,
				Why: fmt.Sprintf("%s is not (or no longer) a difference from %s; list the current items with the diff tool", c.ID, from)})
		}
	}
	if !valid {
		if len(res.Parts) > 0 && len(res.NotFound) == 0 {
			return res, fmt.Errorf("nothing was recorded: %s", PartsSentence(res.Parts))
		}
		return res, nothingValid(res.NotFound)
	}

	if opt.MemoryRest != "" {
		for _, n := range mem.nodes {
			if named[n] || n.it.Decided || n.it.Disposition == DispHidden || opt.MemoryRest == DecisionLater && n.prim.later {
				continue
			}
			record(mem, n, n.it.Records, opt.MemoryRest, "", false)
		}
	}
	if opt.DismissInfo {
		for _, n := range cfg.nodes {
			if named[n] || n.it.Decided || n.it.Disposition != DispInfo || n.prim.later {
				continue
			}
			// Only the item itself, on every host that has it as information:
			// a part that later stands alone is looked at afresh.
			for _, c := range n.insts {
				if c.it.Disposition != DispInfo {
					continue
				}
				key := c.key()
				d, has := cfg.dx.all[key]
				if !has || seenOnly(d) {
					// No decision of the user to keep: the record holds
					// the mark alone.
					d = Decision{Decision: DecisionLater, Hash: c.it.Hash, At: at, Note: NoteInfoOnly, Elems: cfg.dx.declinedElems(c.it.ID)}
				}
				d.Seen, d.SeenHash, d.SeenAt = c.it.Reason, c.it.Hash, at
				updates[key] = d
			}
			named[n] = true
			res.InfoNoted = append(res.InfoNoted, n.it.ID)
		}
	}

	if err := saveDecisions(env, updates); err != nil {
		return DecideResult{}, err
	}
	res.Records = len(updates)

	if cfg != nil {
		for _, n := range cfg.nodes {
			if n.it.Disposition == DispAsk && !n.it.Decided && !n.prim.later && !named[n] && !tried[n] {
				res.Open = append(res.Open, n.it.ID)
			}
		}
	}
	if mem != nil {
		listed, open := map[string]bool{}, map[string]bool{}
		for _, n := range mem.nodes {
			if n.it.Disposition == DispHidden {
				continue
			}
			for _, c := range n.insts {
				listed[c.host.Host] = true
				if !n.it.Decided && !final[n] {
					open[c.host.Host] = true
				}
			}
		}
		for host := range touched {
			if listed[host] && !open[host] {
				res.MemoryDone = append(res.MemoryDone, host)
			}
		}
		sort.Strings(res.MemoryDone)
	}
	return res, nil
}

// isPart reports whether id names a part of the item and not the item
// itself or one of its copies. An id as it is printed counts too.
func (n *node) isPart(id string) bool {
	if n.it.ID == id || Printable(n.it.ID) == id {
		return false
	}
	for _, c := range n.all {
		if c.it.ID == id || Printable(c.it.ID) == id {
			return false
		}
	}
	for _, part := range n.parts {
		if part.it.ID == id || Printable(part.it.ID) == id {
			return true
		}
	}
	return false
}

// sameChange reports whether the part id names the same change as the item
// head: its twin in another kind (setting:enabledPlugins.X and plugin:X), or
// the same hook set under another event.
func sameChange(part, head string) bool {
	if twinID(part) == head {
		return true
	}
	const hooks = KindSetting + ":hooks."
	if strings.HasPrefix(part, hooks) && strings.HasPrefix(head, hooks) {
		return part[strings.LastIndexByte(part, '.'):] == head[strings.LastIndexByte(head, '.'):]
	}
	return false
}

// PartsSentence says in plain words why the ids of parts were not recorded:
// "setting:statusLine comes with skill:gauge and is decided with it: name
// skill:gauge".
func PartsSentence(parts []PartNamed) string {
	var list, heads []string
	for _, p := range parts {
		list = append(list, fmt.Sprintf("%s comes with %s", Printable(p.ID), Printable(p.Head)))
		if !contains(heads, Printable(p.Head)) {
			heads = append(heads, Printable(p.Head))
		}
	}
	if len(parts) == 1 {
		return fmt.Sprintf("%s and is decided with it: name %s", list[0], heads[0])
	}
	return fmt.Sprintf("%s. A part is decided with the item it comes with: name %s", strings.Join(list, ", "), andList(heads))
}

// nothingValid is the error of a call in which no id could be recorded.
func nothingValid(missing []NotFound) error {
	switch len(missing) {
	case 0:
		return fmt.Errorf("nothing to record: name at least one item")
	case 1:
		return fmt.Errorf("%s", missing[0].Why)
	}
	ids := make([]string, 0, len(missing))
	for _, m := range missing {
		ids = append(ids, m.ID)
	}
	const show = 5
	list := strings.Join(ids[:min(show, len(ids))], ", ")
	if len(ids) > show {
		list += fmt.Sprintf(" and %d more", len(ids)-show)
	}
	return fmt.Errorf("nothing was recorded: none of the %d ids is an item here (%s); list the current items with the diff tool", len(ids), list)
}
