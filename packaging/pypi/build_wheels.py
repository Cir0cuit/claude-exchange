#!/usr/bin/env python3
"""Packs an unpacked release into one wheel per platform for PyPI. Needs only Python.

    python3 packaging/pypi/build_wheels.py RELEASE_DIR OUT_DIR

Every wheel holds the whole release, because `init` and `deploy` put the programs of all platforms onto the exchange.
"""
import base64
import hashlib
import os
import re
import sys
import zipfile

HERE = os.path.dirname(os.path.abspath(__file__))
NAME = "claude_exchange"
TAGS = [
    ["manylinux_2_17_x86_64", "musllinux_1_1_x86_64"],
    ["manylinux_2_17_aarch64", "musllinux_1_1_aarch64"],
    ["win_amd64"],
]
METADATA = """Metadata-Version: 2.4
Name: claude-exchange
Version: {version}
Summary: Connects the Claude Code installs on all your computers and operating systems: MCP server, skill and command line
License-Expression: MIT
License-File: LICENSE
Author: Cir0cuit
Keywords: claude,claude-code,mcp,mcp-server,model-context-protocol,ai-assistant,skill,sync,rsync,ssh,nas,multiboot
Classifier: Development Status :: 5 - Production/Stable
Classifier: Environment :: Console
Classifier: Intended Audience :: Developers
Classifier: Operating System :: Microsoft :: Windows
Classifier: Operating System :: POSIX :: Linux
Classifier: Programming Language :: Go
Classifier: Programming Language :: Python :: 3
Classifier: Topic :: Software Development
Project-URL: Homepage, https://cir0cuit.dev/claude-exchange
Project-URL: Source, https://github.com/Cir0cuit/claude-exchange
Project-URL: Documentation, https://github.com/Cir0cuit/claude-exchange/tree/main/docs
Project-URL: Issues, https://github.com/Cir0cuit/claude-exchange/issues
Project-URL: Releases, https://github.com/Cir0cuit/claude-exchange/releases
Requires-Python: >=3.8
Description-Content-Type: text/markdown

"""


def files_below(folder, prefix):
    for base, dirs, names in os.walk(folder):
        dirs[:] = sorted(d for d in dirs if d != "__pycache__")
        for name in sorted(names):
            path = os.path.join(base, name)
            with open(path, "rb") as f:
                yield prefix + "/" + os.path.relpath(path, folder).replace(os.sep, "/"), f.read()


def main():
    if len(sys.argv) != 3:
        sys.exit(__doc__)
    release, out = sys.argv[1:]

    def read(name):
        with open(os.path.join(release, name), encoding="utf-8") as f:
            return f.read()

    version = read("VERSION").strip()
    if not re.fullmatch(r"\d+(\.\d+)+", version):
        sys.exit("%r is not the version of a release" % version)
    content = dict(files_below(os.path.join(HERE, NAME), NAME))
    content.update(files_below(release, NAME + "/release"))
    for program in ("linux-amd64", "linux-arm64", "windows-amd64.exe"):
        if NAME + "/release/claude-exchange-" + program not in content:
            sys.exit("the release has no program for " + program)
    # The README of the repository, not the one of the release: PyPI shows it.
    readme = os.path.join(HERE, "..", "..", "README.md")
    with open(readme, encoding="utf-8") as f:
        metadata = METADATA.format(version=version) + f.read()
    os.makedirs(out, exist_ok=True)
    info = "%s-%s.dist-info" % (NAME, version)
    for tags in TAGS:
        parts = dict(content)
        parts[info + "/METADATA"] = metadata.encode()
        parts[info + "/WHEEL"] = ("Wheel-Version: 1.0\nGenerator: claude-exchange build_wheels.py\nRoot-Is-Purelib: false\n" + "".join("Tag: py3-none-%s\n" % t for t in tags)).encode()
        parts[info + "/entry_points.txt"] = b"[console_scripts]\nclaude-exchange = claude_exchange.__main__:main\n"
        parts[info + "/licenses/LICENSE"] = read("LICENSE").encode()
        record = ""
        for name, data in parts.items():
            digest = base64.urlsafe_b64encode(hashlib.sha256(data).digest()).rstrip(b"=").decode()
            record += "%s,sha256=%s,%d\n" % (name, digest, len(data))
        parts[info + "/RECORD"] = (record + info + "/RECORD,,\n").encode()
        path = os.path.join(out, "%s-%s-py3-none-%s.whl" % (NAME, version, ".".join(tags)))
        with zipfile.ZipFile(path, "w", zipfile.ZIP_DEFLATED, compresslevel=9) as wheel:
            for name, data in parts.items():
                entry = zipfile.ZipInfo(name, (2020, 1, 1, 0, 0, 0))  # the same input gives the same file
                entry.create_system = 3
                entry.compress_type = zipfile.ZIP_DEFLATED
                program = name.startswith(NAME + "/release/claude-exchange-linux-")
                entry.external_attr = (0o100755 if program else 0o100644) << 16
                wheel.writestr(entry, data)
        print(path)


if __name__ == "__main__":
    main()
