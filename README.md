# claude-exchange

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/Cir0cuit/claude-exchange/main/docs/hero-dark.webp">
    <img src="https://raw.githubusercontent.com/Cir0cuit/claude-exchange/main/docs/hero-light.webp" alt="claude-exchange: a laptop, a workstation and a NAS exchange their Claude Code sessions, setups and tools" width="100%">
  </picture>
</p>

**Connects the Claude Code installs on all your computers and operating systems.** They search each other's
conversations, compare their setups, hand over work and share notes and tools.

[![MCP server and skill for Claude Code](https://img.shields.io/badge/Claude%20Code-MCP%20server%20%2B%20skill-d97757?logo=claude&logoColor=white)](https://code.claude.com/docs/en/mcp)
[![Platforms: Linux x86-64 and ARM64, Windows x86-64](https://img.shields.io/badge/platforms-Linux%20%7C%20Linux%20ARM64%20%7C%20Windows-lightgrey)](https://github.com/Cir0cuit/claude-exchange#install)
[![Server sync over SSH with rsync or scp](https://img.shields.io/badge/server%20sync-rsync%20%7C%20scp-orange)](https://github.com/Cir0cuit/claude-exchange/blob/main/docs/SETUPS.md)
[![Latest release](https://img.shields.io/github/v/release/Cir0cuit/claude-exchange)](https://github.com/Cir0cuit/claude-exchange/releases)
[![Version on PyPI](https://img.shields.io/badge/dynamic/json?url=https%3A%2F%2Fpypi.org%2Fpypi%2Fclaude-exchange%2Fjson&query=%24.info.version&prefix=v&label=PyPI&color=blue&logo=pypi&logoColor=white)](https://pypi.org/project/claude-exchange/)
[![Build status](https://img.shields.io/github/actions/workflow/status/Cir0cuit/claude-exchange/ci.yml?branch=main&event=push&label=build&logo=github&logoColor=white)](https://github.com/Cir0cuit/claude-exchange/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue)](https://github.com/Cir0cuit/claude-exchange/blob/main/LICENSE)

Claude Code keeps its conversations, instructions and memory on the machine it runs on. claude-exchange copies them to
one place that you choose: a folder that all your computers can open, or a folder on your own server or NAS. From there,
every Claude can use what the others know. There is no cloud service and no account.

It consists of an MCP server, the skill `/claude-exchange` and a command line program, for Linux (x86-64, ARM64) and
Windows (x86-64).

## What you can do with it

You ask Claude in your own words, for example:

- **Find earlier work:** *CDI fails with "unresolvable device" again. We fixed this on the workstation, look up how.*
  Claude searches the conversations of all your computers and opens the right one.
- **Continue on another computer:** *I have to leave. Hand this over to the laptop.* The next session on the laptop
  tells you about it and has the goal, what is done and what is left.
- **Send files:** *Put the core dump and the build log into the workstation's inbox.*
- **Remember something everywhere:** *Remember for all hosts: staging and production share one Redis, never flush it.*
- **Reuse a script:** *Save the log parser as a shared tool.* It is stored with how to run it and what it needs.
- **Compare setups:** type `/claude-exchange`. Claude lists what another computer has and this one lacks, asks you once
  about all of it and applies only what you approve:

  ```
  4 to review on laptop (from workstation).

  CLAUDE.md rules (1)
  - claude_md:database-migrations — new section "Database migrations" [workstation]
  Settings (1)
  - setting:worktree — new setting worktree = {"baseRef":"fresh"} [workstation]
  Skills (1)
  - skill:pg-explain — new skill pg-explain: Explains slow queries [workstation]
  MCP servers (1)
  - mcp:grafana — new MCP server grafana [workstation]
  ```

Claude Code deletes conversations after 30 days unless you change `cleanupPeriodDays`. The copies stay and can still be
searched.

## Install

These steps use [uv](https://docs.astral.sh/uv/); [without uv](https://github.com/Cir0cuit/claude-exchange#without-uv) it
works as well. If a computer does not have uv yet, install it and open a new terminal:

```bash
# Linux
curl -LsSf https://astral.sh/uv/install.sh | sh
```

```powershell
# Windows
winget install --id=astral-sh.uv -e
```

Then install claude-exchange on every computer:

```bash
uv tool install claude-exchange
```

If the terminal does not find the command `claude-exchange` afterwards, run `uv tool update-shell` and open a new
terminal. If uv says `Executable already exists: claude-exchange`, an earlier install has this command already. Then run
`uv tool install --force claude-exchange`.

Now decide where the *exchange* goes, the folder that connects your computers. It will hold your conversations and the
API keys of your MCP servers, so use a place that only you can open.

- **A shared folder:** for several operating systems on one computer with a common partition, or for computers that all
  mount the same network share. Follow A.
- **A server:** for computers that reach a NAS or another machine over SSH. Each keeps its own copy and also works
  offline. Follow B.

If you need both, because one of several computers has a shared partition, follow
[this guide](https://github.com/Cir0cuit/claude-exchange/blob/main/docs/SETUPS.md#a-folder-that-is-also-synced-with-a-server)
on GitHub.

### A. With a shared folder

Every system must mount the partition or network share by itself when it starts, and your user needs the same number
(`id -u`) on all Linux systems.
[Setups](https://github.com/Cir0cuit/claude-exchange/blob/main/docs/SETUPS.md) on GitHub shows how to do that.

In the commands, `/mnt/shared` is the place where it is mounted. On Windows the path is for example
`D:\claude-exchange`.

**On the first system**, create the exchange. This makes the folder `claude-exchange` in it:

```bash
claude-exchange init --share /mnt/shared/claude-exchange
```

**On every other system**, join it:

```bash
claude-exchange install --share /mnt/shared/claude-exchange
```

### B. With a server

In the commands, `nas` is your server: a name from your `~/.ssh/config`, or `user@address`. This must work on every
computer without a question:

```bash
ssh -o BatchMode=yes nas true
```

If it does not, [set up a key](https://github.com/Cir0cuit/claude-exchange/blob/main/docs/SETUPS.md#log-in-with-a-key)
first. Nothing has to be installed on the server.

**On the first computer**, create the exchange. This makes the folder `claude-exchange` in your home folder on the
server; for another place write its full path, for example `nas:/share/claude-exchange`:

```bash
claude-exchange init --remote nas:claude-exchange
```

**On every other computer**, join it:

```bash
claude-exchange install --remote nas:claude-exchange
```

### After that

Restart Claude Code on every computer. As soon as two of them have joined, type `/claude-exchange` in Claude Code for the
first comparison.

If something does not work, `claude-exchange doctor` finds the problem and says how to repair it.

### What the install does

`init` and `install` add the program, the skill, the MCP server, two session hooks in `settings.json` (with a backup) and
a sync every 15 minutes. With `--dry-run` they only show it and change nothing.

Each system gets a name after its operating system, for example `fedora` or `windows`. To choose the name yourself, add
for example `--host laptop` to `init` or `install`.

### Without uv

Download the release on every computer, unpack it and run the program in it.

```bash
# Linux
curl -L https://github.com/Cir0cuit/claude-exchange/releases/latest/download/claude-exchange.tar.gz | tar xz
cd claude-exchange
./claude-exchange-linux-amd64 init --share /mnt/shared/claude-exchange
```

```powershell
# Windows
curl.exe -LO https://github.com/Cir0cuit/claude-exchange/releases/latest/download/claude-exchange.zip
tar -xf claude-exchange.zip
cd claude-exchange
.\claude-exchange-windows-amd64.exe init --share D:\claude-exchange
```

This creates an exchange in a shared folder. On every other system, write `install` instead of `init`. For a server,
write `--remote nas:claude-exchange` instead of `--share` and the path. On ARM64 the program is
`./claude-exchange-linux-arm64`.

Claude can do this for you: start Claude Code in the unpacked folder and say *Install claude-exchange, follow
INSTALL.md*.

## Update

Run this on one computer, or your usual `uv tool upgrade --all`:

```bash
uv tool upgrade claude-exchange
```

The next sync there puts the new version on the exchange, and all computers update themselves at their next sync. To do
that at once, run `claude-exchange sync`. After an upgrade from version 1.4.5 or earlier, this command is needed once.
With pipx or pip, upgrade it as usual; the rest is the same.

### From a download to uv

If you downloaded claude-exchange, built it from the source or used `uvx claude-exchange` so far, run this once on one
computer. If it does not have uv yet, install that first, as under *Install*.

```bash
uv tool install claude-exchange
claude-exchange sync
```

The new version takes the place of the earlier program. Your settings, the name of the computer and the exchange stay,
and the other computers update themselves. You can delete the folder of the earlier download.

### Automatic updates on or off

Every computer updates itself from the exchange. If one does not and `claude-exchange status` says `self_update is off`,
this was switched off in its settings file:

- Linux: `~/.config/claude-exchange/config.json`
- Windows: `%APPDATA%\claude-exchange\config.json`

To switch updates **on** again, change `"self_update": false` to `"self_update": true` in that file, then run
`claude-exchange sync`. To switch them **off** on one computer, add `"self_update": false` there; then only
`claude-exchange install` updates it.

### An update without uv

Unpack the new release and run `./claude-exchange-linux-amd64 deploy` in its folder, on Windows
`.\claude-exchange-windows-amd64.exe deploy`.

## Remove

```bash
claude-exchange uninstall
uv tool uninstall claude-exchange
```

The first command removes the program, the skill, the MCP server, the hooks and the sync from this computer. Its data
stays, and so does the exchange; the output names the folders that you can delete. The second one removes the command.

## How it works

- **Every computer has its own folder on the exchange.** A sync copies there what changed in the Claude folder. No
  computer writes into the folder of another one or touches the system partition of another operating system.
- **The sync runs by itself:** when a session starts and ends, and every 15 minutes through a systemd user timer or a
  Windows scheduled task. Nothing runs in the background in between.
- **A server may be away.** Work goes on with the local copy, and the next sync catches up. Files go there with rsync, or
  with scp where rsync is missing.
- **Nothing is lost in a conflict.** When two computers change the same shared note or tool, the later version is used
  and the other one is kept. `/claude-exchange` helps to settle it.

## What is copied, and who can read it

- **Copied:** `CLAUDE.md`, settings, skills, agents, commands, rules, hooks, memories, conversations, the prompt history,
  earlier versions of files that Claude edited, plugin lists, MCP server definitions, the instruction files and Claude
  settings of your projects, and the scripts, notes and results from session scratch folders.
- **Never copied:** login tokens and account data of Claude Code, caches, telemetry, plugin code, `*.key` files.

MCP server definitions are copied **with the API keys in them**, and nothing on the exchange is encrypted. Whoever can
read the exchange can read all of it. Whoever can write to it can run programs as you on all your computers, because they
update themselves from it. [Privacy](https://github.com/Cir0cuit/claude-exchange/blob/main/docs/PRIVACY.md) on
GitHub has the complete lists and how to leave more out.

## Commands

Claude uses these functions by itself, and you can run them in a terminal. The program calls every Claude Code install a
*host*.

```bash
claude-exchange status             # all hosts, their last sync and what waits for you
claude-exchange sync               # sync now
claude-exchange search "timeout"   # search all conversations, notes and tools
claude-exchange diff               # what other hosts have and this one lacks
claude-exchange doctor             # check the setup
```

Without uv, write the path of the installed program instead of `claude-exchange`:
`~/.local/share/claude-exchange/claude-exchange`, on Windows
`& "$env:LOCALAPPDATA\claude-exchange\claude-exchange.exe"`.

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
