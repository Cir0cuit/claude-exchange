#!/usr/bin/env bash
# Tests upgrades with the real uv on Linux and Windows (Git Bash): a host that an
# earlier package set up gets the new version from one command, or from a sync
# alone, after "uv tool upgrade". The packages come from a folder.
#
# It installs into the real places of the user: only for a runner of GitHub or a
# container that is thrown away. Needs Go, Python and, for uv, the internet.
set -euo pipefail

[ "${GITHUB_ACTIONS:-}" = true ] || {
	echo "test/upgrade/run.sh changes the home folder; it runs only where GITHUB_ACTIONS is true" >&2
	exit 2
}
REPO=$(cd "$(dirname "$0")/../.." && pwd)
TEMP_DIR=${RUNNER_TEMP:-/tmp}
[ "${OS:-}" != Windows_NT ] || TEMP_DIR=$(cygpath -u "$TEMP_DIR")
WORK=$(mktemp -d "$TEMP_DIR/upgrade.XXXXXX")
EXE='' SCRIPTS=bin
CONFIG=$HOME/.config/claude-exchange STATE=$HOME/.local/state/claude-exchange PROGRAMS=$HOME/.local/share/claude-exchange
if [ "${OS:-}" = Windows_NT ]; then
	EXE=.exe SCRIPTS=Scripts
	REPO=$(cygpath -m "$REPO") WORK=$(cygpath -m "$WORK")
	CONFIG=$(cygpath -m "$APPDATA")/claude-exchange PROGRAMS=$(cygpath -m "$LOCALAPPDATA")/claude-exchange
	STATE=$PROGRAMS/state
fi
INSTALLED=$PROGRAMS/claude-exchange$EXE
EXCHANGE=$WORK/exchange
PLATFORM=$(go env GOOS)-$(go env GOARCH)

say() { printf '\n== %s\n' "$*"; }
# What helps to understand a failure on a computer that nobody can look at.
explain() {
	local rc=$?
	[ $rc -ne 0 ] || return 0
	set +e
	say "FAILED with $rc; the state of this host"
	echo "exchange: $(cat "$EXCHANGE/bin/VERSION" 2>&1)"
	"$INSTALLED" version
	"$INSTALLED" status
	"$INSTALLED" doctor
	uv tool dir
	uv tool list --show-paths
	command -v claude-exchange
	cat "$CONFIG/config.json" "$STATE/package.json" "$HOME/.claude.json" "$HOME/.claude/settings.json"
	if [ -n "$EXE" ]; then
		local dir
		dir=$(cygpath -m "$(uv tool dir)")/claude-exchange
		while [ "$dir" != "$(dirname "$dir")" ]; do
			MSYS_NO_PATHCONV=1 icacls "$dir"
			dir=$(dirname "$dir")
		done
	fi
	exit $rc
}
trap explain EXIT

# wheel VERSION: a package with a real program for this computer only.
wheel() {
	local dir=$WORK/release-$1 name
	mkdir -p "$dir/skill"
	for name in claude-exchange-linux-amd64 claude-exchange-linux-arm64 claude-exchange-windows-amd64.exe claude-exchangew-windows-amd64.exe; do
		echo "$name $1" >"$dir/$name"
	done
	rm "$dir/claude-exchange-$PLATFORM$EXE"
	(cd "$REPO" && CGO_ENABLED=0 go build -ldflags "-X github.com/Cir0cuit/claude-exchange/internal/core.Version=$1" -o "$dir/claude-exchange-$PLATFORM$EXE" ./cmd/claude-exchange)
	[ -z "$EXE" ] || cp "$dir/claude-exchange-$PLATFORM$EXE" "$dir/claude-exchangew-$PLATFORM$EXE"
	cp -R "$REPO/skill/claude-exchange" "$dir/skill/"
	cp "$REPO/LICENSE" "$dir/"
	echo "$1" >"$dir/VERSION"
	"$PYTHON" "$REPO/packaging/pypi/build_wheels.py" "$dir" "$WORK/index-$1" >/dev/null
}
# has VERSION: the installed program, the exchange and the settings around them.
has() {
	local got
	got=$("$INSTALLED" version | cut -d' ' -f2)
	echo "installed: $got, exchange: $(cat "$EXCHANGE/bin/VERSION"), expected: $1"
	[ "$got" = "$1" ]
	[ "$(cat "$EXCHANGE/bin/VERSION")" = "$1" ]
	cmp "$CONFIG/config.json" "$WORK/config.before"
	"$INSTALLED" doctor | tee "$WORK/doctor"
	grep -q '^No problems found' "$WORK/doctor"
}
upgrade() { uv tool upgrade --no-index --find-links "$WORK/index-$1" claude-exchange; }

say "Two later releases and an earlier one, uv, and a stand-in for claude"
for PYTHON in python python3; do "$PYTHON" -c '' 2>/dev/null && break; done
for v in 9.1.0 9.2.0 9.3.0; do wheel "$v"; done
"$PYTHON" -m venv "$WORK/venv"
"$WORK/venv/$SCRIPTS/python$EXE" -m pip install --quiet uv==0.14.0
mkdir "$WORK/bin"
cp "$WORK/venv/$SCRIPTS/uv$EXE" "$WORK/bin/"
(cd "$REPO" && go build -o "$WORK/bin/claude$EXE" ./test/upgrade/claude)
if [ -n "$EXE" ]; then BIN=$(cygpath -u "$WORK/bin"); else BIN=$WORK/bin; fi
export PATH="$BIN:$PATH"
TOOLBIN=$(uv tool dir --bin)
[ -z "$EXE" ] || TOOLBIN=$(cygpath -u "$TOOLBIN")
export PATH="$TOOLBIN:$PATH"

say "uv tool install 9.1.0, and init"
uv tool install --no-index --find-links "$WORK/index-9.1.0" claude-exchange
mkdir -p "$HOME/.claude"
claude-exchange init --share "$EXCHANGE" --host runner --no-scheduler
cp "$CONFIG/config.json" "$WORK/config.before"
has 9.1.0

say "uv tool upgrade to 9.2.0, and one command"
upgrade 9.2.0
claude-exchange status >"$WORK/status" 2>"$WORK/stderr"
cat "$WORK/stderr" "$WORK/status"
grep -q '^This host: runner (claude-exchange 9.2.0)' "$WORK/status"
grep -q '^claude-exchange 9.2.0 has replaced 9.1.0 on this host' "$WORK/stderr"
has 9.2.0

say "uv tool upgrade to 9.3.0, and only the sync of the installed program"
rm "$STATE/package.json" # as if no command of the package ever ran
upgrade 9.3.0
"$INSTALLED" sync
has 9.3.0

say "PASSED"
