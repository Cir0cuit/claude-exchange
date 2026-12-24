package app

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/Cir0cuit/claude-exchange/internal/items"
)

const (
	// memoryPageLines is the most notes one page of the memory list holds.
	memoryPageLines = 100
	// memoryPageChars is the most characters the notes of one page take,
	// headings included. With the lines above and below them a page stays
	// under MaxOutput, so no page is ever cut and no note is lost on the way.
	memoryPageChars = 17000
	// maxMemoryDescription is the most characters of a note's description
	// its line shows.
	maxMemoryDescription = 90
)

// memorySections are the parts of the memory list, in the order they are
// printed. The last one holds the hidden notes and is listed only on
// request.
var memorySections = []string{
	"Likely worth sharing: the user's preferences and feedback",
	"Other notes",
	"Already in the shared notes under the same name, text differs: read the shared note first; saving replaces it, so save again only what adds something, merged into its text",
	"Hidden: " + items.HiddenOneProject,
}

const memoryHiddenSection = 3

// memoryRow is one note of the memory list.
type memoryRow struct {
	section int    // index in memorySections
	group   string // the host and the folder the note's file is in
	line    string
}

func memorySection(it items.Item) int {
	switch {
	case it.Disposition == items.DispHidden:
		return memoryHiddenSection
	case it.Tier == items.TierLikely:
		return 0
	case it.Tier == items.TierInBank:
		return 2
	}
	return 1
}

// memoryLine is the list line of one memory note:
// "- <id> [<type>] <description> (also on <hosts>; <earlier decision>)".
func memoryLine(it items.Item) string {
	// The type comes from the note's own file: keep it to one short word.
	typ := oneLine(it.MemType, 20)
	if typ == "" {
		typ = "no type"
	}
	line := fmt.Sprintf("- %s [%s] %s", it.ID, typ, oneLine(it.Summary, maxMemoryDescription))
	var notes []string
	if len(it.Sources) > 1 {
		notes = append(notes, "also on "+andList(it.Sources[1:]))
	}
	if d := decisionNote(it); d != "" {
		notes = append(notes, d)
	}
	if len(notes) > 0 {
		line += " (" + strings.Join(notes, "; ") + ")"
	}
	return line
}

// memoryPage collects the text of one page: the notes, each section and
// each folder under its own heading.
type memoryPage struct {
	b       strings.Builder
	notes   int
	chars   int
	section int
	group   string
}

// text is what adding r to the page appends: the headings r starts on this
// page, then its line. continued tells that an earlier page began r's
// section.
func (p *memoryPage) text(r memoryRow, counts []int, continued bool) string {
	var t string
	if p.notes == 0 || r.section != p.section {
		more := ""
		if continued {
			more = ", continued"
		}
		t += fmt.Sprintf("%s (%d%s)\n", memorySections[r.section], counts[r.section], more)
	}
	if p.notes == 0 || r.section != p.section || r.group != p.group {
		t += r.group + "\n"
	}
	return t + r.line + "\n"
}

func (p *memoryPage) add(r memoryRow, t string) {
	p.b.WriteString(t)
	p.notes++
	p.chars += utf8.RuneCountInString(t)
	p.section, p.group = r.section, r.group
}

// memoryPages splits the rows into pages of at most memoryPageLines notes
// and memoryPageChars characters.
func memoryPages(rows []memoryRow) []string {
	counts := make([]int, len(memorySections))
	for _, r := range rows {
		counts[r.section]++
	}
	var pages []string
	started := make([]bool, len(memorySections)) // sections an earlier page began
	page := &memoryPage{}
	for _, r := range rows {
		t := page.text(r, counts, started[r.section])
		if page.notes > 0 && (page.notes >= memoryPageLines || page.chars+utf8.RuneCountInString(t) > memoryPageChars) {
			pages = append(pages, page.b.String())
			for s := 0; s <= page.section; s++ {
				started[s] = true
			}
			page = &memoryPage{}
			t = page.text(r, counts, started[r.section])
		}
		page.add(r, t)
	}
	if page.notes > 0 {
		pages = append(pages, page.b.String())
	}
	return pages
}

// memoryList prints the memory notes of other hosts that are still to sort,
// one page at a time. Nobody is asked about them: the model sorts them and
// saves what holds on every host. showAll also lists the notes claude-exchange left out.
func memoryList(f items.Filter, all []items.Item, showAll bool, page int, from caller) (string, error) {
	var rows []memoryRow
	toSort, later, hidden := 0, 0, 0
	for _, it := range all {
		section := memorySection(it)
		switch {
		case it.Decided:
		case section == memoryHiddenSection:
			hidden++
		case isLater(it):
			later++
		default:
			toSort++
		}
		if section == memoryHiddenSection && !showAll {
			continue
		}
		folder := filepath.Dir(it.SourcePath) + string(filepath.Separator)
		rows = append(rows, memoryRow{section: section, group: it.Source + ", files in " + folder, line: memoryLine(it)})
	}
	// items.Diff sorts by tier, host and id already; this only keeps the
	// sections together whatever the order was.
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].section < rows[j].section })
	pages := memoryPages(rows)
	if page < 1 {
		page = 1
	}
	if page > 1 && page > len(pages) {
		return "", fmt.Errorf("there is no page %d: the list of memory notes has %s", page, plural(len(pages), "page", "pages"))
	}

	who := "other hosts"
	if len(f.Hosts) > 0 {
		who = andList(f.Hosts)
	}
	var aside []string
	if later > 0 {
		aside = append(aside, fmt.Sprintf("+%d left for later", later))
	}
	switch {
	case hidden > 0 && showAll:
		aside = append(aside, fmt.Sprintf("%d hidden: %s, listed last", hidden, items.HiddenOneProject))
	case hidden > 0:
		aside = append(aside, fmt.Sprintf("%d more hidden: %s; %s lists them", hidden, items.HiddenOneProject, from.arg("show", "all")))
	}
	left := ""
	if len(aside) > 0 {
		left = " (" + strings.Join(aside, "; ") + ")"
	}

	var b strings.Builder
	switch {
	case toSort == 0 && later > 0:
		fmt.Fprintf(&b, "No memory notes of %s to sort%s. The ones left for later are listed here: when you have sorted them, record them with %s, as before.", who, left, from.call("decide", "kind", "memory"))
	case toSort == 0:
		fmt.Fprintf(&b, "No memory notes of %s to sort%s.", who, left)
	case len(f.Hosts) > 0:
		fmt.Fprintf(&b, "%s of %s to sort%s. Do not ask the user about them: save what holds on every host with the remember tool, then record them in one call: %s. Do not use rest for this list: rest also covers the notes of the hosts this list leaves out.",
			plural(toSort, "memory note", "memory notes"), who, left, from.call("decide", "kind", "memory", "merged", "[ids you saved]", "declined", "[the other ids]"))
	default:
		fmt.Fprintf(&b, "%s of %s to sort%s. Do not ask the user about them: save what holds on every host with the remember tool, then record all of them in one call: %s.",
			plural(toSort, "memory note", "memory notes"), who, left, from.call("decide", "kind", "memory", "merged", "[ids you saved]", "rest", "declined"))
	}
	b.WriteString("\n")
	if len(pages) == 0 {
		return b.String(), nil
	}
	b.WriteString("Each line: id [type] description. One note in full: " + from.call("diff", "item", "<id>") + "; its file is in the folder named above it.\n\n")
	b.WriteString(pages[page-1])
	if len(pages) > 1 {
		if page == len(pages) {
			fmt.Fprintf(&b, "[page %d of %d; this is the last page]\n", page, len(pages))
		} else {
			next := []string{"kind", "memory"}
			if len(f.Hosts) > 0 {
				next = append(next, "host", strings.Join(f.Hosts, ","))
			}
			switch {
			case f.IncludeDecided:
				next = append(next, "include_decided", "true")
			case showAll:
				next = append(next, "show", "all")
			}
			fmt.Fprintf(&b, "[page %d of %d; next: %s. Read every page before you record anything: rest covers the notes of every page.]\n",
				page, len(pages), from.call("diff", append(next, "page", fmt.Sprint(page+1))...))
		}
	}
	return b.String(), nil
}
