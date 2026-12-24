// Package search finds text in the Claude data of every host (live for this
// host, mirrored on the share for the others), lists sessions and renders
// transcripts as readable text.
package search

import (
	"container/heap"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// Query selects what Run searches. See DESIGN §5.
type Query struct {
	Text    string
	Regex   bool
	In      []string // transcripts, history, memory, tools, scratch, config
	Hosts   []string // empty: this host and every host on the share
	Project string   // a project path or part of one
	Since   time.Time
	Limit   int // default 20, max 100
}

// Hit is one search result.
type Hit struct {
	Host    string // a host name, or SharedHost for the shared areas
	Kind    string // transcript, history, memory, tool, scratch, config
	Path    string
	Session string // session id or agent-<id> for transcripts; session id for history
	Project string // working directory or project folder
	Time    time.Time
	Role    string // user, assistant, tool_use, tool_result (transcripts and history)
	Line    int    // 1-based line in the file; 0 for a file-name match
	Snippet string
}

// SharedHost is the Host of hits in the shared areas of the share (memory
// bank and tools), which belong to no single host.
const SharedHost = "(shared)"

// Hit kinds.
const (
	KindTranscript = "transcript"
	KindHistory    = "history"
	KindMemory     = "memory"
	KindTool       = "tool"
	KindScratch    = "scratch"
	KindConfig     = "config"
)

// Search areas accepted in Query.In.
const (
	InTranscripts = "transcripts"
	InHistory     = "history"
	InMemory      = "memory"
	InTools       = "tools"
	InScratch     = "scratch"
	InConfig      = "config"
)

const (
	defaultLimit   = 20
	maxLimit       = 100
	hitsPerSession = 3
	maxTextFile    = 1 << 20
	snippetRadius  = 150
	maxQuery       = 1000
)

var defaultIn = []string{InTranscripts, InHistory, InMemory, InTools}

// Run searches the selected areas of the selected hosts and returns the
// newest hits first.
func Run(env *core.Env, q Query) ([]Hit, error) {
	m, err := newMatcher(q.Text, q.Regex)
	if err != nil {
		return nil, err
	}
	in, err := parseIn(q.In)
	if err != nil {
		return nil, err
	}
	hosts, err := resolveHosts(env, q.Hosts)
	if err != nil {
		return nil, err
	}
	limit := q.Limit
	if limit <= 0 {
		limit = defaultLimit
	}
	limit = min(limit, maxLimit)

	jobs := collectJobs(env, hosts, in, q)
	// Newest first, so the collector fills up early and older files can be
	// skipped without being read.
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].mtime.After(jobs[j].mtime) })

	c := &collector{limit: limit}
	ch := make(chan job)
	var wg sync.WaitGroup
	for range min(runtime.NumCPU(), max(len(jobs), 1)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := &worker{lr: newLineReader(), m: m, c: c, since: q.Since, project: q.Project}
			for j := range ch {
				if floor, full := c.floor(); full && j.mtime.Before(floor) {
					continue
				}
				w.do(j)
			}
		}()
	}
	for _, j := range jobs {
		ch <- j
	}
	close(ch)
	wg.Wait()
	return c.sorted(), nil
}

// matcher locates the query in decoded text; pre is the cheap byte test
// for raw lines and files.
type matcher struct {
	re  *regexp.Regexp
	pre *prefilter
}

func newMatcher(text string, isRegex bool) (*matcher, error) {
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("the search text is empty")
	}
	if len(text) > maxQuery {
		return nil, fmt.Errorf("the search text has %d characters; use at most %d (a few distinctive words work best)", len(text), maxQuery)
	}
	if !isRegex {
		re, err := regexp.Compile("(?i)" + regexp.QuoteMeta(text))
		if err != nil {
			return nil, fmt.Errorf("cannot search for %q: %v", core.Truncate(text, 80), err)
		}
		return &matcher{re: re, pre: newPrefilter(text)}, nil
	}
	re, err := regexp.Compile(text)
	if err != nil {
		return nil, fmt.Errorf("%q is not a valid regular expression (%v); use Go/RE2 syntax, or search for plain text", core.Truncate(text, 80), err)
	}
	return &matcher{re: re, pre: newPrefilter(requiredLiteral(text))}, nil
}

func (m *matcher) find(s string) (start, end int, ok bool) {
	loc := m.re.FindStringIndex(s)
	if loc == nil {
		return 0, 0, false
	}
	return loc[0], loc[1], true
}

func parseIn(in []string) (map[string]bool, error) {
	if len(in) == 0 {
		in = defaultIn
	}
	out := map[string]bool{}
	for _, k := range in {
		k = strings.ToLower(strings.TrimSpace(k))
		switch k {
		case InTranscripts, InHistory, InMemory, InTools, InScratch, InConfig:
			out[k] = true
		case "":
		default:
			return nil, fmt.Errorf("cannot search in %q; choose from transcripts, history, memory, tools, scratch, config", k)
		}
	}
	return out, nil
}

// resolveHosts returns the hosts to search. Without names: this host plus
// every host on the share (only this host when the share is unavailable).
func resolveHosts(env *core.Env, names []string) ([]string, error) {
	if len(names) == 0 {
		hosts := []string{env.Host}
		others, err := env.OtherHosts()
		if err == nil {
			for _, h := range others {
				hosts = append(hosts, h.Host)
			}
		}
		return hosts, nil
	}
	var hosts []string
	seen := map[string]bool{}
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		if err := checkHost(env, n); err != nil {
			return nil, err
		}
		hosts = append(hosts, n)
	}
	return hosts, nil
}

func checkHost(env *core.Env, host string) error {
	if host == env.Host {
		return nil
	}
	if !core.ValidHost(host) {
		return fmt.Errorf("%q is not a host name", host)
	}
	if err := env.RequireShare(); err != nil {
		return fmt.Errorf("cannot read host %s: %w", host, err)
	}
	if info, err := os.Stat(env.HostDir(host)); err != nil || !info.IsDir() {
		known := []string{env.Host}
		if others, err := env.OtherHosts(); err == nil {
			for _, h := range others {
				known = append(known, h.Host)
			}
		}
		return fmt.Errorf("there is no host %q on the exchange (known hosts: %s)", host, strings.Join(known, ", "))
	}
	return nil
}

// job is one file to search.
type job struct {
	kind    string // a Hit.Kind
	host    string
	path    string
	root    string // scratch: the folder the file-name match is relative to
	session string
	parent  string // subagent transcripts: the session they belong to
	project string
	mtime   time.Time
	size    int64
}

func collectJobs(env *core.Env, hosts []string, in map[string]bool, q Query) []job {
	var jobs []job
	recent := func(t time.Time) bool { return q.Since.IsZero() || !t.Before(q.Since) }
	addFile := func(kind, host, root, project string) func(string, fs.FileInfo) {
		return func(path string, info fs.FileInfo) {
			if recent(info.ModTime()) {
				jobs = append(jobs, job{kind: kind, host: host, path: path, root: root, project: project, mtime: info.ModTime(), size: info.Size()})
			}
		}
	}
	// Scratch, tools and config belong to no project; a project filter
	// leaves them out.
	projectless := q.Project == ""

	for _, h := range hosts {
		cdir := env.ClaudeDirOf(h)
		if in[InTranscripts] {
			for _, t := range listTranscripts(cdir, true) {
				if recent(t.mtime) && projectMatches(t.project, q.Project) {
					jobs = append(jobs, job{kind: KindTranscript, host: h, path: t.path, session: t.session, parent: t.parent, project: t.project, mtime: t.mtime, size: t.size})
				}
			}
		}
		if in[InHistory] {
			path := filepath.Join(cdir, "history.jsonl")
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
				addFile(KindHistory, h, "", "")(path, info)
			}
		}
		if in[InMemory] {
			projects, _ := os.ReadDir(filepath.Join(cdir, "projects"))
			for _, p := range projects {
				if p.IsDir() && projectMatches(p.Name(), q.Project) {
					addMarkdown(filepath.Join(cdir, "projects", p.Name(), "memory"), addFile(KindMemory, h, "", p.Name()))
				}
			}
		}
		if in[InScratch] && projectless {
			dirs := []string{filepath.Join(env.HostDir(h), "scratch")}
			if h == env.Host {
				dirs = env.ScratchDirs
			}
			for _, d := range dirs {
				walkFiles(d, skipScratchDir, addFile(KindScratch, h, d, ""))
			}
		}
		if in[InConfig] && projectless {
			for _, name := range []string{"CLAUDE.md", "settings.json"} {
				path := filepath.Join(cdir, name)
				if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
					addFile(KindConfig, h, "", "")(path, info)
				}
			}
			for _, sub := range []string{"skills", "agents", "commands", "rules", "hooks"} {
				walkFiles(filepath.Join(cdir, sub), skipConfigDir, addFile(KindConfig, h, "", ""))
			}
			if h == env.Host {
				// The live .claude.json holds account data: only the
				// project files it points to are searched, plus this host's
				// own filtered copy on the share (MCP servers and the like),
				// the counterpart of what is searched for other hosts.
				walkLocalProjectFiles(env.ClaudeJSON, cdir, addFile(KindConfig, h, "", ""))
				if env.ShareRoot != "" {
					path := filepath.Join(env.HostDir(h), "claude.json")
					if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
						addFile(KindConfig, h, "", "")(path, info)
					}
				}
			} else {
				path := env.ClaudeJSONOf(h)
				if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
					addFile(KindConfig, h, "", "")(path, info)
				}
				walkFiles(filepath.Join(env.HostDir(h), "project-files"), skipConfigDir, addFile(KindConfig, h, "", ""))
			}
		}
	}
	if env.ShareRoot != "" {
		if in[InMemory] && projectless {
			addMarkdown(env.SharePath("memory"), addFile(KindMemory, SharedHost, "", ""))
		}
		if in[InTools] && projectless {
			walkFiles(env.SharePath("tools"), skipToolDir, func(path string, info fs.FileInfo) {
				if !(filepath.Dir(path) == env.SharePath("tools") && info.Name() == "INDEX.md") {
					addFile(KindTool, SharedHost, "", "")(path, info)
				}
			})
		}
	}
	return jobs
}

// addMarkdown adds the memory files of one folder; MEMORY.md is only an
// index of the others.
func addMarkdown(dir string, add func(string, fs.FileInfo)) {
	entries, _ := os.ReadDir(dir)
	for _, ent := range entries {
		name := ent.Name()
		if !ent.Type().IsRegular() || !strings.HasSuffix(name, ".md") || name == "MEMORY.md" {
			continue
		}
		if info, err := ent.Info(); err == nil {
			add(filepath.Join(dir, name), info)
		}
	}
}

// collector keeps the newest `limit` hits seen so far.
type collector struct {
	mu    sync.Mutex
	limit int
	top   hitHeap
	// perSession counts transcript hits per host and session, a session's
	// subagents included, for the hitsPerSession cap.
	perSession map[string]int
}

// take reserves one of a session's hitsPerSession hits; false when they
// are used up.
func (c *collector) take(session string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.perSession == nil {
		c.perSession = map[string]int{}
	}
	if c.perSession[session] >= hitsPerSession {
		return false
	}
	c.perSession[session]++
	return true
}

func (c *collector) add(h Hit) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.top) < c.limit {
		heap.Push(&c.top, h)
		return
	}
	if older(c.top[0], h) {
		c.top[0] = h
		heap.Fix(&c.top, 0)
	}
}

// floor is the time of the oldest kept hit once the collector is full:
// anything older cannot make it into the result.
func (c *collector) floor() (time.Time, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.top) < c.limit {
		return time.Time{}, false
	}
	return c.top[0].Time, true
}

func (c *collector) sorted() []Hit {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := append([]Hit(nil), c.top...)
	sort.Slice(out, func(i, j int) bool { return older(out[j], out[i]) })
	return out
}

// older is a total order on hits: by time, then path, then line.
func older(a, b Hit) bool {
	if !a.Time.Equal(b.Time) {
		return a.Time.Before(b.Time)
	}
	if a.Path != b.Path {
		return a.Path > b.Path
	}
	return a.Line > b.Line
}

type hitHeap []Hit

func (h hitHeap) Len() int           { return len(h) }
func (h hitHeap) Less(i, j int) bool { return older(h[i], h[j]) }
func (h hitHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *hitHeap) Push(x any)        { *h = append(*h, x.(Hit)) }
func (h *hitHeap) Pop() any {
	old := *h
	x := old[len(old)-1]
	*h = old[:len(old)-1]
	return x
}

// lineSnippet is snippet for a match in a file: it stays within the line of
// the match, taking the neighbouring lines in only when that line is short.
func lineSnippet(text string, start, end int) string {
	from := strings.LastIndexByte(text[:start], '\n') + 1
	to := len(text)
	if nl := strings.IndexByte(text[end:], '\n'); nl >= 0 {
		to = end + nl
	}
	if utf8.RuneCountInString(text[from:to]) < 80 {
		if from > 0 {
			from = strings.LastIndexByte(text[:from-1], '\n') + 1
		}
		if to < len(text) {
			if nl := strings.IndexByte(text[to+1:], '\n'); nl >= 0 {
				to = to + 1 + nl
			} else {
				to = len(text)
			}
		}
	}
	return snippet(text[from:to], start-from, end-from)
}

// snippet returns about snippetRadius characters either side of s[start:end],
// on one line, with "…" where text was cut.
func snippet(s string, start, end int) string {
	from := start
	for i := 0; i < snippetRadius && from > 0; i++ {
		_, n := utf8.DecodeLastRuneInString(s[:from])
		from -= n
	}
	to, after := end, snippetRadius
	if utf8.RuneCountInString(s[start:end]) > 2*snippetRadius {
		to, after = start, 2*snippetRadius // a very long match: show its beginning
	}
	for i := 0; i < after && to < len(s); i++ {
		_, n := utf8.DecodeRuneInString(s[to:])
		to += n
	}
	out := oneLine(s[from:to])
	if from > 0 {
		out = "…" + out
	}
	if to < len(s) {
		out += "…"
	}
	return out
}
