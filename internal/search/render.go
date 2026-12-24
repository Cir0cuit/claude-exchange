package search

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// ErrNoTranscript is wrapped by Render when no transcript matches the
// session id on the host.
var ErrNoTranscript = errors.New("no transcript")

// RenderOpts controls Render.
type RenderOpts struct {
	FromLine       int    // first transcript line to render, 1-based
	MaxChars       int    // default 12000, max 40000
	Grep           string // keep only entries containing this (case-insensitive), plus one either side
	IncludeResults bool   // show the first 400 characters of each tool result
}

const (
	defaultRenderChars = 12000
	maxRenderChars     = 40000
	resultChars        = 400
	toolInputChars     = 300
	textChars          = 4000
	summaryChars       = 400
	minPrefixLen       = 6
)

// Render returns a readable rendering of one transcript and the line to
// continue from (0 when the end was reached). session is a session id,
// agent-<id> or a unique prefix of one, or a path to a transcript inside
// the host's projects folder.
func Render(env *core.Env, host, session string, opts RenderOpts) (string, int, error) {
	if host == "" {
		host = env.Host
	}
	if err := checkHost(env, host); err != nil {
		return "", 0, err
	}
	path, err := resolveTranscript(env.ClaudeDirOf(host), session)
	if err != nil {
		return "", 0, err
	}
	maxChars := opts.MaxChars
	if maxChars <= 0 {
		maxChars = defaultRenderChars
	}
	maxChars = min(maxChars, maxRenderChars)

	var grep *regexp.Regexp
	if opts.Grep != "" {
		grep, err = regexp.Compile("(?i)" + regexp.QuoteMeta(opts.Grep))
		if err != nil {
			return "", 0, fmt.Errorf("grep text is too long (%d characters); use a shorter word", len(opts.Grep))
		}
	}
	f, err := os.Open(path)
	if err != nil {
		return "", 0, fmt.Errorf("cannot open the transcript %s: %w", path, err)
	}
	defer f.Close()

	r := renderer{max: maxChars, grep: grep != nil, lastIdx: -2}
	lr := newLineReader()
	lr.reset(f)
	idx := 0 // index among non-empty chunks
	for {
		line, _, _, err := lr.next()
		if err != nil {
			break
		}
		if lr.num < opts.FromLine {
			continue
		}
		text, matched := renderLine(line, opts.IncludeResults, grep)
		if text == "" {
			continue
		}
		if r.add(chunk{line: lr.num, idx: idx, text: text, matched: matched}) {
			return r.out.String(), r.next, nil
		}
		idx++
	}
	if r.out.Len() == 0 {
		if opts.Grep != "" {
			return fmt.Sprintf("No entries matching %q in %s.\n", opts.Grep, path), 0, nil
		}
		return fmt.Sprintf("Nothing to show in %s from line %d on.\n", path, max(opts.FromLine, 1)), 0, nil
	}
	return r.out.String(), 0, nil
}

type chunk struct {
	line    int
	idx     int
	text    string
	matched bool // grep found in the full entry, not only in text
}

// renderer collects chunks up to max characters; with grep it keeps only
// matching chunks and one chunk of context either side.
type renderer struct {
	out     strings.Builder
	max     int
	grep    bool
	prev    *chunk // grep: the last chunk not printed, possible context
	after   bool   // grep: the previous chunk matched, print this one as context
	lastIdx int    // idx of the last printed chunk
	next    int
}

// add handles one chunk; it returns true when the output is full.
func (r *renderer) add(c chunk) bool {
	if !r.grep {
		return r.emit(c)
	}
	switch {
	case c.matched:
		if r.prev != nil && r.prev.idx == c.idx-1 {
			if r.emit(*r.prev) {
				return true
			}
		}
		r.prev, r.after = nil, true
		return r.emit(c)
	case r.after:
		r.after = false
		return r.emit(c)
	default:
		r.prev = &c
		return false
	}
}

func (r *renderer) emit(c chunk) bool {
	header := ""
	if r.grep && c.idx != r.lastIdx+1 {
		header = fmt.Sprintf("--- line %d ---\n", c.line)
	}
	text := header + c.text + "\n"
	if r.out.Len() > 0 && r.out.Len()+len(text) > r.max {
		r.next = c.line
		return true
	}
	if len(text) > r.max {
		text = core.Truncate(text, r.max) + "\n"
	}
	r.out.WriteString(text)
	r.lastIdx = c.idx
	return false
}

// renderLine turns one transcript line into text, or "" when there is
// nothing to show. With grep, matched tells whether the full entry (whole
// texts, tool inputs and tool results, also those not shown) contains it;
// a part whose shortened form hides the match is shown as the text around
// the match instead.
func renderLine(line []byte, results bool, grep *regexp.Regexp) (string, bool) {
	e, ok := decodeEntry(line)
	if !ok || e.IsMeta {
		return "", false
	}
	stamp := ""
	if t := e.time(); !t.IsZero() {
		stamp = "[" + core.FormatTime(t) + "] "
	}
	ps := e.parts()
	if e.IsCompactSummary {
		var texts []string
		for _, p := range ps {
			texts = append(texts, p.Text)
		}
		full := oneLine(strings.Join(texts, " "))
		shown, matched := showMatch(full, core.Truncate(full, summaryChars), grep)
		return stamp + "COMPACT SUMMARY: " + shown, matched
	}
	var lines []string
	matched := false
	for _, p := range ps {
		var label, full, shown string
		switch p.Role {
		case RoleUser:
			label, full = stamp+"USER: ", strings.TrimSpace(p.Text)
			shown = core.Truncate(full, textChars)
		case RoleAssistant:
			label, full = "ASSISTANT: ", strings.TrimSpace(p.Text)
			shown = core.Truncate(full, textChars)
		case RoleToolUse:
			label, full = "TOOL "+p.Tool+": ", p.Text
			shown = cutRunes(compactInput(p.Input), toolInputChars)
		case RoleToolResult:
			label, full = "RESULT: ", p.Text
			if results {
				shown = cutRunes(oneLine(p.Text), resultChars)
			}
		}
		shown, m := showMatch(full, shown, grep)
		matched = matched || m
		if shown == "" && (p.Role == RoleAssistant || p.Role == RoleToolResult) {
			continue
		}
		lines = append(lines, label+shown)
	}
	return strings.Join(lines, "\n"), matched
}

// showMatch returns shown, or the text around grep's first match in full
// when shown does not contain it, and whether full matches.
func showMatch(full, shown string, grep *regexp.Regexp) (string, bool) {
	if grep == nil {
		return shown, false
	}
	loc := grep.FindStringIndex(full)
	if loc == nil {
		return shown, false
	}
	if grep.MatchString(shown) {
		return shown, true
	}
	return snippet(full, loc[0], loc[1]), true
}

// resolveTranscript finds the transcript file for a session id, an
// agent id, a unique prefix, or a path; paths must stay inside
// <claudeDir>/projects and name a .jsonl file.
func resolveTranscript(claudeDir, session string) (string, error) {
	session = strings.TrimSpace(session)
	projects := filepath.Join(claudeDir, "projects")
	if session == "" {
		return "", fmt.Errorf("no session given; pass a session id from the session list or a transcript path")
	}
	if strings.ContainsAny(session, `/\`) || strings.HasSuffix(session, ".jsonl") {
		return checkTranscriptPath(projects, session)
	}
	if err := core.ValidateName(session); err != nil {
		return "", fmt.Errorf("%q is not a session id: %w", core.Truncate(session, 80), err)
	}
	all := listTranscripts(claudeDir, true)
	for _, t := range all {
		if t.session == session || t.session == "agent-"+session {
			return t.path, nil
		}
	}
	if len(session) >= minPrefixLen {
		var matches []string
		for _, t := range all {
			if strings.HasPrefix(t.session, session) || strings.HasPrefix(t.session, "agent-"+session) {
				matches = append(matches, t.path)
			}
		}
		sort.Strings(matches)
		switch len(matches) {
		case 1:
			return matches[0], nil
		case 0:
		default:
			return "", fmt.Errorf("%q matches %d transcripts; give more of the id", session, len(matches))
		}
	}
	if len(session) < minPrefixLen {
		return "", fmt.Errorf("%w %q under %s; give the full session id, or at least %d characters of it", ErrNoTranscript, session, projects, minPrefixLen)
	}
	return "", fmt.Errorf("%w %q under %s; the session may belong to another host (pass host=<name>, the host column of exchange_search / exchange_sessions)", ErrNoTranscript, session, projects)
}

func checkTranscriptPath(projects, p string) (string, error) {
	p = core.NativePath(p)
	if !filepath.IsAbs(p) {
		p = filepath.Join(filepath.Dir(projects), p)
	}
	p = filepath.Clean(p)
	refuse := fmt.Errorf("refusing %s: only .jsonl transcripts inside %s can be shown", p, projects)
	if !strings.HasSuffix(p, ".jsonl") || !core.InsideDir(projects, p) {
		return "", refuse
	}
	// Check again with symlinks resolved, so a link cannot lead outside.
	realBase, err1 := filepath.EvalSymlinks(projects)
	realPath, err2 := filepath.EvalSymlinks(p)
	if err2 != nil {
		return "", fmt.Errorf("cannot open the transcript %s: %w", p, err2)
	}
	if err1 != nil || !core.InsideDir(realBase, realPath) {
		return "", refuse
	}
	if info, err := os.Stat(realPath); err != nil || !info.Mode().IsRegular() {
		return "", refuse
	}
	return realPath, nil
}
