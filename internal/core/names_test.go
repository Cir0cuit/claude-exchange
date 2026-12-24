package core

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestShareSafeName(t *testing.T) {
	tests := []struct{ in, want string }{
		{"plain.md", "plain.md"},
		{"", ""},
		{"a:b", "a%3Ab"},
		{`<>:"|?*\`, "%3C%3E%3A%22%7C%3F%2A%5C"},
		{"100%", "100%25"},
		{"tab\there", "tab%09here"},
		{"nl\n", "nl%0A"},
		{"del\x7f", "del%7F"},
		{"trailing.", "trailing%2E"},
		{"trailing ", "trailing%20"},
		{"dots..", "dots.%2E"},
		{"CON", "%CON"},
		{"con.txt", "%con.txt"},
		{"Com1.log", "%Com1.log"},
		{"LPT9", "%LPT9"},
		{"NUL.tar.gz", "%NUL.tar.gz"},
		{"COM10", "COM10"},
		{"CONSOLE", "CONSOLE"},
		{"aux.", "%aux%2E"},
		{"café ünicode", "café ünicode"},
		{"-home-alex-project", "-home-alex-project"},
		{"..", ".%2E"},
	}
	for _, tt := range tests {
		got := ShareSafeName(tt.in)
		if got != tt.want {
			t.Errorf("ShareSafeName(%q) = %q, want %q", tt.in, got, tt.want)
		}
		if back := UnshareName(got); back != tt.in {
			t.Errorf("UnshareName(%q) = %q, want %q", got, back, tt.in)
		}
	}
}

func TestShareSafeRel(t *testing.T) {
	sep := string(filepath.Separator)
	got := ShareSafeRel("projects/a:b/./CON/x?.jsonl")
	want := strings.Join([]string{"projects", "a%3Ab", "%CON", "x%3F.jsonl"}, sep)
	if got != want {
		t.Errorf("ShareSafeRel = %q, want %q", got, want)
	}
	if got := ShareSafeRel("/lead/../x"); got != strings.Join([]string{"lead", ".%2E", "x"}, sep) {
		t.Errorf("ShareSafeRel with .. = %q", got)
	}
}

func TestValidateName(t *testing.T) {
	ok := []string{"title-card", "my_tool.v2", "Notes 2026", "100%", strings.Repeat("a", 80)}
	bad := []string{"", "  ", "a/b", `a\b`, "..", "a..b", ".", strings.Repeat("a", 81), "a:b", "x?", "CON", "trail.", "ctl\x01"}
	for _, n := range ok {
		if err := ValidateName(n); err != nil {
			t.Errorf("ValidateName(%q) = %v", n, err)
		}
	}
	for _, n := range bad {
		if err := ValidateName(n); err == nil {
			t.Errorf("ValidateName(%q) accepted", n)
		}
	}
}

func TestSlug(t *testing.T) {
	tests := map[string]string{
		"/home/alex":                 "-home-alex",
		"/home/alex/claude-exchange": "-home-alex-claude-exchange",
		`C:\Users\sam\My Project`:    "C--Users-sam-My-Project",
		"/tmp/a_b.c":                 "-tmp-a-b-c",
		"/x/é":                       "-x--",
		"/x/😀":                       "-x---",
	}
	for in, want := range tests {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestKebabSlug(t *testing.T) {
	tests := map[string]string{
		"Fix the paper tray!":       "fix-the-paper-tray",
		"  --Hello,   World--  ":    "hello-world",
		"!!!":                       "untitled",
		"Ünïcode títle":             "n-code-t-tle",
		strings.Repeat("word ", 30): strings.TrimRight(strings.Repeat("word-", 10), "-"),
	}
	for in, want := range tests {
		if got := KebabSlug(in); got != want {
			t.Errorf("KebabSlug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestExpandHome(t *testing.T) {
	home := filepath.Join("h", "u")
	if got := ExpandHome("~/x", home); got != filepath.Join(home, "x") {
		t.Errorf("ExpandHome = %q", got)
	}
	if got := ExpandHome("/abs", home); got != "/abs" {
		t.Errorf("ExpandHome = %q", got)
	}
}

func TestHostCandidates(t *testing.T) {
	tests := []struct {
		system, computer string
		want             string
	}{
		{"fedora", "workstation", "fedora fedora-workstation workstation"},
		{"debian-root", "Work Station.example.org", "debian-root debian-root-work-station work-station"},
		{"fedora", "fedora", "fedora fedora-fedora"},
		{"windows", "", "windows"},
		{"windows", "---", "windows"},
		{"fedora", strings.Repeat("x", 60), "fedora " + strings.Repeat("x", 60)},
	}
	for _, tt := range tests {
		if got := strings.Join(hostCandidates(tt.system, tt.computer), " "); got != tt.want {
			t.Errorf("hostCandidates(%q, %q) = %q, want %q", tt.system, tt.computer, got, tt.want)
		}
	}
}
