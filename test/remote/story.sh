#!/usr/bin/env bash
# Whole-program tests of the server exchange: the built cx, several computers
# with Claude folders of their own, one SSH server. test/remote/run.sh starts
# the server and calls this.
#
# Usage: test/remote/story.sh METHOD SSH_CONFIG RELEASES DIR
#   METHOD      rsync or scp, what the hosts are told to use
#   SSH_CONFIG  ssh config with the server as "nas"
#   RELEASES    folder with two unpacked releases: old (9.1.0) and new (9.2.0)
#   DIR         empty folder for the computers
# Every command runs with CX_* paths below DIR; claude, systemctl and sudo are
# stubs. The cases are independent and run side by side.
# Conditions are passed to check() in single quotes and evaluated there.
# shellcheck disable=SC2016
set -u
export LC_ALL=C

METHOD=$1 SSH_CONFIG=$2 RELEASES=$3 DIR=$4
case $(uname -m) in
x86_64) NATIVE=cx-linux-amd64 ;;
aarch64) NATIVE=cx-linux-arm64 ;;
*) echo "FAIL cx is not built for $(uname -m)"; exit 1 ;;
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

# computer NAME: the folders of one install; its user is NAME too, so cx sees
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
	env -u CLAUDE_CONFIG_DIR -u XDG_CONFIG_HOME -u XDG_STATE_HOME -u XDG_DATA_HOME -u CX_NOW -u CX_HOST -u CX_SHARE -u CX_REMOTE \
		HOME="$c/home" USER="$n" CX_HOME="$c/home" CX_CONFIG_DIR="$c/config" CX_STATE_DIR="$c/state" \
		CX_CLAUDE_DIR="$c/claude" CX_CLAUDE_JSON="$c/claude.json" CX_SCRATCH="$c/scratch" \
		CX_SSH_CONFIG="${CONFIG:-$SSH_CONFIG}" "$@" 2>&1
}
# cx NAME ARGS...: the installed program of that computer.
cx() { local n=$1; shift; as "$n" "$DIR/$CASE/$n/home/.local/share/claude-exchange/cx" "$@"; }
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
		nas "cd story/$CASE && test -f .cx-root -a -x bin/$NATIVE -a -f skill/exchange/SKILL.md -a -f hosts/$a/.mirror-id && grep -q 9.1.0 bin/VERSION"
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
	out=$(cx sam search MARKER-alex-session); rc=$?
	check "the second computer finds a session of the first" "$out" eval 'test $rc -eq 0 && has "$out" "$a"'
	out=$(cx alex sync); rc=$?
	check "the first computer fetches the second" "$out" eval 'test $rc -eq 0 && has "$(cx alex status)" "$b"'
	out=$(cx alex sync)
	check "a sync without changes does nothing" "$out" has "$out" "server nas: nothing to do"
	out=$(cx alex diff)
	check "the review lists the rule of the other computer" "$out" has "$out" "claude_md:rule-of-sam"

	# Both ways: memory, tool, handoff, inbox.
	cx alex remember --name from-alex --description "A note from alex" --type reference --body "one" >/dev/null
	printf '#!/bin/sh\necho hello\n' >"$tool" && chmod +x "$tool"
	cx alex tool-save --name hello-tool --description "Says hello" --language sh --entry hello.sh --os linux --files "$tool" >/dev/null
	cx alex handoff create --title "Look at the printer" --to "$b" --body "Goal: print." >/dev/null
	echo "for sam" >"$DIR/$CASE/a file.txt"
	cx alex inbox put --to "$b" --paths "$DIR/$CASE/a file.txt" --note "please read" >/dev/null
	cx sam remember --name from-sam --description "A note from sam" --type reference --body "two" >/dev/null
	echo "for alex" >"$DIR/$CASE/b.txt"
	cx sam inbox put --to "$a" --paths "$DIR/$CASE/b.txt" --note "back" >/dev/null
	out=$(cx alex sync; cx sam sync; cx alex sync)
	check "memory, tool, handoff and inbox reach the second computer" "$out" \
		eval 'has "$(cx sam tools)" hello-tool && test -x "$B/tools/hello-tool/hello.sh" && has "$(cx sam handoff list)" "Look at the printer" &&
		has "$(cx sam inbox list)" "please read" && test -f "$B/memory/from-alex.md" && grep -q from-alex "$B/memory/MEMORY.md"'
	check "and back" "$out" eval 'test -f "$A/memory/from-sam.md" && has "$(cx alex inbox list)" b.txt'
	cx sam inbox remove "a file.txt" >/dev/null
	cx sam handoff close "$(basename "$(find "$B/handoffs" -name '*printer*.md' | head -n 1)" .md)" --note "Done." >/dev/null
	out=$(cx sam sync; cx alex sync)
	check "a removed entry and a closed handoff go back" "$out" \
		eval 'test ! -e "$A/inbox/$b/a file.txt" && grep -rq "status: done" "$A/handoffs"'

	# The same memory changed on both between two syncs.
	cx alex remember --name from-sam --description "A note from sam" --body "changed by alex" >/dev/null
	sleep 1
	cx sam remember --name from-sam --description "A note from sam" --body "changed later by sam" >/dev/null
	out=$(cx alex sync; cx sam sync; cx alex sync)
	check "changed on both: the later one wins, the other is kept" "$out" \
		eval 'grep -q "changed later by sam" "$A/memory/from-sam.md" && grep -rq "changed by alex" "$A/.conflicts" && grep -rq "changed by alex" "$B/.conflicts" &&
		has "$out" "changed on both sides: memory/from-sam.md"'
	out=$(cx alex status)
	check "the status names the conflict" "$out" has "$out" "changed on two hosts: memory/from-sam.md"
	rm -r "$A/.conflicts/memory"
	out=$(cx alex sync; cx sam sync; cx sam status)
	check "a settled conflict is settled everywhere" "$out" lacks "$out" "changed on two hosts"

	# Both at the same moment.
	local i
	for i in 1 2 3; do
		cx alex remember --name "same-$i-alex" --description x --type reference --body "$i" >/dev/null
		cx sam remember --name "same-$i-sam" --description x --type reference --body "$i" >/dev/null
	done
	cx alex sync >"$DIR/$CASE/a.log" & cx sam sync >"$DIR/$CASE/b.log" & wait
	out=$(cat "$DIR/$CASE/a.log" "$DIR/$CASE/b.log"; cx alex sync; cx sam sync)
	check "both at the same moment end up equal" "$out$(diff <(shared "$A") <(shared "$B"))" \
		eval 'test "$(shared "$A")" = "$(shared "$B")" && test "$(ls "$A/memory" | grep -c same-)" -eq 6 && test ! -d "$A/.conflicts/memory"'

	# The server is down.
	cx alex remember --name offline --description x --type reference --body "written offline" >/dev/null
	out=$(CONFIG=$DOWN cx alex sync); rc=$?
	check "without the server the sync works on, with a word about it" "$out" \
		eval 'test $rc -eq 0 && has "$out" "Synced $a" && has "$out" "server nas not reachable" && has "$out" "wait"'
	out=$(CONFIG=$DOWN cx alex sync --quiet); rc=$?
	check "a quiet sync without the server says nothing" "$out" eval 'test $rc -eq 0 && test -z "$out"'
	out=$(CONFIG=$DOWN cx alex status; echo '{"source":"startup"}' | CONFIG=$DOWN cx alex hook session-start)
	wait_syncs
	check "status and session start say that the server does not answer" "$out" \
		eval 'test "$(grep -c "Problem at the last try: server nas not reachable" <<<"$out")" -eq 2'
	out=$(CONFIG=$DOWN cx alex search MARKER-sam-session)
	check "the other computer is readable offline" "$out" has "$out" "$b"
	out=$(cx alex sync --wait --quiet; cx sam sync; cx alex status)
	check "when it is back the sync catches up" "$out" eval 'test -f "$B/memory/offline.md" && lacks "$out" "Problem"'
	out=$(cx alex sync --local)
	check "sync --local leaves the server out" "$out" lacks "$out" "server nas"

	# The MCP server.
	cx sam remember --name for-mcp --description x --type reference --body y >/dev/null
	cx sam sync >/dev/null
	out=$(printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}' \
		'{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"exchange_sync","arguments":{}}}' | cx alex mcp)
	check "exchange_sync fetches from the server" "$out" \
		eval 'has "$out" "Server nas:story/$CASE" && has "$out" "fetched 1 file" && test -f "$A/memory/for-mcp.md"'

	# The local copy is lost, and with it the only copy of an old session here.
	rm "$DIR/$CASE/alex/claude/projects/-home-alex-work/"*.jsonl
	cx alex sync >/dev/null
	rm -rf "$A"
	out=$(cx alex status)
	check "a lost local copy is named" "$out" has "$out" "cx sync fetches it from the server"
	out=$(cx alex sync; cx sam sync)
	check "a lost local copy comes back with its archive" "$out" \
		eval 'test -n "$(find "$A/hosts/$a/claude/projects" -name "*.jsonl")" && test -n "$(find "$B/hosts/$a/claude/projects" -name "*.jsonl")" &&
		test "$(shared "$A")" = "$(shared "$B")" && test ! -d "$A/.conflicts/memory"'
	# The indexes are written on every host and never sent.
	out=$(diff <(shared "$A" | grep -v -e memory/MEMORY.md -e tools/INDEX.md) \
		<(nas "cd story/$CASE && find memory tools handoffs inbox .conflicts -type f ! -name .cx-area -exec cksum {} +" 2>/dev/null | sort -k3))
	check "the server holds the same" "$out" test -z "$out"

	# An update.
	out=$(as alex "$RELEASES/new/$NATIVE" deploy); rc=$?
	check "a deploy goes to the server" "$out" eval 'test $rc -eq 0 && has "$out" "sent cx 9.2.0" && nas grep -q 9.2.0 "story/$CASE/bin/VERSION"'
	check "the second computer still has the old program" "$(cx sam version)" has "$(cx sam version)" 9.1.0
	out=$(cx sam sync)
	check "its next sync updates it" "$out" eval 'has "$(cx sam version)" 9.2.0 && has "$out" "Updated the local cx binary"'
	out=$(as sam "$RELEASES/old/$NATIVE" deploy); rc=$?
	check "an older release does not replace it" "$out" eval 'test $rc -ne 0 && has "$out" "has cx 9.2.0" && grep -q 9.2.0 "$B/bin/VERSION" && nas grep -q 9.2.0 "story/$CASE/bin/VERSION"'
	out=$(cx sam doctor)
	check "doctor finds the server" "$out" eval 'has "$out" "ok       server nas:story/$CASE ($METHOD, cx 9.2.0, 2 hosts)"'
	out=$(CONFIG=$DOWN cx sam doctor)
	check "doctor without the server" "$out" has "$out" "warning  server nas not reachable"

	# A folder that is lost on the server is not taken for a deletion, although
	# the first computer that syncs makes it again.
	nas rm -r "story/$CASE/memory"
	out=$(cx alex sync; cx sam sync; cx alex sync)
	check "a folder lost on the server comes back" "$out" \
		eval 'test -f "$A/memory/from-sam.md" && test -f "$B/memory/from-sam.md" && nas test -f "story/$CASE/memory/from-sam.md"'

	check "no lock or staging folder stays on the server" "$(nas ls -A "story/$CASE")" \
		eval 'test -z "$(nas "cd story/$CASE && find . -name \".cx-lock*\" -o -name \".cx-stage*\"")"'

	# One computer leaves the server and keeps what it has.
	out=$(CONFIG=$DOWN as sam "$RELEASES/new/$NATIVE" install --remote none --no-scheduler); rc=$?
	check "a computer stops using the server" "$out" \
		eval 'test $rc -eq 0 && ! grep -q nas: "$DIR/$CASE/sam/config/config.json" && test -f "$B/memory/from-alex.md" && nas test -d "story/$CASE/hosts/$b"'
	out=$(cx sam sync; cx sam search MARKER-alex-session; cx sam status)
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
	cx alex remember --name before --description x --type reference --body "older than the server" >/dev/null
	out=$(as alex "$P/bin/$NATIVE" init --remote "$T" --method "$METHOD" --no-scheduler); rc=$?
	check "init on the server from an exchange that is there" "$out" \
		eval 'test $rc -eq 0 && nas test -f "story/$CASE/memory/before.md" -a -f "story/$CASE/bin/$NATIVE"'
	out=$(as sam "$P/bin/$NATIVE" install --no-scheduler --host two); rc=$?
	check "install from the folder names the server" "$out" eval 'test $rc -eq 0 && has "$out" "cx install --remote $T"'
	out=$(as sam "$P/bin/$NATIVE" install --no-scheduler --remote "$T" --method "$METHOD"); rc=$?
	check "the second host of the folder syncs with the server too" "$out" test $rc -eq 0
	out=$(as kim "$RELEASES/old/$NATIVE" install --remote "$T" --method "$METHOD" --no-scheduler --host three); rc=$?
	C=$(copy_of kim)
	check "the third host gets both mirrors" "$out" \
		eval 'test $rc -eq 0 && test "$(name_of alex) $(name_of sam) $(name_of kim)" = "one two three" && test -f "$C/hosts/one/.mirror-id" -a -f "$C/hosts/two/.mirror-id" -a -f "$C/memory/before.md"'

	cx kim remember --name from-kim --description x --type reference --body "x" >/dev/null
	cx sam remember --name from-sam --description x --type reference --body "x" >/dev/null
	cx kim sync >/dev/null
	cx alex sync >"$DIR/$CASE/a.log" & cx sam sync >"$DIR/$CASE/b.log" & wait
	out=$(cat "$DIR/$CASE/a.log" "$DIR/$CASE/b.log")
	check "both hosts of the folder at the same moment" "$out" \
		eval 'test -f "$P/memory/from-kim.md" && test -f "$P/hosts/three/.mirror-id" && nas test -f "story/$CASE/memory/from-sam.md"'
	out=$(cx kim sync)
	check "the third host has it all, without conflicts" "$out" \
		eval 'test "$(shared "$P")" = "$(shared "$C")" && test ! -d "$P/.conflicts" && test ! -d "$C/.conflicts"'
	rm "$C/memory/from-sam.md"
	out=$(cx kim sync; cx sam sync)
	check "a deletion reaches the folder" "$out" eval 'test ! -e "$P/memory/from-sam.md" && test -n "$(find "$P/.remote-trash" -name from-sam.md)"'

	out=$(as kim "$RELEASES/new/$NATIVE" deploy; cx alex sync; cx sam sync)
	check "an update reaches both hosts of the folder" "$out" eval 'has "$(cx alex version)" 9.2.0 && has "$(cx sam version)" 9.2.0'

	# Another exchange must not be merged by accident.
	out=$(as alex "$RELEASES/new/$NATIVE" init --share "$DIR/$CASE/shared/other" --no-scheduler); rc=$?
	check "another folder is not merged with the server by itself" "$out" eval 'test $rc -ne 0 && has "$out" "add --remote" && test ! -e "$DIR/$CASE/shared/other"'
}

# What a user can get wrong during the setup.
mistakes() {
	CASE=mistakes
	local out rc
	nas mkdir -p story/used '&&' touch story/used/a-file
	computer alex 6f0e2d3c-4b5a-4968-8776-655443322110
	out=$(as alex "$RELEASES/old/$NATIVE" install --remote nas:story/none --no-scheduler); rc=$?
	check "install without an exchange there" "$out" eval 'test $rc -ne 0 && has "$out" "cx init --remote" && test ! -e "$DIR/$CASE/alex/config/config.json"'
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
for c in two_computers partition mistakes; do
	($c) >"$DIR/log/$c" 2>&1 &
done
wait
cat "$DIR/log/"*
if grep -q '^FAIL' "$DIR/log/"* || [ "$(grep -c '^PASS' "$DIR/log/two_computers")" -eq 0 ]; then exit 1; fi
