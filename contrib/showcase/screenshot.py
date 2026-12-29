#!/usr/bin/env python3
"""Takes the screenshot for the README: screenshot.py [screenshot.png]

Works like showcase.py, see there: "doener run" on the left is played by
actors.py, what is typed on the right is the real doener. Needs the same tools,
except tree.
"""

import argparse
import json
import pathlib
import subprocess
import sys
import tempfile
import time

import art
from showcase import CORNER, HERE, Stage, terminal, tool

MARGIN = 44
WINDOW = (MARGIN, MARGIN, 2140, 1126)  # x, y, width, height; just enough for all lines
FILM, SHOW = "THE_CARTOGRAPHER", "SALTMARSH_LANE_S1_D2"

# Discs of the evening before
EARLIER = [
    ("261228-2017", "THE_LAST_SKEWER", "video", {"type": "movie", "title": "The Last Skewer", "year": 2019, "items": {"0": {"role": "main"}}}),
    ("261228-2049", "audio CD, 8 tracks", "music", {"type": "music", "title": "Slow Tide", "year": 2008, "items": {}, "album": {"artist": "Paper Lanterns", "disc": 1, "discs": 1, "tracks": 8}}),
    ("261228-2103", "SALTMARSH_LANE_S1_D1", "video", {"type": "tv", "title": "Saltmarsh Lane", "year": 2014, "season": 1, "items": {str(i): {"role": "episode", "episodes": [i + 1]} for i in range(4)}}),
]


def prepare(s):
    for id, label, kind, identity in EARLIER:
        when = f"20{id[:2]}-{id[2:4]}-{id[4:6]}T{id[7:9]}:{id[9:]}:00+01:00"
        (s.home / f".local/state/doener/jobs/{id}.json").write_text(json.dumps({
            "id": id, "kind": kind, "state": "prepared", "created": when, "updated": when, "drive": "/dev/sr0", "label": label,
            "fingerprint": f"showcase:{id}", "dir": f"staging/{id}", "decision": {}, "identity": identity}))


def play(s):
    job = lambda label: next((j for j in s.jobs() if j["label"] == label), {})
    ripped = lambda percent: lambda: job(SHOW).get("progress", "").startswith(f"ripping {percent}%")

    s.tmux("set", "-g", "status", "off")
    s.tmux("set", "-p", "@name", "doener run")
    s.tmux("split-window", "-h", "-l", "50%", "-c", str(s.home))
    s.tmux("set", "-p", "@name", "you")
    time.sleep(1)
    s.tmux("send-keys", "-t", "1", "doener run", "Enter")
    time.sleep(1.5)

    s.insert(0)
    s.fast_forward(100, lambda: job(FILM).get("state") == "needs-input")
    time.sleep(2)
    s.insert(1)
    s.fast_forward(40, ripped(10))
    s.type("doener status")
    time.sleep(1.5)
    s.type("doener answer")
    time.sleep(3)
    s.type("1")
    time.sleep(2.5)
    s.fast_forward(60, ripped(50))
    time.sleep(1)
    s.type("doener status")
    time.sleep(2)


def shoot(s, out):
    x, y, w, h = WINDOW
    art.render(art.frame(w + 2 * x, h + 2 * y, x, y, w, h, CORNER), s.dir / "frame.png")
    art.render(art.svg(w, h, f'<rect width="{w}" height="{h}"/><rect width="{w}" height="{h}" rx="{CORNER}" fill="#fff"/>'), s.dir / "mask.png")
    with terminal(s) as (grab, env):
        play(s)
        subprocess.run(["ffmpeg", "-y", "-v", "error", "-i", str(s.dir / "frame.png"), *grab, "-i", str(s.dir / "mask.png"),
                        "-filter_complex", f"[2]format=gray[m];[1][m]alphamerge[t];[0][t]overlay={x}:{y}:format=gbrp,format=rgb24", "-frames:v", "1", str(out)],
                       stdin=subprocess.DEVNULL, env=env, check=True)


def main():
    p = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    p.add_argument("output", nargs="?", type=pathlib.Path, default=HERE.parent.parent / "assets/screenshot.png")
    p.add_argument("--font", default="CaskaydiaCove Nerd Font Mono", help="any monospace font (default: %(default)s)")
    p.add_argument("--font-size", type=float, default=14)
    a = p.parse_args()
    for t in ("go", "kitty", "tmux", "fish", "ffmpeg", "rsvg-convert"):
        tool(t)
    with tempfile.TemporaryDirectory(prefix="doener-screenshot-") as d:
        s = Stage(pathlib.Path(d) / "home", a.font, a.font_size, WINDOW, "screenshot")
        prepare(s)
        try:
            shoot(s, a.output.resolve())
        except BaseException:
            print((s.dir / "log").read_text()[-2000:] if (s.dir / "log").exists() else "", file=sys.stderr)
            raise


if __name__ == "__main__":
    main()
