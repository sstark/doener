{
    lib,
    buildGoModule,
    makeWrapper,
    cdparanoia,
    chromaprint,
    ffmpeg,
    flac,
    util-linux,
    # Optional: put makemkvcon and HandBrakeCLI into the closure as well.
    # Otherwise they are taken from the PATH.
    makemkv ? null,
    handbrake ? null,
    withMakemkv ? false,
    withHandbrake ? false,
}:
buildGoModule {
    pname = "doener";
    version = "0.1.0";

    src = lib.fileset.toSource {
        root = ../.;
        fileset = lib.fileset.unions [
            ../go.mod
            ../go.sum
            ../internal
            (lib.fileset.fileFilter (f: f.hasExt "go") ../.)
        ];
    };
    vendorHash = "sha256-8+DGDO/IJClG085uLBzWyJRt9yQHfi6jSMvJaHY1I7Y=";

    nativeBuildInputs = [ makeWrapper ];
    nativeCheckInputs = [
        ffmpeg
        flac
    ];
    # The end-to-end tests need HandBrake and the other tools
    checkFlags = [ "-skip=^Test(Movie|Show|LibraryUnavailable|ExistingMedia|ManualPublish|Encode|Music|OneVersion|ManyLanguages|AlbumSet|TextSet|MovieParts|CopyFirst|MovieExtras|WatchSize)$" ];

    postInstall = ''
        wrapProgram $out/bin/doener --suffix PATH : ${
            lib.makeBinPath (
                [
                    cdparanoia
                    chromaprint
                    ffmpeg
                    flac
                    util-linux
                ]
                ++ lib.optional withMakemkv makemkv
                ++ lib.optional withHandbrake handbrake
            )
        }
    '';

    meta = {
        description = "Archives DVDs, Blu-rays and audio CDs, unattended";
        mainProgram = "doener";
        platforms = lib.platforms.linux;
    };
}
