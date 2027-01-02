# Overview

How doener is put together, for those who want to read or change the code. How to use it is
in the [README](README.md).

Three packages matter most: `job` holds the state of every disc, `engine` moves it from state
to state, and `identify` finds out what is on it. Nearly everything else is a small client for one
tool or service.

## Packages

```
┌──────────────────────────────────────────────────────────────┐
│ cli          run, status, answer, undo, check-episodes, ...  │
└───────┬──────────────────────┬───────────────────────┬───────┘
        │ run, process, undo   │ answer,               │ status, show
        ▼                      │ check-episodes        │
┌──────────────────────┐       │                       │
│ engine               │       │                       │
│ drives, queue,       │       │                       │
│ encoding, publishing │       │                       │
└─┬─────────┬────────┬─┘       │                       │
  │         │        │         │                       │
  │         │        ▼         ▼                       │
  │         │    ┌──────────────────────┐              │
  │         │    │ identify             │              │
  │         │    │ what is on the disc? │              │
  │         │    │ identity or question │              │
  │         │    └─┬──────────────────┬─┘              │
  ▼         ▼      ▼                  ▼                │
┌─────────┐ ┌───────────────┐ ┌───────────────┐        │
│ DISCS   │ │ FILES         │ │ SERVICES      │        │
│ drive   │ │ media         │ │ tmdb  discdb  │        │
│ makemkv │ │ library *     │ │ musicbrainz   │        │
│ cdda    │ │               │ │ gnudb         │        │
│ udf     │ │               │ │ acoustid      │        │
│ pulse   │ │               │ │ wikidata      │        │
│ spot    │ │               │ │ llm           │        │
│ kernlog │ │               │ │ fanart *      │        │
│ iso9660 │ │               │ │ jellyfin *    │        │
│         │ │               │ │ audiobook-    │        │
│         │ │               │ │   shelf *     │        │
└────┬────┘ └───────┬───────┘ └───────┬───────┘        │
     ▼              ▼                 ▼                ▼
┌──────────────────────────────────────────────────────────────┐
│ job   state of every disc, one JSON file each                │
└──────────────────────────────────────────────────────────────┘
```

\* used by `engine`, but not by `identify`

The picture is simplified: not every package in a box uses `job`, and `cli` also calls some
of them directly, mostly for `doener doctor`. Dependencies only point downwards.

**The commands** are in `cli`, each in a file with its name: `doener check-episodes` is in
`check_episodes.go`. To add one, write such a file and call its `add` function in `root.go`.
`main.go` only starts the CLI.

| Package | Purpose |
|---|---|
| `cli` | the commands, their output, and the completion for the shell |
| `job` | the state of a disc, and the store with one JSON file for each |
| `engine` | runs the drives and works off the queue: ripping, encoding, artwork, publishing, `undo` |
| `identify` | finds out what is on a disc, parses the answers of the user, checks episodes |
| `config` | the configuration file and its defaults |
| **Discs** | |
| `drive` | state of the drive, eject, CD-Text |
| `makemkv` | runs `makemkvcon`, selects titles, interprets its errors |
| `cdda` | table of contents and ripping of audio CDs |
| `udf` | the file system of DVDs and Blu-rays, to find where a read error is |
| `iso9660` | the files on a data disc, for those with MP3 files |
| `pulse` | tells how a rip is going, e.g. that it is stuck |
| `spot` | tells where on the disc to look for dirt |
| `kernlog` | read errors in the kernel log |
| **Files** | |
| `media` | ffmpeg, HandBrake and flac: tracks, subtitles, pictures, encoding |
| `library` | names of the files, and moving them to the library |
| **Services** | |
| `tmdb`, `discdb`, `wikidata` | movies and shows, titles of discs, lengths of cuts |
| `musicbrainz`, `gnudb`, `acoustid` | audio CDs |
| `llm` | local AI (Ollama) |
| `fanart` | artwork |
| `jellyfin`, `audiobookshelf` | having these servers scan their libraries, and correcting the chapters of audiobooks |
| **Helpers** | |
| `record` | records the output of the tools and the answers of the services, for `doener report` |
| `replay` | repeats from a report what doener did, for `doener replay` |
| `triage` | guesses from a recording where the cause of a problem is |
| `httpx` | HTTP with retries, for most of the services |
| `termimg` | pictures in the terminal |
| `version` | the version number |
| `golden`, `udf/udftest`, `iso9660/isotest` | only for tests |

## Job states

| State | What happens | Where |
|---|---|---|
| ripping | MakeMKV (all titles), cdparanoia, or copying MP3 files, then the tray opens | staging |
| ripped | being identified | staging |
| needs-input | a question is open; the drive goes on with other discs | staging |
| ready | encoding with HandBrake, tagging, artwork | staging |
| prepared | finished; waits for `doener publish` if `auto_publish = false` | staging |
| done | moved to the library | library |
| parked | you chose to leave it alone | staging |
| failed | the rip was interrupted or got nothing, so insert the disc again; or the encoding failed three times, see `doener retry` | staging, if there are files |

All commands and the running doener read and change the same files in
`~/.local/state/doener/jobs`, so `status` and `answer` work while `run` is running. Changes only
go through `Store.Update`, which locks. After an answer, the identification runs again and takes the
answer as given; it never waits for the user.

`engine/process.go` has the table of what is done in which state. Some of it runs side by side, so
that questions and CDs don't have to wait for an encoding.

## Recordings

While a disc is worked on, the context carries a `record.Session`. `makemkv`, `media` and the HTTP
transport add what they get to see to `~/.local/state/doener/records/<job>`. Whatever runs a new tool
or service should pass the context on, so that it is part of `doener report`. Keys are removed when
recording; a new setting with a secret has to be added to `config/public.go`. `check-episodes`
is not recorded.

In a report, `summary.txt` has the guess of `triage`, and `expected.json` what the user says is right.

`doener replay <report>` repeats what can be repeated without the disc, with the code as it is now:
selecting the titles, what a CD says about itself and which of its tracks are kept, every identification, and the comments on the rip. It shows where the result
differs from the recorded one, and whether it is what the user expects.

- The services are not asked; `record.WithAnswers` answers their requests from the recording. If the
  code asks something new, the replay stops there. `--live` asks the real services, with your keys
  and only at the addresses in your own configuration.
- It fails unless the result is what the user expects, so it can test a fix, also with
  `jj bisect` or for several reports at once. If doener asks and the right answer is among the
  choices, that is good enough, unless the complaint was that it asked.
- Without subtitles in the report, the AI isn't really asked the same. Its answers are then taken
  in the recorded order.
- `-v` shows the log.
- Not repeated: anything that needs the video or audio, such as encoding, and `check-episodes`.

Whatever reads a file of the disc during identification needs a stand-in for the replay, like `Evidence` in
`identify` and `Fingerprint` in `acoustid`. Requests have to use the context and the default transport.

## Chapters in Audiobookshelf

This is a workaround for [a bug in Audiobookshelf](https://github.com/audiobookshelf/audiobookshelf/issues/2127)
and should be removed once that is fixed.

When Audiobookshelf finds a book, it makes chapters from the files and saves them. When the book gets
more files, it adds these, but what it has saved takes precedence over what it finds, so the chapters
stay as they were. That happens whenever the discs of an audiobook are published one by one.

It does make new chapters if none are saved. So after an audiobook was published, doener

1. waits until no scan is running, because that could bring the old chapters back,
2. looks for the book by the end of its path, as the server may see the library at another place, and
   has it scanned if files are missing,
3. compares the end of the last chapter with the length of the book, and does nothing if they match,
4. otherwise deletes the chapters and has the book scanned again.

Chapters edited by the user are lost if they don't match, i.e. when another disc is added. If the book
doesn't show up within a minute while nothing is scanned, or the new chapters don't match either,
there is an `error` event. What is still to be checked is not saved: when doener is stopped, it tries
once more and then gives up. Without a server in the configuration, nothing can be done.

`Refresh` in `audiobookshelf/chapters.go` does this, and `engine/chapters.go` calls it until it is
done. To remove it, delete both files and `audiobookshelf/chapters_test.go`, and follow the TODOs that
`grep -rn issues/2127` finds. Then remove this section, the paragraph in the README, and
the sentence on chapters in `config/example.toml`.

## Where to start reading

- **Ripping:** `ripVideo` in `engine/rip.go`, which explains its steps, and `engine/ripcd.go`
- **Identification:** `Identify` in `identify/identify.go`, then `video.go`, `show.go` or `music.go`
- **Episode numbers:** `planEpisodes` and `firstEpisode` in `identify/episodes.go`
- **Publishing:** `publish` in `engine/process.go`, and `engine/conflicts.go` for files that are there already

## Development

`go test ./...` runs everything against a fake makemkvcon and fake web services; it needs
ffmpeg, flac and HandBrakeCLI. `DOENER_LIVE=1` adds queries to the real services. After
changing dependencies, update `vendorHash` in `nix/package.nix`.

`make deb rpm` builds the packages and `make test-deb test-rpm` tests them in clean containers of
Debian, Ubuntu and Fedora: installing, updating, the tests with only the tools that the package
depends on, and removing. They need Docker, and nfpm from `nix develop`.

`contrib/vm.sh debian` (or `ubuntu`, `fedora`) starts a fresh virtual machine to try the package with real
discs. It has MakeMKV, the optical drive, a copy of your configuration and an empty library, and
is thrown away when you leave its shell. The keys from your configuration are only in its memory.
For the drive, stop doener on your own machine first.

`go run contrib/spotscan.go` checks with marks painted on a disc whether `spot` finds them.
The comment in it tells how.

To make a release, raise `version` in `nix/package.nix` (nothing else contains it) and
commit. `make tag` tags the commit, `make dist` runs the tests and puts static binaries, the
packages and their checksums into `dist/`. Both only work locally.
