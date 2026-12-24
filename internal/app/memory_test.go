package app

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/items"
)

// memoryWorld is a made-up setup for the list of memory notes. This host is
// "debian"; fedora has the same home folder, windows is the user "wu".
type memoryWorld struct {
	*fixture
	here string // the project folder of this host's home
	win  string // the project folder of the Windows home
}

func newMemoryWorld(t *testing.T) *memoryWorld {
	t.Helper()
	f := newFixture(t, true)
	t.Setenv("CX_HOST", "debian")
	home := filepath.Join(f.root, "home")
	for _, h := range []core.HostInfo{
		{Host: "fedora", OS: "linux", User: "u", Home: home},
		{Host: "windows", OS: "windows", User: "wu", Home: `C:\Users\wu`},
	} {
		if err := core.WriteHostInfo(filepath.Join(f.share, "hosts", h.Host, "host.json"), h); err != nil {
			t.Fatal(err)
		}
	}
	return &memoryWorld{fixture: f, here: core.Slug(home), win: core.Slug(`C:\Users\wu`)}
}

// note writes a memory note of host into one of its project folders.
func (w *memoryWorld) note(host, project, name, typ, description, body string) {
	w.t.Helper()
	fm := "---\nname: " + name + "\ndescription: " + description + "\n"
	if typ != "" {
		fm += "metadata:\n  type: " + typ + "\n"
	}
	write(w.t, filepath.Join(w.share, "hosts", host, "claude", "projects", project, "memory", name+".md"), fm+"---\n"+body+"\n")
}

// bank writes a note of the shared memory bank.
func (w *memoryWorld) bank(name, body string) {
	w.t.Helper()
	write(w.t, filepath.Join(w.share, "memory", name+".md"), "---\nname: "+name+"\ndescription: In the bank\n---\n"+body+"\n")
}

// out runs a tool and replaces the temp folders by fixed names, so that
// whole outputs can be compared.
func (w *memoryWorld) out(name string, a map[string]any) string {
	w.t.Helper()
	out := strings.ReplaceAll(w.mustCall(name, a), w.share, "<share>")
	return strings.ReplaceAll(out, w.here, "<here>")
}

// folder is the heading of the notes of one host and project folder.
func folder(host, project string) string {
	return host + ", files in <share>" + filepath.FromSlash("/hosts/"+host+"/claude/projects/"+project+"/memory/") + "\n"
}

// sixNotes fills the world with one note of every sort: the same preference
// on two hosts, a fact, a note without a type, a note the bank has under the
// same name with another text, a note identical to the bank's and a note of
// one project.
func (w *memoryWorld) sixNotes() {
	w.bank("tone-rule", "Be direct.")
	w.bank("same-rule", "Exactly this.")
	w.note("fedora", w.here, "pref-short", "feedback", "The user wants short answers", "Prefers short answers.")
	w.note("windows", w.win, "pref_short", "feedback", "Short answers", "Prefers short answers.")
	w.note("windows", w.win, "locker", "project",
		"The locker has two shelves, one for each of the two groups, and a third drawer that every one of them can use", "Two shelves.")
	w.note("fedora", w.here+"-tool", "habit", "", "Runs the tests before a commit", "Tests first.")
	w.note("windows", w.win, "Tone_Rule", "user", "How to talk", "Be direct and brief.")
	w.note("windows", w.win, "same_rule", "feedback", "The same as the bank", "Exactly this.")
	w.note("windows", w.win+"-dev", "build", "project", "The build needs 8 GB", "8 GB.")
}

const memoryHead = "Do not ask the user about them: save what holds on every host with exchange_remember, then record all of them in one call: exchange_decide kind=memory merged=[ids you saved] rest=declined.\n" + memoryEach

const memoryEach = "Each line: id [type] description. One note in full: exchange_diff item=<id>; its file is in the folder named above it.\n\n"

// The list is in tiers, each note under the folder its file is in, with its
// type; a note of one project is counted and left out.
func TestMemoryList(t *testing.T) {
	w := newMemoryWorld(t)
	w.sixNotes()
	likely := "Likely worth sharing: the user's preferences and feedback (1)\n" +
		folder("fedora", "<here>") +
		"- memory:<here>/pref-short [feedback] The user wants short answers (also on windows)\n"
	other := "Other notes (2)\n" +
		folder("fedora", "<here>-tool") +
		"- memory:<here>-tool/habit [no type] Runs the tests before a commit\n" +
		folder("windows", "C--Users-wu") +
		"- memory:C--Users-wu/locker [project] The locker has two shelves, one for each of the two groups, and a third drawer that every…\n"
	inBank := "Already in the shared bank under the same name, text differs: read the bank's note first; saving replaces it, so save again only what adds something, merged into the bank's text (1)\n" +
		folder("windows", "C--Users-wu") +
		"- memory:C--Users-wu/Tone_Rule [user] How to talk\n"
	hidden := "Hidden: notes of one project (1)\n" +
		folder("windows", "C--Users-wu-dev") +
		"- memory:C--Users-wu-dev/build [project] The build needs 8 GB\n"

	wantText(t, w.out("exchange_diff", map[string]any{"kind": "memory"}),
		"4 memory notes of other hosts to sort (1 more hidden: notes of one project; show=all lists them). "+memoryHead+likely+other+inBank)
	wantText(t, w.out("exchange_diff", map[string]any{"kind": "memory", "show": "all"}),
		"4 memory notes of other hosts to sort (1 hidden: notes of one project, listed last). "+memoryHead+likely+other+inBank+hidden)

	// One host only: the rest of the notes is not this list's to record.
	out := w.out("exchange_diff", map[string]any{"kind": "memory", "host": "fedora"})
	wantText(t, out, "2 memory notes of fedora to sort. Do not ask the user about them: save what holds on every host with exchange_remember, then record them in one call: exchange_decide kind=memory merged=[ids you saved] declined=[the other ids]. Do not use rest for this list: rest also covers the notes of the hosts this list leaves out.\n"+
		memoryEach+
		"Likely worth sharing: the user's preferences and feedback (1)\n"+folder("fedora", "<here>")+
		"- memory:<here>/pref-short [feedback] The user wants short answers\n"+
		"Other notes (1)\n"+folder("fedora", "<here>-tool")+
		"- memory:<here>-tool/habit [no type] Runs the tests before a commit\n")

	// One note in full, by either of its names.
	out = w.out("exchange_diff", map[string]any{"item": "memory:C--Users-wu/pref_short"})
	wantContains(t, out, "memory:<here>/pref-short — The user wants short answers\n",
		"Memory note: a preference or feedback of the user; likely worth sharing. From fedora, windows.\n",
		"--- theirs (fedora) ---\n", "Prefers short answers.",
		"Do not ask the user about memory notes.", "exchange_decide kind=memory merged=[ids you saved] rest=declined.")
	out = w.out("exchange_diff", map[string]any{"item": "memory:C--Users-wu/Tone_Rule"})
	wantContains(t, out, "Memory note: the shared bank has a note of this name with another text. From windows.\n", "--- diff (debian → windows) ---\n", "+Be direct and brief.")

	// The memory list is never part of the review list, and page belongs to it.
	if out := w.out("exchange_diff", nil); strings.Contains(out, "memory:") || !strings.Contains(out, "Memory notes of other hosts: kind=memory.") {
		t.Errorf("review list:\n%s", out)
	}
	if _, err := w.call("exchange_diff", map[string]any{"page": 2}); err == nil || !strings.Contains(err.Error(), "page is only for the list of memory notes (kind=memory)") {
		t.Errorf("page without kind=memory: %v", err)
	}
	if _, err := w.call("exchange_diff", map[string]any{"kind": "memory", "page": 2}); err == nil || !strings.Contains(err.Error(), "there is no page 2: the list of memory notes has 1 page") {
		t.Errorf("page 2 of 1: %v", err)
	}
	if out := w.out("exchange_diff", map[string]any{"kind": "memory", "page": 1}); !strings.HasPrefix(out, "4 memory notes of other hosts to sort") || strings.Contains(out, "[page") {
		t.Errorf("page 1 of a short list:\n%s", out)
	}
}

func TestMemoryListEmpty(t *testing.T) {
	w := newMemoryWorld(t)
	wantText(t, w.out("exchange_diff", map[string]any{"kind": "memory"}), "No memory notes of other hosts to sort.\n")
	w.note("windows", w.win+"-dev", "build", "project", "The build needs 8 GB", "8 GB.")
	wantText(t, w.out("exchange_diff", map[string]any{"kind": "memory"}),
		"No memory notes of other hosts to sort (1 more hidden: notes of one project; show=all lists them).\n")
	if _, err := w.call("exchange_decide", map[string]any{"kind": "memory", "rest": "declined"}); err != nil {
		t.Fatal(err)
	}
	if got := w.decisions(); len(got) != 0 {
		t.Errorf("a hidden note was recorded: %v", got)
	}
}

// newer gives a file a modification time after every file written so far, as
// a note written after the last review has.
func newer(t *testing.T, path string) {
	t.Helper()
	at := time.Now().Add(time.Minute)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

// decisions lists the memory notes that carry a decision, decided ones
// included: id → decision.
func (w *memoryWorld) decisions() map[string]string {
	w.t.Helper()
	list, err := items.Diff(w.env(), items.Filter{Kinds: []string{items.KindMemory}, IncludeDecided: true})
	if err != nil {
		w.t.Fatal(err)
	}
	out := map[string]string{}
	for _, it := range list {
		if it.Decision != nil {
			out[it.ID] = it.Decision.Decision
		}
	}
	return out
}

var memoryIDLine = regexp.MustCompile(`(?m)^- (memory:\S+) \[`)

// pagesOf reads every page of the memory list and returns them, with the ids
// of all notes in the order listed.
func (w *memoryWorld) pagesOf(a map[string]any) (pages []string, ids []string) {
	w.t.Helper()
	for page := 1; ; page++ {
		args := map[string]any{"kind": "memory", "page": page}
		for k, v := range a {
			args[k] = v
		}
		out := w.out("exchange_diff", args)
		pages = append(pages, out)
		for _, m := range memoryIDLine.FindAllStringSubmatch(out, -1) {
			ids = append(ids, m[1])
		}
		if !strings.Contains(out, "; next: exchange_diff kind=memory") {
			return pages, ids
		}
		if page > 50 {
			w.t.Fatal("the list does not end")
		}
	}
}

// A long list comes in pages of at most 100 notes. No page is cut, and every
// note is on exactly one page.
func TestMemoryPages(t *testing.T) {
	w := newMemoryWorld(t)
	for i := 0; i < 130; i++ {
		w.note("windows", w.win, fmt.Sprintf("pref-%03d", i), "feedback", fmt.Sprintf("Preference %d", i), fmt.Sprintf("Preference %d.", i))
	}
	for i := 0; i < 95; i++ {
		w.note("fedora", w.here+"-tool", fmt.Sprintf("fact-%03d", i), "", fmt.Sprintf("Fact %d", i), fmt.Sprintf("Fact %d.", i))
	}
	w.note("windows", w.win+"-dev", "build", "project", "The build needs 8 GB", "8 GB.")

	pages, ids := w.pagesOf(nil)
	if len(pages) != 3 || len(ids) != 225 {
		t.Fatalf("%d pages with %d notes, want 3 pages with 225 notes", len(pages), len(ids))
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			t.Errorf("%s is on two pages", id)
		}
		seen[id] = true
	}
	for i, page := range pages {
		if n := len(memoryIDLine.FindAllString(page, -1)); n > memoryPageLines || utf8.RuneCountInString(page) > MaxOutput || strings.Contains(page, "output cut") {
			t.Errorf("page %d: %d notes, %d characters", i+1, n, utf8.RuneCountInString(page))
		}
		if !strings.HasPrefix(page, "225 memory notes of other hosts to sort (1 more hidden: notes of one project; show=all lists them). "+memoryHead) {
			t.Errorf("page %d starts:\n%s", i+1, strings.SplitN(page, "\n", 2)[0])
		}
	}
	// Page 1: the first 100 of the 130 preferences. Page 2: the other 30,
	// under a heading that says the section goes on, then 70 facts.
	wantContains(t, pages[0], "\n\nLikely worth sharing: the user's preferences and feedback (130)\n"+folder("windows", "C--Users-wu")+"- memory:C--Users-wu/pref-000 [feedback] Preference 0\n",
		"- memory:C--Users-wu/pref-099 [feedback] Preference 99\n"+
			"[page 1 of 3; next: exchange_diff kind=memory page=2. Read every page before you record anything: rest covers the notes of every page.]\n")
	wantContains(t, pages[1], "\n\nLikely worth sharing: the user's preferences and feedback (130, continued)\n"+folder("windows", "C--Users-wu")+"- memory:C--Users-wu/pref-100 [feedback] Preference 100\n",
		"- memory:C--Users-wu/pref-129 [feedback] Preference 129\nOther notes (95)\n"+folder("fedora", "<here>-tool")+"- memory:<here>-tool/fact-000 [no type] Fact 0\n",
		"[page 2 of 3; next: exchange_diff kind=memory page=3. Read")
	wantContains(t, pages[2], "\n\nOther notes (95, continued)\n"+folder("fedora", "<here>-tool")+"- memory:<here>-tool/fact-070 [no type] Fact 70\n",
		"- memory:<here>-tool/fact-094 [no type] Fact 94\n[page 3 of 3; this is the last page]\n")
	if strings.Contains(pages[0], "Other notes") || strings.Contains(pages[2], "Likely worth sharing") {
		t.Errorf("a heading without notes under it")
	}
	if _, err := w.call("exchange_diff", map[string]any{"kind": "memory", "page": 4}); err == nil || !strings.Contains(err.Error(), "there is no page 4: the list of memory notes has 3 pages") {
		t.Errorf("page 4 of 3: %v", err)
	}

	// The filters travel with the page: the hidden note is the last line of
	// the last page.
	pages, ids = w.pagesOf(map[string]any{"show": "all"})
	if len(pages) != 3 || len(ids) != 226 || !strings.Contains(pages[0], "next: exchange_diff kind=memory show=all page=2.") ||
		!strings.Contains(pages[2], "Hidden: notes of one project (1)\n"+folder("windows", "C--Users-wu-dev")+"- memory:C--Users-wu-dev/build [project] The build needs 8 GB\n[page 3 of 3;") {
		t.Errorf("show=all: %d pages, %d notes; last page:\n%s", len(pages), len(ids), pages[len(pages)-1])
	}
	pages, ids = w.pagesOf(map[string]any{"host": "windows"})
	if len(pages) != 2 || len(ids) != 130 || !strings.Contains(pages[0], "next: exchange_diff kind=memory host=windows page=2.") {
		t.Errorf("host=windows: %d pages, %d notes", len(pages), len(ids))
	}

	// One call records them all; the hidden note is not recorded.
	out := w.out("exchange_decide", map[string]any{"kind": "memory", "merged": []any{"memory:C--Users-wu/pref-000", "memory:" + w.here + "-tool/fact-094"}, "rest": "declined"})
	wantText(t, out, "Recorded 225 memory notes: 2 merged, 223 declined. All new memory files of fedora and windows are reviewed; they no longer show as news.\n")
	if got := w.decisions(); len(got) != 0 {
		t.Errorf("still listed after the review: %d notes", len(got))
	}
}

// Long lines: a page ends before it would be cut, whatever the number of
// notes on it.
func TestMemoryPagesLongLines(t *testing.T) {
	w := newMemoryWorld(t)
	long := strings.Repeat("a-long-name-", 12)
	for i := 0; i < 150; i++ {
		w.note("windows", w.win, fmt.Sprintf("%s%03d", long, i), "feedback", strings.Repeat("words and more words ", 8), fmt.Sprintf("Note %d.", i))
	}
	pages, ids := w.pagesOf(nil)
	if len(ids) != 150 || len(pages) < 3 {
		t.Fatalf("%d pages with %d notes, want all 150 notes on 3 pages or more", len(pages), len(ids))
	}
	for i, page := range pages {
		n := len(memoryIDLine.FindAllString(page, -1))
		if n == 0 || n >= memoryPageLines || utf8.RuneCountInString(page) > MaxOutput || strings.Contains(page, "output cut") {
			t.Errorf("page %d: %d notes, %d characters", i+1, n, utf8.RuneCountInString(page))
		}
		if !strings.Contains(page, fmt.Sprintf("[page %d of %d;", i+1, len(pages))) {
			t.Errorf("page %d has no page line", i+1)
		}
	}
}

// One call records the whole list: the notes the model saved are named, the
// rest is declined. Hidden notes are not recorded.
func TestMemoryDecide(t *testing.T) {
	w := newMemoryWorld(t)
	w.sixNotes()

	// What cannot be meant is refused in plain words, and records nothing.
	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"rest": "declined"}, "rest is only for memory notes: give kind=memory with it"},
		{map[string]any{"merged": []any{"memory:C--Users-wu/locker"}, "rest": "declined"}, "rest is only for memory notes: give kind=memory with it"},
		{map[string]any{"kind": "memory"}, "nothing to record: give the ids of the memory notes you saved in merged, and rest=declined for every other note on the list"},
		{map[string]any{"kind": "memory", "merged": []any{"memory:C--Users-wu/locker", "setting:theme"}, "rest": "declined"}, "kind=memory records memory notes only, and setting:theme is not one"},
		{map[string]any{"kind": "memory", "rest": "declined", "dismiss_info": true}, "dismiss_info belongs to the review of settings, skills and the like, not to memory notes"},
		{map[string]any{"kind": "memory", "rest": "merged"}, `unknown rest "merged"; use one of: declined, later`},
		{map[string]any{"kind": "skill", "rest": "declined"}, `unknown kind "skill"; use one of: memory`},
		{map[string]any{"kind": "memory", "item": "memory:C--Users-wu/locker", "decision": "merged", "rest": "declined"}, "not both"},
	} {
		if _, err := w.call("exchange_decide", tc.args); err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "\n") {
			t.Errorf("exchange_decide(%v): error = %v, want it to contain %q", tc.args, err, tc.want)
		}
	}
	if got := w.decisions(); len(got) != 0 {
		t.Fatalf("a refused call recorded %v", got)
	}

	// Not sorted yet: the rest is left for later. It stays on the list, and
	// is no longer counted as to sort.
	out := w.out("exchange_decide", map[string]any{"kind": "memory", "merged": []any{"memory:C--Users-wu/pref_short"}, "rest": "later"})
	wantText(t, out, "Recorded 4 memory notes: 1 merged, 3 left for later.\n")
	out = w.out("exchange_diff", map[string]any{"kind": "memory"})
	wantText(t, out, "No memory notes of other hosts to sort (+3 left for later; 1 more hidden: notes of one project; show=all lists them). "+
		"The ones left for later are listed here: when you have sorted them, record them with exchange_decide kind=memory, as before.\n"+memoryEach+
		"Other notes (2)\n"+
		folder("fedora", "<here>-tool")+
		"- memory:<here>-tool/habit [no type] Runs the tests before a commit (left for later on 2026-12-19)\n"+
		folder("windows", "C--Users-wu")+
		"- memory:C--Users-wu/locker [project] The locker has two shelves, one for each of the two groups, and a third drawer that every… (left for later on 2026-12-19)\n"+
		"Already in the shared bank under the same name, text differs: read the bank's note first; saving replaces it, so save again only what adds something, merged into the bank's text (1)\n"+
		folder("windows", "C--Users-wu")+
		"- memory:C--Users-wu/Tone_Rule [user] How to talk (left for later on 2026-12-19)\n")
	wantContains(t, w.out("exchange_diff", map[string]any{"kind": "memory", "include_decided": true}),
		"- memory:<here>/pref-short [feedback] The user wants short answers (also on windows; decided merged 2026-12-19)\n")

	// The model saved one more and declines the rest, from the command line.
	parsed, err := ParseCLI("exchange_decide", []string{"--kind", "memory", "--merged", "memory:C--Users-wu/locker,memory:C--Users-wu/gone", "--rest", "declined"})
	if err != nil {
		t.Fatal(err)
	}
	out, err = w.call("exchange_decide", parsed.Args)
	if err != nil {
		t.Fatal(err)
	}
	wantText(t, out, "Recorded 3 memory notes: 1 merged, 2 declined. All new memory files of fedora and windows are reviewed; they no longer show as news.\n"+
		"Not found (1): memory:C--Users-wu/gone — not an item here; list the items with exchange_diff.\n")
	wantText(t, w.out("exchange_diff", map[string]any{"kind": "memory"}), "No memory notes of other hosts to sort.\n")
	wantText(t, w.out("exchange_decide", map[string]any{"kind": "memory", "rest": "declined"}), "No memory notes were left to record.\n")

	// A new note that is saved to the bank word for word is no difference
	// any more: there is nothing to record for it.
	w.note("windows", w.win, "new-one", "feedback", "Likes tables", "Likes tables.")
	newer(t, filepath.Join(w.share, "hosts", "windows", "claude", "projects", w.win, "memory", "new-one.md"))
	wantContains(t, w.out("exchange_diff", map[string]any{"kind": "memory"}), "1 memory note of other hosts to sort. ", "- memory:C--Users-wu/new-one [feedback] Likes tables\n")
	w.bank("new-one", "Likes tables.")
	wantText(t, w.out("exchange_decide", map[string]any{"kind": "memory", "merged": []any{"memory:C--Users-wu/new-one"}, "rest": "declined"}),
		"No memory notes were left to record.\nAlready in the shared bank with the same text, nothing to record (1): memory:C--Users-wu/new-one.\n")

	parsed, err = ParseCLI("exchange_diff", []string{"--kind", "memory", "--page", "1", "--show", "all"})
	if err != nil || parsed.Args["page"] != 1 {
		t.Fatalf("cx diff --kind memory --page 1: %v, %v", parsed.Args, err)
	}
	if _, err := w.call("exchange_diff", parsed.Args); err != nil {
		t.Error(err)
	}
}

// The tool descriptions name the arguments for memory notes.
func TestMemorySchema(t *testing.T) {
	for _, d := range Tools() {
		switch d.Name {
		case "exchange_decide":
			if p := d.InputSchema.Properties["kind"]; p == nil || strings.Join(p.Enum, ",") != "memory" {
				t.Errorf("kind = %+v", p)
			}
			if p := d.InputSchema.Properties["rest"]; p == nil || strings.Join(p.Enum, ",") != "declined,later" {
				t.Errorf("rest = %+v", p)
			}
			if !strings.Contains(d.Description, "kind=memory") || !strings.Contains(d.Description, "rest=declined") {
				t.Errorf("exchange_decide description = %q", d.Description)
			}
		case "exchange_diff":
			if p := d.InputSchema.Properties["page"]; p == nil || p.Type != "integer" || *p.Minimum != 1 || *p.Maximum != 1000 {
				t.Errorf("page = %+v", p)
			}
		}
	}
}

// The type is read from the note's own file: a long one is cut.
func TestMemoryListOddType(t *testing.T) {
	w := newMemoryWorld(t)
	w.note("windows", w.win, "odd", "a very long type that goes on", "An odd note", "Odd.")
	wantContains(t, w.out("exchange_diff", map[string]any{"kind": "memory"}), "- memory:C--Users-wu/odd [a very long type th…] An odd note\n")
}
