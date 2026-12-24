package mirror

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// A cloned repository can hold links to any file of the user.
func TestProjectLinks(t *testing.T) {
	f := newFixture(t)
	home := filepath.Join(f.root, "home")
	repo := filepath.Join(home, "src", "repo")
	write(t, filepath.Join(home, ".claude", ".credentials.json"), "SECRET token")
	write(t, filepath.Join(home, ".ssh", "id_ed25519"), "SECRET key")
	write(t, filepath.Join(home, "dotfiles", "rules.md"), "my rules")
	write(t, filepath.Join(repo, ".env"), "SECRET env")
	write(t, filepath.Join(repo, "private", "x.md"), "SECRET folder")
	write(t, filepath.Join(repo, "AGENTS.md"), "agents")
	write(t, filepath.Join(repo, ".agents", "skills", "s", "SKILL.md"), "a skill")
	mkdir(t, filepath.Join(repo, ".claude"))
	symlink(t, "../../.claude/.credentials.json", filepath.Join(repo, ".mcp.json"))
	symlink(t, "../.env", filepath.Join(repo, ".claude", "settings.json"))
	symlink(t, "../../../.ssh", filepath.Join(repo, ".claude", "rules"))
	symlink(t, "../private", filepath.Join(repo, ".claude", "commands"))
	symlink(t, "../.agents/skills", filepath.Join(repo, ".claude", "skills"))
	symlink(t, "AGENTS.md", filepath.Join(repo, "CLAUDE.md"))
	symlink(t, filepath.Join(home, "dotfiles", "rules.md"), filepath.Join(repo, "CLAUDE.local.md"))
	config, _ := json.Marshal(map[string]any{"projects": map[string]any{filepath.ToSlash(repo): map[string]any{}}})
	write(t, f.claudeJSON, string(config))
	rep := f.run(t, Options{})

	got := map[string]string{}
	top := f.mirrored("project-files/" + core.Slug(filepath.ToSlash(repo)))
	filepath.WalkDir(top, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(top, p)
			got[filepath.ToSlash(rel)] = read(t, p)
		}
		return nil
	})
	want := map[string]string{"CLAUDE.md": "agents", "CLAUDE.local.md": "my rules", ".claude/skills/s/SKILL.md": "a skill"}
	for p, text := range want {
		if got[p] != text {
			t.Errorf("%s = %q, want %q", p, got[p], text)
		}
		delete(got, p)
	}
	for p, text := range got {
		t.Errorf("%s was copied: %q", p, text)
	}
	if n := strings.Count(details(rep), "it is a link to"); n != 4 {
		t.Errorf("%d links reported, want 4: %s", n, details(rep))
	}
}
