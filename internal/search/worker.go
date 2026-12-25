package search

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// worker scans files; each goroutine has its own so buffers are reused
// across files without locking.
type worker struct {
	lr      *lineReader
	buf     []byte // for re-reading candidate lines
	m       *matcher
	c       *collector
	since   time.Time
	project string
	cands   []candidate
}

// candidate is a line that passed the byte pre-filter.
type candidate struct {
	off  int64
	raw  int
	line int
}

func (w *worker) do(j job) {
	switch j.kind {
	case KindTranscript:
		w.scanTranscript(j)
	case KindHistory:
		w.scanHistory(j)
	default:
		w.scanFile(j)
	}
}

// candidates runs the pre-filter over every line of f.
func (w *worker) candidates(f *os.File) []candidate {
	w.lr.reset(f)
	w.cands = w.cands[:0]
	for {
		line, off, raw, err := w.lr.next()
		if err != nil {
			break
		}
		if w.m.pre.match(line) {
			w.cands = append(w.cands, candidate{off: off, raw: raw, line: w.lr.num})
		}
	}
	return w.cands
}

// readLine re-reads a candidate line; the result is valid until the next call.
func (w *worker) readLine(f *os.File, c candidate) []byte {
	if cap(w.buf) < c.raw {
		w.buf = make([]byte, c.raw)
	}
	b := w.buf[:c.raw]
	n, err := f.ReadAt(b, c.off)
	if err != nil && err != io.EOF {
		return nil
	}
	return trimEOL(b[:n])
}

// tooOld reports whether a hit at t can no longer be part of the result;
// lines are chronological, so the scan of a file stops there.
func (w *worker) tooOld(t time.Time) bool {
	if !w.since.IsZero() && t.Before(w.since) {
		return true
	}
	floor, full := w.c.floor()
	return full && t.Before(floor)
}

// scanTranscript keeps the newest hitsPerSession matching lines: candidates
// are decoded from the end of the file backwards.
func (w *worker) scanTranscript(j job) {
	f, err := os.Open(j.path)
	if err != nil {
		return
	}
	defer f.Close()
	cands := w.candidates(f)
	// The cap counts per session: subagent transcripts share their
	// session's hits, so one workflow cannot fill the whole result.
	session := j.session
	if j.parent != "" {
		session = j.parent
	}
	sessionKey := j.host + "\x00" + j.project + "\x00" + session
	for i := len(cands) - 1; i >= 0; i-- {
		e, ok := decodeEntry(w.readLine(f, cands[i]))
		if !ok || e.IsMeta || e.IsCompactSummary {
			continue
		}
		t := e.time()
		if t.IsZero() {
			t = j.mtime
		}
		if w.tooOld(t) {
			break
		}
		for _, p := range e.parts() {
			start, end, ok := w.m.find(p.Text)
			if !ok {
				continue
			}
			if !w.c.take(sessionKey) {
				return
			}
			snip := snippet(p.Text, start, end)
			if p.Tool != "" {
				snip = "[" + p.Tool + "] " + snip
			}
			project := e.Cwd
			if project == "" {
				project = j.project
			}
			w.c.add(Hit{
				Host: j.host, Kind: j.kind, Path: j.path, Session: j.session, Project: project,
				Time: t, Role: p.Role, Line: cands[i].line, Snippet: snip,
			})
			break
		}
	}
}

type historyLine struct {
	Display        string                     `json:"display"`
	PastedContents map[string]json.RawMessage `json:"pastedContents"`
	Project        string                     `json:"project"`
	SessionID      string                     `json:"sessionId"`
	Timestamp      float64                    `json:"timestamp"` // milliseconds
}

// texts returns the typed prompt and the text of pasted contents.
func (h *historyLine) texts() []string {
	out := []string{h.Display}
	for _, raw := range h.PastedContents {
		var p struct {
			Content string `json:"content"`
		}
		if json.Unmarshal(raw, &p) == nil && p.Content != "" {
			out = append(out, p.Content)
		}
	}
	return out
}

// scanHistory searches history.jsonl, newest lines first, at most
// hitsPerSession hits per session.
func (w *worker) scanHistory(j job) {
	f, err := os.Open(j.path)
	if err != nil {
		return
	}
	defer f.Close()
	cands := w.candidates(f)
	perSession := map[string]int{}
	for i := len(cands) - 1; i >= 0; i-- {
		var h historyLine
		if json.Unmarshal(w.readLine(f, cands[i]), &h) != nil {
			continue
		}
		t := j.mtime
		if h.Timestamp > 0 {
			t = time.UnixMilli(int64(h.Timestamp))
		}
		if w.tooOld(t) {
			break
		}
		if perSession[h.SessionID] >= hitsPerSession || (w.project != "" && !projectMatches(core.Slug(h.Project), w.project)) {
			continue
		}
		for _, text := range h.texts() {
			start, end, ok := w.m.find(text)
			if !ok {
				continue
			}
			w.c.add(Hit{
				Host: j.host, Kind: j.kind, Path: j.path, Session: h.SessionID, Project: h.Project,
				Time: t, Role: RoleUser, Line: cands[i].line, Snippet: snippet(text, start, end),
			})
			perSession[h.SessionID]++
			break
		}
	}
}

// scanFile searches a memory, tool, config or scratch file: its name
// (scratch only) and, for a text file of at most maxTextFile bytes, its
// content. At most hitsPerSession hits per file.
func (w *worker) scanFile(j job) {
	found := 0
	add := func(line int, snip string) {
		w.c.add(Hit{Host: j.host, Kind: j.kind, Path: j.path, Project: j.project, Time: j.mtime, Line: line, Snippet: snip})
		found++
	}
	if j.kind == KindScratch {
		rel, err := filepath.Rel(j.root, j.path)
		if err != nil {
			rel = filepath.Base(j.path)
		}
		rel = filepath.ToSlash(rel)
		if start, end, ok := w.m.find(rel); ok {
			add(0, snippet(rel, start, end))
		}
	}
	if j.size > maxTextFile {
		return
	}
	data, err := core.ReadFile(j.path)
	if err != nil || len(data) > maxTextFile || bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0 {
		return
	}
	if !w.m.pre.match(data) {
		return
	}
	text := string(data)
	pos := 0
	for found < hitsPerSession && pos <= len(text) {
		start, end, ok := w.m.find(text[pos:])
		if !ok {
			break
		}
		start, end = pos+start, pos+end
		lineEnd := len(text)
		if nl := strings.IndexByte(text[end:], '\n'); nl >= 0 {
			lineEnd = end + nl
		}
		add(1+strings.Count(text[:start], "\n"), lineSnippet(text, start, end))
		pos = lineEnd + 1 // next match on a later line
	}
}
