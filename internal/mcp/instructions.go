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
	b.WriteString("claude-exchange connects the Claude Code installs of this user through an exchange: a folder that every install can reach. Each install is a host: an operating system on a multiboot computer, or another computer.")
	switch {
	case env == nil:
		fmt.Fprintf(&b, " claude-exchange could not load its configuration (%v); the tools of this server will fail until that is fixed (run claude-exchange doctor).", loadErr)
	case env.RequireShare() != nil:
		fmt.Fprintf(&b, " This session runs on host %q. The exchange is not available right now (%s): tell the user once and carry on without the tools of this server.", env.Host, core.ShareReason(env.RequireShare()))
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
				b.WriteString(" What you save here reaches the hosts on other computers with the next sync (every 15 minutes, and at session start and end); call the sync tool when they need it now.")
			}
		}
	}
	b.WriteString(`
- Before building a script, tool or fix that may already exist on another host, check the tools tool and the search tool (transcripts, history, memory and tools of every host). Never mount or read another operating system's own partition for this: everything shared is on the exchange.
- Save every reusable tool or script you create with the tool_save tool (its files, how to run it, dependencies), so the other hosts can use it.
- Save facts that hold on every host (the user's preferences, lessons learned) with the remember tool. Facts about the hardware hold only for the hosts on that same computer: share them only when it has more than one host, and name the computer in the note. Keep facts about this host only in your normal memory.
- Config differences between the hosts (CLAUDE.md sections, settings, skills, plugins, MCP servers) are sorted by claude-exchange itself: the diff tool lists only the real choices, then one line of information and a count of what it left out. Review them with the skill /claude-exchange: prepare a recommendation for each, ask the user once in groups, apply only what the user approved, and record all choices in one decide call. Never ask about items one by one. What the user leaves unanswered stays undecided: record it as later, never as declined. Installing a skill, plugin or MCP server found on another host still goes through the user's own install rules, where there are any (in CLAUDE.md, for example). Memory notes of other hosts (diff kind=memory) are sorted and saved by you, without questions to the user.
- Handoffs: the handoff tool passes a task brief to a session on another host, and lists, shows and closes those addressed here.
- Inbox: the inbox tool drops files for another host and lists what arrived for this one.
- The status tool gives the overview; the sessions and transcript tools read earlier sessions of any host.`)
	return b.String()
}
