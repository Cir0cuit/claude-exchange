package app

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/search"
)

func parseSince(a args) (time.Time, error) {
	s := a.str("since")
	if s == "" {
		return time.Time{}, nil
	}
	t, err := core.ParseDate(s)
	if err != nil {
		return time.Time{}, fmt.Errorf("since %q is not a date; use YYYY-MM-DD, e.g. 2026-12-01", s)
	}
	return t, nil
}

func runSearch(env *core.Env, a request) (string, error) {
	since, err := parseSince(a.args)
	if err != nil {
		return "", err
	}
	q := search.Query{
		Text: a.raw("query"), Regex: a.flag("regex"), In: a.list("in"), Hosts: a.list("hosts"),
		Project: a.str("project"), Since: since, Limit: a.num("limit"),
	}
	if strings.TrimSpace(q.Text) == "" {
		return "", fmt.Errorf("query is empty; pass the text to find")
	}
	hits, err := search.Run(env, q)
	if err != nil {
		return "", err
	}
	searched := []string{search.InTranscripts, search.InHistory, search.InMemory, search.InTools}
	if len(q.In) > 0 {
		searched = q.In
	}
	areas := strings.Join(searched, ", ")
	query := short(q.Text)
	var b strings.Builder
	shareNotice(&b, env, "searched")
	if len(hits) == 0 {
		fmt.Fprintf(&b, "No matches for %q in %s. Try other or fewer words, or %s", query, areas, a.from.arg("regex", "true"))
		var rest []string
		for _, area := range []string{search.InTranscripts, search.InHistory, search.InMemory, search.InTools, search.InScratch, search.InConfig} {
			if !contains(searched, area) {
				rest = append(rest, area)
			}
		}
		if len(rest) > 0 {
			more := "in=[" + strings.Join(rest, ", ") + "]"
			if a.from == fromTerminal {
				more = "--in " + strings.Join(rest, ",")
			}
			b.WriteString(", or " + more)
		}
		b.WriteString(".\n")
		return b.String(), nil
	}
	fmt.Fprintf(&b, "%s for %q in %s, newest first:\n", plural(len(hits), "hit", "hits"), query, areas)
	transcripts := false
	for _, h := range hits {
		b.WriteString(hitLine(h))
		transcripts = transcripts || h.Session != ""
	}
	limit := q.Limit
	if limit == 0 {
		limit = 20
	}
	if len(hits) >= limit {
		fmt.Fprintf(&b, "Showing the first %d; there may be more: raise limit (max 100) or narrow with hosts, in, project or since.\n", len(hits))
	}
	if transcripts {
		fmt.Fprintf(&b, "Read a session with %s; %s keeps the matching entries, %s starts at a hit.\n",
			a.from.call("transcript", "host", "<host>", "session", "<session>"), a.from.arg("grep", "<word>"), a.from.arg("from_line", "<line>"))
	} else {
		b.WriteString("Read a file with your normal file tools at the path shown.\n")
	}
	return b.String(), nil
}

func hitLine(h search.Hit) string {
	var head []string
	head = append(head, h.Host, h.Kind)
	if !h.Time.IsZero() {
		head = append(head, core.FormatTime(h.Time))
	}
	if h.Role != "" {
		head = append(head, h.Role)
	}
	if h.Session != "" {
		s := "session=" + h.Session
		if h.Line > 0 {
			s += fmt.Sprintf(" line %d", h.Line)
		}
		head = append(head, s)
	} else {
		p := h.Path
		if h.Line > 0 {
			p += fmt.Sprintf(":%d", h.Line)
		}
		head = append(head, p)
	}
	if h.Project != "" {
		head = append(head, "project "+h.Project)
	}
	return "- " + strings.Join(head, " | ") + "\n  " + oneLine(h.Snippet, 400) + "\n"
}

// shareNotice says, when the share is unavailable, that only this host's
// own data was used.
func shareNotice(b *strings.Builder, env *core.Env, what string) {
	if err := env.RequireShare(); err != nil {
		fmt.Fprintf(b, "Only this host's own data was %s: the exchange is not available (%s).\n", what, core.ShareReason(err))
	}
}

func runSessions(env *core.Env, a request) (string, error) {
	since, err := parseSince(a.args)
	if err != nil {
		return "", err
	}
	list, err := search.Sessions(env, a.str("host"), a.str("project"), since, a.num("limit"))
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if a.str("host") == "" {
		shareNotice(&b, env, "listed")
	}
	if len(list) == 0 {
		b.WriteString("No sessions match. Drop project/since, or check the host name with the status tool.\n")
		return b.String(), nil
	}
	fmt.Fprintf(&b, "%s, newest first (host | session | start → end | size | project):\n", plural(len(list), "session", "sessions"))
	for _, s := range list {
		fmt.Fprintf(&b, "- %s | %s | %s → %s | %s", s.Host, s.ID, core.FormatTime(s.Start), endTime(s.Start, s.End), core.HumanSize(s.SizeBytes))
		if s.Subagents > 0 {
			fmt.Fprintf(&b, " | %s", plural(s.Subagents, "subagent", "subagents"))
		}
		if s.Project != "" {
			fmt.Fprintf(&b, " | %s", s.Project)
		}
		b.WriteString("\n")
		if s.FirstPrompt != "" {
			fmt.Fprintf(&b, "  %q\n", oneLine(s.FirstPrompt, 160))
		}
	}
	b.WriteString("Read one with transcript host=<host> session=<session>.\n")
	return b.String(), nil
}

// renderOnOtherHost looks for a session id that is not on this host in the
// other hosts' mirrors: ids from search and sessions often
// belong to another host. It renders it when exactly one host has it.
func renderOnOtherHost(env *core.Env, session string, opts search.RenderOpts, notHere error) (string, string, int, error) {
	others, err := env.OtherHosts()
	if err != nil || len(session) < 6 {
		return "", "", 0, notHere
	}
	var found []string
	var text string
	var next int
	for _, h := range others {
		t, n, err := search.Render(env, h.Host, session, opts)
		if err == nil {
			found = append(found, h.Host)
			text, next = t, n
		}
	}
	switch len(found) {
	case 0:
		return "", "", 0, fmt.Errorf("no transcript %q on this host or in the mirrors of the other hosts; check the id with the sessions tool", short(session))
	case 1:
		return found[0], text, next, nil
	}
	return "", "", 0, fmt.Errorf("session %q exists on several hosts (%s); pass host=<one of them>", short(session), strings.Join(found, ", "))
}

// endTime prints only the clock when the session ended on its start day.
func endTime(start, end time.Time) string {
	if core.FormatDate(start) == core.FormatDate(end) {
		return end.Local().Format("15:04")
	}
	return core.FormatTime(end)
}

func runTranscript(env *core.Env, a request) (string, error) {
	host, session := a.str("host"), a.str("session")
	opts := search.RenderOpts{
		FromLine: a.num("from_line"), MaxChars: a.num("max_chars"),
		Grep: a.str("grep"), IncludeResults: a.flag("results"),
	}
	capped := opts.MaxChars > maxTranscriptChars
	if capped {
		opts.MaxChars = maxTranscriptChars
	}
	text, next, err := search.Render(env, host, session, opts)
	if host == "" && errors.Is(err, search.ErrNoTranscript) {
		host, text, next, err = renderOnOtherHost(env, session, opts, err)
	}
	if err != nil {
		return "", err
	}
	if host == "" {
		host = env.Host
	}
	var b strings.Builder
	if strings.TrimSpace(text) == "" {
		if opts.Grep != "" {
			fmt.Fprintf(&b, "No entries of this transcript contain %q.\n", opts.Grep)
		} else {
			b.WriteString("Nothing to show from this line on.\n")
		}
	} else {
		b.WriteString(strings.TrimRight(text, "\n") + "\n")
	}
	if next > 0 {
		more := []string{"host", host, "session", session, "from_line", fmt.Sprint(next)}
		if opts.Grep != "" {
			more = append(more, "grep", opts.Grep)
		}
		if opts.IncludeResults {
			more = append(more, "results", "true")
		}
		cont := a.from.call("transcript", more...)
		if capped {
			cont += fmt.Sprintf(" (pages hold at most %d characters)", maxTranscriptChars)
		}
		b.WriteString("[continues: " + cont + "]\n")
	} else {
		b.WriteString("[end of transcript]\n")
	}
	return b.String(), nil
}
