package items

import (
	"path/filepath"
	"strings"
	"testing"
)

// What an install of claude-exchange made on another host is never offered,
// under the present names and the former ones. Something else with such a name
// is an item like any other.
func TestOwnThingsAreToldFromForeignOnes(t *testing.T) {
	const own = "---\nname: exchange\n---\nRun ~/.local/share/claude-exchange/cx.\n"
	for name, tc := range map[string]struct {
		server, skill, hook string
		class               string
	}{
		"ours": {
			`{"command": "/home/u/.local/share/claude-exchange/claude-exchange", "args": ["mcp"]}`, own,
			`/home/u/.local/share/claude-exchange/claude-exchange hook session-start`, ClassToolInjected,
		},
		"another program's": {
			`{"command": "npx", "args": ["exchange-mail"]}`, "---\nname: exchange\n---\nRead mail.\n",
			`claude-exchange-notify hook session-start`, "",
		},
	} {
		for _, id := range []string{"exchange", "claude-exchange"} {
			f := newFixture(t)
			writeFile(t, f.env.ClaudeJSON, `{}`)
			writeFile(t, filepath.Join(f.share, "hosts", "windows", "claude.json"), `{"mcpServers": {"`+id+`": `+tc.server+`}}`)
			f.mirror("windows", "skills/"+id+"/SKILL.md", tc.skill)
			f.mirror("windows", "settings.json", `{"hooks": {"SessionStart": [{"hooks": [{"type": "command", "command": "`+tc.hook+`"}]}]}}`)
			seen := 0
			for _, it := range f.diff(Filter{}) {
				if it.ID != "mcp:"+id && it.ID != "skill:"+id && !strings.HasPrefix(it.ID, "setting:hooks.") {
					continue
				}
				seen++
				if own := it.Class == ClassToolInjected; own != (tc.class == ClassToolInjected) || own != (disp(it) == "hidden made_by_tool") {
					t.Errorf("%s: %s is class %s, %s", name, it.ID, it.Class, disp(it))
				}
			}
			if seen != 3 {
				t.Errorf("%s %s: %d items, want 3", name, id, seen)
			}
		}
	}
}
