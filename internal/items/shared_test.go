package items

import (
	"path/filepath"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// reload writes exchange.json and starts a new run.
func (w *world) reload(content string) {
	w.t.Helper()
	writeFile(w.t, filepath.Join(w.share, core.SharedFile), content)
	env, err := core.Load()
	if err != nil {
		w.t.Fatal(err)
	}
	env.OS = w.env.OS
	w.env = env
}

func TestToolSections(t *testing.T) {
	w := newWorld(t)
	w.mirror("windows", "CLAUDE.md", "# Graphify\n\nBuilt in.\n\n## Map Maker (mandatory)\n\nWritten by a tool.\n\n## Map Maker notes\n\nMine.\n")
	w.want("claude_md:map-maker", "ask text_new")
	w.reload(`{"tool_sections": ["## map maker"]}`)
	w.want("claude_md:map-maker", "hidden made_by_tool")
	w.want("claude_md:graphify", "hidden made_by_tool")
	w.want("claude_md:map-maker-notes", "ask text_new")
}

// Nothing is blocked without exchange.json or with a broken one, and what
// was noted as seen while it was blocked is a choice again once it is not:
// also when an earlier claude-exchange, with a list of its own, wrote that mark.
func TestBlockedComesFromTheExchange(t *testing.T) {
	w := newWorld(t)
	w.skill("windows", "suspect-x", "Helps.", nil)
	w.skill("windows", "helper", "Helps too.", nil)
	w.mirror("windows", "skills/helper/SKILL.md", "---\nname: The SUSPECT\ndescription: Helps too.\n---\n")
	w.settings("windows", obj{"suspectMode": true})
	for _, id := range []string{"skill:suspect-x", "skill:helper", "setting:suspectMode"} {
		w.want(id, "info banned")
	}
	w.decideMany(nil, DecideOptions{DismissInfo: true})
	w.notListed("skill:suspect-x", "skill:helper", "setting:suspectMode")
	for _, content := range []string{`{}`, `{"blocked": [`, `{"blocked": [""]}`} {
		w.reload(content)
		for _, id := range []string{"skill:suspect-x", "skill:helper", "setting:suspectMode"} {
			w.want(id, "ask new")
		}
	}
}
