"""Packs a doener configuration and the files with keys that it names, for vm.sh.

The tar on stdout has the files and setup.sh, which puts links to them where they
are expected, and creates the library directories, empty.
"""

import io
import os
import re
import shlex
import sys
import tarfile
import tomllib

path = os.path.abspath(sys.argv[1])
with open(path, encoding="utf-8") as f:
    text = f.read()
config = tomllib.loads(text)

# The machine has no NVIDIA card, so it encodes with the defaults.
if config.get("encode", {}).get("encoder", "").startswith("nvenc"):
    lines, section = [], ""
    for line in text.splitlines():
        if m := re.match(r"\s*\[(.+?)\]", line):
            section = m[1].strip()
        if section != "encode" or not re.match(r"\s*(encoder\w*|quality_\w+)\s*=", line):
            lines.append(line)
    text = "\n".join(lines) + "\n"
    print("encoding on the CPU instead of with NVENC", file=sys.stderr)

out = tarfile.open(fileobj=sys.stdout.buffer, mode="w|")


def add(name, data):
    info = tarfile.TarInfo(name)
    info.size, info.mode = len(data), 0o600
    out.addfile(info, io.BytesIO(data))


setup = ["set -eu", "cd /run/doener-vm"]


def make_dir(directory):
    d = shlex.quote(directory)
    setup.append(f'mkdir -p {d} 2>/dev/null || {{ sudo mkdir -p {d} && sudo chown "$USER" {d}; }}')


def link(name, target):
    make_dir(os.path.dirname(target))
    setup.append(f"ln -sfn /run/doener-vm/{name} {shlex.quote(target)}")


add("config.toml", text.encode())
link("config.toml", os.path.expanduser("~/.config/doener/config.toml"))
n = 0
for section in config.values():
    for key, value in section.items() if isinstance(section, dict) else ():
        if key.endswith("_file") and value:
            target = os.path.expanduser(value)
            with open(target, "rb") as f:
                add(f"key{n}", f.read())
            link(f"key{n}", target)
            n += 1
# doener registers MakeMKV, which writes the key to its settings.
setup.append("mkdir MakeMKV")
link("MakeMKV", os.path.expanduser("~/.MakeMKV"))

library = config.get("library", {})
for kind in ("movies", "shows", "music"):
    make_dir(os.path.expanduser(library.get(kind, f"~/doener/{kind}")))
if books := library.get("audiobooks"):
    make_dir(os.path.expanduser(books))
if original := config.get("encode", {}).get("original_dir"):
    make_dir(os.path.expanduser(original))
add("setup.sh", ("\n".join(setup) + "\n").encode())
out.close()
