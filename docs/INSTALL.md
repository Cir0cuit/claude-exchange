# Install claude-exchange

For a person or for a Claude Code session. A session carries out the steps
itself and reports each result; it asks the user once before it uses
administrator rights.

A *host* is one Claude Code install: an operating system on a computer. The
*exchange* is the folder that connects the hosts. It can be

- a folder that every host can reach: a partition that the operating systems of
  one computer share, or a mounted network drive, or
- a folder on a server that is reached over SSH, for example a NAS.

Below, `claude-exchange` stands for the program of the release:
`./claude-exchange-linux-amd64`, `./claude-exchange-linux-arm64` or
`.\claude-exchange-windows-amd64.exe` in the unpacked folder.

## 1. Prepare the place

- **Server**: `ssh -o BatchMode=yes nas true` must work without a question,
  with `nas` being a name from `~/.ssh/config` or `user@address`. Port, key and
  user belong into that file. The folder above the new one must exist.
- **Network drive**: mount it on every host, always at the same place, before
  Claude Code starts.
- **Shared partition**: see "A partition for several operating systems" below.

Use a folder on a server either over SSH or as a network drive, not both.

## 2. Create the exchange, once, on the first host

    claude-exchange init --share /mnt/data/claude-exchange
    claude-exchange init --remote nas:/share/claude-exchange

One of the two lines. The folder must be new or empty. With `--remote` this
host keeps a local copy; add `--share FOLDER` to sync a folder exchange with
the server, for example a shared partition that other computers join through the
server.

## 3. Join from every other host

Unpack the release there too, then run the same form:

    claude-exchange install --share /mnt/data/claude-exchange
    claude-exchange install --remote nas:/share/claude-exchange

## 4. Check

1. Run the doctor with the installed program: Linux
   `~/.local/share/claude-exchange/claude-exchange doctor`, Windows
   `%LOCALAPPDATA%\claude-exchange\claude-exchange.exe doctor`. Every `PROBLEM` comes
   with its fix.
2. Restart Claude Code: hooks and MCP servers load at session start. The new
   session starts with a `[claude-exchange]` block.
3. Run `/claude-exchange` in it for the first comparison.

## Options of init and install

- `--host NAME`: the name of this host. Without it the name is the operating
  system (`fedora`, `windows`, with `-root` for root). When the exchange has an
  entry of that name already, the computer's name is added, or a number.
- `--method auto|rsync|scp`: how files go to the server.
- `--no-scheduler`: no sync every 15 minutes; the session hooks still sync.
- `--dry-run`: show what would be done.

Both can be run again at any time; every step checks first.

**After a new installation of a computer** its old entry is still on the exchange.
`claude-exchange install --host NAME` with the old name takes it over. Do that only
when no other computer uses that name.

**A copied home folder or a cloned disk** brings the name of the first computer
along. Run `claude-exchange install --host NAME` with a new name on the copy, before
its first sync if possible. `claude-exchange` stops syncing a mirror that two
computers write; `claude-exchange doctor`, `claude-exchange status` and every new
session then say so.

**To stop using a server** on one host: `claude-exchange install --remote none`. The
exchange stays where it is on this side, and nothing is deleted.

## What the installer changes

- `config.json` in `~/.config/claude-exchange/`, on Windows
  `%APPDATA%\claude-exchange\`
- the program in `~/.local/share/claude-exchange/`, on Windows
  `%LOCALAPPDATA%\claude-exchange\`
- the skill in `~/.claude/skills/claude-exchange`
- two hooks in `settings.json` (SessionStart, SessionEnd), after a backup as
  `settings.json.bak-exchange-YYYYMMDD`
- the MCP server `claude-exchange` at user scope, through `claude mcp add-json`. When
  the `claude` command is not found, the installer prints the line to run.
- a systemd user timer and a last sync at logout, on Windows the scheduled task
  `ClaudeExchangeSync`

A hook, skill, MCP server, unit or task that only has one of these names and was made
by something else is left alone, also by `uninstall`. The installer names it and says
what to do.

The user's own rules for installing skills and MCP servers, for example in
`CLAUDE.md`, come first: a session applies them before it runs the installer.

## Update

Unpack a new release on one host and run `claude-exchange deploy` in it. Every host
updates itself at its next session start or sync.

## A partition for several operating systems

Use a partition that all of them can write, for example NTFS with the label
`SHARED`. The exchange is then `claude-exchange` at its top. In the steps,
`<share>` is that folder.

**Linux**

The partition has to be mounted at `/mnt/shared` from `/etc/fstab`, so that
it is there after every boot. The installer records the folder, so the mount
must be final before step 2. For a Claude Code session: this is part of the
install. Ask the user once, then run the commands yourself.

1. Check what is there: `findmnt /mnt/shared` and
   `grep -n /mnt/shared /etc/fstab`. If the partition is mounted at
   `/mnt/shared`, `/etc/fstab` has a line for it, and `touch
   /mnt/shared/.write-test && rm /mnt/shared/.write-test` works, go to step 2,
   or to step 3 when `<share>/.cx-root` exists: then the exchange is there.
2. Otherwise find the partition: `lsblk -f` (or `blkid -L SHARED`) gives the
   device and its UUID. `findmnt -S LABEL=SHARED` shows whether the desktop
   has mounted it somewhere else for now, for example under `/run/media`.
3. Prepare the `/etc/fstab` line, with the UUID found and the user's own uid
   and gid (`id -u`, `id -g`):

   ```
   UUID=<uuid> /mnt/shared ntfs3 uid=<uid>,gid=<gid>,umask=022,windows_names,noatime,nofail 0 0
   ```

   If the kernel has no `ntfs3` driver (`modinfo ntfs3` fails), use the type
   `ntfs-3g` instead (package `ntfs-3g`); the options stay the same.
4. Ask the user ONCE. Show the line and ask: "May I add this line to
   /etc/fstab and mount the shared partition at /mnt/shared? This needs
   administrator rights." One yes covers every command of point 5. Do not
   ask again for each command.
5. After the yes, run these yourself, in this order:

   ```
   sudo cp /etc/fstab /etc/fstab.bak-exchange-$(date +%Y%m%d)
   sudo mkdir -p /mnt/shared
   echo '<the line from point 3>' | sudo tee -a /etc/fstab
   sudo systemctl daemon-reload
   sudo umount <the other mount point>    # only if point 2 found one
   sudo mount /mnt/shared
   ```

   Leave out what is already done, for example the mount when the
   partition is at `/mnt/shared` already and only the fstab line is missing.
   If `sudo` cannot ask for its password inside this session, give the user
   these commands as one block to run in a terminal, wait until the user
   says it is done, and go on from there. That is still now, not at the end.
   Then check as in point 1: mounted at `/mnt/shared` and
   writable.
6. If the user says no: do not change `/etc/fstab`. Say in one line that
   the exchange then works only while the partition happens to be mounted.
   Go on only if it is mounted somewhere right now; the installer will use
   that folder and name the missing fstab line in its `fstab` step.
7. If the mount fails with a message about an unclean file system or
   hibernation, Windows was hibernated or shut down with Fast Startup. Do not
   force the mount (no `ntfsfix`, no `remove_hiberfile`, no `force`). Tell
   the user to start Windows and shut it down fully (hold Shift while
   choosing Shut down), then try again.

**Windows**

PowerShell `Get-Volume -FileSystemLabel SHARED` shows the drive letter; the
exchange is then `<drive>:\claude-exchange`.

## What is copied, and what never leaves the host

Copied to `hosts/<host>/` on the exchange, readable by every host:

- the Claude config folder: `CLAUDE.md`, `settings.json`, skills, agents,
  commands, rules, hooks, memories, plugin lists, transcripts, history
- MCP server definitions from `.claude.json`, **including any API keys and
  headers in them**
- per project: `CLAUDE.md`, `.mcp.json` and the project's `.claude` settings,
  rules, agents, commands and skills
- scripts, notes and results from session scratch folders: files up to 2 MB,
  up to 32 MB per session (48 MB with scripts and notes), and only while more
  than 1 GB is free on the exchange

Never copied:

- login tokens (`.credentials.json`) and the account, OAuth and id fields
  of `.claude.json`, including its backups (`.claude.json.backup*`) when
  they sit in the Claude config folder
- caches, session environments, shell snapshots, telemetry, usage data,
  debug logs, downloads, IDE and browser state
- installed plugin code (only the plugin lists are copied)
- from scratch folders: build folders, compiled files, Python environments,
  package caches and browser profiles; `hosts/<host>/state/scratch-left-out.json`
  lists what was left out
- `*.key`, `*.lock`, `*.sock`, `*.tmp` files, and `.git`, `node_modules`,
  `__pycache__` folders

Links in a project folder are followed only inside the project, and from an
instruction file to another `.md` file. `skip` in `exchange.json` at the top of
the exchange leaves out more, for example `{"skip": ["skills/private"]}`.

## Uninstall

`claude-exchange uninstall` removes the hooks, the MCP server, the scheduler, the
program and the skill. The exchange, `config.json` and the state stay. If the host
does not come back, delete its folder `hosts/<host>` on the exchange, on a server and
in each local copy too.

## Troubleshooting

- **The server refuses the login**: `claude-exchange` cannot type a password or a
  passphrase. Set up a key that works without a question, or load it into ssh-agent,
  and test it with `ssh -o BatchMode=yes nas true`.
- **The server is not known to ssh yet**: connect once by hand with `ssh nas` and
  check the key it shows.
- **"... belongs to another install"**: another host uses this name. Give this
  one its own with `claude-exchange install --host NAME`, or take the name over with
  `claude-exchange install --host <that name>` when the other install is gone.
- **"another computer writes ... as this same host"**: a copied computer, see "Options
  of init and install". When no other computer uses the name, for example after this
  one was restored from a backup, run `claude-exchange install --host <its name>`.
- **Linux cannot mount the partition, or mounts it read-only**: Windows left it in
  use (hibernation or Fast Startup). Shut Windows down fully and try again; never
  force the mount.
- **The partition is gone after a reboot**: its line in `/etc/fstab` is missing.
- **Something is wrong in `settings.json`**: compare it with the backup beside it.
- **The exchange, or one folder of it, was restored from a backup or repaired**:
  nothing to do. The next syncs bring the hosts up to date, and with a server also
  the shared files. Files that were deleted since the backup can be back too.
