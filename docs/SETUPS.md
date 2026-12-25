# Setups

How to connect your hosts, step by step. A *host* is one Claude Code install: an operating system on a computer. The
*exchange* is the folder that connects the hosts. On it, every host has a folder of its own, `hosts/<name>`: its
*mirror*.

- [A partition for the operating systems of one computer](#a-partition-for-the-operating-systems-of-one-computer)
- [A network share](#a-network-share)
- [The last sync](#the-last-sync): what happens at shutdown and logout
- [A server or NAS over SSH](#a-server-or-nas-over-ssh)
- [A folder that is also synced with a server](#a-folder-that-is-also-synced-with-a-server)
- [Later changes](#later-changes): add a host, change its name, move the exchange, leave

With [uv](https://docs.astral.sh/uv/), run `uv tool install claude-exchange` on every host first. On a host that is set
up already, also run `claude-exchange sync` once: the package replaces the earlier program, and the settings stay.

Without uv, `claude-exchange` in the commands below stands for the program in an unpacked
[release](https://github.com/Cir0cuit/claude-exchange/releases): `./claude-exchange-linux-amd64`,
`./claude-exchange-linux-arm64` or `.\claude-exchange-windows-amd64.exe`.

`init` creates an exchange, once. `install` joins it, on every other host. With `--dry-run` at the end, both say what
they would do and change nothing. Both can be run again at any time. Restart Claude Code afterwards: a session that runs
already has neither the hooks nor the MCP server.

## A partition for the operating systems of one computer

Use a partition that all of them can write: NTFS when Windows is one of them. In the example its label is `SHARED`,
and Linux mounts it at `/mnt/shared`. Your user must have the same number (`id -u`) in every Linux.

### Linux: mount it at every boot

1. Find the UUID of the partition:

   ```bash
   lsblk -f
   ```

   If it shows the partition mounted somewhere else, for example under `/run/media`, unmount it there:
   `sudo umount <that place>`.

2. Find your user and group number with `id`. The lines below have 1000 for both, also in `user@1000.service`.

3. Add the line for the file system to `/etc/fstab`, with your UUID and numbers. NTFS:

   ```
   UUID=<uuid> /mnt/shared ntfs3 uid=1000,gid=1000,umask=077,windows_names,noatime,nofail,x-systemd.before=user@1000.service,x-systemd.device-timeout=15s 0 0
   ```

   If the kernel has no `ntfs3` (`modinfo ntfs3` says so), install the package `ntfs-3g` and use that name for the type.

   exFAT:

   ```
   UUID=<uuid> /mnt/shared exfat uid=1000,gid=1000,umask=077,noatime,nofail,x-systemd.before=user@1000.service,x-systemd.device-timeout=15s 0 0
   ```

   ext4, for Linux systems only:

   ```
   UUID=<uuid> /mnt/shared ext4 noatime,nofail,x-systemd.before=user@1000.service,x-systemd.device-timeout=15s 0 2
   ```

   What the last options do is in [The last sync](#the-last-sync). Leave `x-systemd.device-timeout` out when the disk
   is unlocked with a passphrase at boot: the time to type it would count.

4. Mount it:

   ```bash
   sudo mkdir -p /mnt/shared
   sudo systemctl daemon-reload
   sudo mount /mnt/shared
   ```

5. Close it to other accounts of the computer, and check that you can write. On NTFS and exFAT:

   ```bash
   chmod 700 /mnt/shared
   touch /mnt/shared/test && rm /mnt/shared/test
   ```

   `ntfs3` needs the `chmod`, because it opens the partition to every account in spite of `umask`. It remembers the
   setting.

   A new ext4 partition belongs to root. Make the folder for the exchange yours instead:

   ```bash
   sudo mkdir /mnt/shared/claude-exchange
   sudo chown "$(id -u):$(id -g)" /mnt/shared/claude-exchange
   ```

### Windows: shut down fully

Windows leaves its partitions in use when it hibernates, and Fast Startup does the same at every normal shutdown.
Linux then mounts the partition read-only or not at all.

- To shut down fully once, hold Shift while you choose Shut down, or run `shutdown /s /t 0`.
- To switch hibernation and Fast Startup off for good, run `powercfg /hibernate off` in a terminal as administrator.

Do not force the mount on Linux with `ntfsfix`, `force` or `remove_hiberfile`: that can destroy data of the hibernated
Windows. The same care holds the other way round: do not hibernate Linux and start Windows while the partition is
mounted.

### Create and join

On the first operating system:

```bash
claude-exchange init --share /mnt/shared/claude-exchange
```

On another Linux, mount the partition as above. Then:

```bash
claude-exchange install --share /mnt/shared/claude-exchange
```

On Windows, when the partition is drive `D:`:

```powershell
claude-exchange install --share D:\claude-exchange
```

Keep the drive letter: Windows remembers it when you set it in Disk Management.

## A network share

Every computer mounts the same share (SMB or NFS), always at the same place, before Claude Code starts.

### Linux, SMB

1. Install the package `cifs-utils`.
2. Make a file for the login that only root can read, and write the two lines `username=…` and `password=…` into it:

   ```bash
   sudo install -m 600 /dev/null /etc/nas-credentials
   sudoedit /etc/nas-credentials
   ```

3. Add a line to `/etc/fstab`, with your user and group number from `id`, also in `user@1000.service`:

   ```
   //nas/share /mnt/nas cifs credentials=/etc/nas-credentials,uid=1000,gid=1000,file_mode=0700,dir_mode=0700,nofail,_netdev,x-systemd.before=user@1000.service,x-systemd.mount-timeout=15s 0 0
   ```

4. Mount it:

   ```bash
   sudo mkdir -p /mnt/nas
   sudo systemctl daemon-reload
   sudo mount /mnt/nas
   ```

### Linux, NFS

Your user must have the same number on all computers. Install the package `nfs-common` (Debian / Ubuntu) or `nfs-utils`
(Fedora, Arch), add this line to `/etc/fstab`, and mount it as in step 4 above:

```
nas:/share /mnt/nas nfs nofail,_netdev,x-systemd.before=user@1000.service,x-systemd.mount-timeout=15s 0 0
```

The last two options are explained in [The last sync](#the-last-sync).

The program opens its files on NFS for every account. Use a folder on the server that only your user can enter
(`chmod 700`).

### Windows

Connect the share to a drive letter in the Explorer and tick *Reconnect at sign-in*.

### Create and join on the share

Create the exchange on one computer and join from the others:

```bash
claude-exchange init --share /mnt/nas/claude-exchange
```

```bash
claude-exchange install --share /mnt/nas/claude-exchange
```

```powershell
claude-exchange install --share Z:\claude-exchange
```

Several computers can write at the same time: shared notes and tools are locked for that moment. When the share does
not answer, Claude Code starts without the exchange after a second or two. For a computer that is often away from the
network, use SSH instead: it then has a copy of its own.

## The last sync

On Linux a last sync runs when systemd ends the services of your user:

- **Shutdown and restart**: always, but the exchange must still be mounted then. With `nofail` alone systemd unmounts it
  at the same moment. `x-systemd.before=user@1000.service` keeps it mounted until your services have ended, on a
  partition and on a network share.
- **Logout**: only when your services end with your last session. After `loginctl enable-linger` they go on. The sync
  every 15 minutes goes on too, and the last one comes at shutdown.

The price is that your login after a start waits for the mount. The time limits end that wait when a disk is missing or
a server does not answer. A network share also waits until the network is up. On a computer that is often away from its
network, leave out `x-systemd.before` and `x-systemd.mount-timeout`: what is new since the sync before the shutdown then
reaches the exchange after the next start.

After a change in `/etc/fstab`, run `sudo systemctl daemon-reload`. For a mount unit of your own that has `nofail`, add
`Before=user@1000.service` to its section `[Unit]`. `claude-exchange doctor` says when the order is wrong.

On Windows there is no last sync at shutdown; the scheduled task and the session hooks sync.

## A server or NAS over SSH

Each host works on its own copy, and every sync brings the copy and the server together. So searching, reading and
saving also work offline.

### What the server needs

- an SSH login with a key, for an account that only you use
- a shell and the usual tools; those of busybox, as on many NAS systems, are enough
- rsync 3.0 or newer, if you want the faster transfer
- space for the conversations of all hosts

Nothing is installed there. With rsync on both sides the transfer uses rsync, otherwise scp. Windows always uses scp.

### Log in with a key

Give the server a name in `~/.ssh/config`, on Windows `%USERPROFILE%\.ssh\config`. Port, user and key belong there:

```
Host nas
    HostName 192.0.2.10
    User alex
    IdentityFile ~/.ssh/id_ed25519
```

Make a key if you have none, and bring it to the server. Press Enter at the question for a passphrase, or use a
passphrase only together with ssh-agent: the program never types one, and the sync in the background has to reach the
agent too. The first connection shows the key of the server; compare it before you answer yes.

On Linux:

```bash
ssh-keygen -t ed25519
ssh-copy-id nas
```

On Windows (PowerShell):

```powershell
ssh-keygen -t ed25519
type $env:USERPROFILE\.ssh\id_ed25519.pub | ssh nas "mkdir -p ~/.ssh && cat >> ~/.ssh/authorized_keys"
```

Then this must work without any question:

```bash
ssh -o BatchMode=yes nas true
```

### Create and join

On the first host:

```bash
claude-exchange init --remote nas:/share/claude-exchange
```

The folder must be new or empty, and the folder above it must exist. It becomes readable for your account alone. A
path without `/` at the start is below the login folder: `nas:claude-exchange`. An IPv6 address stands in brackets:
`alex@[2001:db8::10]:/share/claude-exchange`.

On every other host:

```bash
claude-exchange install --remote nas:/share/claude-exchange
```

The first sync can take a while. When it is interrupted, the next one goes on where it stopped.

The local copy of the exchange is in `~/.local/state/claude-exchange/exchange`, on Windows in
`%LOCALAPPDATA%\claude-exchange\state\exchange`.

### Good to know

- What you save on one host is on the server after its next sync and on the others after theirs: every 15 minutes, and
  when a session starts or ends. *Sync now* in Claude Code does it at once.
- Set the clocks of the server and of all computers right. When a shared file was changed on two hosts, the later change is used.
- Use a folder on a server either over SSH or as a network share, not both: a host on the network share does not see
  when another one is syncing.
- To save space on a small computer, leave out the archived scratch folders of the other hosts: write
  `"skip_on_pull": ["scratch"]` in the `remote` part of [config.json](COMMANDS.md#configjson).
- To force one kind of transfer, add `--method rsync` or `--method scp`.

## A folder that is also synced with a server

For a laptop with several operating systems on a shared partition, and other computers that join through the server.

1. Set up the partition as [above](#a-partition-for-the-operating-systems-of-one-computer) and create the exchange on
   it. One that you use already is fine.
2. On one operating system of the laptop, create the exchange on the server too:

   ```bash
   claude-exchange init --remote nas:/share/claude-exchange --share /mnt/shared/claude-exchange
   ```

3. On the other operating systems of the laptop, name both as well, with the path that the folder has there:

   ```powershell
   claude-exchange install --remote nas:/share/claude-exchange --share D:\claude-exchange
   ```

   An operating system without `--remote` goes on using the folder, but the server hears nothing while that one runs.

4. On the other computers:

   ```bash
   claude-exchange install --remote nas:/share/claude-exchange
   ```

## Later changes

These commands work with the installed program too: `~/.local/share/claude-exchange/claude-exchange`, on Windows
`%LOCALAPPDATA%\claude-exchange\claude-exchange.exe`.

### Add a host

Run `uv tool install claude-exchange` there, or unpack the release, and then the same `install` as on the others. The
name of the host is its operating system, for example `fedora` or `windows`. When that name is taken, the name of the
computer is added, or a number. Choose your own with `--host NAME`: lower-case letters, digits and `-`.

### Change the name of a host

```bash
claude-exchange install --host workstation
```

The mirror under the old name stays on the exchange, and the output says what is still addressed to that name. When
you do not need it any more, delete the folder `hosts/<old name>` on the exchange. With a server, delete it on the
server first, then in the local copy or shared folder of every computer.

### Install a computer again

After a new installation, take the earlier name back. Do this only when no other computer uses it:

```bash
claude-exchange install --share /mnt/shared/claude-exchange --host fedora
```

With a server, write `--remote nas:/share/claude-exchange` for `--share …`.

### Copy a computer

A copied home folder or a cloned disk brings the name of the first computer along. Give the copy a name of its own
before its first sync, if possible:

```bash
claude-exchange install --host laptop-2
```

When two computers wrote one mirror, the program stops syncing it and says so. After the copy has its own name, run
`claude-exchange install --host NAME` with the old name on the computer that keeps it.

### Move to another folder

Copy the whole folder, the hidden files included, while no host syncs. Then, on every host:

```bash
claude-exchange install --share /mnt/new/claude-exchange
```

### Move to another server

1. Run `claude-exchange sync` on every host, so that nothing waits.
2. On one host, create the exchange on the new server. It sends everything from the copy of this host, so choose one
   that has no `skip_on_pull`:

   ```bash
   claude-exchange init --remote newnas:/share/claude-exchange
   ```

3. On every other host:

   ```bash
   claude-exchange install --remote newnas:/share/claude-exchange
   ```

4. Delete the folder on the old server when `claude-exchange status` names the new one on every host.

### Stop using the server

On one host:

```bash
claude-exchange install --remote none
```

This host goes on with its folder or local copy, and nothing is deleted. The other hosts go on with the server.

### Leave

```bash
claude-exchange uninstall
uv tool uninstall claude-exchange
```

The first command removes the hooks, the MCP server, the scheduled sync, the skill and the program from this host. The
second one removes the command `claude-exchange`; leave it out without uv. When you have removed the command first, run
`~/.local/share/claude-exchange/claude-exchange uninstall`, on Windows
`& "$env:LOCALAPPDATA\claude-exchange\claude-exchange.exe" uninstall`. The exchange, the settings,
the state and the backups of `settings.json` stay; the output names each of them. With a server the state folder also
holds the local copy of the exchange, with the conversations of all hosts.

To remove everything:

1. If the host does not come back, delete its mirror `hosts/<name>`. With a server, delete it on the server first, then
   in the local copy or shared folder of every other computer.
2. After you have uninstalled the last host, delete the exchange itself, on the server too.
3. On each host, delete the settings and the state: on Linux `~/.config/claude-exchange` and
   `~/.local/state/claude-exchange`, on Windows `%APPDATA%\claude-exchange` and `%LOCALAPPDATA%\claude-exchange`. Delete
   also the backups `settings.json.bak-exchange-<date>` in the Claude folder.
