# Install claude-exchange: instructions for Claude Code

This page is for a Claude Code session whose user asked for the install. The user can follow it by hand too. Carry out
the steps yourself and report each result. The user's own rules for installing skills and MCP servers, for example in
`CLAUDE.md`, come first.

claude-exchange connects the Claude Code installs of one person. Each of them is a *host*: an operating system on a
computer. The *exchange* is the folder that connects the hosts. Each host copies its Claude data there, and every host
can read it.

## 1. Find the program

With [uv](https://docs.astral.sh/uv/), run `uv tool install claude-exchange`. The command `claude-exchange` then works in
any folder. When the shell does not find it, run `uv tool update-shell` and open a new shell. When uv says
`Executable already exists: claude-exchange`, remove the earlier package with `pipx uninstall claude-exchange` or
`pip uninstall claude-exchange` and run the command again. `uv tool upgrade --all` later brings new versions to every
host.

When `~/.local/share/claude-exchange/claude-exchange` (Windows: `%LOCALAPPDATA%\claude-exchange\claude-exchange.exe`) is
there already, this host is set up. Then run `claude-exchange sync` after the install with uv: the new version replaces
the earlier program and keeps the settings, the name of the host and the exchange. Go on with [Check](#5-check).

Without uv, work in the folder of the unpacked release, the one with this file and `VERSION`. The program is

- Linux on x86-64: `./claude-exchange-linux-amd64`
- Linux on ARM64: `./claude-exchange-linux-arm64`
- Windows: `.\claude-exchange-windows-amd64.exe`

It is called `claude-exchange` below. Run `claude-exchange help init` once to see the options.

## 2. Ask the user, in one prompt

- **Is there an exchange already?** If yes, this host joins it. If no, this is the first host.
- **Where is it, or where should it be?**
  - a folder that every host can reach: a partition that the operating systems of this computer share, or a mounted
    network share
  - a folder on a server or NAS over SSH
  - both: a shared partition that is also synced with a server, where other computers join

Tell the user before you go on:

- Conversations, settings and MCP server definitions are copied to the exchange **with the API keys in them**. Login
  tokens and account data of Claude Code are never copied.
- Whoever can write to the exchange can run programs as the user on every host. So the folder, and the account on a
  server, must be the user's alone.

## 3. Prepare the place

- **A partition**: see [A partition for several operating systems](#a-partition-for-several-operating-systems).
- **A network share**: it must be mounted on every host, always at the same place, before Claude Code starts. Check it
  with `findmnt` on Linux and `Get-PSDrive` on Windows.
- **A server**: this must work without a question, with `nas` being a name from `~/.ssh/config` or `user@address`:

  ```
  ssh -o BatchMode=yes nas true
  ```

  If it does not, ask the user to set up a key and to connect once by hand with `ssh nas`. Never accept the key of a
  server or store a password without the user's agreement. The folder above the new one must exist on the server.

Use a folder on a server either over SSH or as a network share, not both.

## 4. Create the exchange, or join it

Run it with `--dry-run` first and look at what it would do. Then run it without. The dry run does not contact the
server: the name of the host can still change, and problems with the server show only in the real run.

`--share` names a folder, `--remote` a folder on a server. When a shared folder is also synced with a server, the
systems that reach the folder name both on one line; other computers name only `--remote`.

**The first host** creates it, with one of these lines. The folder must be new or empty.

    claude-exchange init --share /mnt/shared/claude-exchange
    claude-exchange init --remote nas:/share/claude-exchange
    claude-exchange init --remote nas:/share/claude-exchange --share /mnt/shared/claude-exchange

**Every other host** joins it, with one of these lines and the path that the folder has there:

    claude-exchange install --share /mnt/shared/claude-exchange
    claude-exchange install --remote nas:/share/claude-exchange
    claude-exchange install --remote nas:/share/claude-exchange --share /mnt/shared/claude-exchange

Options of both:

- `--host NAME`: the name of this host. Without it the name is the operating system, for example `fedora` or
  `windows`; when that is taken, the name of the computer is added, or a number. If this is a computer that was
  installed again, ask the user whether to take its earlier name back with this option. Do it only when no other
  computer uses the name.
- `--method auto|rsync|scp`: how files go to the server.
- `--no-scheduler`: no sync every 15 minutes and no last sync at shutdown; the session hooks still sync.

Both can run again at any time; every step checks first. A step that begins with `FAILED` says what to do. When the
`claude` command was not found, run the printed line for the MCP server yourself.

## 5. Check

1. Check the setup with the command `doctor` of the installed program. Every `PROBLEM` comes with its fix.
   - Linux: `~/.local/share/claude-exchange/claude-exchange doctor`
   - Windows (PowerShell): `& "$env:LOCALAPPDATA\claude-exchange\claude-exchange.exe" doctor`
2. Tell the user:
   - to restart Claude Code, because hooks and MCP servers load when a session starts
   - to run `/claude-exchange` in the new session for the first comparison
   - after the first host: what to run on the other hosts. The output of `init` has the line.

## What the installer changes

- the program: `~/.local/share/claude-exchange/`, on Windows `%LOCALAPPDATA%\claude-exchange\`
- its settings: `~/.config/claude-exchange/config.json`, on Windows `%APPDATA%\claude-exchange\config.json`
- its state: `~/.local/state/claude-exchange/`, on Windows `%LOCALAPPDATA%\claude-exchange\state\`; with a server the
  local copy of the exchange is in there
- the skill: `~/.claude/skills/claude-exchange`
- two hooks in `~/.claude/settings.json`, SessionStart and SessionEnd, after a backup as
  `settings.json.bak-exchange-YYYYMMDD`
- the MCP server `claude-exchange` at user scope, through `claude mcp add-json`; one that you registered with another
  copy of the program, or with uvx, is switched to the installed program and keeps its variables (`env`)
- a systemd user timer and a user service for a last sync at shutdown, on Windows the scheduled task
  `ClaudeExchangeSync`

Something else that has one of these names is left alone. The installer names it and says what to do.

## A partition for several operating systems

Use a partition that all of them can write, for example NTFS with the label `SHARED`. The exchange is the folder
`claude-exchange` on it.

### Linux

The partition must be mounted from `/etc/fstab`, so that it is there after every boot. The place must be final before
you create or join the exchange, because the installer records it. The example uses `/mnt/shared`.

1. Look at what is there: `findmnt /mnt/shared` and `grep -n /mnt/shared /etc/fstab`. When it is mounted, has a line
   in `/etc/fstab`, and `touch /mnt/shared/.write-test && rm /mnt/shared/.write-test` works, close it to other accounts
   with `chmod 700 /mnt/shared`, if the user wants that, and go on with
   [Create the exchange, or join it](#4-create-the-exchange-or-join-it).
2. Find the partition and its UUID with `lsblk -f`. Look whether the desktop has mounted it somewhere else for now,
   for example under `/run/media`. When more than one partition could be meant, ask the user.
3. Write the line for `/etc/fstab`, with the UUID and the numbers from `id -u` and `id -g`:

   ```
   UUID=<uuid> /mnt/shared ntfs3 uid=<uid>,gid=<gid>,umask=077,windows_names,noatime,nofail,x-systemd.before=user@<uid>.service,x-systemd.device-timeout=15s 0 0
   ```

   The last two options keep the partition mounted until the last sync at shutdown is done, and let a login wait at
   most 15 seconds when the disk is missing. When a line is there without them, `claude-exchange doctor` prints it as
   it should be.

   When `modinfo ntfs3` finds nothing, use the type `ntfs-3g` (package `ntfs-3g`). For exFAT, use the type `exfat` and
   leave out `windows_names`.
4. Ask the user once. Show the line and say that adding it and mounting the partition needs administrator rights. One
   yes covers all commands of the next point.
5. Then run these, leaving out what is done already:

   ```
   sudo cp /etc/fstab /etc/fstab.bak-exchange-$(date +%Y%m%d)
   sudo mkdir -p /mnt/shared
   echo '<the line>' | sudo tee -a /etc/fstab
   sudo systemctl daemon-reload
   sudo umount <the other place>    # only when it was mounted there
   sudo mount /mnt/shared
   chmod 700 /mnt/shared
   ```

   The `chmod` keeps other accounts of the computer out: `ntfs3` opens the partition to them in spite of `umask`.
   When `sudo` cannot ask for its password in this session, give the user the commands as one block for a terminal,
   and wait. Check again as in point 1.
6. When the user says no, change nothing. Say that the exchange then works only while the partition happens to be
   mounted, and go on only when it is mounted now.

When the mount fails because of hibernation or an unclean file system, Windows was hibernated or shut down with Fast
Startup. Never force it: no `ntfsfix`, no `remove_hiberfile`, no `force`. The user has to start Windows and shut it
down fully: hold Shift while choosing Shut down.

### Windows

`Get-Volume -FileSystemLabel SHARED` in PowerShell shows the drive letter. The exchange is then, for example,
`D:\claude-exchange`.

## When something fails

- **The server refuses the login**: the program cannot type a password or a passphrase. The user needs a key that
  works without a question, or ssh-agent.
- **The server is not known to ssh**: the user connects once by hand and compares the key.
- **"belongs to another install" or "is already used on the exchange"**: another host has this name; that
  can be another home folder on this computer. Use `--host` with a new one, or with the same one when the other
  install is gone.
- **"another computer writes … as this same host"**: a copied home folder or a cloned disk. Run
  `claude-exchange install --host NAME` with a new name on the copy, and then with the old name on the computer that
  keeps it.
- **`settings.json` looks wrong**: compare it with the backup beside it.

## Later

- **Update**: run `uv tool upgrade claude-exchange` on one host, or upgrade the package there with pipx or pip. The next
  sync of that host puts the new version on the exchange; any command, such as `claude-exchange sync`, does it at once.
  From version 1.4.5 or earlier, that command is needed once. Without a package, run
  `deploy` with the program of a new release that you unpacked. Every host updates itself at its next session start or
  sync.
- **Stop using a server**: `claude-exchange install --remote none`. This host goes on with its folder or local copy, and
  nothing is deleted.
- **Leave out more**: a file `exchange.json` at the top of the exchange, for example `{"skip": ["skills/private"]}`,
  with paths of the Claude folder that no host copies.
- **Uninstall**: `claude-exchange uninstall`, then `uv tool uninstall claude-exchange`. The exchange, the settings, the
  state and the backups of `settings.json` stay; the output names them.
