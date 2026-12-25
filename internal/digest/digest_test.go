package digest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Cir0cuit/claude-exchange/internal/bank"
	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/items"
)

type fixture struct {
	t      *testing.T
	env    *core.Env
	share  string
	claude string
	state  string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	share := filepath.Join(root, "share")
	claude := filepath.Join(root, "home", ".claude")
	state := filepath.Join(root, "state")
	writeFile(t, filepath.Join(share, core.MarkerFile), "1")
	writeFile(t, filepath.Join(claude, "CLAUDE.md"), "# Local\n\nlocal rule\n")
	t.Setenv("CLAUDE_EXCHANGE_HOME", filepath.Join(root, "home"))
	t.Setenv("CLAUDE_EXCHANGE_CONFIG_DIR", filepath.Join(root, "config"))
	t.Setenv("CLAUDE_EXCHANGE_STATE_DIR", state)
	t.Setenv("CLAUDE_EXCHANGE_SHARE", share)
	t.Setenv("CLAUDE_EXCHANGE_HOST", "fedora")
	t.Setenv("CLAUDE_EXCHANGE_CLAUDE_DIR", claude)
	t.Setenv("CLAUDE_EXCHANGE_CLAUDE_JSON", filepath.Join(root, "home", ".claude.json"))
	t.Setenv("CLAUDE_EXCHANGE_SCRATCH", filepath.Join(root, "scratch"))
	t.Setenv("CLAUDE_EXCHANGE_NOW", "2026-12-19T10:00:00Z")
	env, err := core.Load()
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{t: t, env: env, share: share, claude: claude, state: state}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// as returns a copy of the environment acting as another host.
func (f *fixture) as(host string) *core.Env {
	e := *f.env
	e.Host = host
	return &e
}

func (f *fixture) host(name string, synced time.Time) {
	f.t.Helper()
	h := core.HostInfo{Host: name, OS: "linux", LastSync: synced}
	if err := core.WriteHostInfo(filepath.Join(f.share, "hosts", name, "host.json"), h); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) mirror(host, rel, content string) {
	writeFile(f.t, filepath.Join(f.share, "hosts", host, "claude", filepath.FromSlash(rel)), content)
}

func (f *fixture) tool(name, origin string) {
	m := map[string]any{"name": name, "description": "does " + name, "origin_host": origin, "updated": "2026-12-19"}
	data, _ := json.Marshal(m)
	writeFile(f.t, filepath.Join(f.share, "tools", name, "tool.json"), string(data))
}

func (f *fixture) remember(host, name, desc string) {
	f.t.Helper()
	if _, err := bank.Remember(f.as(host), bank.Memory{Name: name, Description: desc, Body: "body of " + name}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) handoff(from, to, title string) bank.Handoff {
	f.t.Helper()
	h, err := bank.HandoffCreate(f.as(from), bank.Handoff{Title: title, To: to, Body: "do it"})
	if err != nil {
		f.t.Fatal(err)
	}
	return h
}

func (f *fixture) seen() seenFile {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.state, "seen.json"))
	if err != nil {
		f.t.Fatalf("seen.json: %v", err)
	}
	var s seenFile
	if err := json.Unmarshal(data, &s); err != nil {
		f.t.Fatal(err)
	}
	return s
}

// startDigest is SessionStart without its time budget, so slow test
// machines cannot drop the news line.
func startDigest(env *core.Env, source string) string {
	return startDigestIn(env, source, "")
}

// startDigestIn is startDigest for a session in the folder cwd.
func startDigestIn(env *core.Env, source, cwd string) string {
	return sessionStart(env, source, cwd, time.Minute)
}

func lines(s string) []string { return strings.Split(s, "\n") }

func newsOf(out string) string {
	for _, l := range lines(out) {
		if strings.HasPrefix(l, "New from other hosts") {
			return l
		}
	}
	return ""
}

func reminderOf(out string) string {
	for _, l := range lines(out) {
		if strings.HasPrefix(l, "Waiting for this host") {
			return l
		}
	}
	return ""
}

func TestShareUnavailable(t *testing.T) {
	f := newFixture(t)
	if err := os.Remove(filepath.Join(f.share, core.MarkerFile)); err != nil {
		t.Fatal(err)
	}
	env, err := core.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{"startup", "resume", "clear", "compact", "fork"} {
		got := SessionStart(env, src, "")
		if src != "startup" {
			if got != "" {
				t.Errorf("%s: want nothing, got %q", src, got)
			}
			continue
		}
		if strings.Contains(got, "\n") {
			t.Errorf("startup: want one line, got %q", got)
		}
		if !strings.HasPrefix(got, "[claude-exchange] Exchange not available (") ||
			!strings.HasSuffix(got, "); the claude-exchange tools will not work in this session.") {
			t.Errorf("startup: unexpected line %q", got)
		}
	}
	if core.Exists(filepath.Join(f.state, "seen.json")) {
		t.Error("seen.json written although the share is unavailable")
	}
}

func TestShapePerSource(t *testing.T) {
	synced := time.Date(2026, 12, 18, 19, 48, 0, 0, time.UTC)
	for _, src := range []string{"startup", "resume", "clear", "compact", "fork"} {
		t.Run(src, func(t *testing.T) {
			f := newFixture(t)
			f.host("windows", synced)
			f.host("debian", time.Time{})
			f.remember("fedora", "alpha", "first memory")
			f.remember("windows", "beta", "second memory")
			f.mirror("windows", "CLAUDE.md", "# Shared rule\n\nwindows only\n")

			out := startDigest(f.env, src)
			ls := lines(out)
			wantHeader := fmt.Sprintf("[claude-exchange] Exchange %s — this host: fedora. Other hosts: debian (never synced), windows (synced %s).",
				f.share, core.FormatTime(synced))
			if ls[0] != wantHeader {
				t.Errorf("header\n got %q\nwant %q", ls[0], wantHeader)
			}
			wantMem := "Shared notes (each is " + filepath.Join(f.share, "memory", "<name>.md") +
				" — read a file when it is relevant; save facts that hold on every host with the claude-exchange tool remember):"
			if ls[1] != wantMem {
				t.Errorf("memory header\n got %q\nwant %q", ls[1], wantMem)
			}
			if ls[2] != "- alpha: first memory" || ls[3] != "- beta: second memory" {
				t.Errorf("memory index: %q", ls[2:4])
			}
			news := newsOf(out)
			if src == "startup" {
				want := "New from other hosts since this host last looked: 1 to review (1 CLAUDE.md rule; from windows); 1 new shared memory (beta). " +
					"Mention this to the user once, in one line; /claude-exchange handles it in one grouped prompt and applies nothing without the user's approval."
				if news != want {
					t.Errorf("news\n got %q\nwant %q", news, want)
				}
				if len(ls) != 5 {
					t.Errorf("want 5 lines, got %d:\n%s", len(ls), out)
				}
				return
			}
			if news != "" || len(ls) != 4 {
				t.Errorf("%s must print only header and memory index, got:\n%s", src, out)
			}
			if core.Exists(filepath.Join(f.state, "seen.json")) {
				t.Errorf("%s wrote seen.json", src)
			}
		})
	}
}

func TestNoHostsNoMemories(t *testing.T) {
	f := newFixture(t)
	out := startDigest(f.env, "startup")
	ls := lines(out)
	if len(ls) != 3 || !strings.HasSuffix(ls[0], "Other hosts: none yet.") || ls[2] != "(no shared memories yet)" {
		t.Errorf("unexpected output:\n%s", out)
	}
	if core.Exists(filepath.Join(f.state, "seen.json")) {
		t.Error("seen.json written although there was nothing to announce")
	}
}

// The second line names the server of this host and what is wrong with it.
func TestServerLine(t *testing.T) {
	f := newFixture(t)
	target, err := core.ParseTarget("nas:/share/claude-exchange")
	if err != nil {
		t.Fatal(err)
	}
	f.env.Remote = core.Remote{Target: target}
	writeFile(t, filepath.Join(f.state, "remote-status.json"),
		`{"target": "nas:/share/claude-exchange", "last_error": "server nas not reachable", "waiting": 2}`)
	for _, source := range []string{"startup", "resume"} {
		if got := lines(startDigest(f.env, source))[1]; got != "Server nas:/share/claude-exchange: not synced yet. Problem at the last try: server nas not reachable; 2 changes wait here." {
			t.Errorf("%s: %q", source, got)
		}
	}
}

// The index is built from the files, whatever MEMORY.md says.
func TestMemoryIndexWithoutIndexFile(t *testing.T) {
	f := newFixture(t)
	f.remember("fedora", "alpha", "first memory")
	if err := os.Remove(filepath.Join(f.share, "memory", "MEMORY.md")); err != nil {
		t.Fatal(err)
	}
	if out := startDigest(f.env, "resume"); !strings.Contains(out, "\n- alpha: first memory") {
		t.Errorf("memory not listed without MEMORY.md:\n%s", out)
	}
}

// writeMemory writes one memory file directly, which is much faster than
// bank.Remember.
func writeMemory(t *testing.T, share, name, desc, typ, origin string) {
	t.Helper()
	writeFile(t, filepath.Join(share, "memory", name+".md"), fmt.Sprintf(
		"---\nname: %s\ndescription: %s\nmetadata:\n  type: %s\n  origin_host: %s\n  created: 2026-12-01\n  updated: 2026-12-01\n---\nbody of %s\n",
		name, desc, typ, origin, name))
}

// writeMemories writes n memories, mem-000 and on, with descriptions of
// about descLen characters.
func writeMemories(t *testing.T, share string, n int, origin string, descLen int) {
	t.Helper()
	for i := range n {
		writeMemory(t, share, fmt.Sprintf("mem-%03d", i), fmt.Sprintf("memory %d", i)+strings.Repeat(" word", descLen/5), "reference", origin)
	}
}

// indexOf returns the lines of the memory index: what follows the memory
// header, without the news line.
func indexOf(out string) []string {
	var idx []string
	for _, l := range lines(out)[2:] {
		if l != newsOf(out) && l != reminderOf(out) {
			idx = append(idx, l)
		}
	}
	return idx
}

func TestMemoryIndexRulesFirst(t *testing.T) {
	f := newFixture(t)
	writeMemory(t, f.share, "alpha", "a fact", "reference", "fedora")
	writeMemory(t, f.share, "beta", "a user fact", "user", "fedora")
	writeMemory(t, f.share, "yankee", "a rule", "feedback", "fedora")
	writeMemory(t, f.share, "zulu", "another rule", "feedback", "fedora")
	writeMemory(t, f.share, "bare", "", "project", "fedora")
	want := []string{"- yankee: a rule", "- zulu: another rule", "- alpha: a fact", "- bare", "- beta: a user fact"}
	if got := indexOf(startDigest(f.env, "resume")); !slices.Equal(got, want) {
		t.Errorf("index\n got %q\nwant %q", got, want)
	}
}

func TestMemoryIndexLeavesOutLocalNotes(t *testing.T) {
	f := newFixture(t)
	for _, n := range []string{"lab-access", "vault", "wiki_setup"} {
		writeMemory(t, f.share, n, "about "+n, "reference", "fedora")
	}
	local := func(cwd, file string) {
		writeFile(t, filepath.Join(f.claude, "projects", core.Slug(cwd), "memory", file), "x\n")
	}
	local("/home/u", "lab_access.md")
	local("/home/u", "wiki-setup.md")
	local("/home/u", "vault-old.md")
	for _, n := range []string{"lab-access.md", "vault.md", "wiki_setup.md"} {
		local("/home/u/full", n)
	}
	all := []string{"- lab-access: about lab-access", "- vault: about vault", "- wiki_setup: about wiki_setup"}
	for _, c := range []struct {
		cwd  string
		want []string
	}{
		{"", all},
		{"/home/u/no-memory", all},
		{"/home/u", []string{"- vault: about vault"}},
		{"/home/u/full", []string{"(this project's own memory has all of them)"}},
	} {
		if got := indexOf(startDigestIn(f.env, "resume", c.cwd)); !slices.Equal(got, c.want) {
			t.Errorf("cwd %q\n got %q\nwant %q", c.cwd, got, c.want)
		}
	}
}

// Too much text: every memory stays, the descriptions get shorter.
func TestMemoryIndexShortensToBudget(t *testing.T) {
	for _, src := range []string{"startup", "resume"} {
		t.Run(src, func(t *testing.T) {
			f := newFixture(t)
			f.host("windows", time.Time{})
			writeMemories(t, f.share, 100, "windows", 200)
			writeMemory(t, f.share, "short", "stays whole", "reference", "windows")
			out := startDigest(f.env, src)
			n := utf8.RuneCountInString(out)
			if n > MaxChars || n < MaxChars-600 {
				t.Errorf("output has %d characters, want just under %d", n, MaxChars)
			}
			idx := indexOf(out)
			if len(idx) != 101 {
				t.Fatalf("%d index lines, want 101", len(idx))
			}
			for i, l := range idx[:100] {
				if !strings.HasPrefix(l, fmt.Sprintf("- mem-%03d: memory %d word", i, i)) || !strings.HasSuffix(l, " word…") {
					t.Fatalf("line %d not cut after a whole word: %q", i, l)
				}
				if d := utf8.RuneCountInString(l) - utf8.RuneCountInString(idx[0]); d < -5 || d > 5 {
					t.Errorf("line %d is not of the common length: %q, first %q", i, l, idx[0])
				}
			}
			if idx[100] != "- short: stays whole" {
				t.Errorf("a short description was changed: %q", idx[100])
			}
			if src == "startup" && newsOf(out) == "" {
				t.Error("startup lost its news line to the memory index")
			}
		})
	}
}

// Not even the names fit: the list ends with the number left out.
func TestMemoryIndexNamesDoNotFit(t *testing.T) {
	f := newFixture(t)
	writeMemories(t, f.share, 1000, "fedora", 20)
	out := startDigest(f.env, "resume")
	if n := utf8.RuneCountInString(out); n > MaxChars || n < MaxChars-50 {
		t.Errorf("output has %d characters, want just under %d", n, MaxChars)
	}
	idx := indexOf(out)
	shown := len(idx) - 1
	if want := fmt.Sprintf("(%d more in MEMORY.md)", 1000-shown); idx[shown] != want {
		t.Errorf("last line %q, want %q", idx[shown], want)
	}
	for i, l := range idx[:shown] {
		if l != fmt.Sprintf("- mem-%03d", i) {
			t.Fatalf("line %d is %q, want only the name", i, l)
		}
	}
}

func TestShorten(t *testing.T) {
	for _, c := range []struct {
		in   string
		n    int
		want string
	}{
		{"one two three", 13, "one two three"},
		{"one two three", 12, "one two…"},
		{"one two three", 8, "one two…"},
		{"one two three", 7, "one…"},
		{"one two three", 3, "on…"},
		{"one two three", 1, ""},
		{"one two three", 0, ""},
		{"żółć — ąę", 8, "żółć…"},
		{"", 0, ""},
	} {
		if got := shorten(c.in, c.n); got != c.want {
			t.Errorf("shorten(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
	}
	// memoryIndex searches the limit, so a larger one must never give less.
	for _, s := range []string{"abcdefghij klm", "a - b (c, d) — e; f", "- x", strings.Repeat("x", 30)} {
		prev := 0
		for n := range 40 {
			got := utf8.RuneCountInString(shorten(s, n))
			if got < prev || got > n {
				t.Errorf("shorten(%q, %d) has %d characters, %d before", s, n, got, prev)
			}
			prev = got
		}
	}
}

func TestHardCap(t *testing.T) {
	f := newFixture(t)
	// Many hosts make a long header and news line; long descriptions are cut.
	for i := range 60 {
		h := fmt.Sprintf("host-with-a-rather-long-name-%02d", i)
		f.host(h, time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC))
		f.mirror(h, "CLAUDE.md", fmt.Sprintf("# Rule %d\n\ntext %d\n", i, i))
	}
	writeMemories(t, f.share, 5, "fedora", 5000)
	out := startDigest(f.env, "startup")
	if n := utf8.RuneCountInString(out); n > MaxChars {
		t.Fatalf("output has %d characters, more than %d", n, MaxChars)
	}
	for _, l := range lines(out) {
		if d, ok := strings.CutPrefix(l, "- mem-000: "); ok && utf8.RuneCountInString(d) > maxDescription {
			t.Errorf("description not cut: %d characters", utf8.RuneCountInString(d))
		}
	}
}

func TestNewsOnceThenOnFingerprintChange(t *testing.T) {
	f := newFixture(t)
	f.host("windows", time.Time{})
	f.mirror("windows", "CLAUDE.md", "# Shared rule\n\nwindows only\n")
	f.tool("title-card", "windows")
	f.tool("own-tool", "fedora")

	first := startDigest(f.env, "startup")
	if n := newsOf(first); !strings.Contains(n, "1 to review (1 CLAUDE.md rule; from windows); 1 new shared tool (title-card).") {
		t.Fatalf("first startup news: %q", n)
	}
	s := f.seen()
	if s.Announced == "" || s.ToolsSeen["title-card"] == "" || s.ToolsSeen["own-tool"] == "" {
		t.Errorf("seen.json not updated: %+v", s)
	}

	for _, src := range []string{"startup", "resume", "startup"} {
		if out := startDigest(f.env, src); newsOf(out) != "" || reminderOf(out) != "" {
			t.Errorf("%s repeated the news:\n%s", src, out)
		}
	}

	// A new tool from another host changes the fingerprint.
	f.tool("zeta", "debian")
	out := startDigest(f.env, "startup")
	if n := newsOf(out); !strings.Contains(n, "1 new shared tool (zeta)") || strings.Contains(n, "title-card") {
		t.Errorf("news after a new tool: %q", n)
	}
	if out := startDigest(f.env, "startup"); newsOf(out) != "" {
		t.Errorf("news repeated:\n%s", out)
	}

	// An updated tool is news too.
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(f.share, "tools", "title-card", "tool.json"), later, later); err != nil {
		t.Fatal(err)
	}
	if n := newsOf(startDigest(f.env, "startup")); !strings.Contains(n, "1 updated shared tool (title-card)") {
		t.Errorf("news after an update: %q", n)
	}

	// Once everything is gone, the old announcement is forgotten.
	if err := os.Remove(filepath.Join(f.share, "hosts", "windows", "claude", "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	startDigest(f.env, "startup")
	if s := f.seen(); s.Announced != "" {
		t.Errorf("announced = %q, want empty", s.Announced)
	}
}

func TestHandoffAndInboxRepeatedEveryStartup(t *testing.T) {
	f := newFixture(t)
	f.host("windows", time.Time{})
	f.handoff("windows", "fedora", "Port the widget")
	f.handoff("fedora", "all", "Own broadcast")            // not a task for its sender
	f.handoff("windows", "debian", "Something for debian") // not for this host
	writeFile(t, filepath.Join(f.share, "inbox", "fedora", "notes.txt"), "hello")
	writeFile(t, filepath.Join(f.share, "inbox", "fedora", ".log"), "")

	first := startDigest(f.env, "startup")
	want := `New from other hosts since this host last looked: 1 open handoff for this host ("Port the widget"); 1 entry in the inbox. `
	if n := newsOf(first); !strings.HasPrefix(n, want) {
		t.Fatalf("news\n got %q\nwant prefix %q", n, want)
	}
	if reminderOf(first) != "" {
		t.Error("reminder printed next to the news line")
	}
	wantReminder := `Waiting for this host: 1 open handoff for this host ("Port the widget"); 1 entry in the inbox. ` +
		"Mention this to the user; handle it with the claude-exchange tools handoff and inbox."
	for i := range 2 {
		out := startDigest(f.env, "startup")
		if newsOf(out) != "" || reminderOf(out) != wantReminder {
			t.Errorf("startup %d:\n%s", i+2, out)
		}
	}
	if out := startDigest(f.env, "resume"); reminderOf(out) != "" {
		t.Errorf("resume printed the reminder:\n%s", out)
	}

	// A second inbox entry is news again, with plural wording.
	writeFile(t, filepath.Join(f.share, "inbox", "fedora", "more.txt"), "x")
	if n := newsOf(startDigest(f.env, "startup")); !strings.Contains(n, "2 entries in the inbox") {
		t.Errorf("news after a second inbox entry: %q", n)
	}
}

func TestMemoryFilesOnOtherHosts(t *testing.T) {
	f := newFixture(t)
	f.host("debian", time.Time{})
	f.mirror("debian", "projects/-root/memory/one.md", "---\nname: one\n---\nfirst note\n")
	f.mirror("debian", "projects/-root/memory/two.md", "---\nname: two\n---\nsecond note\n")
	// The same text under another name is the same note.
	f.mirror("debian", "projects/-other/memory/two-again.md", "---\nname: two-again\n---\nsecond note\n")
	f.mirror("debian", "projects/-root/memory/MEMORY.md", "- index\n")
	f.mirror("debian", "projects/-root/abc.jsonl", "{}\n")

	if n := newsOf(startDigest(f.env, "startup")); !strings.Contains(n, "last looked: 2 memory notes to sort. Mention") {
		t.Fatalf("news: %q", n)
	}
	if err := MarkMemorySeen(f.env, "debian", time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if s := f.seen(); s.Memory["debian"] == "" || s.Announced == "" {
		t.Errorf("MarkMemorySeen lost data: %+v", s)
	}
	// The set shrank, so the fingerprint changed, but nothing is left.
	if out := startDigest(f.env, "startup"); newsOf(out) != "" {
		t.Errorf("reviewed memories announced again:\n%s", out)
	}
	if err := MarkMemorySeen(f.env, "../x", time.Now()); err == nil {
		t.Error("MarkMemorySeen accepted a bad host name")
	}
}

func TestDamagedSeenFile(t *testing.T) {
	f := newFixture(t)
	f.host("windows", time.Time{})
	f.tool("title-card", "windows")
	writeFile(t, filepath.Join(f.state, "seen.json"), "{not json")
	if n := newsOf(startDigest(f.env, "startup")); n == "" {
		t.Error("damaged seen.json suppressed the news")
	}
	if s := f.seen(); s.ToolsSeen["title-card"] == "" {
		t.Error("damaged seen.json was not replaced")
	}
}

func TestWording(t *testing.T) {
	n := &news{
		pending: items.Summary{
			Ask:   map[string]int{"claude_md": 3, "skill": 1, "mcp": 1, "setting": 2, "hook_script": 1},
			Total: 8, Info: 7, Hidden: 38,
			Hosts: []string{"debian", "windows"},
		},
		memNotes:        3,
		newTools:        []string{"a", "b", "c", "d"},
		updatedMemories: []string{"m"},
	}
	// One part for the items to review, by kind and not by host, and one
	// for the memory notes. Information and hidden items are never news.
	got := strings.Join(n.reviewParts(), "; ")
	want := "8 to review (3 CLAUDE.md rules, 2 settings, 1 skill, 1 MCP server, 1 hook script; from debian, windows); 3 memory notes to sort"
	if got != want {
		t.Errorf("review parts\n got %q\nwant %q", got, want)
	}
	one := &news{pending: items.Summary{Ask: map[string]int{"setting": 1}, Total: 1, Hosts: []string{"windows"}}, memNotes: 1}
	if got := strings.Join(one.reviewParts(), "; "); got != "1 to review (1 setting; from windows); 1 memory note to sort" {
		t.Errorf("review parts for one of each: %q", got)
	}
	quiet := &news{pending: items.Summary{Info: 7, Hidden: 38}}
	if got := quiet.reviewParts(); len(got) != 0 || quiet.newsLine() != "" {
		t.Errorf("information and hidden items made news: %q", got)
	}
	got = strings.Join(n.sharedParts(), "; ")
	want = "4 new shared tools (a, b, c, …); 1 updated shared memory (m)"
	if got != want {
		t.Errorf("shared parts\n got %q\nwant %q", got, want)
	}
	line := n.newsLine()
	if !strings.HasPrefix(line, "New from other hosts since this host last looked: 8 to review (") ||
		!strings.HasSuffix(line, "(m). Mention this to the user once, in one line; /claude-exchange handles it in one grouped prompt and applies nothing without the user's approval.") {
		t.Errorf("news line: %q", line)
	}
	tests := []struct {
		n    int
		want string
	}{{0, "0 entries"}, {1, "1 entry"}, {2, "2 entries"}}
	for _, tc := range tests {
		if got := count(tc.n, "entry", "entries"); got != tc.want {
			t.Errorf("count(%d) = %q, want %q", tc.n, got, tc.want)
		}
	}
}

// Keys announced by earlier versions of claude-exchange name the host; the same item is the same news
// after the upgrade.
func TestCurrentKey(t *testing.T) {
	for old, want := range map[string]string{
		"pending claude_md:mount-rules@windows abc123":    "ask claude_md:mount-rules abc123",
		"pending plugin:nectar@synced@debian-root abc123": "ask plugin:nectar@synced abc123",
		"pending odd":                          "pending odd",
		"pending no-host abc":                  "pending no-host abc",
		"ask claude_md:mount-rules abc123":     "ask claude_md:mount-rules abc123",
		"memfile memory:-p/one@windows abc123": "memfile memory:-p/one@windows abc123",
		"handoff 20261219-x":                   "handoff 20261219-x",
	} {
		if got := currentKey(old); got != want {
			t.Errorf("currentKey(%q) = %q, want %q", old, got, want)
		}
	}
}

// After the upgrade from an earlier version, with nothing changed on any host, nothing
// is announced again.
func TestUpgradeAnnouncesNothingAgain(t *testing.T) {
	f := newFixture(t)
	f.host("windows", time.Time{})
	f.host("debian", time.Time{})
	f.mirror("windows", "CLAUDE.md", "# Shared rule\n\nfrom another host\n")
	f.mirror("debian", "CLAUDE.md", "# Shared rule\n\nfrom another host\n")
	f.mirror("windows", "agents/reviewer.md", "review things\n")
	f.mirror("windows", "projects/-p/memory/one.md", "---\nname: one\n---\nfirst note\n")

	// What an earlier version stored after it announced this: one key per host.
	sum, err := items.Pending(f.env)
	if err != nil || sum.Total != 2 {
		t.Fatalf("to review: %+v, %v", sum, err)
	}
	_, memKeys, err := items.PendingMemories(f.env)
	if err != nil || len(memKeys) != 1 {
		t.Fatalf("memory notes: %v, %v", memKeys, err)
	}
	old := seenFile{Announced: "fingerprint-of-old", AnnouncedKeys: []string{"memfile " + memKeys[0]}}
	for _, k := range sum.Keys {
		id, hash, _ := strings.Cut(k, " ")
		old.AnnouncedKeys = append(old.AnnouncedKeys, "pending "+id+"@windows "+hash)
		if strings.HasPrefix(id, "claude_md:") {
			old.AnnouncedKeys = append(old.AnnouncedKeys, "pending "+id+"@debian "+hash)
		}
	}
	if err := saveSeen(f.env, old); err != nil {
		t.Fatal(err)
	}

	if out := startDigest(f.env, "startup"); newsOf(out) != "" {
		t.Fatalf("the upgrade announced old news again:\n%s", out)
	}
	s := f.seen()
	asks := 0
	for _, k := range s.AnnouncedKeys {
		if strings.HasPrefix(k, "pending ") {
			t.Errorf("an old key was kept: %q", k)
		}
		if strings.HasPrefix(k, "ask ") {
			asks++
		}
	}
	if asks != 2 || s.Announced == "fingerprint-of-old" {
		t.Errorf("seen.json not brought up to date: %+v", s)
	}
	if out := startDigest(f.env, "startup"); newsOf(out) != "" {
		t.Errorf("news after the keys were rewritten:\n%s", out)
	}
	// Something really new is still announced.
	f.mirror("windows", "agents/writer.md", "write things\n")
	if n := newsOf(startDigest(f.env, "startup")); !strings.Contains(n, "3 to review (1 CLAUDE.md rule, 2 agents; from debian, windows)") {
		t.Errorf("new agent after the upgrade: %q", n)
	}
}

// TestRuntime measures a startup digest against 3 other hosts and 200
// shared memories.
func TestRuntime(t *testing.T) {
	f := newFixture(t)
	for _, h := range []string{"windows", "debian", "debian-root"} {
		f.host(h, time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC))
		f.mirror(h, "CLAUDE.md", "# Rule from "+h+"\n\ntext\n")
		f.mirror(h, "settings.json", `{"model": "opus", "env": {"A": "1"}}`)
		for i := range 5 {
			f.mirror(h, fmt.Sprintf("projects/-p%d/memory/m%d.md", i, i), "---\nname: m\n---\nx\n")
			f.mirror(h, fmt.Sprintf("projects/-p%d/session-%d.jsonl", i, i), strings.Repeat("{}\n", 1000))
		}
	}
	writeMemories(t, f.share, 200, "windows", 60)
	for i := range 10 {
		f.tool(fmt.Sprintf("tool-%d", i), "debian")
	}
	f.handoff("windows", "fedora", "Port the widget")
	writeFile(t, filepath.Join(f.share, "inbox", "fedora", "notes.txt"), "hello")

	SessionStart(f.env, "startup", "") // warm the page cache; writes seen.json
	const runs = 20
	start := time.Now()
	for range runs {
		SessionStart(f.env, "startup", "")
	}
	per := time.Since(start) / runs
	t.Logf("startup digest, 3 hosts + 200 memories: %v per run", per)
	limit := 100 * time.Millisecond
	if runtime.GOOS == "windows" {
		limit = time.Second // a virus scanner looks at every file
	}
	if per > limit {
		t.Errorf("digest took %v per run; it must stay in the millisecond range", per)
	}
}

// Deciding, deferring or closing something only shrinks the news: the
// announcement does not come back for what was already announced.
func TestShrinkingNewsIsNotAnnouncedAgain(t *testing.T) {
	f := newFixture(t)
	f.host("windows", time.Time{})
	f.mirror("windows", "CLAUDE.md", "# Rule one\n\nfirst\n\n# Rule two\n\nsecond\n")
	f.mirror("windows", "agents/reviewer.md", "review things\n")
	if n := newsOf(startDigest(f.env, "startup")); !strings.Contains(n, "2 CLAUDE.md rules") {
		t.Fatalf("first news: %q", n)
	}
	if err := items.Decide(f.env, "agent:reviewer.md", "windows", items.DecisionDeclined, ""); err != nil {
		t.Fatal(err)
	}
	if out := startDigest(f.env, "startup"); newsOf(out) != "" {
		t.Errorf("a decision brought the news back:\n%s", out)
	}
	// Something really new is announced.
	f.mirror("windows", "agents/writer.md", "write things\n")
	if n := newsOf(startDigest(f.env, "startup")); !strings.Contains(n, "1 agent") {
		t.Errorf("new agent not announced: %q", n)
	}
}

// A memory file identical to a shared memory, or already decided, is not
// counted as news.
func TestMemoryCountFollowsTheReviewList(t *testing.T) {
	f := newFixture(t)
	f.host("windows", time.Time{})
	f.mirror("windows", "projects/-p/memory/ntfs-perms.md", "---\nname: ntfs-perms\ndescription: perms\n---\nUse umask.\n")
	if _, err := bank.Remember(f.env, bank.Memory{Name: "ntfs-perms", Description: "perms", Body: "Use umask.\n"}); err != nil {
		t.Fatal(err)
	}
	f.tool("zt", "debian")
	n := newsOf(startDigest(f.env, "startup"))
	if !strings.Contains(n, "1 new shared tool (zt)") || strings.Contains(n, "memory note") {
		t.Errorf("a memory identical to the bank was counted: %q", n)
	}
}

// When gathering the news takes longer than the budget, the digest skips
// the news line and leaves seen.json alone, so it comes at a later start.
func TestNewsBudget(t *testing.T) {
	f := newFixture(t)
	f.host("windows", time.Time{})
	f.tool("title-card", "windows")
	out := sessionStart(f.env, "startup", "", 0)
	if newsOf(out) != "" || !strings.Contains(out, "Shared notes") {
		t.Errorf("over budget:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(f.state, "seen.json")); err == nil {
		t.Error("seen.json written although nothing was announced")
	}
	// The hook is told, so it can warm the cache with a sync at once.
	if _, err := os.Stat(filepath.Join(f.state, core.NewsLateMarker)); err != nil {
		t.Errorf("no marker for the hook after a start that ran out of time: %v", err)
	}
	if n := newsOf(startDigest(f.env, "startup")); !strings.Contains(n, "title-card") {
		t.Errorf("news lost after a timeout: %q", n)
	}
}

// A setting that another host removed is news once.
func TestRemovedOnAnotherHostIsNews(t *testing.T) {
	f := newFixture(t)
	f.host("windows", time.Date(2026, 12, 18, 19, 48, 0, 0, time.UTC))
	writeFile(t, filepath.Join(f.env.ClaudeDir, "settings.json"), `{"theme": "dark"}`)
	f.mirror("windows", "settings.json", `{"theme": "dark"}`)
	if news := newsOf(startDigest(f.env, "startup")); news != "" {
		t.Fatalf("news while both are the same: %q", news)
	}
	f.mirror("windows", "settings.json", `{"statusLine": {}}`)
	if news := newsOf(startDigest(f.env, "startup")); !strings.Contains(news, "1 to review (1 setting; from windows)") {
		t.Errorf("news = %q", news)
	}
	if news := newsOf(startDigest(f.env, "startup")); news != "" {
		t.Errorf("repeated: %q", news)
	}
}
