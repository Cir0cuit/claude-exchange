# claude-exchange

Connects the Claude Code installs on all your computers and operating systems. A session on one of them can search
the conversations of the others, take over their setup, continue their work, and use the same memory and tools.

It is one program: an MCP server for Claude Code, session hooks and a command line, with the skill `/claude-exchange`.
It runs on Linux (x86-64 and ARM64) and Windows (x86-64). There is no cloud service and no account.

A *host* is one Claude Code install, for example `fedora`, `windows` or `workstation`. The *exchange* is the folder
that connects them.

## What you can do with it

- **Find earlier work.** Search the transcripts, history, notes and tools of every host, and read a session of
  another host.
- **Compare setups.** `/claude-exchange` lists what the other hosts have and this one lacks: `CLAUDE.md` rules,
  settings, skills, agents, commands, plugins, MCP servers and hooks. You answer one grouped question; only what you
  approve is applied. What you do not answer stays open.
- **Hand work over.** Leave a task brief or files for another host. Its next session mentions them.
- **Share notes and scripts.** Shared notes are listed at the start of every session on every host. Scripts are
  stored with how to run them and what they need.
- **Keep transcripts.** Copies stay on the exchange when Claude Code deletes old ones on the host.

## Where the exchange lives

- **A folder every host can reach**: a partition that the operating systems of one computer share, or a mounted
  network share (SMB, NFS).
- **A folder on a server over SSH**: a NAS, a home server or a rented one. Each host works on a local copy, so
  everything also works offline. A sync uses rsync, or scp where rsync is missing. The server needs an SSH
  login with a key; nothing is installed there.
- **Both**: the operating systems of one computer share a partition that is also synced with the server, where other
  computers join.

## Install

You need Claude Code on every host. For a server, `ssh -o BatchMode=yes NAME true` must work without a question.

**1. Download and unpack the release on each host**

Linux:

```bash
curl -L https://github.com/Cir0cuit/claude-exchange/releases/latest/download/claude-exchange.tar.gz | tar xz && cd claude-exchange
```

Windows (PowerShell):

```powershell
curl.exe -LO https://github.com/Cir0cuit/claude-exchange/releases/latest/download/claude-exchange.zip; tar -xf claude-exchange.zip; cd claude-exchange
```

The program is `./claude-exchange-linux-amd64`, on ARM64 `./claude-exchange-linux-arm64`, on Windows
`.\claude-exchange-windows-amd64.exe`. Use the one for your system below.

**2. Create the exchange on the first host**, in a folder or on a server:

```bash
./claude-exchange-linux-amd64 init --share /mnt/data/claude-exchange
```

```bash
./claude-exchange-linux-amd64 init --remote nas:/share/claude-exchange
```

**3. Join from every other host**, the same way:

```bash
./claude-exchange-linux-amd64 install --share /mnt/data/claude-exchange
```

```bash
./claude-exchange-linux-amd64 install --remote nas:/share/claude-exchange
```

**4. Restart Claude Code** and run `/claude-exchange` for the first comparison.

`init` and `install` add the skill, two session hooks in `settings.json` (with a backup), the MCP server
`claude-exchange` and a sync every 15 minutes. `--dry-run` shows that without changing anything.
[INSTALL.md](https://github.com/Cir0cuit/claude-exchange/blob/main/docs/INSTALL.md) has the options, a shared partition
step by step, and what to do when something does not work.

## Who must be trusted

All hosts of an exchange, and its server, trust each other fully:

- **Whoever can write to the exchange can run programs as you on every host.** Each host installs the program and the
  skill that are on the exchange, and shared notes go into its sessions.
- **Whoever can read the exchange can read your conversations and the API keys in your MCP server definitions.**

Use a folder and a server account that only you can use. [SECURITY.md](https://github.com/Cir0cuit/claude-exchange/blob/main/SECURITY.md) has the details and the switch
for the self-update.

## What is copied

Copied: `CLAUDE.md`, settings, skills, agents, commands, rules, hooks, memories, transcripts, plugin lists, MCP
server definitions with their keys, the instruction files of your projects, and scripts and notes from session scratch
folders.

Never copied: login tokens and account data of Claude Code, caches, telemetry, plugin code, `*.key` files, build
folders. More can be left out with `skip` in `exchange.json` on the exchange.

## How it works

- Each host writes its own mirror in `hosts/<host>/`. It never writes into the one of another host, nor into another
  operating system.
- A sync runs when a session starts and ends and every 15 minutes, through a systemd user timer or a Windows
  scheduled task. There is no background service.
- When two hosts change the same shared note between two syncs with a server, the later version is used and the other
  one is kept in `.conflicts/`. `/claude-exchange` helps to settle it.
- To update every host, unpack a new release on one and run `./claude-exchange-linux-amd64 deploy` in it.

## Commands

The installer does not change your PATH. The program is `~/.local/share/claude-exchange/claude-exchange`, on Windows
`%LOCALAPPDATA%\claude-exchange\claude-exchange.exe`.

- `claude-exchange status`: hosts, last sync, server, what waits for you
- `claude-exchange sync`: sync now
- `claude-exchange search TEXT`: search transcripts, history, notes and tools
- `claude-exchange diff`: what differs between the hosts
- `claude-exchange review`: answer a long comparison on a local page in the browser
- `claude-exchange doctor`: check the setup and say how to repair it
- `claude-exchange uninstall`: remove it from this host; the exchange stays
- `claude-exchange help`: all commands

## Build from source

Go 1.27 or newer, no other packages: `./build.sh` puts the release into `dist/`. [DESIGN.md](https://github.com/Cir0cuit/claude-exchange/blob/main/docs/DESIGN.md)
describes how the program works inside.

This is an unofficial project, not affiliated with Anthropic. Licence: [MIT](https://github.com/Cir0cuit/claude-exchange/blob/main/LICENSE).
