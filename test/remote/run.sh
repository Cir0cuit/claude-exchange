#!/usr/bin/env bash
# Tests the server exchange against real SSH servers: rootless podman
# containers with busybox tools and sshd. Four kinds of server: with rsync,
# without rsync, without SFTP (the old protocol of scp), and with fish as the
# login shell. Each gets the tests of internal/remote; the first two also run
# story.sh, the whole program with several computers. Nothing is read from or written to ~/.ssh, and no real server is
# touched. Containers, image and keys are removed at the end.
#
# Usage: test/remote/run.sh [VARIANT...]     rsync scp oldscp fish (default: all)
# V=1 shows the whole log of every variant.
# Needs podman, the Go toolchain (on PATH or in $GO) and the OpenSSH client;
# the first run downloads the Alpine image.
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../.." && pwd)
GO=${GO:-go}
ID=claude-exchange-remote-test-$$
BASE=docker.io/library/alpine:latest
TMP=$(mktemp -d "${TMPDIR:-/tmp}/claude-exchange-remote.XXXXXX")
VARIANTS=("$@")
[ $# -gt 0 ] || VARIANTS=(rsync scp oldscp fish)

had_base=0
podman image exists "$BASE" && had_base=1

cleanup() {
	local v
	for v in rsync scp oldscp fish; do
		podman rm -f -t 0 "$ID-$v" >/dev/null 2>&1 || true
	done
	podman rmi -f "$ID" >/dev/null 2>&1 || true
	[ "$had_base" = 1 ] || podman rmi "$BASE" >/dev/null 2>&1 || true
	rm -rf "$TMP"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

echo "building the programs and the image"
(cd "$REPO" && "$GO" test -c -o "$TMP/remote.test" ./internal/remote)
# release NAME VERSION: an unpacked release with a real program for this
# computer only.
release() {
	local dir=$TMP/releases/$1 p
	mkdir -p "$dir/skill"
	for p in claude-exchange-linux-amd64 claude-exchange-linux-arm64 claude-exchange-windows-amd64.exe claude-exchangew-windows-amd64.exe; do echo "$p $2" >"$dir/$p"; done
	rm "$dir/claude-exchange-linux-$("$GO" env GOARCH)"
	(cd "$REPO" && CGO_ENABLED=0 "$GO" build -ldflags "-X github.com/Cir0cuit/claude-exchange/internal/core.Version=$2" \
		-o "$dir/claude-exchange-linux-$("$GO" env GOARCH)" ./cmd/claude-exchange)
	cp -R "$REPO/skill/claude-exchange" "$dir/skill/"
	echo "$2" >"$dir/VERSION"
}
release old 9.1.0
release new 9.2.0
mkdir "$TMP/image" "$TMP/ssh files"
for k in key wrong_key; do ssh-keygen -q -t ed25519 -N '' -C test -f "$TMP/ssh files/$k"; done
ssh-keygen -q -t ed25519 -N '' -C test -f "$TMP/image/host_key"
cp "$TMP/ssh files/key.pub" "$TMP/image/authorized_keys"
cp "$HERE/Containerfile" "$HERE/start.sh" "$TMP/image/"
podman build -q -t "$ID" "$TMP/image" >/dev/null

# start VARIANT ARGS...: runs a server and writes an ssh config for it.
start() {
	local v=$1 port conf
	shift
	podman run -d --name "$ID-$v" -p 127.0.0.1::22 "$ID" "$@" >/dev/null
	port=$(podman port "$ID-$v" 22/tcp)
	port=${port##*:}
	conf="$TMP/ssh files/$v"
	mkdir "$conf"
	echo "[127.0.0.1]:$port $(cut -d' ' -f1,2 "$TMP/image/host_key.pub")" >"$conf/known_hosts"
	: >"$conf/no_known_hosts"
	cat >"$conf/config" <<-CONFIG
		Host nas-unknown
		    UserKnownHostsFile "$conf/no_known_hosts"
		Host nas-wrongkey
		    IdentityFile "$TMP/ssh files/wrong_key"
		Host nas-down
		    Port 1
		Host nas* !nas-wrongkey
		    IdentityFile "$TMP/ssh files/key"
		Host nas*
		    HostName 127.0.0.1
		    Port $port
		    User alex
		    IdentitiesOnly yes
		    IdentityAgent none
		    UserKnownHostsFile "$conf/known_hosts"
		    GlobalKnownHostsFile /dev/null
	CONFIG
	local i
	for i in $(seq 50); do
		ssh -F "$conf/config" -o BatchMode=yes nas true 2>/dev/null && return
		sleep 0.2
	done
	podman logs "$ID-$v" >&2
	echo "the server $v does not answer" >&2
	return 1
}

test_variant() {
	local v=$1 path='claude-exchange' methods=scp break=yes args=() story=0
	case $v in
	rsync) methods=rsync ;;
	scp) args=(norsync) ;;
	oldscp) args=(norsync nosftp) ;;
	# A path with a space, which the login shell sees with scp -O. Broken
	# transfers are the same as in oldscp.
	fish) args=(nosftp fish) methods='rsync scp' path='my files/claude exchange' break=no ;;
	*) echo "unknown variant $v" >&2; return 2 ;;
	esac
	start "$v" "${args[@]}"
	case $v in rsync | scp)
		mkdir "$TMP/story-$v"
		"$HERE/story.sh" "$v" "$TMP/ssh files/$v/config" "$TMP/releases" "$TMP/story-$v" >"$TMP/$v.story" 2>&1 &
		story=$!
		;;
	esac
	local failed=0
	unit() {
		(cd "$REPO/internal/remote" && CLAUDE_EXCHANGE_SSH_CONFIG="$TMP/ssh files/$v/config" CLAUDE_EXCHANGE_REMOTE_TEST="$path" CLAUDE_EXCHANGE_REMOTE_TEST_METHODS="$methods" \
			TMPDIR="$TMP" "$TMP/remote.test" -test.run "^TestRealServer\$/./$1" -test.v -test.timeout 5m) >>"$TMP/$v.log" 2>&1 || failed=1
	}
	unit '^(errors|sync)$'
	if [ $story != 0 ]; then
		wait $story || failed=1
		cat "$TMP/$v.story" >>"$TMP/$v.log"
	fi
	# It kills every transfer on the server, so nothing else may run there.
	[ $break = no ] || unit '^interrupted$'
	return $failed
}

# Two servers at a time.
failed=0
for ((i = 0; i < ${#VARIANTS[@]}; i += 2)); do
	pids=() names=("${VARIANTS[@]:i:2}")
	for v in "${names[@]}"; do
		test_variant "$v" &
		pids+=($!)
	done
	for k in "${!names[@]}"; do
		if wait "${pids[$k]}"; then
			echo "PASS ${names[$k]}"
			if [ "${V:-0}" = 1 ]; then sed 's/^/     /' "$TMP/${names[$k]}.log"; fi
		else
			echo "FAIL ${names[$k]}"
			sed 's/^/     /' "$TMP/${names[$k]}.log"
			failed=1
		fi
		podman rm -f -t 0 "$ID-${names[$k]}" >/dev/null 2>&1 || true
	done
done
exit $failed
