#!/usr/bin/env bash
# Whole-program tests of the server exchange: the built claude-exchange, several computers
# with Claude folders of their own, one SSH server. test/remote/run.sh starts
# the server and calls this.
#
# Usage: test/remote/story.sh METHOD SSH_CONFIG RELEASES DIR
#   METHOD      rsync or scp, what the hosts are told to use
#   SSH_CONFIG  ssh config with the server as "nas"
#   RELEASES    folder with two unpacked releases: old (9.1.0) and new (9.2.0)
#   DIR         empty folder for the computers
# Every command runs with CLAUDE_EXCHANGE_* paths below DIR; claude, systemctl and sudo are
# stubs. The cases are independent and run side by side.
# Conditions are passed to check() in single quotes and evaluated there.
# shellcheck disable=SC2016
set -u
export LC_ALL=C

METHOD=$1 SSH_CONFIG=$2 RELEASES=$3 DIR=$4
REPO=$(cd "$(dirname "$0")/../.." && pwd)
case $(uname -m) in
x86_64) NATIVE=claude-exchange-linux-amd64 ;;
aarch64) NATIVE=claude-exchange-linux-arm64 ;;
*) echo "FAIL claude-exchange is not built for $(uname -m)"; exit 1 ;;
esac

STUBS=$DIR/stubs
mkdir -p "$STUBS" "$DIR/tmp"
export TMPDIR=$DIR/tmp
for p in claude systemctl loginctl; do printf '#!/bin/sh\nexit 0\n' >"$STUBS/$p"; done
printf '#!/bin/sh\nexit 1\n' >"$STUBS/sudo"
chmod +x "$STUBS"/*
export PATH="$STUBS:$PATH"
for p in claude systemctl sudo; do
	[ "$(command -v "$p")" = "$STUBS/$p" ] || { echo "FAIL stub for $p is not first on PATH"; exit 1; }
done

# The same server with nobody listening.
DOWN=$DIR/down.config
sed 's/^\([[:space:]]*Port\) .*/\1 1/' "$SSH_CONFIG" >"$DOWN"

check() {
	local name=$1 out=$2; shift 2
	if "$@"; then echo "PASS $CASE: $name"; else
		echo "FAIL $CASE: $name"
		printf '%s\n' "$out" | head -n 60 | sed 's/^/     | /'
	fi
}
has() { grep -qF -- "$2" <<<"$1"; }
lacks() { ! grep -qF -- "$2" <<<"$1"; }
nas() { ssh -F "$SSH_CONFIG" -o BatchMode=yes nas "$@"; }

# computer NAME: the folders of one install; its user is NAME too, so claude-exchange sees
# different computers.
computer() {
	local c=$DIR/$CASE/$1
	mkdir -p "$c/home" "$c/claude/projects/-home-$1-work/memory" "$c/scratch" "$c/work"
	printf '# Instructions\n\n## Rule of %s\nOnly on %s.\n' "$1" "$1" >"$c/claude/CLAUDE.md"
	echo '{"model": "opus"}' >"$c/claude/settings.json"
	echo '{}' >"$c/claude.json"
	printf '{"type":"user","timestamp":"2026-12-18T10:00:00Z","cwd":"/home/%s/work","sessionId":"%s","message":{"role":"user","content":"MARKER-%s-session"}}\n' \
		"$1" "$2" "$1" >"$c/claude/projects/-home-$1-work/$2.jsonl"
}

# as NAME CMD...: runs a command as that computer.
as() {
	local n=$1 c=$DIR/$CASE/$1; shift
	env -u CLAUDE_CONFIG_DIR -u XDG_CONFIG_HOME -u XDG_STATE_HOME -u XDG_DATA_HOME -u CLAUDE_EXCHANGE_NOW -u CLAUDE_EXCHANGE_HOST -u CLAUDE_EXCHANGE_SHARE -u CLAUDE_EXCHANGE_REMOTE \
		HOME="$c/home" USER="$n" CLAUDE_EXCHANGE_HOME="$c/home" CLAUDE_EXCHANGE_CONFIG_DIR="$c/config" CLAUDE_EXCHANGE_STATE_DIR="$c/state" \
		CLAUDE_EXCHANGE_CLAUDE_DIR="$c/claude" CLAUDE_EXCHANGE_CLAUDE_JSON="$c/claude.json" CLAUDE_EXCHANGE_SCRATCH="$c/scratch" \
		CLAUDE_EXCHANGE_SSH_CONFIG="${CONFIG:-$SSH_CONFIG}" "$@" 2>&1
}
# prog NAME ARGS...: the installed program of that computer.
prog() { local n=$1; shift; as "$n" "$DIR/$CASE/$n/home/.local/share/claude-exchange/claude-exchange" "$@"; }
name_of() { sed -n 's/^  "host": "\(.*\)",$/\1/p' "$DIR/$CASE/$1/config/config.json"; }
copy_of() { echo "$DIR/$CASE/$1/state/exchange"; }
# shared FOLDER: what must be equal on every side.
shared() {
	(cd "$1" && find memory tools handoffs inbox .conflicts -type f ! -name .cx-area -exec cksum {} + 2>/dev/null | sort -k3)
}
wait_syncs() {
	local _
	for _ in $(seq 100); do
		pgrep -f -- "$DIR/$CASE/.* sync --quiet" >/dev/null || return 0
		sleep 0.1
	done
}

# Two computers, each with a local copy.
two_computers() {
	CASE=computers
	local out rc a b A B T="nas:story/$CASE" tool=$DIR/$CASE/hello.sh
	nas mkdir -p story
	computer alex 1f0e2d3c-4b5a-4968-8776-655443322110
	computer sam 2f0e2d3c-4b5a-4968-8776-655443322110

	out=$(as alex "$RELEASES/old/$NATIVE" init --remote "$T" --method "$METHOD" --no-scheduler); rc=$?
	check "init on the server" "$out" eval 'test $rc -eq 0 && has "$out" "created an exchange in $T"'
	a=$(name_of alex) A=$(copy_of alex)
	check "the server has marker, program, skill and mirror" "$out" \
		nas "cd story/$CASE && test -f .cx-root -a -x bin/$NATIVE -a -f skill/claude-exchange/SKILL.md -a -f hosts/$a/.mirror-id && grep -q 9.1.0 bin/VERSION"
	check "nobody else can read the exchange on the server" "$(nas ls -la "story/$CASE")" \
		nas "case \$(stat -c %a story/$CASE) in *700) ;; *) false ;; esac"
	out=$(as alex "$RELEASES/old/$NATIVE" init --remote "nas:story/$CASE/hosts" --dry-run); rc=$?
	check "a dry run changes nothing" "$out" eval 'test $rc -eq 0 && ! nas test -e "story/$CASE/hosts/.cx-root"'

	out=$(as sam "$RELEASES/old/$NATIVE" install --remote "$T" --method "$METHOD" --no-scheduler); rc=$?
	b=$(name_of sam) B=$(copy_of sam)
	check "install on a second computer takes a free name" "$out" \
		eval 'test $rc -eq 0 && test -n "$b" && test "$a" != "$b" && has "$out" "the name $a is taken on the exchange by"'
	check "share_root stays empty for a local copy" "$(cat "$DIR/$CASE/sam/config/config.json")" \
		grep -q '"share_root": ""' "$DIR/$CASE/sam/config/config.json"
	out=$(prog sam search MARKER-alex-session); rc=$?
	check "the second computer finds a session of the first" "$out" eval 'test $rc -eq 0 && has "$out" "$a"'
	out=$(prog alex sync); rc=$?
	check "the first computer fetches the second" "$out" eval 'test $rc -eq 0 && has "$(prog alex status)" "$b"'
	out=$(prog alex sync)
	check "a sync without changes does nothing" "$out" has "$out" "server nas: nothing to do"
	out=$(prog alex diff)
	check "the review lists the rule of the other computer" "$out" has "$out" "claude_md:rule-of-sam"

	# Both ways: memory, tool, handoff, inbox.
	prog alex remember --name from-alex --description "A note from alex" --type reference --body "one" >/dev/null
	printf '#!/bin/sh\necho hello\n' >"$tool" && chmod +x "$tool"
	prog alex tool-save --name hello-tool --description "Says hello" --language sh --entry hello.sh --os linux --files "$tool" >/dev/null
	prog alex handoff create --title "Look at the printer" --to "$b" --body "Goal: print." >/dev/null
	echo "for sam" >"$DIR/$CASE/a file.txt"
	prog alex inbox put --to "$b" --paths "$DIR/$CASE/a file.txt" --note "please read" >/dev/null
	prog sam remember --name from-sam --description "A note from sam" --type reference --body "two" >/dev/null
	echo "for alex" >"$DIR/$CASE/b.txt"
	prog sam inbox put --to "$a" --paths "$DIR/$CASE/b.txt" --note "back" >/dev/null
	out=$(prog alex sync; prog sam sync; prog alex sync)
	check "memory, tool, handoff and inbox reach the second computer" "$out" \
		eval 'has "$(prog sam tools)" hello-tool && test -x "$B/tools/hello-tool/hello.sh" && has "$(prog sam handoff list)" "Look at the printer" &&
		has "$(prog sam inbox list)" "please read" && test -f "$B/memory/from-alex.md" && grep -q from-alex "$B/memory/MEMORY.md"'
	check "and back" "$out" eval 'test -f "$A/memory/from-sam.md" && has "$(prog alex inbox list)" b.txt'
	prog sam inbox remove "a file.txt" >/dev/null
	prog sam handoff close "$(basename "$(find "$B/handoffs" -name '*printer*.md' | head -n 1)" .md)" --note "Done." >/dev/null
	out=$(prog sam sync; prog alex sync)
	check "a removed entry and a closed handoff go back" "$out" \
		eval 'test ! -e "$A/inbox/$b/a file.txt" && grep -rq "status: done" "$A/handoffs"'

	# The same memory changed on both between two syncs.
	prog alex remember --name from-sam --description "A note from sam" --body "changed by alex" >/dev/null
	sleep 1
	prog sam remember --name from-sam --description "A note from sam" --body "changed later by sam" >/dev/null
	out=$(prog alex sync; prog sam sync; prog alex sync)
	check "changed on both: the later one wins, the other is kept" "$out" \
		eval 'grep -q "changed later by sam" "$A/memory/from-sam.md" && grep -rq "changed by alex" "$A/.conflicts" && grep -rq "changed by alex" "$B/.conflicts" &&
		has "$out" "changed on both sides: memory/from-sam.md"'
	out=$(prog alex status)
	check "the status names the conflict" "$out" has "$out" "changed on two hosts: memory/from-sam.md"
	rm -r "$A/.conflicts/memory"
	out=$(prog alex sync; prog sam sync; prog sam status)
	check "a settled conflict is settled everywhere" "$out" lacks "$out" "changed on two hosts"

	# Both at the same moment.
	local i
	for i in 1 2 3; do
		prog alex remember --name "same-$i-alex" --description x --type reference --body "$i" >/dev/null
		prog sam remember --name "same-$i-sam" --description x --type reference --body "$i" >/dev/null
	done
	prog alex sync >"$DIR/$CASE/a.log" & prog sam sync >"$DIR/$CASE/b.log" & wait
	out=$(cat "$DIR/$CASE/a.log" "$DIR/$CASE/b.log"; prog alex sync; prog sam sync)
	check "both at the same moment end up equal" "$out$(diff <(shared "$A") <(shared "$B"))" \
		eval 'test "$(shared "$A")" = "$(shared "$B")" && test "$(ls "$A/memory" | grep -c same-)" -eq 6 && test ! -d "$A/.conflicts/memory"'

	# The server is down.
	prog alex remember --name offline --description x --type reference --body "written offline" >/dev/null
	out=$(CONFIG=$DOWN prog alex sync); rc=$?
	check "without the server the sync works on, with a word about it" "$out" \
		eval 'test $rc -eq 0 && has "$out" "Synced $a" && has "$out" "server nas not reachable" && has "$out" "wait"'
	out=$(CONFIG=$DOWN prog alex sync --quiet); rc=$?
	check "a quiet sync without the server says nothing" "$out" eval 'test $rc -eq 0 && test -z "$out"'
	out=$(CONFIG=$DOWN prog alex status; echo '{"source":"startup"}' | CONFIG=$DOWN prog alex hook session-start)
	wait_syncs
	check "status and session start say that the server does not answer" "$out" \
		eval 'test "$(grep -c "Problem at the last try: server nas not reachable" <<<"$out")" -eq 2'
	out=$(CONFIG=$DOWN prog alex search MARKER-sam-session)
	check "the other computer is readable offline" "$out" has "$out" "$b"
	out=$(prog alex sync --wait --quiet; prog sam sync; prog alex status)
	check "when it is back the sync catches up" "$out" eval 'test -f "$B/memory/offline.md" && lacks "$out" "Problem"'
	out=$(prog alex sync --local)
	check "sync --local leaves the server out" "$out" lacks "$out" "server nas"

	# The MCP server.
	prog sam remember --name for-mcp --description x --type reference --body y >/dev/null
	prog sam sync >/dev/null
	out=$(printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}' \
		'{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"sync","arguments":{}}}' | prog alex mcp)
	check "sync fetches from the server" "$out" \
		eval 'has "$out" "Server nas:story/$CASE" && has "$out" "fetched 1 file" && test -f "$A/memory/for-mcp.md"'

	# The local copy is lost, and with it the only copy of an old session here.
	rm "$DIR/$CASE/alex/claude/projects/-home-alex-work/"*.jsonl
	prog alex sync >/dev/null
	rm -rf "$A"
	out=$(prog alex status)
	check "a lost local copy is named" "$out" has "$out" "claude-exchange sync fetches it from the server"
	out=$(prog alex sync; prog sam sync)
	check "a lost local copy comes back with its archive" "$out" \
		eval 'test -n "$(find "$A/hosts/$a/claude/projects" -name "*.jsonl")" && test -n "$(find "$B/hosts/$a/claude/projects" -name "*.jsonl")" &&
		test "$(shared "$A")" = "$(shared "$B")" && test ! -d "$A/.conflicts/memory"'
	# The indexes are written on every host and never sent.
	out=$(diff <(shared "$A" | grep -v -e memory/MEMORY.md -e tools/INDEX.md) \
		<(nas "cd story/$CASE && find memory tools handoffs inbox .conflicts -type f ! -name .cx-area -exec cksum {} +" 2>/dev/null | sort -k3))
	check "the server holds the same" "$out" test -z "$out"

	# An update. A folder that hosts from before 1.4.0 use as well has their
	# program and skill too.
	echo earlier >"$A/bin/cx-linux-amd64"
	mkdir -p "$B/skill/exchange"
	printf -- '---\nname: exchange\n---\n`~/.local/share/claude-exchange/cx`\n' >"$B/skill/exchange/SKILL.md"
	nas mkdir -p "story/$CASE/skill/exchange" '&&' touch "story/$CASE/skill/exchange/SKILL.md"
	out=$(as alex "$RELEASES/new/$NATIVE" deploy); rc=$?
	check "a deploy goes to the server" "$out" eval 'test $rc -eq 0 && has "$out" "sent claude-exchange 9.2.0" && nas grep -q 9.2.0 "story/$CASE/bin/VERSION"'
	check "the second computer still has the old program" "$(prog sam version)" has "$(prog sam version)" 9.1.0
	out=$(prog sam sync)
	check "its next sync updates it" "$out" eval 'has "$(prog sam version)" 9.2.0 && has "$out" "Updated the local claude-exchange binary"'
	check "programs under the former names go along, the former skill goes" "$out" \
		eval 'cmp -s "$B/bin/cx-linux-amd64" "$B/bin/claude-exchange-linux-amd64" && cmp -s "$B/bin/cxw-windows-amd64.exe" "$B/bin/claude-exchangew-windows-amd64.exe" &&
		nas "cd story/$CASE && cmp bin/cx-linux-amd64 bin/claude-exchange-linux-amd64 && test ! -e skill/exchange/SKILL.md" && test ! -e "$B/skill/exchange/SKILL.md"'
	cp -R "$RELEASES/new" "$DIR/$CASE/changed" && echo changed >>"$DIR/$CASE/changed/claude-exchange-linux-arm64" &&
		echo changed >>"$DIR/$CASE/changed/claude-exchange-windows-amd64.exe"
	out=$(as alex "$RELEASES/new/$NATIVE" deploy); rc=$?
	check "the same deploy again" "$out" eval 'test $rc -eq 0 && has "$out" "Every host updates itself"'
	out=$(as alex "$DIR/$CASE/changed/$NATIVE" deploy); rc=$?
	check "a changed build under the same version is an error" "$out" eval 'test $rc -ne 0 && has "$out" "give the build a higher version number"'
	out=$(as alex "$RELEASES/new/$NATIVE" deploy); rc=$?
	check "the build of the server is fine again" "$out" test $rc -eq 0
	out=$(CONFIG=$DOWN as alex "$RELEASES/new/$NATIVE" deploy); rc=$?
	check "a deploy without the server is an error" "$out" eval 'test $rc -ne 0 && has "$out" "did not get claude-exchange 9.2.0" && has "$out" "version:"'
	out=$(as sam "$RELEASES/old/$NATIVE" deploy); rc=$?
	check "an older release does not replace it" "$out" eval 'test $rc -ne 0 && has "$out" "has claude-exchange 9.2.0" && grep -q 9.2.0 "$B/bin/VERSION" && nas grep -q 9.2.0 "story/$CASE/bin/VERSION"'
	out=$(prog sam doctor)
	check "doctor finds the server" "$out" eval 'has "$out" "ok       server nas:story/$CASE ($METHOD, claude-exchange 9.2.0, 2 hosts)"'
	out=$(CONFIG=$DOWN prog sam doctor)
	check "doctor without the server" "$out" has "$out" "warning  server nas not reachable"

	# A folder that is lost on the server is not taken for a deletion, although
	# the first computer that syncs makes it again.
	nas rm -r "story/$CASE/memory"
	out=$(prog alex sync; prog sam sync; prog alex sync)
	check "a folder lost on the server comes back" "$out" \
		eval 'test -f "$A/memory/from-sam.md" && test -f "$B/memory/from-sam.md" && nas test -f "story/$CASE/memory/from-sam.md"'

	check "no lock or staging folder stays on the server" "$(nas ls -A "story/$CASE")" \
		eval 'test -z "$(nas "cd story/$CASE && find . -name \".cx-lock*\" -o -name \".cx-stage*\"")"'

	# One computer leaves the server and keeps what it has.
	out=$(CONFIG=$DOWN as sam "$RELEASES/new/$NATIVE" install --remote none --no-scheduler); rc=$?
	check "a computer stops using the server" "$out" \
		eval 'test $rc -eq 0 && ! grep -q nas: "$DIR/$CASE/sam/config/config.json" && test -f "$B/memory/from-alex.md" && nas test -d "story/$CASE/hosts/$b"'
	out=$(prog sam sync; prog sam search MARKER-alex-session; prog sam status)
	check "and works on without it" "$out" eval 'has "$out" "Synced $b" && has "$out" "MARKER-alex-session" && lacks "$out" "nas"'
}

# One folder that two hosts of a computer use, and a third host elsewhere.
partition() {
	CASE=partition
	local out rc T="nas:story/$CASE" P=$DIR/partition/shared/claude-exchange C
	nas mkdir -p story
	computer alex 3f0e2d3c-4b5a-4968-8776-655443322110
	computer sam 4f0e2d3c-4b5a-4968-8776-655443322110
	computer kim 5f0e2d3c-4b5a-4968-8776-655443322110
	mkdir -p "$DIR/partition/shared"

	# First only the folder, then the server too.
	out=$(as alex "$RELEASES/old/$NATIVE" init --share "$P" --no-scheduler --host one); rc=$?
	check "init in a folder" "$out" eval 'test $rc -eq 0 && lacks "$out" "server:"'
	prog alex remember --name before --description x --type reference --body "older than the server" >/dev/null
	out=$(as alex "$P/bin/$NATIVE" init --remote "$T" --method "$METHOD" --no-scheduler); rc=$?
	check "init on the server from an exchange that is there" "$out" \
		eval 'test $rc -eq 0 && nas test -f "story/$CASE/memory/before.md" -a -f "story/$CASE/bin/$NATIVE"'
	out=$(as sam "$P/bin/$NATIVE" install --no-scheduler --host two); rc=$?
	check "install from the folder names the server" "$out" eval 'test $rc -eq 0 && has "$out" "claude-exchange install --remote $T"'
	out=$(as sam "$P/bin/$NATIVE" install --no-scheduler --remote "$T" --method "$METHOD"); rc=$?
	check "the second host of the folder syncs with the server too" "$out" test $rc -eq 0
	out=$(as kim "$RELEASES/old/$NATIVE" install --remote "$T" --method "$METHOD" --no-scheduler --host three); rc=$?
	C=$(copy_of kim)
	check "the third host gets both mirrors" "$out" \
		eval 'test $rc -eq 0 && test "$(name_of alex) $(name_of sam) $(name_of kim)" = "one two three" && test -f "$C/hosts/one/.mirror-id" -a -f "$C/hosts/two/.mirror-id" -a -f "$C/memory/before.md"'

	prog kim remember --name from-kim --description x --type reference --body "x" >/dev/null
	prog sam remember --name from-sam --description x --type reference --body "x" >/dev/null
	prog kim sync >/dev/null
	prog alex sync >"$DIR/$CASE/a.log" & prog sam sync >"$DIR/$CASE/b.log" & wait
	out=$(cat "$DIR/$CASE/a.log" "$DIR/$CASE/b.log")
	check "both hosts of the folder at the same moment" "$out" \
		eval 'test -f "$P/memory/from-kim.md" && test -f "$P/hosts/three/.mirror-id" && nas test -f "story/$CASE/memory/from-sam.md"'
	out=$(prog kim sync)
	check "the third host has it all, without conflicts" "$out" \
		eval 'test "$(shared "$P")" = "$(shared "$C")" && test ! -d "$P/.conflicts" && test ! -d "$C/.conflicts"'
	rm "$C/memory/from-sam.md"
	out=$(prog kim sync; prog sam sync)
	check "a deletion reaches the folder" "$out" eval 'test ! -e "$P/memory/from-sam.md" && test -n "$(find "$P/.remote-trash" -name from-sam.md)"'

	out=$(as kim "$RELEASES/new/$NATIVE" deploy; prog alex sync; prog sam sync)
	check "an update reaches both hosts of the folder" "$out" eval 'has "$(prog alex version)" 9.2.0 && has "$(prog sam version)" 9.2.0'

	# Another exchange must not be merged by accident.
	out=$(as alex "$RELEASES/new/$NATIVE" init --share "$DIR/$CASE/shared/other" --no-scheduler); rc=$?
	check "another folder is not merged with the server by itself" "$out" eval 'test $rc -ne 0 && has "$out" "add --remote" && test ! -e "$DIR/$CASE/shared/other"'
}

# A computer joins while a host and a file on the server cannot be read.
unreadable() {
	CASE=unreadable
	local out rc a T="nas:story/$CASE"
	nas mkdir -p story
	computer alex 7f0e2d3c-4b5a-4968-8776-655443322110
	computer sam 8f0e2d3c-4b5a-4968-8776-655443322110
	out=$(as alex "$RELEASES/old/$NATIVE" init --remote "$T" --method "$METHOD" --no-scheduler)
	a=$(name_of alex)
	prog alex remember --name readable --description x --type reference --body "x" >/dev/null
	prog alex remember --name shut --description x --type reference --body "x" >/dev/null
	prog alex sync >/dev/null
	nas "cd story/$CASE && chmod 0 hosts/$a memory/shut.md"
	out=$(as sam "$RELEASES/old/$NATIVE" install --remote "$T" --method "$METHOD" --no-scheduler); rc=$?
	check "the install goes on, ends with a problem and says what to do" "$out" \
		eval 'test $rc -ne 0 && has "$out" "finished with problems in: server" && has "$out" "hosts/$a on server nas" && has "$out" "make it readable for the login on the server"'
	check "the host is set up under a free name, with the rest" "$out" \
		eval 'test -n "$(name_of sam)" && test "$(name_of sam)" != "$a" && test -f "$(copy_of sam)/memory/readable.md" && nas test -f "story/$CASE/hosts/$(name_of sam)/.mirror-id"'
	nas "cd story/$CASE && chmod 700 hosts/$a && chmod 600 memory/shut.md"
	out=$(prog sam sync); rc=$?
	check "readable again, the next sync brings it" "$out" \
		eval 'test $rc -eq 0 && test -f "$(copy_of sam)/hosts/$a/.mirror-id" && test -f "$(copy_of sam)/memory/shut.md" && test ! -e "$(copy_of sam)/hosts/$a/.cx-taken"'
}

# A package that uv installs on one computer reaches the server and the other
# computer with the first command of it.
package() {
	CASE=package
	local out rc T="nas:story/$CASE" site=$DIR/$CASE/alex/home/.local/share/uv/tools/claude-exchange/lib/python3.13/site-packages
	command -v python3 >/dev/null || return 0
	nas mkdir -p story
	computer alex 9f0e2d3c-4b5a-4968-8776-655443322110
	computer sam af0e2d3c-4b5a-4968-8776-655443322110
	as alex "$RELEASES/old/$NATIVE" init --remote "$T" --method "$METHOD" --no-scheduler >/dev/null
	as sam "$RELEASES/old/$NATIVE" install --remote "$T" --method "$METHOD" --no-scheduler >/dev/null
	cp -R "$RELEASES/new" "$DIR/$CASE/release" && cp "$REPO/LICENSE" "$DIR/$CASE/release/"
	python3 "$REPO/packaging/pypi/build_wheels.py" "$DIR/$CASE/release" "$DIR/$CASE/wheels" >/dev/null
	mkdir -p "$site" && touch "$site/../../../pyvenv.cfg" && python3 -m zipfile -e "$DIR/$CASE/wheels/claude_exchange-9.2.0-py3-none-win_amd64.whl" "$site"
	out=$(as alex env PYTHONPATH="$site" PYTHONDONTWRITEBYTECODE=1 python3 -m claude_exchange status); rc=$?
	check "the first command of a package replaces the program" "$out" \
		eval 'test $rc -eq 0 && has "$out" "claude-exchange 9.2.0 has replaced 9.1.0 on this host" && lacks "$out" "every host updates itself" && has "$(prog alex version)" 9.2.0'
	wait_syncs
	check "the sync that it starts brings the version to the server" "$(prog alex status)" nas grep -q 9.2.0 "story/$CASE/bin/VERSION"
	out=$(prog sam sync)
	check "and the other computer takes it from there" "$out" has "$(prog sam version)" 9.2.0
}

# What a user can get wrong during the setup.
mistakes() {
	CASE=mistakes
	local out rc
	nas mkdir -p story/used '&&' touch story/used/a-file
	computer alex 6f0e2d3c-4b5a-4968-8776-655443322110
	out=$(as alex "$RELEASES/old/$NATIVE" install --remote nas:story/none --no-scheduler); rc=$?
	check "install without an exchange there" "$out" eval 'test $rc -ne 0 && has "$out" "claude-exchange init --remote" && test ! -e "$DIR/$CASE/alex/config/config.json"'
	out=$(as alex "$RELEASES/old/$NATIVE" init --remote nas:story/used --no-scheduler); rc=$?
	check "init in a folder that is in use" "$out" eval 'test $rc -ne 0 && has "$out" "not empty"'
	out=$(as alex "$RELEASES/old/$NATIVE" init --remote nas:no/such/folder --no-scheduler); rc=$?
	check "init below a missing folder" "$out" eval 'test $rc -ne 0 && has "$out" "does not exist on the server"'
	out=$(as alex "$RELEASES/old/$NATIVE" init --remote nas-wrongkey:story/x --no-scheduler); rc=$?
	check "a refused key" "$out" eval 'test $rc -ne 0 && has "$out" "ssh -o BatchMode=yes nas-wrongkey true"'
	out=$(as alex "$RELEASES/old/$NATIVE" install --remote nas-unknown:story/x --no-scheduler); rc=$?
	check "an unknown host key" "$out" eval 'test $rc -ne 0 && has "$out" "connect once by hand"'
	out=$(as alex "$RELEASES/old/$NATIVE" install --remote '/mnt/x' --no-scheduler); rc=$?
	check "an address without a host" "$out" eval 'test $rc -ne 0 && has "$out" "needs a host and a folder"'
	check "none of it wrote a config or registered hooks" "$(cat "$DIR/$CASE/alex/claude/settings.json")" \
		eval 'test ! -e "$DIR/$CASE/alex/config/config.json" && ! grep -q hook "$DIR/$CASE/alex/claude/settings.json"'
}

mkdir -p "$DIR/log"
for c in two_computers partition unreadable package mistakes; do
	($c) >"$DIR/log/$c" 2>&1 &
done
wait
cat "$DIR/log/"*
if grep -q '^FAIL' "$DIR/log/"* || [ "$(grep -c '^PASS' "$DIR/log/two_computers")" -eq 0 ]; then exit 1; fi
