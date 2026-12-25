// Package review is the page of `claude-exchange review`: one local page on which the
// user answers a whole review at once, for the times the list is too long
// for a prompt in the terminal.
//
// The command runs in the foreground. It listens on 127.0.0.1 only, on a
// random port, with a secret in the address; it ends after one answer or at
// its deadline and leaves nothing running. The page records what the user
// declined or left for later. It never applies anything: what the user
// approved is printed for the session, which applies it and records it.
package review

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Cir0cuit/claude-exchange/internal/app"
	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/items"
)

// Exit codes of `claude-exchange review`.
const (
	ExitOK        = 0 // the user answered, or there was nothing to review
	ExitError     = 1
	ExitNoAnswer  = 3 // deadline or interrupt: nothing was recorded
	ExitNoDisplay = 4 // no graphical session to show the page in
)

// The page stays open this long.
const (
	DefaultTimeout = 60 * time.Minute
	MaxTimeout     = 60 * time.Minute
)

// maxNotesFile is the largest notes file that is read.
const maxNotesFile = 4 << 20

// lockName is the lock that keeps a second page from opening next to one
// that still waits for its answer.
const lockName = "review"

// Options are the arguments of `claude-exchange review`.
type Options struct {
	// NotesPath names a JSON file with the session's recommendations:
	// {"<id>": {"note": "…", "suggest": "merge|merge@<host>|adapt|decline|later",
	// "adapted": "…"}}. Ids that are not on the page are ignored.
	NotesPath string
	// Timeout is how long the page waits for an answer: 60 minutes when
	// zero, and never more.
	Timeout time.Duration
	// NoOpen prints the address and does not start a browser.
	NoOpen bool
	// Open starts the browser on the page's address; core.OpenURL when nil.
	Open func(url string) error
	// Stderr receives error messages; stdout when nil.
	Stderr io.Writer
}

// hasDisplay tells whether a browser can be shown; tests replace it.
var hasDisplay = core.HasDisplay

//go:embed page.html
var pageHTML string

// note is what the session wrote about one item in the notes file.
type note struct {
	Note    string `json:"note"`
	Suggest string `json:"suggest"`
	Adapted string `json:"adapted"`
}

// loadNotes reads the notes file; "" gives no notes.
func loadNotes(path string) (map[string]note, error) {
	if path == "" {
		return nil, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read the notes file %s: %w", path, err)
	}
	if info.Size() > maxNotesFile {
		return nil, fmt.Errorf("the notes file %s is larger than %s", path, core.HumanSize(maxNotesFile))
	}
	data, err := core.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read the notes file %s: %w", path, err)
	}
	var notes map[string]note
	if err := json.Unmarshal(data, &notes); err != nil {
		return nil, fmt.Errorf(`the notes file %s is not valid: %v. It must be a JSON object of the form {"<id>": {"note": "…", "suggest": "merge", "adapted": "…"}}`, path, err)
	}
	return notes, nil
}

// suggestion turns what the notes file suggests into an answer of the page,
// "" when it suggests nothing the page offers. A suggestion to bring an item
// here that comes with an adapted text is a suggestion to adapt it. Adapt
// without an adapted text is no suggestion: the page offers Adapt only for a
// text the user can read. "merge@<host>" suggests the version of that host.
func suggestion(n note) string {
	adapted := strings.TrimSpace(n.Adapted) != ""
	word, host, _ := strings.Cut(strings.TrimSpace(n.Suggest), "@")
	switch strings.ToLower(word) {
	case "merge", "merged":
		if adapted {
			return answerAdapt
		}
		return mergeFrom(host)
	case "adapt", "adapted":
		if !adapted {
			return ""
		}
		return answerAdapt
	case "decline", "declined":
		return answerDecline
	case "later":
		return answerLater
	}
	return ""
}

// mergeFrom is the answer that brings the version of host here; "" names none.
func mergeFrom(host string) string {
	if host == "" {
		return answerMerge
	}
	return answerMerge + "@" + host
}

// choice is one answer the page offers. Kind is the answer without a host.
type choice struct{ Kind, Value, Label string }

var choices = []choice{
	{answerMerge, answerMerge, "Merge"}, {answerAdapt, answerAdapt, "Adapt"}, {answerDecline, answerDecline, "Decline"}, {answerLater, answerLater, "Later"},
}

// removedChoices are the answers for an item that other hosts removed.
var removedChoices = []choice{
	{answerMerge, answerMerge, "Remove here"}, {answerDecline, answerDecline, "Keep"}, {answerLater, answerLater, "Later"},
}

// choicesFor returns the answers offered for an item.
func choicesFor(removed bool) []choice {
	if removed {
		return removedChoices
	}
	return choices
}

// cardChoices returns the answers one card offers. When there is more than
// one version to bring here, every Merge names its host, so that "Set all"
// never chooses between them for the user. A version that would be hidden on
// its own is not offered: this host has the item already.
func cardChoices(it items.Item, adapt bool) []choice {
	var merges []choice
	for _, v := range it.Versions() {
		if v.Disposition != items.DispHidden {
			merges = append(merges, choice{answerMerge, mergeFrom(v.Host), "Merge from " + andList(v.Hosts)})
		}
	}
	for _, f := range it.Flags {
		if h, ok := strings.CutPrefix(f, items.FlagRemovedOn); ok {
			merges = append(merges, choice{answerMerge, mergeFrom(h), "Remove here, as on " + h})
		}
	}
	var out []choice
	for _, c := range choicesFor(it.Removed) {
		switch {
		case c.Kind == answerAdapt && !adapt:
		case c.Kind == answerMerge && len(merges) > 0:
			c.Value = mergeFrom(it.Source)
			if !it.Removed {
				c.Label = "Merge from " + andList(it.Sources)
			}
			out = append(append(out, c), merges...)
		default:
			out = append(out, c)
		}
	}
	return out
}

// label is the text of the answer value on this card, "" when it is not
// offered.
func (c *card) label(value string) string {
	for _, o := range c.Choices {
		if o.Value == value {
			return o.Label
		}
	}
	return ""
}

// version is another version of an item, by how it differs from the one the
// card names first.
type version struct {
	Host, Hosts, Base string
	Notes             string
	Diff              string
	Truncated         bool
	comesWith         string
}

// card is one item on the page.
type card struct {
	N       int    // its number on the page
	ID      string // the item id
	Kind    string
	Summary string // what it is, as in the list of diff
	Sources string // the hosts that have it
	Source  string // the host whose text is shown
	Notes   string // what claude-exchange noticed: what comes with it, paths of another OS, …
	Why     string // why claude-exchange lists it

	Note         string // the session's sentence
	Suggest      string // the answer the session suggests; shown as text, never selected
	SuggestLabel string
	Adapted      string // the session's adapted text

	Choices  []choice
	Versions []version

	Parts     []items.Part
	Adds      string // a list setting: only the entries that are new here
	Diff      string // both sides exist: what would change here
	Theirs    string // the full text or definition
	Truncated bool
	Masked    bool // something on the card is shown as <hidden>

	// stamp covers the content of everything one decision on the item
	// records. An answer for a card whose stamp no longer matches is
	// dropped: the user answered something else than what is there now.
	stamp     string
	Removed   bool            // other hosts removed it: Merge means remove it here, Decline means keep it
	Mine      string          // a removed item: the text on this host
	hosts     []string        // every host that has a version of it
	removedOn map[string]bool // choosing the version of this host removes the item here
	comesWith string          // for the result: "3 hooks and a status line"
	installer string          // for the result: the skill's own installer
	HasText   bool            // the notes file holds an adapted text: Adapt is offered
}

// group is the cards of one kind.
type group struct {
	Title      string
	Count      int
	HasSuggest bool
	HasAdapted bool // a card of the group offers Adapt
	Removed    bool // its cards are items that other hosts removed
	Choices    []choice
	Cards      []*card
}

// pageData is what the page template shows.
type pageData struct {
	Host       string
	Total      int
	From       string // "fedora and windows"
	Until      string // "14:32"
	UntilMs    int64  // the same moment in milliseconds since 1970, for the page's clock
	Nonce      string
	HasSuggest bool
	HasRemoved bool
	// HasVersions: a card shows more than one version of its item.
	HasVersions bool
	Groups      []group
	Rest        string // one line about what is not on the page
	HiddenMark  string
}

// stamp hashes what a decision on the item would record.
func stamp(it items.Item) string {
	lines := make([]string, 0, len(it.Records))
	for _, r := range it.Records {
		lines = append(lines, r.ID+"@"+r.Host+" "+r.Hash)
	}
	sort.Strings(lines)
	return core.HashString(it.ID + "\n" + strings.Join(lines, "\n"))
}

// open reports whether an item is still to answer: asked and without a
// final decision. Items left for later are included.
func open(it items.Item) bool {
	return it.Disposition == items.DispAsk && !it.Decided
}

// upperFirst starts s with a capital.
func upperFirst(s string) string {
	r, size := utf8.DecodeRuneInString(s)
	if size == 0 {
		return s
	}
	return string(unicode.ToUpper(r)) + s[size:]
}

// sentence makes a note a sentence: a capital first and a full stop last.
func sentence(s string) string {
	s = upperFirst(strings.TrimSpace(s))
	if s != "" && !strings.HasSuffix(s, ".") && !strings.HasSuffix(s, "…") {
		s += "."
	}
	return s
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

// buildCards makes the cards of the items to answer, in the order of the
// list: by kind, then by id. Everything a card shows is passed through the
// redaction of items, so a key or token never reaches the page.
func buildCards(all []items.Item, notes map[string]note) []*card {
	var cards []*card
	for _, it := range all {
		if !open(it) {
			continue
		}
		n := notes[it.ID]
		if it.Removed {
			n.Adapted = "" // there is no text to adapt
		}
		c := &card{
			ID:      it.ID,
			Kind:    it.Kind,
			Summary: upperFirst(items.Redact(it.Summary)),
			Sources: strings.Join(it.Sources, ", "),
			Source:  it.Source,
			Notes:   sentence(items.Redact(strings.Join(app.ListNotes(it), "; "))),
			Why:     items.Redact(it.Why),
			Note:    items.RedactDetail("", strings.TrimSpace(n.Note)),
			Suggest: suggestion(n),
			Adapted: items.RedactDetail(it.ID, strings.TrimSpace(n.Adapted)),
			Adds:    items.RedactDetail(it.ID, strings.TrimRight(it.Adds, "\n")),
			Diff:    items.RedactDetail(it.ID, strings.TrimRight(it.Diff, "\n")),
			Theirs:  items.RedactDetail(it.ID, strings.TrimRight(it.Theirs, "\n")),

			Truncated: it.Truncated,
			Removed:   it.Removed,
			stamp:     stamp(it),
			comesWith: app.ComesWith(it),
			HasText:   strings.TrimSpace(n.Adapted) != "",
			hosts:     it.VersionHosts(),
			removedOn: map[string]bool{},
		}
		c.Choices = cardChoices(it, c.HasText)
		for _, v := range it.Versions() {
			ver := version{Host: v.Host, Hosts: andList(v.Hosts), Base: "the text on " + it.Source, Truncated: v.Truncated,
				Notes:     sentence(items.Redact(strings.Join(app.VersionNotes(it, v), "; "))),
				Diff:      items.BriefDiff(items.RedactDetail(it.ID, strings.TrimRight(v.Diff, "\n"))),
				comesWith: app.ComesWith(items.Item{ID: it.ID, Kind: it.Kind, Parts: v.Parts})}
			if it.Removed {
				ver.Base = "what is here"
			}
			c.Versions = append(c.Versions, ver)
			c.Masked = c.Masked || strings.Contains(ver.Diff, items.HiddenMark)
		}
		if it.Removed {
			c.Mine = items.RedactDetail(it.ID, strings.TrimRight(it.Mine, "\n"))
		}
		// A list that only gains entries shows those entries and nothing
		// else.
		if it.Reason == items.ReasonAddsEntries && c.Adds != "" {
			c.Diff, c.Theirs = "", ""
		}
		// The version the card names first has a host in its answer only where
		// there is another one to choose.
		if c.label(c.Suggest) == "" && (c.Suggest == answerMerge || c.Suggest == mergeFrom(it.Source)) {
			c.Suggest = c.Choices[0].Value
		}
		if c.SuggestLabel = c.label(c.Suggest); c.SuggestLabel == "" {
			c.Suggest = ""
		}
		for _, p := range app.Parts(it) {
			p.Title = items.Redact(p.Title)
			c.Parts = append(c.Parts, p)
		}
		for _, f := range it.Flags {
			if rel, ok := strings.CutPrefix(f, items.FlagOwnInstaller); ok {
				c.installer = rel
			}
			if h, ok := strings.CutPrefix(f, items.FlagRemovedOn); ok {
				c.removedOn[h] = true
			}
		}
		for _, s := range []string{c.Summary, c.Notes, c.Note, c.Adapted, c.Adds, c.Diff, c.Theirs, c.Mine} {
			c.Masked = c.Masked || strings.Contains(s, items.HiddenMark)
		}
		cards = append(cards, c)
	}
	// What other hosts removed has answers of its own, so it stands in groups
	// of its own, after the rest.
	sort.SliceStable(cards, func(i, j int) bool { return !cards[i].Removed && cards[j].Removed })
	for i, c := range cards {
		c.N = i + 1
	}
	return cards
}

// restLine says in one line what is not on the page.
func restLine(all []items.Item) string {
	info, hidden := 0, 0
	for _, it := range all {
		switch {
		case it.Decided:
		case it.Disposition == items.DispInfo:
			info++
		case it.Disposition == items.DispHidden:
			hidden++
		}
	}
	var parts []string
	if info > 0 {
		parts = append(parts, fmt.Sprintf("%d that %s only for information", info, isAre(info)))
	}
	if hidden > 0 {
		fits, brings := "they only fit", "they bring"
		if hidden == 1 {
			fits, brings = "it only fits", "it brings"
		}
		parts = append(parts, fmt.Sprintf("%d that claude-exchange left out because this host has its own version, %s another host, or %s nothing new", hidden, fits, brings))
	}
	if len(parts) == 0 {
		return ""
	}
	return "Not on this page, because there is nothing to decide: " + strings.Join(parts, "; and ") + ". Ask Claude if you want to see what is not on this page."
}

func isAre(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

// render builds the page. Every value goes through html/template, which
// escapes it for the place it stands in.
func render(env *core.Env, cards []*card, rest string, until time.Time, nonce string) ([]byte, error) {
	tmpl, err := template.New("page").Parse(pageHTML)
	if err != nil {
		return nil, fmt.Errorf("the review page cannot be built: %w", err)
	}
	data := pageData{Host: env.Host, Total: len(cards), Until: until.Format("15:04"), UntilMs: until.UnixMilli(), Nonce: nonce, Rest: rest, HiddenMark: items.HiddenMark}
	hosts := map[string]bool{}
	for _, c := range cards {
		for _, h := range c.hosts {
			hosts[h] = true
		}
		if n := len(data.Groups); n == 0 || data.Groups[n-1].Cards[0].Kind != c.Kind || data.Groups[n-1].Removed != c.Removed {
			g := group{Title: app.KindTitle(c.Kind), Removed: c.Removed, Choices: choicesFor(c.Removed)}
			if c.Removed {
				g.Title += " removed on another host"
				data.HasRemoved = true
			}
			data.Groups = append(data.Groups, g)
		}
		g := &data.Groups[len(data.Groups)-1]
		g.Cards = append(g.Cards, c)
		g.Count++
		g.HasSuggest = g.HasSuggest || c.Suggest != ""
		g.HasAdapted = g.HasAdapted || c.HasText
		data.HasSuggest = data.HasSuggest || c.Suggest != ""
		data.HasVersions = data.HasVersions || len(c.Versions) > 0
	}
	names := make([]string, 0, len(hosts))
	for h := range hosts {
		names = append(names, h)
	}
	sort.Strings(names)
	data.From = andList(names)
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return nil, fmt.Errorf("the review page cannot be built: %w", err)
	}
	return buf.Bytes(), nil
}

// Run is `claude-exchange review`: it shows the items to review on one local page, waits
// for the user's answer and prints it. It returns the exit code.
func Run(env *core.Env, opt Options, stdout io.Writer) int {
	code, err := run(env, opt, stdout)
	if err != nil {
		errOut := opt.Stderr
		if errOut == nil {
			errOut = stdout
		}
		fmt.Fprintf(errOut, "claude-exchange: %v\n", err)
		return ExitError
	}
	return code
}

// waitTime is how long the page waits for its answer: 60 minutes when none
// is asked for, and never more.
func waitTime(asked time.Duration) (time.Duration, error) {
	switch {
	case asked < 0:
		return 0, fmt.Errorf("the time to wait cannot be negative")
	case asked == 0:
		return DefaultTimeout, nil
	case asked > MaxTimeout:
		return MaxTimeout, nil
	}
	return asked, nil
}

func run(env *core.Env, opt Options, stdout io.Writer) (int, error) {
	timeout, err := waitTime(opt.Timeout)
	if err != nil {
		return 0, err
	}
	notes, err := loadNotes(opt.NotesPath)
	if err != nil {
		return 0, err
	}
	if err := env.RequireShare(); err != nil {
		return 0, err
	}
	all, err := items.Diff(env, items.Filter{})
	if err != nil {
		return 0, err
	}
	cards := buildCards(all, notes)
	if len(cards) == 0 {
		fmt.Fprintln(stdout, "Nothing to review.")
		return ExitOK, nil
	}
	if !opt.NoOpen && !hasDisplay() {
		fmt.Fprintln(stdout, "No graphical session here; ask in the terminal instead.")
		return ExitNoDisplay, nil
	}

	release, err := core.Lock(env.StateDir, lockName)
	if errors.Is(err, core.ErrLocked) {
		return 0, fmt.Errorf("a review page of this host is already open and waits for its answer; answer it, or stop that command first")
	}
	if err != nil {
		return 0, err
	}
	defer release()

	until := time.Now().Add(timeout)
	ids := map[string][]string{}
	for _, c := range cards {
		for _, o := range c.Choices {
			ids[c.ID] = append(ids[c.ID], o.Value)
		}
	}
	var onPage []items.Item
	for _, it := range all {
		if open(it) {
			onPage = append(onPage, it)
		}
	}
	items.MarkShown(env, onPage)
	s, err := newServer(ids, func(nonce string) ([]byte, error) {
		return render(env, cards, restLine(all), until, nonce)
	})
	if err != nil {
		return 0, err
	}
	l, err := listen(s)
	if err != nil {
		return 0, err
	}
	stopped := false
	stop := func() {
		if !stopped {
			stopped = true
			l.stop()
		}
	}
	defer stop()

	// From here on an interrupt, also a hangup of the terminal, ends the
	// page in an orderly way.
	ctx, cancel := signal.NotifyContext(context.Background(), endSignals...)
	defer cancel()

	// The address is the first line, so the session can pass it on while
	// the command waits.
	fmt.Fprintf(stdout, "Review page: %s (open until %s, or until Send is pressed)\n", s.url(), until.Format("15:04"))
	if f, ok := stdout.(interface{ Sync() error }); ok {
		f.Sync()
	}
	if !opt.NoOpen {
		openURL := opt.Open
		if openURL == nil {
			openURL = core.OpenURL
		}
		if err := openURL(s.url()); err != nil {
			fmt.Fprintf(stdout, "The browser did not open (%v). Open the address above in a browser on this computer.\n", err)
		}
	}

	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	// A lock older than 30 minutes counts as left behind: keep it fresh.
	refresh := time.NewTicker(time.Minute)
	defer refresh.Stop()

	var answers map[string]string
wait:
	for {
		over := false
		select {
		case answers = <-s.answers:
			break wait
		case <-deadline.C:
			over = true
		case <-ctx.Done():
			over = true
		case err := <-l.done:
			if err == nil {
				err = errors.New("it stopped")
			}
			return 0, fmt.Errorf("the review page could not be served: %w", err)
		case <-refresh.C:
			core.RefreshLock(env.StateDir, lockName)
		}
		if over {
			if s.end() {
				// Port and lock go first: the reader of stdout may be gone,
				// and a write to a closed pipe ends the process.
				stop()
				release()
				fmt.Fprintln(stdout, "No answer; nothing was recorded.")
				return ExitNoAnswer, nil
			}
			// An answer was accepted at the last moment: it counts.
			answers = <-s.answers
			break wait
		}
	}
	// The answer is in: the page has nothing more to do.
	stop()
	cancel()
	release()
	finish(env, cards, answers, stdout)
	return ExitOK, nil
}

// stop ends the page server and waits until it is gone: no port and no
// background work is left.
func (l *listener) stop() {
	ctx, cancel := context.WithTimeout(context.Background(), shutdownWait)
	defer cancel()
	if err := l.srv.Shutdown(ctx); err != nil {
		l.srv.Close()
	}
	for range l.done {
	}
}

// Outcome is the result of one review page, as written to
// <state dir>/review/last.json.
type Outcome struct {
	At   string `json:"at"`
	Host string `json:"host"`
	// Merge and Adapt are what the user approved: to bring here as it is,
	// or changed to fit this host. The page records neither; the session does
	// after it applied them. Where the user chose between versions, an id in
	// Merge ends with "@<host>".
	Merge []string `json:"merge"`
	Adapt []string `json:"adapt"`
	// Declined and Later are what the user chose so. Unanswered are the
	// items the user gave no answer: they are undecided and recorded as
	// later, never as declined.
	Declined   []string `json:"declined"`
	Later      []string `json:"later"`
	Unanswered []string `json:"unanswered"`
	// Changed are the items that were no longer what the page showed when
	// the answer came. Nothing is recorded or approved for them.
	Changed []string `json:"changed"`
	// Recorded says whether Declined, Later and Unanswered are in the
	// decisions file; Error says why not.
	Recorded bool   `json:"recorded"`
	Error    string `json:"error,omitempty"`
}

// ResultPath is where the result of the last review page is kept.
func ResultPath(env *core.Env) string {
	return filepath.Join(env.StateDir, "review", "last.json")
}

// Notes of the decisions the page records.
const (
	notePage       = "on the review page"
	noteUnanswered = "not answered on the review page"
)

// finish handles the user's answer: it looks at the items again, drops the
// answers for items that changed meanwhile, records what the user declined
// or left undecided in one write, keeps the result in a file and prints it
// for the session.
func finish(env *core.Env, cards []*card, answers map[string]string, stdout io.Writer) {
	out := Outcome{At: env.Now().UTC().Format(time.RFC3339), Host: env.Host,
		Merge: []string{}, Adapt: []string{}, Declined: []string{}, Later: []string{}, Unanswered: []string{}, Changed: []string{}}

	// What is there now. When that cannot be read, nothing is recorded: the
	// answer is still printed, it is the user's.
	current := map[string]string{}
	all, checkErr := items.Diff(env, items.Filter{})
	for _, it := range all {
		if open(it) {
			current[it.ID] = stamp(it)
		}
	}

	var record []items.Choice
	merge := map[string]string{} // the merged items → the id to record, with the host of the version
	from := map[string]string{}  // → that host, "" when there was no choice
	remove := 0
	for _, c := range cards {
		answer, answered := answers[c.ID]
		answer, host, _ := strings.Cut(answer, "@")
		if checkErr == nil && current[c.ID] != c.stamp {
			out.Changed = append(out.Changed, c.ID)
			continue
		}
		switch {
		case !answered:
			out.Unanswered = append(out.Unanswered, c.ID)
			record = append(record, items.Choice{ID: c.ID, Decision: items.DecisionLater, Note: noteUnanswered})
		case answer == answerMerge:
			merge[c.ID], from[c.ID] = c.ID, host
			if host != "" {
				merge[c.ID] += "@" + host
			}
			out.Merge = append(out.Merge, merge[c.ID])
			if c.removes(host) {
				remove++
			}
		case answer == answerAdapt:
			out.Adapt = append(out.Adapt, c.ID)
		case answer == answerDecline:
			out.Declined = append(out.Declined, c.ID)
			record = append(record, items.Choice{ID: c.ID, Decision: items.DecisionDeclined, Note: notePage})
		default:
			out.Later = append(out.Later, c.ID)
			record = append(record, items.Choice{ID: c.ID, Decision: items.DecisionLater, Note: notePage})
		}
	}

	recordErr := checkErr
	if recordErr == nil && len(record) > 0 {
		var res items.DecideResult
		res, recordErr = items.DecideMany(env, record, items.DecideOptions{})
		if recordErr == nil {
			// What changed between the check and the write was not recorded.
			drop := map[string]bool{}
			for _, id := range append(res.AlreadySame, res.Unshown...) {
				drop[id] = true
			}
			for _, m := range res.NotFound {
				drop[m.ID] = true
			}
			if len(drop) > 0 {
				keep := func(list []string) []string {
					kept := []string{}
					for _, id := range list {
						if drop[id] {
							out.Changed = append(out.Changed, id)
						} else {
							kept = append(kept, id)
						}
					}
					return kept
				}
				out.Declined, out.Later, out.Unanswered = keep(out.Declined), keep(out.Later), keep(out.Unanswered)
			}
		}
	}
	out.Recorded = recordErr == nil
	if recordErr != nil {
		out.Error = recordErr.Error()
	}

	path := ResultPath(env)
	fileErr := os.MkdirAll(filepath.Dir(path), 0o700)
	if fileErr == nil {
		var data []byte
		if data, fileErr = json.MarshalIndent(out, "", "  "); fileErr == nil {
			fileErr = core.AtomicWrite(path, append(data, '\n'), 0o600)
		}
	}

	var b strings.Builder
	approved := len(out.Merge) + len(out.Adapt)
	later := len(out.Later) + len(out.Unanswered)
	total := approved + len(out.Declined) + later + len(out.Changed)
	removals := ""
	if remove > 0 {
		removals = fmt.Sprintf(" %d to remove here,", remove)
	}
	fmt.Fprintf(&b, "The user answered the review page (%s): %d to bring here,%s %d declined, %d left for later.\n",
		count(total, "item", "items"), approved-remove, removals, len(out.Declined), later)

	if approved > 0 {
		fmt.Fprintf(&b, "Approved by the user (%d). Apply these now without asking again, then record them in one call: decide merged=[the ids you applied].\n", approved)
		installs := false
		for _, c := range cards {
			var remarks []string
			id, merged := merge[c.ID]
			comesWith, installer := c.comesWith, c.installer
			for _, v := range c.Versions {
				if from[c.ID] != "" && from[c.ID] == v.Host {
					remarks = append(remarks, "the version of "+v.Host)
					comesWith, installer = v.comesWith, ""
				}
			}
			switch {
			case contains(out.Adapt, c.ID):
				id = c.ID
				remarks = append(remarks, "adapted: use the adapted text from your notes")
				if len(c.Versions) > 0 {
					remarks = append(remarks, "record it with @ and the host whose version you adapted")
				}
			case merged && c.removes(from[c.ID]):
				remarks = append(remarks, "remove it from this host")
			case merged && c.HasText:
				remarks = append(remarks, "as it is, not your adapted text")
			case !merged:
				continue
			}
			if comesWith != "" {
				remarks = append(remarks, "comes with "+comesWith)
			}
			if installer != "" {
				remarks = append(remarks, "use its installer "+installer)
			}
			switch c.Kind {
			case items.KindSkill, items.KindPlugin, items.KindMarketplace, items.KindMCP:
				installs = true
			}
			line := "- " + items.Printable(id)
			if len(remarks) > 0 {
				line += " (" + strings.Join(remarks, "; ") + ")"
			}
			b.WriteString(line + "\n")
		}
		if installs {
			b.WriteString("Installing a skill, plugin, marketplace or MCP server still follows the user's own install rules.\n")
		}
	} else {
		b.WriteString("Nothing was approved to bring here.\n")
	}

	switch {
	case recordErr != nil && len(record) > 0:
		fmt.Fprintf(&b, "Not recorded: %v. Record these yourself in one call: decide%s%s.\n", recordErr,
			listArg("declined", out.Declined), listArg("later", append(append([]string{}, out.Later...), out.Unanswered...)))
	case recordErr != nil:
		fmt.Fprintf(&b, "The items could not be checked again: %v.\n", recordErr)
	case len(record) == 0:
		b.WriteString("Already recorded: nothing; no item was declined or left for later.\n")
	default:
		fmt.Fprintf(&b, "Already recorded: %d declined, %d left for later.", len(out.Declined), later)
		if n := len(out.Unanswered); n > 0 {
			fmt.Fprintf(&b, " %s of those left for later had no answer: no answer means undecided, never declined.", count(n, "item", "items"))
		}
		b.WriteString("\n")
	}
	if len(out.Changed) == 0 {
		b.WriteString("Changed while the page was open, not recorded: none.\n")
	} else {
		fmt.Fprintf(&b, "Changed while the page was open, not recorded and not approved (%d): %s. Look at them again with the diff tool.\n",
			len(out.Changed), strings.Join(printable(out.Changed), ", "))
	}
	if fileErr != nil {
		fmt.Fprintf(&b, "Result file: could not be written (%v).\n", fileErr)
	} else {
		fmt.Fprintf(&b, "Result file: %s\n", path)
	}
	io.WriteString(stdout, b.String())
}

// removes reports whether merging the version of host ("" for the one the card
// names first) means removing the item here.
func (c *card) removes(host string) bool {
	return c.Removed && (host == "" || host == c.Source) || c.removedOn[host]
}

// listArg writes one list argument of decide, "" for an empty list.
func listArg(name string, ids []string) string {
	if len(ids) == 0 {
		return ""
	}
	return " " + name + "=[" + strings.Join(printable(ids), ", ") + "]"
}

// printable gives ids the form they are printed in: one line each, without
// control characters.
func printable(ids []string) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = items.Printable(id)
	}
	return out
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
