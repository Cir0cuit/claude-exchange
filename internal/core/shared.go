package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
)

// SharedFile is the name of the settings file that all hosts share, in the
// root of the exchange (DESIGN §2). claude-exchange only reads it.
const SharedFile = "exchange.json"

// SharedSettings is the content of exchange.json. A missing file, a broken
// file and a missing key all mean empty lists. Unknown keys are ignored.
type SharedSettings struct {
	// Blocked are words, in lower case: a plugin, marketplace, skill or
	// setting whose name contains one is never offered.
	Blocked []string
	// Skip are paths below the Claude dir that are not mirrored, with
	// slashes; * stands for any characters inside one path element.
	Skip []string
	// ToolSections are headings of CLAUDE.md sections that a tool writes.
	ToolSections []string
	// Exists is true when the file is there, broken or not.
	Exists bool
	// Problem says what in the file cannot be used, "" when all is well.
	Problem string
}

// sharedCache keeps what was read from the exchange at root.
type sharedCache struct {
	mu   sync.Mutex
	root string
	s    SharedSettings
}

// Shared returns the settings all hosts share. An Env reads the file once,
// so once per run or tool call.
func (e *Env) Shared() SharedSettings {
	if e.ShareRoot == "" {
		return SharedSettings{}
	}
	if e.shared == nil {
		return readShared(e.SharePath(SharedFile))
	}
	e.shared.mu.Lock()
	defer e.shared.mu.Unlock()
	if e.shared.root != e.ShareRoot {
		e.shared.root, e.shared.s = e.ShareRoot, readShared(e.SharePath(SharedFile))
	}
	return e.shared.s
}

func readShared(path string) SharedSettings {
	var s SharedSettings
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s
	}
	s.Exists = true
	if err != nil {
		s.Problem = fmt.Sprintf("cannot be read (%v)", err)
		return s
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimPrefix(data, []byte("\ufeff")), &raw); err != nil {
		s.Problem = fmt.Sprintf("is not a valid JSON object (%v)", err)
		return s
	}
	var problems []string
	list := func(key string) []string {
		v, ok := raw[key]
		if !ok {
			return nil
		}
		var in, out []string
		if json.Unmarshal(v, &in) != nil {
			problems = append(problems, fmt.Sprintf("%q is not a list of texts", key))
			return nil
		}
		for _, x := range in {
			// An empty word would match everything.
			if x = strings.TrimSpace(x); x == "" {
				problems = append(problems, fmt.Sprintf("%q has an empty entry", key))
				continue
			}
			out = append(out, x)
		}
		return out
	}
	for _, w := range list("blocked") {
		s.Blocked = append(s.Blocked, strings.ToLower(w))
	}
	for _, p := range list("skip") {
		p = strings.TrimSuffix(p, "/")
		if why := badSkip(p); why != "" {
			problems = append(problems, fmt.Sprintf("the skip path %q %s", p, why))
			continue
		}
		s.Skip = append(s.Skip, p)
	}
	s.ToolSections = list("tool_sections")
	if len(problems) > 0 {
		s.Problem = "has entries that are ignored: " + strings.Join(problems, "; ")
	}
	return s
}

// badSkip says why p cannot be a path below the Claude dir, "" when it can.
func badSkip(p string) string {
	switch {
	case strings.Contains(p, `\`):
		return "must use / between folders"
	case p == "", strings.HasPrefix(p, "/"), strings.HasPrefix(p, "~"), len(p) > 1 && p[1] == ':':
		return "must be relative to the Claude folder"
	}
	for _, el := range strings.Split(p, "/") {
		if el == "" || el == "." || el == ".." {
			return `must not contain an empty, "." or ".." part`
		}
	}
	return ""
}

// IsBlocked reports whether one of the names contains a blocked word.
func (s SharedSettings) IsBlocked(names ...string) bool {
	for _, n := range names {
		l := strings.ToLower(n)
		for _, w := range s.Blocked {
			if strings.Contains(l, w) {
				return true
			}
		}
	}
	return false
}

// Skips reports whether rel, a path below the Claude dir with slashes, is a
// skip path or lies below one.
func (s SharedSettings) Skips(rel string) bool {
	if len(s.Skip) == 0 {
		return false
	}
	parts := strings.Split(rel, "/")
	for _, p := range s.Skip {
		pat := strings.Split(p, "/")
		if len(pat) > len(parts) {
			continue
		}
		match := true
		for i, el := range pat {
			if !MatchElement(el, parts[i]) {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// MatchElement matches one path element; * stands for any characters, also
// none. Every other character stands for itself, case included.
func MatchElement(pattern, name string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == name
	}
	first, last := parts[0], parts[len(parts)-1]
	if len(name) < len(first)+len(last) || !strings.HasPrefix(name, first) || !strings.HasSuffix(name, last) {
		return false
	}
	rest := name[len(first) : len(name)-len(last)]
	for _, p := range parts[1 : len(parts)-1] {
		i := strings.Index(rest, p)
		if i < 0 {
			return false
		}
		rest = rest[i+len(p):]
	}
	return true
}
