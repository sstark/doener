{
    lib,
    buildGoModule,
    installShellFiles,
    makeWrapper,
    stdenv,
    cdparanoia,
    chromaprint,
    ffmpeg,
    flac,
    libnotify,
    tesseract,
    util-linux,
    # Optional: put makemkvcon and HandBrakeCLI into the closure as well.
    # Otherwise they are taken from the PATH.
    makemkv ? null,
    handbrake ? null,
    withMakemkv ? false,
    withHandbrake ? false,
    # Commit, shown by "doener version"
    rev ? "",
}:
buildGoModule (finalAttrs: {
    pname = "doener";
    # The only place with the version; the Makefile reads it, too.
    version = "0.3.0";

    src = lib.fileset.toSource {
        root = ../.;
        fileset = lib.fileset.unions [
            ../go.mod
            ../go.sum
            ../internal
            (lib.fileset.fileFilter (f: f.hasExt "go") ../.)
        ];
    };
    vendorHash = "sha256-DxxaIAznR672cnD6gSZGS9fCS0qMW30OaDR7TQg/EIE=";

    ldflags = [
        "-X github.com/sstark/doener/internal/version.number=${finalAttrs.version}"
        "-X github.com/sstark/doener/internal/version.commit=${rev}"
    ];

    nativeBuildInputs = [
        installShellFiles
        makeWrapper
    ];
    nativeCheckInputs = [
        ffmpeg
        flac
    ];
    # The end-to-end tests need HandBrake and the other tools
    checkFlags = [ "-skip=^Test(Movie|Show|LibraryUnavailable|ExistingMedia|ManualPublish|ChangeAnswer|Encode|Music|Audiobook|AudiobookSet|OneVersion|ManyLanguages|AlbumSet|TextSet|MovieParts|CopyFirst|MovieExtras|ShowExtras|ExtrasWhileEncoding|WatchSize|SideBySide)$" ];

    postInstall = lib.optionalString (stdenv.buildPlatform.canExecute stdenv.hostPlatform) ''
        # Even for the completions it wants to know where its configuration is
        export HOME=$TMPDIR
        installShellCompletion --cmd doener \
            --bash <($out/bin/doener completion bash) \
            --zsh <($out/bin/doener completion zsh) \
            --fish <($out/bin/doener completion fish)
    '' + ''
        wrapProgram $out/bin/doener --suffix PATH : ${
            lib.makeBinPath (
                [
                    cdparanoia
                    chromaprint
                    ffmpeg
                    flac
                    libnotify
                    # All languages would be a gigabyte
                    (tesseract.override { enableLanguages = [ "eng" ]; })
                    util-linux
                ]
                ++ lib.optional withMakemkv makemkv
                ++ lib.optional withHandbrake handbrake
            )
        }
    '';

    meta = {
        description = "Archives DVDs, Blu-rays and audio CDs, unattended";
        license = lib.licenses.mit;
        mainProgram = "doener";
        platforms = lib.platforms.linux;
    };
})
