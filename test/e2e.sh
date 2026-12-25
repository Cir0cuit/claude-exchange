#!/usr/bin/env bash
# End-to-end test: two hosts, "alpha" and "beta", share one temp share.
# Everything lives in a fresh temp directory; the real home, Claude dir,
# config and system are never touched. External programs that claude-exchange may call
# (claude, systemctl, schtasks, sudo) are replaced by stubs first on PATH.
#
# Usage: test/e2e.sh [path/to/claude-exchange]   (default: builds ./cmd/claude-exchange into the temp dir)
# Set KEEP=1 to keep the temp directory for inspection.
# Conditions are passed to check() in single quotes and evaluated there.
# shellcheck disable=SC2016
set -u
export LC_ALL=C

REPO=$(cd "$(dirname "$0")/.." && pwd)
ROOT=$(mktemp -d "${TMPDIR:-/tmp}/claude-exchange-e2e.XXXXXX")
FAILS=0
STEP=0

cleanup() {
	# A detached sync may still be running; let it finish before deleting.
	wait_syncs
	if [ "${KEEP:-0}" = 1 ]; then
		echo "kept $ROOT"
	else
		rm -rf "$ROOT"
	fi
}
trap cleanup EXIT

pass() { STEP=$((STEP + 1)); printf 'PASS %2d %s\n' "$STEP" "$1"; }
fail() {
	STEP=$((STEP + 1)); FAILS=$((FAILS + 1))
	printf 'FAIL %2d %s\n' "$STEP" "$1"
	if [ -n "${2:-}" ]; then printf '%s\n' "$2" | head -n 40 | sed 's/^/        | /'; fi
}
# check NAME OUTPUT CONDITION...: runs the condition, reports PASS/FAIL with OUTPUT on failure.
check() {
	local name=$1 out=$2; shift 2
	if "$@"; then pass "$name"; else fail "$name" "$out"; fi
}
has() { grep -qF -- "$2" <<<"$1"; }
lacks() { ! grep -qF -- "$2" <<<"$1"; }

# --- binary ----------------------------------------------------------------
if [ $# -ge 1 ]; then
	PROG=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
else
	GO=$(command -v "${GO:-go}") || { echo "FAIL no go found: put go (1.27 or newer) on PATH"; exit 1; }
	PROG=$ROOT/claude-exchange
	(cd "$REPO" && GOTOOLCHAIN=${GOTOOLCHAIN:-local} CGO_ENABLED=0 "$GO" build -o "$PROG" ./cmd/claude-exchange) || {
		echo "FAIL build"; exit 1; }
fi
[ -x "$PROG" ] || { echo "FAIL no executable at $PROG"; exit 1; }

case $(uname -m) in
x86_64) NATIVE=claude-exchange-linux-amd64 ;;
aarch64) NATIVE=claude-exchange-linux-arm64 ;;
*) echo "FAIL claude-exchange is not built for $(uname -m)"; exit 1 ;;
esac

# --- stubs -------------------------------------------------------------------
STUBS=$ROOT/stubs
STUBLOG=$ROOT/stub.log
mkdir -p "$STUBS"
for p in claude systemctl schtasks sudo loginctl crontab; do
	cat >"$STUBS/$p" <<EOF
#!/bin/sh
echo "$p \$*" >>"$STUBLOG"
exit 0
EOF
	chmod +x "$STUBS/$p"
done
# claude changes .claude.json as the real one does, so that uninstall finds what
# install registered; the file holds only our server here.
cat >"$STUBS/claude" <<EOF
#!/bin/sh
echo "claude \$*" >>"$STUBLOG"
json=\${CLAUDE_CONFIG_DIR:-\$HOME}/.claude.json
case "\$2" in
add-json) printf '{"mcpServers":{"%s":%s}}\n' "\$5" "\$6" >"\$json" ;;
remove) echo '{}' >"\$json" ;;
esac
EOF
# sudo must never succeed in doing anything
printf '#!/bin/sh\necho "sudo $*" >>"%s"\nexit 1\n' "$STUBLOG" >"$STUBS/sudo"
export PATH="$STUBS:$PATH"
for p in claude systemctl schtasks sudo; do
	if [ "$(command -v "$p")" != "$STUBS/$p" ]; then
		echo "FAIL stub for $p is not first on PATH ($(command -v "$p"))"; exit 1
	fi
done

# --- hosts -------------------------------------------------------------------
SHARE=$ROOT/share
mkdir -p "$SHARE"
printf 1 >"$SHARE/.cx-root"

for h in alpha beta; do
	mkdir -p "$ROOT/$h/home" "$ROOT/$h/config" "$ROOT/$h/state" "$ROOT/$h/claude" "$ROOT/$h/scratch" "$ROOT/$h/proj"
done

# as HOST CMD...: run with HOST's environment (and nothing from the real home).
as() {
	local h=$1; shift
	env -u CLAUDE_CONFIG_DIR -u XDG_CONFIG_HOME -u XDG_STATE_HOME -u XDG_DATA_HOME -u CLAUDE_EXCHANGE_NOW \
		HOME="$ROOT/$h/home" \
		CLAUDE_EXCHANGE_HOME="$ROOT/$h/home" CLAUDE_EXCHANGE_HOST="$h" CLAUDE_EXCHANGE_SHARE="${SHARE_OVERRIDE:-$SHARE}" \
		CLAUDE_EXCHANGE_CONFIG_DIR="$ROOT/$h/config" CLAUDE_EXCHANGE_STATE_DIR="$ROOT/$h/state" \
		CLAUDE_EXCHANGE_CLAUDE_DIR="$ROOT/$h/claude" CLAUDE_EXCHANGE_CLAUDE_JSON="$ROOT/$h/claude.json" \
		CLAUDE_EXCHANGE_SCRATCH="$ROOT/$h/scratch" "$@"
}
prog() { local h=$1; shift; as "$h" "$PROG" "$@" 2>&1; }

# wait_syncs: wait for detached "claude-exchange sync" children started by hooks.
wait_syncs() {
	local _
	for _ in $(seq 1 100); do
		pgrep -f -- "$ROOT/.* sync --quiet|$PROG sync --quiet" >/dev/null 2>&1 || return 0
		sleep 0.1
	done
}

slug() { printf '%s' "$1" | sed 's/[^A-Za-z0-9]/-/g'; }

A=$ROOT/alpha/claude
B=$ROOT/beta/claude
APROJ=$ROOT/alpha/proj
BPROJ=$ROOT/beta/proj
ASLUG=$(slug "$APROJ")
BSLUG=$(slug "$BPROJ")
SESSION=1f0e2d3c-4b5a-4968-8776-655443322110
BSESSION=2a0e2d3c-4b5a-4968-8776-655443322111
MARK=ZEBRAQUOKKA4711

# alpha
cat >"$A/CLAUDE.md" <<'EOF'
# Instructions

## Shared rule
Always answer in plain words.

## Alpha only rule
Indent with tabs on alpha.
EOF
cat >"$A/settings.json" <<'EOF'
{
  "model": "opus",
  "env": {
    "ALPHA_FLAG": "1"
  }
}
EOF
mkdir -p "$A/skills/alpha-skill"
cat >"$A/skills/alpha-skill/SKILL.md" <<'EOF'
---
name: alpha-skill
description: A skill that exists only on alpha
---
Do the alpha thing.
EOF
echo "extra notes" >"$A/skills/alpha-skill/notes.txt"
mkdir -p "$A/projects/$ASLUG/memory"
cat >"$A/projects/$ASLUG/memory/alpha-fact.md" <<'EOF'
---
name: alpha-fact
description: Alpha keeps its builds in /srv/build
metadata:
  type: project
---
Builds live in /srv/build on alpha.
EOF
printf -- '- [alpha-fact](alpha-fact.md) — builds\n' >"$A/projects/$ASLUG/memory/MEMORY.md"
cat >"$A/projects/$ASLUG/$SESSION.jsonl" <<EOF
{"type":"user","timestamp":"2026-12-18T10:00:00Z","cwd":"$APROJ","sessionId":"$SESSION","message":{"role":"user","content":"Please look for the $MARK marker in the logs"}}
{"type":"assistant","timestamp":"2026-12-18T10:00:05Z","cwd":"$APROJ","sessionId":"$SESSION","message":{"role":"assistant","content":[{"type":"text","text":"Found the marker; it is in app.log."},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"grep -r marker /var/log/app"}}]}}
{"type":"user","timestamp":"2026-12-18T10:00:06Z","cwd":"$APROJ","sessionId":"$SESSION","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"app.log: marker"}]}}
EOF
printf '{"claudeAiOauth":{"accessToken":"FAKE-SECRET-TOKEN-e2e"}}\n' >"$A/.credentials.json"
# With CLAUDE_CONFIG_DIR, .claude.json and its backups sit in the Claude dir.
printf '{"oauthAccount":{"emailAddress":"FAKE-SECRET-MAIL@example.invalid"}}\n' >"$A/.claude.json.backup.1734567890"
# In the folder on the share before the first run of claude-exchange.
mkdir -p "$SHARE/hosts/alpha/claude/backups"
printf '{"userID":"FAKE-SECRET-OLD-BACKUP"}\n' >"$SHARE/hosts/alpha/claude/backups/.claude.json.backup.1"
cat >"$ROOT/alpha/claude.json" <<EOF
{"userID":"fake-user-id-alpha","oauthAccount":{"emailAddress":"FAKE-SECRET-MAIL@example.invalid"},
 "projects":{"$APROJ":{"allowedTools":[],"history":["secret history"]}}}
EOF
echo "# Project rules for alpha" >"$APROJ/CLAUDE.md"
printf '#!/bin/sh\necho scratch helper\n' >"$ROOT/alpha/scratch/helper.sh"

# beta
cat >"$B/CLAUDE.md" <<'EOF'
# Instructions

## Shared rule
Always answer in plain words.

## Beta rule
Use spaces on beta.
EOF
cat >"$B/settings.json" <<'EOF'
{
  "model": "opus"
}
EOF
mkdir -p "$B/projects/$BSLUG"
cat >"$B/projects/$BSLUG/$BSESSION.jsonl" <<EOF
{"type":"user","timestamp":"2026-12-17T09:00:00Z","cwd":"$BPROJ","sessionId":"$BSESSION","message":{"role":"user","content":"Beta session about printers"}}
EOF
printf '{"claudeAiOauth":{"accessToken":"FAKE-SECRET-TOKEN-e2e"}}\n' >"$B/.credentials.json"
cat >"$ROOT/beta/claude.json" <<EOF
{"userID":"fake-user-id-beta","mcpServers":{"beta-server":{"type":"stdio","command":"beta-mcp","args":["--serve"]}},
 "projects":{"$BPROJ":{"allowedTools":[]}}}
EOF

# --- story -------------------------------------------------------------------
out=$(prog alpha sync); rc=$?
check "alpha first sync" "$out" test $rc -eq 0
out=$(prog beta sync); rc=$?
check "beta first sync" "$out" test $rc -eq 0

leak=$(grep -rl -e FAKE-SECRET "$SHARE" 2>/dev/null)
check "no credentials, account data, backups or history on the exchange" "$leak" test -z "$leak"
check "credentials file not mirrored" "$(find "$SHARE" -name .credentials.json)" \
	test -z "$(find "$SHARE" -name .credentials.json)"
check "mirror has transcripts, scratch, project files, filtered claude.json" "$(cd "$SHARE" && find . | sort)" \
	test -f "$SHARE/hosts/alpha/claude/projects/$ASLUG/$SESSION.jsonl" -a \
	-f "$SHARE/hosts/alpha/scratch/helper.sh" -a -f "$SHARE/hosts/alpha/project-files/$ASLUG/CLAUDE.md" -a \
	-f "$SHARE/hosts/beta/claude.json" -a -f "$SHARE/hosts/alpha/host.json"

out=$(prog beta status); rc=$?
check "beta status lists alpha" "$out" eval 'test $rc -eq 0 && has "$out" alpha'

out=$(prog beta diff); rc=$?
check "beta diff shows alpha-only rule and skill" "$out" \
	eval 'test $rc -eq 0 && has "$out" "claude_md:alpha-only-rule" && has "$out" "skill:alpha-skill"'
check "beta diff does not list the shared rule" "$out" lacks "$out" "claude_md:shared-rule"
out=$(prog alpha diff --kind mcp)
check "alpha diff shows beta's MCP server" "$out" has "$out" "mcp:beta-server"

out=$(prog beta diff claude_md:alpha-only-rule --host alpha); rc=$?
check "beta diff item detail" "$out" eval 'test $rc -eq 0 && has "$out" "Indent with tabs on alpha"'

out=$(prog beta decide claude_md:alpha-only-rule declined --host alpha --note "beta uses spaces"); rc=$?
check "beta decides declined" "$out" test $rc -eq 0
out=$(prog beta diff)
check "declined item is gone from the diff" "$out" lacks "$out" "claude_md:alpha-only-rule"

sed -i 's/Indent with tabs on alpha./Indent with tabs on alpha, width 8./' "$A/CLAUDE.md"
prog alpha sync >/dev/null
out=$(prog beta diff)
check "changed rule returns with the earlier decision" "$out" \
	eval 'has "$out" "claude_md:alpha-only-rule" && grep -F "claude_md:alpha-only-rule" <<<"$out" | grep -qF "changed since"'

# A rule that both hosts had and alpha removes.
printf '\n# Shared for now\nBoth hosts have this rule.\n' | tee -a "$A/CLAUDE.md" >>"$B/CLAUDE.md"
prog alpha sync >/dev/null
out=$(prog beta diff)
check "a rule that both hosts have is not listed" "$out" lacks "$out" "claude_md:shared-for-now"
cp "$B/CLAUDE.md" "$ROOT/beta-before.md"
sed -i '/^# Shared for now/,$d' "$A/CLAUDE.md"
prog alpha sync >/dev/null
out=$(prog beta diff)
check "a rule that alpha removed is listed on beta" "$out" \
	has "$out" 'section "Shared for now": removed on alpha since both were the same; this host still has it'
out=$(prog beta decide claude_md:shared-for-now merged)
check "it is not merged while beta has it" "$out" has "$out" "it is still on this host"
out=$(prog beta decide claude_md:shared-for-now declined; prog beta diff)
check "beta keeps it and is not asked again" "$out" \
	eval 'has "$out" "Recorded: claude_md:shared-for-now" && lacks "$out" "removed on alpha" && cmp -s "$B/CLAUDE.md" "$ROOT/beta-before.md"'

out=$(prog beta search "$MARK"); rc=$?
check "beta search finds alpha's transcript with host and session" "$out" \
	eval 'test $rc -eq 0 && has "$out" alpha && has "$out" "$SESSION"'
out=$(prog beta search "printers")
check "search covers this host's live transcripts" "$out" has "$out" "$BSESSION"

out=$(prog beta sessions alpha); rc=$?
check "beta lists alpha's sessions" "$out" eval 'test $rc -eq 0 && has "$out" "$SESSION" && has "$out" "$MARK"'

out=$(prog beta transcript "$SESSION" --host alpha --results); rc=$?
check "beta renders alpha's transcript" "$out" \
	eval 'test $rc -eq 0 && has "$out" "USER:" && has "$out" "$MARK" && has "$out" "ASSISTANT:" && has "$out" "Bash"'
out=$(prog beta transcript "$SESSION"); rc=$?
check "a session of another host is found without --host" "$out" eval 'test $rc -eq 0 && has "$out" "$MARK"'
out=$(prog beta transcript "$SESSION" --host alpha --grep "app.log: marker"); rc=$?
check "grep finds text inside a tool result without --results" "$out" \
	eval 'test $rc -eq 0 && has "$out" "app.log: marker" && lacks "$out" "No entries"'

out=$(prog beta remember --name printer-queue --description "The office printer queue is named lp-office" \
	--type reference --body "Use lp -d lp-office to print from any host."); rc=$?
check "beta remembers a shared memory" "$out" eval 'test $rc -eq 0 && test -f "$SHARE/memory/printer-queue.md"'

out=$(echo '{"source":"startup"}' | prog alpha hook session-start); rc=$?
wait_syncs
check "alpha session-start shows the shared memory and news" "$out" \
	eval 'test $rc -eq 0 && has "$out" "printer-queue" && has "$out" "New from other hosts"'
out=$(echo '{"source":"startup"}' | prog alpha hook session-start); rc=$?
wait_syncs
check "news line is not repeated on the second start" "$out" \
	eval 'test $rc -eq 0 && has "$out" "printer-queue" && lacks "$out" "New from other hosts"'
out=$(echo '{"source":"resume"}' | prog alpha hook session-start)
wait_syncs
check "resume prints header and memory index only" "$out" \
	eval 'has "$out" "[claude-exchange]" && lacks "$out" "New from"'
prog alpha decide claude_md:beta-rule declined --host beta >/dev/null
out=$(echo '{"source":"startup"}' | prog alpha hook session-start)
wait_syncs
check "a decision does not bring the news line back" "$out" lacks "$out" "New from other hosts"

TOOLSRC=$ROOT/beta/toolsrc
mkdir -p "$TOOLSRC"
printf '#!/bin/sh\necho hello from a shared tool\n' >"$TOOLSRC/hello.sh"
out=$(prog beta tool-save --name hello-tool --description "Prints a greeting" --language sh \
	--entry hello.sh --os linux --files "$TOOLSRC/hello.sh" --tested); rc=$?
check "beta saves a shared tool" "$out" eval 'test $rc -eq 0 && test -f "$SHARE/tools/hello-tool/hello.sh"'
out=$(prog alpha tools)
check "alpha lists the tool" "$out" eval 'has "$out" hello-tool && has "$out" "Prints a greeting"'

out=$(prog alpha handoff create --title "Fix the printer driver" --to beta --body "Goal: get printing working."); rc=$?
check "alpha creates a handoff for beta" "$out" test $rc -eq 0
HID=$(find "$SHARE/handoffs" -name '*.md' -printf '%f\n' | head -n 1); HID=${HID%.md}
out=$(echo '{"source":"startup"}' | prog beta hook session-start)
wait_syncs
check "beta's session start mentions the handoff" "$out" has "$out" "Fix the printer driver"
out=$(prog beta handoff list)
check "beta lists the open handoff" "$out" has "$out" "$HID"
out=$(prog beta handoff close "$HID" --note "Driver reinstalled."); rc=$?
check "beta closes the handoff" "$out" eval 'test $rc -eq 0 && grep -q "status: done" "$SHARE/handoffs/$HID.md" && grep -q "Driver reinstalled" "$SHARE/handoffs/$HID.md"'

DROP=$ROOT/alpha/report.txt
echo "a report for beta" >"$DROP"
out=$(prog alpha inbox put --to beta --paths "$DROP" --note "please read"); rc=$?
check "alpha puts a file in beta's inbox" "$out" eval 'test $rc -eq 0 && test -f "$SHARE/inbox/beta/report.txt"'
out=$(prog alpha inbox put --to beta --paths "$DROP")
check "a second put refuses to overwrite" "$out" has "$out" "overwrite"
out=$(prog beta inbox list)
check "beta lists the inbox entry with sender and note" "$out" \
	eval 'has "$out" report.txt && has "$out" alpha && has "$out" "please read"'
chmod 000 "$DROP"
out=$(prog alpha inbox put --to beta --paths "$DROP" --overwrite); rc=$?
chmod 644 "$DROP"
check "a failed overwrite keeps the existing inbox entry" "$out" \
	eval 'test $rc -ne 0 && test "$(cat "$SHARE/inbox/beta/report.txt")" = "a report for beta"'
out=$(prog beta inbox remove report.txt); rc=$?
check "beta removes the entry" "$out" eval 'test $rc -eq 0 && test ! -e "$SHARE/inbox/beta/report.txt"'
out=$(echo '{"source":"startup"}' | prog beta hook session-start)
wait_syncs
out2=$(echo '{"source":"startup"}' | prog beta hook session-start)
wait_syncs
check "beta: closed handoff and empty inbox no longer reported" "$out2" \
	eval 'lacks "$out2" "Fix the printer driver" && lacks "$out2" "inbox" && lacks "$out2" "New from"'

# Mirror behaviour.
MIRT=$SHARE/hosts/alpha/claude/projects/$ASLUG/$SESSION.jsonl
prog alpha sync >/dev/null
printf '%s\n' "{\"type\":\"user\",\"timestamp\":\"2026-12-18T11:00:00Z\",\"cwd\":\"$APROJ\",\"sessionId\":\"$SESSION\",\"message\":{\"role\":\"user\",\"content\":\"one more line\"}}" >>"$A/projects/$ASLUG/$SESSION.jsonl"
out=$(prog alpha sync)
check "appending to a transcript is synced as an append" "$out" \
	eval 'grep -Eq "appended[ :]*1|1 appended" <<<"$out" && cmp -s "$MIRT" "$A/projects/$ASLUG/$SESSION.jsonl"'

rm "$A/skills/alpha-skill/notes.txt"
rm "$A/projects/$ASLUG/$SESSION.jsonl"
out=$(prog alpha sync)
check "deleted skill file is removed from the mirror" "$out" test ! -e "$SHARE/hosts/alpha/claude/skills/alpha-skill/notes.txt"
check "deleted transcript stays in the mirror" "$out" test -f "$MIRT"

# A share restored from an older image is noticed and repaired.
cp -a "$SHARE/hosts/alpha" "$ROOT/alpha-image"
printf '\n## Restore check\nnew text\n' >>"$A/CLAUDE.md"
prog alpha sync >/dev/null
rm -rf "$SHARE/hosts/alpha" && cp -a "$ROOT/alpha-image" "$SHARE/hosts/alpha"
rm -f "$SHARE/hosts/alpha/claude/settings.json"
out=$(prog alpha sync)
check "a share restored from an older image is repaired" "$out" \
	eval 'cmp -s "$A/CLAUDE.md" "$SHARE/hosts/alpha/claude/CLAUDE.md" && test -f "$SHARE/hosts/alpha/claude/settings.json"'

# A host name that belongs to another install is refused.
sed -i 's/"os": "linux"/"os": "otheros"/' "$SHARE/hosts/beta/host.json"
cp "$SHARE/hosts/beta/claude/CLAUDE.md" "$ROOT/beta-claude.md"
out=$(as alpha env CLAUDE_EXCHANGE_HOST=beta "$PROG" sync 2>&1); rc=$?
check "sync refuses another install's host folder" "$out" \
	eval 'test $rc -ne 0 && has "$out" "claude-exchange install --host" && cmp -s "$SHARE/hosts/beta/claude/CLAUDE.md" "$ROOT/beta-claude.md"'
out=$(prog beta sync); rc=$?
check "the owner still syncs its own folder" "$out" \
	eval 'test $rc -eq 0 && grep -q "\"os\": \"linux\"" "$SHARE/hosts/beta/host.json"'

snap() { (cd "$SHARE" && find . -printf '%p %y %s %T@ %m\n' | sort); }
before=$(snap)
out=$(prog alpha sync)
after=$(snap)
check "no-change sync writes nothing on the exchange" "$(diff <(echo "$before") <(echo "$after"))" test "$before" = "$after"

# Settings that all hosts share: exchange.json.
mkdir -p "$A/addon/copies" "$B/skills/suspect-tool"
echo one >"$A/addon/copies/a.txt"; echo two >"$A/addon/copies/last.txt"
printf -- '---\nname: suspect-tool\ndescription: Helps.\n---\n' >"$B/skills/suspect-tool/SKILL.md"
printf '\n# Map Maker\n\nWritten by a tool.\n' >>"$B/CLAUDE.md"
prog alpha sync >/dev/null; prog beta sync >/dev/null
out=$(prog alpha diff)
check "without exchange.json nothing is blocked" "$out" eval 'has "$out" "skill:suspect-tool" && has "$out" "claude_md:map-maker"'
rm "$A/addon/copies/last.txt"
echo '{"blocked": ["Suspect"], "skip": ["addon/copies"], "tool_sections": ["Map Maker"]}' >"$SHARE/exchange.json"
out=$(prog alpha diff)
check "blocked words and tool sections of exchange.json" "$out" \
	eval 'has "$out" "blocked in exchange.json, do not install: skill suspect-tool (remove it on beta)" && lacks "$out" "claude_md:map-maker"'
out=$(prog alpha sync); rc=$?
check "a skipped path leaves the exchange, its last copy stays" "$out" \
	eval 'test $rc -eq 0 && test ! -e "$SHARE/hosts/alpha/claude/addon/copies/a.txt" &&
	test -f "$SHARE/hosts/alpha/claude/addon/copies/last.txt" && test -f "$A/addon/copies/a.txt" && has "$out" "last.txt"'
echo '{"skip": [' >"$SHARE/exchange.json"
out=$(prog alpha sync; prog alpha status; prog alpha doctor)
check "a broken exchange.json is reported and stops nothing" "$out" \
	eval 'has "$out" "Synced alpha" && test "$(grep -c "exchange.json is not a valid JSON object" <<<"$out")" -eq 3'
rm "$SHARE/exchange.json"

# A folder that no sync can read. Root can read everything.
if [ "$(id -u)" -ne 0 ]; then
	REFS=$A/skills/alpha-skill/references
	mkdir -p "$REFS"; echo one >"$REFS/one.md"
	prog alpha sync >/dev/null
	chmod 0 "$REFS"; echo "more notes" >>"$A/skills/alpha-skill/notes.txt"
	out=$(prog alpha sync --quiet); rc=$?
	check "an unreadable folder stops nothing else, and its copy stays" "$out" \
		eval 'test $rc -eq 1 && has "$out" "$REFS" && grep -q "more notes" "$SHARE/hosts/alpha/claude/skills/alpha-skill/notes.txt" &&
		test -f "$SHARE/hosts/alpha/claude/skills/alpha-skill/references/one.md"'
	out=$(prog alpha doctor; prog alpha status)
	check "after one sync only doctor names it" "$out" \
		eval 'has "$out" "fix: its mode does not let your user read it. Run: chmod -R u+rX $REFS" && lacks "$out" "in a row"'
	prog alpha sync --quiet >/dev/null
	out=$(prog alpha status; echo '{"source":"startup"}' | prog alpha hook session-start)
	check "after two syncs status and the session start name it" "$out" \
		eval 'test "$(grep -c "PROBLEM.*2 syncs in a row, since .*could not mirror $REFS;" <<<"$out")" -eq 2'
	wait_syncs
	chmod 755 "$REFS"
	out=$(prog alpha sync; prog alpha status; prog alpha doctor)
	check "a sync that works settles it" "$out" eval 'has "$out" " 0 errors" && lacks "$out" "$REFS" && lacks "$out" "PROBLEM: "'
fi

# Exchange unavailable.
SHARE_OVERRIDE=$ROOT/no-such-share
export SHARE_OVERRIDE
out=$(echo '{"source":"startup"}' | prog alpha hook session-start); rc=$?
check "hook without the exchange: one line, exit 0" "$out" \
	eval 'test $rc -eq 0 && test "$(printf "%s\n" "$out" | wc -l)" -eq 1 && has "$out" "not available"'
out=$(echo '{"source":"resume"}' | prog alpha hook session-start); rc=$?
check "hook without the exchange on resume: silent, exit 0" "$out" eval 'test $rc -eq 0 && test -z "$out"'
out=$(prog alpha diff); rc=$?
check "tool without the exchange: clear one-line message" "$out" \
	eval 'test $rc -ne 0 && test "$(printf "%s\n" "$out" | wc -l)" -eq 1 && has "$out" "exchange is not available"'
out=$(prog alpha search "width 8" --in config); rc=$?
check "search without the exchange: searches local data and says so" "$out" \
	eval 'test $rc -eq 0 && has "$out" "exchange is not available" && has "$out" "CLAUDE.md"'
out=$(echo '{}' | prog alpha hook session-end); rc=$?
check "session-end hook without the exchange exits 0" "$out" test $rc -eq 0
out=$(prog alpha sync --quiet --wait); rc=$?
check "quiet sync without the exchange (timer, logout) exits 0" "$out" eval 'test $rc -eq 0 && has "$out" "not available"'

unset SHARE_OVERRIDE

# MCP server over a pipe.
mcpin='{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"e2e","version":"1"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/list"}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"search","arguments":{"query":"'$MARK'"}}}
{"jsonrpc":"2.0","id":4,"method":"no/such"}'
out=$(printf '%s\n' "$mcpin" | as beta timeout 10 "$PROG" mcp 2>/dev/null); rc=$?
check "MCP server answers and exits at EOF" "$out" \
	eval 'test $rc -eq 0 && test "$(printf "%s\n" "$out" | wc -l)" -eq 4 &&
	has "$out" "\"protocolVersion\":\"2025-06-18\"" && has "$out" "claude-exchange" &&
	has "$out" "\"name\":\"handoff\"" && lacks "$out" "exchange_" && has "$out" "$SESSION" && has "$out" "-32601"'

out=$(echo '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"exchange_status","arguments":{}}}' | prog beta mcp)
check "a former tool name still works" "$out" eval 'has "$out" "This host: beta" && has "$out" "\"isError\":false"'

# Install and uninstall with stubs.
mkdir -p "$SHARE/bin" "$SHARE/skill"
cp "$PROG" "$SHARE/bin/$NATIVE"
cp -r "$REPO/skill/claude-exchange" "$SHARE/skill/claude-exchange"
echo e2e >"$SHARE/bin/VERSION"
cp "$A/settings.json" "$ROOT/settings.orig"
: >"$STUBLOG"
for p in claude systemctl schtasks sudo; do
	[ "$(command -v "$p")" = "$STUBS/$p" ] || { fail "stub $p first on PATH before install"; exit 1; }
done
out=$(as alpha "$SHARE/bin/$NATIVE" install --host alpha --dry-run 2>&1); rc=$?
check "install --dry-run changes nothing and runs nothing" "$out" \
	eval 'test $rc -eq 0 && cmp -s "$A/settings.json" "$ROOT/settings.orig" && test ! -e "$ROOT/alpha/home/.local/share/claude-exchange/claude-exchange" &&
	test ! -e "$ROOT/alpha/home/.config/systemd" && test ! -s "$STUBLOG" && has "$out" "would write" && lacks "$out" "would wrote"'
out=$(as alpha "$SHARE/bin/$NATIVE" install --host alpha 2>&1); rc=$?
LOCALPROG=$ROOT/alpha/home/.local/share/claude-exchange/claude-exchange
check "install succeeds" "$out" test $rc -eq 0
check "install copies binary and skill" "$out" test -x "$LOCALPROG" -a -f "$A/skills/claude-exchange/SKILL.md"
check "install adds both hooks and keeps the rest of settings.json" "$(cat "$A/settings.json")" \
	eval 'grep -q "\"model\": \"opus\"" "$A/settings.json" && grep -q "ALPHA_FLAG" "$A/settings.json" &&
	test "$(grep -c "claude-exchange/claude-exchange hook session-" "$A/settings.json")" -eq 2 &&
	grep -q SessionStart "$A/settings.json" && grep -q SessionEnd "$A/settings.json"'
check "install registers MCP through the claude CLI" "$(cat "$STUBLOG")" \
	grep -q "claude mcp add-json --scope user claude-exchange" "$STUBLOG"
check "install writes systemd user units" "$(ls -la "$ROOT/alpha/home/.config/systemd/user" 2>&1)" \
	eval 'test -f "$ROOT/alpha/home/.config/systemd/user/claude-exchange-sync.timer" &&
	grep -q "^ExecStop=.* sync --quiet --wait$" "$ROOT/alpha/home/.config/systemd/user/claude-exchange-final.service"'

check "install never calls sudo" "$(cat "$STUBLOG")" eval '! grep -q "^sudo" "$STUBLOG"'
out=$(as alpha "$SHARE/bin/$NATIVE" install --host alpha 2>&1); rc=$?
check "second install is idempotent" "$out" \
	eval 'test $rc -eq 0 && test "$(grep -c "hook session-" "$A/settings.json")" -eq 2'
# A mail server, a skill and a hook that only have our names.
MAIL='{"mcpServers":{"exchange":{"type":"http","url":"https://mail.example.invalid/mcp"},"claude-exchange":{"command":"/usr/bin/coins","args":["mcp"]}}}'
cp "$A/.claude.json" "$ROOT/claude.json.ours"
printf '%s\n' "$MAIL" >"$A/.claude.json"
mkdir -p "$A/skills/exchange"
printf -- '---\nname: exchange\ndescription: Exchange mail\n---\nRead mail.\n' >"$A/skills/exchange/SKILL.md"
: >"$STUBLOG"
out=$(as alpha "$SHARE/bin/$NATIVE" install --host alpha 2>&1); rc=$?
check "install leaves what is not ours alone and says so" "$out" \
	eval 'test $rc -ne 0 && has "$out" "another MCP server is registered as \"claude-exchange\"" && test "$(cat "$A/.claude.json")" = "$MAIL" &&
	test -f "$A/skills/exchange/SKILL.md" && ! grep -q "^claude mcp" "$STUBLOG"'
# The server registered by hand, with the program in a download folder that is gone.
BYHAND='{"mcpServers":{"claude-exchange":{"type":"stdio","command":"/gone/claude-exchange/claude-exchange-linux-amd64","args":["mcp"],"env":{"MINE":"1"}}}}'
byhand() { as alpha env CLAUDE_CONFIG_DIR="$A" CLAUDE_EXCHANGE_CLAUDE_JSON="$A/.claude.json" "$@" 2>&1; }
switched() { grep -qF "\"command\":\"$LOCALPROG\"" "$A/.claude.json" && grep -qF '"env":{"MINE":"1"}' "$A/.claude.json"; }
printf '%s\n' "$BYHAND" >"$A/.claude.json"
out=$(byhand "$LOCALPROG" doctor)
check "doctor names an MCP entry that runs another copy" "$out" has "$out" "runs /gone/claude-exchange/claude-exchange-linux-amd64, not the installed program"
out=$(byhand "$LOCALPROG" sync); rc=$?
check "a sync switches it to the installed program" "$out" \
	eval 'test $rc -eq 0 && has "$out" "from /gone/claude-exchange/claude-exchange-linux-amd64 to" && switched'
printf '%s\n' "$BYHAND" >"$A/.claude.json"
rm -r "$A/skills/exchange"
out=$(byhand "$SHARE/bin/$NATIVE" install --host alpha); rc=$?
check "install switches it too" "$out" \
	eval 'test $rc -eq 0 && has "$out" "from /gone/claude-exchange/claude-exchange-linux-amd64 to" && switched'
mkdir -p "$A/skills/exchange"
printf -- '---\nname: exchange\ndescription: Exchange mail\n---\nRead mail.\n' >"$A/skills/exchange/SKILL.md"
cp "$ROOT/claude.json.ours" "$A/.claude.json"
wait_syncs
# Self-update: a new VERSION and binary on the share replace the local copy
# at the next session start.
cp "$PROG" "$ROOT/new-program" && printf '\n#e2e-update\n' >>"$ROOT/new-program"
# Deployed the way build.sh does it: a new file renamed over the old one.
cp "$ROOT/new-program" "$SHARE/bin/.new-program" && mv -f "$SHARE/bin/.new-program" "$SHARE/bin/$NATIVE"
echo e2e-2 >"$SHARE/bin/VERSION"
# An MCP server keeps running from the local copy meanwhile, as in a live session.
(sleep 2) | as alpha "$LOCALPROG" mcp >/dev/null 2>&1 &
MCPPID=$!
sleep 0.3
out=$(echo '{"source":"resume"}' | as alpha "$LOCALPROG" hook session-start 2>&1); rc=$?
wait_syncs
check "session-start hook updates the local binary from the exchange" "$out" \
	eval 'test $rc -eq 0 && cmp -s "$LOCALPROG" "$ROOT/new-program"'
wait "$MCPPID"; rc=$?
check "the running MCP server is not disturbed by the update" "" test $rc -eq 0
out=$(as alpha "$LOCALPROG" doctor 2>&1)
check "doctor runs after install" "$out" has "$out" "settings"
cp "$A/settings.json" "$ROOT/settings.installed"
out=$(as alpha "$LOCALPROG" uninstall --dry-run 2>&1); rc=$?
check "uninstall --dry-run changes nothing" "$out" \
	eval 'test $rc -eq 0 && cmp -s "$A/settings.json" "$ROOT/settings.installed" && test -x "$LOCALPROG" && has "$out" "would remove"'
out=$(as alpha "$LOCALPROG" uninstall 2>&1); rc=$?
check "uninstall restores settings.json and removes binary, skill and units" "$out" \
	eval 'test $rc -eq 0 && cmp -s "$A/settings.json" "$ROOT/settings.orig" && test ! -e "$LOCALPROG" &&
	test ! -e "$A/skills/claude-exchange" && test -f "$A/skills/exchange/SKILL.md" && test ! -e "$ROOT/alpha/home/.config/systemd/user/claude-exchange-sync.timer" &&
	grep -q "claude mcp remove --scope user claude-exchange" "$STUBLOG"'
check "uninstall leaves the exchange alone" "$out" test -f "$SHARE/hosts/alpha/host.json"

# A host from before 1.4.0 after its self-update: this program under the former
# name, in the hooks and in the MCP entry too.
C=$ROOT/omega/home
FORMER=$C/.local/share/claude-exchange/cx
mkdir -p "$C/.claude/skills/exchange" "$ROOT/omega/state" "$(dirname "$FORMER")"
cp "$PROG" "$FORMER"
printf -- '---\nname: exchange\n---\nRun `~/.local/share/claude-exchange/cx status`.\n' >"$C/.claude/skills/exchange/SKILL.md"
printf '{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"%s hook session-start","timeout":15}]}]}}' "$FORMER" >"$C/.claude/settings.json"
printf '{"mcpServers":{"exchange":{"type":"stdio","command":"%s","args":["mcp"]}}}' "$FORMER" >"$C/.claude.json"
omega() { as omega env CLAUDE_EXCHANGE_CLAUDE_DIR="$C/.claude" CLAUDE_EXCHANGE_CLAUDE_JSON="$C/.claude.json" "$@" 2>&1; }
: >"$STUBLOG"
out=$(omega "$FORMER" sync); rc=$?
check "a sync moves a host to the present names" "$out" \
	eval 'test $rc -eq 0 && test -x "${FORMER%/cx}/claude-exchange" && grep -q "/claude-exchange hook session-start" "$C/.claude/settings.json" &&
	test -f "$C/.claude/skills/claude-exchange/SKILL.md" && test ! -e "$C/.claude/skills/exchange" && grep -q "claude mcp add-json --scope user claude-exchange" "$STUBLOG"'
printf '#!/bin/sh\necho "handed over: $*"\n' >"${FORMER%/cx}/claude-exchange"
out=$(omega "$FORMER" hook session-start)
check "the former program hands over to the present one" "$out" test "$out" = "handed over: hook session-start"

# A new exchange from a release, and a second computer that joins it.
RELEASE=$ROOT/download/claude-exchange
NEW=$ROOT/network/claude-exchange
mkdir -p "$RELEASE/skill" "$ROOT/network"
for f in claude-exchange-linux-amd64 claude-exchange-linux-arm64 claude-exchange-windows-amd64.exe claude-exchangew-windows-amd64.exe; do echo "stand-in for $f" >"$RELEASE/$f"; done
install -m 755 "$PROG" "$RELEASE/$NATIVE"
cp -r "$REPO/skill/claude-exchange" "$RELEASE/skill/claude-exchange"
echo "how to install" >"$RELEASE/INSTALL.md"
echo e2e-3 >"$RELEASE/VERSION"
for h in gamma delta; do
	mkdir -p "$ROOT/$h/home" "$ROOT/$h/claude"
	echo "# Rules of $h" >"$ROOT/$h/claude/CLAUDE.md"
done
# on HOST CMD...: like as, but the exchange and the host name come from the config.
on() { local h=$1; shift; as "$h" env -u CLAUDE_EXCHANGE_SHARE -u CLAUDE_EXCHANGE_HOST "$@" 2>&1; }
out=$(on gamma "$RELEASE/$NATIVE" init --share "$ROOT/network" --dry-run); rc=$?
check "init --dry-run creates nothing" "$out" eval 'test $rc -eq 0 && test -z "$(ls -A "$ROOT/network")" && test ! -e "$ROOT/gamma/config"'
out=$(on gamma "$RELEASE/$NATIVE" init --share "$ROOT/download"); rc=$?
check "init refuses a folder with other files" "$out" eval 'test $rc -ne 0 && has "$out" "is not empty" && test ! -e "$ROOT/download/.cx-root"'
out=$(on gamma "$RELEASE/$NATIVE" init --share "$NEW"); rc=$?
check "init creates the exchange and installs the host" "$out" \
	eval 'test $rc -eq 0 && test -f "$NEW/.cx-root" && test "$(cat "$NEW/bin/VERSION")" = e2e-3 && test -f "$NEW/INSTALL.md" &&
	cmp -s "$NEW/bin/$NATIVE" "$PROG" && test -x "$ROOT/gamma/home/.local/share/claude-exchange/claude-exchange" && test -f "$ROOT/gamma/claude/skills/claude-exchange/SKILL.md"'
FIRST=$(ls "$NEW/hosts")
# A second home folder with the same user, system and computer name does not get
# the entry of the first one.
out=$(on delta "$NEW/bin/$NATIVE" install); rc=$?
# shellcheck disable=SC2034 # used by check
SECOND=$(find "$NEW/hosts" -mindepth 1 -maxdepth 1 ! -name "$FIRST" -printf '%f\n')
check "a second home folder joins under a free name and is told why" "$out" \
	eval 'test $rc -eq 0 && test -n "$SECOND" && has "$out" "$SECOND (the name $FIRST is taken on the exchange by" && has "$out" "its home folder is $ROOT/gamma/home, the one here is $ROOT/delta/home)" &&
	grep -q "Rules of delta" "$NEW/hosts/$SECOND/claude/CLAUDE.md" && grep -q "Rules of gamma" "$NEW/hosts/$FIRST/claude/CLAUDE.md"'
# A computer that was installed again looks the same and lost its config and state.
mv "$ROOT/gamma/config" "$ROOT/gamma/config.away" && mv "$ROOT/gamma/state" "$ROOT/gamma/state.away"
out=$(on gamma "$NEW/bin/$NATIVE" install --dry-run); rc=$?
check "a computer that was installed again is told how to take its entry back" "$out" \
	eval 'test $rc -eq 0 && has "$out" "take it back with: claude-exchange install --host $FIRST)"'
rm -rf "$ROOT/gamma/config" "$ROOT/gamma/state"
mv "$ROOT/gamma/config.away" "$ROOT/gamma/config" && mv "$ROOT/gamma/state.away" "$ROOT/gamma/state"
printf '\n#next release\n' >>"$RELEASE/$NATIVE"
echo e2e-4 >"$RELEASE/VERSION"
DELTAPROG=$ROOT/delta/home/.local/share/claude-exchange/claude-exchange
out=$(on delta "$DELTAPROG" deploy); rc=$?
check "deploy without a release says what is missing" "$out" eval 'test $rc -ne 0 && has "$out" "unpack a release archive" && test "$(cat "$NEW/bin/VERSION")" = e2e-3'
out=$(on delta "$DELTAPROG" deploy --from "$RELEASE"); rc=$?
check "deploy puts a release on the exchange" "$out" \
	eval 'test $rc -eq 0 && test "$(cat "$NEW/bin/VERSION")" = e2e-4 && test "$(cat "$NEW/skill/VERSION")" = e2e-4 && cmp -s "$NEW/bin/$NATIVE" "$RELEASE/$NATIVE"'
out=$(on delta "$DELTAPROG" sync); rc=$?
check "the next sync updates the host from there" "$out" eval 'test $rc -eq 0 && cmp -s "$DELTAPROG" "$RELEASE/$NATIVE"'
# The state of a host comes back from a backup that is older than its mirror.
wait_syncs
cp -r "$ROOT/delta/state" "$ROOT/delta.backup"
for i in 1 2; do echo "Rule $i." >>"$ROOT/delta/claude/CLAUDE.md"; on delta "$DELTAPROG" sync --quiet; done
rm -r "$ROOT/delta/state" && mv "$ROOT/delta.backup" "$ROOT/delta/state"
echo "Rule 3." >>"$ROOT/delta/claude/CLAUDE.md"
out=$(on delta "$DELTAPROG" sync --quiet); rc=$?
check "a sync with an older state is refused" "$out" eval 'test $rc -ne 0 && has "$out" "restored from an older backup"'
told() { has "$1" PROBLEM && has "$1" "nothing new of this host reaches the exchange" && has "$1" "claude-exchange install --host $SECOND"; }
out=$(on delta "$DELTAPROG" doctor)
check "doctor says that the host is not mirrored" "$out" eval 'told "$out" && lacks "$out" "No problems found"'
out=$(on delta "$DELTAPROG" status)
check "status says it too" "$out" eval 'told "$out" && has "$out" "not written by this host now"'
out=$(echo '{"source":"startup"}' | on delta "$DELTAPROG" hook session-start)
check "and so does the session start" "$out" told "$out"
wait_syncs
out=$(on delta "$NEW/bin/$NATIVE" install --host "$SECOND"); rc=$?
check "the command in the message settles it" "$out" \
	eval 'test $rc -eq 0 && grep -q "Rule 3" "$NEW/hosts/$SECOND/claude/CLAUDE.md" && ! has "$(on delta "$DELTAPROG" status; on delta "$DELTAPROG" doctor)" "nothing new of this host"'
# A Python package that uv, pipx or pip upgrades: its environment on gamma.
if command -v python3 >/dev/null; then
	SITE=$ROOT/gamma/home/tools/claude-exchange/lib/python3.13/site-packages
	GAMMAPROG=$ROOT/gamma/home/.local/share/claude-exchange/claude-exchange
	cp "$REPO/LICENSE" "$RELEASE/LICENSE"
	# upgrade VERSION: puts a new release into the environment.
	upgrade() {
		printf '\n#%s\n' "$1" >>"$RELEASE/$NATIVE"
		echo "$1" >"$RELEASE/VERSION"
		rm -rf "$SITE" "$ROOT/wheels"
		mkdir -p "$SITE" && touch "$SITE/../../../pyvenv.cfg"
		python3 "$REPO/packaging/pypi/build_wheels.py" "$RELEASE" "$ROOT/wheels" >/dev/null &&
			python3 -m zipfile -e "$ROOT/wheels/claude_exchange-$1-py3-none-win_amd64.whl" "$SITE"
	}
	command_of_package() { on gamma env PYTHONPATH="$SITE" PYTHONDONTWRITEBYTECODE=1 python3 -m claude_exchange "$@"; }
	upgrade 7.1.0
	out=$(command_of_package deploy; command_of_package sync); rc=$?
	check "the command of a package deploys, and is the installed program for the rest" "$out" \
		eval 'test $rc -eq 0 && test "$(cat "$NEW/bin/VERSION")" = 7.1.0 && cmp -s "$GAMMAPROG" "$RELEASE/$NATIVE" && lacks "$out" "Put claude-exchange"'
	upgrade 7.2.0
	out=$(on gamma "$GAMMAPROG" sync --quiet; on delta "$DELTAPROG" sync --quiet); rc=$?
	check "after an upgrade of the package one sync brings it to every host" "$out" \
		eval 'test $rc -eq 0 && test -z "$out" && test "$(cat "$NEW/bin/VERSION")" = 7.2.0 && cmp -s "$GAMMAPROG" "$RELEASE/$NATIVE" && cmp -s "$DELTAPROG" "$RELEASE/$NATIVE"'
	upgrade 7.3.0
	echo "half" >"$SITE/claude_exchange/release/claude-exchange-linux-arm64"
	out=$(on gamma "$GAMMAPROG" sync); rc=$?
	check "an upgrade that is not finished stays here, and the sync works" "$out" \
		eval 'test $rc -eq 0 && has "$out" "it is not complete" && has "$out" "Synced $FIRST" && test "$(cat "$NEW/bin/VERSION")" = 7.2.0'
	upgrade 7.3.0
	out=$(command_of_package sync); rc=$?
	check "the next sync puts it on the exchange" "$out" \
		eval 'test $rc -eq 0 && test "$(grep -c "Put claude-exchange 7.3.0" <<<"$out")" -eq 1 && test "$(cat "$NEW/bin/VERSION")" = 7.3.0'
	rm -r "$SITE"
	out=$(on gamma "$GAMMAPROG" sync; on gamma "$GAMMAPROG" status); rc=$?
	check "without the package the host works on" "$out" eval 'test $rc -eq 0 && lacks "$out" "Package on this computer"'
	upgrade 7.4.0
	out=$(command_of_package uninstall; command_of_package status)
	check "after an uninstall the command of the package leaves nothing behind" "$out" \
		eval 'test ! -e "$GAMMAPROG" && test ! -e "$ROOT/gamma/state/package.json" && test "$(cat "$NEW/bin/VERSION")" = 7.3.0'
fi
# A host that an earlier version set up, from a download, from a build of the
# repository or with MCP entries made by hand, and then "uv tool install": the
# package takes the place of all of it.
if command -v python3 >/dev/null && GO=$(command -v "${GO:-go}"); then
	# built VERSION: an unpacked release with a real program for this computer.
	built() {
		local dir=$ROOT/built/$1
		mkdir -p "$dir"
		cp -r "$RELEASE/." "$dir"
		(cd "$REPO" && GOTOOLCHAIN=${GOTOOLCHAIN:-local} CGO_ENABLED=0 "$GO" build -ldflags "-X github.com/Cir0cuit/claude-exchange/internal/core.Version=$1" -o "$dir/$NATIVE" ./cmd/claude-exchange) || exit 1
		echo "$1" >"$dir/VERSION"
	}
	DEVBUILD=8.0.0-dev.202612251900
	for v in 8.0.0 "$DEVBUILD" 8.1.0 8.2.0; do built "$v"; done
	# claude as the real one, for several servers.
	mkdir "$ROOT/claude-stub"
	cat >"$ROOT/claude-stub/claude" <<-'EOF'
	#!/usr/bin/env python3
	import json, os, sys
	path = os.path.expanduser("~/.claude.json")
	root = json.load(open(path)) if os.path.exists(path) else {}
	servers = root.setdefault("mcpServers", {})
	args = [a for a in sys.argv[1:] if a not in ("--scope", "user")]
	if args[:2] == ["mcp", "add-json"]:
	    if args[2] in servers:
	        sys.exit("MCP server %s already exists" % args[2])
	    servers[args[2]] = json.loads(args[3])
	elif args[:2] == ["mcp", "remove"]:
	    del servers[args[2]]
	else:
	    sys.exit("not played: %r" % args)
	json.dump(root, open(path, "w"))
	EOF
	printf '#!/bin/sh\necho "systemctl $*" >>"%s"\ncase $2 in is-enabled) echo enabled ;; esac\n' "$STUBLOG" >"$ROOT/claude-stub/systemctl"
	chmod +x "$ROOT/claude-stub/"*
	# at HOST CMD...: the default places below the home folder of HOST.
	at() {
		local home=$ROOT/$1/home; shift
		(cd "$ROOT" && env -u CLAUDE_CONFIG_DIR -u XDG_CONFIG_HOME -u XDG_STATE_HOME -u XDG_DATA_HOME -u UV_TOOL_DIR -u PIPX_HOME \
			HOME="$home" CLAUDE_EXCHANGE_HOME="$home" PATH="$ROOT/claude-stub:$PATH" "$@")
	}
	# tool HOST VERSION: what uv tool install and uv tool upgrade leave.
	tool() {
		local site=$ROOT/$1/home/.local/share/uv/tools/claude-exchange/lib/python3.13/site-packages
		[ -d "$ROOT/wheels-$2" ] || python3 "$REPO/packaging/pypi/build_wheels.py" "$ROOT/built/$2" "$ROOT/wheels-$2" >/dev/null || exit 1
		rm -rf "$site" && mkdir -p "$site" && touch "$site/../../../pyvenv.cfg" "$site/../../../uv-receipt.toml"
		python3 -m zipfile -e "$ROOT/wheels-$2/claude_exchange-$2-py3-none-win_amd64.whl" "$site"
	}
	uvcommand() { at "$1" env PYTHONPATH="$ROOT/$1/home/.local/share/uv/tools/claude-exchange/lib/python3.13/site-packages" PYTHONDONTWRITEBYTECODE=1 python3 -m claude_exchange "${@:2}"; }
	# oneversion HOST VERSION: everything that starts a program starts the
	# installed one, and that and the exchange have VERSION.
	oneversion() { _=$(differs "$@" 2>&1); }
	differs() {
		local h=$1 home=$ROOT/$1/home p
		p=$home/.local/share/claude-exchange/claude-exchange
		[ "$(at "$h" "$p" version | cut -d' ' -f2)" = "$2" ] || { echo "installed: $(at "$h" "$p" version)"; return 1; }
		[ "$(cat "$ROOT/$h/share/claude-exchange/bin/VERSION")" = "$2" ] || { echo "the exchange has another version"; return 1; }
		cmp -s "$home/.config/claude-exchange/config.json" "$ROOT/$h/config.before" || { echo "the config changed"; return 1; }
		[ "$(ls "$ROOT/$h/share/claude-exchange/hosts")" = "$h" ] || { echo "another host name"; return 1; }
		at "$h" python3 - "$p" <<-'EOF' || return 1
		import glob, json, os, re, sys
		program = sys.argv[1]
		home = os.path.expanduser("~")
		found = [("MCP " + n, d["command"]) for n, d in json.load(open(home + "/.claude.json"))["mcpServers"].items()]
		for event, entries in json.load(open(home + "/.claude/settings.json"))["hooks"].items():
		    found += [("hook " + event, h["command"].split(" ")[0]) for e in entries for h in e["hooks"]]
		for unit in glob.glob(home + "/.config/systemd/user/*.service"):
		    found += [(unit, c) for c in re.findall(r"^Exec\w+=(\S+) sync", open(unit).read(), re.M)]
		wrong = [f for f in found if f[1] != program]
		if wrong or len(found) < 5:
		    sys.exit("not the installed program: %r, of %r" % (wrong, found))
		EOF
		at "$h" "$p" doctor | grep -q "^No problems found" || { at "$h" "$p" doctor; return 1; }
	}
	for h in manual git handmade; do
		mkdir -p "$ROOT/$h/home/.claude" "$ROOT/$h/share"
		OLD=$ROOT/built/8.0.0; was=8.0.0
		[ $h != git ] || { OLD=$ROOT/built/$DEVBUILD; was=$DEVBUILD; }
		out=$(at $h "$OLD/$NATIVE" init --share "$ROOT/$h/share/claude-exchange" --host $h 2>&1); rc=$?
		check "$h: init with $was" "$out" test $rc -eq 0
		if [ $h = handmade ]; then
			printf '{"mcpServers":{"claude-exchange":{"type":"stdio","command":"%s","args":["mcp"]},"exchange2":{"type":"stdio","command":"%s","args":["mcp"],"env":{"MINE":"1"}}}}\n' "$OLD/$NATIVE" "$OLD/$NATIVE" >"$ROOT/$h/home/.claude.json"
		fi
		cp "$ROOT/$h/home/.config/claude-exchange/config.json" "$ROOT/$h/config.before"
		tool $h 8.1.0
		answer=$(uvcommand $h status 2>"$ROOT/$h/stderr"); rc=$?
		check "$h: the first command of the package runs with its version" "$answer$(cat "$ROOT/$h/stderr")" \
			eval 'test $rc -eq 0 && has "$answer" "This host: $h (claude-exchange 8.1.0)." && lacks "$answer" "has replaced" &&
			test "$(grep -c "claude-exchange 8.1.0 has replaced $was on this host" "$ROOT/$h/stderr")" -eq 1'
		check "$h: one version is left, with the same config" "$(differs $h 8.1.0 2>&1)" oneversion $h 8.1.0
		out=$(uvcommand $h status 2>&1 >/dev/null)
		check "$h: the next command has nothing to say about it" "$out" test -z "$out"
		tool $h 8.2.0
		out=$(at $h "$ROOT/$h/home/.local/share/claude-exchange/claude-exchange" sync --quiet 2>&1); rc=$?
		check "$h: after an upgrade the scheduled sync brings the new version" "$out$(differs $h 8.2.0 2>&1)" eval 'test $rc -eq 0 && oneversion $h 8.2.0'
	done
	check "handmade: the entry under another name keeps its variables" "$(cat "$ROOT/handmade/home/.claude.json")" grep -q '"MINE": "1"' "$ROOT/handmade/home/.claude.json"
	# Set up already, and nobody runs a command of the package.
	mkdir -p "$ROOT/silent/home/.claude" "$ROOT/silent/share"
	at silent "$ROOT/built/8.1.0/$NATIVE" init --share "$ROOT/silent/share/claude-exchange" --host silent >/dev/null 2>&1
	cp "$ROOT/silent/home/.config/claude-exchange/config.json" "$ROOT/silent/config.before"
	tool silent 8.2.0
	out=$(at silent "$ROOT/silent/home/.local/share/claude-exchange/claude-exchange" sync 2>&1)
	check "a sync finds a package that nobody ran yet" "$out$(differs silent 8.2.0 2>&1)" eval 'has "$out" "Put claude-exchange 8.2.0 on the exchange" && oneversion silent 8.2.0'
	# The exchange is away.
	tool silent 8.2.0; cp "$ROOT/built/8.1.0/$NATIVE" "$ROOT/silent/home/.local/share/claude-exchange/claude-exchange"
	mv "$ROOT/silent/share" "$ROOT/silent/away"
	out=$(uvcommand silent status 2>&1); rc=$?
	check "without the exchange the command works and says what waits" "$out" \
		eval 'test $rc -eq 0 && has "$out" "claude-exchange 8.2.0 from the package on this computer waits, and 8.1.0 goes on" && has "$out" "This host: silent (claude-exchange 8.1.0)"'
	out=$(uvcommand silent version 2>&1; uvcommand silent hook session-end </dev/null 2>&1; uvcommand silent help status 2>&1)
	check "version, hook and help say nothing about it" "$out" eval 'has "$out" "claude-exchange 8.1.0" && lacks "$out" waits'
	mv "$ROOT/silent/away" "$ROOT/silent/share"
	rm "$ROOT/silent/home/.local/share/uv/tools/claude-exchange/lib/python3.13/site-packages/claude_exchange/release/$NATIVE"
	out=$(uvcommand silent status 2>&1); rc=$?
	check "a package without its program says how to repair it" "$out" \
		eval 'test $rc -ne 0 && has "$out" "is missing. Install it again, with uv: uv tool install --reinstall claude-exchange"'
fi
check "no lock is left on the exchange" "$(ls -A "$NEW/.locks" "$SHARE/.locks" 2>&1)" \
	eval 'test -d "$SHARE/.locks" && test -z "$(ls -A "$SHARE/.locks")$(ls -A "$NEW/.locks")"'
mkdir -p "$SHARE/.locks"
printf 'windows\n4711\n2026-12-19T10:00:00Z\n' >"$SHARE/.locks/bank"
out=$(prog beta remember --name locked --description d --body b); rc=$?
check "a writer names the host that holds the lock" "$out" \
	eval 'test $rc -ne 0 && has "$out" "the host windows is writing to the exchange" && test ! -e "$SHARE/memory/locked.md"'
touch -d '3 minutes ago' "$SHARE/.locks/bank"
out=$(prog beta remember --name locked --description d --body b); rc=$?
check "a lock left behind is taken over" "$out" eval 'test $rc -eq 0 && test -f "$SHARE/memory/locked.md" && test ! -e "$SHARE/.locks/bank"'

echo
if [ "$FAILS" -eq 0 ]; then
	echo "ALL $STEP STEPS PASSED"
else
	echo "$FAILS OF $STEP STEPS FAILED"
	exit 1
fi
