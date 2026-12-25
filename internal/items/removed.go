package items

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// An item that both hosts had, and that the other host has no longer, is no
// entry of the other host's mirror. The settled pair in the baseline is what
// still knows it. While this host has the item exactly as it was in the pair,
// the removal is listed: a setting, a CLAUDE.md section or a rule file as a
// choice, anything else as information. claude-exchange removes nothing.

// removedPrefix starts the id under which a decision on a removal is kept
// ("removed:setting:model@fedora"), so that it never says anything about the
// item itself when a host offers it again.
const removedPrefix = "removed:"

// recID is the id the decisions on this difference are recorded under.
func (c *cand) recID() string {
	if c.removed {
		return removedPrefix + c.it.ID
	}
	return c.it.ID
}

// compared is what one run read of the other hosts.
type compared struct {
	env *core.Env
	inv map[string]map[string]*inventory // host → kind → its entries
}

func (r *compared) side(host string) side {
	return side{env: r.env, host: host, dir: r.env.ClaudeDirOf(host), json: r.env.ClaudeJSONOf(host), mirror: true, shared: r.env.Shared()}
}

// of returns what host has of one kind; a host that this run did not compare
// with is read now.
func (r *compared) of(host, kind string) *inventory {
	if r.inv[host] == nil {
		r.inv[host] = map[string]*inventory{}
	}
	if r.inv[host][kind] == nil {
		entries, _ := collect(r.side(host), kind)
		r.inv[host][kind] = newInventory(entries)
	}
	return r.inv[host][kind]
}

// kindFolders are the folders of the kinds that are files or folders of
// their own.
var kindFolders = map[string]string{KindSkill: "skills", KindAgent: "agents", KindCommand: "commands", KindRule: "rules", KindHookScript: "hooks"}

// provenGone reports whether the mirror of host proves that the item is not
// there: the mirror arrived as a whole, the file that would hold the item is
// there, and nothing stands at the item's own path. Every install has a
// settings.json, because the hooks of claude-exchange are in it.
func (r *compared) provenGone(host, kind, key string) bool {
	s := r.side(host)
	files := []string{filepath.Join(r.env.HostDir(host), "host.json"), filepath.Join(s.dir, "settings.json")}
	switch kind {
	case KindClaudeMD:
		files = append(files, filepath.Join(s.dir, "CLAUDE.md"))
	case KindMCP:
		files = append(files, s.json)
	case KindPlugin:
		files = append(files, filepath.Join(s.dir, "plugins", "installed_plugins.json"))
	case KindMarketplace:
		files = append(files, filepath.Join(s.dir, "plugins", "known_marketplaces.json"))
	}
	for _, f := range files {
		if st, err := os.Stat(f); err != nil || st.Size() == 0 {
			return false
		}
	}
	folder, ok := kindFolders[kind]
	if !ok {
		return true
	}
	if s.shared.Skips(folder + "/" + key) {
		return false // no longer mirrored, which is not removed
	}
	path := filepath.Join(s.dir, folder)
	for _, part := range strings.Split(key, "/") {
		path = filepath.Join(path, core.ShareSafeName(part))
	}
	_, err := os.Lstat(path)
	return os.IsNotExist(err)
}

// removedThere finds what host h had like this host and has no longer. have
// are the other differences from h. It also keeps the pairs that are still
// needed: of an item that is gone there and here, for one day, so that the
// decision "removed here too" is understood.
func removedThere(r *compared, h core.HostInfo, others []core.HostInfo, local map[string]*inventory, have []*cand, p *pass, st *settling) []*cand {
	var keys []string
	for key := range st.bl.pairs {
		if strings.HasSuffix(key, "@"+h.Host) && !st.seen[key] {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	differs := map[string]bool{}
	for _, c := range have {
		differs[c.it.ID] = true
	}
	var out []*cand
	for _, pairKey := range keys {
		id := strings.TrimSuffix(pairKey, "@"+h.Host)
		kind, key, _ := strings.Cut(id, ":")
		if local[kind] == nil || !r.provenGone(h.Host, kind, key) {
			st.saw(pairKey)
			continue
		}
		pr := st.bl.pairs[pairKey]
		loc := local[kind].byKey[key]
		if kind == KindClaudeMD && pr.M != "" && (loc == nil || loc.hash != pr.M) {
			// The same rule may stand under another heading here.
			for i := range local[kind].entries {
				if e := &local[kind].entries[i]; e.hash == pr.M {
					loc = e
					break
				}
			}
		}
		if loc == nil {
			if st.bl.goneHere(pairKey) {
				st.saw(pairKey)
				p.gone[id], p.gone[pairKey] = true, true
			}
			continue
		}
		st.saw(pairKey)
		st.bl.goneThere(pairKey)
		theirs := r.of(h.Host, kind)
		if loc.hash != pr.M || loc.class == ClassToolInjected || movedThere(kind, pr, theirs) ||
			kind == KindSetting && settingFollows(key, loc, theirs, differs) {
			continue
		}

		c := &cand{host: h, src: loc, removed: true, adapted: pr.T != pr.M}
		c.it = Item{
			ID: id, Kind: kind, Source: h.Host, Sources: []string{h.Host},
			Status: StatusRemovedThere, Title: loc.title, Class: loc.class, LocalPath: loc.path,
			Hash: core.HashString("removed\n" + pr.M), Note: loc.note, Removed: true,
		}
		if c.it.Class == "" {
			c.it.Class = ClassPortable
		}
		for _, o := range others {
			if o.Host == h.Host {
				continue
			}
			inv := r.of(o.Host, kind)
			if inv.byKey[key] != nil || (kind == KindClaudeMD || kind == KindRule) && inv.hashes[pr.M] {
				c.it.StillOn = append(c.it.StillOn, o.Host)
			}
		}
		// An answer from before the two were last the same is about an
		// earlier removal.
		if d, ok := p.dx.lookup(c.recID(), h.Host, c.it.Hash); ok && d.Hash == c.it.Hash && !newerThan(pr.At, d.At) {
			c.it.Decision = &d
			c.later, c.decided = d.Decision == DecisionLater, isFinal(d)
		}
		if s := p.dx.seen(c.recID(), h.Host, c.it.Hash); s.ok && !newerThan(pr.At, s.at) {
			c.seen = s
		}
		out = append(out, c)
	}
	return out
}

// movedThere reports whether the other host has the content of the pair
// under another heading or name. The value of a setting says nothing about
// that, and neither does the state of a plugin or marketplace.
func movedThere(kind string, pr pair, theirs *inventory) bool {
	switch kind {
	case KindSetting, KindPlugin, KindMarketplace:
		return false
	}
	return theirs.hashes[pr.T] || theirs.hashes[pr.M]
}

// settingFollows reports whether a setting that is gone on the other host is
// no question of its own: every host keeps it for itself, only the time
// limit of the hook changed, or it belongs to a plugin, marketplace or skill
// that both hosts have in different versions.
func settingFollows(key string, loc *entry, theirs *inventory, differs map[string]bool) bool {
	if top, _, _ := strings.Cut(key, "."); osSpecificSettings[top] || differs[twinID(KindSetting+":"+key)] {
		return true
	}
	event, ok := hookEvent(key)
	if !ok {
		return false
	}
	for _, e := range theirs.entries {
		if other, isHook := hookEvent(e.key); isHook && hookKey(other, e.val) == hookKey(event, loc.val) {
			return true
		}
	}
	text := unifiedStrings(loc.val)
	for id := range differs {
		if name, isSkill := strings.CutPrefix(id, KindSkill+":"); isSkill && strings.Contains(text, "skills/"+name+"/") {
			return true
		}
	}
	return false
}

// attachRemovedTwins makes one item of a plugin or marketplace that is gone
// on a host and the setting that named it: the setting, which is a choice,
// speaks for both.
func attachRemovedTwins(cands []*cand) {
	settings := map[string]*cand{}
	for _, c := range cands {
		if c.removed && c.it.Kind == KindSetting {
			settings[c.key()] = c
		}
	}
	for _, c := range cands {
		if head := settings[removedPrefix+twinID(c.it.ID)+"@"+c.host.Host]; c.removed && head != nil {
			attach(c, head)
		}
	}
}

// judgeRemoved places an item that the other host removed.
func (c *cand) judgeRemoved() {
	c.it.Disposition, c.it.Reason = DispInfo, ReasonRemovedThere
	switch c.it.Kind {
	case KindSetting, KindClaudeMD, KindRule:
		c.it.Disposition = DispAsk
	}
}

// wordRemoved words the removal for every host in it.Sources: its reason, the
// particulars and its list line.
func (c *cand) wordRemoved(it *Item) {
	it.Why = "removed on " + andList(it.Sources)
	switch {
	case c.adapted:
		it.Why += ", where it had been adapted"
	case len(it.Sources) > 1:
		it.Why += " since all of them were the same"
	default:
		it.Why += " since both were the same"
	}
	it.Why += "; this host still has it"
	it.Detail = "on " + andList(it.Sources)
	switch len(it.StillOn) {
	case 0:
	case 1:
		it.Why += ", and so does " + it.StillOn[0]
		it.Detail += "; " + it.StillOn[0] + " still has it"
	default:
		it.Why += ", and so do " + andList(it.StillOn)
		it.Detail += "; " + andList(it.StillOn) + " still have it"
	}
	it.Summary = Printable(fmt.Sprintf("%s: %s", describe(it.Kind, c.src), it.Why))
}
