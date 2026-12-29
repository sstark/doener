#!/usr/bin/env python3
"""Plays "doener run" in the showcase: prints the log and keeps the job files up
to date, so that the real "doener status", "answer" and "publish" work with them.
"""

import datetime
import fcntl
import json
import math
import os
import pathlib
import random
import shutil
import subprocess
import sys
import threading
import time

HOME = pathlib.Path(os.environ["HOME"])
STATE = HOME / ".local/state/doener"
STAGE = HOME / ".stage"  # messages from the director, and the pictures
MEDIA = HOME / "media"

FILM = "The Cartographer"
DISCS = [
    {"kind": "video", "label": "THE_LAST_SKEWER", "type": "Blu-ray disc", "gb": 31.2, "small": 5.1, "minutes": 108, "rate": 21,
     "identity": {"type": "movie", "title": "The Last Skewer", "year": 2019, "source": "label and running time"}},
    {"kind": "music", "label": "audio CD, 8 tracks", "type": "Audio CD", "minutes": 41,
     "identity": {"type": "music", "title": "Slow Tide", "year": 2008, "source": "disc ID", "artist": "Paper Lanterns"},
     "tracks": ["Harbour Lights", "Slow Tide", "Undertow", "Salt on the Window", "Low Water", "Buoy No. 9", "The Ferryman", "Morning, Leaving"]},
    {"kind": "video", "label": "THE_CARTOGRAPHER", "type": "Blu-ray disc", "gb": 24.8, "small": 4.3, "minutes": 94, "rate": 23,
     "question": {"kind": "work", "text": "What is this disc?"},
     "choices": [(f"{FILM} (1962), movie, 95 min", "cartographer_1962", {"type": "movie", "title": FILM, "year": 1962}),
                 (f"{FILM} (1998), movie, 93 min", "cartographer_1998", {"type": "movie", "title": FILM, "year": 1998}),
                 (f"{FILM} (2021), movie, 96 min", "cartographer_2021", {"type": "movie", "title": FILM, "year": 2021})]},
    {"kind": "music", "label": "audio CD, 7 tracks", "type": "Audio CD", "minutes": 38,
     "question": {"kind": "release", "text": "Which album is this?"},
     "choices": [("Glass Harbour - Northern Lines (2004-03-15 DE)", "northern_album", {"type": "music", "artist": "Glass Harbour", "title": "Northern Lines", "year": 2004}),
                 ("Glass Harbour - Northern Lines Tour [live] (2006-10-02 GB)", "northern_live", {"type": "music", "artist": "Glass Harbour", "title": "Northern Lines Tour", "year": 2006}),
                 ("The Signalmen - northern lines (1979 US)", "northern_other", {"type": "music", "artist": "The Signalmen", "title": "northern lines", "year": 1979})],
     "tracks": ["Departure", "Northern Lines", "Glass", "Pylons", "Snow Fence", "Last Junction", "Arrival"]},
]
SHOW = {"kind": "video", "label": "SALTMARSH_LANE_S1_D2", "type": "Blu-ray disc", "gb": 38.6, "small": 9.0, "minutes": 176, "rate": 24, "titles": 4}
# What is put in, for the video and for the screenshot. SHOW is only good for ripping: there is nothing to identify it by.
PLAYS = {"video": DISCS, "screenshot": [DISCS[2], SHOW]}


class Clock:
    """Runs faster when the director says so, speeding up and slowing down smoothly."""

    def __init__(self):
        self.now = datetime.datetime.now().astimezone().replace(hour=19, minute=4, second=11, microsecond=0)
        self.speed = 1.0
        self.lock = threading.Lock()
        threading.Thread(target=self.tick, daemon=True).start()

    def tick(self):
        last, shown = time.monotonic(), None
        while True:
            time.sleep(1 / 60)
            t = time.monotonic()
            dt, last = t - last, t
            try:
                target = float((STAGE / "speed").read_text() or 1)
            except (OSError, ValueError):
                target = 1.0
            # On a logarithmic scale, that looks even
            step = dt * 9
            ratio = math.log(target / self.speed)
            self.speed *= math.exp(max(-step, min(step, ratio)))
            with self.lock:
                self.now += datetime.timedelta(seconds=dt * self.speed)
            text = (f"{self.now:%H:%M}", f"{self.speed:.0f}" if self.speed > 1.5 else "")
            if text != shown and int(t * 12) != int((t - dt) * 12):
                shown = text
                subprocess.run(["tmux", "set", "-g", "@clock", text[0], ";", "set", "-g", "@speed", text[1]], check=False)

    def time(self):
        with self.lock:
            return self.now

    def sleep(self, seconds):
        end = self.time() + datetime.timedelta(seconds=seconds)
        while self.time() < end:
            time.sleep(1 / 120)


class Job:
    lock = threading.RLock()

    def __init__(self, clock, disc, number):
        self.clock, self.disc = clock, disc
        now = clock.time()
        self.id = f"{now:%y%m%d-%H%M}"
        self.path = STATE / "jobs" / f"{self.id}.json"
        self.dir = f"staging/{self.id}"  # relative, so that it looks nice
        (HOME / self.dir / "preview").mkdir(parents=True)
        self.write({"id": self.id, "kind": disc["kind"], "state": "ripping", "created": now.isoformat(), "updated": now.isoformat(), "drive": "/dev/sr0",
                    "label": disc["label"], "disc_type": disc["type"], "fingerprint": f"showcase:{number}", "dir": self.dir, "decision": {}})

    def read(self):
        return json.loads(self.path.read_text())

    def write(self, data):
        tmp = self.path.with_suffix(".tmp")
        tmp.write_text(json.dumps(data))
        tmp.rename(self.path)

    def update(self, **values):
        with Job.lock, open(STATE / "store.lock", "w") as f:
            fcntl.flock(f, fcntl.LOCK_EX)
            data = self.read() | values
            data = {k: v for k, v in data.items() if v is not None}
            self.write(data)
        return data

    def name(self):
        i = self.read().get("identity")
        if not i:
            return self.disc["label"]
        return f"{i['album']['artist']} - {i['title']}" if "album" in i else f"{i['title']} ({i['year']})"


class Run:
    def __init__(self, discs):
        self.discs = discs
        self.lock_file = open(STATE / "worker.lock", "w")
        fcntl.flock(self.lock_file, fcntl.LOCK_EX)
        self.clock, self.jobs, self.printing = Clock(), [], threading.Lock()

    def log(self, text):
        with self.printing:
            print(f"{self.clock.time():%Y/%m/%d %H:%M:%S} {text}", flush=True)

    def main(self):
        self.banner()
        self.log("/dev/sr0: waiting for discs")
        threading.Thread(target=self.convert_all, daemon=True).start()
        threading.Thread(target=self.file_all, daemon=True).start()
        for number, disc in enumerate(self.discs):
            while not (STAGE / f"insert{number}").exists():
                time.sleep(.05)
            self.rip(disc, number)
        while True:
            time.sleep(1)

    def banner(self):
        for line in ("    \033[38;5;203m●", "  \033[38;5;255m▀▀▀▀▀", "  \033[38;5;166m▜███▛", "   \033[38;5;208m▜█▛", "    \033[38;5;252m┃"):
            print(line + "\033[0m")
        print(flush=True)

    def rip(self, disc, number):
        self.log("/dev/sr0: reading disc")
        self.clock.sleep(1.5)
        job = Job(self.clock, disc, number)
        self.jobs.append(job)
        folder = HOME / job.dir
        if disc["kind"] == "video":
            size = f"{disc['gb']:.1f} GB"
            self.log(f"{job.id}: ripping {disc['label']}, {disc.get('titles', 1)} titles, {size}")
            total = disc["gb"] * 1000 / disc["rate"]
            files = [{"name": "title_t00.mkv", "title": 0, "seconds": disc["minutes"] * 60 + 12, "size": int(disc["gb"] * 1e9), "chapters": 24}]
        else:
            self.log(f"{job.id}: ripping {disc['label']}, {disc['minutes']} minutes")
            total = disc["minutes"] * 60 / 9
            each = disc["minutes"] * 60 / len(disc["tracks"])
            files = [{"name": f"track{i:02d}.wav", "title": i, "seconds": round(each + 31 * math.sin(i * 2.4))} for i in range(1, len(disc["tracks"]) + 1)]
        jitter = random.Random(number)
        for percent in [2, *range(10, 100, 10)]:
            self.clock.sleep(total * (.08 if percent == 10 else .02 if percent == 2 else .1))
            if percent == 2 and disc["kind"] == "music":
                continue
            text = f"ripping {percent}%"
            if disc["kind"] == "video":
                rate = disc["rate"] + jitter.uniform(-2, 2) + percent / 20
                text += f", {rate:.0f} MB/s, {disc['gb'] * 10 * (100 - percent) / rate / 60:.0f} min left"
            job.update(progress=text)
            self.log(f"{job.id}: {text}")
        self.clock.sleep(total * .1)
        for f in files:
            (folder / f["name"]).touch()
        job.update(state="ripped", files=files, progress=None)
        self.log(f"{job.id}: {disc['label']} is ripped")
        threading.Thread(target=self.identify, args=(job,), daemon=True).start()
        self.clock.sleep(1.2)
        self.log("swap: /dev/sr0 is ready for the next disc")
        (STAGE / f"ejected{number}").touch()

    def identify(self, job):
        disc = job.disc
        self.log(f"{job.id}: identifying {disc['label']}")
        job.update(progress="identifying")
        self.clock.sleep(1.8)
        if "identity" in disc:
            self.identified(job, disc["identity"])
            return
        preview = HOME / job.dir / "preview"
        choices = []
        for i, (label, picture, decision) in enumerate(disc["choices"], 1):
            shutil.copy(STAGE / f"{picture}.png", preview / f"choice{i:02d}.jpg")
            choices.append({"label": label, "image": picture, "decision": decision})
        if disc["kind"] == "video":
            shutil.copy(STAGE / "strip.png", preview / "title00.jpg")
        job.update(state="needs-input", progress=None, question=disc["question"] | {"choices": choices, "asked": self.clock.time().isoformat()})
        self.log(f"question: {disc['label']}: {disc['question']['text']} (doener answer {job.id})")

    def identified(self, job, answer):
        disc = job.disc
        identity = {"type": answer["type"], "title": answer["title"], "year": answer["year"], "source": answer.get("source", "your answer")}
        if disc["kind"] == "video":
            identity["items"] = {"0": {"role": "main"}}
        else:
            identity["items"] = {str(i): {"role": "track", "title": t} for i, t in enumerate(disc["tracks"], 1)}
            identity["album"] = {"artist": answer["artist"], "disc": 1, "discs": 1, "tracks": len(disc["tracks"])}
        job.update(state="ready", identity=identity, progress=None)
        self.log(f"{job.id}: this is {job.name()} ({identity['source']})")

    def convert_all(self):
        while True:
            time.sleep(.05)
            for job in list(self.jobs):
                if job.read()["state"] == "ready":
                    self.convert(job)

    def convert(self, job):
        disc = job.disc
        if disc["kind"] == "video":
            total = disc["minutes"] * 60 / 5.4
            self.log(f"{job.id}: encoding title 0")
            for percent in range(10, 101, 10):
                job.update(progress=f"encoding title 0 {percent - 10}%")
                self.clock.sleep(total / 10)
                if percent < 100:
                    self.log(f"{job.id}: encoding title 0 {percent}%")
            took = f"{int(total // 60)}m{int(total % 60)}s"
            self.log(f"{job.id}: encoded title 0 in {took}, {disc['small']} GB instead of {disc['gb']} GB")
        else:
            self.clock.sleep(6)
        job.update(state="prepared", progress=None)
        self.log(f"done: {job.name()} is finished in {job.dir} (doener publish {job.id})")

    def file_all(self):
        """Reacts to the answers and to doener publish."""
        while True:
            time.sleep(.05)
            for job in list(self.jobs):
                data = job.read()
                if data["state"] == "ripped" and data["decision"]:
                    job.update(progress="identifying")
                    self.log(f"{job.id}: identifying {job.disc['label']}")
                    self.clock.sleep(.8)
                    self.identified(job, data["decision"])
                elif data["state"] == "prepared" and data.get("publish"):
                    time.sleep(.35)
                    self.publish(job)

    def publish(self, job):
        i = job.read()["identity"]
        if "album" in i:
            folder = MEDIA / "music" / i["album"]["artist"] / i["title"]
            names = ["cover.jpg"] + [f"{n:02d} - {t}.flac" for n, t in enumerate(job.disc["tracks"], 1)]
        else:
            folder = MEDIA / "movies" / job.name()
            names = [f"{job.name()}.mkv", "poster.jpg", "fanart.jpg"]
        folder.mkdir(parents=True)
        for n in names:
            (folder / n).touch()
        shutil.rmtree(HOME / job.dir)
        job.update(state="done", progress=None)
        self.log(f"done: {job.name()} is in the library")


if __name__ == "__main__":
    try:
        Run(PLAYS[sys.argv[1]]).main()
    except KeyboardInterrupt:
        pass
