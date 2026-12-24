package items

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

var headingRe = regexp.MustCompile(`^(#{1,2}) (.+)$`)

// section is one rule of a CLAUDE.md: a level-1 or level-2 heading and the
// text up to the next one.
type section struct {
	level int    // 1 or 2; 0 for text before the first heading
	title string // normalised heading
	key   string
	body  string // normalised body, compared between hosts
	text  string // heading line and body as written, for display
}

// splitClaudeMD splits a CLAUDE.md into sections. Headings inside ``` fences
// do not count; a heading with an empty body directly followed by deeper
// headings (a wrapper such as "# Instructions") is dropped.
func splitClaudeMD(content string) []section {
	content = strings.TrimPrefix(strings.ReplaceAll(content, "\r\n", "\n"), "\ufeff")
	type raw struct {
		level   int
		heading string
		lines   []string
	}
	var raws []raw
	cur := raw{}
	inFence := false
	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(strings.TrimLeft(line, " "), "```") {
			inFence = !inFence
		}
		if !inFence {
			if m := headingRe.FindStringSubmatch(line); m != nil {
				raws = append(raws, cur)
				cur = raw{level: len(m[1]), heading: line}
				continue
			}
		}
		cur.lines = append(cur.lines, line)
	}
	raws = append(raws, cur)

	var out []section
	used := map[string]int{}
	for i, r := range raws {
		body := trimBlankLines(r.lines)
		if r.level == 0 {
			if body == "" {
				continue
			}
			out = append(out, section{key: "preamble", title: "(text before the first heading)", body: body, text: body})
			used["preamble"]++
			continue
		}
		if body == "" && i+1 < len(raws) && raws[i+1].level > r.level {
			continue // wrapper heading
		}
		title := normaliseHeading(headingRe.FindStringSubmatch(r.heading)[2])
		key := core.KebabSlug(title)
		used[key]++
		if n := used[key]; n > 1 {
			key = fmt.Sprintf("%s-%d", key, n)
		}
		text := r.heading
		if body != "" {
			text += "\n\n" + body
		}
		out = append(out, section{level: r.level, title: title, key: key, body: body, text: text})
	}
	return out
}

// normaliseHeading drops a closing "#" run and the " (MANDATORY)" suffix.
func normaliseHeading(h string) string {
	h = strings.TrimSpace(h)
	if t := strings.TrimRight(h, "#"); t != h && strings.HasSuffix(t, " ") {
		h = strings.TrimSpace(t)
	}
	const suffix = " (mandatory)"
	if strings.HasSuffix(strings.ToLower(h), suffix) {
		h = strings.TrimSpace(h[:len(h)-len(suffix)])
	}
	return h
}

// trimBlankLines joins lines after dropping blank lines at both ends.
func trimBlankLines(lines []string) string {
	start, end := 0, len(lines)
	for start < end && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	for end > start && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	return strings.Join(lines[start:end], "\n")
}
