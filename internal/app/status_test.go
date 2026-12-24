package app

import (
	"path/filepath"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/items"
)

// The status line counts what is to review, and next to it what is only
// information and what claude-exchange left out.
func TestStatusReviewLine(t *testing.T) {
	for _, tc := range []struct {
		sum  items.Summary
		want string
	}{
		{items.Summary{}, "To review: nothing."},
		{items.Summary{Ask: map[string]int{"claude_md": 2, "setting": 1}, Total: 3, Info: 7, Hidden: 38, Hosts: []string{"fedora", "windows"}},
			"To review: 3 (2 CLAUDE.md rules, 1 setting; from fedora, windows). For information: 7. Hidden: 38. Review with /claude-exchange."},
		{items.Summary{Ask: map[string]int{"mcp": 1}, Total: 1, Hosts: []string{"fedora"}},
			"To review: 1 (1 MCP server; from fedora). Review with /claude-exchange."},
		{items.Summary{Info: 2, Hidden: 5}, "To review: nothing. For information: 2. Hidden: 5."},
		{items.Summary{Later: 1, Hidden: 5}, "To review: nothing. Left for later: 1. Hidden: 5. Review with /claude-exchange."},
	} {
		if got := reviewLine(tc.sum); got != tc.want {
			t.Errorf("reviewLine(%+v)\n got %q\nwant %q", tc.sum, got, tc.want)
		}
	}

	f := newFixture(t, true)
	f.otherHost("windows")
	// The fixture plays a Linux host, whatever OS the test runs on: seen
	// from Windows, the permissions of a Windows host are information.
	status := func() string {
		t.Helper()
		env := f.env()
		env.OS = "linux"
		out, err := Call(env, "status", nil)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	wantContains(t, status(), "To review: nothing.\n")
	write(t, filepath.Join(f.share, core.SharedFile), `{"blocked": ["suspect"], "skip": ["addon/copies", 3]}`)
	wantContains(t, status(), core.SharedFile+` has entries that are ignored: "skip" is not a list of texts; fix the file.`)
	write(t, filepath.Join(f.share, core.SharedFile), `{"blocked": ["suspect"], "skip": ["addon/copies", "logs-*"]}`)
	wantContains(t, status(), "Also not mirrored, from exchange.json: addon/copies, logs-*.\n")

	win := filepath.Join(f.share, "hosts", "windows", "claude")
	write(t, filepath.Join(f.claude, "settings.json"), `{"model": "opus"}`)
	write(t, filepath.Join(win, "CLAUDE.md"), "# Paint rules\n\nnever paint the back\n\n# Code comments\n\nfull sentences\n")
	write(t, filepath.Join(win, "settings.json"), `{"model": "sonnet", "theme": "dark", "permissions": {"allow": ["PowerShell(Get-ChildItem:*)"]}}`)
	write(t, filepath.Join(win, "skills", "suspect-x", "SKILL.md"), "---\nname: x\n---\n")
	wantContains(t, status(),
		"To review: 3 (2 CLAUDE.md rules, 1 setting; from windows). For information: 1. Hidden: 2. Review with /claude-exchange.\n")

	// A local settings file that cannot be read is said, not counted as nothing.
	write(t, filepath.Join(f.claude, "settings.json"), "{")
	wantContains(t, status(), "To review: cannot be computed (")
}
