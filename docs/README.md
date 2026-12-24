# claude-exchange

claude-exchange connects the Claude Code installs of several operating
systems on one computer through a small NTFS partition labelled `SHARED`
that every OS can mount. Each OS mirrors its Claude data there. A session on
any OS can then:

- search the transcripts, history and memories of every OS,
- review how its setup (CLAUDE.md, settings, skills, agents, plugins, MCP
  servers, hooks) differs from another OS's: cx sorts the differences, lists
  only the real choices, and you answer once, in one grouped prompt or on
  one local page; nothing is merged without your approval,
- use a shared memory bank and a registry of reusable tools,
- leave a handoff for work that has to continue on another OS,
- drop files in another OS's inbox.

Nothing ever writes to another OS's own partition, and nothing is merged
without your approval. What you leave unanswered in a review stays
undecided; it is never taken as a no. To install it on an OS, point a Claude
Code session at `INSTALL.md` in this folder.

## Layout of the partition

```
claude-exchange/
  .cx-root                 marks this folder as the exchange
  INSTALL.md README.md
  bin/                     cx for Linux and Windows, and VERSION
  skill/exchange/          the /exchange skill
  src/                     the source code
  hosts/<host>/            one mirror per OS (only that OS writes there)
     host.json             OS, user, cx version, last sync
     claude/               the Claude config folder, minus secrets and caches
     claude.json           MCP servers and project settings from .claude.json
     project-files/        CLAUDE.md and .claude settings of known projects
     scratch/              scripts, notes and results from session scratch folders (an archive)
     state/                review decisions and what was announced
  memory/                  shared memory bank, indexed in MEMORY.md
  tools/                   shared tools, one folder each, indexed in INDEX.md
  handoffs/                task briefs for another OS
  inbox/<host>/            files waiting for that OS
```

A host is one OS install, or a second user on it: for example `fedora`,
`windows`, `debian`, `debian-root`.

## How the pieces fit

`cx` is one program with no background service:

- **Session hooks.** When a Claude Code session starts, the SessionStart hook
  prints a short block into the session: where the share is, the shared
  memory index, and once per change a line about what is new from other OSes
  (items to review, tools, memories, handoffs, inbox entries). It then starts
  a sync in the background, unless one ran in the last two minutes. The
  SessionEnd hook starts another sync.
- **Scheduler.** A systemd user timer (Linux) or a scheduled task (Windows,
  also on battery) syncs every 15 minutes; on Linux a last sync runs at
  logout.
- **Sync.** Copies only what changed since the last run, appends to growing
  transcripts instead of copying them again, and skips login tokens, account
  data, caches and keys. A run with nothing to do takes milliseconds and
  writes nothing. Once a day, and after the share was restored from an older
  image, it compares every file against the share and repairs what is
  missing. It refuses to write into another OS's folder when the host name
  is misconfigured.
- **MCP server.** `cx mcp` gives the session the `exchange_*` tools. It
  waits on its input and uses no CPU while idle.
- **Skill.** `/exchange` is the procedure a session follows to review
  differences in one grouped prompt, find earlier work, save tools, and
  handle handoffs and the inbox.
- **Review page.** `cx review` shows a longer review on one local page in
  the browser: every item with the answers Merge, Adapt, Decline and Later,
  and one Send button. It runs only while it waits for that one answer (20
  minutes by default), listens on this computer only, and applies nothing
  itself.
- **Self-update.** When `bin/VERSION` on the share changes, the next session
  start copies the new binary and skill to this OS. A skill that differs
  from the share's is also put right at every session start and sync.

## What a review shows, and what cx leaves out

`cx diff` (the tool `exchange_diff`) sorts every difference before it lists
anything:

- **To review**: real choices. Something another OS has and this one lacks,
  and that can work here; a CLAUDE.md section or rule file that is new or
  differs; new entries for a list setting (only the missing entries are
  offered, nothing here is removed). The same item on several OSes is listed
  once. What only makes sense together is one item: a skill with its hooks,
  a plugin with the setting that switches it on.
- **For information**: one line, no decision. For example a skill made for
  Windows only, a skill that needs a folder this OS does not have, a newer
  version of a skill on another OS.
- **Hidden**: counted in one line, listed with `--show all`. There are three
  groups:
  - other-OS variants of things that already work here (what exists on this
    OS is never offered for replacement),
  - OS-specific things (the status line, permissions, hooks and hook
    scripts that run programs of another OS, servers of a project folder
    that is not here),
  - nothing to merge (a plugin that is switched off there and not installed
    here, a backup copy, a list with no new entry).

cx never records a "no" by itself: the rules decide again at every run, and
`cx diff --show all` gives the reason for each line it left out. What you
declined, and information that was noted as seen, is listed with
`cx diff --include-decided`; `cx decide ITEM later` puts an item back on
the list.

In a review, only a clear no declines an item. An item left unticked or
unanswered stays undecided and is recorded as "later": it stays on the list,
and it is not announced again at session start.

Memory notes of the other OSes are not part of the question to you. The
session sorts them itself (`cx diff --kind memory`), saves what holds on
every OS to the shared memory bank and tells you what it saved.

## Commands

Arguments are written `--key value`; repeat a key or use commas for lists;
`--json '{…}'` passes all arguments at once.

| Command | What it does |
|---|---|
| `cx status` | hosts, last sync, free space, what is to review, handoffs, inbox |
| `cx sync [--verify]` | mirror this OS now |
| `cx diff [--kind K] [--host H] [--show all] [ITEM]` | what is to review, sorted by cx; with an item id, that item in full |
| `cx diff --include-decided` | the same, with what was decided or noted as seen before |
| `cx diff --kind memory [--page N]` | memory notes of other OSes that are still to sort |
| `cx decide --merged ID,… --declined ID,… [--later ID,…]` | record a whole review at once |
| `cx decide ITEM merged\|declined\|later` | record one item |
| `cx review [--notes FILE] [--timeout 60m]` | one local page to answer a review; it stays open 60 minutes |
| `cx search --query TEXT` | search transcripts, history, memory, tools |
| `cx sessions [--host H]` | list sessions, newest first |
| `cx transcript --host H --session ID` | read a session as text |
| `cx remember --name N …` | save to the shared memory bank (`--forget N`) |
| `cx tools [--query Q]` | list shared tools |
| `cx tool-save --name N …` | save a tool for every OS |
| `cx handoff --action A` | create, list, show or close handoffs |
| `cx inbox --action A` | list, put or remove inbox files |
| `cx doctor` | check the install and say how to fix problems |
| `cx install`, `cx uninstall` | set up or remove this OS |
| `cx version` | print the version |

`cx review` ends with code 0 when you answered or there was nothing to
review, 3 when no answer came in time, 4 when there is no graphical session
to show the page in, and 1 on an error.

The installed program is `~/.local/share/claude-exchange/cx` on Linux and
`%LOCALAPPDATA%\claude-exchange\cx.exe` on Windows.

## Rebuilding from source

The source in `src/` needs Go 1.27 or newer and nothing else (standard
library only, no cgo). On Linux:

```
cp -r <share>/src ~/claude-exchange && cd ~/claude-exchange
./build.sh                    # builds dist/ for Linux and Windows
./build.sh deploy <share>     # copies bin, skill, docs and src to the share
```

`./build.sh 1.2.3` sets the version; the default is `1.4.0-dev.<date and time>`.
`deploy` refuses a folder without `.cx-root`. It writes `bin/VERSION` last,
after the binaries and the skill, so no OS updates itself to a half-copied
version. After a deploy, every OS updates itself at its next session start.
