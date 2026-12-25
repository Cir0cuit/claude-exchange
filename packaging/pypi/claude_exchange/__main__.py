"""Starts claude-exchange.

init, install, deploy and uninstall run the program of this package, because they need the release files beside it.
Everything else runs the installed program when there is one: the exchange keeps that one up to date.
"""
import os
import platform
import stat
import subprocess
import sys

RELEASE = os.path.join(os.path.dirname(os.path.abspath(__file__)), "release")
SETUP = {"init", "install", "deploy", "uninstall"}
ARCH = {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}


def packaged():
    system, arch = platform.system().lower(), ARCH.get(platform.machine().lower(), platform.machine())
    path = os.path.join(RELEASE, "claude-exchange-%s-%s%s" % (system, arch, ".exe" if system == "windows" else ""))
    if not os.path.isfile(path):
        sys.exit("claude-exchange has no program for %s on %s; it runs on Linux (x86-64, ARM64) and Windows (x86-64)" % (platform.system(), platform.machine()))
    if os.name != "nt" and not os.access(path, os.X_OK):
        os.chmod(path, os.stat(path).st_mode | stat.S_IXUSR | stat.S_IXGRP | stat.S_IXOTH)
    return path


def installed():
    home = os.environ.get("CLAUDE_EXCHANGE_HOME")
    if os.name == "nt":
        base = os.path.join(home, "AppData", "Local") if home else os.environ.get("LOCALAPPDATA", "")
        return os.path.join(base, "claude-exchange", "claude-exchange.exe")
    return os.path.join(home or os.path.expanduser("~"), ".local", "share", "claude-exchange", "claude-exchange")


def main():
    args = sys.argv[1:]
    program = installed()
    if not args or args[0] in SETUP or not os.path.isfile(program):
        program = packaged()
    if os.name != "nt":
        os.execv(program, [program] + args)
    try:
        sys.exit(subprocess.call([program] + args))
    except KeyboardInterrupt:
        sys.exit(130)


if __name__ == "__main__":
    main()
