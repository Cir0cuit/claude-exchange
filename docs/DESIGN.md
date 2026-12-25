# claude-exchange: design

How the program works inside, for people who want to change it. Comments in the
code refer to the sections as "DESIGN §n".

`claude-exchange` connects the Claude Code installs of one person through an
*exchange*: a folder that every install can reach, for example a partition that
all operating systems of a multiboot computer mount, or a mounted network
folder. It can also be a folder on a server that is reached over SSH (§12):
each install then works on a copy, or on a folder of its computer, that
`claude-exchange sync` brings together with the server. Each install is a
*host*: an operating system on a multiboot computer, or another computer. Every
host mirrors its Claude data to the exchange, and a session on any host can
search the others' transcripts, review config differences in one grouped
prompt, use shared tools and a shared memory bank, leave handoffs and drop
files in an inbox. Nothing ever writes to another operating system's own
partition.

Program text says "host" for one install and "exchange" for the shared
folder. "OS" stands only where the operating system itself is meant (made for
Windows). In this document and in the code the folder is also called the
*share*, and its top the *share root*.

`claude-exchange` is ONE static Go binary (stdlib only, no cgo, no third-party
modules), built for `linux/amd64`, `linux/arm64` and `windows/amd64`. It is a
CLI, a hook handler and a stdio MCP server. There is no daemon: every
invocation is short-lived, except `claude-exchange mcp`, which blocks on stdin
and uses no CPU while idle (no tickers, no polling goroutines, no background
work). `claude-exchange review` is the one other command that waits: in the
foreground, for one answer from a local page or its deadline (60 minutes by
default and at most), then it exits. No hook, timer or MCP tool starts it.

All text meant for the user is plain language: short sentences, no word the
user has not used, no rule code without its sentence.

Module path: `github.com/Cir0cuit/claude-exchange`. Go 1.27. Layout:

```
cmd/claude-exchange     CLI dispatch only
internal/core           config, paths, share discovery, lock, ordered JSON, fs helpers, frontmatter, detached spawn
internal/mirror         one-way mirror of this host's Claude data to the share
internal/derived        recognises build folders, caches, environments and compiled files
internal/items          inventories + item-level diff between hosts, sorting rules, decisions
internal/search         search over mirrored/live data, session list, transcript rendering
internal/bank           shared memory, tools registry, handoffs, inbox
internal/digest         session-start context (shared memory index + "what is new" line)
internal/install        init / install / deploy / uninstall / self-update, settings.json hooks, MCP registration, scheduler
internal/ours           tells what our installs made from other things with the same names
internal/app            the tool handlers: one function per tool, shared by CLI and MCP
internal/review         `claude-exchange review`: one local page to answer a whole review
internal/mcp            JSON-RPC stdio server
internal/remote         sync of the exchange with a folder on a server over SSH
skill                   the skill /claude-exchange, embedded in the program
```

## 1. Hosts, config, paths

A *host* is one Claude Code install: an operating system on one computer (plus
user, when it is not the main user), named
`[a-z0-9-]+`: `fedora`, `windows`, `debian`, `debian-root`.

The default name is the operating system: `ID` from `/etc/os-release`, plus
`-root` for uid 0, or `windows`. `claude-exchange init` and `claude-exchange
install` give a host that has no name yet the first of `<system>`,
`<system>-<computer name>`, `<computer name>`, `<system>-2`, `<system>-3` …
that has no folder on the exchange. A candidate whose mirror id is in the local
manifest is this install's own and wins. A folder that only looks the same
(`core.SameInstall`, §2) counts as taken: it can be another computer. The
installer says which name it took and why, and for such a folder how a computer
that was installed again takes its entry back: `claude-exchange install --host
NAME`. A name in the config is never changed without `--host`.

Local config file `config.json`:

```json
{"host": "fedora", "share_root": "/mnt/exchange/claude-exchange",
 "claude_dir": "", "claude_json": "", "scratch_dirs": []}
```

A host with a server also has `remote` in it (§12). Without that,
`claude-exchange` never starts ssh. `"self_update": false` keeps the program
and the skill of this host as they are (§10).

Empty `claude_dir` / `claude_json` / `scratch_dirs` mean the defaults:
`$CLAUDE_CONFIG_DIR` or `~/.claude`; `~/.claude.json` (or
`$CLAUDE_CONFIG_DIR/.claude.json` when that variable is set); scratch: Linux
`/tmp/claude-<uid>`, Windows `<os.TempDir()>/claude`. Because timers and
scheduled tasks do not see `CLAUDE_CONFIG_DIR`, `claude-exchange install`
writes the paths it resolved from that variable into `claude_dir` /
`claude_json`, so every invoker mirrors the same Claude dir.

| | Linux | Windows |
|---|---|---|
| config dir | `${XDG_CONFIG_HOME:-~/.config}/claude-exchange` | `%APPDATA%\claude-exchange` |
| state dir | `${XDG_STATE_HOME:-~/.local/state}/claude-exchange` | `%LOCALAPPDATA%\claude-exchange\state` |
| local bin | `~/.local/share/claude-exchange/claude-exchange` | `%LOCALAPPDATA%\claude-exchange\claude-exchange.exe` (+ `claude-exchangew.exe`, same code built with `-H=windowsgui`, used only by the scheduled task so no console window flashes) |

Environment overrides, honoured everywhere (they exist so tests never touch the
real home): `CLAUDE_EXCHANGE_HOME` (replaces the user's home directory for
every default path), `CLAUDE_EXCHANGE_CONFIG_DIR`, `CLAUDE_EXCHANGE_STATE_DIR`,
`CLAUDE_EXCHANGE_SHARE` (share root), `CLAUDE_EXCHANGE_HOST`,
`CLAUDE_EXCHANGE_CLAUDE_DIR`, `CLAUDE_EXCHANGE_CLAUDE_JSON`,
`CLAUDE_EXCHANGE_SCRATCH` (list separated by the OS path-list separator),
`CLAUDE_EXCHANGE_NOW` (RFC3339, fixed clock for tests).

**Share root** = the directory containing the marker file `.cx-root` (normally
`<mount>/claude-exchange`). Discovery order: `CLAUDE_EXCHANGE_SHARE`; config
`share_root`; Windows: `<L>:\claude-exchange` for L in D..Z; Linux: every mount
point in `/proc/self/mounts` + `/claude-exchange`. A candidate counts only if
`.cx-root` exists in it. Not found → `core.ErrShareUnavailable`. An exchange
that was found by looking at the mounts and is not the configured one can be on
any drive that somebody plugged in. A host that is set up uses it only when
`hosts/<host>/.mirror-id` there is in its own manifest: the same exchange in
another place. A host that was never set up, with no `config.json` and no mirror
id in its state, never uses an exchange it found (`Env.neverSetUp`), neither to
write nor to read: a second home folder, also one of a test, would otherwise
write into the exchange of the first. Every command, hook and timer run then
says where the exchange is and how to join it. Only `install` takes it from
there (`Env.FoundShare`). A `config.json` without `share_root` leaves the place
to the scan. Discovery skips network mounts; one is used only when it is
configured. A look at a share root runs with a limit of 2 s (1 s in the session
hooks), because a network mount whose server is gone can hang for minutes. After
that the root "does not answer", and no other place is searched: an exchange
found elsewhere would be another one. Looks at the same root share one attempt,
so a program that runs for long never collects stuck ones. Every command must
degrade gracefully when the share is unavailable or read-only: hooks print at
most one short line and exit 0; tools return a clear one-line explanation;
nothing hangs or panics.

## 2. Share layout

```
<share root>/
  .cx-root                    marker; content "1" (layout version)
  INSTALL.md README.md LICENSE
  bin/claude-exchange-linux-amd64  bin/claude-exchange-linux-arm64
  bin/claude-exchange-windows-amd64.exe  bin/claude-exchangew-windows-amd64.exe
  bin/VERSION
  .highest-version            the highest version that bin/VERSION ever had (§10, Package)
  bin/cx-linux-amd64  bin/cx-windows-amd64.exe  bin/cxw-windows-amd64.exe
                              the same programs for hosts from before 1.4.0 (§10, Former names)
  skill/claude-exchange/SKILL.md   canonical copy of the skill; skill/VERSION beside it
  src/                        source snapshot
  .conflicts/  .remote/  .remote-trash/   only with a server, see §12
  exchange.json               optional settings for every host, see below
  .locks/<name>               locks that hold for every host, see below
  hosts/<host>/
     host.json                {host, os, os_pretty, hostname, user, home, claude_dir, cx_version, last_sync, last_change}
     claude/                  filtered mirror of the Claude config dir
     claude.json              filtered copy of .claude.json
     project-files/<slug>/…   instruction/config files of known projects (+ project-files/index.json: slug → path)
     scratch/                 filtered mirror of session scratch folders (archive, never pruned)
     state/                   copy of this host's seen.json + decisions.json (for inspection)
  memory/MEMORY.md + <name>.md      shared memory bank
  tools/<name>/tool.json + files    shared tools; tools/INDEX.md generated
  handoffs/<id>.md                  task handoffs
  inbox/<host>/…                    files dropped for that host
```

A host writes only under `hosts/<its own name>/`, plus the shared areas
`memory/ tools/ handoffs/ inbox/`. It never modifies another host's mirror:
before writing, `mirror.Run` checks that the folder is its own.

**Whose mirror it is.** The mirror id (§3) in the local manifest proves it, as
long as only one install has that state dir. The manifest also keeps the ids of
the mirrors this install wrote earlier or took over (`earlier_ids`). A folder
with another id is refused, pointing to `claude-exchange install --host NAME`,
unless `Options.TakeOver` is set (explicit `claude-exchange install --host`).
An install without a manifest, because its state was lost, may go on with a
folder whose `host.json` describes it (`core.SameInstall`: os, user, first word
of os_pretty, hostname, home folder, Claude folder; empty fields are not
compared; on Windows letter case and the kind of slash do not count, and two
paths that lead to one folder here are the same). So a second home folder on
one computer is another install and is refused, with both folders in the
message. An install whose manifest proves the folder may move its home and
Claude folder. When the home folder in `host.json` is another one and still has
a state with this mirror id (`Env.InUseIn`), it did not move: one of the two is
a copy of the other, so the id proves nothing, as below. Nor may another Claude
folder that only `CLAUDE_CONFIG_DIR` names replace one that is still there;
`claude-exchange install` records it first. Two computers can look the same, so
`SameInstall` is no proof. Whoever goes on with a mirror that is not proven
gives it a new id before anything else is written. A former owner that still
runs is refused from then on and does not take the name back.

**Copied computers.** After a copied home folder or a cloned disk two computers
have one state dir, so the ids prove nothing. The manifest therefore also keeps
the `last_sync` times this install wrote into `host.json` (`written`, the last
2000). A folder, here or on a server, that has an id of this install but a
higher generation than the manifest, or a `last_sync` that is not in the list
and later than its first entry, was written by the other computer: it is
refused with `core.CopiedMirror`, which says to give the copy its own name with
`claude-exchange install --host NAME`. An install whose state dir came back
from an older backup looks the same and takes its mirror back with
`claude-exchange install --host <name>`. For this the manifest is written
before `host.json`, and that before `.mirror-id`: whatever stops a run, the
manifest knows what is on the exchange. Manifests without the list, from
versions before 1.4.0, are trusted until the first run adds it. Such a version
can still run in a session that was open during the update, and when nothing
changed it writes only a new `last_sync`. So a `last_sync` alone, with the
generation of the manifest and a `cx_version` before 1.4.0, is accepted too.

**A sync that keeps failing.** Most runs are in the background, where nobody
sees an error. `<state dir>/sync-error.json` keeps what went wrong, until a run
works (`mirror/failure.go`):

- `since` and `error`, when a sync failed as a whole, for example because the
  mirror belongs to another install. `mirror.Problem` makes one sentence of it
  for `claude-exchange doctor` (a problem), `status` and the start of every
  session, from the first time on.
- `files`, when single files or folders could not be mirrored: `path`, `error`,
  whether it is a folder and whether the rights are missing, `since`, and
  `syncs`, the number of syncs in a row. At most 100; `more` counts the others.
  `doctor` names five of them from the first sync on, each with the likely
  repair (`install/repair.go`), and repairs nothing. A command that changes a
  whole folder is given only below the Claude dir. `status` and the session
  start have one line (`mirror.FileProblem`), only about what failed in more
  than one sync in a row, so a file that is locked for a moment is never named.
- `background`: the timer or a hook ran the last sync (`--quiet`), not the user
  or Claude.

A sync with administrator rights (root, or an elevated process on Windows) can
read what the scheduled one cannot. It therefore has a record of its own,
`sync-error-elevated.json`, and never touches the other one, so its success
does not hide that the scheduled syncs fail. The records are plain files of the
user, so `doctor` needs no such rights to see that. Without them, a sync by hand
reads the same files as the scheduled one and counts as the same kind; when it
works, both records go. A run that was interrupted, that found another one at
work or that found no exchange neither writes nor removes a record. When only
the mirror on the server is refused, `refused` in `remote-status.json` does the
same (§12).

**Locks for every host: `.locks/`.** Two computers can write to one exchange at
the same moment. Every writer of a shared area (`memory/ tools/ handoffs/
inbox/`) holds `core.ShareLock(env, "bank")` meanwhile; `claude-exchange
deploy` holds `deploy`. The lock is a file `.locks/<name>`, created with
`O_EXCL`, with the host, the pid and the time on three lines and, since 1.4.4,
a name for the running system on a fourth (`core.runningSystem`; Linux: boot id
and pid namespace, Windows: machine id, computer name and boot time; hashed).
Earlier versions read only the first three. A writer waits up to 5 s for it,
then fails with a sentence that names the holder. The holder writes the file
again every 30 s, which gives it a new time. A lock older than 2 minutes was
left behind and is taken over; its age is measured with a file created now on
the same share, never with the local clock. When the fourth line names the
system that runs here and the process is not there any more, the holder was
killed, and the lock is taken over at once. Programs that the holder started
must not go on then: ssh, scp and rsync end with the sync that started them, on
Linux by a signal from the kernel (`Pdeathsig`), on Windows through a job
object. Whoever takes it over first creates `.locks/.<name>.break` with
`O_EXCL`, so two hosts never do that at once. Versions before 1.4.0 do not know
these locks. A host mirror has one writer and needs none. `.locks` and
`exchange.json` are never listed as content.

**Settings for every host: `exchange.json`.**

```json
{"blocked": [], "skip": [], "tool_sections": []}
```

The file is optional and written by hand; `claude-exchange` only reads it, once
per run or tool call, through `Env.Shared()` in `core`. Unknown keys are
ignored and stay. A missing file means empty lists. A file that is not a JSON
object means empty lists too; a list of the wrong type, an empty entry and a
path that is not allowed are left out one by one. `claude-exchange sync`,
`claude-exchange status` and `claude-exchange doctor` name the problem.

- `blocked`: words. A plugin, marketplace, skill or setting whose id or name
  contains one, case ignored, has Class `banned` (rule 1, §4).
- `skip`: paths below the Claude dir that are not mirrored, in addition to the
  built-in list (§3). Relative, with `/` between folders and no `..`; `*`
  stands for any characters inside one path element. Case counts. A path
  covers everything below it.
- `tool_sections`: headings of CLAUDE.md sections that a tool writes itself
  (Class `tool_injected`), compared as in §4, with or without the `#` signs.

The files of versions before 1.4.0 stay readable. Those versions do not read
`exchange.json` and keep the lists that were built into them; both kinds of
host can use the same exchange.

**Permissions.** Transcripts and API keys are on the exchange, and every host
runs the program that is there. `claude-exchange init` gives the folder mode
0700, and what `claude-exchange` creates in it follows the mode of the folder
it is in: open to every user only where that is, 0600 / 0700 otherwise. Root
gives its files to the owner of the folder. So for an exchange that several
accounts use, open the folder itself (`chmod 777`). On NTFS, exFAT, FAT, FUSE
and network mounts everything gets, best effort, mode `0666` / `0777`, as in
every version before 1.4.0: `ntfs3` stores unix owner and mode per file, and
another uid or another OS must still be able to manage it. `claude-exchange
doctor` warns when others can write to the folder or to `bin/` on any other
file system.

**NTFS notes.** File names that NTFS/Windows
reject are escaped component-wise by `core.ShareSafeName`: each of
`< > : " | ? * \` and control chars → `%XX`; a trailing dot or space → `%XX`;
reserved device names (CON, PRN, AUX, NUL, COM1-9, LPT1-9, case-insensitive,
with or without extension) get a `%` prefix; a literal `%` → `%25`.
All writes of whole files are atomic: temp file in the same directory,
fsync, then rename (on Windows retried for up to 500 ms while another
program has the target open). Appends are fsynced too. Copies always get
the owner write bit, so a read-only source never yields a share file that
later updates cannot replace. Live Claude files are read with
`core.OpenShared` (Windows: `FILE_SHARE_DELETE`), so Claude Code can still
rename over them. mtime of a mirrored file = mtime of its source.

## 3. Mirror (`internal/mirror`)

`mirror.Run(env *core.Env, opts Options) (Report, error)`,
`Options{Verify bool, DryRun bool, TakeOver bool}`; `Report{Copied, Appended, Deleted,
Unchanged, Skipped, Errors int; Bytes int64; Duration; Details []string}`.

Sources → destinations under `hosts/<host>/`:

1. **Claude dir → `claude/`**, everything except the skip list. Default is to
   include (unknown new entries are mirrored).
   Skip (path relative to the claude dir; a name alone means at top level):
   `.credentials.json`, `backups`, `cache`, `mcp-discovery-cache`,
   `mcp-needs-auth-cache.json`, `paste-cache`, `sessions`, `session-env`,
   `shell-snapshots`, `daemon`, `daemon.lock`, `daemon.log`,
   `daemon.status.json`, `daemon-auth-status.json`, `daemon-auth-cooldown`,
   `jobs`, `state`, `telemetry`, `usage`, `stats-cache.json`, `statsig`,
   `ide`, `chrome`, `debug`, `downloads`, `feedback`, `.last-cleanup`,
   `.last-update-result.json`, `scheduled_tasks.lock`, `skills/synced`,
   everything under `plugins/` except `plugins/installed_plugins.json` and
   `plugins/known_marketplaces.json`; what add-ons keep there is left out with
   `skip` in `exchange.json` (§2);
   top-level names starting with `.claude.json` (with `CLAUDE_CONFIG_DIR`
   the account file and its `.backup*` / `.corrupted*` copies live in the
   Claude dir), and the configured `.claude.json` itself wherever it is
   (it reaches the share only through the filter of item 2);
   anywhere: files named `*.lock`, `*.key`, `*.tmp`, `*.sock`, and
   directories named `node_modules`, `__pycache__`, `.git`.
   Symlinks: a symlink (or Windows junction) to a directory that sits directly
   in `skills/`, `agents/`, `commands/` is followed (contents copied; loop
   guard by resolved path); every other symlink is skipped. The report names
   a skipped one that is part of the setup: a `.md` or `.json` file at the
   top, `skills`, `agents`, `commands`, `rules`, `hooks`, and what lies directly
   in these.
2. **`.claude.json` → `claude.json`**: parsed and reduced to an allowlist:
   top-level `mcpServers`, `skillUsage`, `pluginUsage`, `githubRepoPaths`,
   `claudeAiMcpEverConnected`, `installMethod`, `autoUpdates`, and `projects`
   where each project keeps only `mcpServers`, `enabledMcpjsonServers`,
   `disabledMcpjsonServers`, `allowedTools`. Everything else (account, OAuth,
   ids, caches) is dropped. MCP env values and headers are kept as they are,
   because another host needs them to use the server. Rewritten only when the
   filtered content changed.
3. **Project files → `project-files/<slug>/`** for every key of
   `.claude.json` `projects` whose directory exists: `CLAUDE.md`,
   `CLAUDE.local.md`, `.mcp.json`, `.claude/CLAUDE.md`,
   `.claude/settings.json`, `.claude/settings.local.json`,
   `.claude/rules/**`, `.claude/agents/**`, `.claude/commands/**`,
   `.claude/skills/**`. `slug` = the path with every char outside
   `[A-Za-z0-9]` replaced by `-` (Claude Code's own rule). `index.json` maps
   slug → original path.
   A project can be a cloned repository, so its links are not trusted: one is
   followed only to a file or folder of the same name inside the project, and
   from a `.md` file to another `.md` file. The report names every other link.
4. **Scratch dirs → `scratch/`**: what a session wrote itself, not what a
   program made or downloaded and can make again. The archive exists so that
   another host finds a script, a note or a result; it is not a backup.
   - Left out as a whole (`internal/derived`): build folders (a
     `CMakeCache.txt` or `meson-private` without the sources beside it,
     `CMakeFiles`), Python environments and installations, caches
     (`CACHEDIR.TAG`, Go's build cache, known names such as `.cache`,
     `.npm`, a `cache` folder with known contents), browser profiles, Wine prefixes, and directories named
     `.git`, `node_modules`, `__pycache__`, `Cache`, `Code Cache`, `GPUCache`,
     `Service Worker`, `ShaderCache`, `GrShaderCache`, `Crashpad`. The scratch
     root, a session's folder and its `scratchpad` are never left out.
   - Left out as single files: compiled and packaged files (by extension, or
     by their first bytes when the name says nothing), `*.key`, `.credentials.json`,
     `.claude.json*` and any JSON or `.bak` file that holds Claude Code account
     or login data, files larger than 2 MB.
   - Limit per session: 32 MB and 2000 files of bulk data, and apart from
     that 16 MB and 1000 files of scripts and notes (text files up to 256 KB,
     at most 4 levels below the session's folder), so that bulk data never
     crowds them out. What counts is what the archive holds, taken from the
     manifest: files whose source is gone stay in the manifest and go on
     counting, so files that come and go do not add up. Order: files the
     archive already holds, then by depth, then small folders before large
     ones. A refused update leaves the earlier copy.
   - Outside a session's folder only scripts and notes at most 2 levels deep
     are kept, nothing of `bundled-skills`, `bash-edit-diff`, `fswatch-probe-*`.
   - Reserve: scratch is copied only while more than 1 GB stays free on the
     exchange. Transcripts, memory and settings are not held back.
   - `<state dir>/scratch-left-out.json` lists what the last run left out and
     why; it is copied to `state/`. `claude-exchange sync` and `claude-exchange
     status` print one line. Unreadable entries are skipped silently.
5. **State**: `seen.json`, `decisions.json`, `scratch-left-out.json` → `state/`.
6. **`host.json`**: `last_sync` is refreshed on every run that raises the
   generation or when the stored value is older than 6 hours; `last_change`
   only when something was copied.

**Deletion.** The mirror never deletes under `claude/projects/`,
`claude/file-history/`, `claude/history.jsonl`, `scratch/`. Elsewhere a file
that was mirrored earlier (it is in the manifest) and no longer exists locally
is deleted from the mirror, except when its key differs only in letter case
from a key written this run and both names lead to the same file (a case-only
rename on NTFS). In those archive zones a source that shrank does not silently
replace the larger copy: the copy is first renamed to `<name>.cx-<its mtime,
yyyymmdd-hhmmss>`, which is never deleted. `claude-exchange` otherwise never
deletes a file it did not mirror itself, with two exceptions in this host's own
folder, both done only in runs that compare against the share: temp files of an
interrupted write (`.<name>.<digits>.tmp`, older than a minute) are removed;
and on the first run into a folder without `.mirror-id` (it holds files that
were there before the first run), and when the share went back to an earlier
generation, files under `claude/` and `project-files/` that the built-in skip
lists exclude (backups, account files, credentials, caches) are removed, also
under a path in `skip`, and so are, when `host.json` describes this install,
files there outside the archive zones that no source produced. Each removal is
listed in the report. Where a file has become a folder, or the other way round,
the old copy goes before the new one is written; in the archive zones it is
renamed as above.

**Sources that cannot be read.** A file or folder that cannot be read counts as
an error and does not stop the run. Nothing is known about what is in it, so
the copies of it stay: a source counts as gone only when the system says that it
does not exist. The same holds for a folder that can be listed but not entered,
for what a linked skill, agent or command folder leads to, and for the files of
a project. The folder of a project on a drive that is locked or not ready is no
error.

**Paths that are skipped later.** A path in `skip` of `exchange.json` may have
been mirrored before. Before anything is copied, so that a full exchange gets
the space back in the same run, a run removes those copies: only in a folder
that the manifest proves to be this mirror's own, and only files whose original
is still on this host. In the archive zones the original must also be at least
as large as the copy. Any other copy may be the last one. It stays, whatever a
later run does, and the report counts these files and names up to five for each
path. Files that the built-in lists exclude are not kept this way. Skip paths
are compared with the names as they are on disk, letter case included, on
every system. A broken `exchange.json` does not say which paths it skips: until
it is repaired, no run deletes a copy under `claude/` because its original is
gone, and a first run into a folder removes nothing but what the built-in lists
exclude.

**Full exchange.** A write that fails because the exchange is full counts as
an error, is reported once, and does not stop the run: smaller files may still
fit. What was copied stays recorded in the manifest.

**Incremental.** State file `<state dir>/manifest.json`:
`{mirror_id, earlier_ids, generation, partial, last_verify, written, files: {"<dest rel path>": [size, mtime_unix_nanos]}}`.
A source file whose size and mtime equal the manifest entry is skipped
without touching the share. `mirror_id` is a random id also stored in
`hosts/<host>/.mirror-id` as `<id> <generation>`; the generation goes up by
one in every run that changed the share. It also goes up, above both numbers,
when the manifest has another one than the share, and after a run that changed
the share and was stopped (`partial` in the manifest): other computers take a
mirror with the same number for the same files. When the ids differ (share
re-created, first run), when the generations differ (the share went back in
time: restored image, file-system repair), when `last_verify` is more than
24 hours old, or with `Verify`, the run compares against the share itself
(size, and mtime within 2 s) instead of trusting the manifest, and rebuilds
the manifest. The manifest is saved after the run (atomic) and also every
2000 files. Every finished run touches `<state dir>/last-sync`
(`mirror.LastRun`).

**Append fast path.** For a `*.jsonl` whose source is larger than the
mirrored copy: if the first and the last `min(4096, dstSize)` bytes of the
copy equal the same ranges of the source, only the tail is appended;
otherwise full copy. (An edit in the middle of a file that then grows is
not detected; transcripts are append-only.)

**Locking.** `core.Lock(stateDir, "sync")`: lock file created with `O_EXCL`,
containing pid and start time; stale when the pid is gone or the file is older
than 30 minutes. A run renews the file's mtime (`core.RefreshLock`) every 30 s
of work and at each manifest checkpoint, so only dead or reused pids hit the
age rule. If the lock is held, `Run` returns `mirror.ErrBusy` at once (callers
treat it as success; `claude-exchange sync --wait` waits for it first). SIGINT
/ SIGTERM stop a run between files (`mirror.ErrInterrupted`), saving the
partial manifest.

Performance target: a no-change run over ~10 000 source files finishes in
well under 300 ms and performs zero writes on the share.

## 4. Items, sorting and decisions (`internal/items`)

Purpose: tell a session how this host's Claude setup differs from each
other host's mirror, already sorted, so that the user answers once. Every
difference gets exactly one **disposition**:

- `ask` — a real choice for the user: new content that can work here, a
  text that is new or differs, new entries for a list setting.
- `info` — worth one line, no decision. Never counted as to review.
- `hidden` — not shown unless asked for (`show=all`).

`claude-exchange` never applies a merge itself; the session edits files with
its normal tools after the user agrees, then records the decisions. An item the
user leaves unanswered is undecided: it is recorded as `later`, never as
`declined`.

```go
items.Diff(env, Filter{Kinds []string, Hosts []string, IncludeDecided bool}) ([]Item, error)
items.Find(env, id, host string) (Item, error)
items.Pending(env) (Summary, error)
items.PendingMemories(env) (count int, keys []string, err error)
items.Decide(env, id, source, decision, note string) error
items.DecideMany(env, []Choice, DecideOptions) (DecideResult, error)
```

`Diff` returns one item per id, of every disposition, sorted ask, info,
hidden, then by kind and id; callers filter by `Disposition`. Decided items
are returned only with `IncludeDecided`. Whenever a config kind is asked
for, every config kind of the selected hosts is collected, because parts and
their heads are of different kinds; the result is filtered afterwards.
`Find` returns one item, decided ones included; for the id of a part it
returns the part, with `PartOf` naming its head. It finds an id also in the
form in which it is printed (`Printable`), as a decision does.

```go
type Item struct {
    ID      string // "<kind>:<key>", stable
    Kind    string // claude_md | setting | skill | agent | command | rule | plugin | marketplace | mcp | hook_script | memory
    Source  string // the other host; Sources[0]
    Status  string // missing_here | differs | changed_since_decision
    Title   string
    Class   string // portable | os_specific | tool_injected | banned (see "Class")
    Theirs  string // content / definition on the source host (possibly truncated, see Truncated)
    Mine    string // local counterpart, when one exists
    Diff    string // unified line diff for text items when both sides exist
    SourcePath string // absolute path of the source inside the share mirror
    LocalPath  string // where it lives / would live locally
    Hash    string // hash of Theirs (normalised)
    Decision *Decision // last decision, if any
    Note    string // hints from collecting: "host-specific paths inside", "heading differs only", …
    Truncated bool

    Disposition string    // ask | info | hidden
    Reason      string    // code of the rule that placed it (table below)
    Why         string    // the same in one plain sentence
    Detail      string    // the particulars of Why: "windows 1.4.113, here 1.4.102", "~/harbour"
    Summary     string    // what it is, for the list line; short values inline, secrets hidden
    Sources     []string  // hosts with exactly this content
    Variants    []Variant // {Host, Hosts, Hash, Disposition, Reason, Why, Aside, Parts, Diff, Files}: same id, other content
    Parts       []Part    // {ID, Source, Hash, Title, ExistsHere}: what comes with it
    PartOf      string    // head id, only on an item Find returned for a part
    Adds        string    // adds_entries: pretty JSON of only the entries missing here
    Flags       []string  // other_os_paths, overlaps:<title>, needs:<path>, own_installer:<rel>, updated_there, later
    Decided     bool      // a final decision covers it; only with IncludeDecided
    Tier        string    // memory notes: likely | other | in_bank
    MemType     string    // memory notes: the type the note names, lower case
    Records     []Record  // {ID, Host, Hash, Part, Elems, Variant, Aside, Took}: every instance and part a decision can write
}
type Decision struct{ Decision, Hash, At, Note string; Elems []string } // merged | declined | later
type Summary struct {
    Ask map[string]int // kind -> items to review (asked, undecided, not later), after folding
    Total, Info, Hidden, Later int
    // Raw: differences found before sorting. Decided: items a final decision
    // covers. Parts: differences that come with an item. Folded: further
    // copies of an item (another host, another version). Nothing is dropped:
    // Total + Later + Info + Hidden + Decided + Parts + Folded = Raw.
    Raw, Decided, Parts, Folded int
    Hosts []string     // sources of the items to review
    Fingerprint string
    Keys []string      // "<id> <hash>" of the items to review, sorted
}
```

Ids and hashes are the same as in earlier versions of claude-exchange: a
decisions file written by one of them stays valid, and no decision is orphaned.

### Collecting

Local data is read live from this host's Claude dir; other hosts from their
mirrors on the share. Kinds:

- **claude_md** — the global `CLAUDE.md`. Split into sections at lines
  matching `^(#{1,2}) (.+)$` outside ``` fences; a heading with an empty body
  that is directly followed by deeper headings (the `# Instructions` wrapper)
  is not an item. Normalise before comparing: CRLF→LF, heading level ignored,
  suffix ` (MANDATORY)` ignored, trailing blank lines trimmed. Key = slug of
  the normalised heading. A source section whose normalised body hash equals
  any local section is `same` (not reported) even when headings differ. Same
  key, different body → `differs` with a unified diff. Sections whose heading
  is `graphify` or in `tool_sections` of `exchange.json` are Class
  `tool_injected`.
- **setting** — `settings.json`, one item per top-level key, except that
  `env`, `enabledPlugins`, `extraKnownMarketplaces`, `skillOverrides` are
  split one item per member (`setting:env.NAME`), and `hooks` one item per
  hook entry (key `hooks.<Event>.<short hash of the entry>`). The parsed
  value is kept for the sorting rules. `settings.local.json` is not diffed.
- **skill** — each directory in `skills/` except `synced`; compare by a hash
  over the sorted list of (relative path, size, content hash), where text
  files are hashed after the same normalisation as other text (CRLF→LF, no
  BOM, trailing white space trimmed) and binary files raw. Working data is
  left out of the hash and named in the Note: folders `state`, `cache`,
  `.cache`, `logs`, `log`, `backup`, `backups`, `temp`, `tmp*` and files
  `*.log`, `*.jsonl`, `*.bak*`, `*.backup`, `*.orig`. File hashes are cached
  in `<state dir>/hash-cache-2.json` by (path, size, mtime); an entry also
  carries the file's home folder references (`x`, at most 20) and, for a
  `SKILL.md` of 1 MiB or less, how many Windows and how many Unix markers
  its text holds (`k`, each counted up to 3), so the rule "made for the
  other OS only" does not search the text at every session start. The older file
  `hash-cache.json` is removed after the first successful save. The skills
  of a host are read side by side (8 at a time), and absolute paths and
  home folders are looked for only at the places where one can stand, so a
  run with an empty cache stays inside the time a session start has. Title
  carries the frontmatter description. `Theirs` = SKILL.md content
  (truncated to 4000 chars). Also collected per skill:
  - *version*: a root file named like `(?i)^\.?[a-z0-9_-]*version[a-z0-9_.-]*$`
    whose first line is a dotted number (a `v` prefix is allowed), else
    frontmatter `version` or `metadata.version`; and which of the two kinds
    it is;
  - *installer*: `install.*` in the skill root or in `scripts/`
    (documents such as `install.md` or `.txt` do not count; one that runs
    on this OS is preferred, then the root before `scripts/`);
  - *home folder references* (see "Terms").
- **agent**, **command**, **rule** — files in `agents/`, `commands/`,
  `rules/`.
- **plugin** / **marketplace** — from `plugins/installed_plugins.json`,
  `plugins/known_marketplaces.json` and `enabledPlugins` in settings.
  Tolerate unknown shapes: treat the JSON generically and key by plugin id.
  Collected per plugin: installed or not, installed only for projects,
  switched on or off.
- **mcp** — user-scope `mcpServers` from the filtered `claude.json`; compare
  the JSON definitions; `Theirs` is the definition verbatim. Project-scope
  servers are listed with key `<project slug>/<name>` and Note "project
  scope"; the project folder is kept for the sorting rules.
- **hook_script** — files in `hooks/`.
- **memory** — memory files (`projects/*/memory/*.md`, not `MEMORY.md`) on
  other hosts that are newer than this host's `seen.memory[source]`
  timestamp. Title = frontmatter `description`; the type is
  `metadata.type`, else `type`. These are candidates for the shared notes.
  Only returned when `Kinds` names `memory` explicitly.

"Absolute path" means a drive path or a path into `/home/ /usr/ /root/ /opt/
/etc/ /mnt/ /media/ /var/ /tmp/ /srv/ /run/ /Users/` that does not continue
a word or a URL host.

**Class** is kept for compatibility and no longer decides what is listed;
only `banned` and `tool_injected` feed a rule (1 and 2).

- `banned`: any plugin, marketplace, skill or setting whose id or name
  contains a word of `blocked` in `exchange.json`; for a skill also the name
  in its frontmatter.
- `tool_injected`: a CLAUDE.md section headed `graphify` or as in
  `tool_sections` of `exchange.json`; and what `claude-exchange
  install` itself creates: the skill and the MCP server `claude-exchange`
  (`exchange` before 1.4.0) and the two hook entries.
- `os_specific`: settings `hooks.*`, `statusLine`, `permissions`,
  `autoUpdatesChannel`, `skipAutoPermissionPrompt` and any setting whose
  value holds an absolute path; every hook script; an MCP definition that
  holds an absolute path, runs Windows programs, or (project scope) belongs
  to a project folder that does not exist here; a plugin installed only for
  projects on the source; a plugin only listed as disabled there and not
  installed; an item the other host adapted from this one's.
- `portable`: everything else.

### Terms of the sorting rules

- `selfOS` is this host's OS; `srcOS` is the source's `host.json` `os` (""
  when unknown). The OS is always passed in, never read from the running
  program, and the file system is reached through a small prober interface
  (`DirExists`, `Exists`, `Glob`, memoised per run), so tests can play
  another OS or user.
- **Foreign content** means markers of the OS that `selfOS` is not.
  - Windows markers: W1 a drive path (`(?:^|[^A-Za-z0-9])[A-Za-z]:[\\/]`);
    W2 `(?i)\b(?:powershell|pwsh)(?:\.exe)?\b`;
    W3 `(?i)\bcmd(?:\.exe)?\s+/c\b`;
    W4 `(?i)[A-Za-z0-9_)\]*]\.(?:ps1|psm1|bat|cmd|exe|dll|msi)\b`;
    W5 `%[A-Za-z_][A-Za-z0-9_]{2,}%` (a name of three characters or more,
    so printf and strftime formats and URL escapes do not count). A match
    is no variable when it stands directly after `{` (a template tag,
    `{%block%}`), when it is a whole string in single quotes (an SQL
    pattern, `'%abc%'`), or when its name has a small letter and is not a
    variable every Windows has (`%windir%`, `%AppData%`, `%temp%` count;
    `%abc%` does not);
    W6 `\$env:[A-Za-z_]+`.
  - Unix markers: U1 an absolute Unix path (as above); U2 `~/` after start
    of line, white space or one of `" ' ( = :` or a backtick; U3 `$HOME` or
    `${HOME}`; U4 `(?i)[A-Za-z0-9_)\]*]\.sh\b`; U5 one of `sudo`,
    `systemctl`, `apt-get`, `dnf`, `pacman`, `xdg-open` as a word, or a line
    starting `#!/`.
  - A text is **made for the other OS only** with 3 or more foreign markers
    and no native one. The counts of a skill's SKILL.md are kept in the
    hash cache together with the number of the marker set that made them;
    when the expressions change, that number is raised and they are
    counted again.
  - `foreignJSON(selfOS, v)` (settings): on a non-Windows host, a string in
    `v` matches W1, W5 or W6 or holds a folder between two backslashes
    (`\.claude\`), or a command word (each white-space word of a `command`
    string and its `args`, nested objects included) has the base name
    `powershell`, `pwsh`, `cmd` followed by `/c`, or ends in
    `.exe .cmd .bat .ps1 .psm1`. On Windows: a string in `v` matches U1,
    U2, U3 or U4 (a Unix path, `~/`, `$HOME`, a `.sh` file).
  - `foreignHook(selfOS, v)` (hook entries) is `foreignJSON`, and: on a
    non-Windows host a command that starts with `py`, `msg`, `start`,
    `where`, `reg` or `wsl`; on Windows any Unix marker U1 to U5 in a
    string.
  - `foreignMCP(selfOS, def)` (MCP servers) first takes off the way Windows
    starts programs: a leading `cmd` with `/c` or `/k` (and `/s`, `/d`,
    `/q`), a leading `powershell` or `pwsh` with `-Command` (after
    `-NoProfile`, `-NoLogo`, `-NonInteractive`, `-ExecutionPolicy <v>`,
    `-WindowStyle <v>`) when a plain program with its arguments follows (no
    `$ ; | & ( ) { }`, no `Verb-Noun` command of PowerShell), the launcher
    `py` (python3 here), and the ending `.exe` or `.cmd` of a bare program
    name. The program may be one quoted string with its arguments. The
    definition is foreign when a Windows path or variable, PowerShell,
    `wsl`, or a `.ps1 .psm1 .bat .exe .cmd` file is left. When nothing
    foreign is left but something was taken off, the item is a choice with
    the flag `launcher:<what to drop>`. On Windows: `foreignJSON`.
- **Home folder references** of a skill: in its text files (1 MiB or less),
  `X:\Users\<user>\<folder>\`, `/home/<user>/<folder>/`,
  `/Users/<user>/<folder>/`, `/root/<folder>/`. A reference counts when
  `<user>` equals the source's `user` or the base name of its `home` (case
  ignored) and `<folder>` does not start with `.` and is not one of
  AppData, Downloads, Desktop, Documents, Pictures, Music, Videos, OneDrive,
  Public, Library. `~/`, `$HOME` and `%USERPROFILE%` forms never count.
- **Hook key**: the event, the matcher (missing = empty), and for each
  `command` the path after `.claude/` (slashes unified) plus the arguments
  after it; with no such path, the white-space-normalised command. Time
  limits are ignored.
- **Settled pair**: `baseline[<id>@<host>] = {t, m}`: their hash and this
  host's hash at the last moment the two were equal, or the other host had
  adapted this host's version (see "Baseline").

### Rules

P1 and P2 run first. Then rules 1 to 18 judge each remaining instance (one
item of one source host); the first match wins. Then Q1 to Q3. The text
column is `Item.Why`.

| # | Reason | Signal | Disposition | Text |
|---|---|---|---|---|
| P1 | (decided) | A decision `merged` or `declined` carries the hash of their current content: for this source host, or for the same id on another host (memory notes, CLAUDE.md sections and rule files: the same text under any name). `later` with that hash keeps the item listed, flagged `later`, not counted. Another hash: Status `changed_since_decision`, judged below. The same status applies when there is no decision for this host but (a) the item was declined with other content from another host (not text, not a decision made for one host alone), or (b) a hook entry that does the same (`Decision.hook`) was declined under another id. A record that only marks information as seen is no decision. | not listed (shown with `include_decided`) | "decided declined 2026-12-19" |
| P2 | `part_of` | Per source host: (a) `setting:enabledPlugins.X` belongs to `plugin:X`, `setting:extraKnownMarketplaces.M` to `marketplace:M`, whenever that plugin or marketplace is a difference on that host; (b) a `hooks.*` or `statusLine` setting whose strings (slashes unified) contain `skills/<name>/` of a skill of that host that is missing here, else of a skill of that host that is here with other content (its installer or update brings them); (c) else contain `hooks/<file>` of a hook script of that host that is missing here; (d) an agent or command whose file exists as `agents/<file>` or `commands/<file>` inside a skill of that host that is missing here; (e) `setting:skillOverrides.<name>` (no colon in the name) of a skill of that host that is missing here. (b), (c) and (e) never apply to a banned or tool-written setting. The twin setting of (a) follows its plugin or marketplace also when that exists here. After the rules: (f) one hook that a host has set under several events with the same content is one item, the entry with the first id; the others are its parts and its summary names every event (only entries that are listed and not decided). | not listed; follows its head and is decided with it | "part of skill:queue-gauge" |
| 1 | `banned` | Class `banned`. | info | "blocked in exchange.json: do not install it; remove it on windows" |
| 2 | `made_by_tool` | Class `tool_injected`. | hidden | "written by a tool; installing that tool here creates it" |
| 3 | `adapted_there` | The source's mirrored decisions hold `merged` for `<id>@<this host>` with this host's current hash. A skill with a higher version there is placed by rule 11 first. | hidden | "windows took this host's version and adapted it" |
| 4 | `changed_here` | A settled pair exists and its `t` equals their current hash. Any kind, any status. | hidden | "only this host changed it since both were the same" |
| 5 | `host_setting` | Setting whose top key is `statusLine`, `permissions`, `autoUpdatesChannel` or `skipAutoPermissionPrompt`. | hidden; **info** when the source has this host's OS and the setting is not set here | "kept per host" / "kept per host; set on fedora and not set here" |
| 6 | `project_only` | Project-scope MCP server whose project folder does not exist here; plugin installed only for projects there. | hidden | "belongs to a project folder that is not on this host" |
| 7 | `nothing_to_merge` | Plugin missing here and switched off there; or an agent, command, rule file or hook script whose name has the ending `.bak` (at its end or followed by a date, a number or another ending) or ends in `~`, `.orig`, `.old`. | hidden | "switched off there and not installed here" / "a backup copy" |
| 8 | `other_os` | `srcOS != selfOS` and: a `hooks.*` entry with `foreignHook` true; or a hook script missing here that, on a non-Windows host, has the extension `.ps1 .psm1 .bat .cmd .exe` or a text with a Windows marker and no Unix marker (on Windows: its name ends in `.sh` or its text has a Unix marker). | hidden; `srcOS` unknown: **info**, with "(source OS unknown)" | "made for Windows: runs Windows programs or paths" |
| 8a | `other_os` | `srcOS != selfOS`, a hook script missing here that rule 8 did not place, with one or more `hooks.*` parts that are all `foreignHook`: such a hook alone is never asked, so it is not asked as a part either. | info | "the hook that runs it is made for Windows; the script itself may run here" |
| 9 | `same_hook_here` | Hook entry whose hook key equals a local hook's key. | hidden | "the same hook is already set here" |
| 10 | `adds_entries` / `nothing_new` | Setting that exists here, both values arrays: additions are their entries (by canonical hash) that are not here and not in `elems` of an earlier `declined`. Or key `modelSettings`: members missing here. Other objects are never split. | additions: **ask**; an array with none: hidden; `modelSettings` with none: rule 12 or 13 | "adds 2 entries to deniedMcpServers; nothing here is removed" / "nothing new: its 1 entry is already among the 5 here" / "nothing new: its 2 entries are already here or declined before" (only when one of its own entries was declined). Entries are judged one by one: a decline of another host's list is no decision on this host's list (P1 (a) does not apply). |
| 11 | `newer_there` / `newer_here` | Skill that exists here, both sides carry a version of the same kind, compared number by number. Equal numbers: rule 12 or 13. A higher version there is judged before rules 3 and 4. | theirs higher: info; mine higher: hidden | "newer version on windows (1.4.113, here 1.4.102); update it with its own installer, do not copy files" / "this host has the newer version (1.4.131, there 1.4.102)" |
| 12 | `changed_there` | Not text, exists here, a settled pair exists, its `m` equals this host's current hash and its `t` differs from theirs. | info | "changed on fedora since both were the same; this host keeps its own" |
| 13 | `exists_here` | Not `claude_md` or `rule`, and a local counterpart exists. The default for anything local; never ask. | hidden | "already here; this host keeps its own" |
| 14 | `text_new` / `text_differs` | Kind `claude_md` or `rule`. Flags: `updated_there` (pair: only they changed); `other_os_paths` (the text has a foreign marker); `overlaps:<title>` (CLAUDE.md only: of the word sets of 4+ letter words of this section and a local section of another name, the smaller, at least 5 words, is 80 % contained in the other). | **ask**, always; flags only feed the recommendation | "new, not on this host" / "differs from the one here" |
| 15 | `other_os_only` | Missing here, `srcOS != selfOS`, and: an MCP definition with `foreignMCP` true, or a non-hook setting with `foreignJSON` true; or a skill (its SKILL.md), agent or command text made for the other OS only. One native marker: falls through. | info, never hidden | "made for Windows only" |
| 15a | `written_on_other_os` | A `hooks.*` entry that is missing here, from a host whose OS is known and differs, that rule 8 did not place: it shows no sign of either OS. | info | "a hook written on Windows; check that it runs here before you use it" |
| 16 | `needs_missing_folder` | Missing skill with a counted home folder reference whose folder does not exist under this home. Source user and home unknown: skipped. | info | "needs ~/harbour, which is not on this host" |
| 17 | `provided_by_plugin` | Missing skill, and `plugins/synced/*/*/skills/<name>/SKILL.md` or `plugins/cache/*/*/*/skills/<name>/SKILL.md` exists here. | info | "a plugin here already provides a skill of this name" |
| 18 | `new` | Everything else (missing here). Flags: `needs:<path>` (MCP server or setting: the first absolute path of this OS's form in the definition that does not exist here, the source's home mapped to this home); `own_installer:<rel>` (skill); `launcher:<what to drop>` (MCP server, see `foreignMCP`); `other_os_paths` (skill, agent, command or hook script whose text has more foreign markers than native ones, each counted up to 3, or a hook script with a `foreignHook` part). | **ask** — what the rules cannot place is asked, never dropped | "new, not on this host" |
| Q1 | `declined_changed` / `declined_before` | Status `changed_since_decision`, earlier decision `declined` (not one that only noted information as seen), not text, not `adds_entries`. | ask becomes info; info becomes hidden. Text is asked again with the earlier decision shown. | "declined on 2026-12-19; changed on windows since" / "declined on 2026-12-19; windows has another version" / "declined before; still not for this host" |
| Q1a | (seen) | An `info` item carries the mark that it was noted as seen (`Decision.seen`) with its current content and for its current reason. | not listed (shown with `include_decided`). With other content, another reason, or once the item is a choice, the mark does not count. | "noted as seen 2026-12-19" |
| Q2 | `marketplace_alone` | Marketplace missing here: a part of an asked plugin `*@<name>`, of the same host before any other host; when no host offers such a plugin, alone. | part, or info | "known on fedora; no plugin from it is offered" |
| Q3 | (fold) | Group by id; CLAUDE.md sections and rule files that are to review and have the same body are one group under the id of the instance that speaks for them (flag `also_as:<host>: <title>`), and other texts to review under one of these headings join that group. The instance that speaks for the item: ask before info before hidden, a fresh one before one left for later, a host with this host's OS before the others, then host name. Same hash: `Sources`. Other hash: `Variants`. Lists that gain entries: see "List settings entry by entry". An item is decided when every instance is. | one item per id | `[fedora, windows]` / "windows has another version" |

**Removed there** (`removed_there`). What another host has no longer is no
entry of its mirror; the settled pair still names it. It is listed when the
pair's `m` equals the hash of this host's item (a CLAUDE.md section also under
another heading) and the source has no entry of that id. Settings, CLAUDE.md
sections and rule files: **ask**. Other kinds: info. Text: "removed on fedora
since both were the same; this host still has it, and so do debian and windows".
The rules above do not judge it. It is not listed when

- the mirror does not prove it: `host.json`, `settings.json` (every install has
  one, the hooks are in it) or the file that would hold the item is missing or
  empty, anything of that mirror could not be read, something still stands at
  the path of the file or skill, or `skip` in `exchange.json` covers it;
- the source has the pair's content under another heading or name (all kinds
  but settings, plugins and marketplaces);
- it is a setting of rule 5, was written by a tool, is a hook of which only the
  time limit changed there, or belongs to a plugin, marketplace or skill that
  both hosts have in different versions.

A plugin or marketplace and the setting that names it are one item, and the
setting speaks for it. Several hosts that removed the item are its `Sources`;
`StillOn` names the others that have it, whichever hosts are compared. When
another host offers the same id with other content, that is asked first, with
the flag `removed_on:<host>`. `Item.Removed` is set, `Mine` holds the content
and `Theirs` is empty.

Fallbacks, all towards asking: no settled pair (first run, lost file) means
rules 4 and 12 do not match; no version or versions not comparable means
rule 11 does not match; an unknown source OS never hides. A part whose head
is identical here or not a difference is judged alone by the rules.

Invariants (tested over every fixture): one disposition and a non-empty
reason and sentence per item; each id once; no `ask` has a local counterpart
unless its kind is `claude_md` or `rule` or its reason is `adds_entries` or
`removed_there`;
parts are never listed on their own; asks + info + hidden + parts + folded
instances = raw differences.

**Hidden groups** for the count line:

- "other versions of things that already work here": `exists_here`,
  `newer_here`, `changed_here`, `adapted_there`, `same_hook_here`;
- "specific to one host": `host_setting`, `other_os`, `project_only`;
- "nothing to merge": `nothing_to_merge`, `nothing_new`, `made_by_tool`,
  `declined_before`.

Hidden is by rule, never by an automatic `declined` record: a rule that
misfires is fixed by the next version, and nothing has to be undone. The
same holds for information that was noted as seen: it is a mark, not a
decision, and no record says `declined` unless the user said no.

**Memory notes** are never a question for the user:

| # | Signal | Result |
|---|---|---|
| M1 | Body hash equals the bank entry of the same name. | Not an item. |
| M2 | The type is known and not `feedback` or `user`, the source's home is known, and the project folder is not the slug of any host's home on the share (this host included). | hidden, `one_project`; never recorded |
| M3 | Same body hash from several hosts, under any name. | One note with its sources. |
| M4 | Tier: `in_bank` = the name (lower case, `_` and `-` alike) exists in the bank with another body; `likely` = `feedback` or `user` in a home project; `other` = the rest. | disposition `info`, reason `memory_note` |

### Parts, sources, versions

One item per id. Identical content from several hosts gives `Sources`; other
content of the same item gives `Variants`. What only makes sense together
is one item with `Parts` (rule P2): a skill with the hooks and status line
that run its files, its agents and commands and its override setting; a
hook script with the hooks that run it; a plugin with the setting that
switches it on and its marketplace. A part that also exists here (the status
line) is still attached, with `ExistsHere`.

One item is one question, also when hosts have different versions of it
(`versions.go`). The list, the detail and the review page name the version of
the instance that speaks for the item, and show each other version by its line
diff against that one (`Variant.Diff`; the files of a skill that differ in
`Variant.Files`; lists that gain entries: by the entries they would add).
`BriefDiff` cuts what two long lines have in common; it runs after the
redaction. A version that would be hidden on its own (this host's own older
text, a hook script for another OS) is no part of the question
(`Variant.Aside`), except next to a removal, because it would be new once the
item is removed here.

An answer covers every version that was shown, with its parts:

- `declined` declines them all.
- `merged` is written for the version that was taken, on every host that has
  it, and settles the others that were shown. `<id>@<host>` names that version.
  Without a host it is the one that is now the same here (or gone here, for a
  removal), when that one was shown, else the one that speaks for the item. A
  list that still offers entries is not settled (`Incomplete`), unless the
  caller named the host whose list was taken instead: then its entries are
  declined with it.
- `later` covers everything, as it decides nothing.

A settled version is recorded as `declined` with `only` and `took` (the host
whose version was taken), never as `merged`: its host would conclude that its
version is the one in use here (rule 3). When it changes, it is judged afresh,
not as something that was declined (rule Q1 does not apply).

What was shown is kept in `<state dir>/shown.json` (`"<record id> <hash>"` →
the last time, for 30 days), written by the list, the detail and the review
page (`MarkShown`, best effort). A version that is not in it, because it arrived
or changed between the question and the answer, was filtered out with `host` or
was cut off a long list, is not recorded; `DecideMany` names its hosts in
`Recorded.Unseen`. It is judged like any other that comes after a decision: a
text is asked, the rest is information after a no (rule Q1). When no version of
an item to review was shown as it is now, nothing is recorded and the item is in
`Unshown`. Only while the file is empty (the list came from an earlier version
of claude-exchange, or there was none) does the answer cover the version that
speaks for the item. The same holds for an item that is no question, as long as
none of its versions was shown.

### List settings entry by entry

`additions(theirs, mine, declined)` compares two arrays as sets (entries by
canonical hash) and the `modelSettings` object by member (entry hash =
hash of `[key, value]`). Only entries missing here are ever offered;
nothing here is removed or reordered. A decision on an `adds_entries` item
stores the hashes of the entries offered in `elems`; entries declined
before, whichever host offered them, are not offered again and are carried
forward on later decisions.

The entries that several hosts would add to one list (or the members they
would add to `modelSettings`) are one item: every entry once, the hosts as
`Sources`, and each host's record holds the `elems` it offered. A host
whose member has another value than the one shown is another version.
`merged` is not written for a host whose entries are not all here; the
call names such an item under `Incomplete`. The detail and the review page
show only the entries to add, never the whole list or a diff.

### Baseline

`<state dir>/baseline.json`:
`{"v":1,"host":"…","home":"…","pairs":{"<id>@<host>":{"t":"…","m":"…","at":"RFC3339"}}}`.
A file written for another host or home folder (a copied state folder) is
not used.
A pair is written when the item is equal on both hosts, when a CLAUDE.md
body is found here under another heading, and when rule 3 matches. It is the
only way to tell "this host is ahead" (rule 4) from "the other host changed"
(rules 12, 14); file times are not used (clocks differ between the hosts).
The file is saved only when changed, under lock `baseline`, best effort: the
save applies this run's changes to the file as it is under the lock and
gives up when the lock is held. A pair whose source entry no longer exists is
kept as long as this host has the item, with the time it was first missed in
`gone`: "Removed there" lives on it. When the item is the same on both hosts
again, the pair gets a new `at` and loses `gone`. When the item is gone here
too, `m` becomes empty, and the pair is dropped a day later, in a run that read
every mirror; until then `merged` for it is answered with "already the same".
The field `gone` is optional, and a file without it is read as before. The generation before
each save is kept as `baseline.json.bak` (after the first save: a copy of
the file itself) and is read when the file is missing or damaged. A damaged
file is moved aside (`baseline.json.damaged`) as soon as it is read, under
the lock, and the copy is put in its place; it is never overwritten. A run
that finds the file or its copy missing writes it again. Without a pair nothing is hidden as "only this host changed
it": a text this host changed on purpose is asked once more. What is lost
with a pair is the line "changed on the other host since both were the same":
such an item is then `exists_here`, hidden. It is never mirrored.

### Decisions

`<state dir>/decisions.json`: `{"<item id>@<source host>": {decision, hash, at,
note, elems?, hook?, only?, took?, seen?, seen_hash?, seen_at?}}`. Keys, the first
four fields and the three decision values are those of earlier versions of
claude-exchange; the other fields are optional and those versions ignore them:
`hook` names what a hook entry does (the hash of its hook key), `only` marks a
decision made for one host's copy, `took` a version that was settled because the
one of another host was brought here, and `seen`, `seen_hash`, `seen_at` mark
information that was noted as seen (the reason code, the content hash, the
time). A file that holds `null` is empty, and a record whose value is `null` is
no record. All writes go through one function: lock `decisions` (retried every
25 ms for up to 15 s), one load, one atomic write.

- A `merged` or `declined` decision with the hash of the current content
  settles the item, for the same content on any host (rule P1). `later`
  keeps it listed but out of the counts.
- `DecideMany(env, []Choice{ID, Host, Decision, Note}, DecideOptions{MemoryRest, DismissInfo})`
  records a whole review with one comparison and one write: per id one
  record for every host and part of every version that the answer covers (see
  "Parts, sources, versions"; parts have the note "part of <id>"). The id of a
  part is not
  recorded and goes to `Parts` with its head ("setting:statusLine comes
  with skill:gauge and is decided with it: name skill:gauge"): a decision
  on a part would decide the whole item. Only an id that names the same
  change decides its head: `setting:enabledPlugins.X` for `plugin:X`, and
  the same hook under another event. `Host` limits a choice to that host's copy (recorded with `only`). An id
  that is no difference (any more) goes to `AlreadySame`, an id that names
  nothing to `NotFound`; the call fails only when nothing at all was valid.
  `MemoryRest` (`declined` or `later`) records every listed memory note that
  no choice names. `DismissInfo` notes every undecided `info` item as seen: it adds
  the mark (`seen`, `seen_hash`, `seen_at`) to the item's record and keeps
  an earlier decision of the user as it is; an item without one gets a
  record `later` with the note "information only". It never writes
  `declined`. The line is not repeated while the item has that content and
  is information for that reason (rule Q1a). `DecideResult` also
  names the hosts whose listed memory notes are now all decided
  (`MemoryDone`) and the items still to review that the call did not name
  (`Open`).
- A decision on a removal is kept under `removed:<item id>@<host>`, with the
  hash of `"removed\n" + m`, so it says nothing about the item itself. `declined`
  means that this host keeps it, whichever host removes it; it does not count
  when the pair is younger (the item was the same on both hosts again since).
  `merged` is refused while this host has the item (`StillHere`).
- `Decide` is `DecideMany` with one choice.

`items.Pending(env)` gives the `Summary` for the digest and the status
line: the items to review per kind after folding (info, hidden and `later`
are not counted), a stable `Fingerprint` and the `Keys`.
`items.PendingMemories(env)` counts the memory notes still to sort (listed,
undecided, not left for later; the same text from several hosts once) and
returns their keys.

### State files and mixed versions

| File | Content | Seen by earlier versions |
|---|---|---|
| `decisions.json` | as above; more keys per decision call | read unchanged; `elems` is dropped only if an earlier version rewrites the file on that host |
| `baseline.json`, `baseline.json.bak` | settled pairs, and the generation before the last save | never read |
| `shown.json` | which versions of the items to review the user was shown | never read |
| `news-late` | left by a session start whose digest ran out of time; the hook then syncs at once (§10) | — |
| `hash-cache-2.json` | file hashes with home folder references and a skill's OS marker counts | keeps its own `hash-cache.json` |
| `seen.json` | `announced_keys` hold `ask <id> <hash>` (§7) | a host put back on an earlier version announces once |
| `package.json`, `package-release/` | the Python packages on this host and what the last sync did with them; the copy of one while a sync deploys it (§10, Package) | — |
| `names.json`, `former-skill/` | the move to the present names (§10, Former names) | — |
| `sync-error.json`, `sync-error-elevated.json` | what keeps failing in the syncs of this host (§2) | an earlier version reads only `error`, and removes the first file after a sync that ended |
| `review/last.json` | result of the last review page, mode 0600 | — |

Only `seen.json` and `decisions.json` are mirrored. The one cross-host read
is `hosts/<h>/state/decisions.json` (rule 3), whose shape did not change;
every rule works without it. Hosts with
different versions of claude-exchange share no new format.

**Redaction.** `Redact` hides token-like values (runs of 24 or more
characters of `[A-Za-z0-9+/_=-]` with letters and digits, and long hex
runs), the password of an address (`scheme://user:password@host`), the
value of a parameter of an address whose name says secret (`?token=…`,
`&api_key=…`, of any length), an AWS access key id (`AKIA…` or `ASIA…`, 20
characters), a token with the first characters of GitLab, GitHub or Slack
(`glpat-`, `ghp_`, `github_pat_`, `xoxb-`) and the value after `Bearer` or
`Basic`. `inlineValue` gives compact JSON of at
most 60 characters for a list line and prints `<hidden>` for members whose
name says secret, and for the value after a program argument such as
`--api-key` or `-u`. A name is judged by its whole words (cut at `_`, `-`,
`.` and camelCase): `token`, `secret`, `password`, `passwd`, `passphrase`,
`pwd`, `credential`, `dsn`, `cookie`, `bearer`, `authorization`, `apikey`
anywhere; `key`, `auth`, `pass`, `pin`, `sig`, `priv` as the last word;
so `MAX_THINKING_TOKENS`, `keybindingMode` or `awsAuthRefresh` stay
readable. `RedactDetail` does the same for the text shown on the review
page, line by line: JSON members, `NAME=value`, program arguments,
`X-…-Key:` headers and `name = "value"`. `Printable` replaces control
characters in ids and summaries by visible escapes wherever they are
printed. Lists, summaries and the page are redacted; `diff item=`
prints an MCP definition in full, because the apply command needs it.

## 5. Search (`internal/search`)

- `search.Run(env, Query{Text string, Regex bool, In []string, Hosts []string, Project string, Since time.Time, Limit int}) ([]Hit, error)`.
  `In` ⊆ `transcripts, history, memory, tools, scratch, config`
  (default: transcripts, history, memory, tools). For this host the live
  local directories are searched; for other hosts their mirrors. Plain text
  is matched case-insensitively. Transcripts are scanned in parallel (worker
  pool of NumCPU), newest files first, lines read with an unbounded line
  reader (lines can be many MB); a cheap byte pre-filter runs before any JSON
  parsing. A matching transcript line is decoded and the match is located in
  the user text, assistant text, tool-use input or tool result; the Hit
  carries a snippet of about 300 chars around it (for file hits, within the
  line of the match, plus its neighbours when that line is short). At most 3
  hits per session, a session's subagent transcripts included; results
  sorted newest first; default limit 20, max 100. Query text is at most 1000
  characters. Config search of this host also covers its own filtered
  `claude.json` on the share (never the live `.claude.json`); a project
  folder listed under several spellings is searched once.
  `Hit{Host, Kind, Path, Session, Project, Time, Role, Line int, Snippet}`.
  Scratch search matches file names and the content of text files ≤ 1 MB.
- `search.Sessions(env, host, project string, since time.Time, limit int) ([]SessionInfo, error)`
  — top-level sessions (not subagents) newest first:
  `{Host, Project, ID, Path, Start, End, SizeBytes, FirstPrompt, Subagents int}`.
  `FirstPrompt` = first real user message (not meta, not a tool result, not
  starting with `<`), cut to 160 chars.
- `search.Render(env, host, session string, RenderOpts{FromLine, MaxChars int, Grep string, IncludeResults bool}) (text string, nextLine int, err error)`
  — readable rendering of a transcript: `[time] USER: …`, `ASSISTANT: …`,
  `TOOL <name>: <command / file / compact input>`, and with IncludeResults
  the first 400 chars of each tool result. `session` is a session id (searched
  under the host's `projects/`, including subagent transcripts) or a path
  inside the mirror. `Grep` keeps only matching entries plus one entry of
  context either side; it matches the full entry (whole texts, tool inputs,
  tool results even without IncludeResults), and a part whose shortened
  form hides the match is shown as the ~300 characters around it. Default
  MaxChars 12000, max 40000 (the `transcript` tool lowers larger
  values to 19000 so a page fits its 20 000-character output). Paths outside
  the host's mirror / live Claude dir are refused; Git Bash (`/c/…`) and WSL
  (`/mnt/c/…`) paths are translated on Windows (`core.NativePath`). An
  unknown id wraps `search.ErrNoTranscript`.

Transcript line format (JSONL): objects with `type` `user` or `assistant`
(others ignored), `timestamp`, `cwd`, `sessionId`, `isMeta`,
`isCompactSummary`, `message.content` that is a string or an array of blocks
`{type:"text",text}`, `{type:"tool_use",name,input}`,
`{type:"tool_result",content}` (content string or array of text blocks).

## 6. Bank (`internal/bank`)

**Shared memory** — `memory/<name>.md`, same format as Claude's auto-memory:

```markdown
---
name: <kebab-case>
description: <one line>
metadata:
  type: user | feedback | project | reference
  origin_host: fedora
  created: 2026-12-19
  updated: 2026-12-19
---
<body>
```

`bank.Remember(env, Memory{Name, Description, Type, Body})` creates or
replaces (keeping `created`), then regenerates `memory/MEMORY.md`: one line
per memory `- [<name>](<name>.md) — <description>`, sorted by name.
`bank.Forget(env, name)` moves the file to `memory/.trash/`.
`bank.Memories(env)` lists them.

**Tools** — `tools/<name>/tool.json`:

```json
{"name": "", "description": "", "entry": "", "language": "", "run": "",
 "os": ["linux", "windows"], "interpreter": "", "deps": {"python": [], "npm": [], "programs": []},
 "params": "", "side_effects": "", "notes": "",
 "origin_host": "", "origin_session": "", "created": "", "updated": "",
 "tested_on": [{"host": "", "date": ""}], "status": "reusable"}
```

`bank.ToolSave(env, manifest, files []FileSpec{Src, Dest})` — copies each
source file or directory into `tools/<name>/<Dest>` (build folders, Python
environments and caches inside it are left out; Dest defaults to the
base name; must stay inside the tool dir), keeps the previous version of
overwritten files under `tools/<name>/.prev/`, writes `tool.json` (preserving
`created`, appending to `tested_on` only when asked), regenerates
`tools/INDEX.md` (`- **<name>** (<language>; <os list>) — <description>`).
`bank.Tools(env, query)` lists manifests (substring match over name,
description, notes), each with its absolute directory on this host.

**Handoffs** — `handoffs/<YYYYMMDD-HHMMSS>-<slug>.md` with frontmatter
`title, from, to (host name or "all"), created, status (open|done), closed,
closed_by` and a markdown body (the brief: goal, procedure, rules, lessons).
`HandoffCreate`, `HandoffList(env, status, forHost)`, `HandoffClose(env, id, note)`
(appends the note under `## Outcome`).

**Inbox** — `inbox/<host>/`. `InboxPut(env, toHost, paths []string, note)`
copies files or whole directories (`.git` is kept, no size limit; folders
skipped by name as in scratch; build folders, Python environments and caches
inside a sent folder are left out and listed, unless named as a path
themselves) to `inbox/<toHost>/<base name>`; refuses to overwrite
unless the caller passes `overwrite`. Everything is copied to hidden
`.<name>.<this host>.cx-new.tmp` siblings first, without the lock on the
exchange, and then renamed into place under it: a long copy keeps nobody
waiting, and a failed one leaves the old entry in place. It
appends a line to
`inbox/<toHost>/.log` (time, from, name, note). `InboxList(env, host)` lists
top-level entries with size, date, sender, note. `InboxRemove(env, name)`
deletes an entry from this host's own inbox only.

All names coming from tool arguments are validated: no path separators, no
`..`, not empty, ≤ 80 chars; every resolved path is checked to be inside the
intended directory.

## 7. Digest (`internal/digest`)

`digest.SessionStart(env, source, cwd string) string` — text for the
SessionStart hook, at most 9000 chars, built without scanning transcripts.
`source` is the hook's `source` field (`startup`, `resume`, `clear`,
`compact`, `fork`), `cwd` its `cwd` field, the session's working directory.

```
[claude-exchange] Exchange <share root> — this host: fedora. Other hosts: windows (synced 2026-12-18 19:48), debian (synced 2026-12-18 22:35).
Shared notes (each is <share root>/memory/<name>.md — read a file when it is relevant; save facts that hold on every host with the claude-exchange tool remember):
- name: description
…
New from other hosts since this host last looked: 3 to review (2 CLAUDE.md rules, 1 setting; from fedora, windows); 12 memory notes to sort; 2 new shared tools (title-card, …); 1 open handoff for this host ("…"); 2 entries in the inbox. Mention this to the user once, in one line; /claude-exchange handles it in one grouped prompt and applies nothing without the user's approval.
```

- The first two blocks (header, memory index) are printed for every source.
- With a server the header has a second line, from `remote.Summary`: the server,
  the last sync with it and its method, what went wrong at the last try with what to do about
  it, how many changes wait here, and how many files were changed on two hosts.
  It comes from `remote-status.json`; hooks never use the network.
- When every sync of this host fails, the header has a line `PROBLEM, tell the
  user: …` with the reason and the command to run (`mirror.Problem`, §2). It has
  such a line too when single files failed in more than one sync in a row
  (`mirror.FileProblem`).
- The memory index is built from the files in `memory/`: one line per
  memory, those of type `feedback` (the user's rules) first, then the
  others, each part sorted by name.
  - A memory is left out when `<claude dir>/projects/<slug of cwd>/memory/`
    has a file of the same name (`_` and `-` count as the same): Claude Code
    loads that folder's index itself. Without `cwd` or that folder nothing
    is left out. When nothing remains, one line says so.
  - A description has at most 400 characters. When the lines do not fit in
    what the header and the "New …" line leave of the 9000, all descriptions
    are cut to one common length, the longest that fits, after a whole word
    and with `…`. Shorter ones stay whole.
  - Only when even the names alone do not fit does the index end with
    `(N more in MEMORY.md)`.
- The "New …" line is printed only for `startup` and only when the news
  (keys of the items to review + new tools + new shared memories by other
  hosts + open handoffs for this host + inbox entries + memory notes of
  other hosts still to sort) holds an element that is not in
  `seen.announced_keys`: news that only shrank (an item decided, a handoff
  closed) is recorded quietly and does not bring the line back.
- Only `ask` items count ("N to review", by kind, with their source
  hosts), plus one part "N memory notes to sort". Items that are only
  information, hidden or left for later never appear and never bring the
  line back.
- The key of an item to review is `ask <id> <hash>`, whichever host has it.
  Earlier versions stored `pending <id>@<host> <hash>`; when comparing, such a stored
  key is read as `ask <id> <hash>` (the host is cut at the last `@` before
  the last space), so the upgrade announces nothing again. After printing it, `seen.json` is
  updated: `announced` fingerprint, `announced_keys`, `tools_seen`,
  `memories_seen` (timestamps). Open handoffs and non-empty inbox are
  repeated at every startup regardless (they are tasks, not news), in a
  shorter line. Gathering the news is bounded to 150 ms; past that the line
  is skipped and `seen.json` left alone.
- Share unavailable: for `startup` one line `[claude-exchange] Exchange not
  available (<reason>); the claude-exchange tools will not work in this
  session.` and nothing for other sources.

`<state dir>/seen.json`: `{announced, announced_keys, tools_seen, memories_seen, memory: {host: time}}`.

## 8. Tools (`internal/app`) — same handlers for MCP and CLI

`app.Tools() []ToolDef` (name, title, description, JSON schema, hints) and
`app.Call(env, name string, args map[string]any) (string, error)`. Results
are compact plain text meant for a model (no JSON dumps, no decoration),
at most ~20 000 chars; longer output is cut with a line saying how to narrow.
Error texts are cut the same way and never echo long argument values.

The names are short, because Claude Code shows the name of the server in front
of them. A mail server or a crypto exchange can be connected to the same
session, so every description says in its first words that it is about the
Claude Code hosts of this user. Before 1.4.0 the names began with `exchange_`.
`app.Call` still takes those, for sessions that were open during the update;
they are not listed.

The hints are the four annotations of MCP, always all four. `openWorldHint` is
false: a tool reaches only the user's own hosts. `status`, `diff`, `search`,
`sessions`, `transcript` and `tools` are read-only; they write nothing but
caches in the state dir. A tool with several actions has the hints of its
strongest one. `destructiveHint` is true where something is removed or replaced
and no copy is kept: `sync` (config files in the mirror), `decide` (the earlier
decision), `remember` (a memory of the same name), `tool_save` (the manifest),
`inbox`. It is false for `handoff`, which only adds.

| MCP tool | CLI | arguments |
|---|---|---|
| `status` | `claude-exchange status` | — : hosts, last sync, share free space (warn < 1 GB), the server, its last sync and the method (rsync or scp), what keeps failing in the syncs, conflict copies, what is to review, open handoffs, inbox, versions, where the lists of what is copied are |
| `sync` | `claude-exchange sync` | `verify` bool, `local` bool (leave the server out); CLI only: `quiet` (no output; a missing share then exits 0 with one line on stderr), `wait` (for the last sync: wait up to 40 s for a running sync, then sync; see §12 for the server part) |
| `diff` | `claude-exchange diff` | `kind` (one kind, or `all` = everything but memory; `memory` = the memory notes), `host`, `show` (`ask`, `all`), `include_decided` bool (implies `show=all`), `page` (1 to 1000, with `kind=memory`), `item` (one id in full) — see "Output of diff" |
| `decide` | `claude-exchange decide` | `merged`, `declined`, `later` (lists of ids), `note`, `dismiss_info` bool, `kind` (`memory`), `rest` (`declined`, `later`; with `kind=memory`); or the older form `item`, `host`, `decision` (merged/declined/later) — see "Output of decide" |
| `search` | `claude-exchange search` | `query`, `regex`, `in` (array), `hosts` (array), `project`, `since` (YYYY-MM-DD), `limit` |
| `sessions` | `claude-exchange sessions` | `host`, `project`, `since`, `limit` |
| `transcript` | `claude-exchange transcript` | `host`, `session`, `from_line`, `max_chars`, `grep`, `results` bool; without `host`, an id not found here is looked up in the other hosts' mirrors |
| `remember` | `claude-exchange remember` | `name`, `description`, `type`, `body`, or `forget` (name) |
| `tools` | `claude-exchange tools` | `query` |
| `tool_save` | `claude-exchange tool-save` | manifest fields + `files` (array of `{src, dest}`), `tested` bool |
| `handoff` | `claude-exchange handoff` | `action` create/list/close/show, `title`, `to`, `body`, `id`, `note`, `status` |
| `inbox` | `claude-exchange inbox` | `action` list/put/remove, `to`, `paths` (array), `note`, `name`, `overwrite` |

CLI argument convention: `claude-exchange <command> [--key value]… [--flag]`;
array arguments repeat the key or use commas; `--json '<object>'` passes the
whole argument object. The CLI resolves relative `inbox` paths and `tool-save`
sources against the working folder (MCP callers must pass absolute paths).
Where an output names the next call, the CLI prints it as a command (`--show
all`, `claude-exchange diff ID`) and the MCP server as arguments (`show=all`,
`diff item=<id>`); this document shows the second form.
Other commands: `claude-exchange hook session-start|session-end` (reads the
hook JSON on stdin), `claude-exchange mcp`, `claude-exchange init`,
`claude-exchange install`, `claude-exchange deploy`, `claude-exchange
uninstall`, `claude-exchange version`, `claude-exchange doctor` (checks config,
share, server, hooks, MCP registration, scheduler and prints what is wrong and
how to fix it), and `claude-exchange review` (below). There are 12 tools;
`claude-exchange review` is not one of them.

### Output of `diff`

The default list holds only the items to review, grouped by kind (not by
host), then one line of information, one line counting what is hidden, and
one closing line:

```
3 to review on debian (from fedora, windows). Nothing is applied until the user agrees. Each line: id — what it is [source; notes].

CLAUDE.md rules (2)
- claude_md:check-every-recipe — new section "Check every recipe before baking it" [fedora; close to your section "kitchen scale"]
- claude_md:backup-jobs — section "Backup jobs" differs from the one here [windows; names paths or programs of another OS]
Settings (1)
- setting:worktree — new setting worktree = {"baseRef":"fresh"} [windows]

For information, no decision needed (2): made for another OS only: skill registry-tidy (with 1 agent); need folders that are not on this host: skill tide-table (~/harbour).
12 hidden (6 other versions of things that already work here, 4 specific to one host, 2 nothing to merge): show with show=all.
One item in full: diff item=<id>. Ask the user once, in groups (skill /claude-exchange), then record every choice in one decide call. An item the user leaves unanswered stays undecided: record it as later, never as declined. Memory notes of other hosts: kind=memory.
```

- Other first lines: `3 to review on debian (from windows; kind setting).`,
  `3 to review on debian (+1 left for later) (from …).`,
  `2 items left for later on debian, nothing new.` (the items follow; the
  line says they are still undecided), `Nothing to review on debian.`
  (followed by the information, hidden and closing lines when they apply).
- Notes in the brackets: "comes with 3 hooks and a status line (this host has
  its own status line)", "ships its own installer (scripts/install.py)",
  "needs <path>, not found here", "close to your section …", "names paths
  or programs of another OS", "changed there since both were the same", "windows has
  another version", "left for later on <date>", "declined on <date>,
  changed since".
- Under an item with several versions: `    windows (+) next to fedora (-):`,
  with what the rules or the file list say about that version, then its changed
  lines, at most 8 of 160 characters each. The closing line then says that a no
  declines all of them and that the one brought here is recorded as
  `merged=<id@host>`.
- The information line is cut at 600 characters with `… (+N more:
  show=all)`. It names a hook by its event and matcher (`hooks PostToolUse
  "Bash", PreCompact`), not by the hash in its id.
- `show=all` adds, after the list, "For information (N)" and one section
  per hidden group ("Hidden: specific to one host (4)"), one line per item with its
  reason sentence. With `include_decided`, a decided line ends with
  `decided declined 2026-12-19` (or `noted as seen …`).
- `item=<id>`: the summary line; a second line that starts `To review:`,
  `For information:`, `Hidden:` or `Part of <head id>:` with the reason
  sentence and the sources; "Comes with (N), decided together with it:"
  and its parts; notes; `Source:`; `Apply to:` or `Apply with:`, or `No
  command:` when a name or source from the other host has characters that mean
  something in a shell; for
  `adds_entries` a block `--- adds (only these entries are new here) ---`; for
  each other version a block `--- version of windows (- fedora, + windows) ---`;
  then `--- theirs (<host>) ---` and, when both sides exist, `--- diff (`.
  These substrings are stable: `--- theirs (<host>) ---`, `--- diff (`,
  `Apply to: `, `Apply with: claude mcp add-json`, `never edit
  .claude.json`, `never edit installed_plugins.json`,
  `Blocked in exchange.json:`.
- `kind=memory`: the notes still to sort, in three tiers ("Likely worth
  sharing: the user's preferences and feedback", "Other notes", "Already in
  the shared notes under the same name, text differs"), under headings
  "host, files in folder/", one line `- id [type] description (also on …)`
  with the description cut at 90 characters. A page holds at most 100 notes
  and stays under the output limit, so no note is ever cut off; the last
  line of a page names the next one. The first line counts the hidden
  notes and says that the user is not asked about them.

### Output of `decide`

```
Recorded 5 items: 4 merged, 1 declined (9 records: every host and version that was shown, with their parts).
Other versions, settled because one was brought here (1): claude_md:style of fedora.
Another version that was not shown is not decided (1): claude_md:paths of windows. See it with diff item=<id> host=<host>.
Not recorded (1): claude_md:tests. The user was not shown what it is now, so it stays undecided. diff item=<id> shows it.
Noted 2 information items as seen.
Already the same here, nothing to record (1): claude_md:code-comments.
Not recorded (1): setting:statusLine comes with skill:gauge and is decided with it: name skill:gauge.
Not found (1): setting:typo — not an item here; list the items with the diff tool.
Not named, still to review (2): setting:a, setting:b.
```

- An id in "Not recorded as merged for every host" was named: it is not
  repeated under "Not named".

- Exactly one of two forms: the lists (`merged`, `declined`, `later`, with
  `dismiss_info`, or `kind=memory` with `rest`), or `item` + `decision`
  (+ `host`), whose line stays `Recorded: <id> from <hosts> → <decision>.`
- `declined` is for an explicit no only. What the user left unticked or
  unanswered goes in `later`; the descriptions of the tool and of its
  arguments say so. `rest` exists only with `kind=memory`, where the model
  sorts by itself: it can never decline config items that were not named.
- `kind=memory merged=[…] rest=declined` records every listed note:
  `Recorded 30 memory notes: 10 merged, 20 declined. All new memory files
  of fedora and windows are reviewed; they no longer show as news.` The
  hosts in `MemoryDone` are marked as seen for the digest.

### `claude-exchange review` (`internal/review`)

`claude-exchange review [--notes FILE] [--timeout 60m] [--no-open]` shows the
items to review on one local page and waits for one answer. It is a foreground
command of the CLI, not an MCP tool: AskUserQuestion carries at most four
questions of four options, and a page is the form that works for a long list.

- **Page.** One card per item to review, grouped by kind: summary, sources,
  claude-exchange's notes, the session's note and suggestion, and under
  "Details" what comes with it, the new entries, the full text or diff (through
  `RedactDetail`). Answers: Merge, Decline, Later, and Adapt on a card whose
  notes hold an adapted text; per group "Set all". Items that another host
  removed stand in groups of their own after the others, with the text of this
  host and the answers Remove here (`merge`), Keep (`decline`) and Later. A card
  whose item has several versions shows their differences and has one Merge for
  each (`merge@<host>`); "Set all: Merge" does not choose between them. The suggestion
  from the notes file is shown as text ("Claude recommends: …") and is never selected:
  an answer counts only after a click on it, or on an "As recommended" button
  (one per group, one for the whole page). An item without an answer stays
  undecided. The page shows its closing time next to Send and warns five
  minutes before. When Send fails or the time is over, the page stays visible
  and shows the chosen answers as one text block ("Review answers for <host>
  …", one line `<answer> "<id>"` per item) to paste into the session, which
  takes it as the answer. Memory notes, information and hidden items are not on
  the page (one closing line counts them). The page is one embedded
  `html/template` with no outside resources.
- **Notes file**: `{"<id>": {"note": "…", "suggest":
  "merge|merge@<host>|adapt|decline|later", "adapted": "…"}}`; ids that are not on the
  page are ignored. `merge` with an adapted text recommends Adapt; `adapt`
  without one is no suggestion.
- **Run.** Nothing to review: prints "Nothing to review." and exits 0
  without listening. No graphical session and no `--no-open`: exits 4 at
  once. Otherwise it takes lock `review`, listens on `127.0.0.1` on a random
  port, prints the address as its first line and opens the browser
  (`core.OpenURL`, started without a shell). On the first valid answer it
  compares again, drops the answers of items that changed meanwhile, records
  what the user declined or left for later with one `DecideMany` (an item
  without an answer as `later`), writes `<state dir>/review/last.json`
  (lists `merge`, `adapt`, `declined`, `later`, `unanswered`, `changed`),
  prints the result and exits 0. Merges are never recorded by the page: the
  session records them after applying. At the deadline (60 minutes by
  default and at most), on an interrupt or on a hangup it releases port and
  lock, prints "No answer; nothing was recorded." and exits 3. The secret of the
  address is an argument of the browser's command, so another user of the same
  computer can read it in the process list and answer first. That is accepted: a
  file with a redirect would hide it, but browsers that run in a sandbox cannot
  open files in the state dir, and the page applies nothing.
- **Exit codes**: 0 answered or nothing to review, 1 error, 3 no answer,
  4 no graphical session.
- **Safety.** A 128-bit random secret in the path, compared in constant
  time; only `GET /r/<secret>/` and `POST /r/<secret>/submit` exist; `Host`
  must be `127.0.0.1:<port>`; on POST, `Origin` (when present) must be the
  page's own, `Sec-Fetch-Site` (when present) `same-origin`, the content
  type `application/json`, the body at most 1 MiB, every id a card of the
  page and every value an answer that its card offers, all checked before anything
  is recorded; one answer only, a later one gets 410. Headers:
  `Cache-Control: no-store`, a CSP that allows only the page's own script
  (by nonce) and inline style, `X-Content-Type-Options: nosniff`,
  `Referrer-Policy: no-referrer`. Read and write limits on the server. The
  page cannot apply anything. Nothing is left running: no port, no
  process, no lock.

## 9. MCP server (`internal/mcp`)

Newline-delimited JSON-RPC 2.0 on stdin/stdout, UTF-8; logs only to stderr.
Methods: `initialize` (server info `claude-exchange`, capabilities
`{"tools":{}}`, an `instructions` string under 4000 chars), `ping`,
`tools/list` (§8: with `title` and `annotations`), `tools/call` (result
`{"content":[{"type":"text","text":…}], "isError":bool}`), notifications
accepted and ignored, any other request → error -32601. JSON-RPC batches (an
array on one line) are answered with an array (an empty batch: -32600).
Protocol version: answer with the version the client asked for when it is one
of the known revisions, otherwise with the newest revision we know. Revision
2026-07-28 and later (no initialize, `server/discover`) are not supported yet;
dual-era clients fall back to initialize. Requests are handled sequentially.
Lines of any length are accepted. With a server the instructions also hold the
line of `remote.Summary` (§7). The process exits when stdin reaches EOF. Idle =
blocked in a read: no timers, no goroutines doing work.

## 10. Hooks, install, scheduler (`internal/install`)

`claude-exchange hook session-start`: read stdin JSON (`source`, `cwd`), print
`digest.SessionStart`, then start a detached `claude-exchange sync --quiet`
(unless any sync finished in the last 2 minutes (`mirror.LastRun`), a hook
started one then, or the lock is held; the 2 minutes do not count when the
digest ran out of its time budget and left `<state dir>/news-late`, as on the
first start after an update: that sync fills the cache), run the self-update
check, exit. Must return in well under 200 ms. `claude-exchange hook
session-end`: start a detached sync and exit at once. Detached = new session
(Linux `Setsid`) / `DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP |
CREATE_NO_WINDOW` (Windows), stdio closed, not waited for. Hooks never fail the
session: every error → exit 0. When the local copy of a server is missing, both
hooks start the sync that fetches it.

`claude-exchange init --share PATH [--host NAME] [--no-scheduler] [--dry-run]`
creates an exchange, run from an unpacked release: it writes `.cx-root` into
PATH, puts the release there (see Deploy) and runs the install steps below from
the host name on. The options are checked before anything is created, and a
PATH that looks like `server:folder` is refused with a word about `--remote`.
PATH must be empty, or missing while the folder above it exists; a missing
parent usually means a drive that is not mounted. A folder that is an exchange
already is joined and not changed, except that one without `bin/VERSION` (an
init that stopped half way) gets the release.

`claude-exchange init --remote TARGET [--share PATH] [--method M] …` creates it
on a server. The folder on this side is PATH, else the exchange this program
runs from, else the configured one, else the local copy (§12). The folder on
the server must be empty, or missing while the folder above it exists; it
becomes 0700. An exchange that is there is joined. The release goes into the
folder on this side, unless that has a program; the first sync sends
everything. So this also gives an exchange that exists in a folder a server.

`claude-exchange install [--share PATH] [--remote TARGET] [--method M] [--host
NAME] [--no-scheduler] [--dry-run]` joins an exchange, without options when run
from it (`<share>/bin/claude-exchange-…`). Steps, each idempotent, each printed
with its result:

1. Resolve the share root (`--share`, else walk up from the executable to
   `.cx-root`, else the configured one or the one on a mounted partition); pick
   the host name (`--host`, else existing config, else the default of §1).
   Refuse a configured name that is used on the share by a different install
   (`core.SameInstall` on `hosts/<name>/host.json`: os, user, distribution,
   computer name, home and Claude folder) unless `--host` was given explicitly;
   an explicit `--host` also lets the first sync take the folder over, and the
   output names the install it is taken from. After a change of the name it
   says what stays under the old one: the folder, open handoffs, inbox entries.
   With a server that this folder was never synced with, `remote.Fetch` runs
   before the name is chosen, in the foreground with progress lines: the names
   in use are on the server. When it fails, the install stops and has written
   no config; when only parts of the server cannot be read it goes on, and ends
   with a problem (§12). Later installs do not need the server for this step.
   `--remote` and `--method` go into `config.json`; without them its `remote`
   stays. A folder that was never synced with the configured server is refused
   unless `--remote` is given with it: two exchanges would become one.
   `--remote none` ends the use of the server: `remote` goes from the config,
   the exchange stays where it is on this side, also when that is the local
   copy (its path becomes `share_root`), and nothing is deleted anywhere. When
   another host syncs the folder with a server, the install names the command
   for that.
2. Write config; copy the binary to the local bin (Windows: also
   `claude-exchangew.exe`); copy `skill/claude-exchange` to `<claude
   dir>/skills/claude-exchange`. The skill is also embedded in the program, for
   an exchange that has none.
3. `settings.json` in the Claude dir: back it up once per day as
   `settings.json.bak-exchange-YYYYMMDD`, then add two hook entries without
   disturbing anything else, **preserving key order and formatting of the rest
   of the file** (ordered JSON, 2-space indent as Claude Code writes it):
   `hooks.SessionStart += {"hooks":[{"type":"command","command":"<local
   claude-exchange> hook session-start","timeout":15}]}` `hooks.SessionEnd +=
   {"hooks":[{"type":"command","command":"<local claude-exchange> hook
   session-end","timeout":15}]}` An existing entry of ours is replaced, never
   duplicated. On Windows the path is written with forward slashes
   (`C:/Users/…/claude-exchange.exe hook session-start`). The path is written
   bare, which bash, cmd.exe and PowerShell all run; only a path with spaces or
   shell characters is put in double quotes (bash and cmd.exe only: PowerShell
   would need `&`). A `settings.json` that is a symlink is edited where it
   points; the backup stays next to the link.
4. Register the MCP server at user scope through the Claude CLI (never by
   editing `.claude.json`, which a running Claude Code rewrites): `claude mcp
   add-json --scope user claude-exchange '{"type":"stdio","command":"<local
   claude-exchange>","args":["mcp"]}'`. An entry of ours that runs another copy
   of the program is switched to the installed one (see Another copy). When the
   Claude dir is not `~/.claude`, the CLI runs with `CLAUDE_CONFIG_DIR=<claude
   dir>` so it registers in the `.claude.json` claude-exchange reads. The CLI
   is looked up in PATH, then `~/.local/bin/claude[.exe]`. Not found → print
   the exact command for the user/session to run (on Windows in double quotes
   with `\"`, which cmd.exe and Git Bash read alike, plus a hint to type
   `claude --%` in PowerShell).
5. Scheduler (skipped with `--no-scheduler`): Linux, when `systemctl --user`
   works: write `~/.config/systemd/user/claude-exchange-sync.service` (oneshot,
   `ExecStart=<local claude-exchange> sync --quiet`, `Nice=10`,
   `IOSchedulingClass=idle`), `claude-exchange-sync.timer`
   (`OnStartupSec=2min`, `OnUnitActiveSec=15min`, `AccuracySec=1min`), and
   `claude-exchange-final.service` (oneshot, `RemainAfterExit=yes`,
   `ExecStart=/bin/true`, `ExecStop=<local claude-exchange> sync --quiet
   --wait`, `TimeoutStopSec=60`, `WantedBy=default.target`) so a last sync runs
   when the user's systemd stops, after a SessionEnd sync that still holds the
   lock (see Last sync); `daemon-reload`; `enable --now` the timer and the final service. Windows:
   `schtasks /Create /F /TN ClaudeExchangeSync /XML <state dir>/schtask.xml`
   with a task definition (UTF-16) that repeats every 15 minutes, also on
   battery (`DisallowStartIfOnBatteries` and `StopIfGoingOnBatteries` false;
   `/SC MINUTE` cannot set that), `ExecutionTimeLimit` 10 minutes (6 hours with
   a server, for a slow line), `MultipleInstancesPolicy` IgnoreNew, action
   `<claude-exchangew.exe> sync --quiet`; the XML file is deleted afterwards.
6. Linux only, not for the local copy of a server: when the share is on a local
   partition (its device is a path below `/dev`) and its mount point is not in
   `/etc/fstab`, print the fstab line; when it is not ordered for the last
   sync, print the change. Say that the session sets that up now, after asking
   the user once (never run sudo, never edit system files itself).
7. Run a first sync, with the server too, and print `status`. A server that does
   not answer then is a problem of the install, and the next sync goes on.
8. Say what is left for the user: restart Claude Code, after `claude-exchange
   init` how the other hosts join, and when a terminal does not find the
   command `claude-exchange`, how it will (`uv tool update-shell`, `pipx
   ensurepath`, `uv tool install` after a run with uvx) or the path of the
   program.

**Last sync** (`install/lastsync.go`). `claude-exchange-final.service` syncs in
its `ExecStop`, when the user's systemd (`user@<uid>.service`) stops: at
shutdown and restart, and at logout only without lingering. With lingering the
timer goes on after a logout. The network is still up at shutdown: `user@.service`
is ordered after `systemd-user-sessions.service`, and that after
`network.target` (looked at with systemd 257 and 262).

The exchange must still be mounted. systemd orders a mount with `nofail` before
nothing but `umount.target`, and unmounts it in the same moment. So the fstab
line needs `x-systemd.before=user@<uid>.service`, which works for a partition
and for `_netdev`. The start of the user's systemd, and with it the login, then
waits for the mount: `x-systemd.device-timeout=15s` (network:
`x-systemd.mount-timeout=15s`) bounds that when a disk is missing. A disk from
`/dev/mapper` gets no limit, because the time to type its passphrase would
count. A mount without `nofail` is before `local-fs.target` (or
`remote-fs.target`) and needs nothing.

`lateLastSync` compares `Before=` of the mount unit with `user@<uid>.service`
and with what that starts after. When nothing matches, `claude-exchange doctor`
reports a problem (a warning for a network share, where a user may want the
login not to wait) with the exact change: the whole fstab line with the options
added, `Before=` for a mount unit, a line for a mount that is not in fstab, or
`daemon-reload` when fstab has the option and systemd does not know it yet.

On a host without a config and without an exchange, every command, the MCP
server and the hooks give the same reason: claude-exchange is not set up yet,
with the four commands that do it, or with the one that joins the exchange on a
mounted partition (§1). `claude-exchange doctor` says only that.

`claude-exchange uninstall` removes the hooks, the MCP registration, the
note about packages, the scheduler units (and the `.wants` links `enable` made,
also when `systemctl --user` cannot run; a failed `disable` is reported), the
local binary copy (with any `.old` copies) and the skill; it leaves the share
and the local config/state and the backups of `settings.json` alone. It names
each of them, the server too, and the host's folder that the other hosts go on
listing.

`claude-exchange doctor` treats a missing scheduler (no unit files at all, or
no systemd user session) as a warning; partial or outdated units, units not
enabled, or a Windows task that runs only on mains power or another program are
problems, and so are a partition that is not ordered for the last sync and files
that the last sync could not mirror (§2). It warns
when `CLAUDE_CONFIG_DIR` and the configured Claude dir disagree. With a server it runs one `remote.Probe`, at most 30 s. A server that
cannot be reached is a warning, a refused key, an unknown host key or a missing
exchange a problem with its fix. It also warns about little space there, a
clock that differs by more than 2 minutes, a folder that other accounts of the
server can write to, and conflict copies.

**What is ours** (`internal/ours`, `install/owner.go`). Something else can have
one of our names: several mail servers for MCP are called `exchange`, and
another tool can be called `claude-exchange`. A name alone proves nothing. Ours
is

- a program at the path where this host installs it, or at the end of a path
  `.local/share/claude-exchange/` or `AppData/Local/claude-exchange/`, under
  the present name or the one before 1.4.0 (`cx`, `cxw`);
- a hook whose command is that program with `hook session-start` or
  `hook session-end`;
- an MCP entry that starts that program with the one argument `mcp`, and one
  with the name `claude-exchange` that starts a copy of it (see Another copy);
- a skill whose frontmatter has one of our names and whose text names the path
  of that program;
- a service that runs that program with `sync --quiet`, a timer with our
  description, and a scheduled task that runs nothing but that program.

Install, uninstall, self-update and doctor replace or remove only that. For the
MCP entry the proof is read from the `.claude.json` that the CLI changes; when
that file cannot be read, nothing is removed. Anything else under one of our
names is left alone: install reports a problem and says how the name gets free,
uninstall says that it left it, doctor names it. An entry `exchange` of another
program is in nobody's way. After the new MCP entry and skill are in place,
install takes ours under the former name (`exchange`) away. The rules of §4 use the same
proof, so a skill or MCP server of another program is listed like any other.

**Another copy** (`install/register.go`). A user can have registered the server
by hand, with the program in a downloaded or self-built folder. The installed
program takes the place of every other copy. An entry `claude-exchange` counts as
such a copy (`ours.Copy`) when it is a stdio server and starts

- a program with a file name of a release (`claude-exchange-<os>-<arch>`,
  `claude-exchangew-…`, before 1.4.0 `cx-…`) or `claude-exchange[w]`, the installed
  program and the command of the package, in any folder, with `/` or `\`, in any
  case, with or without `.exe`, there or not, and the arguments are exactly
  `["mcp"]`; or
- `uvx`, `uv tool run` or `pipx run`, also behind `cmd /c` or `python -m`, with
  `claude-exchange mcp`, a version of it, `--from` or `--spec claude-exchange`,
  `--python` or options that bring in no other program; or
- `python`, `python3…` or `py` with `-m claude_exchange mcp`.

Everything else stays foreign: a shell, further arguments, `cx` alone. `init`,
`install` and `claude-exchange sync` (`install.RepairServer`, called like
`Migrate`: not the last sync, not the MCP tool, never a hook) switch the entry and
say from which program. Its other fields and its `env` stay. A sync does that
only as the installed program and not with `"self_update": false`, so a host can
keep a build of its own there; `install` switches it all the same.

`.claude.json` is changed by the claude CLI alone. `add-json` replaces nothing,
so the entry is removed and added again, and the file is read afterwards. The new
entry is in `<state dir>/mcp-entry.json` (mode 0600, it can hold keys) meanwhile:
when the run is stopped in between, the next sync or install registers it. When
the CLI refuses it, the earlier entry is put back and a sync tries again after 24
hours. Doctor names an entry that runs another copy as a problem with its fix,
`claude-exchange install`.

An entry under another name at user scope is switched by a sync only when it starts
the program of an unpacked release (the file name says the platform, and no other
program is called that) and that program answers `version` with an earlier version
than the installed one: it would go on as a second, older claude-exchange. A later
one, a development build after this release, and a program that is gone stay. The
name in `mcp-entry.json` says which entry is on its way. Entries of our package need
no switch, because its command runs the installed program.

Doctor also warns about every further entry that starts our program, the installed
one or a copy: under another name at user scope, and under any name in the
`mcpServers` of a project in `.claude.json` (local scope) whose folder exists. It
gives the `claude mcp remove` command and removes nothing, because such an entry
can have settings of its own. It does not read the `.mcp.json` of projects.

**Self-update** (`install.SelfUpdate(env) (Updated{Binary, Skill}, error)`,
called from the session-start hook and from `sync`): when `<share>/bin/VERSION`
differs from the running version and the share binary for this OS exists, copy
it over the local binary (Windows: rename the running file to
`claude-exchange.exe.old` first, or `claude-exchange.exe.<pid>.old` while that
one still runs; delete every stale `<bin>.old` / `<bin>.*.old` best-effort).
Then, whenever the installed program has the share's version (just replaced,
replaced by an earlier run, or already current) and `<share>/skill/VERSION`
names that same version, make the installed skill an exact copy of
`<share>/skill/claude-exchange` if it differs: a read-only comparison first, a
write only when something differs. So a skill that changed on the share without
a new version, or was edited or damaged here, is put right at the next session
start or sync. A skill folder that is not ours is not touched. Nothing is done
while running from the share itself, when claude-exchange is not installed
locally, or when the share announces a version it has no binary of for this OS,
or with `"self_update": false` in the config. The systemd units follow at the
next sync of the new program (`install.RefreshUnits`, called like `Migrate`): a
unit of ours that differs only in its description gets the present one, then
`daemon-reload`. Anything else in a unit may be a change of the user and stays;
doctor names it.

**Former names** (`install/migrate.go`, `install/handover.go`). Before 1.4.0 the
program was `cx` (`cxw`), the MCP server and the skill were `exchange`, and
the tools began with `exchange_`. A host with such a version copies
`<share>/bin/cx-<os>-<arch>` over its program when `bin/VERSION` changes. So a
deploy writes the programs under these names too, on an exchange that has them
or that a host from before 1.4.0 uses, and removes `skill/exchange` from it:
the earlier program would go on installing that skill. A server gets the same.

The present program then runs at the former path and moves the host over:
`install.Migrate(env)`, called by `claude-exchange sync` (timer, detached sync
or by hand; not the last sync, not the MCP tool, never a hook), only as the
installed program, under the local lock `names`. Every part looks at what is
there, so a run that was stopped is finished by the next one:

1. The program is copied to its present path and must answer `version`. If it
   does not, nothing else is done.
2. The hooks in `settings.json` and `settings.local.json`, and the permission
   rules there for commands that begin with the path of the program: only its
   name changes. Backup and formatting as in install.
3. The program in our services, then `daemon-reload`; when that fails the
   services are put back. Whether a unit is enabled does not change. On Windows
   the scheduled task is made again for `claude-exchangew.exe`; one that was
   switched off stays off.
4. The skill: the present one is installed, the former folder moves to `<state
   dir>/former-skill`, because the user may have changed it. Then
   `Skill(exchange…)` in the permission rules and `exchange` in `skillOverrides`
   get the present name, so a skill that was denied or switched off stays that.
5. The MCP server and the permission rules for its tools in `settings.json` and
   `settings.local.json` of the Claude dir (`install/rename.go`). First each rule
   gets its other names beside it: `mcp__exchange__exchange_<tool>` also
   `mcp__exchange__<tool>`, which is the tool while our server still has the
   former name, and `mcp__claude-exchange__<tool>`. Then the entry with its other
   fields is added under the present name through the claude CLI, `.claude.json`
   is read again, and the former entry is removed. Only after that the rules have
   the present name alone. So whatever fails, a tool that is denied stays denied.
   A rule for the whole server `exchange` changes only when that entry is ours;
   `names.json` remembers that (`server`) for a user who removes the entry by
   hand. When another program is the server `exchange`, no rule changes; when
   another one is `claude-exchange`, no rule gets that name. `claude-exchange
   install` changes the rules the same way before it removes the former entry.
   Variables from before 1.4.0 (`CX_CLAUDE_DIR` …) in the entry's `env` get their
   present names.

What cannot be moved stays as it is and works; `names.json` in the state dir
holds it with the command to run, for example when there is no claude command.
It also holds what only the user can change (`by_hand`): `allowedMcpServers`,
`deniedMcpServers`, matchers of hooks, and the lists of MCP servers of the
projects in `.claude.json` that name `exchange` and not `claude-exchange`. A `CX_…` variable
of ours that is set, while the present one is not, is named as long as the host
has the former program or `names.json`.
`claude-exchange doctor` prints it. The first `startup` or `resume` after a move
says once, in one line, what the names are now and what is left; `compact` and
`clear` happen in a session that still has the former server.

The former program stays for 7 days after the last part was moved, and longer
while something is left, because sessions that were open have it in their hooks
and as their MCP server. It also stays while a hook, another setting or an MCP
entry of the user has its path in it (`installer.uses`): that is named, and not
changed, because a script may need more than another path. It runs the present program in its place (`exec`; on
Windows as a child with the same input, output and exit code). Then the next
sync deletes it.

When the exchange goes back to a version from before 1.4.0, a host that has not
moved yet goes back with it. A host that has moved stays as it is, moves
nothing, and `claude-exchange doctor` says how to go back: `claude-exchange
uninstall`, then `install` with the program on the exchange. Config and state
stay valid.

**Trust.** Nothing on the exchange is signed. Whoever can write to it, on a host
or on the server, runs programs as the user on every host, and the hosts trust each
other fully (`SECURITY.md`). Text of other hosts is still handled as text: names
and sources in commands are quoted or refused, control characters are not printed,
paths are checked before anything is written or removed.

A copy on the share with the same time counts as the same program only when its
content is the same too: all files of a release have the time of its commit.
`claude-exchange status` and `claude-exchange doctor` say when the share holds
another version without a program for this platform.

**Deploy** (`claude-exchange deploy [--from DIR]`): puts the release in DIR
(default: the folder of the running program) onto the exchange. It refuses a
folder that lacks a program, the skill or `VERSION`, and one on the exchange
itself. Under the share lock `deploy` it writes, each file through a temp name
and a rename: the programs, `INSTALL.md`, `README.md` and `LICENSE` when the
release has them, `skill/VERSION`, the skill, and `bin/VERSION` last. The other
hosts update the program when `bin/VERSION` changes, so by then everything of
that version is in place, and they take the skill only when `skill/VERSION`
equals `bin/VERSION`: a deploy that fails, or is half way, leaves the old
program with the old skill everywhere, and the next one removes the temp files.
This is how all hosts are updated: unpack a release once, `claude-exchange
deploy`, and every host updates itself. A package does it without `deploy`
(below).
With a server, `claude-exchange deploy` then sends the release there (a sync
without a mirror run); the other computers fetch it with their next sync and
update themselves in the same run. A server keeps the higher version, and the
next sync would bring that back. So a deploy asks the server first and refuses
an older release or a development build; older code goes out under a higher
number. So does a changed build of a version that the server has already: it is
not sent. When the server did not get the program, or the deploy was
interrupted, the command ends with an error after the folder part.

**Package** (`install/package.go`, `packaging/pypi`). The wheel on PyPI holds a
whole release in `claude_exchange/release` and a starter in Python. Whoever
installed it with `uv tool install`, pipx or pip upgrades it with that tool, and
the next sync does the rest: `install.OfferPackage`, called by every sync but
the last one at logout, deploys the release of the package when it is a later
one than `bin/VERSION`. It runs before the server part, so the same sync sends
the program to the server and then updates this host. A server with a still
later version wins, as always (§12). Hooks do not look at packages; the sync
that they start does. A sync without news reads three small files.

*Which package.* uv, pipx and pip run no code of ours, so nothing happens at the
install itself. Every sync looks for the package (`install/findpackage.go`): in the
environment `claude-exchange` below `UV_TOOL_DIR`, `$XDG_DATA_HOME/uv/tools` and the
default of uv (`~/.local/share/uv/tools`; `%APPDATA%\uv\data\tools` and
`%APPDATA%\uv\tools`), below `venvs` of `PIPX_HOME`, `$XDG_DATA_HOME/pipx` and the
defaults of pipx, now and formerly (`~/.local/share/pipx`, `~/.local/pipx`;
`%LOCALAPPDATA%\pipx\pipx`, `~\pipx`), where `pip install --user` puts it, and
behind the commands `claude-exchange` on `PATH` and in `~/.local/bin`. Such a command
is only looked at: its real place gives the folder of the Python packages. In a
virtual environment it counts only as a tool of uv or pipx; the environment of a
project is on `PATH` while somebody works there. With `CLAUDE_EXCHANGE_HOME` only the
default places below that folder count. Without a package all of this is a look at
some names, well below a millisecond. What a sync finds is noted in `package.json`,
because the variables of a terminal are not those of the timer.

The starter always runs the program of the package. `install.HandOver` there notes
the release folder in `package.json`, at any command on a host that is set up, and
then runs the installed program in its place, except for `init`, `install`,
`deploy` and `uninstall`, which need the release files. So a package in any other
place is known after one command. `init` and `install` note the package that they
run from, and `install` puts a later release on the exchange before the first sync:
a session that starts earlier would take the older one from there. The folder of the
Python version in the path (`python3.13`) stands for any version, because an
environment can move to another one. Of several packages the one with the highest
version counts, of the same version the one of uv, and doctor names them all. Doctor
also asks the first command `claude-exchange` on `PATH` for its `version`: an earlier
one is a copy that the user made, because the command of a package answers with the
installed one. One that is gone is no source, and needs
no clean-up. A package in a cache never counts (uvx, `pipx run`): above it is a
`CACHEDIR.TAG`. The environments of uv and pipx have that file as well, beside
their `pyvenv.cfg`, so it does not count there.

*An earlier installed program* (`install/takeover.go`). An install with uv takes the
place of every earlier install. Programs up to 1.4.5 do not look for packages, so
the command of the package does it. Before it hands over, it asks the installed
program for its `version`. When a package has a later release, or the installed
program does not answer:

1. The release goes to the exchange, as a sync does it. This host then follows the
   exchange, like at every update: a program that skipped it would go back at the
   next sync. So a still later version there is taken instead, and an earlier one
   that the user went back to stays.
2. The installed program and the skill are replaced from the exchange, on a host
   from before 1.4.0 under the former name.
3. `Migrate`, `RepairServer` and `RefreshUnits` run as they do in a sync, and a hook
   of ours that runs another path of the program gets the present one. One that is
   missing stays away. Config, host name and state are not touched. When the
   command is stopped here, the next sync does the rest.
4. One line on stderr says which version has replaced which one, further ones what
   else was changed. The command then runs in the installed program. With a server,
   a sync in the background sends the release; until then the line claims nothing
   about other hosts.

When the exchange is away or locked, or the package cannot be used, nothing is
replaced: the command runs in the earlier program, and the line says what waits. `hook`,
`mcp`, `version`, `help` and the last sync (`--wait`) do not look, and `--quiet` prints
nothing. `"self_update": false` leaves the installed program as it is; `sync` then says
that `install` replaces it.

*Which version.* Only a dotted version after the one on the exchange. After a
development build `1.4.5-dev.…` comes 1.4.5, not 1.4.4. The version is compared
again under the lock `deploy`, so two hosts with different packages end at the
later one. Every deploy keeps the highest version that the exchange ever had in
`.highest-version`. When `bin/VERSION` is lower, the user went back, and only a
release after the highest goes out by itself, on every host: one that was off
meanwhile knows it from the exchange. The file does not go to a server, which
always keeps the higher version (§12). `"self_update": false` switches
all of this off: on such a host nothing about the program changes by itself, and
a package that nobody runs there should not reach the others from it. `claude-exchange
deploy` works in both cases.

*Half an upgrade.* uv and pip delete and write the files one by one while a sync
may read them. So the release is copied to `package-release/` in the state dir
first, and each file must have the SHA-256 that the list of the package
(`claude_exchange-<version>.dist-info/RECORD`) names for it. That list must be
the one of the version in `VERSION`, and all programs and the skill must be in
the copy. Only the copy is deployed.

*Trust.* Every host runs what is on the exchange, so the package must be as safe
as the user's own programs. `core.OnlyMine` wants the release folder, its files,
the list and every folder above them to belong to this user or root, and no other
user to be able to write there. The group of the user counts as the user when it
has no other member. A folder above may be open when it is like `/tmp`, and what
is open below a closed folder is closed. On Windows the owner and the access list
must leave the right to change it to this user, the administrators and the
system. A package of another user is not even noted: root that runs the command
of a user does not take over that user's program. The checksums only show that
the package is complete. Where it came from is the matter of uv or pip, which
compare the download with the index. claude-exchange makes no request to the
internet.

*Failures* never fail the sync. The report of the sync has one line with the
reason, `status` and `doctor` show it as long as it lasts, and after two syncs in
a row the next session start says it, once for each version. When the note could not
be saved, `status` and `doctor` check the package themselves, and whether the state
dir can be written. The line about a release that went to the exchange comes after
the server part: with a later version on the server there is none, and without an
answer it says that the server gets the release later. A lock that is held
is no failure. `claude-exchange uninstall` deletes `package.json`, and without
an installed program the command of the package notes nothing.

**Release** (`build.sh [VERSION]`): builds the folder `dist/claude-exchange`
with the four programs, `skill/claude-exchange/`, `INSTALL.md`, `README.md`,
`LICENSE` and `VERSION`, written in that order so that an unfinished build
cannot be deployed. A missing document is only a warning: documentation never
fails a build. It packs the folder as `claude-exchange-<version>.tar.gz` and
`.zip`, copies both to names without the version, and writes `SHA256SUMS`.
Files get fixed modes and the time of the commit (or `SOURCE_DATE_EPOCH`), so
the same source, toolchain and packers give the same bytes. The default version
is `1.5.0-dev.<date and time>`. That is no dotted number, so such a build never
counts as newer than a release. `go` comes from PATH, or from the environment
variable `GO`. `build.sh deploy <share root>` puts a source snapshot into
`src/` and calls `claude-exchange deploy` for the rest. A tag `v<dotted
number>` makes the release workflow test and build the archives and create a
draft of the release, which is published by hand.

Version: `core.Version`, set at build time with
`-ldflags "-X github.com/Cir0cuit/claude-exchange/internal/core.Version=<v>"`, default `dev`.

## 11. Quality bar

- `go vet ./...` clean for linux/amd64, linux/arm64 and windows/amd64; CI runs
  the tests on all three. OS-specific code only in `_unix.go` / `_windows.go`
  files with build tags.
- Unit tests per package using temp dirs and the `CLAUDE_EXCHANGE_*` overrides;
  an end-to-end script that plays two hosts against one temp share, and hosts of
  earlier versions that get a package; the server exchange against SSH servers in
  containers (§12), in CI on Linux; `test/upgrade/run.sh`, which installs and
  upgrades packages from a folder with the real uv, in CI on Linux and Windows. It
  changes the home folder, so it runs nowhere else.
- No command may write outside: the share root, the local config/state/bin
  dirs (the state dir includes `<state dir>/review`), the Claude dir
  (install and self-update only: `skills/claude-exchange`; install and the move
  from the former names, and a package that replaces the program, only: `settings.json`, `settings.local.json` and their
  backups, `skills/exchange`) and `~/.config/systemd/user` (install, the move
  from the former names, and the descriptions of our units after an update).
- Every sorting rule has a table-driven test, and one made-up world with
  many kinds of differences checks the totals (`TestSortingTotals`). The words
  a session is given are tested too: the MCP instructions and the tool
  descriptions must name only tools and arguments that exist, and must
  say that an unanswered item is undecided. No test reads a documentation
  file.
- Errors are reported in plain words with what to do next; no stack traces.

## 12. Server exchange (`internal/remote`)

A host can sync its exchange with a folder on a server that is reached over
SSH. Several hosts can use one folder that each of them also syncs with the
server: the operating systems of one computer share a partition, and other
computers join through the server. The sessions only ever use the local side;
`claude-exchange sync` brings both sides together.

```json
"remote": {"target": "nas:/share/claude-exchange", "method": "auto", "skip_on_pull": []}
```

- `target`: `[user@]host:path`, checked by `core.ParseTarget`. Port, key and
  user belong into the ssh config. IPv6 addresses stand in brackets.
- `method`: `auto` (rsync when both sides have it and this host is not
  Windows, else scp), `rsync`, `scp`.
- `skip_on_pull`: first-level folders of a host mirror that are not fetched
  from other hosts.
- `CLAUDE_EXCHANGE_REMOTE` overrides `target`, `off` means none.
  `CLAUDE_EXCHANGE_SSH_CONFIG` is given to ssh as `-F` (for tests).
- Without `share_root` the local side is `<state dir>/exchange` (0700), which is
  made again when it is missing. A configured `share_root` that is missing is
  an error, because its disk may not be mounted. A folder that the scan finds in
  its place is used only when it was synced with this server before.

**API.** `Probe`, `Create`, `Fetch` (first sync of a host that joins),
`Sync(ctx, env, Options{Mirror: …})`, `ReadStatus`. `Sync` returns an error
only for problems of this host; what is wrong with the server is in
`Result.Err`, an `*Error` with a `Kind`, a sentence and `Fix()`. A server that
cannot be reached is therefore no error of `claude-exchange sync`: it exits 0
and says how many changes wait. The outcome is kept in `<state
dir>/remote-status.json`. Only a sync whose transfer ran to its end counts as a
success there. One that found a lock on the server, or whose mirror run ended
early, leaves its reason and the old time.

**Success** means that everything that was planned is there, and nothing planned
was left out. Anything else is an error, or the result says what waits: `Busy`
(another sync of this folder has the server part), `Held` (another computer has a
lock on the server, or changed a host there between two looks at it), `Late`
(files that changed during the sync; the status counts them too). `Fetch` has an
error for the first two. A file that one side cannot read or write is an error
and never `Late`: the script on the server tells a step that found another
version (`no`) from one that failed (`cannot`), and a message of rsync about a
file that is gone counts apart from its other ones. The other files go on. After
such a message the files in the staging folder are compared by checksum, because
a broken sync can have left older ones there; for the same reason rsync does not
go by size and time in that folder (`--ignore-times`). A server without a program
for checksums gets the files once more into an empty staging folder, and those
that are there then with the right size and time have arrived. scp does not say
which files arrived, so files that cannot be opened are left out before it
starts; when it fails all the same, the files are read to their end first, the bad
ones are left out, and only a second run without an error counts. `init` and
`install` end with a problem when something of this host waits. A sync that is stopped, or whose time is over, is an
error also when that happens between two commands. What cannot be read on the
server, and a list that lacks its end, is an error and never an empty plan. The
state is `unfinished` until one sync did everything; `claude-exchange install`
fetches again until then. Versions up to 1.4.3 do not write `"unfinished": false`,
and a state without the word tells by its content: it is unfinished without a
`token`, with a fetched host that has no id and no `host.json` here, or without a
mirror that was sent from this folder. An install that still has to choose its
name also fetches when the server has a host that is not in the folder. A deploy
counts as sent only when the server has the same files: of two builds of one
version none is sent, and a server without a program for checksums cannot tell.
`claude-exchange deploy` ends with an error when the server did not get the
program, after the folder part.

**A part that cannot be read** (a file, a shared folder or a host on the server)
does not stop a host that joins. `Fetch` returns the error with `Result.Partial`,
the setup goes on and ends with a problem that says what to do. A host that was
not fetched gets the file `hosts/<host>/.cx-taken` here, which is never sent, so
its name counts as taken; a later sync removes it. Only when the folder `hosts`
itself cannot be read the install ends there, because no name is safe then.

**Order of a sync.** Probe; own mirror back when it is lost or older here; mirror
run; plan; shared areas and program under the server lock; host mirrors, the own
one first; self-update check. When the own mirror cannot be brought back, the
rest goes on, and the state forgets the server's id and generation of it before
the mirror run, so that the push fetches the archive first. The probe is one ssh call. When its plan is empty,
it stays the only one.

**Time.** The probe may take 60 s, so a server that accepts the connection and
then says nothing never costs the mirror run. A script there may take 20
minutes, a transfer a second more for every 16 KB: a connection stays alive
when the disk behind it hangs. Three signs of life in a row that fail end the
sync, before another computer may take its lock. The timer, the hooks and
`claude-exchange sync` have no limit for all of it. The MCP tool gives it 10
minutes and leaves the rest to the next sync. `claude-exchange sync --wait`, the
last sync, has 60 s from systemd: 46 s for everything, 40 s of them at most for
the server part, a third of what is left for the probe; the rest is for giving
the locks back.

**When another sync of this folder has the server part**, the mirror run comes
first. Then the sync waits for the other one (2 minutes with `--quiet`, 30 s
without, the last sync until the time is over) and does its server part, because
what it just mirrored may have come too late for the other one.

**Transport.** `ssh … host env LC_ALL=C sh -s` with the script on stdin, values as
single-quoted assignments or here-document lines, output marked with a random
word (`script.go`, `server.go`). rsync sends host mirrors straight into the
tree, with `--files-from` from our own plan; it never deletes. scp moves a flat
numbered staging folder; a script renames the files into place. Shared files and
the program go through the staging folder with both methods. A batch has at most
500 files or 256 MB. Folders on the server are 0700, files 0600, programs and
executable tools 0700.

**Plan** (`plan.go`, pure functions).

- *Shared areas* (`memory/ tools/ handoffs/ inbox/ .conflicts/`,
  `exchange.json`): three-way comparison per file by size and time with
  `.remote/<hash of the target>.json`. The two sides are compared with each other
  with 2 s of slack, each side with its own last state exactly: that has the
  server's time in seconds and the time here in nanoseconds. When a file changed
  on a side but both are within the slack, the content decides. A deleted file
  goes to `.remote-trash/<date>/<time of the sync>/` for 30 days; a change wins
  over a deletion. Changed on both sides: the newer one wins, the other becomes
  `.conflicts/<path>.<host or server>.<its time>` on both sides; `server` stands
  for another computer, whose name is not known. The time is that of the losing
  version, so a repeated sync writes the same name. Removing the copy on any host
  settles it everywhere. Inbox logs are merged line by line.
- A folder that is lost or restored is not a deletion of its files. Each shared
  folder holds marks on each side: `.cx-area`, a list with a random word for every
  sync that worked on it under the lock and for every batch of changes in it. The
  state keeps the last word of each side. When one of them is not in the list any
  more, the folder was lost, made again or put back from an older backup: nothing
  in it counts as deleted, and different versions are conflicts. A folder that
  lacks the word, or a version of a file that the state learns without a
  transfer, makes the sync take the lock and write new marks. The list keeps the
  last 1000 words here and 200000 on the server. A folder that cannot be marked,
  because it belongs to another account, counts as lost and gets a lasting note;
  the others go on. `.conflicts/` has no marks. A folder that cannot be listed
  completely stops the shared areas.
- A link, or anything else that is neither a file nor a folder, is left alone with
  all that would be below it, and a lasting note names it. The same holds for a
  host folder. Nothing is written, renamed or deleted through a link in the
  exchange.
- `<server>/.remote/changes` gets a random word with every sync that takes the
  lock and with every script that changes the shared areas. The state file keeps
  the last one it saw. When the server does not know that word any more, it was
  restored from a backup or made new: the old state is not used, nothing counts
  as deleted, and different versions are conflicts. The list keeps the last
  200000 words at least.
- Before a script changes the server, the state notes its word and the files that
  are new there (`sent`). When the answer is lost and the word is in the list
  later, those files count as known.
- Folders without files are not transferred; an empty one that stands where a file
  belongs is removed.
- *Host mirrors*: `.mirror-id` with the higher generation wins. Files that only
  the receiver has are deleted with equal ids only, never in the archive zones,
  never `*.cx-*`, never below a first-level folder that the sender does not have.
  In the archive zones a larger copy is renamed to `<name>.cx-<its time>` before a
  smaller one replaces it. What is a file on one side and a folder on the other
  goes first on the receiving side, in the archive zones by the same renaming.
  `host.json` and `.mirror-id` come last.
- A mirror is sent although the server has another id than it, or another id or
  generation than this folder last knew of: the folder went back in time or is new, so archived files
  that only the server has are fetched first. Under another id nothing is deleted
  there. The own mirror goes over one with another id only when that is an earlier
  one of this install (`earlier_ids`, §2). When the name is taken over on the
  server, the own mirror gets a new id first (`mirror.Renew`), so an id that the
  former owner knows never comes back. Another host that uses the folder sends a
  mirror over one with another id only when this folder sent that one; otherwise
  it leaves the decision to the host itself. Two installs with one host name are
  refused, on every host that sees both.
- A mirror that both sides had and that is gone on the server now was removed by
  somebody: only its own host sends it again, the others leave their copy and say
  so. An earlier mirror of this host that is gone here is not fetched again either.
  When the server does not know the last word of its change list, it was restored
  or made again, and this does not hold.
- On a file system that does not keep letter case apart (Windows, and exFAT or FAT
  under Linux), names that differ only in case are left out and reported, on
  whichever side it is; the server says whether it finds `.CX-ROOT`. In the shared
  areas that includes the files of two folders with such names.
- *Program and skill*: the higher dotted version, in the order of a deploy.
  What the skill folders `claude-exchange` and `exchange` have no more is
  deleted on the other side.
  Every file is sent, also one of the same size and time: two builds of one
  commit have such files.

**Locks.** `remote` in the state dir; `ShareLock` `remote` in the exchange, and
`bank` or `deploy` while files here change; on the server `.cx-lock` for the
shared areas and `.cx-lock-<host>` while a mirror is sent. A server lock without
a sign of life for 10 minutes, by the server's clock, is taken over; one that a
broken sync of the same host left, at once.

**Before a file is replaced or deleted**, on either side, it must still be the
version the plan was made from; otherwise the next sync looks at it again.
Files are on the disk before the state or a `.mirror-id` says so.

A folder on a server is used either over SSH or over a network mount, not both: a
host that uses the mount does not know `.cx-lock`.

Never sent: `.cx-*`, `.*.tmp`, `.locks`, `.remote`, `.remote-trash`,
`memory/MEMORY.md`, `tools/INDEX.md` (written again on every host).

**Tests.** `plan_test.go`: tables. `model_test.go` and `mirrormodel_test.go`:
worlds of random edits, breaks, kills, losses, restores of a whole side or of
one shared folder, and two computers that take one host name from each other.
After that nothing may be lost or come back, and only the last owner writes the
name; `CLAUDE_EXCHANGE_MODEL_SECS` plays more of them. `sync_test.go`: whole
syncs with real scripts, the server being a second folder, broken at every
command. `success_test.go`: a sync that is stopped at every command and between
two of them. `server_unix_test.go` in `internal/install` and `sync_unix_test.go` in
`internal/app`: setup and sync with an ssh and scp that run on the same
computer. `test/remote/run.sh`: real SSH servers in rootless podman containers,
two at a time, for the tests of this package and for `test/remote/story.sh`.
That one plays whole computers with the built `claude-exchange`, once with
rsync and once with scp: init, install, both ways, conflicts, two syncs at one
moment, a server that is down, a lost local copy, an update, a folder with two
hosts, and mistakes in the setup.
