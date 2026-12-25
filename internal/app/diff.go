package app

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/core/ojson"
	"github.com/Cir0cuit/claude-exchange/internal/digest"
	"github.com/Cir0cuit/claude-exchange/internal/items"
)

// maxInfoLine is the most characters the one line "For information" holds;
// what does not fit is counted at its end.
const maxInfoLine = 600

func filterFor(a request) items.Filter {
	f := items.Filter{IncludeDecided: a.flag("include_decided")}
	if k := a.str("kind"); k != "" {
		f.Kinds = []string{k}
	}
	if h := a.str("host"); h != "" {
		f.Hosts = []string{h}
	}
	return f
}

func runDiff(env *core.Env, a request) (string, error) {
	if id := a.str("item"); id != "" {
		return diffItem(env, id, a.str("host"), a.from)
	}
	if err := env.RequireShare(); err != nil {
		return "", err
	}
	others, err := env.OtherHosts()
	if err != nil {
		return "", err
	}
	if len(others) == 0 {
		return "No other host has mirrored to the exchange yet; there is nothing to compare with.\n", nil
	}
	f := filterFor(a)
	memory := len(f.Kinds) == 1 && f.Kinds[0] == items.KindMemory
	if a.num("page") > 1 && !memory {
		return "", fmt.Errorf("page is only for the list of memory notes (%s); the other lists are never split", a.from.arg("kind", "memory"))
	}
	all, err := items.Diff(env, f)
	if err != nil {
		return "", err
	}
	showAll := a.str("show") == "all" || f.IncludeDecided
	if memory {
		return memoryList(f, all, showAll, a.num("page"), a.from)
	}
	return reviewList(env, f, all, showAll, a.from), nil
}

// reviewList prints what claude-exchange sorted: the items to review grouped by kind,
// then one line of information and a count of what was left out. With
// showAll the last two are listed line by line, with the reason.
func reviewList(env *core.Env, f items.Filter, all []items.Item, showAll bool, from caller) string {
	var asks, info, hidden []items.Item
	toReview, later, infoOpen, hiddenOpen := 0, 0, 0, 0
	versions := false // an item to review has more than one
	groups := map[string]int{}
	hosts := map[string]bool{}
	for _, it := range all {
		switch it.Disposition {
		case items.DispAsk:
			asks = append(asks, it)
			switch {
			case it.Decided:
			case isLater(it):
				later++
			default:
				toReview++
				for _, h := range it.VersionHosts() {
					hosts[h] = true
				}
			}
		case items.DispInfo:
			info = append(info, it)
			if !it.Decided {
				infoOpen++
			}
		default:
			hidden = append(hidden, it)
			if !it.Decided {
				hiddenOpen++
				groups[items.HiddenGroup(it.Reason)]++
			}
		}
	}

	var b strings.Builder
	head := fmt.Sprintf("Nothing to review on %s", env.Host)
	switch {
	case toReview > 0:
		head = fmt.Sprintf("%d to review on %s", toReview, env.Host)
		if later > 0 {
			head += fmt.Sprintf(" (+%d left for later)", later)
		}
	case later > 0:
		// Items left for later are still open: the list must not start
		// with "Nothing to review".
		head = fmt.Sprintf("%s left for later on %s, nothing new", plural(later, "item", "items"), env.Host)
	}
	var scope []string
	switch {
	case toReview > 0:
		scope = append(scope, "from "+strings.Join(sortedKeys(hosts), ", "))
	case len(f.Hosts) > 0:
		scope = append(scope, "from "+strings.Join(f.Hosts, ", "))
	}
	if len(f.Kinds) == 1 && f.Kinds[0] != "all" {
		scope = append(scope, "kind "+f.Kinds[0])
	}
	if len(scope) > 0 {
		head += " (" + strings.Join(scope, "; ") + ")"
	}
	head += "."
	if toReview == 0 && later > 0 {
		head += " What was left for later is listed below and is still undecided: ask about it again in this review."
	}
	if toReview+later > 0 {
		head += " Nothing is applied until the user agrees."
	}
	if len(asks) > 0 {
		head += " Each line: id — what it is [source; notes]."
	}
	if f.IncludeDecided {
		head += " Items decided before are included."
	}
	b.WriteString(head + "\n")

	if len(asks) > 0 {
		b.WriteString("\n")
		var shown []items.Item
		for i, it := range asks {
			if i == 0 || asks[i-1].Kind != it.Kind {
				n := 0
				for _, other := range asks {
					if other.Kind == it.Kind {
						n++
					}
				}
				fmt.Fprintf(&b, "%s (%d)\n", kindTitle(it.Kind), n)
			}
			b.WriteString(askLine(it))
			if lines := versionLines(it, from); lines != "" && !it.Decided {
				b.WriteString(lines)
				versions = true
			}
			if utf8.RuneCountInString(b.String()) <= MaxOutput-300 { // what capOutput leaves
				shown = append(shown, it)
			}
		}
		items.MarkShown(env, shown)
	}

	if showAll {
		section := func(title string, list []items.Item) {
			if len(list) == 0 {
				return
			}
			sort.SliceStable(list, func(i, j int) bool { return list[i].ID < list[j].ID })
			fmt.Fprintf(&b, "%s (%d)\n", title, len(list))
			for _, it := range list {
				b.WriteString(whyLine(it))
			}
		}
		section("For information", info)
		for _, g := range items.HiddenGroups() {
			var list []items.Item
			for _, it := range hidden {
				if items.HiddenGroup(it.Reason) == g {
					list = append(list, it)
				}
			}
			section("Hidden: "+g, list)
		}
		if len(all) > 0 {
			b.WriteString("\n")
		}
	} else {
		if len(asks) > 0 {
			b.WriteString("\n")
		}
		if infoOpen > 0 {
			b.WriteString(infoLine(info, from) + "\n")
		}
		if hiddenOpen > 0 {
			var parts []string
			for _, g := range items.HiddenGroups() {
				if n := groups[g]; n > 0 {
					parts = append(parts, items.HiddenCount(g, n))
				}
			}
			fmt.Fprintf(&b, "%d hidden (%s): show with %s.\n", hiddenOpen, strings.Join(parts, ", "), from.arg("show", "all"))
		}
	}

	var tail []string
	if len(all) > 0 {
		tail = append(tail, "One item in full: "+from.call("diff", "item", "<id>")+".")
	}
	switch {
	case toReview+later > 0:
		tail = append(tail, "Ask the user once, in groups (skill /claude-exchange), then record every choice in one decide call.",
			"An item the user leaves unanswered stays undecided: record it as later, never as declined.")
		if versions {
			tail = append(tail, "An item with several versions is one question: a no declines all of them, and bringing one here settles the others. Record that one as "+from.arg("merged", "<id@host>")+".")
		}
	case infoOpen > 0:
		tail = append(tail, "Tell the user what is listed for information, then note it as seen with "+from.call("decide", "dismiss_info", "true")+".")
	}
	tail = append(tail, "Memory notes of other hosts: "+from.arg("kind", "memory")+".")
	b.WriteString(strings.Join(tail, " ") + "\n")
	return b.String()
}

// kindTitle heads the items of one kind in the list: "CLAUDE.md rules",
// "Settings", "MCP servers".
func kindTitle(kind string) string {
	noun := items.KindNoun(kind, 2)
	r, size := utf8.DecodeRuneInString(noun)
	return strings.ToUpper(string(r)) + noun[size:]
}

func isLater(it items.Item) bool {
	return contains(it.Flags, items.FlagLater)
}

func sortedKeys(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// askLine is the list line of an item to review:
// "- <id> — <what it is> [<sources>; <notes>]".
func askLine(it items.Item) string {
	notes := append([]string{strings.Join(it.Sources, ", ")}, ListNotes(it)...)
	return fmt.Sprintf("- %s — %s [%s]\n", items.Printable(it.ID), it.Summary, items.Printable(strings.Join(notes, "; ")))
}

// whyLine is the list line of an item that is only information or was left
// out: "- <id> — <why> [<sources>; <notes>]".
func whyLine(it items.Item) string {
	why := it.Why
	if p := partsPhrase(it, false); p != "" {
		why += "; with " + p
	}
	notes := []string{strings.Join(it.Sources, ", ")}
	decision := decisionNote(it)
	if it.Reason == items.ReasonDeclinedChanged && !it.Decided {
		decision = "" // the reason says it already
	}
	for _, n := range []string{versionsNote(it), decision} {
		if n != "" {
			notes = append(notes, n)
		}
	}
	return fmt.Sprintf("- %s — %s [%s]\n", items.Printable(it.ID), items.Printable(why), items.Printable(strings.Join(notes, "; ")))
}

// flagNotes words an item's flags for its list line.
func flagNotes(it items.Item) []string {
	var notes []string
	for _, f := range it.Flags {
		switch {
		case f == items.FlagOtherOSPaths:
			notes = append(notes, "names paths or programs of another OS")
		case f == items.FlagUpdatedThere:
			notes = append(notes, "changed there since both were the same")
		case strings.HasPrefix(f, items.FlagOverlaps):
			notes = append(notes, fmt.Sprintf("close to your section %q", strings.TrimPrefix(f, items.FlagOverlaps)))
		case strings.HasPrefix(f, items.FlagNeeds):
			notes = append(notes, fmt.Sprintf("needs %s, not found here", strings.TrimPrefix(f, items.FlagNeeds)))
		case strings.HasPrefix(f, items.FlagOwnInstaller):
			notes = append(notes, fmt.Sprintf("ships its own installer (%s)", strings.TrimPrefix(f, items.FlagOwnInstaller)))
		case strings.HasPrefix(f, items.FlagAlsoAs):
			host, title, _ := strings.Cut(strings.TrimPrefix(f, items.FlagAlsoAs), ": ")
			notes = append(notes, fmt.Sprintf("%s has the same text as %q", host, title))
		case strings.HasPrefix(f, items.FlagLauncher):
			notes = append(notes, "written for Windows: drop "+strings.TrimPrefix(f, items.FlagLauncher))
		case strings.HasPrefix(f, items.FlagRemovedOn):
			notes = append(notes, removedNote(f))
		}
	}
	return notes
}

// removedNote words FlagRemovedOn.
func removedNote(flag string) string {
	return fmt.Sprintf("%s had the one that is here and removed it", strings.TrimPrefix(flag, items.FlagRemovedOn))
}

// versionHosts lists the hosts that have another version of the item.
func versionHosts(it items.Item) []string {
	return it.VersionHosts()[len(it.Sources):]
}

func versionsNote(it items.Item) string {
	hosts := versionHosts(it)
	switch {
	case len(hosts) == 0:
		return ""
	case len(hosts) == 1:
		return hosts[0] + " has another version"
	case len(it.Versions()) == 1:
		return andList(hosts) + " have another version"
	}
	return andList(hosts) + " have other versions"
}

// versionBase names what the other versions of an item are compared with.
func versionBase(it items.Item) string {
	if it.Removed {
		return "the one here"
	}
	return it.Source
}

// VersionNotes says about another version what its diff does not: what the
// rules say when they would not ask about it, the files of a skill that
// differ, what comes with it.
func VersionNotes(it items.Item, v items.Variant) []string {
	var notes []string
	if v.Disposition != items.DispAsk && v.Why != "" {
		notes = append(notes, v.Why)
	}
	if v.Files != "" {
		notes = append(notes, v.Files)
	}
	if p := partsPhrase(items.Item{ID: it.ID, Kind: it.Kind, Parts: v.Parts}, true); p != "" {
		notes = append(notes, "comes with "+p)
	}
	if v.Diff == "" && v.Files == "" {
		notes = append(notes, "the difference cannot be shown as text")
	}
	return notes
}

// The list shows this much of each other version: enough to see what kind
// of difference it is.
const (
	maxVersionLines = 8
	maxVersionLine  = 160
)

// versionLines shows under the list line of an item how its other versions
// differ from the one it names first. Values that look like secrets are
// hidden, as everywhere in the list.
func versionLines(it items.Item, from caller) string {
	var b strings.Builder
	for _, v := range it.Versions() {
		notes := append([]string{fmt.Sprintf("%s (+) next to %s (-)", andList(v.Hosts), versionBase(it))}, VersionNotes(it, v)...)
		fmt.Fprintf(&b, "    %s:\n", items.Printable(items.Redact(strings.Join(notes, "; "))))
		var lines []string
		for _, line := range strings.Split(items.BriefDiff(items.RedactDetail(it.ID, v.Diff)), "\n") {
			if strings.TrimSpace(strings.TrimLeft(line, "+-")) != "" && line[0] != ' ' && line[0] != '@' {
				lines = append(lines, line)
			}
		}
		for i, line := range lines {
			if i == maxVersionLines && len(lines) > maxVersionLines+1 {
				fmt.Fprintf(&b, "    … %d more lines: %s\n", len(lines)-i, from.call("diff", "item", items.Printable(it.ID)))
				break
			}
			b.WriteString("    " + items.Printable(oneLine(line, maxVersionLine)) + "\n")
		}
	}
	return b.String()
}

// decisionNote says what was decided about an item before, for its list
// line: "decided declined 2026-12-19", "left for later on 2026-12-19",
// "declined on 2026-12-19, changed since".
func decisionNote(it items.Item) string {
	if it.Decided && it.SeenAt != "" {
		return "noted as seen " + dateOf(it.SeenAt)
	}
	d := it.Decision
	if d == nil {
		if it.SeenBefore != "" {
			return fmt.Sprintf("noted as seen on %s, changed since", dateOf(it.SeenBefore))
		}
		return ""
	}
	date := dateOf(d.At)
	switch {
	case it.Decided:
		if d.Took != "" {
			return fmt.Sprintf("decided: the version of %s was taken %s", d.Took, date)
		}
		return fmt.Sprintf("decided %s %s", d.Decision, date)
	case it.Status == items.StatusChangedSinceDecision:
		was := d.Decision
		switch {
		case d.Decision == items.DecisionLater:
			was = "left for later"
		case d.Took != "":
			was = "the version of " + d.Took + " was taken"
		}
		return fmt.Sprintf("%s on %s, changed since", was, date)
	case d.Decision == items.DecisionLater:
		return "left for later on " + date
	}
	return ""
}

// distinctParts lists what comes with an item, each part once (the same
// part can come from several hosts).
func distinctParts(it items.Item) []items.Part {
	var out []items.Part
	seen := map[string]bool{}
	for _, p := range it.Parts {
		if !seen[p.ID] {
			seen[p.ID] = true
			out = append(out, p)
		}
	}
	return out
}

// partsPhrase words what comes with an item: "3 hooks and a status line
// (this host has its own status line)", "2 agents", "2 hooks that run it". The
// setting that switches a plugin on, or that names a marketplace, is the
// same change as the plugin or marketplace and is not counted. withOwn adds
// what this host has of them already.
func partsPhrase(it items.Item, withOwn bool) string {
	hooks, status, settings, own := 0, 0, 0, 0
	ownStatus := false
	kinds := map[string]int{}
	for _, p := range distinctParts(it) {
		kind, key, _ := strings.Cut(p.ID, ":")
		switch {
		case sameHook(it.ID, p.ID):
			// The same hook under another event: the item's own line
			// names the events.
			continue
		case kind == items.KindSetting && (strings.HasPrefix(key, "enabledPlugins.") || strings.HasPrefix(key, "extraKnownMarketplaces.")):
			continue
		case kind == items.KindSetting && key == "statusLine":
			status++
			ownStatus = ownStatus || p.ExistsHere
			continue
		case kind == items.KindSetting && strings.HasPrefix(key, "hooks."):
			hooks++
		case kind == items.KindSetting:
			settings++
		default:
			kinds[kind]++
		}
		if p.ExistsHere {
			own++
		}
	}
	var words []string
	switch {
	case hooks == 1 && it.Kind == items.KindHookScript:
		words = append(words, "a hook that runs it")
	case hooks > 0 && it.Kind == items.KindHookScript:
		words = append(words, fmt.Sprintf("%d hooks that run it", hooks))
	case hooks > 0:
		words = append(words, countNoun(hooks, "hook", "hooks"))
	}
	if status > 0 {
		words = append(words, "a status line")
	}
	if settings > 0 {
		words = append(words, countNoun(settings, "setting", "settings"))
	}
	for _, kind := range items.AllKinds() {
		if n := kinds[kind]; n > 0 {
			words = append(words, countNoun(n, items.KindNoun(kind, 1), items.KindNoun(kind, 2)))
		}
	}
	phrase := andList(words)
	var has []string
	if ownStatus {
		has = append(has, "this host has its own status line")
	}
	if own > 0 {
		has = append(has, fmt.Sprintf("%d of the others this host has in its own version", own))
	}
	if withOwn && len(has) > 0 && phrase != "" {
		phrase += " (" + strings.Join(has, "; ") + ")"
	}
	return phrase
}

// sameHook reports whether two ids name the same hook content set under
// two events ("setting:hooks.<event>.<content hash>").
func sameHook(a, b string) bool {
	const prefix = items.KindSetting + ":hooks."
	if a == b || !strings.HasPrefix(a, prefix) || !strings.HasPrefix(b, prefix) {
		return false
	}
	return a[strings.LastIndexByte(a, '.'):] == b[strings.LastIndexByte(b, '.'):]
}

// countNoun words a count: "a hook", "an agent", "3 hooks".
func countNoun(n int, one, many string) string {
	if n != 1 {
		return fmt.Sprintf("%d %s", n, many)
	}
	if strings.ContainsRune("aeiouAEIOU", rune(one[0])) || strings.HasPrefix(one, "MCP") {
		return "an " + one
	}
	return "a " + one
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

// infoReasons gives the wording of each reason an item is only information,
// in the order the reasons are listed.
var infoReasons = []struct{ reason, label string }{
	{items.ReasonBanned, "blocked in exchange.json, do not install"},
	{items.ReasonNewerThere, "newer version there, update with its own installer"},
	{items.ReasonChangedThere, "changed on another host since both were the same, this host keeps its own"},
	{items.ReasonRemovedThere, "removed on another host since both were the same, still on this host"},
	{items.ReasonDeclinedChanged, "declined before, changed since"},
	{items.ReasonOtherOSOnly, "made for another OS only"},
	{items.ReasonOtherOS, "made for another OS, as far as claude-exchange can tell"},
	{items.ReasonNeedsMissingFolder, "need folders that are not on this host"},
	{items.ReasonProvidedByPlugin, "a plugin here already provides a skill of the same name"},
	{items.ReasonMarketplaceAlone, "marketplaces known on another host, no plugin from them is offered"},
	{items.ReasonHostSetting, "settings every host keeps for itself, not set here"},
	{items.ReasonWrittenElsewhere, "hooks written on another OS, check that they run here before use"},
}

// infoLine is the one line about the items that need no decision: the
// reasons in a fixed order, and under each the items by kind. It is cut at
// maxInfoLine characters.
func infoLine(info []items.Item, from caller) string {
	var open []items.Item
	for _, it := range info {
		if !it.Decided {
			open = append(open, it)
		}
	}
	// Group by reason; reasons without wording of their own use the item's
	// sentence and come last.
	type group struct {
		label string
		list  []items.Item
	}
	var groups []*group
	byReason := map[string]*group{}
	for _, r := range infoReasons {
		byReason[r.reason] = &group{label: r.label}
		groups = append(groups, byReason[r.reason])
	}
	for _, it := range open {
		g := byReason[it.Reason]
		if g == nil {
			g = &group{label: it.Why}
			byReason[it.Reason] = g
			groups = append(groups, g)
		}
		g.list = append(g.list, it)
	}

	// One piece of text per item, so the line can be cut between items. A
	// hook is named by its event and matcher, not by its id, and the hooks
	// of a group stand together after its other settings.
	var pieces []string
	for _, g := range groups {
		perKind := map[string]int{}
		for _, it := range g.list {
			perKind[infoNoun(it, 1)]++
		}
		sort.SliceStable(g.list, func(i, j int) bool {
			a, b := g.list[i], g.list[j]
			return a.Kind == b.Kind && !isHookItem(a) && isHookItem(b)
		})
		for i, it := range g.list {
			piece := ", "
			switch {
			case i == 0 && len(pieces) == 0:
				piece = g.label + ": "
			case i == 0:
				piece = "; " + g.label + ": "
			}
			if i == 0 || infoNoun(g.list[i-1], 1) != infoNoun(it, 1) {
				piece += infoNoun(it, perKind[infoNoun(it, 1)]) + " "
			}
			_, name, _ := strings.Cut(items.Printable(it.ID), ":")
			if isHookItem(it) {
				name = strings.TrimPrefix(strings.TrimPrefix(it.Summary, "new "), "hook ")
			}
			piece += name
			if d := infoDetail(it); d != "" {
				piece += " (" + d + ")"
			}
			pieces = append(pieces, piece)
		}
	}
	prefix := fmt.Sprintf("For information, no decision needed (%d): ", len(open))
	if full := prefix + strings.Join(pieces, "") + "."; utf8.RuneCountInString(full) <= maxInfoLine {
		return full
	}
	// Keep as many items as fit together with the note that counts the rest.
	more := func(n int) string { return fmt.Sprintf(" … (+%d more: %s).", n, from.arg("show", "all")) }
	kept, used := 0, utf8.RuneCountInString(prefix)
	for i, piece := range pieces {
		if used+utf8.RuneCountInString(piece)+utf8.RuneCountInString(more(len(pieces)-i-1)) > maxInfoLine {
			break
		}
		used += utf8.RuneCountInString(piece)
		kept = i + 1
	}
	return prefix + strings.Join(pieces[:kept], "") + more(len(pieces)-kept)
}

// isHookItem reports whether an item is a hook entry of the settings.
func isHookItem(it items.Item) bool {
	return it.Kind == items.KindSetting && strings.HasPrefix(it.ID, items.KindSetting+":hooks.")
}

// infoNoun is the word the information line uses for n items like it:
// "hook" and "hooks" for hook entries, else the noun of the kind.
func infoNoun(it items.Item, n int) string {
	switch {
	case !isHookItem(it):
		return items.KindNoun(it.Kind, n)
	case n == 1:
		return "hook"
	}
	return "hooks"
}

// infoDetail is what the information line says about one item in brackets:
// the versions, the folder it needs, the host, and what comes with it.
func infoDetail(it items.Item) string {
	var parts []string
	switch {
	case it.Detail != "":
		parts = append(parts, it.Detail)
	case it.Reason == items.ReasonBanned:
		parts = append(parts, "remove it on "+andList(it.Sources))
	case it.Reason == items.ReasonChangedThere, it.Reason == items.ReasonMarketplaceAlone:
		parts = append(parts, "on "+andList(it.Sources))
	}
	if p := partsPhrase(it, false); p != "" {
		parts = append(parts, "with "+p)
	}
	return strings.Join(parts, "; ")
}

func dateOf(rfc string) string {
	if t, err := time.Parse(time.RFC3339, rfc); err == nil {
		return core.FormatDate(t)
	}
	return rfc
}

// diffItem shows one item in full: what it is, why claude-exchange placed it where it
// did, what comes with it, the content and how to apply it.
func diffItem(env *core.Env, id, host string, by caller) (string, error) {
	it, err := items.Find(env, id, host)
	if err != nil {
		return "", err
	}
	banned := it.Class == items.ClassBanned
	var b strings.Builder
	fmt.Fprintf(&b, "%s — %s\n", items.Printable(it.ID), it.Summary)

	from := "From " + strings.Join(it.Sources, ", ") + "."
	if it.Removed {
		from = "Bringing that here means removing it from this host."
	}
	others := versionHosts(it)
	if len(others) > 0 {
		from += " Other versions: " + strings.Join(others, ", ") + "."
	}
	switch {
	case it.PartOf != "":
		fmt.Fprintf(&b, "Part of %s: decided together with it. %s\n", it.PartOf, from)
		if banned {
			fmt.Fprintf(&b, "Blocked in exchange.json: do not install it.\n")
		}
	case banned:
		fmt.Fprintf(&b, "%s. %s\n", "Blocked"+strings.TrimPrefix(it.Why, "blocked"), from)
	case it.Kind == items.KindMemory && it.Disposition != items.DispHidden:
		fmt.Fprintf(&b, "Memory note: %s. %s\n", it.Why, from)
	case it.Reason == items.ReasonAddsEntries:
		fmt.Fprintf(&b, "To review: only the entries under \"adds\" below are new here; nothing here is removed. %s\n", from)
	case it.Disposition == items.DispAsk:
		fmt.Fprintf(&b, "To review: %s. %s\n", it.Why, from)
	case it.Disposition == items.DispInfo:
		fmt.Fprintf(&b, "For information: %s. %s\n", it.Why, from)
	default:
		fmt.Fprintf(&b, "Hidden: %s. %s\n", it.Why, from)
	}
	if d := it.Decision; d != nil {
		line := fmt.Sprintf("Last decision: %s on %s", d.Decision, dateOf(d.At))
		if d.Decision == items.DecisionLater {
			line = "Last decision: left for later on " + dateOf(d.At)
		}
		if d.Took != "" {
			line = fmt.Sprintf("Last decision: the version of %s was taken on %s", d.Took, dateOf(d.At))
		}
		if d.Note != "" {
			line += " (" + d.Note + ")"
		}
		if d.Hash != it.Hash {
			line += "; the item changed since"
		}
		b.WriteString(line + ".\n")
	}
	switch {
	case it.SeenAt != "":
		b.WriteString("Noted as seen on " + dateOf(it.SeenAt) + ".\n")
	case it.SeenBefore != "":
		b.WriteString("Noted as seen on " + dateOf(it.SeenBefore) + "; it changed since.\n")
	}
	asked := it.Disposition == items.DispAsk && it.PartOf == ""
	name := items.Printable(it.ID)
	switch {
	case it.PartOf != "":
	case host != "":
		fmt.Fprintf(&b, "Only the version of %s is shown. When you bring it here, record it with %s.\n", host, by.call("decide", "merged", name+"@"+host))
	case len(others) > 0 && asked:
		fmt.Fprintf(&b, "One question, %d versions: the others are shown below by how they differ from the one of %s. A no declines all of them; bringing one here settles the others. Record the one you brought here by its host, for example %s. In full: %s.\n",
			1+len(it.Versions()), versionBase(it), by.call("decide", "merged", name+"@"+others[0]), by.call("diff", "item", name, "host", others[0]))
	case len(others) > 0:
		fmt.Fprintf(&b, "Another version is on %s: %s shows it.\n", andList(others), by.call("diff", "item", name, "host", others[0]))
	}
	if asked || host != "" {
		items.MarkShown(env, []items.Item{it})
	}

	parts := distinctParts(it)
	if len(parts) > 0 {
		fmt.Fprintf(&b, "Comes with (%d), decided together with it:\n", len(parts))
		for _, p := range parts {
			line := "- " + items.Printable(p.ID+" — "+p.Title)
			if p.ExistsHere {
				line += " (this host has its own)"
			}
			b.WriteString(line + "\n")
		}
	}
	if notes := detailNotes(it, parts); len(notes) > 0 {
		b.WriteString("Notes: " + strings.TrimSuffix(strings.Join(notes, "; "), ".") + ".\n")
	}

	apply := "Apply"
	if it.Removed {
		apply = "Remove"
	} else {
		fmt.Fprintf(&b, "Source: %s\n", it.SourcePath)
	}
	switch cmd, unusual := applyCommand(it); {
	case unusual != "":
		fmt.Fprintf(&b, "No command: %s is unusual and could do harm on a command line; check the source file and ask the user.\n", unusual)
	case cmd != "":
		fmt.Fprintf(&b, "%s with: %s\n", apply, cmd)
	case it.Removed:
		fmt.Fprintf(&b, "Remove from: %s\n", it.LocalPath)
	default:
		fmt.Fprintf(&b, "Apply to: %s\n", it.LocalPath)
	}
	// A list that only gains entries shows those entries and nothing else:
	// their whole list next to this host's would read as if entries here were
	// removed.
	addsOnly := it.Reason == items.ReasonAddsEntries && it.Adds != ""
	if it.Adds != "" {
		fmt.Fprintf(&b, "--- adds (only these entries are new here) ---\n%s\n", strings.TrimRight(it.Adds, "\n"))
	}
	if !addsOnly && !it.Removed {
		fmt.Fprintf(&b, "--- theirs (%s) ---\n%s\n", it.Source, strings.TrimRight(it.Theirs, "\n"))
	}
	switch {
	case addsOnly:
	case it.Diff != "":
		fmt.Fprintf(&b, "--- diff (%s → %s) ---\n%s\n", env.Host, it.Source, strings.TrimRight(it.Diff, "\n"))
	case it.Mine != "":
		fmt.Fprintf(&b, "--- mine (%s) ---\n%s\n", env.Host, strings.TrimRight(it.Mine, "\n"))
	}
	if it.Truncated {
		b.WriteString("(Shortened; read the full file above.)\n")
	}
	if asked {
		for _, v := range it.Versions() {
			fmt.Fprintf(&b, "--- version of %s (- %s, + %s) ---\n", andList(v.Hosts), versionBase(it), v.Host)
			if notes := VersionNotes(it, v); len(notes) > 0 {
				b.WriteString("(" + items.Printable(strings.Join(notes, "; ")) + ")\n")
			}
			if d := strings.TrimRight(items.BriefDiff(v.Diff), "\n"); d != "" {
				b.WriteString(d + "\n")
			}
			if v.Truncated {
				b.WriteString("(Shortened.)\n")
			}
		}
	}
	b.WriteString("---\n")
	b.WriteString(closing(it, by) + "\n")
	return b.String(), nil
}

// detailNotes words an item's flags and notes for its detail.
func detailNotes(it items.Item, parts []items.Part) []string {
	var notes []string
	for _, f := range it.Flags {
		switch {
		case f == items.FlagOtherOSPaths:
			notes = append(notes, "names paths or programs of another OS: adapt them to this host")
		case f == items.FlagUpdatedThere:
			notes = append(notes, fmt.Sprintf("only %s changed it since both were the same", andList(it.Sources)))
		case strings.HasPrefix(f, items.FlagOverlaps):
			notes = append(notes, fmt.Sprintf("close to your section %q: compare the two before bringing it here", strings.TrimPrefix(f, items.FlagOverlaps)))
		case strings.HasPrefix(f, items.FlagNeeds):
			notes = append(notes, fmt.Sprintf("needs %s, not found here: install that first or adapt the path", strings.TrimPrefix(f, items.FlagNeeds)))
		case strings.HasPrefix(f, items.FlagOwnInstaller):
			note := fmt.Sprintf("ships its own installer (%s): install with it", strings.TrimPrefix(f, items.FlagOwnInstaller))
			for _, p := range parts {
				if strings.HasPrefix(p.ID, items.KindSetting+":hooks.") {
					note += ", do not copy the hooks by hand"
					break
				}
			}
			notes = append(notes, note)
		case strings.HasPrefix(f, items.FlagAlsoAs):
			host, title, _ := strings.Cut(strings.TrimPrefix(f, items.FlagAlsoAs), ": ")
			notes = append(notes, fmt.Sprintf("%s has the same text under the name %q; one decision covers both", host, title))
		case strings.HasPrefix(f, items.FlagLauncher):
			notes = append(notes, fmt.Sprintf("written for Windows: drop %s when you bring it here", strings.TrimPrefix(f, items.FlagLauncher)))
		case strings.HasPrefix(f, items.FlagRemovedOn):
			notes = append(notes, removedNote(f))
		}
	}
	for _, n := range strings.Split(it.Note, "; ") {
		// The flag above says the same in more words.
		if n == "" || n == "host-specific paths inside" && contains(it.Flags, items.FlagOtherOSPaths) {
			continue
		}
		notes = append(notes, n)
	}
	return notes
}

// closing is the last line of an item's detail: what to do with it.
func closing(it items.Item, from caller) string {
	const record = "record the whole review in one decide call."
	byName := "Bring it here only when the user asks for this item by name"
	switch it.Kind {
	case items.KindMCP:
		byName += fmt.Sprintf(" (then with the claude command above; never edit %s by hand)", filepath.Base(it.LocalPath))
	case items.KindPlugin, items.KindMarketplace:
		byName += " (then with the claude plugin command above; never edit installed_plugins.json or known_marketplaces.json by hand)"
	}
	switch {
	case it.Class == items.ClassBanned:
		return "Do not install it and do not offer it to the user. The call " + from.call("decide", "dismiss_info", "true") + " notes it as seen."
	case it.Kind == items.KindMemory:
		return "Do not ask the user about memory notes. When this one holds on every host, save it with the remember tool (name, description, body). Then record all notes in one call: " + from.call("decide", "kind", "memory", "merged", "[ids you saved]", "rest", "declined") + "."
	case it.PartOf != "":
		return fmt.Sprintf("It is applied and recorded together with %s: see %s.", it.PartOf, from.call("diff", "item", it.PartOf))
	case it.Removed && it.Disposition == items.DispInfo:
		return "For information only: no decision is needed and nothing is removed. Remove it here only when the user asks for this item by name. The call " + from.call("decide", "dismiss_info", "true") + " notes the information items as seen."
	case it.Removed && it.Disposition == items.DispAsk:
		return "claude-exchange removes nothing. Remove it here only when the user approved that in the review prompt: merged then means that you removed it, declined that this host keeps it. Then " + record
	case it.Disposition == items.DispInfo:
		return "For information only: no decision is needed and nothing is applied. " + byName + ". The call " + from.call("decide", "dismiss_info", "true") + " notes the information items as seen."
	case it.Disposition != items.DispAsk:
		return "claude-exchange left this out of the review: there is nothing to decide and nothing to apply. " + byName + "."
	}
	const approved = "Apply only what the user approved in the review prompt"
	switch it.Kind {
	case items.KindMCP:
		return fmt.Sprintf("%s: adapt paths and programs to this host, then register it with the claude command above; never edit %s by hand (a running Claude Code rewrites it). Installing it still follows the user's own install rules. Then %s",
			approved, filepath.Base(it.LocalPath), record)
	case items.KindPlugin, items.KindMarketplace:
		return approved + ", with the claude plugin command above (it follows the user's own install rules); never edit installed_plugins.json or known_marketplaces.json by hand. Then " + record
	case items.KindSkill:
		return approved + " (installing it still follows the user's own install rules), then " + record
	}
	return approved + ", then " + record
}

// plainName is a name that can stand in a command as it is. Names come from
// other hosts, and a session is told to run the command.
var plainName = regexp.MustCompile(`^[A-Za-z0-9_@.][A-Za-z0-9_@./-]*$`)

// applyCommand is the claude command that applies an MCP, plugin or
// marketplace item, "" for items that are file edits. unusual says which text
// from the other host does not belong on a command line; then there is no
// command.
func applyCommand(it items.Item) (cmd, unusual string) {
	if it.Removed {
		return removeCommand(it)
	}
	_, key, _ := strings.Cut(it.ID, ":")
	switch it.Kind {
	case items.KindMCP:
		scope, hint := "user", ""
		if strings.Contains(it.Note, "project scope") {
			_, key, _ = strings.Cut(key, "/")
			scope, hint = "local", " (run in that project's folder on this host)"
		}
		def := "'<the definition from the source file, adapted to this host>'"
		if d := compactJSON(it.Theirs); d != "" && !it.Truncated {
			def = core.ShellQuote(d)
		}
		cmd = fmt.Sprintf("claude mcp add-json --scope %s %s %s%s", scope, key, def, hint)
	case items.KindPlugin:
		cmd = "claude plugin install " + key
	case items.KindMarketplace:
		src := marketplaceSource(it.Theirs)
		switch {
		case src == "":
			return "claude plugin marketplace add <its source, shown above>", ""
		case strings.HasPrefix(src, "-"):
			return "", "the source " + items.Printable(src)
		}
		return "claude plugin marketplace add " + core.ShellWord(src), ""
	default:
		return "", ""
	}
	if !plainName.MatchString(key) {
		return "", "the name " + items.Printable(key)
	}
	return cmd, ""
}

// removeCommand is the claude command that removes an item from this host, as
// applyCommand is the one that brings it here. A setting that came with its
// plugin or marketplace goes with that.
func removeCommand(it items.Item) (cmd, unusual string) {
	id := it.ID
	if len(it.Parts) > 0 {
		id = it.Parts[0].ID
	}
	kind, key, _ := strings.Cut(id, ":")
	hint := ""
	switch kind {
	case items.KindMCP:
		cmd = "claude mcp remove --scope user "
		if strings.Contains(it.Note, "project scope") {
			_, key, _ = strings.Cut(key, "/")
			cmd, hint = "claude mcp remove --scope local ", " (run in that project's folder on this host)"
		}
	case items.KindPlugin:
		cmd = "claude plugin uninstall "
	case items.KindMarketplace:
		cmd = "claude plugin marketplace remove "
	default:
		return "", ""
	}
	if !plainName.MatchString(key) {
		return "", "the name " + items.Printable(key)
	}
	return cmd + key + hint, ""
}

func compactJSON(s string) string {
	v, err := ojson.Parse([]byte(s))
	if err != nil {
		return ""
	}
	data, err := ojson.MarshalCompact(v)
	if err != nil {
		return ""
	}
	return string(data)
}

// marketplaceSource finds the repository, URL or path a marketplace item's
// definition names, "" when it names none.
func marketplaceSource(theirs string) string {
	v, err := ojson.Parse([]byte(theirs))
	obj, ok := v.(*ojson.Object)
	if err != nil || !ok {
		return ""
	}
	for _, k := range []string{"known_marketplaces", "extraKnownMarketplaces"} {
		src := obj.Object(k).Object("source")
		for _, f := range []string{"repo", "url", "path"} {
			if s := src.String(f); s != "" {
				return s
			}
		}
	}
	return ""
}

// runDecide records the outcome of a review. It takes one of two forms: the
// lists merged, declined and later (and dismiss_info), or the older single
// form item + decision (+ host). With kind=memory the call is about memory
// notes only, and rest records every listed note that no list names.
func runDecide(env *core.Env, a request) (string, error) {
	note := strings.TrimSpace(a.raw("note"))
	single := a.has("item") || a.has("decision") || a.has("host")
	lists := []struct{ name, decision string }{
		{"merged", items.DecisionMerged}, {"declined", items.DecisionDeclined}, {"later", items.DecisionLater},
	}
	memory, rest := a.str("kind") == items.KindMemory, a.str("rest")
	batch := a.flag("dismiss_info") || rest != ""
	for _, l := range lists {
		batch = batch || a.has(l.name)
	}
	var choices []items.Choice
	switch {
	case rest != "" && !memory:
		return "", fmt.Errorf("rest is only for memory notes: give %s with it. Items of a review are named one by one in merged, declined or later", a.from.arg("kind", "memory"))
	case single && batch:
		return "", fmt.Errorf("give either the lists merged, declined and later (a whole review), or item with decision (one item), not both")
	case single:
		id, decision := a.str("item"), a.str("decision")
		if id == "" {
			return "", fmt.Errorf("decide needs \"item\" (an item id) next to \"decision\"")
		}
		if decision == "" {
			return "", fmt.Errorf("decide needs \"decision\" (merged, declined or later) next to \"item\"")
		}
		choices = append(choices, items.Choice{ID: id, Host: a.str("host"), Decision: decision, Note: note})
	case batch:
		in := map[string]string{}
		for _, l := range lists {
			for _, id := range a.list(l.name) {
				id = strings.TrimSpace(id)
				switch other, dup := in[id]; {
				case id == "", dup && other == l.name:
					continue
				case dup:
					return "", fmt.Errorf("%s is in both %s and %s; an item gets one decision", short(id), other, l.name)
				}
				in[id] = l.name
				choices = append(choices, items.Choice{ID: id, Decision: l.decision, Note: note})
			}
		}
		if len(choices) == 0 && !a.flag("dismiss_info") && rest == "" {
			return "", fmt.Errorf("nothing to record: the lists merged, declined and later are empty")
		}
	case memory:
		return "", fmt.Errorf("nothing to record: give the ids of the memory notes you saved in merged, and %s for every other note on the list", a.from.arg("rest", "declined"))
	default:
		return "", fmt.Errorf("nothing to record: give item ids in merged, declined or later (an item the user did not answer goes in later)")
	}
	if memory {
		if a.flag("dismiss_info") {
			return "", fmt.Errorf("dismiss_info belongs to the review of settings, skills and the like, not to memory notes; leave it out of a call with %s. Nothing was recorded", a.from.arg("kind", "memory"))
		}
		for _, c := range choices {
			if !strings.HasPrefix(c.ID, items.KindMemory+":") {
				return "", fmt.Errorf("%s records memory notes only, and %s is not one (their ids start with \"memory:\"); record it in a call without kind. Nothing was recorded", a.from.arg("kind", "memory"), short(c.ID))
			}
		}
	}

	res, err := items.DecideMany(env, choices, items.DecideOptions{DismissInfo: a.flag("dismiss_info"), MemoryRest: rest})
	if err != nil {
		return "", err
	}
	var reviewed []string
	for _, host := range res.MemoryDone {
		newest := items.NewestMemory(env, host)
		if !newest.IsZero() && digest.MarkMemorySeen(env, host, newest) == nil {
			reviewed = append(reviewed, host)
		}
	}
	memoryDone := ""
	if len(reviewed) > 0 {
		memoryDone = fmt.Sprintf("All new memory files of %s are reviewed; they no longer show as news.", andList(reviewed))
	}

	var b strings.Builder
	if single && len(res.Items) == 1 {
		fmt.Fprintf(&b, "Recorded: %s from %s → %s.\n", choices[0].ID, strings.Join(res.Items[0].Sources, ", "), choices[0].Decision)
		if memoryDone != "" {
			b.WriteString(memoryDone + "\n")
		}
	} else {
		var config, notes []items.Recorded
		for _, r := range res.Items {
			if r.Kind == items.KindMemory {
				notes = append(notes, r)
			} else {
				config = append(config, r)
			}
		}
		if len(config) > 0 {
			records := 0
			for _, r := range config {
				records += r.Records
			}
			fmt.Fprintf(&b, "Recorded %s: %s", plural(len(config), "item", "items"), decisionCounts(config))
			if records > len(config) {
				fmt.Fprintf(&b, " (%d records: every host and version that was shown, with their parts)", records)
			}
			b.WriteString(".\n")
		}
		switch {
		case len(notes) > 0:
			fmt.Fprintf(&b, "Recorded %s: %s.", plural(len(notes), "memory note", "memory notes"), decisionCounts(notes))
			if memoryDone != "" {
				b.WriteString(" " + memoryDone)
			}
			b.WriteString("\n")
		case rest != "":
			b.WriteString("No memory notes were left to record.\n")
		}
	}
	var settled, unseen []string
	for _, r := range res.Items {
		if len(r.Settled) > 0 {
			settled = append(settled, fmt.Sprintf("%s of %s", r.ID, andList(r.Settled)))
		}
		if len(r.Unseen) > 0 {
			unseen = append(unseen, fmt.Sprintf("%s of %s", r.ID, andList(r.Unseen)))
		}
	}
	if n := len(settled); n > 0 {
		fmt.Fprintf(&b, "Other versions, settled because one was brought here (%d): %s.\n", n, items.Printable(strings.Join(settled, ", ")))
	}
	if n := len(unseen); n > 0 {
		fmt.Fprintf(&b, "Another version that was not shown is not decided (%d): %s. See it with %s.\n",
			n, items.Printable(strings.Join(unseen, ", ")), a.from.call("diff", "item", "<id>", "host", "<host>"))
	}
	if n := len(res.Unshown); n > 0 {
		fmt.Fprintf(&b, "Not recorded (%d): %s. The user was not shown what it is now, so it stays undecided. %s shows it.\n",
			n, items.Printable(strings.Join(res.Unshown, ", ")), a.from.call("diff", "item", "<id>"))
	}
	switch n := len(res.InfoNoted); {
	case n > 0:
		fmt.Fprintf(&b, "Noted %s as seen.\n", plural(n, "information item", "information items"))
	case a.flag("dismiss_info"):
		b.WriteString("No information items to note as seen.\n")
	}
	var sameHere, sameInBank []string
	for _, id := range res.AlreadySame {
		if strings.HasPrefix(id, items.KindMemory+":") {
			sameInBank = append(sameInBank, id)
		} else {
			sameHere = append(sameHere, id)
		}
	}
	if n := len(sameHere); n > 0 {
		fmt.Fprintf(&b, "Already the same here, nothing to record (%d): %s.\n", n, strings.Join(sameHere, ", "))
	}
	if n := len(sameInBank); n > 0 {
		fmt.Fprintf(&b, "Already in the shared notes with the same text, nothing to record (%d): %s.\n", n, strings.Join(sameInBank, ", "))
	}
	if n := len(res.Incomplete); n > 0 {
		fmt.Fprintf(&b, "Not recorded as merged for every host (%d): %s. Entries of that list are still missing here: %s shows them under \"adds\". Add them, or record the item as later.\n",
			n, items.Printable(strings.Join(res.Incomplete, ", ")), a.from.call("diff", "item", "<id>"))
	}
	if n := len(res.StillHere); n > 0 {
		fmt.Fprintf(&b, "Not recorded as merged (%d): %s. Another host removed it, and it is still on this host. Remove it here, or record it as declined (this host keeps it) or later.\n",
			n, items.Printable(strings.Join(res.StillHere, ", ")))
	}
	if n := len(res.Parts); n > 0 {
		fmt.Fprintf(&b, "Not recorded (%d): %s.\n", n, items.PartsSentence(res.Parts))
	}
	var ids []string
	for _, m := range res.NotFound {
		if m.Version {
			fmt.Fprintf(&b, "Not recorded: %s.\n", items.Printable(m.Why))
		} else {
			ids = append(ids, short(m.ID))
		}
	}
	if n := len(ids); n > 0 {
		what := "not an item here"
		if n > 1 {
			what = "not items here"
		}
		fmt.Fprintf(&b, "Not found (%d): %s — %s; list the items with the diff tool.\n", n, strings.Join(ids, ", "), what)
	}
	if n := len(res.Open); n > 0 && !single {
		const show = 8
		list := items.Printable(strings.Join(res.Open[:min(show, n)], ", "))
		if n > show {
			list += fmt.Sprintf(" and %d more", n-show)
		}
		fmt.Fprintf(&b, "Not named, still to review (%d): %s.\n", n, list)
	}
	return b.String(), nil
}

// decisionCounts words what was recorded: "4 merged, 1 declined, 1 left
// for later".
func decisionCounts(list []items.Recorded) string {
	n := map[string]int{}
	for _, r := range list {
		n[r.Decision]++
	}
	var parts []string
	for _, d := range []struct{ decision, word string }{
		{items.DecisionMerged, "merged"}, {items.DecisionDeclined, "declined"}, {items.DecisionLater, "left for later"},
	} {
		if n[d.decision] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n[d.decision], d.word))
		}
	}
	return strings.Join(parts, ", ")
}

// oneLine collapses whitespace and cuts s to n characters.
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
