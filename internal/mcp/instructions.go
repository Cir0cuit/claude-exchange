package mcp

import (
	"fmt"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/remote"
)

// Instructions is the initialize instructions text: what the exchange is,
// which host this is, and when to use which tool, most important first.
// env may be nil when the configuration could not be loaded (loadErr).
func Instructions(env *core.Env, loadErr error) string {
	var b strings.Builder
	b.WriteString("claude-exchange connects the Claude Code installs of one person through an exchange: a folder that every install can reach. Each install is a host: an operating system on a multiboot computer, or another computer.")
	switch {
	case env == nil:
		fmt.Fprintf(&b, " cx could not load its configuration (%v); the exchange tools will fail until that is fixed (run cx doctor).", loadErr)
	case env.RequireShare() != nil:
		fmt.Fprintf(&b, " This session runs on host %q. The exchange is not available right now (%s): tell the user once and carry on without the exchange tools.", env.Host, core.ShareReason(env.RequireShare()))
	default:
		fmt.Fprintf(&b, " This session runs on host %q; the exchange is at %s.", env.Host, env.ShareRoot)
		if others, err := env.OtherHosts(); err == nil && len(others) > 0 {
			var names []string
			for _, h := range others {
				names = append(names, h.Host)
			}
			fmt.Fprintf(&b, " Other hosts: %s.", strings.Join(names, ", "))
		}
		if s := remote.Summary(env); s != "" {
			b.WriteString(" " + s)
			if env.HasRemote() {
				b.WriteString(" What you save here reaches the hosts on other computers with the next sync (every 15 minutes, and at session start and end); call exchange_sync when they need it now.")
			}
		}
	}
	b.WriteString(`
- Before building a script, tool or fix that may already exist on another host, check exchange_tools and exchange_search (transcripts, history, memory and tools of every host). Never mount or read another operating system's own partition for this: everything shared is on the exchange.
- Save every reusable tool or script you create with exchange_tool_save (its files, how to run it, dependencies), so the other hosts can use it.
- Save facts that hold on every host (the user's preferences, lessons learned) with exchange_remember. Facts about the hardware hold only for the hosts on that same computer: share them only when it has more than one host, and name the computer in the note. Keep facts about this host only in your normal memory.
- Config differences between the hosts (CLAUDE.md sections, settings, skills, plugins, MCP servers) are sorted by cx itself: exchange_diff lists only the real choices, then one line of information and a count of what it left out. Review them with the skill /exchange: prepare a recommendation for each, ask the user once in groups, apply only what the user approved, and record all choices in one exchange_decide call. Never ask about items one by one. What the user leaves unanswered stays undecided: record it as later, never as declined. Installing a skill, plugin or MCP server found on another host still goes through the user's own install rules, where there are any (in CLAUDE.md, for example). Memory notes of other hosts (exchange_diff kind=memory) are sorted and saved by you, without questions to the user.
- Handoffs: exchange_handoff passes a task brief to a session on another host, and lists, shows and closes those addressed here.
- Inbox: exchange_inbox drops files for another host and lists what arrived for this one.
- exchange_status gives the overview; exchange_sessions and exchange_transcript read earlier sessions of any host.`)
	return b.String()
}
