```
    ●
  ▀▀▀▀▀
  ▜███▛
   ▜█▛
    ┃
```

# doener

Archives a stack of DVDs, Blu-rays and audio CDs, unattended: put a disc in, wait
for the tray to open, put in the next one. Questions are collected and can be
answered at any time.

```
doener config init     # then edit the file, see the comments in it
doener doctor          # checks tools, drive, keys and directories
doener run             # the loop
doener status          # what is going on, from another terminal
doener answer          # answer what has piled up
```

`doener help` lists the rest, e.g. `undo` for a disc that was filed wrongly.

## Stages

| State | What happens | Where |
|---|---|---|
| ripping | MakeMKV (all titles) or cdparanoia, then the tray opens | staging |
| ripped | being identified | staging |
| needs-input | a question is open; the drive goes on with other discs | staging |
| ready | encoding with HandBrake, tagging, artwork | staging |
| prepared | finished; waits for `doener publish` if `auto_publish = false` | staging |
| done | moved to the library | library |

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
   episode is known and the running times don't contradict, then running times alone
4. a local AI (Ollama) reads the subtitles and compares them with the summaries. It is
   asked five times with shuffled options, because it sounds sure even when it guesses
5. you

Versions are told apart by TheDiscDB, or by the running times of the cuts in
[Wikidata](https://www.wikidata.org). If two have the same video and one of them has more of
your `usual` languages, only that one is kept, without asking.

If a movie is there in several versions, such as the theatrical and the director's cut, all
are ripped and doener asks which one to keep (or all, or `keep 0, 2=Director's Cut`). The
others are deleted from staging once the movie is published. `doener answer <job>` lets you
change your mind about versions and languages until the encoding starts.

Of the audio, German, English (`usual`) and the original language are kept, and all
subtitles. Everything is kept if none of these is on the disc; if the original language isn't
known and there are more than four (`max_audio`), doener asks. The answer also counts for
further discs of the same show. `only_usual = false` keeps all languages. It warns if a language on the disc didn't make it into the file.

Audio CDs: MusicBrainz disc ID, CD-Text, GnuDB (only with your e-mail address), AcoustID
(from 2027 on only with a key), then you. Hits other than by disc ID need matching track lengths.

CDs are always stored as FLAC.

## Notifications

As a systemd service, doener shows open questions as popups on the desktop
(`desktop_notifications`). For everything else, such as "ready for the next disc" on your
phone, `notify_command` runs any program on every event.

## Shell completion

The Nix package installs completions for bash, zsh and fish. They know the jobs: `doener show
<Tab>` lists them with title and state, `doener answer <job> <Tab>` the possible answers, and
the other commands only offer the jobs that they can be used for. Without Nix, see `doener
completion --help`. Titles work as well: `doener show inception`.

## Extras

Of movies, only the movie is ripped, without making-ofs and trailers. To get them for one
movie, run `doener extras <job>`, or `doener mitalles <job>` (see `doener status --all`) and insert the disc again: then
only the extras are ripped, to `extras/` next to the movie. `movie_extras = true` always
rips them. A version that is just the movie with extras cut in is left out as well.
Discs with nothing but extras are kept, and so are the extras of shows.

## Titles that share video

A Blu-ray stores every scene once, but MakeMKV writes each title as a complete file. If the
titles add up to more than the disc, e.g. because of two cuts of the movie, doener copies the
decrypted disc to staging first and makes the titles from there, so that the drive reads
everything only once (`copy_first`). That needs space for the disc and the titles; with less
space, or if the copy fails, the titles are ripped directly. Titles that only repeat
others, such as "play all" for the extras, are left out.

## Sets of several discs

Put the discs in one by one, in any order. Each is filed on its own, nothing waits for the
rest of the set.

- **Albums**: all discs go into one directory as `1-01 - Title.flac`, `2-01 - ...`, with disc
  numbers in the tags. Further discs join the MusicBrainz release of the first one. If a disc
  could belong to several albums, one answer settles the whole set. `doener status` lists
  which CDs of a set are missing. Without MusicBrainz, the disc number is taken from titles
  like "The Wall (Disc 1)", or doener asks.
- **Shows**: episodes continue where the previous disc ended.
- **Movies on two discs**: if the longest title is much too short, doener asks whether it is
  a part of the movie or bonus material. Parts become `Title (Year) - part1.mkv` and
  `- part2.mkv`, which Jellyfin plays as one movie. They are not joined.

## Encoding

MakeMKV's files have the full size of the disc. HandBrake shrinks the video (H.265 with
NVENC by default), converts the audio to E-AC3 and packs both with all subtitles and chapters
into one MKV. A movie then has about 4 to 6 GB. DTS tracks that only repeat a part of a DTS-HD
track are removed. `audio = "copy"` keeps lossless sound, which can take 10 GB and more. DVDs are left as they are (`passthrough = ["dvd"]`). The result is only used if length and number of tracks are right; then the full-size
file is deleted, or moved to `original_dir`. All settings are in the `[encode]` section.

## Keys

| Key | For | |
|---|---|---|
| MakeMKV | ripping | or register it yourself |
| TMDB | movies and shows | practically required |
| fanart.tv personal key | new posters, backdrops and logos sooner | optional |
| AcoustID user key | CDs that MusicBrainz doesn't know | optional, needed from 2027 on |

Each can be read from a file (`*_file` settings), which suits sops.

## home-manager

```nix
# flake.nix: inputs.doener.url = "git+ssh://git@git/seb/doener.git";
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
                # the defaults
                encoder = "nvenc_h265_10bit";
                encoder_preset = "slow";
                quality_sd = 20;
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

## Development

`go test ./...` runs everything against a fake makemkvcon and fake web services; it needs
ffmpeg, flac and HandBrakeCLI. `DOENER_LIVE=1` adds queries to the real services. After
changing dependencies, update `vendorHash` in `nix/package.nix`.

## License

MIT, see [LICENSE](LICENSE).
