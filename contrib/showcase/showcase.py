#!/usr/bin/env python3
"""Records a short video of how doener is used: showcase.py [doener.mp4]

Nothing is ripped or looked up, and no network is needed. "doener run" is played
by actors.py, and the discs and their artwork are invented (art.py). What is
typed in the right pane is the real doener, built from this repository.

It runs in a tmux of its own, in kitty, on a virtual display, so it doesn't
disturb anything. Needs go, kitty, tmux, fish, Xvfb, ffmpeg, rsvg-convert and
tree. If Xvfb is missing, it is taken from nixpkgs.
"""

import argparse
import contextlib
import json
import os
import pathlib
import random
import shutil
import subprocess
import sys
import tempfile
import time

import art
from actors import DISCS

HERE = pathlib.Path(__file__).resolve().parent
VIDEO = (1920, 1080)
WINDOW = (64, 32, 1792, 932)  # x, y, width, height
CORNER = 8
PICTURES = ["cartographer_1962", "cartographer_1998", "cartographer_2021", "northern_album", "northern_live", "northern_other", "strip"]

KITTY = """
font_family {font}
font_size {size}
adjust_line_height 112%
background #1f1f28
foreground #dcd7ba
cursor #ffa066
cursor_shape block
cursor_blink_interval 0
cursor_trail 0
window_padding_width 6 14
placement_strategy center
hide_window_decorations yes
remember_window_size no
initial_window_width {width}
initial_window_height {height}
enable_audio_bell no
update_check_interval 0
confirm_os_window_close 0
linux_display_server x11
color0 #16161d
color8 #727169
color1 #c34043
color9 #e82424
color2 #76946a
color10 #98bb6c
color3 #c0a36e
color11 #e6c384
color4 #7e9cd8
color12 #7fb4ca
color5 #957fb8
color13 #938aa9
color6 #6a9589
color14 #7aa89f
color7 #c8c093
color15 #dcd7ba
"""

TMUX = r"""
# Not the login shell: its configuration would change PATH and print things
set -g default-shell /bin/sh
set -g default-terminal tmux-256color
set -as terminal-features ',*:RGB'
set -as terminal-features ',*:sync'
set -g allow-passthrough on
set -s escape-time 0
set -g base-index 1
setw -g pane-base-index 1
set -g status-interval 0
set -g @speed ''
set -g @clock '19:04'

set -g status-style fg=#727169,bg=#1f1f28
set -g status-justify absolute-centre
set -g status-left-length 40
set -g status-right-length 40
set -g status-left '#[fg=#ffa066]▐#[fg=#1f1f28,bg=#ffa066,bold]doener#[fg=#ffa066,bg=#1f1f28,nobold]▌'
set -g window-status-current-format ''
set -g window-status-format ''
set -g status-right '#{?@speed,#[fg=#e6c384]▐#[fg=#1f1f28#,bg=#e6c384#,bold]▶▶ #{@speed}×#[fg=#e6c384#,bg=#1f1f28#,nobold]▌  ,}#[fg=#727169]#{@clock} '

set -g pane-border-lines single
set -g pane-border-indicators off
set -g pane-border-style fg=#363646
set -g pane-active-border-style fg=#658594
set -g pane-border-status top
set -g pane-border-format ' #{?pane_active,#[fg=#7fb4ca]●,#[fg=#54546d]○} #{?pane_active,#[fg=#dcd7ba#,bold],#[fg=#727169]}#{@name} #[default]'
"""

FISH = r"""
set -gx PATH ~/bin $PATH
set -g fish_greeting
set -g fish_autosuggestion_enabled 0
set -g fish_color_command 98bb6c --bold
set -g fish_color_param dcd7ba
set -g fish_color_error e46876
set -g fish_color_valid_path
set -g fish_color_normal dcd7ba
function fish_prompt
    set_color c0a36e; echo -n '~ '; set_color ffa066; echo -n '❯ '; set_color normal
end
function fish_title; end
"""


def tool(name):
    if path := shutil.which(name):
        return path
    if name == "Xvfb" and shutil.which("nix"):
        out = subprocess.run(["nix", "build", "--no-link", "--print-out-paths", "nixpkgs#xorg.xorgserver"], capture_output=True, text=True, check=True).stdout
        for p in out.split():
            if os.path.exists(f"{p}/bin/Xvfb"):
                return f"{p}/bin/Xvfb"
    sys.exit(f"{name} is missing")


class Stage:
    """The terminal, and everything the person in front of it does."""

    def __init__(self, home, font, size, window=WINDOW, play="video"):
        self.window, self.play = window, play
        self.home, self.dir, self.socket = home, home / ".stage", str(home / ".stage/tmux")
        self.random = random.Random(7)
        self.started, self.captions = 0, []
        self.build(font, size)

    def build(self, font, size):
        for d in ("bin", ".stage", ".local/state/doener/jobs", ".config/doener", "staging", "media/movies", "media/shows", "media/music"):
            (self.home / d).mkdir(parents=True)
        subprocess.run(["go", "build", "-o", self.dir / "doener", "."], cwd=HERE.parent.parent, check=True)
        for name in PICTURES:
            art.render(getattr(art, name)(), self.dir / f"{name}.png")
        wrapper = self.home / "bin/doener"
        wrapper.write_text(f'#!/bin/sh\n[ "$1" = run ] && exec "{sys.executable}" "{HERE}/actors.py" {self.play}\nexec "$HOME/.stage/doener" "$@"\n')
        wrapper.chmod(0o755)
        (self.home / ".config/doener/config.toml").write_text(
            'staging_dir = "~/staging"\n[library]\nauto_publish = false\nmovies = "~/media/movies"\nshows = "~/media/shows"\nmusic = "~/media/music"\n')
        (self.dir / "kitty.conf").write_text(KITTY.format(font=font, size=size, width=self.window[2], height=self.window[3]))
        (self.dir / "prompt.fish").write_text(FISH)
        self.shell = "fish --no-config --private -C 'source ~/.stage/prompt.fish; clear'"
        (self.dir / "tmux.conf").write_text(TMUX + f'set -g default-command "{self.shell}"\n')

    def environment(self, display):
        env = {k: v for k, v in os.environ.items() if not k.startswith(("TMUX", "KITTY", "WAYLAND", "DOENER", "TMDB", "FANART"))}
        return env | {"DISPLAY": display, "LIBGL_ALWAYS_SOFTWARE": "1", "PYTHONDONTWRITEBYTECODE": "1", "LANG": "C.UTF-8", "LC_ALL": "C.UTF-8"}

    def command(self):
        # Only what runs in the terminal gets the other home: kitty itself needs the real one for its fonts.
        inner = ["env", *(f"-u{k}" for k in os.environ if k.startswith("XDG_")), f"HOME={self.home}", f"PATH={self.home}/bin:{os.environ['PATH']}"]
        return ["kitty", "--config", str(self.dir / "kitty.conf"), *inner, "tmux", "-S", self.socket, "-f", str(self.dir / "tmux.conf"), "new-session", "-s", "showcase", "-c", str(self.home)]

    def tmux(self, *args, check=True):
        return subprocess.run(["tmux", "-S", self.socket, *args], check=check, capture_output=True, text=True).stdout

    # What the director can do

    def caption(self, text):
        self.captions.append((time.monotonic() - self.started, text))

    def type(self, text, enter=True):
        for c in text:
            self.tmux("send-keys", "-l", c)
            time.sleep(self.random.uniform(.045, .11) + (.07 if c == " " else 0))
        if enter:
            time.sleep(.35)
            self.tmux("send-keys", "Enter")

    def speed(self, factor):
        tmp = self.dir / "speed.tmp"
        tmp.write_text(str(factor))
        tmp.rename(self.dir / "speed")

    def insert(self, number):
        (self.dir / f"insert{number}").touch()

    def jobs(self):
        out = []
        for p in sorted((self.home / ".local/state/doener/jobs").glob("*.json")):
            out.append(json.loads(p.read_text()))
        return out

    def until(self, condition, limit=60):
        end = time.monotonic() + limit
        while not condition():
            if time.monotonic() > end:
                raise TimeoutError("the showcase got stuck")
            time.sleep(.03)

    def fast_forward(self, factor, condition):
        self.speed(factor)
        self.until(condition)
        self.speed(1)


def play(s):
    """The script of the video."""
    ejected = lambda n: (s.dir / f"ejected{n}").exists
    states = lambda: [j["state"] for j in s.jobs()]

    s.tmux("set", "-p", "@name", "doener run")
    time.sleep(1.2)
    s.caption("Start doener and leave it running")
    time.sleep(.8)
    s.type("doener run")
    time.sleep(2)

    for number, (caption, factor) in enumerate([("Put in a disc", 260), ("The tray opens: next disc", 110), ("Ripping and encoding go on side by side", 260), ("One more …", 110)]):
        s.caption(caption)
        time.sleep(1.2)
        s.insert(number)
        time.sleep(2)
        s.fast_forward(factor, ejected(number))
        time.sleep(1.7)
    s.until(lambda: states().count("needs-input") == 2)

    s.caption("Questions wait until you have time")
    time.sleep(1.6)
    s.tmux("split-window", "-h", "-l", "50%", "-c", str(s.home))
    s.tmux("set", "-p", "@name", "you")
    time.sleep(1.2)
    s.type("doener status")
    time.sleep(3.6)

    s.type("doener answer")
    time.sleep(1)
    s.caption("The frames are black and white, so it is the one from 1962")
    time.sleep(4.2)
    s.type("1")
    time.sleep(.8)
    s.caption("Same for CDs: compare the covers")
    time.sleep(3.4)
    s.type("1")
    time.sleep(2.2)

    s.caption("doener does the rest")
    s.fast_forward(260, lambda: states().count("prepared") == len(DISCS))
    time.sleep(1.2)
    s.type("clear")
    time.sleep(.3)
    s.type("doener status")
    time.sleep(2.6)
    s.caption("The library is only touched when you say so")
    s.type("doener publish")
    s.until(lambda: states().count("done") == len(DISCS))
    time.sleep(2.4)
    s.type("clear")
    time.sleep(.3)
    s.type("tree --noreport media")
    s.caption("Named, tagged, with artwork. Enjoy!")
    time.sleep(4.5)


@contextlib.contextmanager
def running(cmd, **kwargs):
    p = subprocess.Popen(cmd, **kwargs)
    try:
        yield p
    finally:
        if p.poll() is None:
            p.terminate()
            p.wait(20)


@contextlib.contextmanager
def terminal(s):
    """Opens the terminal on a virtual display. Yields what ffmpeg needs to record it, and its environment."""
    size = f"{s.window[2]}x{s.window[3]}"
    log = open(s.dir / "log", "w")
    read, write = os.pipe()
    with running([tool("Xvfb"), "-displayfd", str(write), "-screen", "0", f"{size}x24", "-nolisten", "tcp"], pass_fds=[write], stderr=log):
        os.close(write)
        with os.fdopen(read) as f:
            display = ":" + f.readline().strip()
        env = s.environment(display)
        with running(s.command(), env=env, cwd=s.home, stdout=log, stderr=log):
            s.until(lambda: "❯" in s.tmux("capture-pane", "-p", check=False))
            time.sleep(1)
            try:
                yield ["-f", "x11grab", "-draw_mouse", "0", "-framerate", "30", "-video_size", size, "-i", display], env
            finally:
                s.tmux("kill-server", check=False)


def record(s, raw):
    with terminal(s) as (grab, env):
        with running(["ffmpeg", "-y", "-v", "error", *grab, "-c:v", "libx264", "-preset", "ultrafast", "-qp", "0", str(raw)], stdin=subprocess.DEVNULL, env=env):
            s.started = time.monotonic()
            play(s)


def finish(s, raw, out):
    """Puts the recording into a window on a desktop, with the captions below."""
    x, y, w, h = WINDOW
    art.render(art.frame(*VIDEO, x, y, w, h, CORNER), s.dir / "frame.png")
    art.render(art.svg(w, h, f'<rect width="{w}" height="{h}"/><rect width="{w}" height="{h}" rx="{CORNER}" fill="#fff"/>'), s.dir / "mask.png")
    seconds = float(subprocess.run(["ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", raw], check=True, capture_output=True, text=True).stdout)
    still = lambda path: ["-loop", "1", "-framerate", "30", "-t", str(seconds), "-i", str(path)]
    inputs = [*still(s.dir / "frame.png"), "-i", str(raw), *still(s.dir / "mask.png")]
    graph = f"[0]noise=alls=4[d];[2]format=gray[m];[1][m]alphamerge[t];[d][t]overlay={x}:{y}[v0];"
    ends = [t for t, _ in s.captions[1:]] + [seconds]
    for i, ((start, text), end) in enumerate(zip(s.captions, ends)):
        path = s.dir / f"caption{i}.png"
        art.render(art.caption(VIDEO[0], VIDEO[1] - y - h, text), path)
        inputs += still(path)
        graph += (f"[{i + 3}]format=rgba,fade=in:st={start:.2f}:d=0.3:alpha=1,fade=out:st={end - .25:.2f}:d=0.25:alpha=1[c{i}];"
                  f"[v{i}][c{i}]overlay=0:{y + h}:enable='between(t,{start:.2f},{end:.2f})'[v{i + 1}];")
    graph += f"[v{len(s.captions)}]fade=in:d=0.5,fade=out:st={seconds - .8}:d=0.8,format=yuv420p"
    subprocess.run(["ffmpeg", "-y", "-v", "error", *inputs, "-filter_complex", graph, "-t", str(seconds),
                    "-c:v", "libx264", "-preset", "medium", "-crf", "18", "-x264-params", "aq-mode=3:aq-strength=1.2", "-movflags", "+faststart", str(out)], check=True)
    print(f"{out}: {seconds:.0f} seconds, {out.stat().st_size / 1e6:.1f} MB")


def main():
    p = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    p.add_argument("output", nargs="?", type=pathlib.Path, default=pathlib.Path("doener.mp4"))
    p.add_argument("--font", default="CaskaydiaCove Nerd Font Mono", help="any monospace font (default: %(default)s)")
    p.add_argument("--font-size", type=float, default=13)
    a = p.parse_args()
    for t in ("go", "kitty", "tmux", "fish", "ffmpeg", "ffprobe", "rsvg-convert", "tree"):
        tool(t)
    with tempfile.TemporaryDirectory(prefix="doener-showcase-") as d:
        s = Stage(pathlib.Path(d) / "home", a.font, a.font_size)
        raw = s.dir / "raw.mkv"
        try:
            record(s, raw)
        except BaseException:
            print((s.dir / "log").read_text()[-2000:] if (s.dir / "log").exists() else "", file=sys.stderr)
            raise
        finish(s, raw, a.output.resolve())


if __name__ == "__main__":
    main()
