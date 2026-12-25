package review

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/items"
)

const (
	idQuiet    = "claude_md:quiet-tests"
	idPages    = "skill:pages"
	textHere   = "# Quiet tests\nNo window.\nUse xvfb.\n"
	textLaptop = "# Quiet tests\nNo window.\nUse <offscreen>.\n"
)

// versionsWorld is a world in which fedora and laptop have different versions of
// a section and of a skill.
func versionsWorld(t *testing.T) *world {
	t.Helper()
	w := emptyWorld(t)
	withDisplay(t, true)
	info, err := core.ReadHostInfo(filepath.Join(w.share, "hosts", "fedora", "host.json"))
	if err != nil {
		t.Fatal(err)
	}
	info.Host = "laptop"
	if err := core.WriteHostInfo(filepath.Join(w.share, "hosts", "laptop", "host.json"), info); err != nil {
		t.Fatal(err)
	}
	w.mirror("CLAUDE.md", localRules+"\n"+textHere)
	w.mirror("skills/pages/SKILL.md", "Counts pages.\n")
	w.mirror("skills/pages/run.py", "print(1)\n")
	w.laptop("CLAUDE.md", localRules+"\n"+textLaptop)
	w.laptop("skills/pages/SKILL.md", "Counts pages.\n")
	w.laptop("skills/pages/run.py", "print(2)\n")
	return w
}

func (w *world) laptop(rel, content string) {
	w.t.Helper()
	write(w.t, filepath.Join(w.share, "hosts", "laptop", "claude", filepath.FromSlash(rel)), content)
}

func (w *world) answer(notes string, answers map[string]string) (page, out string) {
	w.t.Helper()
	b := newBrowser(w.t, answers)
	var buf bytes.Buffer
	if code := Run(w.env(), Options{NotesPath: notes, Timeout: testWait, Open: b.open}, &buf); code != ExitOK {
		w.t.Fatalf("exit code %d\n%s", code, buf.String())
	}
	<-b.done
	if b.status != 200 {
		w.t.Fatalf("status %d", b.status)
	}
	return b.page, buf.String()
}

func TestReviewShowsTheVersions(t *testing.T) {
	w := versionsWorld(t)
	notes := filepath.Join(w.root, "notes.json")
	write(t, notes, mustJSON(t, obj{idQuiet: obj{"suggest": "merge@laptop"}, idPages: obj{"suggest": "merge"}}))
	page, out := w.answer(notes, map[string]string{idQuiet: "merge@laptop", idPages: "merge@fedora"})
	for _, want := range []string{
		"2 items from fedora and laptop</h1>",
		"It is one question: choose the version to bring here",
		"<b>How the version of laptop differs.</b> Lines with - are the text on fedora, lines with + come from laptop.</p>",
		"-Use xvfb.\n&#43;Use &lt;offscreen&gt;.",
		"Files differ: run.py.</p>",
		`value="merge@fedora"><span>Merge from fedora</span>`, `value="merge@laptop"><span>Merge from laptop</span>`,
		`data-suggest="merge@laptop"`, "Claude recommends: Merge from laptop.", "Claude recommends: Merge from fedora.",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	// "Set all: Merge" does not choose between versions.
	if strings.Contains(page, `name="c1" value="merge">`) {
		t.Error("a card with two versions offers a Merge that names none")
	}
	for _, want := range []string{"(2 items): 2 to bring here", "- " + idQuiet + "@laptop (the version of laptop)\n", "- " + idPages + "@fedora\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
	// The session applies both and records the ids as they were printed. It
	// adapts the section.
	w.local("CLAUDE.md", localRules+"\n# Quiet tests\nUse offscreen here.\n")
	w.local("skills/pages/SKILL.md", "Counts pages.\n")
	w.local("skills/pages/run.py", "print(1)\n")
	if _, err := items.DecideMany(w.env(), []items.Choice{{ID: idQuiet + "@laptop", Decision: "merged"}, {ID: idPages + "@fedora", Decision: "merged"}}, items.DecideOptions{}); err != nil {
		t.Fatal(err)
	}
	if left := w.asks(); len(left) != 0 {
		t.Errorf("still asked: %v", left)
	}
}

func TestReviewDeclinesEveryVersion(t *testing.T) {
	w := versionsWorld(t)
	_, out := w.answer("", map[string]string{idQuiet: "decline", idPages: "decline"})
	if left := w.asks(); len(left) != 0 || len(w.decisions()) != 4 {
		t.Errorf("still asked: %v, records %v\n%s", left, w.decisions(), out)
	}
	w.laptop("CLAUDE.md", localRules+"\n# Quiet tests\nA new text.\n")
	if left := w.asks(); len(left) != 1 || left[0] != idQuiet {
		t.Errorf("after a change: %v", left)
	}
}

// A version that was not offered is no answer.
func TestReviewRefusesAnUnknownVersion(t *testing.T) {
	w := versionsWorld(t)
	cards := map[string][]string{idQuiet: {"merge@fedora", "merge@laptop", "decline", "later"}}
	s, err := newServer(cards, func(string) ([]byte, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	l, err := listen(s)
	if err != nil {
		t.Fatal(err)
	}
	defer l.stop()
	for _, a := range []string{"merge", "merge@windows", "decline@laptop"} {
		if got := post(w.t, s.url(), map[string]string{idQuiet: a}); got != 400 {
			t.Errorf("%s: status %d, want 400", a, got)
		}
	}
	if got := post(w.t, s.url(), map[string]string{idQuiet: "merge@laptop"}); got != 200 {
		t.Errorf("status %d", got)
	}
}
