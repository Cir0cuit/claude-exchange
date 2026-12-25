# Commands, MCP tools and settings

- [The program](#the-program)
- [The skill](#the-skill)
- [MCP tools](#mcp-tools)
- [Daily commands](#daily-commands)
- [Setup commands](#setup-commands)
- [config.json](#configjson), for one host
- [exchange.json](#exchangejson), for all hosts
- [Environment variables](#environment-variables)

A *host* is one Claude Code install. The *exchange* is the folder that connects the hosts.

## The program

`uv tool install claude-exchange` gives you the command `claude-exchange` in a terminal. When a terminal does not find
it, run `uv tool update-shell` and open a new one. The hooks, the MCP server and the scheduled sync run the program that
`init` or `install` put on this host, and the command runs that one too. When the package has a later version, a command
in the terminal first replaces the installed program with it, puts the version on the exchange, and says so in one line
(on stderr). `version`, `help`, `hook` and `mcp` do not do that. Without uv, call the program by its path:

- Linux: `~/.local/share/claude-exchange/claude-exchange`
- Windows: `%LOCALAPPDATA%\claude-exchange\claude-exchange.exe`

`claude-exchange help` lists the commands, `claude-exchange help COMMAND` the options of one.

Options are written `--name value` or `--name=value`. A list takes commas or the option several times. `--json '{…}'`
passes all options of a daily command as one JSON object.

## The skill

`/claude-exchange` in Claude Code, alone or with a word behind it:

- `/claude-exchange` or `/claude-exchange review`: compare the hosts, ask you once, apply what you approve
- `/claude-exchange find WHAT`: look for earlier work, a tool or a fix on every host
- `/claude-exchange save-tool`: save a script for all hosts
- `/claude-exchange handoff`: write a brief for another host, or work on one that is addressed here
- `/claude-exchange inbox`: send files, or take what arrived
- `/claude-exchange sync`, `status`, `doctor`: sync now, the overview, check the setup

## MCP tools

The server `claude-exchange` offers the daily commands to Claude as tools. In Claude Code their names begin with
`mcp__claude-exchange__`, for example `mcp__claude-exchange__search`; permission rules use these names. The options
are the same as below, with `_` for `-`. `--quiet`, `--wait` and `--json` are only for the command line.

These only read: `status`, `diff`, `search`, `sessions`, `transcript`, `tools`.

These write to the exchange or record something: `sync`, `decide`, `remember`, `tool_save`, `handoff`, `inbox`.

None of them reaches anything but the exchange and its server, and none changes your Claude Code setup, except that
`sync` updates the program and its skill when the exchange has another version. What you approve in a review is
applied by Claude with its usual tools.

## Daily commands

### status

Hosts and their last sync, the server and how files go there (rsync or scp), conflicts, free space, what is to review,
open handoffs, inbox, versions, and the package of uv, pipx or pip on this host with its version. A `PROBLEM` line names
files that could not be copied in more than one sync in a row.

### sync

Copies what changed on this host to the exchange. With a server it also sends that there and fetches what the other
hosts sent.

- `--local`: leave the server out
- `--verify`: compare with the files on the exchange instead of the list of what was copied; for a mirror that looks
  wrong. This happens by itself once a day.
- `--quiet`: print nothing unless something is wrong; an exchange that is not available is no error then
- `--wait`: used for the last sync at shutdown and logout. Waits for a sync that is running, then syncs; gives up after one minute in total.

A file or folder that cannot be read stops nothing else, and its earlier copy stays. The exit code is 1 then, and
`doctor` names it with a fix.

A server that cannot be reached is no error. The output says how many changes wait.

### diff [ITEM]

What the other hosts have and this one lacks, and what they removed and this one still has. With the id of an item,
for example `skill:pdf-tools`, it shows that one in full, API keys included. [Comparing hosts](REVIEW.md) explains the
sorting.

- `--kind`: `claude_md`, `setting`, `skill`, `agent`, `command`, `rule`, `plugin`, `marketplace`, `mcp`, `hook_script`
  or `all`; `memory` lists the memory notes of other hosts
- `--host NAME`: only what comes from this host
- `--show all`: also what is only information and what is left out, each with its reason
- `--include-decided`: also what was decided before
- `--page N`: with `--kind memory`

### decide

Records what you decided about the items of `diff`. It applies nothing.

- `--merged`, `--declined`, `--later`: lists of ids. For an item that another host removed, `--merged` means that it is
  removed here too, and `--declined` that this host keeps it. When hosts have different versions of an item,
  `--merged ID@HOST` names the one that was brought here, and the others are settled with it; `--declined ID` covers them
  all. Neither is recorded for an item that is new or changed since you last saw it with `diff` or `review`; the output
  names it
- `--note TEXT`: a reason, kept with every decision of this call
- `--dismiss-info`: note the items *For information* as seen
- `--kind memory` with `--rest declined` or `--rest later`: the lists hold memory notes, and this is recorded for all
  the others
- `decide ITEM DECISION`, with `--host NAME` for the copy of one host: a single item

### review

Shows what is to review on one page in the browser and prints the answer. Not an MCP tool.

- `--notes FILE`: a JSON file with a note and a recommendation for each item:
  `{"skill:pdf-tools": {"note": "…", "suggest": "merge"}}`. `suggest` is `merge`, `merge@HOST` for the version of one
  host, `adapt`, `decline` or `later`; for `adapt`, `adapted` holds the changed text.
- `--timeout 30m`: how long the page waits, 60 minutes at most
- `--no-open`: print the address and start no browser

Exit code: 0 answered or nothing to review, 1 error, 3 no answer, 4 no graphical session.

### search TEXT

Searches the transcripts, the prompt history and the memory notes of all hosts, the shared notes and the shared tools.
Put several words in quotes.

- `--in`: where to search: `transcripts`, `history`, `memory`, `tools`, `scratch`, `config`; the first four by default
- `--hosts`: only these hosts
- `--project PATH`: only what belongs to this project; a part of the path is enough. Shared notes and tools, `scratch`
  and `config` are left out then.
- `--since YYYY-MM-DD`
- `--regex`: the text is a regular expression (Go syntax)
- `--limit N`: 20 by default, 100 at most

### sessions [HOST]

Lists sessions, newest first, with their first prompt. Options: `--project`, `--since`, `--limit` (20 by default, 200
at most).

### transcript SESSION

Prints a session as text. `SESSION` is the id that `search` and `sessions` print; 6 characters are enough when they
are unique.

- `--host NAME`: where the session ran
- `--grep TEXT`: only the entries with this text, and one before and after each
- `--from-line N`: start there; the last line of a page names the next one
- `--results`: also the first 400 characters of what each tool returned
- `--max-chars N`: length of a page, 12000 by default, 19000 at most

### remember

Saves a note that every session on every host sees, or removes one.

- `--name`, `--description`, `--body`: all three are needed. The name has lower-case letters, digits and single dashes,
  for example `metric-units`. The description is the line in every session. A note of the same name is replaced.
- `--type`: `user`, `feedback`, `project` or `reference`
- `--forget NAME`: remove a note; it goes to `memory/.trash/` on the exchange

### tools [TEXT]

Lists the shared tools, with how to run them and where they are.

### tool-save

Saves a script or small program for all hosts. The MCP tool is called `tool_save`. Saving the same name again updates
it and keeps the replaced files in `.prev/`.

- `--name`, and for a new tool `--description`. The name has lower-case letters, digits and single dashes.
- `--files SRC` or `SRC=DEST`: files or folders to copy, repeated for each
- `--entry FILE`, `--run COMMAND`: the main file and how to run it
- `--os linux,windows`, `--language`, `--interpreter`, `--params`, `--side-effects`, `--notes`, `--status`,
  `--origin-session`
- `--deps '{"python": [], "npm": [], "programs": []}'`
- `--tested`: it worked on this host today

### handoff ACTION

Briefs for a session on another host.

- `handoff create --title TEXT --body TEXT --to HOST`: without `--to` it is for all hosts
- `handoff list`: the open ones; `--status done` or `all`, `--to HOST`
- `handoff show ID`
- `handoff close ID --note TEXT`: the note is the outcome

### inbox ACTION

Files for another host.

- `inbox put --to HOST --paths FILE,FOLDER --note TEXT`: `--overwrite` replaces an entry of the same name. Build
  folders, Python environments and caches inside a folder are left out and named.
- `inbox list`: what arrived here; `--to HOST` for another inbox
- `inbox remove NAME`: delete an entry of this host's inbox

## Setup commands

[Setups](SETUPS.md) shows them step by step.

### init

Creates an exchange and installs this host. It runs from an unpacked release. An exchange that is there already is
joined.

- `--share PATH`: the folder; new or empty
- `--remote [USER@]SERVER:PATH`: a folder on a server over SSH. Without `--share` this host keeps a local copy of it.
- `--method auto|rsync|scp`: how files go to the server. `auto` takes rsync when both sides have it and this host is
  not Windows.
- `--host NAME`: the name of this host; by default the operating system
- `--no-scheduler`: no sync every 15 minutes and no last sync at shutdown; the session hooks still sync
- `--dry-run`: show what would be done. It does not contact the server, so the name of the host can still change, and
  problems with the server show only in the real run.

### install

Joins an exchange, or changes the setup of this host. It has the options of `init`. `--remote none` ends the use of a
server; the host goes on with its folder or local copy. Every step checks first, so it can run again at any time.

### deploy

Puts a release on the exchange, and on the server when there is one. Every host then updates itself at its next
session start or sync. Run it with the program in the unpacked release, or name that folder with `--from DIR`.

With a package of uv, pipx or pip you do not need it. After an upgrade such as `uv tool upgrade --all`, the next sync of
that host puts the new version on the exchange, and on the server. It does so only for a release that is later than the
one on the exchange. After you went back to an earlier release with `deploy`, that one stays until the package has a
newer release.

The sync looks for the package where uv, pipx and `pip install --user` put it, and behind the command `claude-exchange`
on `PATH`. In another place, or in a virtual environment of your own, it counts after you ran a command of it once. With
several packages the highest version counts; `doctor` names them all. `uvx claude-exchange` and `pipx run` do not count,
because they run from a cache.

### uninstall

Removes the hooks, the MCP server, the scheduled sync, the skill and the program from this host. The exchange, the
settings, the state and the backups of `settings.json` stay; the output names them. `--dry-run` shows what would be
removed. The command of uv goes with `uv tool uninstall claude-exchange`.

### doctor

Checks the settings, the exchange, the server, the program, the package, the skill, the hooks, the MCP server and the
scheduled sync, and names files that the last sync could not copy. It repairs nothing itself. Each `PROBLEM` comes with
its fix. The exit code is 1 when there is one.

### mcp, hook, version

`mcp` and `hook session-start|session-end` are started by Claude Code. `version` prints the version.

## config.json

The settings of one host, in `~/.config/claude-exchange/`, on Windows `%APPDATA%\claude-exchange\`. `init` and
`install` write it.

```json
{
  "host": "fedora",
  "share_root": "",
  "claude_dir": "",
  "claude_json": "",
  "scratch_dirs": [],
  "remote": {
    "target": "nas:/share/claude-exchange",
    "method": "auto",
    "skip_on_pull": []
  }
}
```

- `host`: the name of this host. Change it with `install --host NAME`, not here.
- `share_root`: the folder of the exchange. Empty with a server means the local copy in the state folder.
- `claude_dir`, `claude_json`: the Claude folder and the file `.claude.json`. Empty means `~/.claude` and
  `~/.claude.json`, or the places that `CLAUDE_CONFIG_DIR` gives.
- `scratch_dirs`: the folders with the scratch files of sessions. Empty means `/tmp/claude-<user number>`, on Windows
  `claude` in the folder for temporary files. The name of a folder that does not exist switches the copying of scratch
  files off.
- `remote`: only with a server. `skip_on_pull` names folders in the mirrors of other hosts that are not fetched, for
  example `["scratch"]`.
- `self_update`: automatic updates of this host, on (`true`, also without the line) or off (`false`). After a change to
  `true`, run `claude-exchange sync`. With `false` the program and the skill of this host stay as they are when the
  exchange has another version. No sync of this host then puts an upgraded package on the exchange either; `claude-exchange deploy` does. An
  MCP server that you registered with another copy of the program stays too, until you run `claude-exchange install`. A
  package does not replace the program of this host either, until you run `claude-exchange install`.

The state folder is `~/.local/state/claude-exchange`, on Windows `%LOCALAPPDATA%\claude-exchange\state`. It holds your
decisions, what was copied, and with a server the local copy of the exchange.

## exchange.json

Settings for all hosts, in the top folder of the exchange. The file is optional, and you write it yourself. With a
server it is synced like the shared notes.

```json
{
  "skip": ["projects/-home-alex-diary", "skills/private-*"],
  "blocked": ["example-plugin"],
  "tool_sections": ["Notes by my editor"]
}
```

- `skip`: paths in the Claude folder that are not copied to the exchange. They are relative, with `/` between folders;
  `*` stands for any characters within one name. A path covers everything below it. [Privacy](PRIVACY.md) says what
  happens to copies that exist already.
- `blocked`: words. A plugin, marketplace, skill or setting with one of them in its name is never offered.
- `tool_sections`: headings of `CLAUDE.md` sections that a tool writes itself; they are left out of the comparison. The
  section `graphify`, which the tool of that name writes, is always left out.

`status`, `sync` and `doctor` name what is wrong with the file.

## Environment variables

- `CLAUDE_CONFIG_DIR`: the Claude folder, as for Claude Code itself. `install` writes it into `config.json`, because
  the scheduled sync does not see it.
- `XDG_CONFIG_HOME` and `XDG_STATE_HOME` (Linux): where the folders for settings and state are.
- `CLAUDE_EXCHANGE_REMOTE=off`: no server for this command. Another value is used as the server.
- `CLAUDE_EXCHANGE_SHARE`, `CLAUDE_EXCHANGE_HOST`, `CLAUDE_EXCHANGE_CLAUDE_DIR`, `CLAUDE_EXCHANGE_CLAUDE_JSON` and
  `CLAUDE_EXCHANGE_SCRATCH` override the settings of `config.json` for one command. `CLAUDE_EXCHANGE_CONFIG_DIR` and
  `CLAUDE_EXCHANGE_STATE_DIR` name other folders for settings and state.

Hooks, the MCP server and the scheduled sync see only the variables of the process that starts them, so set what
should last in `config.json`.
