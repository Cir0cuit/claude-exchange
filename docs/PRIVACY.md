# Privacy

What claude-exchange copies, who can read it, and how to keep things out. A *host* is one Claude Code install; the
*exchange* is the folder that connects your hosts. [SECURITY.md](../SECURITY.md) says who is trusted and how to report
a problem.

The three things to know:

- Your conversations and the API keys in your MCP server definitions are on the exchange as they are. Nothing in it is
  encrypted.
- Every host can read all of it. With a server, every host also has a full copy of it.
- The program has no service of its own and sends nothing to anybody. It writes to the exchange, and over SSH to your
  server.

## What is copied

Each host copies this to its folder `hosts/<host>/` on the exchange:

- **The Claude folder** (`~/.claude`): `CLAUDE.md`, `settings.json` and `settings.local.json`, skills, agents,
  commands, rules, hooks, memories, plugin lists, the prompt history, all conversations, and the earlier versions of
  edited files that Claude Code keeps in `file-history`. Everything else in this folder is copied too, unless it is on
  the list below.
- **From `.claude.json`**: the MCP servers, the known projects with their MCP servers and allowed tools, how often
  skills and plugins were used, the repository paths, the names of the claude.ai connectors you used, how Claude Code was
  installed, and whether it updates itself.
- **From each project that Claude Code knows**: `CLAUDE.md`, `CLAUDE.local.md`, `.mcp.json`, and from its `.claude`
  folder the settings, rules, agents, commands and skills. Nothing else of the project.
- **Scratch folders of sessions**: scripts, notes and results. Files up to 2 MB, and at most 32 MB of data and 16 MB
  of scripts and notes for each session.
- **Your answers** from comparisons, and what was left out of the scratch folders.
- **About the host**: its name, operating system, computer name, user name and home folder, and the time of the last
  sync.

A conversation holds everything that was said and read in it, also the contents of files and the output of commands.

Shared notes, tools, handoffs and inbox files are in folders of their own, for all hosts.

## What is never copied

- the login of Claude Code (`.credentials.json`) and the account data in `.claude.json`, their backups included
- caches, running sessions, background jobs, shell snapshots, telemetry, usage data, feedback, debug logs, downloads,
  and the state of editors and the browser
- the code of plugins; only the lists of plugins and marketplaces are copied
- skills that Claude Code syncs from your account (`skills/synced`)
- files that end in `.key`, and folders called `.git`, `node_modules` or `__pycache__`
- from the Claude folder and projects: files that end in `.lock`, `.tmp` or `.sock`
- from scratch folders: build folders, compiled files, Python environments, package caches and browser profiles
- links in the Claude folder, except linked folders directly in `skills`, `agents` or `commands`. A `CLAUDE.md` or
  `settings.json` that is a link into another folder is not copied; `sync` names it.
- what a link in a project folder points to outside the project. One exception: when `CLAUDE.md` or `CLAUDE.local.md`
  is a link to another `.md` file, that file is copied.

The rules go by name and place. A password in a note, or a key file with another ending, is copied.

## Who can read it

- **A folder on a Linux file system** (ext4, btrfs, xfs): your account alone, and the administrator. `init` sets that.
  When you let others write to the folder, new files in it are open to them too.
- **NTFS, exFAT, FAT and network shares**: whoever can reach the folder. The program opens its files there for every
  account, because the other operating systems have to manage them. When other people have accounts on the computer or
  on the share, close the partition or the share to them ([Setups](SETUPS.md) shows how on Linux), or use another place.
- **A server over SSH**: your account there, and whoever runs the server. Folders and files are made readable for that
  account alone. The way there is encrypted by SSH; the files on the server are not. Its backups hold them too.
- **Each host with a server**: the local copy in the state folder of the program is readable for your account alone.
- **Whoever has the disk** of any of these, unless it is encrypted.

What Claude reads from the exchange becomes part of that session, like every other file it reads. The names and
descriptions of the shared notes are in every session.

## API keys

- To keep a key off the exchange, keep it out of the MCP server definition and out of `env` in `settings.json`: let the
  MCP server read it from a file outside the Claude folder.
- The lists of a comparison and the review page hide values that look like keys or passwords. The view of a single
  item (`diff ITEM`) shows it in full, because applying it needs that. `search` and `transcript` show the text as it is.

## Leave out more

`skip` in the file `exchange.json`, in the top folder of the exchange, names paths of the Claude folder that no host
copies:

```json
{"skip": ["projects/-home-alex-diary", "history.jsonl", "file-history", "skills/private-*"]}
```

- The paths are relative to the Claude folder, with `/` between folders. `*` stands for any characters within one
  name. A path covers everything below it.
- Claude Code keeps the conversations of a project in `projects/`, in a folder named after its path:
  `/home/alex/diary` is `-home-alex-diary`. Your prompts are in `history.jsonl` too, those of all projects together.
- The project's `CLAUDE.md` and settings, the scratch files and the MCP servers are not in the Claude folder, so
  `skip` does not cover them.

To copy no scratch files from a host, write the name of a folder that does not exist into its `config.json`
(`~/.config/claude-exchange/`, on Windows `%APPDATA%\claude-exchange\`): `"scratch_dirs": ["/nonexistent"]`. To keep a
single scratch folder out, put an empty file `CACHEDIR.TAG` into it.

## Remove what is there already

What a new `skip` path covers is removed from the exchange at the next sync of each host, as long as the original is
still on that host. When the original is gone, the copy may be the last one: it stays, and the sync names it.

**Conversations, the prompt history, earlier versions of edited files and scratch files are never deleted on a server,
nor in the local copies of the other computers.** Delete them there by hand, on the server first.

To delete one conversation everywhere, delete the original first, or add it to `skip`; otherwise a later sync copies it
again. Then delete in `hosts/<host>/` on the exchange, on the server and in the local copy of each computer:

- in `claude/projects/<project>/`: the file and the folder with the id of the session, also names with `.cx-` and a date
  behind them
- in `claude/file-history/`: the folder with that id
- in `scratch/`: the folder with that id, or `s/<number>` with the number from the scratchpad path in the conversation
- in `claude/history.jsonl`: the lines with that id. Remove them from the original `history.jsonl` too.

A shared note that you remove stays in `memory/.trash/` on the exchange, and the replaced files of a shared tool stay in
its folder `.prev/`, until you delete them there. With a server, deleted shared files are also kept for about 30 days in
`.remote-trash/`, on the server and on each computer.

[Setups](SETUPS.md#leave) says what to delete when you stop using the program.
