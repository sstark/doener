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
| ready | encoding with HandBrake (optional), tagging, artwork | staging |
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

Audio CDs: MusicBrainz disc ID, CD-Text, GnuDB (only with an e-mail address), AcoustID
(only with a key), then you. Hits other than by disc ID need matching track lengths.

## Keys

| Key | For | |
|---|---|---|
| MakeMKV | ripping | or register it yourself |
| TMDB | movies and shows | practically required |
| fanart.tv | posters, backdrops, logos | optional |
| AcoustID application + user key | CDs that MusicBrainz doesn't know | optional |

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
            encode.enabled = true;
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
