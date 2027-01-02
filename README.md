<img src="assets/doener.svg" alt="doener logo" width="160">

# doener

Archives a stack of DVDs, Blu-rays, audio CDs and discs with MP3 files, unattended: put a disc in, wait
for the tray to open, put in the next one. Questions are collected and can be
answered at any time.

```
doener run             # the loop
doener status          # what is going on, from another terminal
doener answer          # answer what has piled up
doener check-episodes  # is every episode what it is filed as?
```

`doener help` lists the rest, e.g. `undo` for a disc that was filed wrongly.

**It names individual episodes.** A disc of a show doesn't end up as a folder full of
`title_t03.mkv`: doener finds out which episode each title is, and continues where the previous
disc ended. Different cuts of a movie are told apart as well.

**It asks later instead of guessing.** If doener isn't sure, it keeps the question and goes on with
the next disc. Answer when you have time; until then, nothing of that disc gets into your library.

It is a single binary with a few external tools, runs in the background and is easy to update or
remove. Tags, cover art and file names are done with care.

### Basic Workflow

[Screenshot: doener run on the left, doener status and doener answer on the right](https://github.com/user-attachments/assets/88ebfec2-9ec4-483a-8f87-8a3a4cfbae88)

> [!NOTE]
> **Testers wanted.** doener works on my discs, but it hasn't seen many others yet. If something
> goes wrong, `doener report <job>` collects what I need to fix it, see
> [Reporting a problem](#reporting-a-problem). If you need something proven today, use Automatic
> Ripping Machine.

## Getting started

You need Linux and an optical drive. For UHD discs, the drive has to be one that MakeMKV
can read them with.

1. **Install the tools**: [MakeMKV](https://www.makemkv.com) (`makemkvcon`),
   [HandBrake](https://handbrake.fr) (`HandBrakeCLI`), cdparanoia, ffmpeg, flac, eject and
   `fpcalc` (Chromaprint). `notify-send` is for popups, `tesseract` for
   [checking episodes](#checking-episodes). The Nix package brings all but the first two, the
   packages for Debian, Ubuntu and Fedora all but MakeMKV, see [below](#installing-the-tools).
2. **Install doener** from [Releases](https://github.com/sstark/doener/releases):
   - Debian, Ubuntu: `sudo apt install ./doener_*_amd64.deb`
   - Fedora, with [RPM Fusion](#installing-the-tools): `sudo dnf install --allowerasing ./doener-*.x86_64.rpm`
   - others: unpack the binary and put it into your `PATH`
   - Nix: see [home-manager](#home-manager)
3. **Create the configuration**: `doener config init` writes it to
   `~/.config/doener/config.toml`. It is a copy of
   [example.toml](internal/config/example.toml), which explains every setting and shows its
   default. You only need to keep what you change.
4. **Get a free [TMDB key](https://www.themoviedb.org/settings/api)** and enter it, see
   [Keys](#keys). Without it you have to identify movies and shows by hand.
5. **Look at these settings**, the defaults may not fit:
   - `[library]`: where movies, shows and music go. Create the directories yourself.
     With `audiobooks`, [audiobooks](#audiobooks) get a directory of their own.
   - `staging_dir`: needs a lot of space, up to 100 GB for a UHD
   - `[languages]`: `usual` are the languages you want. With `only_usual = true`, other
     audio is removed, except the original language.
   - `[tmdb]` `language`: of the titles
   - `[musicbrainz]` `countries`: which edition of an album is preferred
   - `[encode]` `encoder`: the default works everywhere, but takes hours for a movie. With an
     NVIDIA card, use `encoder = "nvenc_h265_10bit"`, `encoder_preset = "slow"`, `quality_hd = 25`
     and `quality_uhd = 25`. Or keep the full size with `enabled = false`.
   - `[ai]`: optional, helps with episodes. `enabled = true` needs [Ollama](https://ollama.com)
     with the model.
6. **Check it**: `doener doctor` looks for tools, drive, keys and directories, and lists
   optional features that are not in use.
7. **Start it**: `doener run`, and put in a disc.

### Installing the tools

The tests run on Debian 13, Ubuntu 26.04, and the current Fedora. Older versions may work, but
that is untested. Development happens on Manjaro with Nix (AUR release is planned).

**Debian and Ubuntu** (on Ubuntu, `universe` has to be enabled):

```
sudo apt install ffmpeg flac handbrake-cli cdparanoia libchromaprint-tools eject libnotify-bin tesseract-ocr
```

**Fedora** has no HandBrake, and only a reduced ffmpeg. Both are in [RPM Fusion](https://rpmfusion.org),
which you also need for the package:

```
sudo dnf install https://mirrors.rpmfusion.org/free/fedora/rpmfusion-free-release-$(rpm -E %fedora).noarch.rpm
sudo dnf install --allowerasing ffmpeg flac HandBrake-cli cdparanoia chromaprint-tools util-linux libnotify tesseract
```

**MakeMKV** is in none of them and has to be built.
[contrib/install-makemkv.sh](contrib/install-makemkv.sh) downloads, checks, builds and installs
it, and asks you to accept MakeMKV's license. Run it again to update. The packages have it in
`/usr/share/doener`.

### Running as a service

To have doener wait for discs whenever you are logged in, use the example
[contrib/doener.service](contrib/doener.service). It expects the binary in `~/.local/bin`;
change `ExecStart` if yours is somewhere else. With home-manager you don't need it, the
module has its own. The packages bring it along, so there only the last command is needed.

```
mkdir -p ~/.config/systemd/user
cp contrib/doener.service ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now doener
```

`journalctl --user -u doener` shows the log. To keep it running while you are logged out,
use `loginctl enable-linger`. After an update, run `systemctl --user restart doener`, but not
while a disc is being ripped or encoded.

## Stages

A disc is ripped, identified, encoded and tagged in the staging area, and then published, which
means moved to the library. `doener status` shows how far each one is;
[OVERVIEW.md](OVERVIEW.md#job-states) lists all states.

**The library is only touched by the last step.** It never changes or replaces
existing files. If you already have a movie, episode or album, doener asks. Artwork
only goes to directories that hold nothing but files from doener. A missing library
directory counts as "not mounted", and publishing is tried again later.

One JSON file per disc in `~/.local/state/doener/jobs` holds all state.

## Identification

Movies and shows, first match wins:

1. [TheDiscDB](https://thediscdb.com) knows the exact disc, by the size of its titles
2. [TMDB](https://www.themoviedb.org), by label and running time
3. for episodes: episode lengths in TheDiscDB, then the order on the disc if the first
   episode is known and nothing contradicts (playlists, languages, running times, other
   discs), then running times alone
4. if enabled, a local AI (Ollama) reads the subtitles and compares them with the summaries. It is
   asked five times with shuffled options, because it sounds sure even when it guesses
5. you

Versions are told apart by TheDiscDB, or by the running times of the cuts in
[Wikidata](https://www.wikidata.org). If two have the same video and one of them has more of
your `usual` languages, only that one is kept, without asking.

If a movie is there in several versions, such as the theatrical and the director's cut, all
are ripped and doener asks which to keep. The numbers are those of the list that it shows:

| Answer | What is kept |
|---|---|
| `2` | only number 2 |
| `all` | all versions |
| `keep 1, 3` | numbers 1 and 3 |
| `keep 1, 2=Uncut` | numbers 1 and 2, and number 2 is named "Uncut" |

You make up the name after the `=`. It becomes part of the file name, and Jellyfin shows it when
it lets you choose the version. The last answer results in:

```
Brazil (1985)/Brazil (1985).mkv
Brazil (1985)/Brazil (1985) - Uncut.mkv
```

Versions that you don't keep are deleted from staging once the movie is published. `doener
answer <job>` lets you change your mind about versions and languages until the encoding starts.

All audio languages and subtitles are kept. If there is audio in more than four languages
(`max_audio`), doener asks which to keep; the answer also counts for further discs of the same
show. With `only_usual = true`, only your `usual` languages and the original one are kept,
without asking. Everything is still kept if none of these is on the disc. doener warns if a
language on the disc didn't make it into the file.

Audio CDs: MusicBrainz disc ID, CD-Text, GnuDB (only with your e-mail address), AcoustID
(from 2027 on only with a key), then you. Hits other than by disc ID need matching track lengths.

CDs are always stored as FLAC. If a song is hidden before track 1, it becomes track 0. Not every
drive can read it; then there is a warning.

## Discs with MP3 files

CDs and DVDs with MP3 files are treated like audio CDs, for music as well as for audiobooks, but the
files stay MP3. The sound is copied as it is; only the tags are replaced, and the files renamed.

- **What is it?** The tags tell, and MusicBrainz, if it has an album of that name with the same track
  lengths. Without tags, doener asks and suggests the name of the directory. Names of tracks
  then come from the file names.
- **Several albums** on a disc become a job each, if the tags tell them apart. Everything without the
  name of an album is taken for one, e.g. an audiobook with a directory for each chapter.
- **Albums in several directories**, such as `CD 1` and `CD 2`, become one with continuous numbers.
- **Sets**: the number of the disc is read from its volume label, such as `RUMO_CD2`, if that also has a
  word of the author or title. The discs can come in any order. If the label doesn't tell, and other
  discs of the album are already there, doener asks.
- **Read errors**: small gaps are filled with silence or a click, and doener warns. Files that can't be
  read at all are left out, also with a warning.

Other files on the disc are left out. doener warns if there is audio in other formats, such as M4B or
WMA. A disc with only those isn't recognized.

## Audiobooks

Audiobooks are filed as music, unless you set `audiobooks` in `[library]`. Then they, and
audio dramas, go there as `Author/Title/1-01 - Track.flac` (or `.mp3`), which suits Audiobookshelf. The
reader is in the COMPOSER tag, if known.

doener recognizes them by their type in MusicBrainz. "Spokenword" stays music, because it is also
used for poetry and speeches. If MusicBrainz doesn't know the disc, the genre in GnuDB or in the tags of MP3 files, and words
like "Hörbuch", "unabridged" or "read by" in the title or artist decide. Further discs of a set
follow the first one.

If that was wrong, `doener undo <job>` and then `doener answer <job>` offer to file it as the other
kind. You can also answer `audiobook` or `music` to any question about a CD.

With MP3 files, doener asks whether it is music or an audiobook, unless MusicBrainz knows it, or the
title, the genre or another disc of the set tells. Genres like "Other" or "Speech" don't.

If you use Audiobookshelf and want to publish the discs of a set one by one, [tell doener about the
server](#audiobookshelf). Otherwise a book keeps only the chapters of the first disc, because of a
[bug in Audiobookshelf](OVERVIEW.md#chapters-in-audiobookshelf). Without the server, set
`auto_publish = false` and publish the book when all its discs are finished. If you edited the
chapters, they are replaced when another disc is added.

## Checking episodes

`doener check-episodes` tells whether the episodes in staging are really those they are filed as. It
reads the names in their credits, and compares them with the guest stars, directors and writers that
TMDB has for each episode. It only reports, and changes nothing:

```
S02E05  title 0  confirmed     credits (director, 3 guest stars)
S02E06  title 1  contradicted  looks like S02E07: credits (2 guest stars)
S02E07  title 2  unclear       no subtitles, no telling names in the credits
S02E08  title 3  missing       could not be ripped
```

"Unclear" doesn't mean that something is wrong, only that there was too little to go by.

```
doener check-episodes                      # everything in staging
doener check-episodes 1610 1646            # only these jobs
doener check-episodes thrones --season 2   # all discs of a season
doener check-episodes --dry-run            # only list what would be checked
```

Episodes that are already published are not checked, so this is most useful with
`auto_publish = false`.

It needs [Tesseract](https://github.com/tesseract-ocr/tesseract) or `[ai]`, best both. Tesseract is
fast and usually enough. The AI reads what Tesseract can't, and compares the dialogue with the
summaries if the credits don't settle it.

## Pictures

`doener answer` and `doener questions` show movie and season posters, album covers and frames
of the titles above the list, with the numbers of the choices. This works in Ghostty and kitty;
inside tmux it needs `set -g allow-passthrough on`. Everywhere else there is just the list.
`doener doctor` shows a test picture.

## Notifications

As a systemd service, doener shows open questions as popups on the desktop
(`desktop_notifications`), and warns if the staging area has less than `min_free_gb` left. For
everything else, such as "ready for the next disc" on your phone, `notify_command` runs any
program on every event.

## Jellyfin

With the address of your server, doener has it scan its libraries when a movie or
episodes were published. If several discs are published in a row, it does so once, after the last one. Create the key in Jellyfin's dashboard under "API Keys".

```toml
[jellyfin]
url = "http://localhost:8096"
api_key_file = "~/.config/doener/jellyfin-key"
```

If the server can't be reached, the disc is still done; you only get an `error` event.
`doener doctor` checks the address and the key.

## Audiobookshelf

Audiobookshelf normally notices new files by itself. If it doesn't, e.g. because its library is on
a network share, doener can have it scan all its libraries for books when an audiobook was
published. Podcasts are left alone. Create the key in its settings under "API Keys", for a user who is an admin.

```toml
[audiobookshelf]
url = "http://localhost:13378"
api_key_file = "~/.config/doener/audiobookshelf-key"
```

Apart from that, it works as with Jellyfin.

## Shell completion

The Nix package installs completions for bash, zsh and fish. They know the jobs: `doener show
<Tab>` lists them with title and state, `doener answer <job> <Tab>` the possible answers, and
the other commands only offer the jobs that they can be used for. Without Nix, see `doener
completion --help`. Titles work as well: `doener show inception`.

## Extras

Of movies, only the movie is ripped, without making-ofs and trailers. To get them for one
movie, run `doener extras <job>`, or `doener mitalles <job>` (see `doener status --all`) and
insert the disc again: then only the extras are ripped, to `extras/` next to the movie.
`movie_extras = true` always rips them. A version that is just the movie with extras cut in
is left out as well.

The extras of shows are ripped, because it takes the whole disc to tell them from episodes,
but they are not encoded, and deleted when the episodes are published. `doener extras <job>`
keeps them if it comes before that, and otherwise gets them when the disc is inserted again.
`show_extras = true` always keeps them. Discs with nothing but extras are kept in any case.

## Titles that share video

A Blu-ray stores every scene once, but MakeMKV writes each title as a complete file. If the
titles add up to more than the disc, e.g. because of two cuts of the movie, doener copies the
decrypted disc to staging first and makes the titles from there, so that the drive reads
everything only once (`copy_first`). That needs space for the disc and the titles; with less
space, or if the copy fails, the titles are ripped directly. Titles that only repeat
others, such as "play all" for the extras, are left out.

As a copy protection, some Blu-rays have hundreds of playlists with the scenes of the movie in
different order, and only one is right. doener then asks TheDiscDB before ripping. If that
doesn't know, the first few are ripped (`max_permutations`), and there is a warning to check that
the scenes are not jumbled.

## Read errors

If a disc can't be read properly, doener tells you, and where to look:

> the disc has read errors: look for dirt or scratches 12–15 mm from the outer edge

Measure on the shiny side, with a ruler. The flaw can be anywhere on that ring. Clean the disc
from the hole straight outwards and rip it again. For DVDs and Blu-rays the position is computed
from what MakeMKV couldn't read, for CDs from the track, so there the ring is wider. It is an
estimate, and on discs with several layers less exact.

While a disc is being ripped, `doener status` tells if something is unusual: whether it is stuck
or slow, whether that is over, and the read errors so far. `doener show <job>` has more. If you may read the log of the
kernel (`journalctl -k`, as a member of the group `systemd-journal`), it also says where on the
disc they are; without it, that comes at the end.

If titles are missing then, run `doener retry <job>` and insert the disc again, or another copy of
the same edition: only the missing titles are ripped. If the job isn't published yet, they are
added to it, otherwise they become a new job.

## Sets of several discs

Put the discs in one by one, in any order. Each is filed on its own, nothing waits for the
rest of the set.

- **Albums**: all discs go into one directory as `1-01 - Title.flac`, `2-01 - ...`, with disc
  numbers in the tags. Further discs join the MusicBrainz release of the first one. If a disc
  could belong to several albums, one answer settles the whole set. `doener status` lists
  which CDs of a set are missing. Without MusicBrainz, the disc number is taken from titles
  like "The Wall (Disc 1)", or doener asks.
- **Shows**: episodes continue where the previous disc ended. The messages and `doener status`
  tell which part of the season a finished disc has, e.g. "episodes 1–4 of 10".
- **Movies on two discs**: if the longest title is much too short, doener asks whether it is
  a part of the movie or bonus material. Parts become `Title (Year) - part1.mkv` and
  `- part2.mkv`, which Jellyfin plays as one movie. They are not joined.

## Encoding

MakeMKV's files have the full size of the disc. HandBrake shrinks the video (H.265 on
the CPU by default), converts the audio to E-AC3 and packs both with all subtitles and chapters
into one MKV. A movie then has about 4 to 6 GB. DTS tracks that only repeat a part of a DTS-HD
track are removed. `audio = "copy"` keeps lossless sound, which can take 10 GB and more. DVDs
are left as they are (`passthrough = ["dvd"]`). The result is only used if length and number
of tracks are right; then the full-size file is deleted, or moved to `original_dir`. All
settings are in the `[encode]` section.

## Keys

| Key | For | |
|---|---|---|
| MakeMKV | ripping | or register it yourself |
| TMDB | movies and shows | practically required |
| fanart.tv personal key | new posters, backdrops and logos sooner | optional |
| AcoustID user key | CDs that MusicBrainz doesn't know | optional, needed from 2027 on |
| Jellyfin API key | having Jellyfin scan its libraries | optional |
| Audiobookshelf API key | having Audiobookshelf scan its libraries | optional |

Each can be read from a file (`*_file` settings), which suits sops.

## home-manager

```nix
# flake.nix: inputs.doener.url = "github:sstark/doener";
# modules:   doener.homeManagerModules.default
{ config, ... }:
{
    sops.secrets = {
        makemkv-key = { };
        tmdb-api-key = { };
        fanart-api-key = { };
    };
    programs.doener = {
        enable = true;
        service.enable = true; # runs all the time as a user service
        secrets = {
            makemkvKeyFile = config.sops.secrets.makemkv-key.path;
            tmdbKeyFile = config.sops.secrets.tmdb-api-key.path;
            fanartKeyFile = config.sops.secrets.fanart-api-key.path;
        };
        settings = {
            tmdb.language = "de-DE";
            encode = {
                # for an NVIDIA card
                encoder = "nvenc_h265_10bit";
                encoder_preset = "slow";
                quality_hd = 25;
                quality_uhd = 25;
            };
            library = {
                movies = "/path/to/movies";
                shows = "/path/to/shows";
                music = "/path/to/music";
            };
        };
    };
}
```

makemkvcon and HandBrakeCLI come from the PATH; see the `package` option for nixpkgs.

## Reporting a problem

```
doener report 261231-0014    # writes doener-report-261231-0014.tar.gz
```

It asks what went wrong and what the disc really is, so please look it up in
[TMDB](https://www.themoviedb.org) or [MusicBrainz](https://musicbrainz.org) before. Then it guesses whether
the cause is in doener, or e.g. a missing entry there. Open an
[issue](https://github.com/sstark/doener/issues/new/choose) with the summary it shows and the file, whatever the guess is.

doener records what it learns about each disc: what MakeMKV said, the answers of the web
services, the tracks and sizes of the files, how the tracks of a CD were read and what they sound like (as a
fingerprint for AcoustID), and the log. So you don't have to turn anything on
beforehand, and I don't need the disc.

Nothing is sent by itself, and there is no video or audio in it. API keys, your e-mail address and
the path of your home directory are removed. Have a look before you publish it, though. It still has:

- your settings, with paths outside of your home directory
- the model of your drive, possibly with its serial number
- other discs of the same show or album, and maybe log messages about discs that were worked on at
  the same time

Subtitles that the AI has read are left out, except for short quotes in its answers. If it got an
episode wrong, add them with `--with-subtitles`.

The recordings are in `~/.local/state/doener/records`. If you don't want them, set `record = false`.
**But then you have to turn it on and rip the disc again before you can report a problem with it**
(`doener run --once --force`). Without a recording, `doener report` writes nothing. The same goes for discs that were ripped by a version without this feature.

## Limitations

- This is an early release, without long-term testing or experience yet.
- Use one drive at a time. By default doener watches all optical drives in parallel, but
  that is untested. If you have several, choose one with `drives`.
- There is only a command line. A graphical frontend would have to be a separate project.
- Without Nix, doener and MakeMKV have to be installed by hand.
- There is no manual tagger interface. If your CD is missing, enter it yourself on
  musicbrainz.org and give doener the release URL in the answer dialog.
  This will help everyone in the long run.
- On a few discs, all episodes are one long title, e.g. the first season of Fringe on Blu-ray.
  doener can't split it. This is rare.

## Development

[OVERVIEW.md](OVERVIEW.md) shows how the code is organized, and how to test, package and release it.

## Credits

This product uses the TMDB API but is not endorsed or certified by
[TMDB](https://www.themoviedb.org). Further data and pictures come from TheDiscDB, Wikidata,
fanart.tv, MusicBrainz, the Cover Art Archive, GnuDB and AcoustID.

## License

MIT, see [LICENSE](LICENSE).

## Disclaimer

Most of this code was written with AI assistance. I use it on my own discs, with my own API
keys. I take a lot of care to release something useful that won't break my or your system.
