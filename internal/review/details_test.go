package review

import (
	"bytes"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/items"
)

// detailWorld is a world with the items whose cards have more to show: a
// section that differs from the one here, a list setting that gains an
// entry, a long section, and a skill that comes with a hook and a status
// line and ships its own installer.
func detailWorld(t *testing.T) *world {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("this fixture plays a Linux host: its hooks name Linux paths")
	}
	w := emptyWorld(t)
	paths := "\n# Paths\nCopies go to /var/log/app.\n"
	w.local("CLAUDE.md", localRules+paths)
	w.local("settings.json", mustJSON(t, obj{
		"effortLevel":   "medium",
		"blockedThings": []any{"a", "b"},
		"statusLine":    obj{"type": "command", "command": "sh " + w.home + "/.claude/statusline.sh"},
	}))
	w.mirror("CLAUDE.md", localRules+
		"\n# Paths\nCopies go to /var/log/app and to /var/log/other.\n"+
		"\n# Long\n"+strings.Repeat("One more line of a long rule.\n", 400))
	gauge := "python3 " + w.home + "/.claude/skills/gauge/scripts/"
	w.mirror("settings.json", mustJSON(t, obj{
		"effortLevel":   "medium",
		"blockedThings": []any{"b", "c"},
		"statusLine":    obj{"type": "command", "command": gauge + "status.py"},
		"hooks": obj{"PreToolUse": []any{
			obj{"matcher": "*", "hooks": []any{obj{"type": "command", "command": gauge + "hook.py pre"}}},
		}},
	}))
	w.mirror("skills/gauge/SKILL.md", "---\nname: gauge\ndescription: Watches the queue.\n---\nInstall with python3 scripts/install.py.\n")
	for _, f := range []string{"install.py", "hook.py", "status.py"} {
		w.mirror("skills/gauge/scripts/"+f, "print('"+f+"')\n")
	}
	return w
}

const (
	idLong    = "claude_md:long"
	idPaths   = "claude_md:paths"
	idBlocked = "setting:blockedThings"
	idGauge   = "skill:gauge"
)

func TestPageDetails(t *testing.T) {
	w := detailWorld(t)
	if got, want := strings.Join(w.asks(), " "), strings.Join([]string{idLong, idPaths, idBlocked, idGauge}, " "); got != want {
		t.Fatalf("items to review: %s\nwant: %s", got, want)
	}
	page, _ := renderWorld(t, w, nil)
	for _, want := range []string{
		"<h1>Review for debian: 4 items from fedora</h1>",
		// A section that differs: what would change, then the whole text.
		`<b>Section &#34;Paths&#34; differs from the one here</b> <span class="from">from fedora</span>`,
		"Why it is listed: differs from the one here.</p>",
		"<p>What would change here. Lines with - are here now, lines with + come from fedora:</p>\n<pre>",
		"-Copies go to /var/log/app.\n&#43;Copies go to /var/log/app and to /var/log/other.",
		"<p>The full text on fedora:</p>\n<pre># Paths\n\nCopies go to /var/log/app and to /var/log/other.</pre>",
		// A list setting: only what is new.
		"<b>Adds 1 entry to blockedThings; nothing here is removed</b>",
		"<p>Only these entries are new here. Nothing that is here now is removed:</p>\n<pre>[\n  &#34;c&#34;\n]</pre>",
		// A long text is cut, and the page says so.
		"<p>The text above is shortened. Claude reads the whole file before it brings anything here.</p>",
		// A skill with what comes with it.
		"<b>New skill gauge: Watches the queue.</b>",
		`<p class="about">Comes with a hook and a status line (this host has its own status line); ships its own installer (scripts/install.py).</p>`,
		"<p>Comes with it, and is decided together with it:</p>\n<ul><li>hook PreToolUse &#34;*&#34;</li><li>status line (this host has its own)</li></ul>",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	// What comes with the skill has no card of its own.
	if n := strings.Count(page, "<article"); n != 4 {
		t.Errorf("%d cards, want 4", n)
	}
	if strings.Contains(page, `data-id="setting:hooks`) || strings.Contains(page, `data-id="setting:statusLine"`) {
		t.Error("a part of the skill has its own card")
	}
}

// One answer for an item covers what comes with it: a declined skill takes
// its hook and its status line along, in one write.
func TestReviewRecordsParts(t *testing.T) {
	w := detailWorld(t)
	withDisplay(t, true)
	b := newBrowser(t, map[string]string{idGauge: "decline", idBlocked: "later", idPaths: "merge"})
	var out bytes.Buffer
	if code := Run(w.env(), Options{Timeout: testWait, Open: b.open}, &out); code != ExitOK {
		t.Fatalf("exit code %d\n%s", code, out.String())
	}
	<-b.done
	wantText(t, w.plain(out.String()), `Review page: http://127.0.0.1:<port>/r/<secret>/ (open until <time>, or until Send is pressed)
The user answered the review page (4 items): 1 to bring here, 1 declined, 2 left for later.
Approved by the user (1). Apply these now without asking again, then record them in one call: decide merged=[the ids you applied].
- claude_md:paths
Already recorded: 1 declined, 2 left for later. 1 item of those left for later had no answer: no answer means undecided, never declined.
Changed while the page was open, not recorded: none.
Result file: <state>/review/last.json
`)
	got := w.decisions()
	var hook string
	for key := range got {
		if strings.HasPrefix(key, "setting:hooks.PreToolUse.") {
			hook = key
		}
	}
	want := map[string]string{
		idGauge + "@fedora":         "declined (on the review page)",
		hook:                        "declined (on the review page; part of skill:gauge)",
		"setting:statusLine@fedora": "declined (on the review page; part of skill:gauge)",
		idBlocked + "@fedora":       "later (on the review page)",
		idLong + "@fedora":          "later (not answered on the review page)",
	}
	if hook == "" || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("decisions:\n%v\nwant:\n%v", got, want)
	}

	// The next page: the skill is gone, the two undecided items say so.
	page, cards := renderWorld(t, w, nil)
	if len(cards) != 3 {
		t.Errorf("%d cards on the next page, want 3", len(cards))
	}
	if n := strings.Count(page, `<p class="about">Left for later on 2026-12-19.</p>`); n != 2 {
		t.Errorf("%d cards say they were left for later, want 2", n)
	}
}

// An approved skill is printed with what comes with it and with its
// installer, and with the reminder that install rules still apply.
func TestReviewApprovedSkill(t *testing.T) {
	w := detailWorld(t)
	withDisplay(t, true)
	b := newBrowser(t, map[string]string{idGauge: "merge", idBlocked: "merge", idPaths: "decline", idLong: "decline"})
	var out bytes.Buffer
	if code := Run(w.env(), Options{Timeout: testWait, Open: b.open}, &out); code != ExitOK {
		t.Fatalf("exit code %d\n%s", code, out.String())
	}
	<-b.done
	wantText(t, w.plain(out.String()), `Review page: http://127.0.0.1:<port>/r/<secret>/ (open until <time>, or until Send is pressed)
The user answered the review page (4 items): 2 to bring here, 2 declined, 0 left for later.
Approved by the user (2). Apply these now without asking again, then record them in one call: decide merged=[the ids you applied].
- setting:blockedThings
- skill:gauge (comes with a hook and a status line (this host has its own status line); use its installer scripts/install.py)
Installing a skill, plugin, marketplace or MCP server still follows the user's own install rules.
Already recorded: 2 declined, 0 left for later.
Changed while the page was open, not recorded: none.
Result file: <state>/review/last.json
`)
}

// The page shows only what is to decide. What claude-exchange sorted out is one line.
func TestRestLine(t *testing.T) {
	ask := items.Item{Disposition: items.DispAsk}
	info := items.Item{Disposition: items.DispInfo}
	hidden := items.Item{Disposition: items.DispHidden}
	seen := items.Item{Disposition: items.DispInfo, Decided: true}
	for _, tt := range []struct {
		all  []items.Item
		want string
	}{
		{nil, ""},
		{[]items.Item{ask, seen}, ""},
		{[]items.Item{ask, info}, "Not on this page, because there is nothing to decide: 1 that is only for information. Ask Claude if you want to see what is not on this page."},
		{[]items.Item{hidden}, "Not on this page, because there is nothing to decide: 1 that claude-exchange left out because this host has its own version, it only fits another host, or it brings nothing new. Ask Claude if you want to see what is not on this page."},
		{[]items.Item{ask, info, info, hidden, hidden, hidden, seen}, "Not on this page, because there is nothing to decide: 2 that are only for information; and 3 that claude-exchange left out because this host has its own version, they only fit another host, or they bring nothing new. Ask Claude if you want to see what is not on this page."},
	} {
		if got := restLine(tt.all); got != tt.want {
			t.Errorf("restLine = %q, want %q", got, tt.want)
		}
	}
	w := newWorld(t)
	page, _ := renderWorld(t, w, nil)
	if strings.Contains(page, `class="rest"`) {
		t.Error("the page has a line about left-out items although there are none")
	}
}
