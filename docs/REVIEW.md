# Comparing hosts

Run `/claude-exchange` in Claude Code. Claude compares the setup of this host with the copies of your other hosts on
the exchange, prepares a recommendation for every difference that needs a choice, and asks you once. It then applies
what you approved, on this host only, and records your answers. A *host* is one Claude Code install.

Nothing is applied before you answer. No other host changes: there you run the comparison yourself.

## What is compared

- sections of the global `CLAUDE.md`, one by one
- settings in `settings.json`, one by one; `settings.local.json` is not compared
- skills, agents, commands and rule files
- plugins and marketplaces
- MCP servers
- hook scripts

What belongs together is one item: a skill with the hooks, agents and status line that run its files, a plugin with
the setting that switches it on and its marketplace. Several hosts that have the same thing are one item too, also when
their versions of it differ: the item then shows how.

This is how the list looks in the terminal (`claude-exchange diff`), without its last line:

```
4 to review on fedora (from windows). Nothing is applied until the user agrees. Each line: id — what it is [source; notes].

CLAUDE.md rules (1)
- claude_md:rule-of-alex — new section "Rule of alex" [windows; close to your section "Rule of sam"]
Settings (1)
- setting:env.EDITOR — new setting env.EDITOR = "vim" [windows]
Skills (1)
- skill:pdf-tools — new skill pdf-tools: Work with PDF files [windows]
MCP servers (1)
- mcp:weather — new MCP server weather [windows]

3 hidden (3 nothing to merge): show with --show all.
```

## What you are asked about

- **Missing here**: anything that another host has, this one does not, and that can work here.
- **Text that differs**: a `CLAUDE.md` section or a rule file that says something else on the other host. When both
  were the same before and only this host changed it, you are not asked.
- **Lists that would grow**: a list in the settings, for example `deniedMcpServers`, that has more entries on another
  host. Only the missing entries are offered; nothing that is here is removed or put in another order.
- **Removed on another host**: a setting, a `CLAUDE.md` section or a rule file that was the same on both hosts, that the
  other host has no longer, and that is still here unchanged. You choose whether it is removed here too. The item names
  the hosts that still have it.

  ```
  - setting:env.EDITOR — setting env.EDITOR = "vim": removed on windows since both were the same; this host still has it [windows]
  ```

A section or rule file that only has another heading or name there is not a removal. Nothing is reported as removed
while the copy of the other host is incomplete or cannot be read.

Notes behind an item help to decide: a section here says nearly the same, the text names paths or programs of another
operating system, a skill has its own installer, a path that an MCP server needs is not here.

## What you are only told

One line *For information* names what needs no choice:

- made for another operating system only
- a skill that needs a folder which is not on this host
- a skill of which another host has a newer version; it is updated with its own installer
- a skill that a plugin here already provides
- something that is here in its own version and has changed on another host since both were the same
- a setting that every host keeps for itself, such as the status line, when a host with the same operating system has it
  and this one has none
- a skill, agent, command, hook script, plugin, marketplace or MCP server that both hosts had and the other one removed
- something you declined before and that has changed since; a text is asked again instead
- a marketplace that another host knows, when no plugin from it is offered
- a hook from a host with another operating system, when nothing in it shows where it runs
- something blocked in `exchange.json`

## What is left out, and why

These are only counted. `claude-exchange diff --show all` lists every one with its reason.

- **Other versions of things that already work here.** When a skill, setting, MCP server or hook is here in another
  version, this host keeps its own.
- **Specific to one host**: the status line, the permissions, the update channel, hooks written for another operating
  system, and MCP servers and plugins of a project folder that is not here.
- **Nothing to merge**: plugins that are switched off on the other host, backup copies, what a tool writes itself,
  lists whose entries are all here, and what you declined before.

## How you answer

A short list is asked in Claude Code, with one question per kind. A longer one, more than four kinds or more than
three items of a kind, opens as [a page in the browser](#the-local-page).

- **Merge**, *Bring here* in Claude Code: Claude brings the item to this host.
- **Adapt**: the same, in a text that Claude changed to fit this host. You see the text before you answer.
- **Decline**: it stays out. It is not offered again as long as it does not change.
- **Later**: undecided. It stays on the list.

For an item that another host removed, the answers are **Remove here**, **Keep** and **Later**. Claude removes it after
your answer; claude-exchange itself removes nothing. What you keep is not asked again, unless both hosts have it once
more and one of them removes it again.

An item without an answer counts as Later, never as Decline.

Your own rules for installing skills, plugins and MCP servers, for example in `CLAUDE.md`, still hold for what you
approve. MCP servers are added with the `claude` command and are there in the next session.

When hosts have different versions of an item, it is one question. The list shows how they differ:

```
- claude_md:style — new section "Style" [linux-pc; laptop has another version]
    laptop (+) next to linux-pc (-):
    - Use tabs.
    + Use four spaces.
```

You choose which version comes here, and the others are settled with that. Decline declines them all. Your answer
does not cover a version that you did not see or that changes later.

To see what you declined or left for later, and to put an item back on the list:

```bash
claude-exchange diff --include-decided
claude-exchange decide --later mcp:weather
```

or ask Claude: *What did I decline? Put the MCP server weather back.* What you merged and is now the same on both hosts
is not listed.

## Memory notes

The memory that Claude Code keeps for each project is not a question for you. Claude reads the new notes of the other
hosts and saves those that hold everywhere, such as your preferences, to the shared notes. It names them at the end,
and you can have any of them removed: *Forget the shared note metric-units.* Notes that belong to one project are left
where they are.

## The local page

`claude-exchange review` shows all items on one page, with the full texts and differences, Claude's recommendation,
and the answers Merge, Adapt, Decline and Later. An item with several versions has one Merge for each. What another
host removed stands in groups of its own. No answer is
selected beforehand; *As recommended* takes the recommendations of a group or of the whole page.

- The page comes from your own computer, at `127.0.0.1` and an address with a random part. It loads nothing from the
  internet.
- It stays open for 60 minutes at most, or until you press Send. Without an answer nothing is recorded.
- It changes nothing itself. It records what you declined or left for later, and Claude applies the rest.
- Values that look like keys or passwords are hidden.
- When sending fails, the page shows your answers as a text that you can paste to Claude.

Without a graphical session Claude asks in the terminal.

## Conflicts

Setups are never merged by themselves, so they cannot conflict. Shared notes, tools, handoffs and inbox files can,
when the exchange is synced with a server: two hosts change the same file before either of them has synced.

The later change is then used on every host. The other version is kept in `.conflicts/` on the exchange, under the
same path with a name and its time (UTC) at the end:

```
.conflicts/memory/metric-units.md.server.20261224-223612
```

The name is `server` when this version came from another computer, otherwise the host whose sync found the conflict.
`claude-exchange status` and the start of the next session mention it.

Say `/claude-exchange status`, and Claude reads both versions, puts together what is missing, and deletes the copy. By
hand: edit the file in place and delete the copy in `.conflicts/`. The next sync deletes it on every host.

## Settings for the comparison

In [exchange.json](COMMANDS.md#exchangejson), a file at the top of the exchange that holds for every host, `blocked`
names plugins, marketplaces, skills and settings that are never offered, and `tool_sections` names `CLAUDE.md` sections
that a tool writes and that are not compared.
