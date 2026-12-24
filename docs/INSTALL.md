# Installing claude-exchange on this OS

This file is for a Claude Code session on an operating system where the
exchange is not installed yet. Follow it step by step and report each result
to the user. You carry out every step yourself, in this order, the mount of
the shared partition included. Commands that need administrator rights need
the user's yes first: ask once, as step 1 says, then run them yourself.

The exchange folder is `claude-exchange` at the top of a partition labelled
`SHARED`. Below, `<share>` means that folder, for example
`/mnt/shared/claude-exchange` on Linux or `E:\claude-exchange` on Windows.

## 1. Check the shared partition

The partition must be mounted and writable.

**Linux**

The partition has to be mounted at `/mnt/shared` from `/etc/fstab`, so that
it is there after every boot. Setting this up is part of the install and it
is your job: you ask the user once, then you run the commands yourself, now.
Do not hand the commands to the user as a suggestion, and do not leave the
mount for the end of the install. The installer records the folder it is run
from, so the mount must be final before step 3.

1. Check what is there: `findmnt /mnt/shared` and
   `grep -n /mnt/shared /etc/fstab`. If the partition is mounted at
   `/mnt/shared` and `/etc/fstab` has a line for it, check that
   `<share>/.cx-root` exists and that `touch <share>/.write-test && rm
   <share>/.write-test` works, then go to step 2.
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
   Then check as in point 1: mounted at `/mnt/shared`, `.cx-root` there,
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

PowerShell `Get-Volume -FileSystemLabel SHARED` shows the drive letter
Windows assigned; `<share>` is then `<drive>:\claude-exchange`, and
`<share>\.cx-root` must exist.

## 2. Follow the user's own install rules

Read the user's global `CLAUDE.md` (`~/.claude/CLAUDE.md`). If it has rules
for installing skills or MCP servers (a check before installing, for
example), apply them first; what the user built themselves is installed
directly, without such a check. The installer adds:

- the skill in `<share>/skill/exchange` (one `SKILL.md` file),
- a user-scope MCP server named `exchange` that runs the local `cx mcp`,
- two hooks in `settings.json` (SessionStart, SessionEnd).

The complete source of `cx` is in `<share>/src` for inspection. Stop and ask
the user if their rules reject anything.

## 3. Run the installer

- Linux: `<share>/bin/cx-linux-amd64 install`
- Windows: `<drive>:\claude-exchange\bin\cx-windows-amd64.exe install`

Add `--dry-run` first to see what it would do without changing anything.
Options:

- `--host NAME`: the name this OS uses on the share. The default is the
  distribution ID from `/etc/os-release` on Linux (with `-root` added when
  run as root), and `windows` on Windows. Choose another name when two
  installs would get the same one, for example a second Linux user or a
  second Linux distribution with the same ID. Names use `a-z`, `0-9` and `-`.
  The installer refuses a name the share already uses for another OS or user
  unless you pass `--host` with it explicitly.
- `--share PATH`: the share folder, when the installer is not run from it.
- `--no-scheduler`: no periodic sync; the session hooks still sync.

The installer prints one line per step:

1. **share, host**: finds `<share>` and picks the host name.
2. **config**: writes `config.json` (Linux `~/.config/claude-exchange/`,
   Windows `%APPDATA%\claude-exchange\`). When Claude Code's folder comes
   from the `CLAUDE_CONFIG_DIR` variable, its path is recorded there, so the
   timer and the scheduled task, which do not see that variable, sync the
   same folder.
3. **binary**: copies `cx` to Linux `~/.local/share/claude-exchange/cx`,
   Windows `%LOCALAPPDATA%\claude-exchange\cx.exe` and `cxw.exe` (the same
   program without a console window, for the scheduled task).
4. **skill**: copies the skill to `~/.claude/skills/exchange`.
5. **hooks**: backs up `settings.json` and adds the SessionStart and
   SessionEnd hooks. Nothing else in the file changes. If `settings.json` is
   a link (into a dotfiles folder, for example), the file it points to is
   edited and the link stays.
6. **mcp**: runs `claude mcp add-json --scope user exchange …`. If the
   `claude` command is not found it prints the exact command; run it (in
   PowerShell, type `claude --%` followed by the rest of the printed line).
7. **scheduler**: Linux: systemd user timer `claude-exchange-sync.timer`
   (every 15 minutes) and `claude-exchange-final.service` (a last sync at
   logout, after waiting for a sync that is still running). Windows:
   scheduled task `ClaudeExchangeSync` (every 15 minutes, also on battery).
8. **fstab** (Linux): says whether the share's mount point is in
   `/etc/fstab`. After step 1 it is. If it prints a line to add instead, the
   mount is not permanent yet: do step 1 now (ask once, then run the
   commands yourself) and run the installer again from `/mnt/shared`. Do not
   pass the line on to the user as something to do later. The installer
   itself never edits system files.
9. **sync**: mirrors this OS to the share for the first time and prints the
   status. If this OS's folder on the share was filled by an earlier mirror
   tool, the first sync removes from it what `cx` never copies (backups,
   account files, login tokens, caches) and files whose source is gone, and
   lists each removal. Every OS cleans only its own folder, at its own first
   sync.

Running `install` again is safe: every step checks before it changes anything.

## 4. Verify

1. Run the local binary's doctor: Linux `~/.local/share/claude-exchange/cx
   doctor`, Windows `%LOCALAPPDATA%\claude-exchange\cx.exe doctor`. Lines
   read `ok` or `warning` (for example: no periodic sync after
   `--no-scheduler`); each `PROBLEM` line comes with its fix.
2. `claude mcp list` shows `exchange` as connected.
3. Tell the user to restart Claude Code: hooks and MCP servers load only at
   session start. The new session starts with a `[claude-exchange]` block.
4. In the new session, run `/exchange`. It lists only the real choices and
   asks once; the first review on an OS can open a local page in the
   browser.

## What is mirrored, and what never leaves this OS

Copied to `<share>/hosts/<host>/`, readable by every OS on this computer:

- the Claude config folder: `CLAUDE.md`, `settings.json`, skills, agents,
  commands, rules, hooks, memories, plugin lists, transcripts, history
- MCP server definitions from `.claude.json`, **including any API keys and
  headers in them**
- per project: `CLAUDE.md`, `.mcp.json` and the project's `.claude` settings,
  rules, agents, commands and skills
- scripts, notes and results from session scratch folders: files up to 2 MB,
  up to 32 MB per session (48 MB with scripts and notes), and only while more
  than 1 GB is free on the partition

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
- the scratchpad backups in `resurrect/scratch`
- `*.key`, `*.lock`, `*.sock`, `*.tmp` files, and `.git`, `node_modules`,
  `__pycache__` folders

## Uninstall

Run `uninstall` with the local binary or the one in `<share>/bin`. It
removes the hooks, the MCP registration, the scheduler, the local binary and
the skill. On Windows a copy that is still running cannot be deleted; it is
renamed to `cx.exe.old` and listed, and the next install or update removes
it. It keeps this OS's mirror on the share and the local config and
state; delete those by hand if they are no longer wanted.

## Troubleshooting

- **"cannot find the shared partition"**: run the installer from
  `<share>/bin`, or pass `--share <share>`. The folder must contain `.cx-root`.
- **Linux cannot mount the partition, or mounts it read-only**: Windows left
  it in use (hibernation or Fast Startup). Shut Windows down fully and try
  again; never force the mount.
- **The partition is gone after a reboot**: the `/etc/fstab` line of step 1
  was never added. Do step 1 now: ask once, then add the line and mount it.
- **Something went wrong in `settings.json`**: the installer's backup is
  `settings.json.bak-exchange-YYYYMMDD` next to it in the Claude config folder
  (`~/.claude`). Compare before restoring.
- **The host name is wrong**: run `install --host NAME` again with the right
  name. The mirror under the old name stays on the share until deleted by hand.
- **"the share folder … belongs to another install"**: the host name in the
  config (or in `CX_HOST`) is the name of another OS on the share, so `cx`
  refuses to sync rather than overwrite that OS's mirror. Give this OS its
  own name with `install --host NAME`, or take the name over with
  `install --host <that name>` when the other install is gone.
- **The share was restored from an image or repaired by chkdsk**: nothing to
  do; the next sync notices and copies what is missing or old. A sync also
  compares every file against the share once a day.
