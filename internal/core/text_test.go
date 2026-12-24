package core

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestUnifiedDiff(t *testing.T) {
	a := "one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\nnine\nten\n"
	b := "one\ntwo\nTHREE\nfour\nfive\nsix\nseven\neight\nnine\nten\neleven\n"
	want := `@@ -2,3 +2,3 @@
 two
-three
+THREE
 four
@@ -10,1 +10,2 @@
 ten
+eleven
`
	if got := UnifiedDiff(a, b, 1); got != want {
		t.Errorf("UnifiedDiff =\n%s\nwant\n%s", got, want)
	}
	// With more context the two hunks merge into one.
	if got := UnifiedDiff(a, b, 4); strings.Count(got, "@@ ") != 1 || !strings.HasPrefix(got, "@@ -1,10 +1,11 @@\n") {
		t.Errorf("merged hunk:\n%s", got)
	}
	if UnifiedDiff(a, a, 3) != "" {
		t.Error("equal inputs gave a diff")
	}
	if got := UnifiedDiff("", "x\n", 3); got != "@@ -0,0 +1,1 @@\n+x\n" {
		t.Errorf("from empty: %q", got)
	}
	if got := UnifiedDiff("x\ny\n", "", 3); got != "@@ -1,2 +0,0 @@\n-x\n-y\n" {
		t.Errorf("to empty: %q", got)
	}
	if got := UnifiedDiff("x", "x\n", 3); !strings.Contains(got, "final newline") {
		t.Errorf("newline-only diff: %q", got)
	}
}

func TestUnifiedDiffLarge(t *testing.T) {
	var big strings.Builder
	for i := range MaxDiffLines + 1 {
		fmt.Fprintf(&big, "line %d\n", i)
	}
	if got := UnifiedDiff(big.String(), "x\n", 3); !strings.HasPrefix(got, "files differ") {
		t.Errorf("large diff = %.80q", got)
	}
	// 3000 lines with one change in the middle stays cheap thanks to the
	// common prefix/suffix trimming.
	var a, b strings.Builder
	for i := range 3000 {
		fmt.Fprintf(&a, "l%d\n", i)
		if i == 1500 {
			b.WriteString("changed\n")
		} else {
			fmt.Fprintf(&b, "l%d\n", i)
		}
	}
	if got := UnifiedDiff(a.String(), b.String(), 0); got != "@@ -1501,1 +1501,1 @@\n-l1500\n+changed\n" {
		t.Errorf("mid change = %q", got)
	}
}

func TestTruncate(t *testing.T) {
	tests := []struct {
		s    string
		n    int
		want string
	}{
		{"short", 10, "short"},
		{"exactly", 7, "exactly"},
		{"abcdefghij", 4, "abcd … [truncated, 6 more characters]"},
		{"ééééé", 2, "éé … [truncated, 3 more characters]"},
		{"abc", 0, " … [truncated, 3 more characters]"},
	}
	for _, tt := range tests {
		if got := Truncate(tt.s, tt.n); got != tt.want {
			t.Errorf("Truncate(%q, %d) = %q, want %q", tt.s, tt.n, got, tt.want)
		}
	}
}

func TestTimeHelpers(t *testing.T) {
	ts := time.Date(2026, 12, 18, 19, 48, 0, 0, time.Local)
	if got := FormatTime(ts); got != "2026-12-18 19:48" {
		t.Errorf("FormatTime = %q", got)
	}
	if FormatTime(time.Time{}) != "never" || FormatDate(time.Time{}) != "" {
		t.Error("zero time formatting")
	}
	d, err := ParseDate("2026-12-01")
	if err != nil || FormatDate(d) != "2026-12-01" || d.Hour() != 0 {
		t.Errorf("ParseDate = %v, %v", d, err)
	}
	if _, err := ParseDate("1 Dec"); err == nil {
		t.Error("ParseDate accepted garbage")
	}
	if got := FormatAge(ts.Add(3*time.Hour), ts); got != "3 h ago" {
		t.Errorf("FormatAge = %q", got)
	}
}
