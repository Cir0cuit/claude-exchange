package search

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// SessionInfo describes one top-level session transcript.
type SessionInfo struct {
	Host        string
	Project     string // working directory of the session, else the project folder
	ID          string
	Path        string
	Start       time.Time
	End         time.Time
	SizeBytes   int64
	FirstPrompt string
	Subagents   int
}

const (
	maxSessions     = 200
	firstPromptLen  = 160
	headLinesToRead = 500
	tailChunk       = 256 << 10
)

// Sessions lists top-level sessions (not subagents), newest first. An empty
// host means this host and every host on the share.
func Sessions(env *core.Env, host, project string, since time.Time, limit int) ([]SessionInfo, error) {
	var names []string
	if host != "" {
		names = []string{host}
	}
	hosts, err := resolveHosts(env, names)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = defaultLimit
	}
	limit = min(limit, maxSessions)

	type candidate struct {
		host string
		t    tfile
	}
	var all []candidate
	for _, h := range hosts {
		for _, t := range listTranscripts(env.ClaudeDirOf(h), false) {
			if (since.IsZero() || !t.mtime.Before(since)) && projectMatches(t.project, project) {
				all = append(all, candidate{h, t})
			}
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if !all[i].t.mtime.Equal(all[j].t.mtime) {
			return all[i].t.mtime.After(all[j].t.mtime)
		}
		return all[i].t.path < all[j].t.path
	})
	if len(all) > limit {
		all = all[:limit]
	}
	out := make([]SessionInfo, 0, len(all))
	lr := newLineReader()
	for _, c := range all {
		info := SessionInfo{
			Host: c.host, Project: c.t.project, ID: c.t.session, Path: c.t.path,
			SizeBytes: c.t.size, End: c.t.mtime,
			Subagents: countSubagents(env.ClaudeDirOf(c.host), c.t.project, c.t.session),
		}
		readSessionHead(lr, &info)
		if t := lastTimestamp(c.t.path, c.t.size); !t.IsZero() {
			info.End = t
		}
		if info.Start.IsZero() {
			info.Start = info.End
		}
		out = append(out, info)
	}
	return out, nil
}

// readSessionHead fills Start, Project and FirstPrompt from the first lines.
func readSessionHead(lr *lineReader, info *SessionInfo) {
	f, err := os.Open(info.Path)
	if err != nil {
		return
	}
	defer f.Close()
	lr.reset(f)
	cwdSeen := false
	for n := 0; n < headLinesToRead; n++ {
		line, _, _, err := lr.next()
		if err != nil {
			return
		}
		var e entry
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		if info.Start.IsZero() {
			info.Start = e.time()
		}
		if !cwdSeen && e.Cwd != "" {
			info.Project, cwdSeen = e.Cwd, true
		}
		if e.Type == "user" && !e.IsMeta && !e.IsCompactSummary {
			if p := firstPrompt(e.parts()); p != "" {
				info.FirstPrompt = p
				return
			}
		}
	}
}

// firstPrompt returns the typed text of a user line, or "" when the line is
// a tool result or starts with "<" (commands, hook output, reminders).
func firstPrompt(ps []part) string {
	for _, p := range ps {
		if p.Role != RoleUser {
			continue
		}
		t := strings.TrimSpace(p.Text)
		if t == "" || strings.HasPrefix(t, "<") {
			return ""
		}
		return cutRunes(oneLine(t), firstPromptLen)
	}
	return ""
}

// cutRunes shortens s to n runes, ending with "…" when it was cut.
func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	i := 0
	for pos := range s {
		if i == n-1 {
			return s[:pos] + "…"
		}
		i++
	}
	return s
}

// lastTimestamp finds the last "timestamp" value in the file by reading
// it backwards in chunks, so huge sessions are not read whole. Zero when
// none is found in the last 16 MB.
func lastTimestamp(path string, size int64) time.Time {
	f, err := os.Open(path)
	if err != nil {
		return time.Time{}
	}
	defer f.Close()
	key := []byte(`"timestamp":"`)
	buf := make([]byte, tailChunk+len(key)+64)
	for end, chunks := size, 0; end > 0 && chunks < 64; chunks++ { // at most 16 MB
		start := max(end-tailChunk, 0)
		// Overlap with the previous chunk so a value split across chunks is seen.
		n, err := f.ReadAt(buf[:min(int(size-start), len(buf))], start)
		if err != nil && err != io.EOF {
			return time.Time{}
		}
		b := buf[:n]
		for i := bytes.LastIndex(b, key); i >= 0; i = bytes.LastIndex(b[:i], key) {
			rest := b[i+len(key):]
			if q := bytes.IndexByte(rest, '"'); q > 0 {
				if t, err := time.Parse(time.RFC3339Nano, string(rest[:q])); err == nil {
					return t
				}
			}
		}
		end = start
	}
	return time.Time{}
}
