#!/usr/bin/env bash
# Build a release of claude-exchange, or deploy a build to the exchange.
#
#   ./build.sh [VERSION]            build into ./dist (VERSION defaults to 1.4.2-dev.YYYYMMDDHHMM):
#                                   the folder claude-exchange, the same as .tar.gz and .zip,
#                                   and SHA256SUMS
#   ./build.sh deploy SHARE_ROOT    put ./dist/claude-exchange and a source snapshot on the
#                                   exchange in SHARE_ROOT (the folder holding .cx-root)
#
# The archives depend only on the source, the version, the Go toolchain and the
# tar, gzip and zip programs: every file has the time of the commit, or of
# SOURCE_DATE_EPOCH when that is set.
set -euo pipefail
export LC_ALL=C

cd "$(dirname "$(readlink -f "$0")")"

RELEASE=dist/claude-exchange
PROGRAMS=(claude-exchange-linux-amd64 claude-exchange-linux-arm64 claude-exchange-windows-amd64.exe claude-exchangew-windows-amd64.exe)

# A missing document never fails a build.
DOCUMENTS=(README.md docs/INSTALL.md LICENSE)

die() { echo "build.sh: $*" >&2; exit 1; }

find_go() {
    command -v "${GO:-go}" || die "no Go toolchain found: put go (1.27 or newer) on PATH"
}

# source_time prints the time all files of the release get.
source_time() {
    if [[ -n ${SOURCE_DATE_EPOCH:-} ]]; then
        printf '%s\n' "$SOURCE_DATE_EPOCH"
    else
        # Outside a git checkout there is no commit: the time of the build.
        git log -1 --format=%ct 2>/dev/null || date +%s
    fi
}

# program OUTPUT GOOS GOARCH [LDFLAGS] builds one program into the release.
program() {
    GOOS=$2 GOARCH=$3 "$go" build -trimpath -buildvcs=false -ldflags "$ldflags${4:+ $4}" -o "$RELEASE/$1" ./cmd/claude-exchange
}

build() {
    # Not a dotted number, so such a build never counts as newer than a release.
    local version=${1:-1.4.2-dev.$(date +%Y%m%d%H%M)}
    [[ $version =~ ^[A-Za-z0-9._+-]+$ ]] || die "version '$version' may contain only letters, digits and . _ + -"

    local go tool
    go=$(find_go)
    for tool in tar gzip zip sha256sum; do
        command -v "$tool" >/dev/null || die "$tool is not installed; it packs the release"
    done
    # Never download another toolchain; go.mod names the version needed.
    export GOTOOLCHAIN=${GOTOOLCHAIN:-local} CGO_ENABLED=0

    local ldflags="-s -w -X github.com/Cir0cuit/claude-exchange/internal/core.Version=$version"
    rm -rf "$RELEASE"
    rm -f dist/claude-exchange*.tar.gz dist/claude-exchange*.zip dist/SHA256SUMS
    mkdir -p "$RELEASE/skill"

    echo "Building claude-exchange $version with $("$go" version)"
    program claude-exchange-linux-amd64 linux amd64
    program claude-exchange-linux-arm64 linux arm64
    program claude-exchange-windows-amd64.exe windows amd64
    program claude-exchangew-windows-amd64.exe windows amd64 -H=windowsgui
    cp -R skill/claude-exchange "$RELEASE/skill/claude-exchange"
    local doc
    for doc in "${DOCUMENTS[@]}"; do
        if [[ -f $doc ]]; then
            cp "$doc" "$RELEASE/"
        else
            echo "build.sh: warning: $doc is missing, so the release is built without it" >&2
        fi
    done
    # VERSION is written last: a folder without it cannot be deployed, so a
    # build that failed half way never reaches the exchange.
    printf '%s\n' "$version" >"$RELEASE/VERSION"

    pack "$version"
    ls -l "$RELEASE" dist
}

# pack makes the archives from the release folder.
pack() {
    local time name=claude-exchange-$1
    time=$(source_time)
    find "$RELEASE" -type d -exec chmod 755 {} +
    find "$RELEASE" -type f -exec chmod 644 {} +
    chmod 755 "${PROGRAMS[@]/#/$RELEASE/}"
    find "$RELEASE" -exec touch -d "@$time" {} +

    tar -C dist --sort=name --format=ustar --owner=0 --group=0 --numeric-owner -cf - claude-exchange |
        gzip -9n >"dist/$name.tar.gz"
    # zip stores local times without a zone.
    (cd dist && find claude-exchange | sort | TZ=UTC zip -X -9 -q -@ "$name.zip")
    # The same files under a name that is the same for every version.
    cp "dist/$name.tar.gz" dist/claude-exchange.tar.gz
    cp "dist/$name.zip" dist/claude-exchange.zip
    (cd dist && sha256sum claude-exchange*.tar.gz claude-exchange*.zip >SHA256SUMS)
}

# replace_dir copies directory $1 to $2, staging it next to $2 first so a
# failed copy leaves the previous version in place. Every user and OS can
# change the copy (an NTFS partition can be mounted with per-file unix modes).
replace_dir() {
    local src=$1 dst=$2 stage="$2.new.$$"
    rm -rf "$stage"
    cp -R "$src" "$stage"
    chmod -R a+rwX "$stage" 2>/dev/null || true
    rm -rf "$dst"
    mv "$stage" "$dst"
}

# native names the program of the release that runs on this computer.
native() {
    case $(uname -s)/$(uname -m) in
    Linux/x86_64) echo claude-exchange-linux-amd64 ;;
    Linux/aarch64) echo claude-exchange-linux-arm64 ;;
    MINGW*/x86_64 | MSYS*/x86_64) echo claude-exchange-windows-amd64.exe ;;
    *) die "claude-exchange is not built for this computer ($(uname -s)/$(uname -m)); deploy from another one" ;;
    esac
}

deploy() {
    local share=${1:-} program
    [[ -n $share ]] || die "usage: ./build.sh deploy SHARE_ROOT"
    [[ -f $share/.cx-root ]] || die "$share has no .cx-root file, so it is not a share root; refusing to deploy there"
    share=$(cd "$share" && pwd)
    [[ -f $RELEASE/VERSION ]] || die "$RELEASE/VERSION is missing: run ./build.sh first"
    program=$RELEASE/$(native)

    snap=$(mktemp -d)
    trap 'rm -rf "$snap"' EXIT
    mkdir "$snap/src"
    cp -R go.mod cmd internal skill test build.sh "$snap/src/"
    local doc
    for doc in docs README.md LICENSE; do
        [[ ! -e $doc ]] || cp -R "$doc" "$snap/src/"
    done
    replace_dir "$snap/src" "$share/src"
    echo "source:    $share/src"

    # Everything else, with bin/VERSION last (internal/install/deploy.go).
    CLAUDE_EXCHANGE_SHARE=$share "$program" deploy
}

case ${1:-} in
deploy) deploy "${2:-}" ;;
-h | --help | help) sed -n '2,13p' "$0" | sed 's/^# \{0,1\}//' ;;
*) build "${1:-}" ;;
esac
