"""Starts claude-exchange.

The program of this package decides what to do: init, install, deploy and uninstall it runs itself, because they need the
release files beside it. For everything else it starts the installed program when there is one: the exchange keeps that
one up to date. It also remembers this package, so that a sync finds the release of a later upgrade.
"""
import os
import platform
import stat
import subprocess
import sys

RELEASE = os.path.join(os.path.dirname(os.path.abspath(__file__)), "release")
ARCH = {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}


def packaged():
    system, arch = platform.system().lower(), ARCH.get(platform.machine().lower(), platform.machine())
    path = os.path.join(RELEASE, "claude-exchange-%s-%s%s" % (system, arch, ".exe" if system == "windows" else ""))
    if not os.path.isfile(path) and (system, arch) in (("linux", "amd64"), ("linux", "arm64"), ("windows", "amd64")):
        sys.exit("The package claude-exchange is not complete: %s is missing. Install it again, with uv: uv tool install --reinstall claude-exchange" % path)
    if not os.path.isfile(path):
        sys.exit("claude-exchange has no program for %s on %s; it runs on Linux (x86-64, ARM64) and Windows (x86-64)" % (platform.system(), platform.machine()))
    if os.name != "nt" and not os.access(path, os.X_OK):
        os.chmod(path, os.stat(path).st_mode | stat.S_IXUSR | stat.S_IXGRP | stat.S_IXOTH)
    return path


def main():
    command = [packaged()] + sys.argv[1:]
    if os.name != "nt":
        os.execv(command[0], command)
    try:
        sys.exit(subprocess.call(command))
    except KeyboardInterrupt:
        sys.exit(130)


if __name__ == "__main__":
    main()
