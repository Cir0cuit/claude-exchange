package core

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// MaxDiffLines is the size above which UnifiedDiff does not compute a diff.
const MaxDiffLines = 5000

// maxDiffCells bounds the LCS table (2 bytes per cell, so at most 32 MB).
const maxDiffCells = 16_000_000

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

type diffOp struct {
	kind byte // ' ', '-', '+'
	line string
}

// UnifiedDiff returns a line diff of a (old) and b (new) as unified-diff
// hunks ("@@ -l,n +l,n @@" followed by ' ', '-', '+' lines) with context
// lines of context, without the ---/+++ header. Equal inputs give "". Inputs
// longer than MaxDiffLines lines give a one-line "files differ" message.
func UnifiedDiff(a, b string, context int) string {
	if a == b {
		return ""
	}
	if context < 0 {
		context = 0
	}
	al, bl := splitLines(a), splitLines(b)
	if len(al) > MaxDiffLines || len(bl) > MaxDiffLines {
		return fmt.Sprintf("files differ (%d lines vs %d lines; too long to show a diff)\n", len(al), len(bl))
	}
	ops, ok := diffLines(al, bl)
	if !ok {
		return fmt.Sprintf("files differ (%d lines vs %d lines; too different to show a diff)\n", len(al), len(bl))
	}
	if len(ops) == 0 || !hasChange(ops) {
		// Only a trailing newline differs.
		return "files differ only in the final newline\n"
	}
	return formatHunks(ops, context)
}

func hasChange(ops []diffOp) bool {
	for _, o := range ops {
		if o.kind != ' ' {
			return true
		}
	}
	return false
}

// diffLines computes an edit script with a longest-common-subsequence table
// after stripping the common prefix and suffix.
func diffLines(a, b []string) ([]diffOp, bool) {
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	ma, mb := a[pre:len(a)-suf], b[pre:len(b)-suf]
	n, m := len(ma), len(mb)
	if (n+1)*(m+1) > maxDiffCells {
		return nil, false
	}
	// lcs[i*(m+1)+j] = LCS length of ma[i:] and mb[j:].
	lcs := make([]uint16, (n+1)*(m+1))
	w := m + 1
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if ma[i] == mb[j] {
				lcs[i*w+j] = lcs[(i+1)*w+j+1] + 1
			} else {
				lcs[i*w+j] = max(lcs[(i+1)*w+j], lcs[i*w+j+1])
			}
		}
	}
	ops := make([]diffOp, 0, len(a)+len(b))
	for _, l := range a[:pre] {
		ops = append(ops, diffOp{' ', l})
	}
	i, j := 0, 0
	for i < n || j < m {
		switch {
		case i < n && j < m && ma[i] == mb[j]:
			ops = append(ops, diffOp{' ', ma[i]})
			i++
			j++
		case j == m || (i < n && lcs[(i+1)*w+j] >= lcs[i*w+j+1]):
			ops = append(ops, diffOp{'-', ma[i]})
			i++
		default:
			ops = append(ops, diffOp{'+', mb[j]})
			j++
		}
	}
	for _, l := range a[len(a)-suf:] {
		ops = append(ops, diffOp{' ', l})
	}
	return ops, true
}

func formatHunks(ops []diffOp, context int) string {
	// posA[k], posB[k]: lines of a and b consumed before ops[k].
	posA := make([]int, len(ops)+1)
	posB := make([]int, len(ops)+1)
	for k, o := range ops {
		posA[k+1], posB[k+1] = posA[k], posB[k]
		if o.kind != '+' {
			posA[k+1]++
		}
		if o.kind != '-' {
			posB[k+1]++
		}
	}
	var sb strings.Builder
	k := 0
	for k < len(ops) {
		for k < len(ops) && ops[k].kind == ' ' {
			k++
		}
		if k == len(ops) {
			break
		}
		start := max(k-context, 0)
		last := k
		for e := k + 1; e < len(ops); e++ {
			if ops[e].kind == ' ' {
				continue
			}
			if e-last-1 > 2*context { // more unchanged lines than two contexts
				break
			}
			last = e
		}
		end := min(last+context+1, len(ops))
		aStart, aCount := posA[start]+1, posA[end]-posA[start]
		bStart, bCount := posB[start]+1, posB[end]-posB[start]
		if aCount == 0 {
			aStart--
		}
		if bCount == 0 {
			bStart--
		}
		fmt.Fprintf(&sb, "@@ -%d,%d +%d,%d @@\n", aStart, aCount, bStart, bCount)
		for _, o := range ops[start:end] {
			sb.WriteByte(o.kind)
			sb.WriteString(o.line)
			sb.WriteByte('\n')
		}
		k = end
	}
	return sb.String()
}

// NoControls replaces the control characters in s, such as the escape codes of
// a terminal, by spaces.
func NoControls(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

// Truncate shortens s to at most n characters (runes) and appends a marker
// saying how many were cut. s is returned unchanged when it fits.
func Truncate(s string, n int) string {
	if n < 0 {
		n = 0
	}
	total := utf8.RuneCountInString(s)
	if total <= n {
		return s
	}
	cut, count := len(s), 0
	for pos := range s {
		if count == n {
			cut = pos
			break
		}
		count++
	}
	return s[:cut] + fmt.Sprintf(" … [truncated, %d more characters]", total-n)
}

// TimeLayout is the local time format used in output.
const TimeLayout = "2006-01-02 15:04"

// FormatTime formats t in local time as "2006-01-02 15:04"; zero is "never".
func FormatTime(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return t.Local().Format(TimeLayout)
}

// FormatDate formats t in local time as "2006-01-02"; zero is "".
func FormatDate(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Local().Format("2006-01-02")
}

// ParseDate parses "YYYY-MM-DD" as local midnight, or a full RFC3339 time.
func ParseDate(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if t, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		return t, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("%q is not a date; use YYYY-MM-DD", s)
}

// FormatAge says how long ago t was: "5 min ago", "3 h ago", "2 days ago".
func FormatAge(now, t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d/time.Hour))
	default:
		return fmt.Sprintf("%d days ago", int(d/(24*time.Hour)))
	}
}
