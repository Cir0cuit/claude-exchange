package items

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// countWrites counts how often the decisions file is written until the test
// ends.
func countWrites(t *testing.T) *int {
	t.Helper()
	n := new(int)
	old := writeDecisions
	writeDecisions = func(path string, data []byte, perm fs.FileMode) error {
		*n++
		return old(path, data, perm)
	}
	t.Cleanup(func() { writeDecisions = old })
	return n
}

func (w *world) decideMany(choices []Choice, opt DecideOptions) DecideResult {
	w.t.Helper()
	res, err := DecideMany(w.env, choices, opt)
	if err != nil {
		w.t.Fatalf("DecideMany: %v", err)
	}
	return res
}

func recordedIDs(res DecideResult) []string {
	var out []string
	for _, r := range res.Items {
		out = append(out, r.ID+"="+r.Decision)
	}
	return out
}

// reviewWorld builds a world with one of everything a decision can cover:
// an item on two hosts, an item with two versions, a skill with its hooks
// and status line, a plugin with its settings and marketplace, a list that
// gains an entry, and an item that is only information.
func (w *world) reviewWorld() {
	gauge := func(arg string) string { return `python "C:\Users\wu\.claude\skills\gauge\scripts\hook.py" ` + arg }
	w.settings("", obj{
		"deniedServers": arr{obj{"serverName": "a"}},
		"statusLine":    obj{"type": "command", "command": "sh ~/.claude/statusline.sh"},
	})
	w.settings("fedora", obj{"a": 1, "shared": true})
	w.settings("windows", obj{
		"b": 2, "shared": true,
		"deniedServers":          arr{obj{"serverName": "a"}, obj{"serverName": "z"}},
		"enabledPlugins":         obj{"tool@market": true},
		"extraKnownMarketplaces": obj{"market": obj{"source": obj{"source": "github", "repo": "x/market"}}},
		"statusLine":             obj{"type": "command", "command": "python C:/Users/wu/.claude/skills/gauge/scripts/status.py"},
		"hooks": obj{
			"PreToolUse":  arr{hook("*", gauge("pre"), 10)},
			"PostToolUse": arr{hook("Agent", gauge("post"), 10)},
		},
	})
	w.skill("windows", "gauge", "Install with `python scripts/install.py`. State is kept in %LOCALAPPDATA%\\gauge on Windows and in ~/.cache/gauge on Linux.",
		map[string]string{"scripts/install.py": "print('install')\n", "scripts/hook.py": "print('hook')\n", "scripts/status.py": "print('status')\n"})
	w.skill("windows", "dither", strings.Join(winLines[:5], "\n"), map[string]string{"agents/dither-helper.md": "helper\n"})
	w.mirror("windows", "agents/dither-helper.md", "helper\n")
	w.mcp("fedora", obj{"flatbed": obj{"command": w.home + "/Flatbed/.venv/bin/python", "args": arr{"-m", "flatbed"}}}, nil)
	w.mcp("windows", obj{"flatbed": obj{"command": `C:\Users\wu\Flatbed\.venv\Scripts\python.exe`, "args": arr{"-m", "flatbed"}}}, nil)
}

// One call records a whole review: every host that has an item, its other
// versions, its parts and the settings of a plugin, in one write.
func TestDecideManyOneWrite(t *testing.T) {
	w := newWorld(t)
	w.reviewWorld()
	writes := countWrites(t)

	top := w.top()
	for id, want := range map[string]string{
		"setting:shared": "ask new", "setting:a": "ask new", "setting:b": "ask new", "mcp:flatbed": "ask new", "skill:gauge": "ask new",
		"plugin:tool@market": "ask new", "setting:deniedServers": "ask adds_entries", "skill:dither": "info other_os_only",
	} {
		if disp(top[id]) != want {
			t.Fatalf("%s: %s, want %s (listed: %v)", id, disp(top[id]), want, ids(w.diff(Filter{})))
		}
	}
	if len(top) != 8 {
		t.Fatalf("listed: %v", ids(w.diff(Filter{})))
	}

	// The MCP server was brought here, adapted to this host, before it is
	// recorded as merged.
	w.mcp("", obj{"flatbed": obj{"command": "/opt/flatbed/bin/python", "args": arr{"-m", "flatbed"}}}, nil)
	res := w.decideMany([]Choice{
		{ID: "setting:shared", Decision: DecisionMerged, Note: "review"},
		{ID: "mcp:flatbed", Decision: DecisionMerged, Note: "review"},
		{ID: "skill:gauge", Decision: DecisionMerged, Note: "review"},
		{ID: "setting:enabledPlugins.tool@market", Decision: DecisionDeclined, Note: "review"}, // the plugin, named by its setting
		{ID: "plugin:tool@market", Decision: DecisionMerged},                                   // named again: the first choice stands
		{ID: "setting:deniedServers", Decision: DecisionDeclined, Note: "review"},
		{ID: "setting:a", Decision: DecisionLater},
		{ID: "setting:typo", Decision: DecisionMerged},
	}, DecideOptions{DismissInfo: true})

	if *writes != 1 {
		t.Errorf("the decisions file was written %d times, want once", *writes)
	}
	want := []string{"setting:shared=merged", "mcp:flatbed=merged", "skill:gauge=merged", "plugin:tool@market=declined", "setting:deniedServers=declined", "setting:a=later"}
	if got := recordedIDs(res); !reflect.DeepEqual(got, want) {
		t.Errorf("recorded %v, want %v", got, want)
	}
	if res.Records != 14 || !reflect.DeepEqual(res.InfoNoted, []string{"skill:dither"}) || len(res.AlreadySame) != 0 ||
		len(res.NotFound) != 1 || res.NotFound[0].ID != "setting:typo" || !reflect.DeepEqual(res.Open, []string{"setting:b"}) {
		t.Errorf("result = %+v", res)
	}
	byItem := map[string]Recorded{}
	for _, r := range res.Items {
		byItem[r.ID] = r
	}
	for id, exp := range map[string]struct {
		records int
		sources string
	}{
		"setting:shared": {2, "fedora,windows"}, "mcp:flatbed": {1, "fedora"}, "skill:gauge": {4, "windows"},
		"plugin:tool@market": {4, "windows"}, "setting:deniedServers": {1, "windows"}, "setting:a": {1, "fedora"},
	} {
		if r := byItem[id]; r.Records != exp.records || strings.Join(r.Sources, ",") != exp.sources {
			t.Errorf("%s: %d records from %v, want %d from %s", id, r.Records, r.Sources, exp.records, exp.sources)
		}
	}

	got := mustLoadDecisions(t, w.env)
	var keys, hooks []string
	for k := range got {
		if strings.HasPrefix(k, "setting:hooks.") {
			hooks = append(hooks, k)
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	wantKeys := []string{
		"marketplace:market@windows", "mcp:flatbed@fedora", "plugin:tool@market@windows",
		"setting:a@fedora", "setting:deniedServers@windows", "setting:enabledPlugins.tool@market@windows",
		"setting:extraKnownMarketplaces.market@windows", "setting:shared@fedora", "setting:shared@windows",
		"setting:statusLine@windows", "skill:dither@windows", "skill:gauge@windows",
	}
	if !reflect.DeepEqual(keys, wantKeys) || len(hooks) != 2 {
		t.Errorf("decision keys = %v and %d hooks\nwant %v and 2 hooks", keys, len(hooks), wantKeys)
	}
	for k, d := range got {
		if d.At != "2026-12-19T10:00:00Z" || d.Hash == "" {
			t.Errorf("%s = %+v", k, d)
		}
	}
	for key, exp := range map[string]struct{ decision, note string }{
		"setting:shared@fedora":                         {DecisionMerged, "review"},
		"mcp:flatbed@fedora":                            {DecisionMerged, "review"},
		"skill:gauge@windows":                           {DecisionMerged, "review"},
		"setting:statusLine@windows":                    {DecisionMerged, "review; part of skill:gauge"},
		hooks[0]:                                        {DecisionMerged, "review; part of skill:gauge"},
		"plugin:tool@market@windows":                    {DecisionDeclined, "review"},
		"setting:enabledPlugins.tool@market@windows":    {DecisionDeclined, "review; part of plugin:tool@market"},
		"marketplace:market@windows":                    {DecisionDeclined, "review; part of plugin:tool@market"},
		"setting:extraKnownMarketplaces.market@windows": {DecisionDeclined, "review; part of plugin:tool@market"},
		"setting:a@fedora":                              {DecisionLater, ""},
		"skill:dither@windows":                          {DecisionLater, NoteInfoOnly},
	} {
		if d := got[key]; d.Decision != exp.decision || d.Note != exp.note {
			t.Errorf("%s = %s %q, want %s %q", key, d.Decision, d.Note, exp.decision, exp.note)
		}
	}
	if got["mcp:flatbed@fedora"].Hash == got["mcp:flatbed@windows"].Hash {
		t.Error("the two versions were recorded with one hash")
	}
	// The declined entry of the list is kept, so it is not offered again.
	if d := got["setting:deniedServers@windows"]; len(d.Elems) != 1 {
		t.Errorf("declined list = %+v", d)
	}
	// What was only noted as seen has no record for its parts.
	if _, ok := got["agent:dither-helper.md@windows"]; ok {
		t.Error("a part of an information item was recorded")
	}

	// The other version of the MCP server was not shown: nothing is
	// recorded for it. It is here now, so it is out of sight by rule.
	if _, ok := got["mcp:flatbed@windows"]; ok {
		t.Error("the version of mcp:flatbed that was not shown was recorded")
	}
	// Left: what was not named, what was left for later, and that version.
	top = w.top()
	if len(top) != 3 || disp(top["setting:b"]) != "ask new" || !contains(top["setting:a"].Flags, FlagLater) || disp(top["mcp:flatbed"]) != "hidden exists_here" {
		t.Errorf("listed after the review: %v", ids(w.diff(Filter{})))
	}
	if sum := w.summary(); sum.Total != 1 || sum.Later != 1 || sum.Info != 0 {
		t.Errorf("summary = %+v", sum)
	}

	// Earlier versions read the file: same keys and fields.
	data, err := os.ReadFile(decisionsPath(w.env))
	if err != nil {
		t.Fatal(err)
	}
	old := map[string]earlierDecision{}
	if err := json.Unmarshal(data, &old); err != nil || len(old) != len(got) {
		t.Fatalf("an earlier version cannot read the file: %v (%d of %d decisions)", err, len(old), len(got))
	}
	for k, d := range got {
		if o := old[k]; o.Decision != d.Decision || o.Hash != d.Hash || o.At != d.At || o.Note != d.Note {
			t.Errorf("an earlier version reads %s as %+v, want %+v", k, o, d)
		}
	}
}

func TestDecideManyAlreadySameAndNotFound(t *testing.T) {
	w := newWorld(t)
	w.local("CLAUDE.md", "# Local rule\nKeep it local.\n")
	w.mirror("windows", "CLAUDE.md", "# Local rule\nKeep it local.\n\n# Code Comments\nFull sentences.\n\n# Research\nNewest first.\n")
	w.settings("windows", obj{"theme": "dark", "worktree": obj{"baseRef": "fresh"}})
	writes := countWrites(t)

	// Nothing valid: the call fails and writes nothing.
	for _, tc := range []struct {
		choices []Choice
		opt     DecideOptions
		want    string
	}{
		{nil, DecideOptions{}, "nothing to record"},
		{[]Choice{{ID: "setting:typo", Decision: DecisionMerged}}, DecideOptions{}, "setting:typo is not (or no longer) a difference from any other host"},
		{[]Choice{{ID: "setting:theme", Host: "fedora", Decision: DecisionMerged}}, DecideOptions{}, "setting:theme is not (or no longer) a difference from fedora"},
		{[]Choice{{ID: "nonsense", Decision: DecisionMerged}}, DecideOptions{}, `"nonsense" is not an item id`},
		{[]Choice{{ID: "setting:typo", Decision: DecisionMerged}, {ID: "nonsense", Decision: DecisionLater}}, DecideOptions{}, "none of the 2 ids is an item here (nonsense, setting:typo)"},
		{[]Choice{{ID: "setting:theme", Decision: "maybe"}}, DecideOptions{}, `decision "maybe" is not valid`},
		{[]Choice{{ID: "setting:theme", Host: "Bad Host", Decision: DecisionMerged}}, DecideOptions{}, "is not a host name"},
		{[]Choice{{ID: "setting:theme", Host: "nohost", Decision: DecisionMerged}}, DecideOptions{}, "no mirror of host"},
		{[]Choice{{ID: "setting:theme", Decision: DecisionMerged}}, DecideOptions{MemoryRest: DecisionMerged}, "declined or later"},
	} {
		if _, err := DecideMany(w.env, tc.choices, tc.opt); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("DecideMany(%+v): error = %v, want %q", tc.choices, err, tc.want)
		}
	}
	if _, err := os.Stat(decisionsPath(w.env)); !os.IsNotExist(err) || *writes != 0 {
		t.Fatalf("a failed call wrote the decisions file (%d writes)", *writes)
	}

	// The user took the section and the setting as they are. They are no
	// difference any more: nothing to record, and the call does not fail.
	w.local("CLAUDE.md", "# Local rule\nKeep it local.\n\n# Code Comments\nFull sentences.\n")
	w.settings("", obj{"theme": "dark"})
	res := w.decideMany([]Choice{
		{ID: "claude_md:code-comments", Decision: DecisionMerged},
		{ID: "setting:theme", Decision: DecisionMerged},
		{ID: "setting:worktree", Decision: DecisionDeclined},
		{ID: "setting:typo", Decision: DecisionDeclined},
	}, DecideOptions{})
	if !reflect.DeepEqual(res.AlreadySame, []string{"claude_md:code-comments", "setting:theme"}) ||
		len(res.NotFound) != 1 || res.NotFound[0].ID != "setting:typo" ||
		!reflect.DeepEqual(recordedIDs(res), []string{"setting:worktree=declined"}) || res.Records != 1 ||
		!reflect.DeepEqual(res.Open, []string{"claude_md:research"}) {
		t.Errorf("result = %+v", res)
	}
	if keys := w.decisionKeys(); !reflect.DeepEqual(keys, []string{"setting:worktree@windows"}) {
		t.Errorf("decision keys = %v", keys)
	}
	// Only ids that are the same already: a valid call that writes nothing.
	before := *writes
	res = w.decideMany([]Choice{{ID: "setting:theme", Decision: DecisionMerged}}, DecideOptions{})
	if len(res.AlreadySame) != 1 || res.Records != 0 || *writes != before {
		t.Errorf("result = %+v, %d new writes", res, *writes-before)
	}
	// A section whose text is here under another heading is the same too.
	w.local("CLAUDE.md", "# Local rule\nKeep it local.\n\n# Code Comments\nFull sentences.\n\n# Sources\nNewest first.\n")
	res = w.decideMany([]Choice{{ID: "claude_md:research", Decision: DecisionMerged}}, DecideOptions{})
	if !reflect.DeepEqual(res.AlreadySame, []string{"claude_md:research"}) {
		t.Errorf("result = %+v", res)
	}
	// The single form does not fail either.
	if err := Decide(w.env, "setting:theme", "windows", DecisionMerged, ""); err != nil {
		t.Errorf("Decide on an item that is the same: %v", err)
	}
}

// A choice can name one host: then only that host's copy is recorded, with
// the parts that came with it.
func TestDecideManyOneHost(t *testing.T) {
	w := newWorld(t)
	w.reviewWorld()
	res := w.decideMany([]Choice{
		{ID: "mcp:flatbed", Host: "windows", Decision: DecisionDeclined},
		{ID: "skill:gauge", Host: "windows", Decision: DecisionLater},
		{ID: "setting:shared", Host: "fedora", Decision: DecisionMerged},
	}, DecideOptions{})
	if got := recordedIDs(res); !reflect.DeepEqual(got, []string{"mcp:flatbed=declined", "skill:gauge=later", "setting:shared=merged"}) || res.Records != 6 {
		t.Errorf("recorded %v, %d records", got, res.Records)
	}
	got := mustLoadDecisions(t, w.env)
	if _, ok := got["mcp:flatbed@fedora"]; ok || got["mcp:flatbed@windows"].Decision != DecisionDeclined {
		t.Errorf("the other host's version was recorded too: %v", w.decisionKeys())
	}
	if _, ok := got["setting:shared@windows"]; ok || got["setting:statusLine@windows"].Decision != DecisionLater {
		t.Errorf("decision keys = %v", w.decisionKeys())
	}
	// fedora's version of the server is still to review; the setting is
	// decided for windows too, because it is the same there.
	top := w.top()
	if it := top["mcp:flatbed"]; disp(it) != "ask new" || it.Source != "fedora" || len(it.Variants) != 0 {
		t.Errorf("mcp:flatbed after declining the windows version = %+v", it)
	}
	if _, ok := top["setting:shared"]; ok {
		t.Error("setting:shared is still listed for windows")
	}
}

// Information items are noted as seen with one argument. They come back
// when they change, as information again.
func TestDecideManyDismissInfo(t *testing.T) {
	w := newWorld(t)
	w.reviewWorld()
	w.skill("windows", "suspect-x", "A banned skill.", nil)
	w.skill("windows", "later-one", strings.Join(winLines[:5], "\n"), nil)
	if err := Decide(w.env, "skill:later-one", "", DecisionLater, "the user wants to look at it"); err != nil {
		t.Fatal(err)
	}

	res := w.decideMany([]Choice{{ID: "skill:dither", Decision: DecisionMerged, Note: "asked for by name"}}, DecideOptions{DismissInfo: true})
	// The named one keeps the user's decision; the one left for later is not
	// overruled.
	if !reflect.DeepEqual(res.InfoNoted, []string{"skill:suspect-x"}) || !reflect.DeepEqual(recordedIDs(res), []string{"skill:dither=merged"}) {
		t.Errorf("result = %+v", res)
	}
	got := mustLoadDecisions(t, w.env)
	// Noted as seen is a mark, never a "declined" the user did not say.
	if d := got["skill:suspect-x@windows"]; d.Decision != DecisionLater || d.Note != NoteInfoOnly || d.Seen != ReasonBanned || d.SeenHash != d.Hash || d.SeenAt == "" {
		t.Errorf("banned skill = %+v", d)
	}
	if d := got["skill:later-one@windows"]; d.Decision != DecisionLater {
		t.Errorf("the item left for later = %+v", d)
	}
	if d := got["agent:dither-helper.md@windows"]; d.Decision != DecisionMerged || d.Note != "asked for by name; part of skill:dither" {
		t.Errorf("part of the named item = %+v", d)
	}
	w.notListed("skill:suspect-x", "skill:dither")
	if sum := w.summary(); sum.Info != 1 {
		t.Errorf("summary = %+v; only the item left for later is information", sum)
	}
	// Nothing new to note: a valid call that changes nothing.
	if res := w.decideMany(nil, DecideOptions{DismissInfo: true}); len(res.InfoNoted) != 0 || res.Records != 0 {
		t.Errorf("second call = %+v", res)
	}
	// It changes on the source: mentioned again, as information.
	w.skill("windows", "suspect-x", "A banned skill, changed.", nil)
	if it := w.want("skill:suspect-x", "info banned"); it.SeenBefore == "" || it.Decision != nil {
		t.Errorf("changed information item = %+v", it)
	}
}

// Noting information as seen never hides a choice. When the reason an item
// was only information goes away, the item is asked like any new one; the
// decisions file holds no "declined" the user did not say.
func TestSeenInformationComesBackAsAChoice(t *testing.T) {
	noDeclined := func(t *testing.T, w *world) {
		t.Helper()
		for key, d := range mustLoadDecisions(t, w.env) {
			if d.Decision == DecisionDeclined {
				t.Errorf("%s is recorded as declined; the user never said no: %+v", key, d)
			}
		}
	}
	dismiss := func(t *testing.T, w *world, want ...string) {
		t.Helper()
		res := w.decideMany(nil, DecideOptions{DismissInfo: true})
		if !reflect.DeepEqual(res.InfoNoted, want) {
			t.Fatalf("noted as seen: %v, want %v", res.InfoNoted, want)
		}
		noDeclined(t, w)
		w.notListed(want...)
	}
	asked := func(t *testing.T, w *world, id string) {
		t.Helper()
		it := w.want(id, "ask new")
		if it.Decided || contains(it.Flags, FlagLater) || it.Decision != nil {
			t.Errorf("%s is not a fresh question: %+v", id, it)
		}
		if sum := w.summary(); sum.Total != 1 || sum.Later != 0 || sum.Info != 0 {
			t.Errorf("summary = %+v, want one item to review", sum)
		}
	}
	t.Run("the folder it needs appears", func(t *testing.T) {
		w := newWorld(t)
		w.skill("windows", "tender", `Run the scripts in C:\Users\wu\lab\tools\ first.`, nil)
		w.want("skill:tender", "info needs_missing_folder")
		dismiss(t, w, "skill:tender")
		if err := os.MkdirAll(filepath.Join(w.home, "lab"), 0o755); err != nil {
			t.Fatal(err)
		}
		asked(t, w, "skill:tender")
	})
	t.Run("the plugin that provided it is removed", func(t *testing.T) {
		w := newWorld(t)
		w.skill("fedora", "pdf", "Reads PDF files.", nil)
		w.local("plugins/synced/market/tool/skills/pdf/SKILL.md", "x\n")
		w.want("skill:pdf", "info provided_by_plugin")
		dismiss(t, w, "skill:pdf")
		if err := os.RemoveAll(filepath.Join(w.env.ClaudeDir, "plugins")); err != nil {
			t.Fatal(err)
		}
		asked(t, w, "skill:pdf")
	})
	t.Run("the same content appears on a host with this OS", func(t *testing.T) {
		w := newWorld(t)
		body := strings.Join(winLines[:4], "\n")
		w.skill("windows", "fixer", body, nil)
		w.want("skill:fixer", "info other_os_only")
		dismiss(t, w, "skill:fixer")
		w.skill("fedora", "fixer", body, nil)
		if it := w.want("skill:fixer", "ask new"); !reflect.DeepEqual(it.Sources, []string{"fedora"}) {
			t.Errorf("sources = %v", it.Sources)
		}
	})
	t.Run("a mark written as declined by an earlier build", func(t *testing.T) {
		w := newWorld(t)
		w.skill("windows", "tender", `Run the scripts in C:\Users\wu\lab\tools\ first.`, nil)
		it := w.want("skill:tender", "info needs_missing_folder")
		if err := saveDecisions(w.env, map[string]Decision{"skill:tender@windows": {Decision: DecisionDeclined, Hash: it.Hash, At: "2026-12-19T10:00:00Z", Note: NoteInfoOnly}}); err != nil {
			t.Fatal(err)
		}
		w.notListed("skill:tender")
		if err := os.MkdirAll(filepath.Join(w.home, "lab"), 0o755); err != nil {
			t.Fatal(err)
		}
		asked(t, w, "skill:tender")
	})
}

// A no of the user survives the note that its information line was seen:
// declined, changed, noted as seen, changed again is still one line of
// information and never a new question.
func TestDeclineSurvivesNotedAsSeen(t *testing.T) {
	w := newWorld(t)
	w.skill("fedora", "portable", "Do the thing.", nil)
	w.settings("fedora", obj{"cleanupPeriodDays": 90})
	w.mcp("fedora", obj{"plain": obj{"command": "npx", "args": arr{"-y", "plain-pkg"}}}, nil)
	ids := []string{"mcp:plain", "setting:cleanupPeriodDays", "skill:portable"}
	for _, id := range ids {
		w.want(id, "ask new")
		w.decide(id, DecisionDeclined)
	}
	edit := func(n int) {
		w.skill("fedora", "portable", fmt.Sprintf("Do the thing. Edit %d.", n), nil)
		w.settings("fedora", obj{"cleanupPeriodDays": 90 + n})
		w.mcp("fedora", obj{"plain": obj{"command": "npx", "args": arr{"-y", "plain-pkg", fmt.Sprint(n)}}}, nil)
	}
	for round := 1; round <= 3; round++ {
		edit(round)
		for _, id := range ids {
			if it := w.want(id, "info declined_changed"); it.Decision == nil || it.Decision.Decision != DecisionDeclined {
				t.Errorf("round %d: %s lost the user's decline: %+v", round, id, it.Decision)
			}
		}
		if sum := w.summary(); sum.Total != 0 || sum.Info != 3 {
			t.Fatalf("round %d: summary = %+v, want nothing to review and 3 information items", round, sum)
		}
		res := w.decideMany(nil, DecideOptions{DismissInfo: true})
		if len(res.InfoNoted) != 3 {
			t.Fatalf("round %d: noted %v", round, res.InfoNoted)
		}
		w.notListed(ids...)
		for _, id := range ids {
			d := mustLoadDecisions(t, w.env)[id+"@fedora"]
			if d.Decision != DecisionDeclined || d.Note != "" || d.Seen != ReasonDeclinedChanged || d.SeenHash == d.Hash {
				t.Errorf("round %d: record of %s = %+v; want the user's decline kept, with the mark next to it", round, id, d)
			}
		}
	}
}

// Memory notes: the ones the model saved are named, the rest is recorded
// with one argument, and the hosts that are done are reported.
func TestDecideManyMemory(t *testing.T) {
	w := newWorld(t)
	winHome := core.Slug(`C:\Users\wu`)
	homeHere := core.Slug(w.home)
	w.note("windows", winHome, "pref", "feedback", "Prefers short answers.")
	w.note("fedora", homeHere, "pref-copy", "feedback", "Prefers short answers.")
	w.note("windows", winHome, "locker", "project", "The locker has two shelves.")
	w.note("windows", winHome+"-dev", "build", "project", "The build needs 8 GB.") // hidden: one project
	w.note("fedora", homeHere, "habit", "feedback", "Wants tests first.")
	w.note("fedora-root", homeHere, "root-note", "user", "Uses root only for packages.")
	w.settings("windows", obj{"theme": "dark"})
	writes := countWrites(t)

	// Naming some notes without the rest leaves the others open: nobody is
	// done yet.
	res := w.decideMany([]Choice{{ID: "memory:" + winHome + "/pref", Decision: DecisionMerged}}, DecideOptions{})
	if len(res.MemoryDone) != 0 || res.Records != 2 || len(res.Items) != 1 || res.Items[0].Kind != KindMemory || strings.Join(res.Items[0].Sources, ",") != "fedora,windows" {
		t.Errorf("result = %+v", res)
	}
	// Later is not a final decision.
	res = w.decideMany([]Choice{{ID: "memory:" + homeHere + "/root-note", Decision: DecisionLater}}, DecideOptions{})
	if len(res.MemoryDone) != 0 {
		t.Errorf("a host is done after a note was left for later: %+v", res)
	}

	// One call for the rest, together with a config item.
	*writes = 0
	res = w.decideMany([]Choice{
		{ID: "memory:" + winHome + "/locker", Decision: DecisionMerged},
		{ID: "setting:theme", Decision: DecisionDeclined},
		{ID: "memory:" + winHome + "/gone", Decision: DecisionMerged},
	}, DecideOptions{MemoryRest: DecisionDeclined})
	want := []string{"memory:" + winHome + "/locker=merged", "setting:theme=declined", "memory:" + homeHere + "/habit=declined", "memory:" + homeHere + "/root-note=declined"}
	got := recordedIDs(res)
	sort.Strings(got[2:])
	if !reflect.DeepEqual(got, want) || *writes != 1 || res.Records != 4 {
		t.Errorf("recorded %v (%d records, %d writes)\nwant %v", got, res.Records, *writes, want)
	}
	if !reflect.DeepEqual(res.MemoryDone, []string{"fedora", "fedora-root", "windows"}) || len(res.NotFound) != 1 {
		t.Errorf("done = %v, not found %+v", res.MemoryDone, res.NotFound)
	}
	// The hidden note is not recorded, and does not keep the review open.
	for _, k := range w.decisionKeys() {
		if strings.Contains(k, "/build@") {
			t.Errorf("a hidden note was recorded: %s", k)
		}
	}
	if n, _, err := PendingMemories(w.env); err != nil || n != 0 {
		t.Errorf("%d memory notes still to sort, %v", n, err)
	}
	// Nothing is left: the rest is empty, the call is still valid.
	if res := w.decideMany(nil, DecideOptions{MemoryRest: DecisionDeclined}); res.Records != 0 || len(res.MemoryDone) != 0 {
		t.Errorf("empty rest = %+v", res)
	}

	// The rest as "later": recorded, but nobody is done.
	w.note("windows", winHome, "new-one", "feedback", "Likes tables.")
	res = w.decideMany(nil, DecideOptions{MemoryRest: DecisionLater})
	if !reflect.DeepEqual(recordedIDs(res), []string{"memory:" + winHome + "/new-one=later"}) || len(res.MemoryDone) != 0 {
		t.Errorf("rest as later = %+v", res)
	}
	// A note saved to the bank under its name with the same text is the
	// same already.
	writeFile(t, filepath.Join(w.share, "memory", "new-one.md"), "---\nname: new-one\ndescription: About new-one\n---\nLikes tables.\n")
	res = w.decideMany([]Choice{{ID: "memory:" + winHome + "/new-one", Decision: DecisionMerged}}, DecideOptions{})
	if !reflect.DeepEqual(res.AlreadySame, []string{"memory:" + winHome + "/new-one"}) || res.Records != 0 {
		t.Errorf("a note that is in the bank = %+v", res)
	}
}

// TestDecideManyChild is the second process of TestDecideManyTwoProcesses;
// alone it does nothing.
func TestDecideManyChild(t *testing.T) {
	list := os.Getenv("CLAUDE_EXCHANGE_TEST_DECIDE_CHILD")
	if list == "" {
		t.Skip("helper process of TestDecideManyTwoProcesses")
	}
	env, err := core.Load()
	if err != nil {
		t.Fatal(err)
	}
	env.Host, env.OS = "debian", "linux"
	for _, id := range strings.Split(list, ",") {
		if _, err := DecideMany(env, []Choice{{ID: id, Decision: DecisionDeclined, Note: "child"}}, DecideOptions{}); err != nil {
			t.Fatal(err)
		}
	}
}

// Two sessions record at the same moment: nothing is lost.
func TestDecideManyTwoProcesses(t *testing.T) {
	w := newWorld(t)
	exe, err := os.Executable()
	if err != nil {
		t.Skip("cannot find the test program:", err)
	}
	const procs, each = 3, 4
	settings := obj{}
	lists := make([][]string, procs+1)
	for p := 0; p <= procs; p++ {
		for i := 0; i < each; i++ {
			key := fmt.Sprintf("k%d%d", p, i)
			settings[key] = key
			lists[p] = append(lists[p], "setting:"+key)
		}
	}
	w.settings("windows", settings)

	var wg sync.WaitGroup
	outs := make([]string, procs)
	for p := 0; p < procs; p++ {
		wg.Add(1)
		go func(p int) {
			defer wg.Done()
			cmd := exec.Command(exe, "-test.run=^TestDecideManyChild$", "-test.count=1")
			cmd.Env = append(os.Environ(), "CLAUDE_EXCHANGE_TEST_DECIDE_CHILD="+strings.Join(lists[p], ","))
			if out, err := cmd.CombinedOutput(); err != nil {
				outs[p] = fmt.Sprintf("%v\n%s", err, out)
			}
		}(p)
	}
	var mine []Choice
	for _, id := range lists[procs] {
		mine = append(mine, Choice{ID: id, Decision: DecisionMerged})
	}
	w.decideMany(mine, DecideOptions{})
	wg.Wait()
	for p, out := range outs {
		if out != "" {
			t.Fatalf("process %d failed: %s", p, out)
		}
	}
	if got := mustLoadDecisions(t, w.env); len(got) != (procs+1)*each {
		t.Errorf("%d decisions survived, want %d", len(got), (procs+1)*each)
	}
	if left := w.top(); len(left) != 0 {
		t.Errorf("still listed: %v", ids(w.diff(Filter{})))
	}
}
