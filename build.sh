#!/usr/bin/env bash
# Build cx for Linux and Windows, or deploy a build to the exchange.
#
#   ./build.sh [VERSION]            build into ./dist (VERSION defaults to 1.4.0-dev.YYYYMMDDHHMM)
#   ./build.sh deploy SHARE_ROOT    copy ./dist, the skill, the docs and a source
#                                   snapshot to SHARE_ROOT (the folder holding .cx-root)
set -euo pipefail

cd "$(dirname "$(readlink -f "$0")")"

die() { echo "build.sh: $*" >&2; exit 1; }

find_go() {
    command -v "${GO:-go}" || die "no Go toolchain found: put go (1.27 or newer) on PATH"
}

build() {
    # Not a dotted number, so such a build never counts as newer than a release.
    local version=${1:-1.4.0-dev.$(date +%Y%m%d%H%M)}
    [[ $version =~ ^[A-Za-z0-9._+-]+$ ]] || die "version '$version' may contain only letters, digits and . _ + -"

    local go
    go=$(find_go)
    # Never download another toolchain; go.mod names the version needed.
    export GOTOOLCHAIN=${GOTOOLCHAIN:-local} CGO_ENABLED=0

    local ldflags="-s -w -X github.com/Cir0cuit/claude-exchange/internal/core.Version=$version"
    mkdir -p dist
    rm -f dist/cx-linux-amd64 dist/cx-windows-amd64.exe dist/cxw-windows-amd64.exe dist/VERSION

    echo "Building cx $version with $("$go" version)"
    GOOS=linux GOARCH=amd64 "$go" build -trimpath -ldflags "$ldflags" -o dist/cx-linux-amd64 ./cmd/cx
    GOOS=windows GOARCH=amd64 "$go" build -trimpath -ldflags "$ldflags" -o dist/cx-windows-amd64.exe ./cmd/cx
    GOOS=windows GOARCH=amd64 "$go" build -trimpath -ldflags "$ldflags -H=windowsgui" -o dist/cxw-windows-amd64.exe ./cmd/cx
    # VERSION is written last: deploy refuses a dist without it, so a build
    # that failed half way cannot be deployed.
    printf '%s\n' "$version" >dist/VERSION

    ls -l dist
}

# share_perms makes everything below $1 manageable by every user and OS
# (the share is NTFS mounted with per-file unix modes). Best effort.
share_perms() {
    chmod -R a+rwX "$1" 2>/dev/null || true
}

# replace_dir copies directory $1 to $2, staging it next to $2 first so a
# failed copy leaves the previous version in place.
replace_dir() {
    local src=$1 dst=$2 stage="$2.new.$$"
    rm -rf "$stage"
    cp -R "$src" "$stage"
    share_perms "$stage"
    rm -rf "$dst"
    mv "$stage" "$dst"
}

# put_file copies $1 to $2 through a temp file and a rename, so a binary that
# is running from the share is replaced, not overwritten in place.
put_file() {
    local src=$1 dst=$2 tmp
    tmp="$(dirname "$2")/.$(basename "$2").$$.tmp"
    cp "$src" "$tmp"
    chmod a+rw "$tmp" 2>/dev/null || true
    [[ -x $src ]] && chmod a+x "$tmp" 2>/dev/null || true
    mv -f "$tmp" "$dst"
}

deploy() {
    local share=${1:-}
    [[ -n $share ]] || die "usage: ./build.sh deploy SHARE_ROOT"
    [[ -f $share/.cx-root ]] || die "$share has no .cx-root file, so it is not a share root; refusing to deploy there"
    share=$(cd "$share" && pwd)

    local f
    for f in cx-linux-amd64 cx-windows-amd64.exe cxw-windows-amd64.exe VERSION; do
        [[ -f dist/$f ]] || die "dist/$f is missing: run ./build.sh first"
    done
    [[ -f skill/exchange/SKILL.md ]] || die "skill/exchange/SKILL.md is missing"

    mkdir -p "$share/bin" "$share/skill"
    share_perms "$share/bin"
    share_perms "$share/skill"
    for f in cx-linux-amd64 cx-windows-amd64.exe cxw-windows-amd64.exe; do
        put_file "dist/$f" "$share/bin/$f"
    done
    echo "bin:     $share/bin"

    put_file docs/INSTALL.md "$share/INSTALL.md"
    put_file docs/README.md "$share/README.md"
    echo "docs:    $share/INSTALL.md, $share/README.md"

    snap=$(mktemp -d)
    trap 'rm -rf "$snap"' EXIT
    mkdir "$snap/src"
    cp -R go.mod cmd internal skill docs build.sh LICENSE "$snap/src/"
    replace_dir "$snap/src" "$share/src"
    echo "source:  $share/src"

    # skill/VERSION names the version the skill on the share belongs to.
    # It is written before the skill: from here until bin/VERSION says the
    # same, no host takes the skill, so none gets the new skill with the old
    # program, also when the deploy stops in between.
    put_file dist/VERSION "$share/skill/VERSION"
    replace_dir skill/exchange "$share/skill/exchange"
    echo "skill:   $share/skill/exchange"

    # bin/VERSION goes last. The other hosts update themselves when it
    # changes, so the binaries and the skill of that version must already
    # be in place. A deploy that fails before this line leaves the old
    # bin/VERSION: nobody updates the program to a half copy, and nobody
    # takes the skill, because skill/VERSION no longer matches.
    put_file dist/VERSION "$share/bin/VERSION"
    echo "version: $(cat dist/VERSION)"
}

case ${1:-} in
deploy) deploy "${2:-}" ;;
-h | --help | help) sed -n '2,6p' "$0" | sed 's/^# \{0,1\}//' ;;
*) build "${1:-}" ;;
esac
