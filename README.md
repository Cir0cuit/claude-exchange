# claude-exchange

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/Cir0cuit/claude-exchange/main/docs/hero-dark.webp">
    <img src="https://raw.githubusercontent.com/Cir0cuit/claude-exchange/main/docs/hero-light.webp" alt="claude-exchange: a laptop, a workstation and a NAS exchange their Claude Code sessions, setups and tools" width="100%">
  </picture>
</p>

**Connects the Claude Code installs on all your computers and operating systems.** A session on one of them can
search the conversations of the others, take over their setup, continue their work, and use the same memory and
tools.

[![MCP server and skill for Claude Code](https://img.shields.io/badge/Claude%20Code-MCP%20server%20%2B%20skill-d97757?logo=claude&logoColor=white)](https://code.claude.com/docs/en/mcp)
[![Platforms: Linux x86-64 and ARM64, Windows x86-64](https://img.shields.io/badge/platforms-Linux%20%7C%20Linux%20ARM64%20%7C%20Windows-lightgrey)](https://github.com/Cir0cuit/claude-exchange#install)
[![Server sync over SSH with rsync or scp](https://img.shields.io/badge/server%20sync-rsync%20%7C%20scp-orange)](https://github.com/Cir0cuit/claude-exchange/blob/main/docs/SETUPS.md)
[![Latest release](https://img.shields.io/github/v/release/Cir0cuit/claude-exchange)](https://github.com/Cir0cuit/claude-exchange/releases)
[![Version on PyPI](https://img.shields.io/badge/dynamic/json?url=https%3A%2F%2Fpypi.org%2Fpypi%2Fclaude-exchange%2Fjson&query=%24.info.version&prefix=v&label=PyPI&color=blue&logo=pypi&logoColor=white)](https://pypi.org/project/claude-exchange/)
[![Build status](https://img.shields.io/github/actions/workflow/status/Cir0cuit/claude-exchange/ci.yml?branch=main&event=push&label=build&logo=github&logoColor=white)](https://github.com/Cir0cuit/claude-exchange/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue)](https://github.com/Cir0cuit/claude-exchange/blob/main/LICENSE)

Claude Code keeps everything it knows about your work on the machine it runs on. With a laptop that starts Windows
and Linux, a workstation and a home server, you have several Claudes, and none knows what the others did.
claude-exchange gives them one common place: a folder all of them can reach, or a folder on a server or NAS over
SSH. Nothing runs in a cloud, and there is no account.

It is one program that works as an MCP server for Claude Code, as session hooks and as a command line, plus the skill
`/claude-exchange`. It runs on Linux (x86-64 and ARM64) and Windows (x86-64).

## What you can do with it

A *host* is one Claude Code install, for example `laptop`, `workstation` or `windows`. The *exchange* is the folder
that connects them. The lines in italics are what you type into Claude Code.

### Stop solving the same problem twice

You spent an evening with Claude on the workstation until the GPU worked inside containers. A month later the laptop
has the same error, and that Claude starts from zero.

- *CDI fails with "unresolvable device" again. We fixed this on the workstation, look up how.* Claude searches the
  conversations of every host, opens the right one and has the commands that worked, and the ones that did not.
- *Which session raised the nginx timeout on the server, and what was the reason?* The conversation has the date, the
  edit and what you said about it.
- *Rewrite the backup job from the Windows machine as a systemd timer.* Claude reads the original script and the
  discussion that led to it, so you do not have to describe either.

### Keep the setups from drifting apart

You forbid something in `CLAUDE.md` on one machine, and the others go on doing it. `/claude-exchange` shows what the
other hosts have and this one lacks:

```
5 to review on laptop (from workstation).

CLAUDE.md rules (2)
- claude_md:database-migrations — new section "Database migrations" [workstation]
- claude_md:terraform — section "Terraform" differs from the one here [workstation]
Settings (1)
- setting:worktree — new setting worktree = {"baseRef":"fresh"} [workstation]
Skills (1)
- skill:pg-explain — new skill pg-explain: Reads EXPLAIN ANALYZE output and names the slow node [workstation]
MCP servers (1)
- mcp:grafana — new MCP server grafana [workstation]

1 hidden (1 specific to one host): show with --show all.
```

The hidden item is a PowerShell hook, which is of no use on this Linux laptop. Claude recommends an answer for each
item, asks you once about all of them and applies only what you approve. What you leave open stays open.

### Change machines in the middle of a task

- *I have to leave. Hand this over to the laptop.* Claude writes down the goal, what is done, which test still fails and
  what is not worth trying again. The next session on the laptop brings it up by itself.
- *Put the core dump and the build log into the workstation's inbox.* The files are there after the next sync.

### Say it once

- *Remember for all hosts: staging and production share one Redis, never flush it.* Every new session on every host
  starts with a list of these notes.
- *Save the log parser as a shared tool.* It is stored with how to run it, what it needs and where it was tested, so the
  next Claude finds it instead of writing another one.

### Keep the conversations

Claude Code deletes conversations after 30 days unless you change `cleanupPeriodDays`. The copies on the exchange stay
and can still be searched.

## Where the exchange lives

Pick what fits; you can start with a folder and add a server later.

- **A folder every host can reach**: a partition that all operating systems of one computer mount, or a network
  share (SMB, NFS) that your computers mount.
- **A folder on a server over SSH**: a NAS, a home server or a rented one. Each host works on its own copy, so
  everything also works offline. A sync brings the copy and the server together with rsync, or with scp where rsync
  is missing. The server needs an SSH login with a key; nothing else is installed there.
- **Both**: the operating systems of your laptop share a partition, and the partition is also synced with the NAS,
  where the other computers join.

[Setups](https://github.com/Cir0cuit/claude-exchange/blob/main/docs/SETUPS.md) on GitHub walks through each of them.

## Install

You need Claude Code on every host. For a server, `ssh NAME` must log in without asking for anything.

With [uv](https://docs.astral.sh/uv/) there is nothing to download by hand: skip step 1, and write `uvx claude-exchange`
instead of `./claude-exchange-linux-amd64` in the steps below, on Windows too. `pip install claude-exchange` works as well.

**1. Download and unpack the release on every host**

Linux:

```bash
curl -L https://github.com/Cir0cuit/claude-exchange/releases/latest/download/claude-exchange.tar.gz | tar xz && cd claude-exchange
```

Windows (PowerShell):

```powershell
curl.exe -LO https://github.com/Cir0cuit/claude-exchange/releases/latest/download/claude-exchange.zip; tar -xf claude-exchange.zip; cd claude-exchange
```

The program is `./claude-exchange-linux-amd64`, on ARM64 `./claude-exchange-linux-arm64`, on Windows
`.\claude-exchange-windows-amd64.exe`. Use the one for your system in the commands below.

**2. Create the exchange, once, on the first host**

In a new or empty folder; the folder above it must exist (on Windows for example `D:\claude-exchange`):

```bash
./claude-exchange-linux-amd64 init --share /mnt/shared/claude-exchange
```

Or on a server (`nas` is a name from your `~/.ssh/config`, or `user@address`):

```bash
./claude-exchange-linux-amd64 init --remote nas:/share/claude-exchange
```

**3. Join from every other host**, with the option that you used in step 2 and the path that the folder has there

```bash
./claude-exchange-linux-amd64 install --share /mnt/shared/claude-exchange
```

```bash
./claude-exchange-linux-amd64 install --remote nas:/share/claude-exchange
```

**4. Restart Claude Code**

A new session knows your other hosts. Run `/claude-exchange` in it for the first comparison.

`init` and `install` add the skill, two session hooks in `settings.json` (with a backup), the MCP server
`claude-exchange` and a sync every 15 minutes, on Linux also one at shutdown. `--dry-run` shows all of it without
changing anything.

You can also leave the work to Claude: unpack the release, start Claude Code in that folder and say
*Install claude-exchange, follow INSTALL.md*.

## How it works

- **Each host writes its own mirror.** A sync copies what changed in the Claude folder to `hosts/<host>/` on the
  exchange. No host writes into the mirror of another one, nor into another operating system.
- **Syncs happen by themselves**: when a session starts and ends, and every 15 minutes through a systemd user timer or
  a Windows scheduled task. There is no background service.
- **A server that is away is no problem.** Work goes on with the local copy; the next sync catches up. When two hosts
  change the same shared note or tool in between, the later version is used and the other one is kept as a conflict
  copy that `/claude-exchange` helps to settle.
- **Updates reach every host.** Unpack a new release on one host and run `./claude-exchange-linux-amd64 deploy` in it,
  or run `uvx claude-exchange@latest deploy`; the others update themselves from the exchange.

## What is copied, and who can read it

Copied: `CLAUDE.md`, settings, skills, agents, commands, rules, hooks, memories, conversations, the prompt history,
earlier versions of files that Claude edited, plugin lists, MCP server definitions, the instruction files and Claude
settings of your projects, and the scripts, notes and results from session scratch folders.

Never copied: login tokens and account data of Claude Code, caches, telemetry, plugin code, `*.key` files.

**MCP server definitions are copied with the API keys in them, and conversations hold whatever was said in them.**
Whoever can read the exchange can read that, and whoever can write to it can run programs as you on every host,
because the hosts update themselves from it. Use a folder and a server account that only you can use.
[Privacy](https://github.com/Cir0cuit/claude-exchange/blob/main/docs/PRIVACY.md) on GitHub has the complete lists and
how to leave more out.

## Commands

Claude uses the MCP tools; the same functions are there for the terminal. The installed program is
`~/.local/share/claude-exchange/claude-exchange`, on Windows `%LOCALAPPDATA%\claude-exchange\claude-exchange.exe`. It
is not on your PATH.

- `claude-exchange status`: hosts, last sync, server, what waits for you
- `claude-exchange sync`: sync now
- `claude-exchange search TEXT`: search all conversations, notes and tools
- `claude-exchange diff`: what the other hosts have and this one lacks
- `claude-exchange review`: the page that Claude opens for a long comparison; it records your answers, and Claude
  applies what you approve
- `claude-exchange doctor`: check the setup and say how to repair it
- `claude-exchange uninstall`: remove it from this host; the exchange stays

## More on GitHub

- [Setups](https://github.com/Cir0cuit/claude-exchange/blob/main/docs/SETUPS.md): shared partition, network share, server or NAS, moving and leaving
- [Comparing hosts](https://github.com/Cir0cuit/claude-exchange/blob/main/docs/REVIEW.md): how differences are sorted, answered and remembered
- [Commands](https://github.com/Cir0cuit/claude-exchange/blob/main/docs/COMMANDS.md): every command, MCP tool and setting
- [Privacy](https://github.com/Cir0cuit/claude-exchange/blob/main/docs/PRIVACY.md) and [security](https://github.com/Cir0cuit/claude-exchange/blob/main/SECURITY.md): what is copied, who is trusted, how to report a problem
- [Troubleshooting](https://github.com/Cir0cuit/claude-exchange/blob/main/docs/TROUBLESHOOTING.md): what the messages mean and what to do
- [Design](https://github.com/Cir0cuit/claude-exchange/blob/main/docs/DESIGN.md): how the program works inside, for people who want to change it

To build the release into `dist/`, run `./build.sh`. It needs Go 1.27 or newer, `tar`, `gzip`, `zip` and `sha256sum`,
and no Go packages.

This is an unofficial project, not affiliated with Anthropic. Licence: MIT.
