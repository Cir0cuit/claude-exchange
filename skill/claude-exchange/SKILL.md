---
name: claude-exchange
description: Exchange Claude Code setup and work between the user's hosts (several computers, several operating systems on one computer, or both) through a shared folder. Use to review what other hosts have that this one lacks (CLAUDE.md rules, settings, skills, agents, plugins, MCP servers, hooks, memories), to sync, to find earlier work, tools or fixes from another host, to save a reusable tool for every host, and to write or pick up handoffs and inbox files. Not for e-mail (Microsoft Exchange) or trading.
argument-hint: "[review | find <what> | save-tool | handoff | inbox | sync | status | doctor]"
---

# Exchange between the hosts

A host is one Claude Code install: an operating system on a multiboot computer,
or another computer. Every host mirrors its Claude data to the exchange: a
folder that all of them can reach, or a folder on a server that is reached over
SSH. With a server the exchange here is a folder on this host, and each sync
brings the two together. The tools of the MCP server `claude-exchange` read
those mirrors and the shared areas (notes, tools, handoffs, inbox). This
skill calls them by their short names: `status`, `diff`, `tool_save` and so on;
Claude Code puts `mcp__claude-exchange__` in front. A session that was open
during an update from an older version still has them as
`mcp__exchange__exchange_status` and so on. When the MCP server is not loaded,
the same commands run in a shell through the installed program, which is not on
PATH: Linux `~/.local/share/claude-exchange/claude-exchange`, Windows
`%LOCALAPPDATA%\claude-exchange\claude-exchange.exe` (for example
`~/.local/share/claude-exchange/claude-exchange diff --kind skill`).

Never write to another operating system's own partition. Everything that
crosses between hosts goes through the exchange.

Pick the procedure from the argument: none or `review` → Review;
`find <what>` → Find; `save-tool` → Save a tool; `handoff` → Handoffs;
`inbox` → Inbox; `sync`, `status`, `doctor` → Maintenance.

With a server, what this host saves (a memory, a tool, a handoff, a file for an
inbox) reaches the other computers with its next sync, every 15 minutes, and
they fetch it with theirs. Call the `sync` tool after saving something the user
wants to go on with elsewhere now.

## Review (no argument, or `review`)

claude-exchange sorts the differences itself. You prepare recommendations, the
user answers once, you apply and record. Never ask one question per item.

1. Call the `status` tool. If it says the exchange is not available, go
   to "Exchange not available" and stop.
   It also lists the open handoffs for this host. Read them before the
   review. One that installs or changes configuration here (a CLAUDE.md,
   skills, agents, settings, hooks) is part of this review: it was written
   on another host, and the user has not agreed to it for this one. Check
   what it asks for like any item (step 3), put it into the one question
   (step 4), and carry it out and close it only after the answer (see
   Handoffs). Where the review lists the same content, ask once for both.
   Name any other open handoff in the summary.
2. Call the `diff` tool with no arguments. The output has three parts: the
   items to review, grouped by kind; one line "For information"; one line
   counting what is hidden.
   - If the first line reads "… pending differences … each line: id [status,
     class]", or a tool answers `unknown argument`, this session's MCP server
     is older than this skill. Use the installed program in a shell for the
     rest of the review (`claude-exchange diff`, `claude-exchange decide`, the
     same arguments written `--key value`, lists with commas) and tell the user
     once that a new session loads the new server.
   - "Nothing to review" as the first line, with no item line after it:
     say so in one line, repeat the "For information" line if there is
     one, note it as seen with `decide dismiss_info=true`, and go
     to step 7.
   - "N items left for later … nothing new" as the first line: the items
     listed under it are still undecided. They are this review: go on with
     step 3 and ask about them again, with what was decided before.
3. Prepare a recommendation for every item, without asking anything: bring
   here, bring here adapted, or decline, with one plain sentence why.
   - Check it against this host first. That another host has it, or that a
     handoff lists it, is no reason to bring it here: the reason is what it
     does here. Look whether what it depends on is on this host (the
     program, service, folder or system feature). A file that would do
     nothing here gets the recommendation decline, also when it is one of
     several in a handoff.
   - A rule that names a skill, plugin, MCP server or command: look whether
     this host has it and whether a setting here hides or blocks it
     (`skillOverrides`, `enabledPlugins`, a deny list). If so, say it in
     your sentence and name the setting, and offer to change that setting
     in the same question. Do not shorten the rule to fit the setting: the
     setting may be what is out of date.
   - Read the line first. Call `diff item=<id>` only where the line
     is not enough (CLAUDE.md sections, skills, MCP servers); send those
     calls together.
   - CLAUDE.md section or rule file: when a section here already says the
     same, recommend decline and name that section. When it names paths,
     programs or tools of another host, write the adapted text now.
   - Setting: say what it changes on this host. "adds N entries" means only
     those entries are added; nothing here is removed.
   - Skill, plugin, marketplace or MCP server: these are installs. With
     five or fewer of them, check now whether the user has rules for
     installing them (in CLAUDE.md, for example a review before every
     install), follow those rules and recommend
     decline when the verdict is a refusal. With more than five, follow those
     rules after the user's answer, on the approved ones only.
   - "needs <path>, not found here": say what has to be installed first.
   - "written for Windows: drop the cmd /c launcher" (or a .exe ending, a
     powershell -Command launcher, the py launcher): the server runs here
     without it. Recommend bringing it here adapted and write the adapted
     definition now.
   - "names paths or programs of another OS" on a skill, agent, command or
     hook script: read it, and say in your sentence what has to be adapted
     for it to work here. If nothing in it can work here, recommend
     decline.
   - An item that "comes with" hooks, agents or a status line is one
     decision. Say what comes with it. When a part is marked "this host has
     its own" (a status line, for example), read the skill's installer and
     say in your sentence what happens to the one here: kept, wrapped or
     replaced. If you cannot tell, recommend later.
   - "removed on <host> since both were the same; this host still has it":
     the question is the other way round, whether to remove it here too.
     Look for the reason: `search` for its name in the sessions of that
     host, and other items of this review that go with it (a new rule that
     needs the setting gone). Recommend removing it when the reason holds
     here, else keeping it. If you find no reason, say so and recommend
     later. When the item names hosts that still have it, tell the user.
   - "has another version": hosts have different versions of the item, and the
     lines under it show how they differ. It is one question: say in your
     sentence what the difference is, and which version you recommend for this
     host. The answer covers every version that was shown.
   - "left for later" or "changed since": say what was decided before.
4. Ask the user ONCE. Only a clear no is a decline. An item the user leaves
   unticked or does not answer is undecided: record it as later, never as
   declined. Say so in the prompt, in one sentence.
   - At most four kinds, and at most three items in each: show the list
     (numbered, grouped by kind, one line per item with your
     recommendation). For every item you adapted, show the adapted text
     under the list (or only the lines you changed) and write "(adapted)"
     in its option label; the user can ask for it as it is in the free-text
     answer. Then make ONE AskUserQuestion call with one question per
     kind.
     - A kind with two or three items is a multi-select question. It has
       one option per item (label: its short name, with "(recommended)"
       where you recommend bringing it here; description: your sentence)
       and a last option "Decline the ones I left unticked". Say in the
       question: tick what to bring here; what stays unticked stays
       undecided and is on the list again at the next review, unless the
       last option is ticked.
     - A kind with one item is a question with the options Bring here
       ("Bring here adapted" when you prepared an adapted text), Decline,
       Later.
     - An item that another host removed has the option label "Remove
       <name> here", and the last option of its question then says "Decline
       (for a removal: keep) the ones I left unticked". Alone in its
       question it has the options Remove here, Keep, Later.
     - An item with several versions stays one option: put the host of the
       version you recommend in its label ("<name>, from <host>"), and how the
       others differ in its description; the user can ask for another one in
       the free-text answer. Alone in its question it has one option Bring
       here for each version (at most two; name the rest in the question),
       then Decline and Later.
     - A handoff that changes configuration counts as one more kind: a
       question with one option for each thing it would do here.
   - More than that: write a notes file in the session's scratch folder,
     `{"<id>": {"note": "<your sentence>", "suggest": "merge" |
     "merge@<host>" | "adapt" | "decline" | "later", "adapted": "<the exact
     adapted text, only when you adapted it>"}}` (`adapt` needs the adapted
     text; `merge@<host>` recommends the version of that host), and run
     `claude-exchange review --notes <file>` in a shell as a background command (Linux
     `~/.local/share/claude-exchange/claude-exchange`, Windows
     `%LOCALAPPDATA%\claude-exchange\claude-exchange.exe`, not
     `claude-exchangew.exe`). Its first output line is the address of the
     review page, which it also opens in the browser. The page shows every item
     with the answers Merge, Decline and Later, and Adapt where you gave an
     adapted text. An item that another host removed has the answers Remove
     here (`merge`), Keep (`decline`) and Later. An item with several
     versions shows how they differ and has one Merge for each host. What only
     a handoff asks for is not on the page: ask about that in the one AskUserQuestion call,
     after the page. Your suggestion is shown as text; nothing is selected for
     the user. An answer counts only when the user clicks it or presses "As
     recommended". The page stays open for 60 minutes. Tell the user in one
     line that the page is open, until when, and give the address. Wait for the
     command to end: what it prints is the user's answer, with a remark next to
     an approved item on how to apply it. It has already recorded what the user
     declined or left for later; an item without an answer is recorded as
     later. If it prints "Not recorded", record those ids yourself in step 6.
     Items it lists as changed while the page was open are neither approved nor
     recorded: leave them for the next review and say so in the summary.
   - The user pastes a text that starts "Review answers for": the page
     could not send it, and this text is the user's answer. Each line is
     `merge`, `adapt`, `decline` or `later` and an id; `merge@<host>` means
     the version of that host. Stop the background
     command if it still runs, treat merge and adapt as approved, record
     decline in `declined`, and `later` and every item the text does not
     name in `later`. For an item that another host removed, `merge` means
     remove it here and `decline` means keep it. Do not ask again.
   - The command ends with "No graphical session" or "No answer", or the user
     wants to answer in the terminal: stop the background `claude-exchange
     review` command first if it still runs (it then prints "No answer; nothing
     was recorded."). Show the numbered list, with the adapted texts as above,
     then make ONE AskUserQuestion call with one question per kind (at most
     four; put the smallest kinds together as "Other items") and the options
     "As recommended (bring N, decline K)", "Bring all here", "Decline all",
     "Later". Items that another host removed get a question of their own:
     "As recommended (remove N here, keep K)", "Remove all here", "Keep
     all", "Later". The user names exceptions by number in the free-text answer. What
     no answer covers is later.
   - The command ends with an error: say it in one line and ask in the
     terminal, as above.
   - The user closes the prompt without answering: record nothing and stop.
5. Apply what the user approved (see Applying), without asking again. What
   the user approved in the prompt is approved: that includes a CLAUDE.md
   section that replaces the one here, and the parts listed under "comes
   with". Ask again only when applying needs sudo or a system package.
   When an install rule refuses an approved item, do not install it: put
   it in `later` and name the verdict in the summary. Do not use `note`
   for it; a note is kept with every decision of the call.
6. Record everything in ONE call: `decide merged=[…] declined=[…] later=[…]
   dismiss_info=true`. `merged` holds what you applied, `declined` only what
   the user said no to, `later` everything else. For an item that another
   host removed, `merged` means that you removed it here too, and `declined`
   that this host keeps it. Leave out what the review page
   already recorded. One id covers every version of the item that was shown, on
   every host, and everything that comes with it (the hooks and agents of a
   skill, the setting that switches a plugin on). Name the item itself, never
   one of the ids listed under "comes with": claude-exchange does not record
   those ("Not recorded: … comes with …"). When there were several versions,
   write the one you brought here as `<id>@<host>` in `merged` (for an adapted
   text, the host whose version you adapted): the others are settled with it.
   In `declined` and `later` write the plain id, which covers them all. A
   version that was not shown is asked at the next review. If the call answers
   "Not recorded as merged for every host", entries of a list are still missing
   here: add them and record the item again, or leave it as later.
   `dismiss_info` notes the "For information" items as seen. It is a mark, not
   a decision: they are mentioned again when they change, and listed when they
   become a choice.
7. Memory notes. Call `diff kind=memory` and read every page (the
   last line of a page names the next one). Do not ask the user about them.
   Choose yourself what holds on every host: the user's preferences and
   working rules, facts about servers and services that every host uses,
   lessons that do not depend on one host or one project. Facts about the
   hardware hold only for the hosts on that same computer: save them only
   when more than one host runs on it, and name the computer in the note.
   Leave out what belongs to one host or one project, what this host's
   CLAUDE.md already says, and duplicates. Read a file from the folder its group
   names when the description is not enough. Save each chosen note with
   the `remember` tool (tighten it, merge duplicates, drop details of one
   host, never copy keys or passwords). For a note in the group "Already in
   the shared notes under the same name": read the shared note first.
   Saving under that name replaces its text, so save again only when the
   other host's note adds something, merged into the shared text.
   Otherwise leave it out. Then make one call:
   `decide kind=memory merged=[<ids you saved>] rest=declined`.
   Use `rest=declined` only after you read every page; `rest=later` when
   you could not finish. With more than about 60 candidates, give this
   step to a subagent.
8. End with a short summary, at most eight lines: brought here (and what
   was adapted), declined, left for later, not installed because of an
   install rule, the "For information" line, the names of the shared
   memories saved (any of them can be removed with `remember
   forget=<name>`), and anything the user must do, for example start a new
   session for a new MCP server.

### Rules

- One prompt per review. Never one question per item, and never a second
  round to confirm an adaptation: the adapted text is part of what the user
  approves.
- Nothing is applied to this host before the user's answer, also not what a
  handoff asks for. Recording answers, sorting memory notes and saving them
  as shared notes need no approval.
- No answer is not a no. An item the user left unticked, skipped or did
  not answer is undecided and is recorded as later. `declined` is only for
  an item the user said no to: the user chose Decline, ticked "Decline the
  ones I left unticked", chose "Decline all", or chose "As recommended"
  where the option or button said that it declines the items you
  recommended declining.
- Write to the user in plain language: short sentences, the item's own name and
  what it does on this host. Do not use claude-exchange's internal words (the
  codes in an item's detail, "disposition", "class") without saying what they
  mean.
- Never ask about hidden or "for information" items, and do not list the
  hidden ones unless the user asks what was left out (`diff
  show=all`). When the user asks for one by name, show it with `item=<id>`.
- What the user approved in the prompt is approved, also when it replaces
  something here: a CLAUDE.md section that replaces the one here, and the
  parts listed under "comes with". Nothing else that exists here is ever
  replaced with another host's version, unless the user asks for that item
  by name.
- Nothing is removed here because another host removed it, until the user
  said yes to that item. claude-exchange itself removes nothing.
- When the user asks what was declined, or wants an item back:
  `diff include_decided=true` lists it, and `decide
  later=[<id>]` puts it back on the list.
- A list setting only gains the entries shown. Never remove or reorder
  entries that are here.
- Items blocked in `exchange.json` (a file on the exchange with settings for
  every host) are never offered or installed.
- The user's own rules for installing skills, plugins, marketplaces and MCP
  servers hold here too, also after approval.
- Keys and tokens are copied as they are and never printed. The list and
  the review page hide them; the detail of one item (`diff
  item=<id>`) shows a definition in full, because applying needs it. Never
  repeat a key, token or password from it in what you write to the user.

### Applying

Use the path after "Apply to:" or the command after "Apply with:" in the
item detail (`diff item=<id>`).

- **CLAUDE.md and rule files**: insert or replace only that section. Keep
  this file's heading levels and style. A new section goes where it fits by
  topic. Use your adapted text where you prepared one and the user chose
  it.
- **Settings**: copy `settings.json` to `settings.json.bak-<date>` once per
  review, then write all approved keys in one edit. Keep the key order and
  the 2-space indent. For "adds N entries", append only the entries the
  detail lists under "adds". Check that the file still parses.
- **Skill, with what comes with it**: when the detail says it ships its own
  installer, copy the skill folder from "Source:" and run that installer;
  it creates the hooks and the status line itself, so do not copy those by
  hand. Otherwise copy the folder and add the parts the detail lists,
  adapted to this host.
- **Agent, command, hook script**: copy the file from "Source:". Make a hook
  script executable on Linux.
- **Plugin, marketplace**: never edit `installed_plugins.json` or
  `known_marketplaces.json`. Use the command after "Apply with:".
- **MCP server**: never edit `.claude.json`. Adapt the definition to this
  host (program paths, launchers, data folders), then run the command after
  "Apply with:" (a project-scope server: in that project's folder).
- **An item that another host removed**, after the user's yes: remove only
  that item, at "Remove from:" or with the command after "Remove with:" in
  its detail. In `CLAUDE.md` that is the one section with its heading; in
  `settings.json` the one key (back the file up as above, and leave out an
  object that is empty afterwards). Copy a rule file or section to the
  session's scratch folder before you delete it, and name the copy in the
  summary.
- Something cannot be applied on this host: do not stop to ask. Leave it as
  later and give the reason in the summary.

## Find (`find <what>`)

Look for earlier work, a tool, a fix or a decision on any host.

1. The `search` tool with `query` (a distinctive word or phrase; `regex` for
   patterns). Start with the default areas; widen `in` with `scratch` and
   `config` when nothing is found. Use `hosts`, `project`, `since` to narrow.
2. To see what happened around a hit: the `transcript` tool with the hit's
   `host` and `session`, and either `grep` set to the search word (it also
   finds words inside tool input and output) or `from_line` set to the hit's
   line; page on with `from_line`. Add `results` true to see all tool output.
3. To browse instead: the `sessions` tool (`host`, `project`, `since`) lists
   sessions with their first prompt.
4. The `tools` tool with a query lists the shared tools; check it before
   rebuilding anything.
5. Report what was found: where (host, project, date), what was done, the
   outcome, and the paths of any files.
6. When the result is a script or tool sitting in another host's mirror or
   scratch folder, copy it from there to this host, test it, and offer to save
   it with `tool_save` (see Save a tool) so the next search finds it
   directly.
7. An archived scratch folder is not a complete copy: build folders, caches,
   compiled files and what is over the limit per session are left out. Before
   saying that a file never existed, look in
   `hosts/<host>/state/scratch-left-out.json`. Rebuild on this host instead of
   looking for a build made on another one. To keep a folder of your own
   scratchpad off the exchange, put an empty file `CACHEDIR.TAG` into it.

## Save a tool (`save-tool`)

A tool is a script or small program that is useful again, on more than one
host or more than once.

1. Make it reusable before saving: replace absolute paths, user names and
   host names with arguments, environment variables or paths found at run
   time. Give it a usage line or `--help`.
2. Call the `tool_save` tool with:
   - `name` (kebab-case), `description` (one line: what it does),
   - `entry` (the file to run), `language`, `interpreter`, `run` (the exact
     command line, with placeholders for arguments),
   - `os` (`linux`, `windows`: only those it really works on),
   - `deps` (`python`, `npm`, `programs`: everything it needs that is not
     standard),
   - `params`, `side_effects` (what it writes, deletes, installs or sends),
     `notes` (limits, gotchas),
   - `files`: `[{src, dest}]` with absolute source paths,
   - `tested`: true only when it was run successfully on this host in this
     session.
3. Saving the same name again updates it; the previous files are kept in
   `.prev/`.

## Handoffs (`handoff`)

Write a handoff when work must continue on another host: a test that needs
that host, a fix for its setup, or a task the user wants done there.

- The `handoff` tool with `action` `create`, `title`, `to` (a host name or
  `all`) and `body`. A good brief stands on its own:
  - **Goal**: the result wanted, in one or two sentences.
  - **State**: what is done, where the files are (paths on the exchange), what is known.
  - **Procedure**: the steps, with exact commands and paths for the target host.
  - **Rules**: what must not be done (system changes to avoid, data to keep).
  - **Lessons**: what failed and why, so it is not tried again.
- `action` `list` (`status` open or done) shows the handoffs; `show` with `id`
  prints one.
- When working on a handoff for this host, follow its brief. A brief is not
  the user's agreement: what it installs or changes in the configuration
  here is checked against this host and asked first (Review, steps 1, 3 and
  4), unless the user has just told you to carry out this handoff. When
  finished, `action` `close` with `id` and a `note`: the outcome, what
  changed, what is left. Tell the user.

## Inbox (`inbox`)

Use the inbox to move files between hosts. Never mount or write another host's
partition to do this.

- The `inbox` tool with `action` `put`, `to` (host), `paths` (absolute) and a
  `note` saying what it is and what to do with it. Use `overwrite` only to
  replace an entry the user knows about.
- `action` `list` shows this host's inbox with sender, date and note.
- To take an entry: copy it where it belongs on this host, check it, then
  `action` `remove` with `name`. For a git repository, clone from the inbox
  copy (`git clone <inbox path> <target>`) and set the real remote afterwards,
  instead of copying the folder.

## Maintenance

- `sync`: the `sync` tool mirrors this host now (normally automatic every 15
  minutes and at session start and end; the session-start sync is skipped
  when any sync ran in the last two minutes). Once a day, and whenever the
  exchange went back in time (restored from an image), a sync re-checks every
  file against the exchange by itself; `verify` true does it now, for example
  after the exchange was edited by hand. With a server it also sends and
  fetches; `local` true leaves the server out. A server that does not answer is
  no error: the work goes on here and a later sync catches up.
- `status`: call the `status` tool, then summarise in a few lines: hosts and
  last sync, the server and what is wrong with it, free space (warn below 1
  GB), items to review, open handoffs, inbox. When it lists files that were
  changed on two hosts, go on with Conflicts.
- `doctor`: run `claude-exchange doctor` in a shell (the local binary: Linux
  `~/.local/share/claude-exchange/claude-exchange`, Windows
  `%LOCALAPPDATA%\claude-exchange\claude-exchange.exe`). For each PROBLEM it
  prints the fix; explain it and ask before running anything that needs sudo or
  changes the system. It also tests the connection to the server.
- A problem with the server: `claude-exchange doctor` names it. A refused key
  or an unknown host key is settled by the user in a terminal (`ssh <server>`
  once by hand); never accept a host key, change `known_hosts` or
  `~/.ssh/config`, or store a password without the user's explicit agreement.
- Update claude-exchange: with uv, run `uv tool upgrade claude-exchange` and
  then `claude-exchange sync` on one host. A host that was set up without uv
  switches with `uv tool install claude-exchange` and then the same sync; its
  settings stay. To go on without uv, unpack the new release
  in a folder of its own and run `deploy` with the program in it, for example
  `./claude-exchange-linux-amd64 deploy`. Both put the release on the exchange;
  every host then updates itself at its next session start or sync. With a
  server the release goes there too.
- Stop using the server on this host: `install --remote none`. This host goes on
  with its folder or local copy, and nothing is deleted.

### Conflicts

With a server, two hosts can change the same shared file between two syncs. The
later change is then in place, and the other version is kept in `.conflicts/`
on the exchange, under the same path with a name and its time (UTC) at the end:
the name of this host when the version was written here, or `server` when it came
from another computer. Which one is not known.
The `status` tool lists both paths. For each of them:

1. Read both versions. Merge what only the other one has into the one in place:
   a memory with the `remember` tool, a shared tool with `tool_save`, any other
   file by editing it on the exchange. Ask the user only when the two
   contradict each other and the files do not say which one is right.
2. Delete the copy in `.conflicts/`. The next sync deletes it on every host.

## Exchange not available

The tools then answer with a one-line reason. Do this:

1. Tell the user in one line that the exchange is not mounted or not
   writable, with the reason given. When it says that there is no local copy
   yet, run `sync`: it fetches the exchange from the server. Then go on.
2. Look at how it is mounted, without changing anything: on Linux `findmnt`
   for the mount point and `lsblk -f` for the partitions. A folder on a
   network drive needs the server and the network; say which of them does
   not answer.
3. An NTFS partition shared with Windows: when Windows was hibernated or shut
   down with Fast Startup, the partition is marked in use and Linux refuses
   to mount it read-write. The fix is on Windows: start it and shut it down
   fully (hold Shift while choosing Shut down, or run `shutdown /s`).
4. Never force the mount: no `ntfsfix`, no `remove_hiberfile`, no `force`
   option, no `chkdsk` from Linux. They can destroy the Windows session's
   data.
5. Do not run `sudo mount` or edit `/etc/fstab` without the user's explicit
   agreement to that exact command.
6. Continue the session's work without the exchange.
