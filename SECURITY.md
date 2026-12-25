# Security

## Who is trusted

claude-exchange connects the installs of one person. All hosts of an exchange, and the account on the server, trust
each other fully. There are no signatures and no checks between them:

- Every host replaces its program and its skill by the ones on the exchange when `bin/VERSION` there differs from its
  own version, at the next session start or sync. So whoever can write to the exchange, on any host or on the server,
  can run programs as you on every host, within minutes.
- A sync puts the release of an upgraded package (uv, pipx, pip) on the exchange. So you also trust the source of that
  package, PyPI. claude-exchange itself downloads nothing. It takes the package only when it belongs to you or the
  administrator, nobody else can write to it, and every file has the checksum in the list of the package.
- The index of the shared notes goes into every session, and sessions read shared notes, tools, handoffs and
  transcripts of other hosts.
- Transcripts, settings and MCP server definitions are on the exchange as they are, with the API keys in them.

[Privacy](docs/PRIVACY.md) lists what is copied and what never is.

## What to do

- Use a folder, and an account on the server, that only you can read and write. `claude-exchange init` makes both
  readable for your user alone.
- On NTFS, exFAT and FAT partitions and on network shares the program opens its files for every account that can reach
  the folder, because the other operating systems have to manage them. Close the partition or the share itself to other
  people; [Setups](docs/SETUPS.md) shows how on Linux.
- `claude-exchange doctor` warns when other users can write to the exchange on a Linux file system or on the server. It
  cannot tell on NTFS, exFAT, FAT, network shares and Windows.
- To update a host only by hand, put `"self_update": false` into its `config.json` (Linux `~/.config/claude-exchange/`,
  Windows `%APPDATA%\claude-exchange\`). It then does not put upgraded
  packages on the exchange either. To update it, run `install` with the program in `bin/` of the exchange.
- An exchange that is found on another drive than the configured one is used only when it holds this host's own
  mirror.

## Limits

- `claude-exchange review` shows a page on `127.0.0.1` under an address with a random part. Other users of the same
  computer can read that address in the process list while the browser starts, and could answer in your place. The page
  itself applies nothing.
- SSH runs with your own configuration, without agent and X11 forwarding, and never asks for a password.

## Report a problem

Use "Report a vulnerability" on the Security tab of the repository on GitHub.
