# Troubleshooting

Start with the command `doctor` of the installed program. It checks everything on this host, tests the connection to the
server, and prints a fix for each `PROBLEM`:

```bash
~/.local/share/claude-exchange/claude-exchange doctor
```

```powershell
& "$env:LOCALAPPDATA\claude-exchange\claude-exchange.exe" doctor
```

On this page `claude-exchange` stands for that program. The headings are the messages it prints; `…` is a name or a
path.

- [Setting up](#setting-up)
- [Claude Code does not see the exchange](#claude-code-does-not-see-the-exchange)
- [The exchange is not available](#the-exchange-is-not-available)
- [The server](#the-server)
- [Host names](#host-names)
- [Syncing](#syncing)
- [Shared files and conflicts](#shared-files-and-conflicts)
- [The review page](#the-review-page)
- [Versions](#versions)

## Setting up

**claude-exchange is not set up on this host yet**\
Run `claude-exchange init` or `claude-exchange install`. The message lists the four forms, or names the
exchange that is on a drive of this computer and the command that joins it. Until then nothing is read from it or
written to it.

**… is not empty and is not an exchange**\
`init` takes a new or empty folder. If an exchange should be there, its drive is not mounted, or you named the folder
above it.

**cannot create …: there is no folder …**, **the folder above … does not exist on the server**\
Usually the drive is not mounted. Otherwise create the folder above.

**… is not an exchange: it has no .cx-root file**\
`install` joins an exchange that exists. Check the path, or create one with `init`.

**--share takes a folder on this computer, and … looks like a folder on a server**\
Use `--remote` for a server.

**the server address … cannot be used**\
The form is `nas:/share/claude-exchange` or `alex@nas:/share/claude-exchange`. A port belongs in `~/.ssh/config`.
The path may hold letters, digits, spaces and `. _ / + @ -`.

**claude-exchange: command not found**, **A terminal does not find the command claude-exchange yet**\
Run `uv tool update-shell` and open a new terminal; with pipx, `pipx ensurepath`. If the command was never installed, run
`uv tool install claude-exchange`. Without uv, call the program by its path, as at the top of this page.

**error: Executable already exists: claude-exchange**\
uv says this when the command is there already, from pipx, from pip or as a link that you made. It installs nothing then.
Run `uv tool install --force claude-exchange`, which replaces only the command. The setup of this host stays. When a
package of pipx or pip is left, `claude-exchange doctor` says how to remove it.

**this program has no release files beside it**\
`deploy`, and an `init` that creates an exchange, need all files of a release. Run them with the command that
`uv tool install claude-exchange` gives you, or with the program in an unpacked release.

**the claude command was not found; register the server by running: …**\
Run the printed line in a terminal where `claude` works. In PowerShell, type `claude --%` and then the rest of the
line.

**another MCP server is registered as "claude-exchange"**, **… is not the skill of claude-exchange**, **the scheduled
task ClaudeExchangeSync does not run claude-exchange**\
Something else has this name. It is left alone. Rename or remove it, then run `claude-exchange install` again.

**MCP server "claude-exchange" runs …, not the installed program …**\
It was registered with another copy of the program, for example one in a download folder. Run `claude-exchange install`:
it switches the server to the installed program and keeps the variables (`env`) of the entry. A sync does the same,
except with `"self_update": false` in `config.json`.

**claude-exchange is registered as an MCP server a second time, as …**\
Claude Code starts the program twice and shows its tools twice, or the entry of a project takes the place of the usual
one there. If you do not need the entry, run the `claude mcp remove` command that the message gives. Nothing removes it
for you, because it can have settings of its own. When it runs the program of an earlier unpacked release, a sync lets it
run the installed program.

**systemd user services are not available here**\
There is no sync every 15 minutes on this host. The hooks still sync when a session starts and ends.

**… cannot be read as JSON**\
`settings.json` or `.claude.json` is damaged. Repair it, then run `claude-exchange install` again. The backup that the
installer made of `settings.json` is beside it, as `settings.json.bak-exchange-<date>`.

## Claude Code does not see the exchange

**The tools or `/claude-exchange` are missing**\
Restart Claude Code: hooks, skills and MCP servers load when a session starts. Then run `claude-exchange doctor`.

**CLAUDE_CONFIG_DIR=…, but claude-exchange uses the Claude dir …**\
Claude Code and claude-exchange use different folders. Set `claude_dir` in the `config.json` that the message names.

**this host mirrors the Claude folder …, and CLAUDE_CONFIG_DIR names …**\
You have two Claude folders, and one host mirrors one of them. Run `claude-exchange install` in the shell with the
variable to change to that folder, or run the command without the variable.

**Claude Code keeps its MCP servers in …, but claude-exchange reads …**\
Set `claude_json` in `config.json` to the first of the two files.

## The exchange is not available

**… is not mounted or has no .cx-root marker**\
Mount the partition or the network share, at the place that the message names. If it is gone after every restart of a
Linux computer, its line in `/etc/fstab` is missing. If you moved the exchange, run `claude-exchange install --share`
with the new folder.

**… does not answer; the network drive or its server may be gone**\
Check the network and the server. When the share is gone for good, unmount it.

**… it may be mounted read-only**, **exchange … is not writable**\
On a partition shared with Windows, Windows was hibernated or shut down with Fast Startup. Start Windows and shut it
down fully: hold Shift while you choose Shut down, or run `shutdown /s /t 0`. Do not force the mount on Linux: that
can destroy data of the hibernated Windows.

**at shutdown … can be unmounted before the last sync**\
Make the change in `/etc/fstab` that `doctor` prints, and run `sudo systemctl daemon-reload`. It holds from the next
shutdown on. Why: [The last sync](SETUPS.md#the-last-sync).

**… is not mounted; the exchange in … is not used, because this host never synced with it**\
The program found another exchange, for example on a drive that you plugged in. If it is the right one, run the
command in the message.

**there is no local copy in … yet**\
Run `claude-exchange sync`. It fetches the exchange from the server.

**only … free on the exchange**\
Free some space. Below 1 GB no more scratch files are copied.

## The server

A server that is away is no problem: the work goes on with the local copy, and the next sync catches up. Test the
connection with

```bash
ssh -o BatchMode=yes nas true
```

It must end without a question and without an error.

**server … refused the login**\
The program cannot type a password or a passphrase. Set up a key that works without a question, or load it into
ssh-agent. When it works in a terminal and not in the background, the scheduled sync does not reach your ssh-agent.

**server … is not known to ssh on this host yet**\
Connect once by hand with `ssh nas`, and compare the key that it shows with the one of the server.

**the key of server … has changed since the last connection**\
Find out why before you go on. After a new installation of the server, remove the old key with `ssh-keygen -R` and the
name or address of the server, and connect once by hand.

**server … not reachable**\
The text in brackets comes from ssh. Check the name, the network, and whether the server is on.

**server … did not answer within 30 seconds**, **a command there did not end; its disk may hang**\
The server accepts the connection but does not work. Look at its disks.

**server … did not run the command of claude-exchange; its login must allow the program sh**\
The account may only copy files or has no shell. Give it a login shell.

**there is no exchange in …**\
The disk on the server is not mounted, the path is wrong, or the exchange was never created. Only in the last case run
`claude-exchange init --remote …`.

**rsync is not installed on this host**, **rsync is not installed on server …**, **rsync is not used on Windows**\
The method is set to `rsync`. Run `claude-exchange install --method auto`, which takes scp where rsync does not work.

**the program ssh is not installed on this host**\
Install the OpenSSH client.

**… has … free, but the sync needs …**\
Free space on the side that the message names.

**this host syncs with the server …, and the exchange in … never did**\
To bring the two together, add `--remote` with that server. To leave the server, use `--remote none`.

**another computer is syncing with the server right now**, **another computer is sending the host … right now**\
Nothing to do. The next sync goes on. A lock that a broken connection left behind is taken over after 10 minutes.

**the clock of the server … and the one of this host differ by …**\
Set both clocks. When a shared file was changed on two hosts, the later change is used.

**other accounts of the server … can write to …**, **other users of this computer can write to …**\
Whoever can write there can run programs as you on every host. If nobody else uses the folder, run the command in the
message.

## Host names

**the name … is taken on the exchange by …**\
Another host has this name, so this one got another. If that entry is this computer from before a new installation,
take it back with the command in the message.

**the host name … is already used on the exchange by …**, **… belongs to another install**\
Another computer, another user or another home folder on this computer has the name; the message says which. Give this
host its own name with `claude-exchange install --host NAME`. Or take the name over with `--host` and that name, when
the other install is gone or its home folder has moved.

**… was last written from the home folder …, which has the same settings as the one here**\
There are two home folders on this computer with one setup, because one is a copy of the other. In the copy, run
`claude-exchange install --host NAME` with a new name. In the one that keeps the name, run the same command with the
old one.

**another computer writes … as this same host**\
One of the two is a copy of the other, for example a cloned disk. On the copy, run
`claude-exchange install --host NAME` with a new name, and then on the computer that keeps the name the same command
with the old one. After you restored a computer from a backup, only the second command is needed.

**two installs use the host name …**\
Two computers with the same name were connected through different folders. Give one of them another name.

**the host … was removed on the server; to remove it here too, delete the folder hosts/…**\
Somebody deleted this host on the server. Your copy is kept until you delete it yourself.

## Syncing

**since … nothing new of this host reaches the exchange, because every sync fails: …**, **nothing new of this host
reaches the server: …**\
The end of the message says why. It goes away when `claude-exchange sync` works.

**cannot read the folder …**, **cannot read …: permission denied**, **… syncs in a row, since …, could not mirror …**\
Your user may not read this file or folder; everything else is copied, and the earlier copy of it stays. `doctor`
prints the command that repairs it. On Windows it is usually this one, in a terminal as administrator:

```powershell
icacls "C:\path\to\the\folder" /reset /T
```

It gives the folder the permissions of the folder above it. On Linux the owner or the mode is wrong. Then run
`claude-exchange sync` as your normal user: a sync as administrator or root can read the folder anyway and does not
settle the message. A file that another program had open for a moment is copied by the next sync.

**another sync is already running**\
Nothing to do.

**the exchange is full, so not everything was copied**\
Free some space. The next sync copies the rest.

**the Claude folder … is missing**\
Set `claude_dir` in the `config.json` that the message names.

**Left out of the scratch archive: …**\
Build folders, caches, large files and what is over the limit for a session are not copied. This is normal. The list
is in `hosts/<host>/state/scratch-left-out.json` on the exchange.

**skipped …: it is a link; put the file or folder itself there to have it on the exchange**\
Links in the Claude folder are not followed, except linked folders directly in `skills`, `agents` or `commands`. When
your `CLAUDE.md` or `settings.json` is a link into another folder, the other hosts do not see it.

**… files are left out, because their names do not work on every system**\
For example, two names that differ only in capital letters. Rename one of them.

**… is a link …; what it stands for is neither synced nor deleted**, **… on this computer is a link**\
A link in the exchange is not followed. Put the file or folder itself there.

**exchange.json is not a valid JSON object**, **exchange.json has entries that are ignored: …**\
Correct the file at the top of the exchange. A path in `skip` is relative to the Claude folder and has `/` between
folders.

**kept … files of claude/…, which exchange.json skips**\
The originals are gone, so these copies may be the last ones. Delete them by hand if you do not need them.

## Shared files and conflicts

**the host … is writing to the exchange right now**\
Try again in a moment. A lock that was left behind is taken over after 2 minutes, or at once when the
program that held it was killed on this computer.

**… was changed on two hosts at once; the other version is in …**, **changed on both sides: …**\
The later version is used, the other one is kept in `.conflicts/`. Run `/claude-exchange status` and let Claude merge
them. Or edit the file yourself and delete the copy; the next sync deletes it on every host.

**it was restored or made again; nothing counts as deleted**, **the folder … was lost, made again or restored on one
side**\
The program noticed that a folder came back from a backup, and deletes nothing because of it. Files that you deleted
since the backup can be back; delete them again.

**the folder … of the exchange here cannot be written**, **the folder … on server … cannot be written**\
It belongs to another account. Give yours the right to write there.

**the inbox of … already has …**\
Take another name, or send it again with `--overwrite`.

## The review page

**No graphical session here; ask in the terminal instead.**\
Claude goes on in the terminal. With `--no-open` the command prints the address without a browser; it works only in a
browser on the same computer.

**No answer; nothing was recorded.**\
The page was open for its whole time, 60 minutes at most, or the command was stopped. Start the comparison again.

**a review page of this host is already open and waits for its answer**\
Answer that one, or stop the command that shows it.

## Versions

**the exchange has version …, this program is …**\
The next session start or sync updates this host. With `"self_update": false` in `config.json` it stays as it is until
you run `install` with the program in `bin/` of the exchange, or set it to `true` and run `claude-exchange sync`.

**Hosts stay at the old version after `uv tool upgrade`**\
Run `claude-exchange sync` on the host with the upgrade, then `claude-exchange status`. With version 1.4.5 or earlier
that command is needed once; later ones find the package by themselves. The line "Package on this computer" says which
version the package has and why it does not go to the exchange. Without that line there is no package that counts: `uvx`
does not, so run `uv tool install claude-exchange` and then `claude-exchange sync`.

**claude-exchange … from the package on this computer waits, and … goes on: …**\
The command worked, with the version that was installed before. The end of the message says what is in the way, for
example an exchange that is not mounted. Run `claude-exchange sync` when that is settled.

**claude-exchange … from the package on this computer does not replace …: self_update is off**\
`"self_update": false` in `config.json` keeps the program of this host as it is. Run `claude-exchange install` to replace
it once. To switch automatic updates on again, set it to `true` in that file and run `claude-exchange sync`; the message
names the file, on Linux `~/.config/claude-exchange/config.json`, on Windows `%APPDATA%\claude-exchange\config.json`. For
the other hosts, `claude-exchange deploy` puts
the version on the exchange.

**the command claude-exchange in a terminal is …, an earlier copy with version …**\
A program that you copied or linked yourself comes first on `PATH`. Nothing updates it. Delete that file; the message
says what to use instead.

**… packages are installed; the one with the highest version counts, …**\
claude-exchange is installed with more than one of uv, pipx and pip. That works. To have only one that you upgrade, run
the commands in the message. Of the same version, the package of uv counts. When the command `claude-exchange` is gone
after that, run `uv tool install --force claude-exchange`.

**The package of claude-exchange … on this computer was not put on the exchange: …**\
The sync itself worked, and the next one tries again.
- *it is not complete*: an upgrade was running at that moment. If the message stays, run the command in it, with uv
  `uv tool install --reinstall claude-exchange`.
- *other users can write to …*: every host would run a program that somebody else can change. Run the `chmod` in the
  message. On Windows, install the package in a folder of your user, where uv puts it by default.
- *… belongs to another user*: install the package with your own user.

**the server … has claude-exchange …, and the next sync would bring that back**\
You tried to deploy an older release. A server keeps the higher version.
